package keeper_test

import (
	"fmt"
	"math/rand"
	"sort"
	"testing"
	"time"

	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
	"github.com/stretchr/testify/require"

	"github.com/terra-money/core/v2/x/liquidstaking/keeper"
	"github.com/terra-money/core/v2/x/liquidstaking/types"
)

const luna = 1_000_000

// outside is what the validator's operator holds there, the only stake at
// the fixture's validators that is not the module's.
func (f *fixture) outside(v validator) int64 {
	d, err := f.app.StakingKeeper.GetDelegation(f.ctx, sdk.AccAddress(v.addr), v.addr)
	require.NoError(f.t, err)
	val, err := f.app.StakingKeeper.GetValidator(f.ctx, v.addr)
	require.NoError(f.t, err)
	return val.TokensFromShares(d.Shares).TruncateInt64()
}

// unbonding is the balance of the module's unbonding entries at v.
func (f *fixture) unbonding(v validator) int64 {
	ubd, err := f.app.StakingKeeper.GetUnbondingDelegation(f.ctx, f.k.DelegatorAddress(), v.addr)
	if err != nil {
		return 0
	}
	total := int64(0)
	for _, e := range ubd.Entries {
		total += e.Balance.Int64()
	}
	return total
}

func (f *fixture) arrivals(v validator) *types.QueryArrivalsResponse {
	res, err := keeper.NewQueryServerImpl(f.k).Arrivals(f.ctx, &types.QueryArrivalsRequest{Validator: v.addr.String()})
	require.NoError(f.t, err)
	return res
}

// pages runs blocks until the movement plan is finished.
func (f *fixture) pages() {
	for i := 0; i < 50; i++ {
		m := f.movement().Movement
		if int(m.Cursor) >= len(m.Moves) {
			return
		}
		f.endBlock(time.Minute)
	}
	f.t.Fatal("the movement plan did not finish")
}

// rebalance activates a weight table and lets the module move to it.
func (f *fixture) rebalance(weights ...uint64) {
	f.schedule(weights...)
	f.boundary()
	f.pages()
}

// slashed is what one slash cost each side.
type slashed struct {
	pool, others int64
	record       types.ChargedInfraction
}

// slash slashes v by 5% for an infraction at height, at which the module
// held pool there and its operator held others. It returns what each side
// lost: the pool in backing and in its unbonding entries at v.
func (f *fixture) slash(v validator, height, pool, others int64, reason stakingtypes.Infraction) slashed {
	f.t.Helper()
	backing, entries, outside := f.backing(), f.unbonding(v), f.outside(v)
	before := len(f.movement().Charged)
	_, err := f.app.StakingKeeper.SlashWithInfractionReason(
		f.ctx, v.cons, height, (pool+others)/luna, math.LegacyMustNewDecFromStr("0.05"), reason)
	require.NoError(f.t, err)
	out := slashed{pool: backing - f.backing() + entries - f.unbonding(v), others: outside - f.outside(v)}
	for _, c := range f.movement().Charged {
		if c.Validator == v.addr.String() && c.InfractionHeight == height && c.Reason == int32(reason) {
			out.record = c
		}
	}
	require.LessOrEqual(f.t, len(f.movement().Charged), before+1)
	return out
}

// three starts with 10 LUNA of module stake at each of three validators
// that hold 10 LUNA of their own, with redelegation on and no cooldown.
func three(t *testing.T) *fixture {
	f := concentrated(t, moving(func(p *types.Params) { p.ModuleRedelegationCooldown = 0 }))
	f.boundary()
	f.pages()
	f.endBlock(time.Minute)
	for _, v := range f.vals {
		require.EqualValues(t, 10*luna, f.held(v))
	}
	return f
}

// Stake that reaches a validator after its infraction was not there to
// commit it. It leaves before the validator's tokens are burned, the pool
// loses nothing, and the validator's own delegators pay what they owed.
func TestArrivedStakeIsShelteredFromASlash(t *testing.T) {
	f := concentrated(t, moving(nil))
	b := f.vals[1]
	f.endBlock(time.Minute)
	infraction := f.ctx.BlockHeight() // the pool has nothing at B yet
	f.boundary()
	f.pages()
	require.EqualValues(t, 10*luna, f.held(b))
	require.Equal(t, "10000000", f.arrivals(b).Entries[0].Cumulative.String())

	cost := f.slash(b, infraction, 0, 10*luna, stakingtypes.Infraction_INFRACTION_DOUBLE_SIGN)
	require.InDelta(t, 0, cost.pool, 3)
	require.EqualValues(t, 500_000, cost.others)
	require.Zero(t, f.held(b), "the arrived stake left before the burn")
	require.InDelta(t, 30*luna, f.backing(), 3)
	require.Equal(t, "10000000", cost.record.Arrived.String())
	require.InDelta(t, 10*luna, cost.record.Sheltered.Int64(), 2)
	require.True(t, cost.record.Charged.IsZero())
	require.True(t, cost.record.Unsheltered.IsZero())
	f.endBlock(time.Minute)
	f.stakingSound()

	// The stake that left is recorded as departed, so it stays liable at B
	// for an infraction committed while it was there.
	require.NotEmpty(t, f.movement().Departed)
	exported, err := f.k.ExportGenesis(f.ctx)
	require.NoError(t, err)
	require.NoError(t, exported.Validate())
	require.NotEmpty(t, exported.Arrivals)
	require.Len(t, exported.ArrivalBases, 3)
}

// Stake that came and went again after the infraction is not charged.
func TestTransitStakeIsNotCharged(t *testing.T) {
	f := concentrated(t, moving(func(p *types.Params) { p.ModuleRedelegationCooldown = 0 }))
	b := f.vals[1]
	f.endBlock(time.Minute)
	infraction := f.ctx.BlockHeight()
	f.boundary()
	f.pages()
	require.EqualValues(t, 10*luna, f.held(b))
	f.rebalance(1, 0, 1)
	require.Zero(t, f.held(b))

	cost := f.slash(b, infraction, 0, 10*luna, stakingtypes.Infraction_INFRACTION_DOUBLE_SIGN)
	require.InDelta(t, 0, cost.pool, 3)
	require.EqualValues(t, 500_000, cost.others)
	require.Equal(t, "10000000", cost.record.Arrived.String())
	require.Equal(t, "10000000", cost.record.Departed.String())
	require.True(t, cost.record.Charged.IsZero())
	f.endBlock(time.Minute)
	f.stakingSound()
}

// The pool pays for what it had at the validator at the infraction, however
// much has arrived and left since.
func TestLiabilityFollowsStakeAtTheInfraction(t *testing.T) {
	t.Run("more left than arrived: the difference is charged", func(t *testing.T) {
		f := three(t)
		b := f.vals[1]
		infraction := f.ctx.BlockHeight() + 1
		f.endBlock(time.Minute)
		f.rebalance(1, 4, 1) // 10 arrives at B
		require.EqualValues(t, 20*luna, f.held(b))
		f.rebalance(1, 0, 1) // 20 leaves
		require.Zero(t, f.held(b))

		cost := f.slash(b, infraction, 10*luna, 10*luna, stakingtypes.Infraction_INFRACTION_DOUBLE_SIGN)
		require.InDelta(t, 500_000, cost.pool, 3)
		require.InDelta(t, 500_000, cost.others, 1)
		require.Equal(t, "10000000", cost.record.Arrived.String())
		require.Equal(t, "20000000", cost.record.Departed.String())
		require.Equal(t, "500000", cost.record.Charged.String())
		f.endBlock(time.Minute)
		f.stakingSound()
	})

	t.Run("more arrived than left: the difference is sheltered", func(t *testing.T) {
		f := three(t)
		b := f.vals[1]
		infraction := f.ctx.BlockHeight() + 1
		f.endBlock(time.Minute)
		f.rebalance(1, 4, 1)
		require.EqualValues(t, 20*luna, f.held(b))

		cost := f.slash(b, infraction, 10*luna, 10*luna, stakingtypes.Infraction_INFRACTION_DOUBLE_SIGN)
		require.InDelta(t, 500_000, cost.pool, 3)
		require.InDelta(t, 500_000, cost.others, 1)
		require.InDelta(t, 10*luna, cost.record.Sheltered.Int64(), 2)
		require.InDelta(t, 9_500_000, f.held(b), 3)
		f.endBlock(time.Minute)
		f.stakingSound()
	})

	t.Run("arrived stake that was undelegated is not slashed in its entry", func(t *testing.T) {
		f := concentrated(t, moving(func(p *types.Params) { p.ModuleRedelegationCooldown = 0 }))
		b := f.vals[1]
		f.endBlock(time.Minute)
		infraction := f.ctx.BlockHeight()
		f.boundary()
		f.pages()
		// B loses its target and an exit is queued: the close draws it from B.
		f.schedule(1, 0, 1)
		f.redeem(f.users[0], 6*luna)
		f.boundary()
		f.pages()
		require.Zero(t, f.held(b))
		require.EqualValues(t, 6*luna, f.unbonding(b))

		cost := f.slash(b, infraction, 0, 10*luna, stakingtypes.Infraction_INFRACTION_DOUBLE_SIGN)
		require.InDelta(t, 0, cost.pool, 3)
		require.EqualValues(t, 500_000, cost.others)
		require.EqualValues(t, 6*luna, f.unbonding(b), "the entry holds stake that arrived after the infraction")
		require.Equal(t, "6000000", cost.record.UnbondingExempt.String())
		f.endBlock(time.Minute)
		f.stakingSound()
	})

	t.Run("an entry of stake that was there is slashed as before", func(t *testing.T) {
		f := three(t)
		b := f.vals[1]
		infraction := f.ctx.BlockHeight() + 1
		f.endBlock(time.Minute)
		f.schedule(1, 0, 1)
		f.redeem(f.users[0], 6*luna)
		f.boundary()
		f.pages()
		require.EqualValues(t, 6*luna, f.unbonding(b))

		cost := f.slash(b, infraction, 10*luna, 10*luna, stakingtypes.Infraction_INFRACTION_DOUBLE_SIGN)
		require.InDelta(t, 500_000, cost.pool, 3)
		require.InDelta(t, 500_000, cost.others, 1)
		require.EqualValues(t, 5_700_000, f.unbonding(b))
		require.True(t, cost.record.UnbondingExempt.IsZero())
		f.endBlock(time.Minute)
		f.stakingSound()
	})
}

// A validator is slashed twice, and the evidence for the earlier infraction
// comes last. Stake that arrived between the two infractions was there for
// the later one and pays for it. For the earlier one it is still arrived
// stake, at what the first slash left of it, and it leaves before the burn.
func TestEarlierInfractionSlashedSecond(t *testing.T) {
	f := three(t)
	b := f.vals[1]
	doubleSign := f.ctx.BlockHeight() + 1 // the pool has 10 at B
	f.endBlock(time.Minute)
	f.rebalance(1, 4, 1) // 10 more arrives
	require.EqualValues(t, 20*luna, f.held(b))
	f.endBlock(time.Minute)
	downtime := f.ctx.BlockHeight() // the pool has 20 at B
	f.endBlock(time.Minute)

	// Downtime, 5% in this fixture: all 20 were there. 30 at B lose 1.5.
	first := f.slash(b, downtime, 20*luna, 10*luna, stakingtypes.Infraction_INFRACTION_DOWNTIME)
	require.InDelta(t, 1_000_000, first.pool, 3)
	require.InDelta(t, 500_000, first.others, 1)
	require.InDelta(t, 19*luna, f.held(b), 2)
	require.Equal(t, "0.950000000000000000", f.arrivals(b).Base.Scale.String())
	require.Zero(t, f.arrivals(b).Base.FloorHeight)
	f.endBlock(time.Minute)

	// The double-sign, when the pool had 10 of the validator's 20. The 10
	// that arrived afterwards are worth 9.5 now and leave before the burn.
	// What is left, 9.5 each, pays 5% of the 20: half a LUNA each.
	second := f.slash(b, doubleSign, 10*luna, 10*luna, stakingtypes.Infraction_INFRACTION_DOUBLE_SIGN)
	require.Equal(t, "9500000", second.record.Arrived.String())
	require.InDelta(t, 9_500_000, second.record.Sheltered.Int64(), 2)
	require.True(t, second.record.Unsheltered.IsZero())
	require.True(t, second.record.Charged.IsZero())
	require.InDelta(t, 500_000, second.pool, 3)
	require.InDelta(t, 500_000, second.others, 2)
	require.InDelta(t, 9*luna, f.held(b), 3)
	f.endBlock(time.Minute)
	f.stakingSound()
}

// Stake that arrived after two infractions is sheltered at the first slash
// and is then stake that came and went. The second slash charges it
// nothing: the arrival and the departure cancel in the units of the arrival
// record, although the first slash made the arrival worth less than what
// left. The validator's own delegators pay the whole of both slashes.
func TestTransitStakeAcrossTwoSlashes(t *testing.T) {
	f := concentrated(t, moving(nil))
	b := f.vals[1]
	f.endBlock(time.Minute)
	infraction := f.ctx.BlockHeight() // the pool has nothing at B
	f.boundary()
	f.pages()
	require.EqualValues(t, 10*luna, f.held(b))

	first := f.slash(b, infraction, 0, 10*luna, stakingtypes.Infraction_INFRACTION_DOWNTIME)
	require.InDelta(t, 0, first.pool, 3)
	require.EqualValues(t, 500_000, first.others)
	require.Zero(t, f.held(b))
	f.endBlock(time.Minute)

	second := f.slash(b, infraction, 0, 10*luna, stakingtypes.Infraction_INFRACTION_DOUBLE_SIGN)
	require.Equal(t, "9500000", second.record.Arrived.String())
	require.InDelta(t, 10*luna, second.record.Departed.Int64(), 2)
	require.True(t, second.record.Charged.IsZero(), second.record.Charged.String())
	require.InDelta(t, 0, second.pool, 3)
	require.InDelta(t, 500_000, second.others, 3)
	f.endBlock(time.Minute)
	f.stakingSound()
}

// An entry that one settlement has charged keeps what first left as its
// liability for a second infraction at the same height; the remaining
// balance only bounds what can be collected. The second charge is again the
// slash factor on what first left less what arrived, and it is burned at
// the other validators. Each side pays 5% of what it had at the infraction,
// both times.
func TestChargedEntryUnderASecondSlash(t *testing.T) {
	f := three(t)
	b := f.vals[1]
	infraction := f.ctx.BlockHeight() + 1 // the pool has 10 at B
	f.endBlock(time.Minute)
	f.rebalance(2, 0, 1) // 10 leave B
	f.rebalance(5, 1, 0) // 5 arrive
	require.EqualValues(t, 5*luna, f.held(b))

	// Downtime, 5%: 10 were there and 5 arrived, so 5% of 10 - 5 is charged
	// and burned at A and C. The burn at B is the rest of its share, 5% of
	// the 5 that were not there, plus the operator's own.
	first := f.slash(b, infraction, 10*luna, 10*luna, stakingtypes.Infraction_INFRACTION_DOWNTIME)
	require.Equal(t, "5000000", first.record.Arrived.String())
	require.Equal(t, "10000000", first.record.Departed.String())
	require.Equal(t, "250000", first.record.Charged.String())
	require.Equal(t, "250000", first.record.Burned.String())
	require.True(t, first.record.Sheltered.IsZero())
	require.InDelta(t, 500_000, first.pool, 3)
	require.InDelta(t, 500_000, first.others, 3)
	require.Len(t, f.left(b), 1)
	require.EqualValues(t, 9_750_000, f.left(b)[0].RemainingBalance.Int64())
	f.endBlock(time.Minute)

	// Double sign at the same height, nothing new at B. The 5 that arrived
	// are worth 4.75 after the first slash, and still cancel 5 of the 10
	// that left. The entry owes 5% of the other 5, 250,000, and its balance
	// falls by it. What is at B pays the native share: the burn less the
	// charge, 750,000, over the 15 shares there, a third of which are the
	// module's. The pool pays 500,000 in all, 5% of the 10 it had.
	second := f.slash(b, infraction, 10*luna, 10*luna, stakingtypes.Infraction_INFRACTION_DOUBLE_SIGN)
	require.Equal(t, "4750000", second.record.Arrived.String())
	require.Equal(t, "10000000", second.record.Departed.String())
	require.Equal(t, "250000", second.record.Charged.String())
	require.Equal(t, "250000", second.record.Burned.String())
	require.True(t, second.record.Sheltered.IsZero())
	require.InDelta(t, 250_000+250_000, second.pool, 3)
	require.InDelta(t, 500_000, second.others, 3)
	require.EqualValues(t, 9_500_000, f.left(b)[0].RemainingBalance.Int64())
	require.InDelta(t, 4_500_000, f.held(b), 3)
	f.endBlock(time.Minute)
	f.stakingSound()
}

// A slash is sized from the power x/staking computed at the end of the block
// before the infraction height. Stake the module moved in that block is in
// that power at its destination and out of it at its source, so neither
// the departure nor the arrival counts as coming after the infraction, and
// each side pays for exactly what it had.
func TestMoveInTheBlockBeforeAnInfraction(t *testing.T) {
	f := concentrated(t, moving(nil))
	a, b := f.vals[0], f.vals[1]
	power := func(v validator) int64 {
		p, err := f.app.StakingKeeper.GetLastValidatorPower(f.ctx, v.addr)
		require.NoError(t, err)
		return p
	}
	f.boundary()
	require.EqualValues(t, 40, power(a))
	f.endBlock(time.Minute) // the first move: 10 LUNA from A to B
	moved := f.ctx.BlockHeight()
	require.EqualValues(t, 20*luna, f.held(a))
	require.EqualValues(t, 10*luna, f.held(b))
	// The validator update of this block already shows the move.
	require.EqualValues(t, 30, power(a))
	require.EqualValues(t, 20, power(b))

	// Evidence for the next height arrives as that block begins.
	f.ctx = f.ctx.WithBlockHeight(moved + 1)
	source := f.slash(a, moved+1, 20*luna, 10*luna, stakingtypes.Infraction_INFRACTION_DOUBLE_SIGN)
	require.True(t, source.record.Departed.IsNil() || source.record.Departed.IsZero(), "the move was before the infraction")
	require.InDelta(t, 1_000_000, source.pool, 3)
	require.InDelta(t, 500_000, source.others, 3)

	destination := f.slash(b, moved+1, 10*luna, 10*luna, stakingtypes.Infraction_INFRACTION_DOUBLE_SIGN)
	require.True(t, destination.record.Sheltered.IsNil() || destination.record.Sheltered.IsZero(), "the stake was there at the infraction")
	require.InDelta(t, 500_000, destination.pool, 3)
	require.InDelta(t, 500_000, destination.others, 3)
	f.endBlock(time.Minute)
	f.stakingSound()
}

// Arrived stake that the module has since undelegated is exempt from the
// slash of its unbonding entries. The entries do not say which stake they
// hold, so the exemption is spent on them in the order x/staking keeps
// them, oldest first, and the later ones pay on the rest. Together they
// pay the slash fraction of what the module held at the infraction.
func TestUnbondingExemptionIsSpentOldestFirst(t *testing.T) {
	f := three(t)
	b := f.vals[1]
	user := f.users[0]
	infraction := f.ctx.BlockHeight() + 1 // B holds 10 LUNA of the pool
	f.endBlock(time.Minute)
	// 8 LUNA more arrive at B.
	f.schedule(1, 3, 1)
	f.boundary()
	f.pages()
	require.EqualValues(t, 18*luna, f.held(b))

	// B loses its target and movement stops, so two closes draw from B.
	params, err := f.k.Params.Get(f.ctx)
	require.NoError(t, err)
	params.MovementPageSize = 0
	require.NoError(t, f.k.Params.Set(f.ctx, params))
	f.schedule(1, 0, 1)
	f.redeem(user, 7*luna)
	f.boundary()
	f.endBlock(time.Minute)
	f.redeem(user, 7*luna)
	f.boundary()
	f.endBlock(time.Minute)
	entries := func() []stakingtypes.UnbondingDelegationEntry {
		ubd, err := f.app.StakingKeeper.GetUnbondingDelegation(f.ctx, f.k.DelegatorAddress(), b.addr)
		require.NoError(t, err)
		return ubd.Entries
	}
	require.Len(t, entries(), 2)
	require.EqualValues(t, 7*luna, entries()[0].Balance.Int64())
	require.EqualValues(t, 7*luna, entries()[1].Balance.Int64())
	require.EqualValues(t, 4*luna, f.held(b))

	// Of the 8 LUNA that arrived, the 4 still at B leave before the burn.
	// The other 4 are in the entries: the first pays 5% of 3 LUNA and the
	// second 5% of 7, which is 5% of the 10 LUNA that were there.
	cost := f.slash(b, infraction, 10*luna, 10*luna, stakingtypes.Infraction_INFRACTION_DOUBLE_SIGN)
	require.EqualValues(t, 4*luna, cost.record.Sheltered.Int64())
	require.EqualValues(t, 4*luna, cost.record.UnbondingExempt.Int64())
	require.EqualValues(t, 6_850_000, entries()[0].Balance.Int64())
	require.EqualValues(t, 6_650_000, entries()[1].Balance.Int64())
	require.EqualValues(t, 500_000, cost.pool)
	require.EqualValues(t, 500_000, cost.others)
	require.Zero(t, f.held(b))
	f.endBlock(time.Minute)
	f.stakingSound()
}

// The reserve keeps enough delegated to pay the charge for a slash of the
// size governance allows. A larger one finds the two limits of a charge:
// the module's delegations elsewhere, and what is left of the entry. Past
// either, the rest is not collected, as x/staking does not collect what a
// redelegation's destination no longer holds. The slash proceeds, the
// validator's own delegators pay no more than their share, and the module
// does not pause.
func TestChargeBeyondWhatCanBeCollected(t *testing.T) {
	f := concentrated(t, moving(func(p *types.Params) { p.ModuleRedelegationCooldown = 0 }))
	a, b, c := f.vals[0], f.vals[1], f.vals[2]
	user := f.users[0]
	f.endBlock(time.Minute)
	infraction := f.ctx.BlockHeight() // all 30 LUNA are at A
	f.boundary()
	f.pages()
	require.Len(t, f.left(a), 2)
	// The holder leaves with nearly everything, so little stays delegated.
	f.redeem(user, f.bal(user, receipt)-luna/2)
	f.boundary()
	f.endBlock(time.Minute)
	elsewhere := f.held(b) + f.held(c)
	require.Less(t, elsewhere, int64(12*luna))

	slash := func(reason stakingtypes.Infraction) (types.ChargedInfraction, int64) {
		outside := f.outside(a)
		_, err := f.app.StakingKeeper.SlashWithInfractionReason(f.ctx, a.cons, infraction, 40, math.LegacyMustNewDecFromStr("0.6"), reason)
		require.NoError(t, err)
		require.False(t, f.paused().Paused, f.paused().Reason)
		for _, rec := range f.movement().Charged {
			if rec.Validator == a.addr.String() && rec.Reason == int32(reason) {
				return rec, outside - f.outside(a)
			}
		}
		t.Fatal("no settlement was recorded")
		return types.ChargedInfraction{}, 0
	}

	// 60% of the 20 LUNA that left is 12: more than the module holds elsewhere.
	first, others := slash(stakingtypes.Infraction_INFRACTION_DOUBLE_SIGN)
	require.EqualValues(t, 12*luna, first.Charged.Int64())
	require.InDelta(t, elsewhere, first.Burned.Int64(), 2, "all it had at the other validators")
	require.Zero(t, f.held(b)+f.held(c))
	require.LessOrEqual(t, others, int64(6*luna+3), "A's own delegators pay 60% of their 10 LUNA at most")
	// The entries at A are charged in full all the same: 8 of their 20
	// LUNA are left. What was burned at B and C left them without a native
	// record and is liable there in turn.
	require.Equal(t, 8*luna+first.Burned.Int64(), f.accounting().DepartedStake.Int64())

	// A second charge of 12 finds 8 left on the entries and nothing to burn.
	second, _ := slash(stakingtypes.Infraction_INFRACTION_DOWNTIME)
	require.EqualValues(t, 12*luna, second.Charged.Int64())
	require.True(t, second.Burned.IsZero(), second.Burned.String())
	require.Equal(t, first.Burned.Int64(), f.accounting().DepartedStake.Int64())
	f.endBlock(time.Minute)
	f.stakingSound()
}

// Slashes that leave next to nothing of a validator drop its earlier
// arrivals instead of scaling them further.
func TestArrivalScaleFloor(t *testing.T) {
	f := concentrated(t, moving(nil))
	b := f.vals[1]
	f.boundary()
	f.pages()
	f.endBlock(time.Minute)
	for i := 0; i < 2; i++ {
		_, err := f.app.StakingKeeper.Slash(f.ctx, b.cons, f.ctx.BlockHeight(), 20, math.LegacyMustNewDecFromStr("0.9995"))
		require.NoError(t, err)
		f.endBlock(time.Minute)
	}
	base := f.arrivals(b).Base
	require.Equal(t, f.ctx.BlockHeight(), base.FloorHeight)
	require.True(t, base.Scale.Equal(math.LegacyOneDec()))
	require.False(t, f.paused().Paused, f.paused().Reason)
	exported, err := f.k.ExportGenesis(f.ctx)
	require.NoError(t, err)
	require.NoError(t, exported.Validate())
}

// When no other validator can take the arrived stake, it stays and shares
// the slash as any delegator would. The slash is not held up and the module
// does not pause.
func TestArrivedStakeWithNowhereToGo(t *testing.T) {
	f := newFixture(t, 2, 10*luna, moving(nil))
	a, b := f.vals[0], f.vals[1]
	f.activate(1, 0)
	f.mustDeposit(f.users[0], 20*luna)
	f.endBlock(time.Minute)
	infraction := f.ctx.BlockHeight()
	f.rebalance(0, 1)
	require.Zero(t, f.held(a))

	cost := f.slash(b, infraction, 0, 10*luna, stakingtypes.Infraction_INFRACTION_DOUBLE_SIGN)
	require.Equal(t, "20000000", cost.record.Unsheltered.String())
	require.True(t, cost.record.Sheltered.IsZero())
	require.InDelta(t, 500_000, cost.pool+cost.others, 3)
	require.Greater(t, cost.pool, int64(300_000))
	require.False(t, f.paused().Paused)
	f.endBlock(time.Minute)
	f.stakingSound()
}

// A validator's arrival entries are bounded by time: each new arrival
// removes expired entries and carries their total in the base.
func TestArrivalEntriesExpire(t *testing.T) {
	f := newFixture(t, 1, 10*luna, func(p *types.Params) { p.MaxEpochMintBps = 0 })
	v := f.vals[0]
	f.activate(1)
	require.NoError(t, f.s.FundAcc(f.users[0], sdk.NewCoins(sdk.NewInt64Coin(bond, 100*luna))))
	for i := 0; i < 12; i++ {
		f.mustDeposit(f.users[0], luna)
		f.endBlock(4 * 24 * time.Hour)
	}
	res := f.arrivals(v)
	// Entries live for 21 days and one arrives every 4, so at most 6 are
	// live, plus what the last arrivals have not yet removed.
	require.LessOrEqual(t, len(res.Entries), 7)
	require.True(t, res.Base.Cumulative.IsPositive())
	require.Equal(t, "12000000", res.Entries[len(res.Entries)-1].Cumulative.String())
	require.Equal(t, res.Entries[0].Cumulative.SubRaw(luna).String(), res.Base.Cumulative.String())
}

// Random deposits, policy changes and moves, then a slash for a random
// recent infraction. Whatever happened in between, the validator's own
// delegators pay their share and no more, and the pool pays for what it
// had there at the infraction.
func TestSlashAttributionUnderRandomMovement(t *testing.T) {
	const tolerance = 50_000 + 10 // 5% of the LUNA a power rounds away
	for seed := int64(1); seed <= 24; seed++ {
		t.Run(fmt.Sprint("seed ", seed), func(t *testing.T) {
			r := rand.New(rand.NewSource(seed))
			f := newFixture(t, 4, 10*luna, moving(func(p *types.Params) {
				p.MovementPageSize, p.ModuleRedelegationCooldown, p.MaxEpochMintBps = 2, 0, 0
			}))
			require.NoError(t, f.s.FundAcc(f.users[0], sdk.NewCoins(sdk.NewInt64Coin(bond, 10_000*luna))))
			f.activate(1, 1, 1, 1)
			f.mustDeposit(f.users[0], 40*luna)

			// held[h] is the module's stake at each validator after
			// everything that happened at height h.
			held := map[int64][]int64{}
			times := map[int64]time.Time{}
			record := func() {
				row := make([]int64, len(f.vals))
				for i, v := range f.vals {
					row[i] = f.held(v)
				}
				held[f.ctx.BlockHeight()], times[f.ctx.BlockHeight()] = row, f.ctx.BlockTime()
			}
			for step := 0; step < 40; step++ {
				switch r.Intn(5) {
				case 0, 1:
					f.mustDeposit(f.users[0], int64(1+r.Intn(20))*luna)
				case 2:
					weights := make([]uint64, len(f.vals))
					for i := range weights {
						weights[i] = uint64(r.Intn(4))
					}
					weights[r.Intn(len(weights))]++
					f.schedule(weights...)
					record()
					f.boundary()
					continue
				}
				record()
				f.endBlock(time.Duration(1+r.Intn(600)) * time.Second)
			}
			record()
			f.endBlock(time.Minute)
			require.False(t, f.paused().Paused, f.paused().Reason)

			// An infraction no older than the evidence could be.
			now := f.ctx.BlockHeight()
			var recent []int64
			for h := range held {
				if h+1 < now && f.ctx.BlockTime().Sub(times[h]) < 15*24*time.Hour {
					recent = append(recent, h+1)
				}
			}
			require.NotEmpty(t, recent)
			sort.Slice(recent, func(a, b int) bool { return recent[a] < recent[b] })
			infraction := recent[r.Intn(len(recent))]
			i := r.Intn(len(f.vals))
			v, pool := f.vals[i], held[infraction-1][i]

			cost := f.slash(v, infraction, pool, 10*luna, stakingtypes.Infraction_INFRACTION_DOUBLE_SIGN)
			require.LessOrEqual(t, cost.others, int64(500_000+3), "the validator's own delegators paid more than their share")
			if cost.record.Validator == "" || cost.record.Unsheltered.IsZero() {
				require.InDelta(t, pool/20, cost.pool, tolerance, "infraction %d of %d: %+v", infraction, now, cost.record)
				require.InDelta(t, 500_000, cost.others, tolerance)
			}
			require.False(t, f.paused().Paused, f.paused().Reason)
			t.Logf("infraction %d of %d, pool had %d: arrived %s departed %s charged %s sheltered %s unsheltered %s; pool lost %d, others %d",
				infraction, now, pool, cost.record.Arrived, cost.record.Departed, cost.record.Charged,
				cost.record.Sheltered, cost.record.Unsheltered, cost.pool, cost.others)
			f.endBlock(time.Minute)
			f.stakingSound()
		})
	}
}

// Stake that passes through a validator and has left before a slash is not
// charged at a later slash for an older infraction, however much of it
// there was. The first slash makes a unit of the arrival record worth less,
// and the departure is kept in the same units, so the two still cancel.
func TestStakeThatCameAndWentBeforeASlashIsNotCharged(t *testing.T) {
	f := newFixture(t, 3, 10*luna, moving(func(p *types.Params) { p.ModuleRedelegationCooldown = 0 }))
	a, b := f.vals[0], f.vals[1]
	f.activate(1, 0, 0)
	f.mustDeposit(f.users[0], 30*luna)
	f.endBlock(time.Minute)
	infraction := f.ctx.BlockHeight() // the pool has nothing at B
	f.endBlock(time.Minute)

	// 30 LUNA go to B and come back.
	f.rebalance(0, 1, 0)
	require.EqualValues(t, 30*luna, f.held(b))
	f.rebalance(1, 0, 0)
	require.Zero(t, f.held(b))
	require.EqualValues(t, 30*luna, f.held(a))
	f.endBlock(time.Minute)
	f.endBlock(time.Minute)

	// Downtime at B for the block before, after the stake left: the pool
	// has nothing there.
	first := f.slash(b, f.ctx.BlockHeight()-1, 0, 10*luna, stakingtypes.Infraction_INFRACTION_DOWNTIME)
	require.InDelta(t, 0, first.pool, 3)
	require.EqualValues(t, 500_000, first.others)
	f.endBlock(time.Minute)

	// Evidence for the height before the stake came. Compared at what the
	// first slash left of the arrival, 28.5 would cancel only 28.5 of the 30
	// that left, and the pool would be charged 5% of 1.5 LUNA.
	second := f.slash(b, infraction, 0, 10*luna, stakingtypes.Infraction_INFRACTION_DOUBLE_SIGN)
	require.Equal(t, "28500000", second.record.Arrived.String())
	require.Equal(t, "30000000", second.record.Departed.String())
	require.True(t, second.record.Charged.IsZero(), second.record.Charged.String())
	require.True(t, second.record.Sheltered.IsZero())
	require.InDelta(t, 0, second.pool, 3)
	require.InDelta(t, 500_000, second.others, 3)
	require.EqualValues(t, 30*luna, f.backing())
	f.endBlock(time.Minute)
	f.stakingSound()
}
