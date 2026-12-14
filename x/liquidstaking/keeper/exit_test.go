package keeper_test

import (
	"bytes"
	"errors"
	"testing"
	"time"

	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
	"github.com/stretchr/testify/require"

	"github.com/terra-money/core/v2/x/liquidstaking/types"
)

const unbonding = 21 * 24 * time.Hour

func (f *fixture) redeem(user sdk.AccAddress, shares int64) uint64 {
	id, err := f.k.Redeem(f.ctx, user, user, math.NewInt(shares))
	require.NoError(f.t, err)
	return id
}

func (f *fixture) record(batch uint64, user sdk.AccAddress) types.RedemptionRecord {
	res, err := f.k.Records.Iterate(f.ctx, nil)
	require.NoError(f.t, err)
	all, err := res.Values()
	require.NoError(f.t, err)
	for _, r := range all {
		if r.BatchId == batch && r.Recipient == user.String() {
			return r
		}
	}
	f.t.Fatalf("no record for %s in batch %d", user, batch)
	return types.RedemptionRecord{}
}

// LS3: two holders share a batch drawn from two validators. One unbonding
// entry is slashed, one completion fails after its transfer and is retried,
// and the claims pay each interval once in reverse order.
func TestExitBatchUnderLossAndCompletionFailure(t *testing.T) {
	f := newFixture(t, 2, 1_000_000, nil)
	alice, bob, carol, dave := f.users[0], f.users[1], f.users[2], f.users[3]
	a, b := f.vals[0], f.vals[1]
	f.activate(1, 1)

	f.mustDeposit(alice, 1_000) // the whole deposit goes to the largest deficit
	f.mustDeposit(bob, 1_000)
	require.EqualValues(t, 1_000, f.k.Delegated(f.ctx, a.addr).Int64())
	require.EqualValues(t, 1_000, f.k.Delegated(f.ctx, b.addr).Int64())

	f.redeem(alice, 300)
	f.redeem(bob, 500)
	// A third request is cancelled before the close and leaves no trace.
	require.NoError(t, f.app.BankKeeper.SendCoins(f.ctx, alice, carol, sdk.NewCoins(sdk.NewInt64Coin(receipt, 50))))
	f.redeem(carol, 50)
	require.ErrorIs(t, f.k.CancelRedeem(f.ctx, carol, math.NewInt(51)), types.ErrInsufficientShares)
	require.NoError(t, f.k.CancelRedeem(f.ctx, carol, math.NewInt(50)))
	require.EqualValues(t, 50, f.bal(carol, receipt))
	require.EqualValues(t, 800, f.openBatch().Shares.Int64())
	require.EqualValues(t, 100+800, f.bal(f.k.DelegatorAddress(), receipt), "locked plus queued shares are in escrow")

	// An ordinary delegator undelegates from the same validator.
	v, err := f.app.StakingKeeper.GetValidator(f.ctx, a.addr)
	require.NoError(t, err)
	_, err = f.app.StakingKeeper.Delegate(f.ctx, dave, math.NewInt(10_000), stakingtypes.Unbonded, v, true)
	require.NoError(t, err)

	report := f.boundary()
	require.True(t, stepOK(t, report, types.StepClose), stepReason(report, types.StepClose))
	_, _, err = f.app.StakingKeeper.Undelegate(f.ctx, dave, a.addr, math.LegacyNewDec(1_000))
	require.NoError(t, err)
	daveBefore := f.bal(dave, bond)

	// The close drew 400 from each validator: the post-exit targets are 600.
	closed := f.batch(1)
	require.Equal(t, types.BATCH_STATUS_UNBONDING, closed.Status)
	require.EqualValues(t, 800, closed.Principal.Int64())
	require.EqualValues(t, 2, closed.PendingEntries)
	require.EqualValues(t, 600, f.k.Delegated(f.ctx, a.addr).Int64())
	require.EqualValues(t, 600, f.k.Delegated(f.ctx, b.addr).Int64())
	require.EqualValues(t, 1_200, f.supply())
	require.EqualValues(t, 100, f.bal(f.k.DelegatorAddress(), receipt))
	_, err = f.claim(1, alice)
	require.ErrorIs(t, err, types.ErrBatchNotClaimable)

	// Slash the entry at the first validator by a quarter. Power zero leaves
	// the validator's bonded tokens alone, so only unbonding entries pay.
	// The infraction is in the block of the close, after the deposits.
	f.endBlock(time.Hour)
	_, err = f.app.StakingKeeper.Slash(f.ctx, a.cons, f.ctx.BlockHeight()-1, 0, math.LegacyMustNewDecFromStr("0.25"))
	require.NoError(t, err)
	require.EqualValues(t, 1_200, f.backing(), "a slash of an unbonding entry reduces only its own batch")

	// Both entries mature. The completion fails after the staking transfer
	// would have begun: nothing of it may commit.
	f.k.SetFault(func(point string) error {
		if point == "completion:after-transfer" {
			return errors.New("injected")
		}
		return nil
	})
	f.endBlock(unbonding)
	f.k.SetFault(nil)
	require.EqualValues(t, 750, f.bal(dave, bond)-daveBefore, "an ordinary delegator's entry completes natively in the same block")
	require.Zero(t, f.bal(f.k.DelegatorAddress(), bond))
	require.Zero(t, f.bal(f.k.ClaimsAddress(), bond))
	closed = f.batch(1)
	require.Equal(t, types.BATCH_STATUS_UNBONDING, closed.Status)
	require.EqualValues(t, 2, closed.PendingEntries)
	require.True(t, closed.Proceeds.IsZero())
	entries, err := f.k.Entries.Iterate(f.ctx, nil)
	require.NoError(t, err)
	pending, err := entries.Values()
	require.NoError(t, err)
	require.Len(t, pending, 2, "the failed entries stay queued")
	for _, e := range pending {
		require.EqualValues(t, 1, e.Attempts)
		require.Contains(t, e.LastError, "injected")
	}
	_, err = f.claim(1, alice)
	require.ErrorIs(t, err, types.ErrBatchNotClaimable)

	// The retry in the next block writes one receipt per entry.
	f.endBlock(6 * time.Second)
	closed = f.batch(1)
	require.Equal(t, types.BATCH_STATUS_CLAIMABLE, closed.Status)
	require.EqualValues(t, 700, closed.Proceeds.Int64())
	require.EqualValues(t, 700, f.bal(f.k.ClaimsAddress(), bond))
	require.Zero(t, f.bal(f.k.DelegatorAddress(), bond))
	receipts, err := f.k.Receipts.Iterate(f.ctx, nil)
	require.NoError(t, err)
	got, err := receipts.Values()
	require.NoError(t, err)
	require.Len(t, got, 2)
	// A further block changes nothing: each maturity is credited once.
	f.endBlock(6 * time.Second)
	require.EqualValues(t, 700, f.batch(1).Proceeds.Int64())

	// Claim in reverse order. The records are in recipient-address order.
	first, second := alice, bob
	firstShares, secondShares := int64(300), int64(500)
	if bytes.Compare(bob, alice) < 0 {
		first, second, firstShares, secondShares = bob, alice, 500, 300
	}
	wantFirst := 700 * firstShares / 800
	wantSecond := 700 - wantFirst
	require.Equal(t, firstShares, f.record(1, first).PrincipalEnd.Int64())
	secondBefore, firstBefore := f.bal(second, bond), f.bal(first, bond)
	paid, err := f.claim(1, second)
	require.NoError(t, err)
	require.Equal(t, wantSecond, paid)
	// Anyone may trigger the payment; the recorded recipient receives it.
	paidFirst, err := f.k.Claim(f.ctx, 1, []sdk.AccAddress{first})
	require.NoError(t, err)
	require.Equal(t, wantFirst, paidFirst.Int64())
	require.Equal(t, wantSecond, f.bal(second, bond)-secondBefore)
	require.Equal(t, wantFirst, f.bal(first, bond)-firstBefore)
	require.Equal(t, firstShares+secondShares, f.record(1, second).PrincipalEnd.Int64())
	// A second claim pays nothing and an unknown recipient is refused.
	paid2, err := f.claim(1, second)
	require.NoError(t, err)
	require.Zero(t, paid2)
	_, err = f.claim(1, carol)
	require.ErrorIs(t, err, types.ErrNoRecord)
	require.Zero(t, f.bal(f.k.ClaimsAddress(), bond), "the batch paid exactly its proceeds")
	require.EqualValues(t, 700, f.batch(1).Paid.Int64())
}

// A pair at the native entry limit has no capacity. The close takes what the
// plan can cover, carries the rest by cumulative interval and finishes when
// the oldest entry matures, in the same block.
func TestPartialCloseCarriesForward(t *testing.T) {
	f := newFixture(t, 2, 1_000_000, func(p *types.Params) { p.MinInitialDeposit = math.NewInt(500) })
	alice, bob := f.users[0], f.users[1]
	a, b := f.vals[0], f.vals[1]
	f.activate(1, 4)

	f.mustDeposit(alice, 801) // every unit goes to the larger deficit, validator b
	f.mustDeposit(alice, 200)
	require.EqualValues(t, 200, f.k.Delegated(f.ctx, a.addr).Int64())
	require.EqualValues(t, 801, f.k.Delegated(f.ctx, b.addr).Int64())

	// One share exits from the only surplus, at validator b.
	f.redeem(alice, 1)
	report := f.boundary()
	require.True(t, stepOK(t, report, types.StepClose), stepReason(report, types.StepClose))
	require.EqualValues(t, 800, f.k.Delegated(f.ctx, b.addr).Int64())
	require.EqualValues(t, 1_000, f.supply())

	// With one entry allowed per pair, validator b is now full.
	sp, err := f.app.StakingKeeper.GetParams(f.ctx)
	require.NoError(t, err)
	sp.MaxEntries = 1
	require.NoError(t, f.app.StakingKeeper.SetParams(f.ctx, sp))
	length, err := f.k.EpochLength(f.ctx)
	require.NoError(t, err)
	require.Equal(t, unbonding, length, "the epoch follows the staking parameters")

	require.NoError(t, f.app.BankKeeper.SendCoins(f.ctx, alice, bob, sdk.NewCoins(sdk.NewInt64Coin(receipt, 200))))
	f.redeem(alice, 100)
	f.redeem(bob, 200)
	report = f.boundary()
	require.True(t, stepOK(t, report, types.StepClose), stepReason(report, types.StepClose))

	// Post-exit targets on 700 are 140 and 560. Validator a has a surplus of
	// 60 and validator b has no native capacity, so 60 shares close.
	partial := f.batch(2)
	require.Equal(t, types.BATCH_STATUS_UNBONDING, partial.Status)
	require.EqualValues(t, 60, partial.Shares.Int64())
	require.EqualValues(t, 60, partial.Principal.Int64())
	require.EqualValues(t, 140, f.k.Delegated(f.ctx, a.addr).Int64())
	require.EqualValues(t, 800, f.k.Delegated(f.ctx, b.addr).Int64())
	require.EqualValues(t, 940, f.supply())
	open := f.openBatch()
	require.EqualValues(t, 3, open.Id)
	require.EqualValues(t, 240, open.Shares.Int64())
	require.EqualValues(t, 100+240, f.bal(f.k.DelegatorAddress(), receipt))

	// Closed plus carried equals what each holder queued, to the share.
	first, second, firstQueued, secondQueued := alice, bob, int64(100), int64(200)
	if bytes.Compare(bob, alice) < 0 {
		first, second, firstQueued, secondQueued = bob, alice, 200, 100
	}
	firstClosed := 60 * firstQueued / 300
	require.Equal(t, firstClosed, f.record(2, first).Shares.Int64())
	require.Equal(t, 60-firstClosed, f.record(2, second).Shares.Int64())
	require.Equal(t, firstQueued-firstClosed, f.record(3, first).Shares.Int64())
	require.Equal(t, secondQueued-(60-firstClosed), f.record(3, second).Shares.Int64())

	// At the next boundary both pairs' entries mature. They complete before
	// the close in the same block, so the carried shares all close.
	report = f.boundary()
	require.True(t, stepOK(t, report, types.StepClose), stepReason(report, types.StepClose))
	require.Equal(t, types.BATCH_STATUS_CLAIMABLE, f.batch(1).Status)
	require.Equal(t, types.BATCH_STATUS_CLAIMABLE, f.batch(2).Status)
	last := f.batch(3)
	require.Equal(t, types.BATCH_STATUS_UNBONDING, last.Status)
	require.EqualValues(t, 240, last.Shares.Int64())
	require.EqualValues(t, 240, last.Principal.Int64())
	require.EqualValues(t, 700, f.supply())
	require.EqualValues(t, 700, f.backing())
	require.True(t, f.openBatch().Shares.IsZero())

	// Batch 2 pays its two intervals exactly.
	p1, err := f.claim(2, second)
	require.NoError(t, err)
	p2, err := f.claim(2, first)
	require.NoError(t, err)
	require.EqualValues(t, 60, p1+p2)
	require.Equal(t, firstClosed, p2)
}

// The fallback close: with no eligible validator the settlement fails and
// the close still runs against committed backing, leaving pending rewards
// outside the price.
func TestFallbackCloseWithoutEligibleTargets(t *testing.T) {
	small := func(p *types.Params) { p.MinInitialDeposit, p.MinLockedShares = math.NewInt(200), math.NewInt(10) }

	t.Run("settlement fails: close on committed backing", func(t *testing.T) {
		f := newFixture(t, 1, 1_000_000, small)
		alice, bob := f.users[0], f.users[1]
		f.activate(1)
		f.mustDeposit(alice, 200) // B = S = 200
		f.redeem(alice, 40)
		f.sendToRewards(bob, 20)
		require.NoError(t, f.app.StakingKeeper.Jail(f.ctx, f.vals[0].cons))

		report := f.boundary()
		require.False(t, stepOK(t, report, types.StepSettle))
		require.Contains(t, stepReason(report, types.StepSettle), types.ErrNoEligible.Error())
		require.True(t, stepOK(t, report, types.StepClose), stepReason(report, types.StepClose))
		require.EqualValues(t, 40, f.batch(1).Principal.Int64())
		require.EqualValues(t, 160, f.backing())
		require.EqualValues(t, 160, f.supply())
		require.EqualValues(t, 20, f.bal(f.k.RewardsAddress(), bond), "failed settlement leaves the rewards where they were")

		// A second boundary with no eligible target behaves the same way.
		f.redeem(alice, 16)
		report = f.boundary()
		require.False(t, stepOK(t, report, types.StepSettle))
		require.True(t, stepOK(t, report, types.StepClose), stepReason(report, types.StepClose))
		require.EqualValues(t, 16, f.batch(2).Principal.Int64())
		require.EqualValues(t, 20, f.bal(f.k.RewardsAddress(), bond))
	})

	t.Run("retargeting fails after compounding: close on the new backing", func(t *testing.T) {
		f := newFixture(t, 1, 1_000_000, small)
		alice, bob := f.users[0], f.users[1]
		f.activate(1)
		f.mustDeposit(alice, 200)
		f.redeem(alice, 40)
		f.sendToRewards(bob, 20)
		f.k.SetFault(func(point string) error {
			if point == "step:"+types.StepRetarget {
				return errors.New("injected")
			}
			return nil
		})
		report := f.boundary()
		f.k.SetFault(nil)
		require.True(t, stepOK(t, report, types.StepSettle), stepReason(report, types.StepSettle))
		require.False(t, stepOK(t, report, types.StepRetarget))
		require.True(t, stepOK(t, report, types.StepClose), stepReason(report, types.StepClose))
		// 40 shares at 220 / 200 are worth 44.
		require.EqualValues(t, 44, f.batch(1).Principal.Int64())
		require.EqualValues(t, 176, f.backing())
		require.EqualValues(t, 160, f.supply())
	})
}
