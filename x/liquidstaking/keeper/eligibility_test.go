package keeper_test

import (
	"testing"
	"time"

	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
	"github.com/stretchr/testify/require"

	"github.com/terra-money/core/v2/x/liquidstaking/keeper"
	"github.com/terra-money/core/v2/x/liquidstaking/types"
)

func (f *fixture) nativeDelegate(from sdk.AccAddress, to validator, amount int64) {
	v, err := f.app.StakingKeeper.GetValidator(f.ctx, to.addr)
	require.NoError(f.t, err)
	require.NoError(f.t, f.s.FundAcc(from, sdk.NewCoins(sdk.NewInt64Coin(bond, amount))))
	_, err = f.app.StakingKeeper.Delegate(f.ctx, from, math.NewInt(amount), stakingtypes.Unbonded, v, true)
	require.NoError(f.t, err)
}

func (f *fixture) target(v validator) (types.ValidatorTarget, bool) {
	res, err := keeper.NewQueryServerImpl(f.k).Targets(f.ctx, &types.QueryTargetsRequest{})
	require.NoError(f.t, err)
	for _, row := range res.Targets {
		if row.Validator == v.addr.String() {
			return row, true
		}
	}
	return types.ValidatorTarget{}, false
}

func (f *fixture) eligible() []string {
	var out []string
	for _, w := range f.epoch().Eligible {
		out = append(out, w.Validator)
	}
	return out
}

func (f *fixture) setParams(change func(*types.Params)) {
	p, err := f.k.Params.Get(f.ctx)
	require.NoError(f.t, err)
	change(&p)
	require.NoError(f.t, f.k.Params.Set(f.ctx, p))
}

// The module's own stake cannot earn a validator a target. A validator that
// is in the bonded set only because of the module's delegation loses its
// target at the next cutoff, the position drains through exits, and the
// validator that outside stake would have bonded becomes eligible once
// native staking bonds it and it clears the entry margin.
func TestEligibilityFollowsOutsideStake(t *testing.T) {
	f := newFixture(t, 3, 10_000_000, func(p *types.Params) { p.EntryMargin = 0 })
	a, b, c := f.vals[0], f.vals[1], f.vals[2]
	alice, bob := f.users[0], f.users[1]
	all, err := f.app.StakingKeeper.GetAllValidators(f.ctx)
	require.NoError(t, err)
	require.Len(t, all, 3, "the fixture's validators are the whole set")

	// Outside stake: A 10, B 30, C 20 LUNA. The module then adds 25 to A.
	f.nativeDelegate(bob, b, 20_000_000)
	f.nativeDelegate(bob, c, 10_000_000)
	f.activate(1, 0, 0)
	f.mustDeposit(alice, 25_000_000)
	require.EqualValues(t, 25_000_000, f.k.Delegated(f.ctx, a.addr).Int64())

	// With two slots, native staking keeps A (35) and B (30) and unbonds C.
	sp, err := f.app.StakingKeeper.GetParams(f.ctx)
	require.NoError(t, err)
	sp.MaxValidators = 2
	require.NoError(t, f.app.StakingKeeper.SetParams(f.ctx, sp))
	f.endBlock(time.Minute)
	status := func(v validator) stakingtypes.BondStatus {
		got, err := f.app.StakingKeeper.GetValidator(f.ctx, v.addr)
		require.NoError(t, err)
		return got.Status
	}
	require.Equal(t, stakingtypes.Bonded, status(a))
	require.Equal(t, stakingtypes.Unbonding, status(c))

	// On outside stake the order is B, C, A. A ranks third of two.
	f.schedule(1, 1, 1)
	f.boundary()
	require.Equal(t, []string{b.addr.String()}, f.eligible())
	row, ok := f.target(a)
	require.True(t, ok)
	require.False(t, row.Eligible)
	require.True(t, row.Pinned, "the module's stake keeps A bonded")
	require.EqualValues(t, 3, row.OutsideRank)
	require.Equal(t, "10000000", row.OutsideStake.String())
	require.Contains(t, row.Reason, "ranks 3 by outside stake; the limit is 2")
	require.True(t, row.Target.IsZero())
	row, _ = f.target(b)
	require.True(t, row.Eligible)
	require.EqualValues(t, 1, row.OutsideRank)
	require.False(t, row.Pinned)

	// New stake goes to B alone. The exit drains A, the only surplus.
	f.mustDeposit(alice, 5_000_000)
	require.EqualValues(t, 5_000_000, f.k.Delegated(f.ctx, b.addr).Int64())
	require.EqualValues(t, 25_000_000, f.k.Delegated(f.ctx, a.addr).Int64())
	_, err = f.k.Redeem(f.ctx, alice, alice, math.NewInt(20_000_000))
	require.NoError(t, err)
	// C may not enter while the margin asks for first place.
	f.setParams(func(p *types.Params) { p.EntryMargin = 1 })
	report := f.boundary()
	require.True(t, stepOK(t, report, types.StepClose), stepReason(report, types.StepClose))
	require.EqualValues(t, 5_000_000, f.k.Delegated(f.ctx, a.addr).Int64())

	// A now holds 15 against C's 20, so native staking swaps them.
	f.endBlock(time.Minute)
	require.Equal(t, stakingtypes.Unbonding, status(a))
	require.Equal(t, stakingtypes.Bonded, status(c))
	f.schedule(1, 1, 1)
	f.boundary()
	require.Equal(t, []string{b.addr.String()}, f.eligible(), "C ranks second and the margin admits only first")
	row, _ = f.target(a)
	require.Equal(t, "not bonded", row.Reason)

	// With no margin C enters at the next cutoff. A stays out.
	f.setParams(func(p *types.Params) { p.EntryMargin = 0 })
	f.boundary()
	require.ElementsMatch(t, []string{b.addr.String(), c.addr.String()}, f.eligible())
	f.mustDeposit(alice, 4_000_000)
	require.EqualValues(t, 5_000_000, f.k.Delegated(f.ctx, a.addr).Int64())
	require.Positive(t, f.k.Delegated(f.ctx, c.addr).Int64())
	f.endBlock(time.Minute)
	require.False(t, f.paused().Paused, f.paused().Reason)
}

// The commission ceiling is a gate of the revision, checked at the cutoff
// and again before every delegation.
func TestCommissionCeiling(t *testing.T) {
	f := newFixture(t, 2, 10_000_000, nil)
	low, high := f.vals[0], f.vals[1]
	setCommission := func(v validator, rate string) {
		got, err := f.app.StakingKeeper.GetValidator(f.ctx, v.addr)
		require.NoError(t, err)
		got.Commission.Rate = math.LegacyMustNewDecFromStr(rate)
		require.NoError(t, f.app.StakingKeeper.SetValidator(f.ctx, got))
	}
	setCommission(low, "0.05")
	setCommission(high, "0.20")

	revision := types.PolicyRevision{
		Version: 1, FirstEpoch: f.epoch().Number + 1, MaxCommissionRate: math.LegacyMustNewDecFromStr("0.1"),
		Weights: []types.ValidatorWeight{{Validator: low.addr.String(), Weight: 1}, {Validator: high.addr.String(), Weight: 1}},
	}
	bad := revision
	bad.MaxCommissionRate = math.LegacyMustNewDecFromStr("1.5")
	require.ErrorIs(t, f.k.SchedulePolicyRevision(f.ctx, bad), types.ErrInvalidRevision)
	require.NoError(t, f.k.SchedulePolicyRevision(f.ctx, revision))
	f.boundary()
	require.Equal(t, []string{low.addr.String()}, f.eligible())
	f.mustDeposit(f.users[0], 5_000_000)
	require.EqualValues(t, 5_000_000, f.k.Delegated(f.ctx, low.addr).Int64())

	// A validator that raises its commission mid-epoch receives nothing more.
	setCommission(low, "0.50")
	_, err := f.deposit(f.users[0], 1_000_000, 0)
	require.ErrorIs(t, err, types.ErrNoEligible)
	row, _ := f.target(low)
	require.Contains(t, row.Reason, "is above the ceiling")

	// A revision with no ceiling admits both.
	f.schedule(1, 1)
	f.boundary()
	require.Len(t, f.eligible(), 2)
}
