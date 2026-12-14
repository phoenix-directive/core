package keeper_test

import (
	"testing"
	"time"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"

	"github.com/terra-money/core/v2/x/liquidstaking/keeper"
	"github.com/terra-money/core/v2/x/liquidstaking/types"
)

func (f *fixture) targets() *types.QueryTargetsResponse {
	res, err := keeper.NewQueryServerImpl(f.k).Targets(f.ctx, &types.QueryTargetsRequest{})
	require.NoError(f.t, err)
	return res
}

// A validator's share of the module's delegations is capped. The amount
// clipped from its target is shared by weight among validators with room,
// and a deposit continues past a full validator in deficit order.
func TestPoolShareCeiling(t *testing.T) {
	f := newFixture(t, 3, 10_000_000, func(p *types.Params) {
		p.MaxValidatorPoolShareBps, p.MaxDepositTargets = 5_000, 1
	})
	a, b, c := f.vals[0], f.vals[1], f.vals[2]
	alice := f.users[0]
	f.activate(6, 3, 1)

	// 10 LUNA by weight is 6, 3 and 1. The 50% ceiling holds A at 5, so one
	// target cannot take the deposit.
	before := f.snapshot(alice)
	_, err := f.deposit(alice, 10_000_000, 0)
	require.ErrorIs(t, err, types.ErrHeadroom)
	require.Equal(t, before, f.snapshot(alice))

	// With two targets A takes its 5 and B, next by deficit, the rest.
	f.setParams(func(p *types.Params) { p.MaxDepositTargets = 2 })
	f.mustDeposit(alice, 10_000_000)
	require.EqualValues(t, 5_000_000, f.k.Delegated(f.ctx, a.addr).Int64())
	require.EqualValues(t, 5_000_000, f.k.Delegated(f.ctx, b.addr).Int64())
	require.Zero(t, f.k.Delegated(f.ctx, c.addr).Int64())

	// The 1 LUNA clipped from A is split 3:1 between B and C.
	res := f.targets()
	require.True(t, res.Unassigned.IsZero())
	want := map[string][2]int64{
		a.addr.String(): {6_000_000, 5_000_000},
		b.addr.String(): {3_000_000, 3_750_000},
		c.addr.String(): {1_000_000, 1_250_000},
	}
	for _, row := range res.Targets {
		require.Equal(t, want[row.Validator][0], row.UncappedTarget.Int64(), row.Validator)
		require.Equal(t, want[row.Validator][1], row.Target.Int64(), row.Validator)
		require.NotNil(t, row.Headroom)
	}
	// A and B are full. The next deposit can only go to C.
	f.mustDeposit(alice, 1_000_000)
	require.EqualValues(t, 1_000_000, f.k.Delegated(f.ctx, c.addr).Int64())

	// When every validator is at its ceiling the remainder is unassigned.
	f.setParams(func(p *types.Params) { p.MaxValidatorPoolShareBps = 3_000 })
	res = f.targets()
	require.EqualValues(t, 1_100_000, res.Unassigned.Int64(), "three ceilings of 3.3 leave 1.1 of 11 unassigned")
	f.endBlock(time.Minute)
	require.False(t, f.paused().Paused, f.paused().Reason)
}

// A validator at the network ceiling, counting every delegator, receives no
// more from the module. Rewards that nobody can accept wait in the rewards
// account and are compounded once there is room.
func TestNetworkShareCeiling(t *testing.T) {
	f := newFixture(t, 2, 10_000_000, func(p *types.Params) { p.MaxValidatorNetworkShareBps = 6_000 })
	a, b := f.vals[0], f.vals[1]
	alice, bob := f.users[0], f.users[1]
	f.activate(1, 0)

	// A holds 10 of 20 bonded. A fresh delegation raises both, so 5 more
	// brings it to 15 of 25, exactly 60%.
	_, err := f.deposit(alice, 6_000_000, 0)
	require.ErrorIs(t, err, types.ErrHeadroom)
	f.mustDeposit(alice, 5_000_000)
	_, err = f.deposit(alice, 1_000_000, 0)
	require.ErrorIs(t, err, types.ErrHeadroom)
	row, _ := f.target(a)
	require.True(t, row.Headroom.IsZero())

	// Rewards arrive but A cannot take them. Settlement succeeds, the
	// rewards stay where they are and the rate does not move.
	require.NoError(t, f.s.FundAcc(bob, sdk.NewCoins(sdk.NewInt64Coin(bond, 1_000_000))))
	f.sendToRewards(bob, 1_000_000)
	report := f.boundary()
	require.True(t, stepOK(t, report, types.StepSettle), stepReason(report, types.StepSettle))
	require.EqualValues(t, 5_000_000, f.backing())
	require.EqualValues(t, 1_000_000, f.bal(f.k.RewardsAddress(), bond))

	// Outside stake on B lowers A's share. The next settlement compounds.
	f.nativeDelegate(bob, b, 10_000_000)
	f.boundary()
	require.EqualValues(t, 6_000_000, f.backing())
	require.Zero(t, f.bal(f.k.RewardsAddress(), bond))
	f.endBlock(time.Minute)
	require.False(t, f.paused().Paused, f.paused().Reason)
}

// Rewards that a ceiling keeps out of the price for several epochs still
// belong to the holders who earned them. When room opens, a deposit puts
// them in the price before it prices, however recent the last settlement
// is, and while they cannot all be delegated no deposit is accepted.
func TestHeldRewardsAreNotSharedWithALaterDeposit(t *testing.T) {
	f := newFixture(t, 2, 10_000_000, func(p *types.Params) { p.MaxValidatorNetworkShareBps = 6_000 })
	b := f.vals[1]
	alice, bob, carol := f.users[0], f.users[1], f.users[2]
	f.activate(1, 0)
	f.mustDeposit(alice, 5_000_000) // A is at 15 of 25 bonded, its ceiling
	require.NoError(t, f.s.FundAcc(bob, sdk.NewCoins(sdk.NewInt64Coin(bond, 3_000_000))))
	require.NoError(t, f.s.FundAcc(carol, sdk.NewCoins(sdk.NewInt64Coin(bond, 1_000_000))))

	// Three epochs of rewards wait in the rewards account.
	for i := 0; i < 3; i++ {
		f.sendToRewards(bob, 1_000_000)
		report := f.boundary()
		require.True(t, stepOK(t, report, types.StepSettle), stepReason(report, types.StepSettle))
	}
	require.EqualValues(t, 5_000_000, f.backing())
	require.EqualValues(t, 3_000_000, f.bal(f.k.RewardsAddress(), bond))

	// A little outside stake on B makes room at A for some of them, not
	// all: 16 of 26 is under 60%, 17 of 27 is over. The deposit's
	// settlement delegates what fits, and the deposit is refused because
	// rewards are still waiting. It changes nothing.
	f.nativeDelegate(bob, b, 1_000_000)
	before := f.snapshot(carol)
	_, err := f.deposit(carol, 500_000, 0)
	require.ErrorIs(t, err, types.ErrHeadroom)
	require.ErrorContains(t, err, "earlier rewards are waiting")
	require.Equal(t, before, f.snapshot(carol))
	require.EqualValues(t, 3_000_000, f.bal(f.k.RewardsAddress(), bond))

	// More outside stake makes room for all of them and for the deposit, in
	// the same block as the last settlement's epoch: nothing here waits for
	// a boundary. The deposit first puts the 3,000,000 in the price, so B
	// is 8,000,000 with S at 5,000,000 when 500,000 buys 312,500 shares.
	f.nativeDelegate(bob, b, 20_000_000)
	minted := f.mustDeposit(carol, 500_000)
	require.EqualValues(t, 312_500, minted)
	require.Zero(t, f.bal(f.k.RewardsAddress(), bond))
	require.EqualValues(t, 8_500_000, f.backing())
	require.EqualValues(t, 5_312_500, f.supply())

	// The depositor owns the deposit and the earlier holders own every
	// reward that waited.
	f.boundary()
	backing, supply := f.backing(), f.supply()
	require.EqualValues(t, 500_000, minted*backing/supply)
	require.EqualValues(t, 8_000_000, (supply-minted)*backing/supply)
	require.False(t, f.paused().Paused, f.paused().Reason)
}
