package keeper_test

import (
	"errors"
	stdmath "math"
	"testing"
	"time"

	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	stakingkeeper "github.com/cosmos/cosmos-sdk/x/staking/keeper"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
	"github.com/stretchr/testify/require"

	"github.com/terra-money/core/v2/x/liquidstaking/keeper"
	"github.com/terra-money/core/v2/x/liquidstaking/types"
)

func (f *fixture) movement() *types.QueryMovementResponse {
	res, err := keeper.NewQueryServerImpl(f.k).Movement(f.ctx, &types.QueryMovementRequest{})
	require.NoError(f.t, err)
	return res
}

// left returns the entries for stake that movement pages took from v, in
// the order it left.
func (f *fixture) left(v validator) []types.DepartedEntry {
	var out []types.DepartedEntry
	for _, e := range f.movement().Departed {
		if e.Validator == v.addr.String() && e.Sequence != stdmath.MaxUint64 {
			out = append(out, e)
		}
	}
	return out
}

func (f *fixture) held(v validator) int64 { return f.k.Delegated(f.ctx, v.addr).Int64() }

// stakingSound runs x/staking's own invariants over the patched paths.
func (f *fixture) stakingSound() {
	msg, broken := stakingkeeper.AllInvariants(f.app.StakingKeeper)(f.ctx)
	require.False(f.t, broken, msg)
	require.False(f.t, f.paused().Paused, f.paused().Reason)
}

// moving turns redelegation on: one move per block, no deadband.
func moving(extra func(*types.Params)) func(*types.Params) {
	return func(p *types.Params) {
		p.MovementPageSize, p.MovementDeadbandBps = 1, 0
		if extra != nil {
			extra(p)
		}
	}
}

// concentrated puts 30 LUNA of module stake on the first of three
// validators and then schedules equal weights, so the next boundary plans
// two moves of 10.
func concentrated(t *testing.T, params func(*types.Params)) *fixture {
	f := newFixture(t, 3, 10_000_000, params)
	f.activate(1, 0, 0)
	f.mustDeposit(f.users[0], 30_000_000)
	f.schedule(1, 1, 1)
	return f
}

// After the close the module plans redelegations from surpluses to deficits
// and executes them one page a block. Backing and supply do not move, each
// page leaves a departed-stake entry at the source, and the stake is locked
// at its destination for the cooldown.
func TestMovementRebalancesInPages(t *testing.T) {
	f := concentrated(t, moving(func(p *types.Params) { p.ModuleRedelegationCooldown = 6 * 24 * time.Hour }))
	a, b, c := f.vals[0], f.vals[1], f.vals[2]
	supply := f.supply()

	// Only the module's delegator may use the staking path.
	_, _, err := f.app.StakingKeeper.InstantRedelegate(f.ctx, f.users[0], a.addr, b.addr, math.LegacyNewDec(1))
	require.ErrorIs(t, err, sdkerrors.ErrUnauthorized)
	_, _, err = f.app.StakingKeeper.BurnDelegation(f.ctx, f.users[0], a.addr, math.NewInt(1))
	require.ErrorIs(t, err, sdkerrors.ErrUnauthorized)

	report := f.boundary()
	require.True(t, stepOK(t, report, types.StepPlan), stepReason(report, types.StepPlan))
	plan := f.movement().Movement
	require.Len(t, plan.Moves, 2)
	require.EqualValues(t, 0, plan.Cursor)
	require.EqualValues(t, 30_000_000, f.held(a), "the boundary plans and moves nothing")

	// One move a block.
	f.endBlock(time.Minute)
	first := f.ctx.BlockHeight()
	require.EqualValues(t, 20_000_000, f.held(a))
	require.EqualValues(t, 10_000_000, f.held(b)+f.held(c))
	f.endBlock(time.Minute)
	require.EqualValues(t, 10_000_000, f.held(a))
	require.EqualValues(t, 10_000_000, f.held(b))
	require.EqualValues(t, 10_000_000, f.held(c))
	require.EqualValues(t, 30_000_000, f.backing())
	require.Equal(t, supply, f.supply())

	res := f.movement()
	require.EqualValues(t, 2, res.Movement.Cursor)
	require.EqualValues(t, 2, res.Movement.Pages)
	require.Equal(t, "20000000", res.Movement.Moved.String())
	require.Len(t, res.Departed, 2, "one immutable entry per page")
	for i, e := range res.Departed {
		require.Equal(t, a.addr.String(), e.Validator)
		require.Equal(t, first+int64(i), e.CreationHeight)
		require.Equal(t, "10000000", e.InitialBalance.String())
		require.Equal(t, "10000000", e.RemainingBalance.String())
		require.Equal(t, e.CreationTime.Add(21*24*time.Hour), e.ExpiryTime)
	}
	require.Equal(t, "20000000", res.DepartedStake.String())
	require.Equal(t, "2000000", res.ReserveRequired.String(), "10% of departed stake")
	require.Len(t, res.Locks, 2)
	require.Len(t, res.Flows, 3)
	f.endBlock(time.Minute)
	require.EqualValues(t, 2, f.movement().Movement.Cursor, "a finished plan does nothing more")
	f.stakingSound()

	// Stake that was moved is locked where it landed: a plan made inside
	// the cooldown cannot send it back. Exits may still draw from it.
	f.schedule(1, 0, 0)
	f.boundary()
	require.Empty(t, f.movement().Movement.Moves)
	f.redeem(f.users[0], 3_000_000)
	report = f.boundary()
	require.True(t, stepOK(t, report, types.StepClose), stepReason(report, types.StepClose))
	require.EqualValues(t, 27_000_000, f.backing())

	// This boundary is six days after the first plan's cutoff, so the locks
	// have expired and the plan moves the stake back to A.
	require.NotEmpty(t, f.movement().Movement.Moves)
	require.Empty(t, f.movement().Locks)
	f.endBlock(time.Minute)
	f.endBlock(time.Minute)
	require.EqualValues(t, 27_000_000, f.held(a))
	require.Zero(t, f.held(b)+f.held(c))
	f.stakingSound()

	// The records survive export.
	exported, err := f.k.ExportGenesis(f.ctx)
	require.NoError(t, err)
	require.NoError(t, exported.Validate())
	require.Len(t, exported.Departed, 4)
	require.Equal(t, f.movement().DepartedStake, exported.Accounting.DepartedStake)

	// Entries expire one unbonding period after they were made.
	f.endBlock(22 * 24 * time.Hour)
	require.Empty(t, f.movement().Departed)
	require.True(t, f.movement().DepartedStake.IsZero())
	f.endBlock(time.Minute)
	f.stakingSound()
}

// Stake that left a validator at or after an infraction pays its share of
// the slash, and stake that left before it does not. The delegators who
// stayed are charged only for what was still there.
func TestDepartedStakeIsBilledForASlash(t *testing.T) {
	f := newFixture(t, 3, 100_000_000, moving(nil))
	a := f.vals[0]
	f.activate(1, 0, 0)
	require.NoError(t, f.s.FundAcc(f.users[0], sdk.NewCoins(sdk.NewInt64Coin(bond, 300_000_000))))
	f.mustDeposit(f.users[0], 300_000_000)
	f.schedule(1, 1, 1)
	f.boundary()

	// 100 leaves A in one block and another 100 in the next. The infraction
	// is at the second height.
	f.endBlock(time.Minute)
	f.endBlock(time.Minute)
	infraction := f.ctx.BlockHeight()
	require.EqualValues(t, 100_000_000, f.held(a))
	f.endBlock(time.Minute)
	backing := f.backing()

	// A had 300 LUNA of power at the infraction: 5% is 15. The second entry
	// owes 5% of its 100, so A's remaining delegators are slashed 10.
	fraction := math.LegacyMustNewDecFromStr("0.05")
	slashed, err := f.app.StakingKeeper.SlashWithInfractionReason(f.ctx, a.cons, infraction, 300, fraction, stakingtypes.Infraction_INFRACTION_DOUBLE_SIGN)
	require.NoError(t, err)
	require.Equal(t, "10000000", slashed.String())

	res := f.movement()
	require.Equal(t, "100000000", f.left(a)[0].RemainingBalance.String(), "stake that left before the infraction is not charged")
	require.Equal(t, "95000000", f.left(a)[1].RemainingBalance.String())
	require.Len(t, res.Charged, 1)
	require.Equal(t, "5000000", res.Charged[0].Charged.String())
	require.Equal(t, "100000000", res.Charged[0].Departed.String())
	require.True(t, res.Charged[0].Arrived.IsZero())
	require.InDelta(t, 5_000_000, res.Charged[0].Burned.Int64(), 2)
	// What was burned to pay left its validator without a native record
	// too, so it is departed stake there.
	require.InDelta(t, 200_000_000, res.DepartedStake.Int64(), 2)
	// The pool had 200 at A at the infraction and lost 5% of it: the 5 it
	// was billed and 5 of the 10 burned at A, where it still had 100.
	require.InDelta(t, 10_000_000, backing-f.backing(), 3)
	f.endBlock(time.Minute)
	f.stakingSound()

	// The same infraction cannot be billed twice. Another reason at the
	// same height is a different infraction.
	_, err = f.app.StakingKeeper.SlashWithInfractionReason(f.ctx, a.cons, infraction, 300, fraction, stakingtypes.Infraction_INFRACTION_DOUBLE_SIGN)
	require.NoError(t, err)
	require.Equal(t, "95000000", f.left(a)[1].RemainingBalance.String())
	_, err = f.app.StakingKeeper.SlashWithInfractionReason(f.ctx, a.cons, infraction, 300, fraction, stakingtypes.Infraction_INFRACTION_DOWNTIME)
	require.NoError(t, err)
	require.Equal(t, "90000000", f.left(a)[1].RemainingBalance.String())
	require.Len(t, f.movement().Charged, 2)
	f.endBlock(time.Minute)
	f.stakingSound()

	// A bill that cannot be settled never stops the slash. Nothing of it is
	// kept, the validator pays in full and the module pauses.
	f.k.SetFault(func(p string) error {
		if p == "settle:moved" {
			return errors.New("injected")
		}
		return nil
	})
	slashed, err = f.app.StakingKeeper.Slash(f.ctx, a.cons, infraction, 300, fraction)
	f.k.SetFault(nil)
	require.NoError(t, err)
	require.Equal(t, "15000000", slashed.String())
	require.Equal(t, "90000000", f.left(a)[1].RemainingBalance.String())
	require.True(t, f.paused().Paused)
	require.Contains(t, f.paused().Reason, "could not be settled")
}

// The reserve keeps backing above the departed stake it may have to pay
// for: a move that would breach it is cut down or refused, and a close is
// reduced to what keeps it.
func TestLiabilityReserveBoundsMovesAndCloses(t *testing.T) {
	f := concentrated(t, moving(func(p *types.Params) { p.LiabilityReserveBps = types.BasisPoints }))
	a := f.vals[0]
	alice := f.users[0]
	f.boundary()
	f.endBlock(time.Minute)
	f.endBlock(time.Minute)
	require.Equal(t, "20000000", f.movement().DepartedStake.String())

	// With a reserve of 100%, 30 of backing covers 30 of departed stake.
	// Sending both positions back would make it 40: the first move goes
	// and the second is refused.
	f.schedule(1, 0, 0)
	f.boundary()
	require.Len(t, f.movement().Movement.Moves, 2)
	f.endBlock(time.Minute)
	f.endBlock(time.Minute)
	res := f.movement()
	require.Equal(t, "30000000", res.DepartedStake.String())
	require.EqualValues(t, 1, res.Movement.Skipped)
	require.Contains(t, res.Movement.LastSkipReason, "the liability reserve")
	require.EqualValues(t, 20_000_000, f.held(a))

	// A close may take nothing while backing only just covers the reserve.
	f.redeem(alice, 6_000_000)
	report := f.boundary()
	require.True(t, stepOK(t, report, types.StepClose), stepReason(report, types.StepClose))
	require.EqualValues(t, 30_000_000, f.backing())
	require.Equal(t, "6000000", f.openBatch().Shares.String(), "the whole request carried forward")

	// With the reserve at 10% the carried request closes.
	f.setParams(func(p *types.Params) { p.LiabilityReserveBps = 1_000 })
	f.boundary()
	require.EqualValues(t, 24_000_000, f.backing())
	f.stakingSound()
}

// The movement budgets are shares of bonded stake at the cutoff. The epoch
// budget bounds what is redelegated, and the per-validator budget also
// bounds what deposits add to one validator.
func TestMovementBudgets(t *testing.T) {
	// 60 LUNA is bonded at the cutoff, so 25% allows 15 of the 20 planned.
	f := concentrated(t, moving(func(p *types.Params) { p.MaxEpochMovementBps = 2_500 }))
	f.boundary()
	f.endBlock(time.Minute)
	f.endBlock(time.Minute)
	require.Equal(t, "15000000", f.movement().Movement.Moved.String())
	require.EqualValues(t, 15_000_000, f.held(f.vals[0]))
	// The unused plan is discarded at the boundary and the budget starts again.
	f.boundary()
	f.endBlock(time.Minute)
	f.endBlock(time.Minute)
	require.EqualValues(t, 10_000_000, f.held(f.vals[0]))
	f.stakingSound()

	// 10 LUNA is bonded at the first cutoff: 30% lets one validator take 3.
	g := newFixture(t, 1, 10_000_000, func(p *types.Params) { p.MaxValidatorMovementBps = 3_000 })
	g.activate(1)
	_, err := g.deposit(g.users[0], 4_000_000, 0)
	require.ErrorIs(t, err, types.ErrHeadroom)
	g.mustDeposit(g.users[0], 3_000_000)
	_, err = g.deposit(g.users[0], 1_000_000, 0)
	require.ErrorIs(t, err, types.ErrHeadroom)
	g.boundary()
	g.mustDeposit(g.users[0], 3_000_000)
}

// A page is refused while the module is paused and resumes when it is cleared.
func TestPausedModuleDoesNotMove(t *testing.T) {
	f := concentrated(t, moving(nil))
	f.boundary()
	f.k.SetFault(func(p string) error {
		if p == "step:"+types.StepInvariants {
			return errors.New("injected")
		}
		return nil
	})
	f.endBlock(time.Minute)
	f.k.SetFault(nil)
	require.True(t, f.paused().Paused)
	f.endBlock(time.Minute)
	require.EqualValues(t, 30_000_000, f.held(f.vals[0]))
	require.EqualValues(t, 0, f.movement().Movement.Cursor)
	require.NoError(t, f.clearPause(f.k.Authority()))
	f.endBlock(time.Minute)
	require.EqualValues(t, 20_000_000, f.held(f.vals[0]))
	f.stakingSound()
}

// At the departed-entry limit a move that needs a new entry is skipped with
// the reason. It is planned again once an old entry has expired.
func TestDepartedEntryLimitStopsMoves(t *testing.T) {
	f := concentrated(t, moving(func(p *types.Params) { p.MaxDepartedEntries, p.ModuleRedelegationCooldown = 1, 0 }))
	a := f.vals[0]
	f.boundary()
	f.endBlock(time.Minute)
	require.EqualValues(t, 20_000_000, f.held(a))
	f.endBlock(time.Minute)
	require.EqualValues(t, 20_000_000, f.held(a), "the second move would need a second entry")
	state := f.movement()
	require.Len(t, state.Departed, 1)
	require.EqualValues(t, 2, state.Movement.Cursor)
	require.EqualValues(t, 1, state.Movement.Skipped)
	require.Contains(t, state.Movement.LastSkipReason, "departed-entry limit")
	expiry := state.Departed[0].ExpiryTime

	// Every later plan holds the same move and skips it, until the entry
	// has expired and the boundary removed it.
	for i := 0; i < 10 && f.held(a) == 20_000_000; i++ {
		require.False(t, f.ctx.BlockTime().After(expiry), "the move was still skipped after the entry expired")
		f.boundary()
		f.pages()
	}
	require.EqualValues(t, 10_000_000, f.held(a))
	require.True(t, f.ctx.BlockTime().After(expiry))
	require.Len(t, f.movement().Departed, 1)
	f.stakingSound()
}

// Moves from one source in one page share a departed-stake entry, and a
// later slash of the source charges the entry as a whole.
func TestMovesFromOneSourceShareAPageEntry(t *testing.T) {
	f := concentrated(t, moving(func(p *types.Params) { p.MovementPageSize = 2 }))
	a := f.vals[0]
	f.endBlock(time.Minute)
	infraction := f.ctx.BlockHeight() // all 30 are at A
	f.boundary()
	f.endBlock(time.Minute)
	require.EqualValues(t, 10_000_000, f.held(a), "both moves ran in one block")
	state := f.movement()
	require.EqualValues(t, 1, state.Movement.Pages)
	entries := f.left(a)
	require.Len(t, entries, 1)
	require.Equal(t, "20000000", entries[0].InitialBalance.String())
	require.EqualValues(t, 0, entries[0].Sequence)

	// 5% of the 30 that were there: 0.5 at A natively and 1.0 charged to
	// the 20 that left, burned where it went.
	cost := f.slash(a, infraction, 30_000_000, 10_000_000, stakingtypes.Infraction_INFRACTION_DOUBLE_SIGN)
	require.Equal(t, "1000000", cost.record.Charged.String())
	require.Equal(t, "1000000", cost.record.Burned.String())
	require.InDelta(t, 1_500_000, cost.pool, 3)
	require.InDelta(t, 500_000, cost.others, 2)
	require.Equal(t, "19000000", f.left(a)[0].RemainingBalance.String())
	f.endBlock(time.Minute)
	f.stakingSound()
}

// At a validator that was slashed a share is worth less than a token. One
// unit can then convert to shares worth less than one unit, which x/staking
// refuses to redelegate: nothing moves and nothing fails, so a slash
// settlement or a movement page that meets such an amount carries on. An
// amount that is all the position is worth takes all its shares and leaves
// no position behind.
func TestMovingDustFromASlashedValidator(t *testing.T) {
	f := three(t)
	a, b := f.vals[0], f.vals[1]
	_, err := f.app.StakingKeeper.Slash(f.ctx, b.cons, f.ctx.BlockHeight(), 20, math.LegacyMustNewDecFromStr("0.013"))
	require.NoError(t, err)
	f.endBlock(time.Minute)
	held := f.held(b)
	require.EqualValues(t, 9_870_000, held)

	moved, err := f.k.Move(f.ctx, b.addr, a.addr, math.OneInt())
	require.NoError(t, err)
	require.True(t, moved.IsZero(), moved.String())
	require.Equal(t, held, f.held(b))
	require.Empty(t, f.left(b))

	moved, err = f.k.Move(f.ctx, b.addr, a.addr, math.NewInt(held))
	require.NoError(t, err)
	require.Equal(t, held, moved.Int64())
	_, err = f.app.StakingKeeper.GetDelegation(f.ctx, f.k.DelegatorAddress(), b.addr)
	require.ErrorIs(t, err, stakingtypes.ErrNoDelegation)
	f.endBlock(time.Minute)
	f.stakingSound()
}
