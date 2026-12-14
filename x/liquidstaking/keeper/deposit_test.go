package keeper_test

import (
	"fmt"
	"testing"
	"time"

	"cosmossdk.io/collections"
	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	"github.com/stretchr/testify/require"

	custombankkeeper "github.com/terra-money/core/v2/x/bank/keeper"
	"github.com/terra-money/core/v2/x/liquidstaking/types"
)

// LS1: issuance, portability and the bootstrap that a pre-launch transfer
// must not be able to block (review Q23).
func TestBootstrapIssuanceAndPortability(t *testing.T) {
	f := newFixture(t, 1, 1_000_000, nil)
	alice, bob := f.users[0], f.users[1]

	// Before any policy exists a deposit has no eligible validator.
	_, err := f.deposit(alice, 1_000, 0)
	require.ErrorIs(t, err, types.ErrNoEligible)

	// One base unit reaches the rewards account before launch. The boundary
	// must delegate nothing while supply is zero, and Donate is refused.
	f.sendToRewards(bob, 1)
	report := f.activate(1)
	require.True(t, stepOK(t, report, types.StepSettle))
	require.Zero(t, f.backing())
	require.EqualValues(t, 1, f.bal(f.k.RewardsAddress(), bond))
	require.ErrorIs(t, f.k.Donate(f.ctx, bob, sdk.NewInt64Coin(bond, 5)), types.ErrZeroSupply)
	require.Zero(t, f.backing())

	// A first deposit below the minimum is refused and changes nothing.
	before := f.snapshot(alice)
	_, err = f.deposit(alice, 999, 0)
	require.ErrorIs(t, err, types.ErrInitialDeposit)
	require.Equal(t, before, f.snapshot(alice))

	// The first deposit mints 1:1. The depositor receives the shares less
	// MinLockedShares, which stay in the delegator account.
	minted, err := f.deposit(alice, 1_000, 900)
	require.NoError(t, err)
	require.EqualValues(t, 900, minted.Int64())
	require.EqualValues(t, 1_000, f.supply())
	require.EqualValues(t, 1_000, f.backing())
	require.EqualValues(t, 100, f.bal(f.k.DelegatorAddress(), receipt))
	require.Zero(t, f.bal(f.k.DelegatorAddress(), bond), "the module holds no deposited principal as cash")
	cp, err := f.k.Checkpoints.Get(f.ctx, 1)
	require.NoError(t, err)
	require.Equal(t, types.TriggerBootstrap, cp.Trigger)

	// The receipt is an ordinary bank coin.
	require.NoError(t, f.app.BankKeeper.SendCoins(f.ctx, alice, bob, sdk.NewCoins(sdk.NewInt64Coin(receipt, 10))))
	require.EqualValues(t, 10, f.bal(bob, receipt))

	// The pre-launch unit is still outside the price. It compounds at the
	// next settlement, for whoever holds shares then.
	require.EqualValues(t, 1, f.bal(f.k.RewardsAddress(), bond))
	report = f.boundary()
	require.True(t, stepOK(t, report, types.StepSettle))
	require.Zero(t, f.bal(f.k.RewardsAddress(), bond))
	require.EqualValues(t, 1_001, f.backing())
	require.EqualValues(t, 1_000, f.supply())

	// An expired deposit, one below its signed minimum and one to a blocked
	// recipient leave every balance unchanged.
	before = f.snapshot(alice)
	_, _, err = f.k.Deposit(f.ctx, alice, alice, sdk.NewInt64Coin(bond, 500), math.ZeroInt(), f.ctx.BlockHeight(), "expired")
	require.ErrorIs(t, err, types.ErrDeadlinePassed, "a deadline expires at equality")
	_, err = f.deposit(alice, 500, 500)
	require.ErrorIs(t, err, types.ErrBelowMinShares)
	_, _, err = f.k.Deposit(f.ctx, alice, f.k.ClaimsAddress(), sdk.NewInt64Coin(bond, 500), math.ZeroInt(), 0, "blocked")
	require.ErrorContains(t, err, "not allowed to receive")
	require.Equal(t, before, f.snapshot(alice))
	_, _, err = f.k.Deposit(f.ctx, alice, alice, sdk.NewInt64Coin(bond, 500), math.ZeroInt(), f.ctx.BlockHeight()+1, "in-time")
	require.NoError(t, err)

	// Transfers to the delegator and claims accounts are refused; one to the
	// rewards account is accepted.
	send := func(to sdk.AccAddress) error {
		_, err := custombankkeeper.NewMsgServerImpl(f.app.BankKeeper).Send(f.ctx, &banktypes.MsgSend{
			FromAddress: bob.String(), ToAddress: to.String(), Amount: sdk.NewCoins(sdk.NewInt64Coin(bond, 1)),
		})
		return err
	}
	require.Error(t, send(f.k.DelegatorAddress()))
	require.Error(t, send(f.k.ClaimsAddress()))
	require.NoError(t, send(f.k.RewardsAddress()))
}

// LS2 and the specification's price-and-ownership example.
func TestDepositSettlesBeforeItPrices(t *testing.T) {
	f := newFixture(t, 1, 1_000_000, nil)
	alice, bob, carol := f.users[0], f.users[1], f.users[2]
	f.activate(1)
	require.EqualValues(t, 900, f.mustDeposit(alice, 1_000)) // B = S = 1,000

	// Queue 200 shares, then let the boundary's settlement fail with 100
	// pending.
	_, err := f.k.Redeem(f.ctx, alice, alice, math.NewInt(200))
	require.NoError(t, err)
	f.sendToRewards(carol, 100)
	f.k.SetFault(func(point string) error {
		if point == "step:"+types.StepSettle || point == "step:"+types.StepClose {
			return types.ErrPostcondition.Wrap("injected")
		}
		return nil
	})
	report := f.boundary() // settlement and close both fail; the epoch still turns
	f.k.SetFault(nil)
	require.False(t, stepOK(t, report, types.StepSettle))
	require.EqualValues(t, 1_000, f.backing())
	require.EqualValues(t, 100, f.bal(f.k.RewardsAddress(), bond))
	f.endBlock(time.Minute)

	// The 110 deposit settles first, so B is 1,100 when it prices. It mints
	// 100 shares and takes none of the earlier rewards.
	minted, err := f.deposit(bob, 110, 100)
	require.NoError(t, err)
	require.EqualValues(t, 100, minted.Int64())
	require.EqualValues(t, 1_210, f.backing())
	require.EqualValues(t, 1_100, f.supply())
	cp, err := f.k.Checkpoints.Get(f.ctx, 2)
	require.NoError(t, err)
	require.Equal(t, types.TriggerDeposit, cp.Trigger)
	require.EqualValues(t, 1_000, cp.BackingBefore.Int64())
	require.EqualValues(t, 1_100, cp.BackingAfter.Int64())

	// However recent the last settlement is, the next deposit settles
	// again: 11 more units go into the price first, so B is 1,221 and S is
	// 1,100 when 111 buys 100 shares.
	f.sendToRewards(carol, 11)
	minted, err = f.deposit(carol, 111, 0)
	require.NoError(t, err)
	require.EqualValues(t, 100, minted.Int64())
	require.EqualValues(t, 1_332, f.backing())
	require.EqualValues(t, 1_200, f.supply())
	require.Zero(t, f.bal(f.k.RewardsAddress(), bond))

	// The boundary closes the batch: 200 shares at 1,332 / 1,200 are worth
	// 222.
	report = f.boundary()
	require.True(t, stepOK(t, report, types.StepSettle), stepReason(report, types.StepSettle))
	require.True(t, stepOK(t, report, types.StepClose), stepReason(report, types.StepClose))
	closed := f.batch(1)
	require.Equal(t, types.BATCH_STATUS_UNBONDING, closed.Status)
	require.EqualValues(t, 200, closed.Shares.Int64())
	require.EqualValues(t, 222, closed.Principal.Int64())
	require.EqualValues(t, 1_110, f.backing())
	require.EqualValues(t, 1_000, f.supply())
}

// A depositor who arrives just before rewards enter the price receives none
// of them. The rewards are real distribution rewards, still at the validator
// when the deposit is made, and the deposit comes one block after the last
// settlement.
func TestDepositJustBeforeSettlementTakesNoEarlierRewards(t *testing.T) {
	f := newFixture(t, 1, 1_000_000, nil)
	alice, mallory := f.users[0], f.users[1]
	f.activate(1)
	f.mustDeposit(alice, 1_000_000) // half of the validator's stake
	f.boundary()                    // a settlement, as recent as one can be

	// 200,000 for the validator's delegators: 100,000 is the pool's.
	f.accrue(f.vals[0], 200_000)
	f.endBlock(time.Minute)
	require.EqualValues(t, 1_000_000, f.backing(), "the rewards are still at the validator")
	require.EqualValues(t, 1_000_000, f.supply())

	// The deposit puts those rewards in the price first: B is 1,100,000
	// when 110,000 buys 100,000 shares.
	minted := f.mustDeposit(mallory, 110_000)
	require.EqualValues(t, 100_000, minted)
	require.EqualValues(t, 1_210_000, f.backing())
	require.EqualValues(t, 1_100_000, f.supply())
	require.Zero(t, f.bal(f.k.RewardsAddress(), bond))

	// The next boundary has nothing from before the deposit to add. The
	// depositor owns what was deposited and the earlier holders own all of
	// the rewards.
	f.boundary()
	backing, supply := f.backing(), f.supply()
	require.EqualValues(t, 1_210_000, backing)
	require.EqualValues(t, 110_000, minted*backing/supply)
	require.EqualValues(t, 1_100_000, (supply-minted)*backing/supply)
}

// A deposit is all or nothing, also when it fails after its settlement and
// delegation have run. Two deposits in one block price in sequence.
func TestFailedDepositChangesNothing(t *testing.T) {
	f := newFixture(t, 2, 1_000_000, nil)
	alice, bob, carol := f.users[0], f.users[1], f.users[2]
	f.activate(1, 1)
	f.mustDeposit(alice, 1_000)
	f.sendToRewards(carol, 100)
	f.boundary() // B = 1,100
	f.sendToRewards(carol, 110)
	f.endBlock(time.Minute) // no boundary is due
	require.EqualValues(t, 1_100, f.backing())
	require.EqualValues(t, 110, f.bal(f.k.RewardsAddress(), bond))
	checkpoints := func() uint64 {
		state, err := f.k.Settlement.Get(f.ctx)
		require.NoError(t, err)
		return state.LastCheckpoint
	}
	stale := checkpoints()

	for _, point := range []string{"settle:withdraw", "delegate", "deposit:mint"} {
		before := f.snapshot(bob)
		pending := f.bal(f.k.RewardsAddress(), bond)
		f.k.SetFault(func(p string) error {
			if p == point {
				return types.ErrPostcondition.Wrap("injected at " + point)
			}
			return nil
		})
		_, err := f.deposit(bob, 121, 0)
		f.k.SetFault(nil)
		require.ErrorContains(t, err, "injected at "+point)
		require.Equal(t, before, f.snapshot(bob), point)
		require.Equal(t, pending, f.bal(f.k.RewardsAddress(), bond), point+": rewards are not moved")
		require.Equal(t, stale, checkpoints(), point+": no settlement is recorded")
	}

	// The first deposit settles: B = 1,210 with S = 1,000, so 121 buys 100.
	// The second, in the same block, settles again, finds nothing to add
	// and prices on B = 1,331 and S = 1,100.
	first, err := f.deposit(bob, 121, 0)
	require.NoError(t, err)
	require.EqualValues(t, 100, first.Int64())
	require.Equal(t, stale+1, checkpoints())
	second, err := f.deposit(carol, 121, 0)
	require.NoError(t, err)
	require.EqualValues(t, 100, second.Int64())
	require.Equal(t, stale+2, checkpoints(), "every deposit settles")
	require.EqualValues(t, 1_452, f.backing())
	require.EqualValues(t, 1_200, f.supply())
}

// The record of a deposit that named a deadline is removed once the
// deadline has been passed for the retention, a page of records a block.
// Until then a repeat returns the stored result. Afterwards the deadline
// refuses it, so the deposit cannot run twice. A deposit without a deadline
// keeps its record.
func TestOperationRecordsExpireAfterTheirDeadline(t *testing.T) {
	f := newFixture(t, 2, 1_000_000, func(p *types.Params) { p.OperationRetentionBlocks = 5 })
	alice := f.users[0]
	f.activate(1, 1)
	records := func() (operations, listed int) {
		require.NoError(t, f.k.Operations.Walk(f.ctx, nil, func(collections.Pair[[]byte, string], types.OperationRecord) (bool, error) {
			operations++
			return false, nil
		}))
		require.NoError(t, f.k.OperationExpiry.Walk(f.ctx, nil, func(collections.Triple[int64, []byte, string]) (bool, error) {
			listed++
			return false, nil
		}))
		return operations, listed
	}
	deposit := func(id string, deadline int64) (int64, error) {
		minted, _, err := f.k.Deposit(f.ctx, alice, alice, sdk.NewInt64Coin(bond, 5_000), math.ZeroInt(), deadline, id)
		return minted.Int64(), err
	}
	start := f.ctx.BlockHeight()
	deadline := start + 3
	first, err := deposit("with-deadline", deadline)
	require.NoError(t, err)
	kept, err := deposit("no-deadline", 0)
	require.NoError(t, err)
	supply := f.supply()

	// The deadline passes at start+3. The record answers a repeat before
	// it and for five blocks after it.
	for f.ctx.BlockHeight() < deadline+4 {
		f.endBlock(time.Second)
		again, err := deposit("with-deadline", deadline)
		require.NoError(t, err, "height %d", f.ctx.BlockHeight())
		require.Equal(t, first, again)
		require.Equal(t, supply, f.supply())
	}
	operations, listed := records()
	require.Equal(t, 2, operations)
	require.Equal(t, 1, listed, "only the record with a deadline is listed for removal")

	// More records than one block removes, all with one later deadline.
	later := f.ctx.BlockHeight() + 2
	extra := types.OperationPrunePage + 2
	for i := 0; i < extra; i++ {
		_, _, err := f.k.Deposit(f.ctx, alice, alice, sdk.NewInt64Coin(bond, 1_000), math.ZeroInt(), later, fmt.Sprint("extra-", i))
		require.NoError(t, err)
	}
	supply = f.supply()

	f.endBlock(time.Second) // deadline + 5
	operations, listed = records()
	require.Equal(t, 1+extra, operations, "the first record is removed")
	require.Equal(t, extra, listed)
	_, err = deposit("with-deadline", deadline)
	require.ErrorIs(t, err, types.ErrDeadlinePassed, "without the record the deadline refuses the repeat")
	require.Equal(t, supply, f.supply())

	for f.ctx.BlockHeight() < later+4 {
		f.endBlock(time.Second)
	}
	operations, _ = records()
	require.Equal(t, 1+extra, operations, "nothing is removed before its retention ends")
	f.endBlock(time.Second)
	operations, listed = records()
	require.Equal(t, 1+2, operations, "one page is removed")
	require.Equal(t, 2, listed)
	f.endBlock(time.Second)
	operations, listed = records()
	require.Equal(t, 1, operations)
	require.Zero(t, listed)

	// The deposit without a deadline keeps its record, and its repeat is
	// still answered from it.
	for block := 0; block < 20; block++ {
		f.endBlock(time.Second)
	}
	again, err := deposit("no-deadline", 0)
	require.NoError(t, err)
	require.Equal(t, kept, again)
	require.Equal(t, supply, f.supply())

	// An exported state lists its records again when it is imported.
	_, err = deposit("exported", f.ctx.BlockHeight()+50)
	require.NoError(t, err)
	exported, err := f.k.ExportGenesis(f.ctx)
	require.NoError(t, err)
	require.Len(t, exported.Operations, 2)
	require.NoError(t, f.k.OperationExpiry.Clear(f.ctx, nil))
	require.NoError(t, f.k.InitGenesis(f.ctx, *exported))
	operations, listed = records()
	require.Equal(t, 2, operations)
	require.Equal(t, 1, listed)
	require.False(t, f.paused().Paused, f.paused().Reason)
}
