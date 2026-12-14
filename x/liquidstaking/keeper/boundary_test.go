package keeper_test

import (
	"errors"
	"testing"
	"time"

	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	distrtypes "github.com/cosmos/cosmos-sdk/x/distribution/types"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"
	"github.com/stretchr/testify/require"

	"github.com/terra-money/core/v2/x/liquidstaking/keeper"
	"github.com/terra-money/core/v2/x/liquidstaking/types"
)

// A boundary step that errors, panics or runs out of gas commits nothing and
// never halts the chain. The exit close still runs.
func TestBoundaryStepFailuresCommitNothing(t *testing.T) {
	f := newFixture(t, 2, 1_000_000, nil)
	alice, bob := f.users[0], f.users[1]
	f.activate(1, 1)
	f.mustDeposit(alice, 1_000)
	f.mustDeposit(alice, 1_000)

	for _, tc := range []struct {
		name   string
		fault  func(point string) error
		reason string
	}{
		{"error in a staking call", func(p string) error {
			if p == "delegate" {
				return errors.New("injected delegate error")
			}
			return nil
		}, "injected delegate error"},
		{"panic in a staking call", func(p string) error {
			if p == "delegate" {
				panic("injected panic")
			}
			return nil
		}, "panic: injected panic"},
	} {
		f.sendToRewards(bob, 100)
		f.redeem(alice, 10)
		backing, supply, pending := f.backing(), f.supply(), f.bal(f.k.RewardsAddress(), bond)
		f.k.SetFault(tc.fault)
		report := f.boundary()
		f.k.SetFault(nil)
		require.False(t, stepOK(t, report, types.StepSettle), tc.name)
		require.Contains(t, stepReason(report, types.StepSettle), tc.reason, tc.name)
		require.Equal(t, pending, f.bal(f.k.RewardsAddress(), bond), tc.name+": rewards stay in the rewards account")
		require.Zero(t, f.bal(f.k.DelegatorAddress(), bond), tc.name)
		// The close ran on committed backing, without the pending rewards.
		require.True(t, stepOK(t, report, types.StepClose), stepReason(report, types.StepClose))
		require.Equal(t, supply-10, f.supply(), tc.name)
		require.Equal(t, backing-10, f.backing(), tc.name)
	}

	// A failing undelegation fails the close as a whole: no share is burned
	// and the queue carries forward.
	f.redeem(alice, 10)
	backingNow, supplyNow := f.backing(), f.supply()
	f.k.SetFault(func(p string) error {
		if p == "close:undelegate" {
			return errors.New("injected undelegate error")
		}
		return nil
	})
	failed := f.boundary()
	f.k.SetFault(nil)
	require.False(t, stepOK(t, failed, types.StepClose))
	require.Contains(t, stepReason(failed, types.StepClose), "injected undelegate error")
	require.EqualValues(t, 10, f.openBatch().Shares.Int64())
	require.Equal(t, supplyNow, f.supply())
	require.GreaterOrEqual(t, f.backing(), backingNow, "settlement may add backing; the close removed none")
	require.NoError(t, f.k.CancelRedeem(f.ctx, alice, math.NewInt(10)))

	// Meter exhaustion: every step fails, the epoch still turns and nothing
	// of a step is committed.
	params, err := f.k.Params.Get(f.ctx)
	require.NoError(t, err)
	generous := params.BoundaryStepGas
	params.BoundaryStepGas = 5_000
	require.NoError(t, f.k.Params.Set(f.ctx, params))
	f.redeem(alice, 10)
	backing, supply, pending := f.backing(), f.supply(), f.bal(f.k.RewardsAddress(), bond)
	report := f.boundary()
	for _, step := range report.Steps {
		require.False(t, step.Ok, step.Step)
		require.Contains(t, step.Reason, "gas limit", step.Step)
	}
	require.Equal(t, []int64{backing, supply, pending}, []int64{f.backing(), f.supply(), f.bal(f.k.RewardsAddress(), bond)})
	require.EqualValues(t, 10, f.openBatch().Shares.Int64(), "the queued shares carry forward")

	// With the meter restored the next boundary settles and closes.
	params.BoundaryStepGas = generous
	require.NoError(t, f.k.Params.Set(f.ctx, params))
	report = f.boundary()
	for _, step := range report.Steps {
		require.True(t, step.Ok, step.Step+": "+step.Reason)
	}
	require.Zero(t, f.bal(f.k.RewardsAddress(), bond))
	require.True(t, f.openBatch().Shares.IsZero())
	// The 10 queued shares close at the rate after compounding.
	worth := 10 * (backing + pending) / supply
	require.Equal(t, backing+pending-worth, f.backing())
	require.Equal(t, supply-10, f.supply())
}

// After a halt that spans several boundaries one boundary is processed and
// the next is scheduled one epoch from that block.
func TestHaltAcrossBoundaries(t *testing.T) {
	f := newFixture(t, 1, 1_000_000, nil)
	f.activate(1)
	before := f.epoch()
	length, err := f.k.EpochLength(f.ctx)
	require.NoError(t, err)
	require.Equal(t, 3*24*time.Hour, length, "21 days over 7 entries")

	f.endBlock(10 * 24 * time.Hour) // more than three epochs
	after := f.epoch()
	require.Equal(t, before.Number+1, after.Number)
	require.Equal(t, f.ctx.BlockTime().Add(length), after.NextBoundary)
	f.endBlock(time.Hour)
	require.Equal(t, after.Number, f.epoch().Number, "no catch-up boundary runs")
}

func TestPolicyRevisions(t *testing.T) {
	f := newFixture(t, 3, 1_000_000, func(p *types.Params) { p.MaxTrackedValidators = 2 })
	alice := f.users[0]
	server := keeper.NewMsgServerImpl(f.k)
	rev := func(version, first uint64, vals ...int) types.PolicyRevision {
		r := types.PolicyRevision{Version: version, FirstEpoch: first}
		for _, i := range vals {
			r.Weights = append(r.Weights, types.ValidatorWeight{Validator: f.vals[i].addr.String(), Weight: 1})
		}
		return r
	}

	// Only the governance authority may schedule a revision.
	_, err := server.SchedulePolicyRevision(f.ctx, &types.MsgSchedulePolicyRevision{Authority: alice.String(), Revision: rev(1, 1, 0)})
	require.ErrorIs(t, err, govtypes.ErrInvalidSigner)
	_, err = server.UpdateParams(f.ctx, &types.MsgUpdateParams{Authority: alice.String(), Params: types.DefaultParams()})
	require.ErrorIs(t, err, govtypes.ErrInvalidSigner)
	authority := f.k.Authority()
	schedule := func(r types.PolicyRevision) error {
		_, err := server.SchedulePolicyRevision(f.ctx, &types.MsgSchedulePolicyRevision{Authority: authority, Revision: r})
		return err
	}
	require.ErrorIs(t, schedule(rev(1, 0, 0)), types.ErrInvalidRevision, "a revision is never retroactive")
	require.ErrorIs(t, schedule(rev(1, 1, 0, 1, 2)), types.ErrInvalidRevision, "the roster limit applies")
	require.ErrorIs(t, schedule(rev(1, 1, 0, 0)), types.ErrInvalidRevision, "a validator is listed once")
	require.NoError(t, schedule(rev(1, 1, 0)))
	require.ErrorIs(t, schedule(rev(1, 2, 1)), types.ErrInvalidRevision, "a version is used once")
	require.NoError(t, schedule(rev(2, 3, 1)))

	// Nothing is eligible until the first epoch of a revision opens.
	_, err = f.deposit(alice, 1_000, 0)
	require.ErrorIs(t, err, types.ErrNoEligible)
	f.boundary() // epoch 1: revision 1
	require.EqualValues(t, 1, f.epoch().ActiveRevision)
	f.mustDeposit(alice, 1_000)
	require.EqualValues(t, 1_000, f.k.Delegated(f.ctx, f.vals[0].addr).Int64())

	// Bonded status and jail are rechecked before every incoming delegation.
	require.NoError(t, f.app.StakingKeeper.Jail(f.ctx, f.vals[0].cons))
	_, err = f.deposit(alice, 1_000, 0)
	require.ErrorIs(t, err, types.ErrNoEligible)

	f.boundary() // epoch 2: still revision 1, its only validator is jailed
	require.EqualValues(t, 1, f.epoch().ActiveRevision)
	require.Empty(t, f.epoch().Eligible)
	f.boundary() // epoch 3: revision 2 replaces it
	require.EqualValues(t, 2, f.epoch().ActiveRevision)
	require.Len(t, f.epoch().Eligible, 1)
	f.mustDeposit(alice, 1_000)
	require.EqualValues(t, 1_000, f.k.Delegated(f.ctx, f.vals[1].addr).Int64())
	_, err = f.k.Revisions.Get(f.ctx, 1)
	require.Error(t, err, "a superseded revision is dropped")

	query := keeper.NewQueryServerImpl(f.k)
	policy, err := query.Policy(f.ctx, &types.QueryPolicyRequest{})
	require.NoError(t, err)
	require.EqualValues(t, 2, policy.Active.Version)
	require.Empty(t, policy.Scheduled)
	targets, err := query.Targets(f.ctx, &types.QueryTargetsRequest{})
	require.NoError(t, err)
	require.Len(t, targets.Targets, 2, "the old position is listed without a target")
}

func TestMintLimitPoolCapAndReplay(t *testing.T) {
	f := newFixture(t, 1, 9_000_000, func(p *types.Params) {
		p.MaxEpochMintBps, p.MaxEpochMintFloor = 1_000, math.NewInt(1_500_000)
		p.MaxPoolShareBps = 2_000
	})
	alice := f.users[0]
	f.activate(1)
	f.mustDeposit(alice, 1_000_000) // pool 1 of 10 LUNA bonded

	// The allowance is the larger of 10% of the supply at the boundary and
	// the floor of 1,500,000 shares.
	before := f.snapshot(alice)
	_, err := f.deposit(alice, 600_000, 0)
	require.ErrorIs(t, err, types.ErrMintLimit)
	require.Equal(t, before, f.snapshot(alice))
	f.mustDeposit(alice, 500_000)
	_, err = f.deposit(alice, 1, 0)
	require.ErrorIs(t, err, types.ErrMintLimit)
	f.boundary()
	require.True(t, f.epoch().Minted.IsZero())
	require.EqualValues(t, 1_500_000, f.epoch().SupplyAtBoundary.Int64())

	// 20% cap: 2.625 of 11.625 LUNA is above it, 2.25 of 11.25 is exactly it.
	before = f.snapshot(alice)
	_, err = f.deposit(alice, 1_125_000, 0)
	require.ErrorIs(t, err, types.ErrPoolCap)
	require.Equal(t, before, f.snapshot(alice))
	f.mustDeposit(alice, 750_000)

	// A retry under the same operation ID and terms returns the stored
	// result and moves nothing. Different terms under that ID fail.
	coin := sdk.NewInt64Coin(bond, 100)
	params, err := f.k.Params.Get(f.ctx)
	require.NoError(t, err)
	params.MaxPoolShareBps = types.BasisPoints
	require.NoError(t, f.k.Params.Set(f.ctx, params))
	f.boundary()
	minted, _, err := f.k.Deposit(f.ctx, alice, alice, coin, math.ZeroInt(), 0, "retry-me")
	require.NoError(t, err)
	before = f.snapshot(alice)
	again, _, err := f.k.Deposit(f.ctx, alice, alice, coin, math.ZeroInt(), 0, "retry-me")
	require.NoError(t, err)
	require.Equal(t, minted, again)
	require.Equal(t, before, f.snapshot(alice))
	_, _, err = f.k.Deposit(f.ctx, alice, alice, sdk.NewInt64Coin(bond, 101), math.ZeroInt(), 0, "retry-me")
	require.ErrorIs(t, err, types.ErrOperationConflict)
	// The ID is scoped to its signer.
	_, _, err = f.k.Deposit(f.ctx, f.users[1], f.users[1], coin, math.ZeroInt(), 0, "retry-me")
	require.NoError(t, err)
}

// Rewards paid by x/distribution reach the rewards account, never the
// delegator account, and move the rate only at settlement.
// A donation is a delegation too, so the pool cap refuses one as it refuses
// a deposit, and a refused donation moves nothing.
func TestDonateKeepsThePoolCap(t *testing.T) {
	f := newFixture(t, 1, 9_000_000, func(p *types.Params) { p.MaxPoolShareBps = 2_000 })
	alice, bob := f.users[0], f.users[1]
	f.activate(1)
	f.mustDeposit(alice, 1_000_000) // pool 1 of 10 LUNA bonded

	// 20% cap: 2 of 11 LUNA is under it, 2.5 of 11.5 is above it, and 2.25
	// of 11.25 is exactly it.
	require.NoError(t, f.k.Donate(f.ctx, bob, sdk.NewInt64Coin(bond, 1_000_000)))
	require.EqualValues(t, 2_000_000, f.backing())
	before, bobBefore := f.snapshot(alice), f.bal(bob, bond)
	require.ErrorIs(t, f.k.Donate(f.ctx, bob, sdk.NewInt64Coin(bond, 500_000)), types.ErrPoolCap)
	require.Equal(t, before, f.snapshot(alice))
	require.Equal(t, bobBefore, f.bal(bob, bond))
	require.EqualValues(t, 2_000_000, f.backing())
	require.NoError(t, f.k.Donate(f.ctx, bob, sdk.NewInt64Coin(bond, 250_000)))
	require.EqualValues(t, 2_250_000, f.backing())
	require.Equal(t, bobBefore-250_000, f.bal(bob, bond))
	require.EqualValues(t, 1_000_000, f.supply())
}

// With no eligible validator the settlement fails and stays stale. That is
// what keeps the price honest once one is eligible again: the first deposit
// settles the waiting rewards before it prices, rather than at the next
// boundary.
func TestSettlementStaysStaleWithoutAnEligibleValidator(t *testing.T) {
	f := newFixture(t, 1, 1_000_000, nil)
	alice := f.users[0]
	f.activate(1)
	f.mustDeposit(alice, 1_000_000)
	f.sendToRewards(f.users[1], 500)
	require.NoError(t, f.app.StakingKeeper.Jail(f.ctx, f.vals[0].cons))

	report := f.boundary()
	require.False(t, stepOK(t, report, types.StepSettle))
	require.Contains(t, stepReason(report, types.StepSettle), types.ErrNoEligible.Error())
	require.EqualValues(t, 500, f.bal(f.k.RewardsAddress(), bond), "the rewards stay outside the price")
	require.EqualValues(t, 1_000_000, f.backing())
	_, err := f.deposit(alice, 1_000, 0)
	require.Error(t, err, "nothing is eligible, so a deposit fails too")

	// Unjailed and bonded again, the validator is listed at the next
	// boundary, whose settlement still sees the old table. The deposit after
	// it settles the 500 first: 1,000,500 backs 1,000,000 shares, so a
	// million buys 999,500.
	require.NoError(t, f.app.StakingKeeper.Unjail(f.ctx, f.vals[0].cons))
	f.endBlock(time.Minute) // x/staking bonds the validator again
	for i := 0; i < 3 && len(f.epoch().Eligible) == 0; i++ {
		f.boundary()
	}
	require.Len(t, f.epoch().Eligible, 1)
	require.EqualValues(t, 500, f.bal(f.k.RewardsAddress(), bond))
	minted := f.mustDeposit(alice, 1_000_000)
	require.EqualValues(t, 999_500, minted)
	require.Zero(t, f.bal(f.k.RewardsAddress(), bond))
	require.EqualValues(t, 2_000_500, f.backing())
	f.stakingSound()
}

func TestDistributionRewardsSettle(t *testing.T) {
	f := newFixture(t, 1, 1_000_000, nil)
	alice := f.users[0]
	f.activate(1)
	f.mustDeposit(alice, 1_000_000) // half of the validator's stake

	reward := sdk.NewCoins(sdk.NewInt64Coin(bond, 200_000))
	require.NoError(t, f.s.FundModule(distrtypes.ModuleName, reward))
	v, err := f.app.StakingKeeper.GetValidator(f.ctx, f.vals[0].addr)
	require.NoError(t, err)
	require.NoError(t, f.app.DistrKeeper.AllocateTokensToValidator(f.ctx, v, sdk.NewDecCoinsFromCoins(reward...)))
	f.endBlock(time.Minute)
	require.EqualValues(t, 1_000_000, f.backing(), "pending rewards are outside the price")

	report := f.boundary()
	require.True(t, stepOK(t, report, types.StepSettle), stepReason(report, types.StepSettle))
	require.EqualValues(t, 1_100_000, f.backing())
	require.EqualValues(t, 1_000_000, f.supply())
	require.Zero(t, f.bal(f.k.RewardsAddress(), bond))
	require.Zero(t, f.bal(f.k.DelegatorAddress(), bond))
	state, err := f.k.Settlement.Get(f.ctx)
	require.NoError(t, err)
	cp, err := f.k.Checkpoints.Get(f.ctx, state.LastCheckpoint)
	require.NoError(t, err)
	require.Equal(t, types.TriggerBoundary, cp.Trigger)
	require.Len(t, cp.Withdrawn, 1)
	require.EqualValues(t, 100_000, cp.Withdrawn[0].Amount.Int64())
	require.EqualValues(t, 1_000_000, cp.BackingBefore.Int64())
	require.EqualValues(t, 1_100_000, cp.BackingAfter.Int64())

	pool, err := keeper.NewQueryServerImpl(f.k).Pool(f.ctx, &types.QueryPoolRequest{})
	require.NoError(t, err)
	require.Equal(t, "1.100000000000000000", pool.Rate.String())
}

// A slash lowers backing directly, and the next deposit prices on it.
func TestSlashLowersBackingBeforeTheNextDeposit(t *testing.T) {
	f := newFixture(t, 1, 10_000_000, nil)
	alice, bob := f.users[0], f.users[1]
	f.activate(1)
	f.mustDeposit(alice, 10_000_000)
	// The infraction comes a block after the deposit, so the deposit is liable.
	f.endBlock(time.Minute)
	f.endBlock(time.Minute)
	_, err := f.app.StakingKeeper.Slash(f.ctx, f.vals[0].cons, f.ctx.BlockHeight()-1, 20, math.LegacyMustNewDecFromStr("0.1"))
	require.NoError(t, err)
	require.EqualValues(t, 9_000_000, f.backing())
	require.EqualValues(t, 10_000_000, f.supply())
	// 900,000 buys 1,000,000 shares at the reduced rate of 0.9.
	minted, err := f.deposit(bob, 900_000, 0)
	require.NoError(t, err)
	require.EqualValues(t, 1_000_000, minted.Int64())
}

// At minimum supply an attacker cannot profit by inflating the rate before a
// victim deposits: the locked shares keep a part of every donation.
func TestInflationAtMinimumSupplyDoesNotPay(t *testing.T) {
	f := newFixture(t, 1, 100_000_000, nil)
	attacker, victim := f.users[0], f.users[1]
	f.activate(1)
	require.EqualValues(t, 900, f.mustDeposit(attacker, 1_000))
	require.NoError(t, f.k.Donate(f.ctx, attacker, sdk.NewInt64Coin(bond, 1_000_000)))
	spent := int64(1_001_000)

	deposit := int64(1_500_000)
	shares := f.mustDeposit(victim, deposit)
	backing, supply := f.backing(), f.supply()
	victimValue := shares * backing / supply
	attackerValue := 900 * backing / supply
	require.Less(t, attackerValue, spent, "the attacker holds less than it put in")
	// The victim loses less than the value of one share to rounding.
	require.LessOrEqual(t, deposit-victimValue, backing/supply+1)
}

func TestGenesisRoundTrip(t *testing.T) {
	f := newFixture(t, 2, 1_000_000, nil)
	alice, bob := f.users[0], f.users[1]
	f.activate(1, 1)
	f.mustDeposit(alice, 1_000)
	f.mustDeposit(bob, 1_000)
	f.redeem(alice, 300)
	f.boundary()      // batch 1 closes and is unbonding
	f.redeem(bob, 50) // batch 2 is open
	f.schedule(1, 2)

	exported, err := f.k.ExportGenesis(f.ctx)
	require.NoError(t, err)
	require.NoError(t, exported.Validate())
	require.Len(t, exported.Entries, 2)
	require.Len(t, exported.Batches, 2)
	require.Len(t, exported.Revisions, 2)
	cdc := f.s.EncodingConfig.Marshaler
	var decoded types.GenesisState
	require.NoError(t, cdc.UnmarshalJSON(cdc.MustMarshalJSON(exported), &decoded))
	require.NoError(t, f.k.InitGenesis(f.ctx, decoded))
	again, err := f.k.ExportGenesis(f.ctx)
	require.NoError(t, err)
	require.Equal(t, cdc.MustMarshalJSON(exported), cdc.MustMarshalJSON(again))

	// The imported queue still completes the entries and the batch pays.
	f.endBlock(unbonding)
	require.Equal(t, types.BATCH_STATUS_CLAIMABLE, f.batch(1).Status)
	paid, err := f.claim(1, alice)
	require.NoError(t, err)
	require.EqualValues(t, 300, paid)

	// A genesis file with a broken ledger is refused.
	exported.Batches[0].PendingEntries = 5
	require.Error(t, exported.Validate())
	require.NoError(t, types.DefaultGenesis().Validate())
}

// The roster limit counts every validator the module has to follow, not
// only those the new table names: one that still holds its stake, and one
// its stake has left while that stake can still be charged for a slash. A
// table that names no new validator is accepted whatever the count.
func TestRosterLimitCountsEveryFollowedValidator(t *testing.T) {
	f := newFixture(t, 3, 10*luna, moving(func(p *types.Params) {
		p.MaxTrackedValidators, p.ModuleRedelegationCooldown = 2, 0
	}))
	f.activate(1, 1, 0)
	f.mustDeposit(f.users[0], 20*luna)
	f.boundary()
	f.pages()
	require.EqualValues(t, 10*luna, f.held(f.vals[1]))
	version := uint64(1)
	schedule := func(vals ...int) error {
		rev := types.PolicyRevision{Version: version + 1, FirstEpoch: f.epoch().Number + 1}
		for _, i := range vals {
			rev.Weights = append(rev.Weights, types.ValidatorWeight{Validator: f.vals[i].addr.String(), Weight: 1})
		}
		err := f.k.SchedulePolicyRevision(f.ctx, rev)
		if err == nil {
			version++
		}
		return err
	}

	require.ErrorIs(t, schedule(0, 2), types.ErrInvalidRevision, "a third validator to follow")
	require.NoError(t, schedule(0), "a roster can shrink")
	f.boundary()
	f.pages()
	require.Zero(t, f.held(f.vals[1]))
	require.NotEmpty(t, f.left(f.vals[1]))
	require.ErrorIs(t, schedule(0, 2), types.ErrInvalidRevision, "the stake that left the second can still be charged")

	// One unbonding period later nothing ties the module to it.
	for i := 0; i < 8; i++ {
		f.boundary()
	}
	require.NoError(t, schedule(0, 2))
}
