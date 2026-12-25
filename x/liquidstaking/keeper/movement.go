package keeper

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"cosmossdk.io/collections"
	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/terra-money/core/v2/x/liquidstaking/types"
)

// departedKey is source validator, execution height and page sequence.
type departedKey = collections.Pair[string, collections.Pair[int64, uint64]]

func newDepartedKey(source string, height int64, sequence uint64) departedKey {
	return collections.Join(source, collections.Join(height, sequence))
}

// movementState returns the stored plan, or an empty one.
func (k *Keeper) movementState(ctx context.Context) (types.MovementState, error) {
	s, err := k.Movement.Get(ctx)
	if errors.Is(err, collections.ErrNotFound) {
		return types.MovementState{CutoffBonded: math.ZeroInt(), Moved: math.ZeroInt()}, nil
	}
	return s, err
}

func (k *Keeper) flow(ctx context.Context, operator string) (types.ValidatorFlow, error) {
	f, err := k.Flows.Get(ctx, operator)
	if errors.Is(err, collections.ErrNotFound) {
		return types.ValidatorFlow{Validator: operator, Incoming: math.ZeroInt(), Outgoing: math.ZeroInt()}, nil
	}
	return f, err
}

// addFlow counts stake the module added to or redelegated away from a
// validator in this epoch.
func (k *Keeper) addFlow(ctx context.Context, addr sdk.ValAddress, incoming, outgoing math.Int) error {
	f, err := k.flow(ctx, addr.String())
	if err != nil {
		return err
	}
	f.Incoming, f.Outgoing = f.Incoming.Add(incoming), f.Outgoing.Add(outgoing)
	return k.Flows.Set(ctx, f.Validator, f)
}

// lockedAt is the stake at a validator still inside the module's cooldown.
func (k *Keeper) lockedAt(ctx context.Context, addr sdk.ValAddress, now time.Time) (math.Int, error) {
	locked := math.ZeroInt()
	err := k.Locks.Walk(ctx, collections.NewPrefixedPairRange[string, int64](addr.String()),
		func(_ collections.Pair[string, int64], l types.StakeLock) (bool, error) {
			if l.UnlockTime.After(now) {
				locked = locked.Add(l.Amount)
			}
			return false, nil
		})
	return locked, err
}

// reserveFraction is r: the larger of the governed reserve and twice the
// largest slash fraction, read when the operation runs.
func (k *Keeper) reserveFraction(ctx context.Context) (math.LegacyDec, error) {
	params, err := k.Params.Get(ctx)
	if err != nil {
		return math.LegacyDec{}, err
	}
	slashing, err := k.slashing.GetParams(ctx)
	if err != nil {
		return math.LegacyDec{}, err
	}
	governed := math.LegacyNewDec(int64(params.LiabilityReserveBps)).QuoInt64(int64(types.BasisPoints))
	fraction := governed
	for _, slash := range []math.LegacyDec{slashing.SlashFractionDoubleSign, slashing.SlashFractionDowntime} {
		if !slash.IsNil() {
			fraction = math.LegacyMaxDec(fraction, slash.MulInt64(2))
		}
	}
	return fraction, nil
}

// reserveRequired is r times the departed stake D, rounded up, with D.
func (k *Keeper) reserveRequired(ctx context.Context) (required, departed math.Int, err error) {
	acc, err := k.accounting(ctx)
	if err != nil {
		return math.Int{}, math.Int{}, err
	}
	fraction, err := k.reserveFraction(ctx)
	if err != nil {
		return math.Int{}, math.Int{}, err
	}
	return fraction.MulInt(acc.DepartedStake).Ceil().TruncateInt(), acc.DepartedStake, nil
}

// resetMovement opens an epoch's movement accounting at the boundary. The
// unexecuted plan and the unused budget are discarded, and expired locks,
// departed-stake entries and charged-infraction keys are removed.
func (k *Keeper) resetMovement(ctx sdk.Context, number uint64) error {
	now := ctx.BlockTime()
	if err := k.Flows.Clear(ctx, nil); err != nil {
		return err
	}
	var locks []collections.Pair[string, int64]
	if err := k.Locks.Walk(ctx, nil, func(key collections.Pair[string, int64], l types.StakeLock) (bool, error) {
		if !l.UnlockTime.After(now) {
			locks = append(locks, key)
		}
		return false, nil
	}); err != nil {
		return err
	}
	for _, key := range locks {
		if err := k.Locks.Remove(ctx, key); err != nil {
			return err
		}
	}
	var expired []departedKey
	released := math.ZeroInt()
	if err := k.Departed.Walk(ctx, nil, func(key departedKey, e types.DepartedEntry) (bool, error) {
		if !e.ExpiryTime.After(now) {
			expired = append(expired, key)
			released = released.Add(e.RemainingBalance)
		}
		return false, nil
	}); err != nil {
		return err
	}
	for _, key := range expired {
		if err := k.Departed.Remove(ctx, key); err != nil {
			return err
		}
	}
	if released.IsPositive() {
		if err := k.adjust(ctx, func(a *types.Accounting) { a.DepartedStake = a.DepartedStake.Sub(released) }); err != nil {
			return err
		}
	}
	var charged []collections.Pair[string, collections.Pair[int64, int64]]
	if err := k.Charged.Walk(ctx, nil, func(key collections.Pair[string, collections.Pair[int64, int64]], c types.ChargedInfraction) (bool, error) {
		if !c.ExpiryTime.After(now) {
			charged = append(charged, key)
		}
		return false, nil
	}); err != nil {
		return err
	}
	for _, key := range charged {
		if err := k.Charged.Remove(ctx, key); err != nil {
			return err
		}
	}
	bonded, err := k.staking.TotalValidatorPower(ctx)
	if err != nil {
		return err
	}
	return k.Movement.Set(ctx, types.MovementState{Epoch: number, CutoffTime: now, CutoffBonded: bonded, Moved: math.ZeroInt()})
}

// planMovement plans redelegations from surpluses to deficits after the
// close, from actual holdings. A deviation below the deadband is left alone,
// with one exception: a validator that has no target is to be emptied, so
// it is a source whatever it holds, and its stake may go to a deficit
// smaller than the deadband. Without that, a removed validator whose drain
// was cut short by a budget would keep what was left below the deadband
// until an exit took it. A source gives only stake above its locked amount,
// and a destination takes only what the ceilings allow. The budgets and the
// reserve are applied when each move executes.
func (k *Keeper) planMovement(ctx sdk.Context, epoch types.EpochState) error {
	params, err := k.Params.Get(ctx)
	if err != nil {
		return err
	}
	state, err := k.movementState(ctx)
	if err != nil {
		return err
	}
	state.Moves, state.Cursor = nil, 0
	if params.MovementPageSize == 0 {
		return k.Movement.Set(ctx, state)
	}
	b, err := k.readBacking(ctx)
	if err != nil {
		return err
	}
	routing, err := k.readPlan(ctx, epoch, b)
	if err != nil {
		return err
	}
	slots, _ := routing.slots(b.floor, b)
	deadband := b.floor.MulRaw(int64(params.MovementDeadbandBps)).QuoRaw(int64(types.BasisPoints))
	room := routing.limits.headroom(b.floor, false)
	type side struct {
		addr   sdk.ValAddress
		amount math.Int
		leave  bool // a source with no target, which should be emptied
		small  bool // a deficit below the deadband, filled only by such a source
	}
	var leaving, sources, destinations []*side
	for _, s := range slots {
		deviation := s.current.Sub(s.target)
		leave := !s.target.IsPositive()
		switch {
		case deviation.IsPositive() && (leave || deviation.GTE(deadband)):
			locked, err := k.lockedAt(ctx, s.addr, ctx.BlockTime())
			if err != nil {
				return err
			}
			if movable := math.MinInt(deviation, s.current.Sub(locked)); movable.IsPositive() {
				source := &side{addr: s.addr, amount: movable, leave: leave}
				if leave {
					leaving = append(leaving, source)
				} else {
					sources = append(sources, source)
				}
			}
		case s.eligible && deviation.IsNegative():
			want := deviation.Neg()
			small := want.LT(deadband)
			if r := room(s); r != nil {
				want = math.MinInt(want, *r)
			}
			if want.IsPositive() {
				destinations = append(destinations, &side{addr: s.addr, amount: want, small: small})
			}
		}
	}
	largestFirst := func(sides []*side) {
		sort.SliceStable(sides, func(i, j int) bool {
			if !sides[i].amount.Equal(sides[j].amount) {
				return sides[i].amount.GT(sides[j].amount)
			}
			return bytes.Compare(sides[i].addr, sides[j].addr) < 0
		})
	}
	// match pairs sources with destinations, largest first on both sides.
	match := func(from []*side, to []*side) {
		for i, j := 0, 0; i < len(from) && j < len(to); {
			amount := math.MinInt(from[i].amount, to[j].amount)
			if amount.IsPositive() {
				state.Moves = append(state.Moves, types.Move{
					Source: from[i].addr.String(), Destination: to[j].addr.String(), Amount: amount,
				})
				from[i].amount, to[j].amount = from[i].amount.Sub(amount), to[j].amount.Sub(amount)
			}
			if !from[i].amount.IsPositive() {
				i++
			} else if !to[j].amount.IsPositive() {
				j++
			}
		}
	}
	// Validators that are leaving are emptied first and may fill any
	// deficit. The other sources then fill what is left of the deficits
	// that reach the deadband.
	largestFirst(leaving)
	largestFirst(destinations)
	match(leaving, destinations)
	var open []*side
	for _, d := range destinations {
		if !d.small && d.amount.IsPositive() {
			open = append(open, d)
		}
	}
	largestFirst(sources)
	largestFirst(open)
	match(sources, open)
	sources = append(leaving, sources...)
	// The targets are rounded down, so the deficits can add up to a few
	// units less than the surpluses. A source that is to be emptied sends
	// that remainder with its last move rather than keep a position worth
	// a unit or two, which the module would have to follow for ever.
	remainder := math.NewInt(int64(len(slots)))
	for _, s := range sources {
		if !s.leave || !s.amount.IsPositive() || s.amount.GT(remainder) {
			continue
		}
		for i := len(state.Moves) - 1; i >= 0; i-- {
			if state.Moves[i].Source == s.addr.String() {
				state.Moves[i].Amount = state.Moves[i].Amount.Add(s.amount)
				break
			}
		}
	}
	return k.Movement.Set(ctx, state)
}

// runMovementPage executes the next page of the plan, if any is left. The
// page is atomic: its staking effects, counters, locks and departed-stake
// entries commit together or not at all.
func (k *Keeper) runMovementPage(ctx sdk.Context) {
	state, err := k.movementState(ctx)
	if err != nil || int(state.Cursor) >= len(state.Moves) {
		return
	}
	params, err := k.Params.Get(ctx)
	if err != nil || params.MovementPageSize == 0 {
		return
	}
	res := k.runStep(ctx, types.StepMove, params.BoundaryStepGas, func(c sdk.Context) error {
		return k.movementPage(c, params)
	})
	if !res.Ok {
		ctx.EventManager().EmitEvent(sdk.NewEvent("liquidstaking_movement_page_refused", sdk.NewAttribute("reason", res.Reason)))
	}
}

func (k *Keeper) movementPage(ctx sdk.Context, params types.Params) error {
	// A page is refused while the module is paused or its state fails the
	// invariants.
	if err := k.preflight(ctx); err != nil {
		return err
	}
	state, err := k.movementState(ctx)
	if err != nil {
		return err
	}
	epoch, err := k.Epoch.Get(ctx)
	if err != nil {
		return err
	}
	b, err := k.readBacking(ctx)
	if err != nil {
		return err
	}
	routing, err := k.readPlan(ctx, epoch, b)
	if err != nil {
		return err
	}
	entries := 0
	if err := k.Departed.Walk(ctx, nil, func(departedKey, types.DepartedEntry) (bool, error) {
		entries++
		return false, nil
	}); err != nil {
		return err
	}
	executed := false
	for n := uint32(0); n < params.MovementPageSize && int(state.Cursor) < len(state.Moves); n++ {
		move := state.Moves[state.Cursor]
		state.Cursor++
		cache, commit := ctx.CacheContext()
		moved, created, skip, err := k.executeMove(cache, move, state, routing, params, entries)
		if err != nil {
			skip = err.Error()
		}
		if skip != "" {
			state.Skipped++
			state.LastSkipReason = skip
			continue
		}
		commit()
		executed = true
		state.Moved = state.Moved.Add(moved)
		if created {
			entries++
		}
		routing.limits.shift(move.Source, move.Destination, moved)
	}
	if executed {
		state.Pages++
	}
	return k.Movement.Set(ctx, state)
}

// executeMove redelegates one planned amount, reduced to what the source,
// the destination, the budgets and the reserve allow now. It returns a
// reason instead of moving when nothing is allowed.
func (k *Keeper) executeMove(
	ctx sdk.Context, move types.Move, state types.MovementState, routing plan, params types.Params, entries int,
) (moved math.Int, created bool, skip string, err error) {
	moved = math.ZeroInt()
	src, err := sdk.ValAddressFromBech32(move.Source)
	if err != nil {
		return moved, false, "", err
	}
	dst, err := sdk.ValAddressFromBech32(move.Destination)
	if err != nil {
		return moved, false, "", err
	}
	now := ctx.BlockTime()
	before, err := k.readBacking(ctx)
	if err != nil {
		return moved, false, "", err
	}
	amount, bound := move.Amount, "the plan"
	limit := func(to math.Int, what string) {
		if to.LT(amount) {
			amount, bound = math.MaxInt(to, math.ZeroInt()), what
		}
	}
	locked, err := k.lockedAt(ctx, src, now)
	if err != nil {
		return moved, false, "", err
	}
	limit(before.byValidator(src).Sub(locked), "the source's unlocked stake")

	// The destination must still be eligible and have room under the ceilings.
	slots, _ := routing.slots(before.floor, before)
	var target *slot
	for i := range slots {
		if slots[i].eligible && bytes.Equal(slots[i].addr, dst) {
			target = &slots[i]
		}
	}
	if target == nil {
		return moved, false, "the destination is not eligible", nil
	}
	v, err := k.staking.GetValidator(ctx, dst)
	if err != nil {
		return moved, false, "", err
	}
	if reason := routing.gates.refuse(v, routing.gates.size); reason != "" {
		return moved, false, "the destination is " + reason, nil
	}
	if room := routing.limits.headroom(before.floor, false)(*target); room != nil {
		limit(*room, "the destination's ceiling")
	}

	// Movement budgets, as shares of bonded stake at the cutoff.
	if params.MaxValidatorMovementBps < types.BasisPoints {
		allowance := state.CutoffBonded.MulRaw(int64(params.MaxValidatorMovementBps)).QuoRaw(int64(types.BasisPoints))
		out, err := k.flow(ctx, move.Source)
		if err != nil {
			return moved, false, "", err
		}
		in, err := k.flow(ctx, move.Destination)
		if err != nil {
			return moved, false, "", err
		}
		limit(allowance.Sub(out.Outgoing), "the source's movement budget")
		limit(allowance.Sub(in.Incoming), "the destination's movement budget")
	}
	if params.MaxEpochMovementBps < types.BasisPoints {
		allowance := state.CutoffBonded.MulRaw(int64(params.MaxEpochMovementBps)).QuoRaw(int64(types.BasisPoints))
		limit(allowance.Sub(state.Moved), "the epoch's movement budget")
	}

	// Liability reserve: B >= r x (D + amount).
	fraction, err := k.reserveFraction(ctx)
	if err != nil {
		return moved, false, "", err
	}
	acc, err := k.accounting(ctx)
	if err != nil {
		return moved, false, "", err
	}
	if fraction.IsPositive() {
		limit(math.LegacyNewDecFromInt(before.floor).Quo(fraction).TruncateInt().Sub(acc.DepartedStake), "the liability reserve")
	}
	if !amount.IsPositive() {
		return moved, false, "nothing allowed by " + bound, nil
	}

	// The page's moves from one source share a departed-stake entry.
	has, err := k.Departed.Has(ctx, newDepartedKey(move.Source, ctx.BlockHeight(), state.Pages))
	if err != nil {
		return moved, false, "", err
	}
	if !has && uint32(entries) >= params.MaxDepartedEntries {
		return moved, false, "the departed-entry limit is reached", nil
	}
	created = !has
	if err := k.faultAt("move:redelegate"); err != nil {
		return moved, false, "", err
	}
	if moved, err = k.move(ctx, src, dst, amount, state.Pages); err != nil {
		return math.ZeroInt(), false, "", err
	}
	if moved.IsZero() {
		return moved, false, "the amount is worth less than one unit at the source", nil
	}

	// The stake is locked at the destination from the plan's cutoff.
	unlock := state.CutoffTime.Add(params.ModuleRedelegationCooldown)
	if unlock.After(now) {
		lockKey := collections.Join(move.Destination, unlock.UnixNano())
		lock, err := k.Locks.Get(ctx, lockKey)
		if errors.Is(err, collections.ErrNotFound) {
			lock = types.StakeLock{Validator: move.Destination, UnlockTime: unlock, Amount: math.ZeroInt()}
		} else if err != nil {
			return moved, false, "", err
		}
		lock.Amount = lock.Amount.Add(moved)
		if err := k.Locks.Set(ctx, lockKey, lock); err != nil {
			return moved, false, "", err
		}
	}

	// A redelegation changes neither backing nor supply, beyond the base
	// unit each share conversion may round away.
	after, err := k.readBacking(ctx)
	if err != nil {
		return moved, false, "", err
	}
	if after.floor.LT(before.floor.SubRaw(2)) || after.floor.GT(before.floor) {
		return moved, false, "", types.ErrPostcondition.Wrapf("a redelegation changed backing from %s to %s", before.floor, after.floor)
	}
	ctx.EventManager().EmitEvent(sdk.NewEvent("liquidstaking_redelegate",
		sdk.NewAttribute("source", move.Source), sdk.NewAttribute("destination", move.Destination),
		sdk.NewAttribute("amount", moved.String()), sdk.NewAttribute("epoch", fmt.Sprint(state.Epoch))))
	return moved, created, "", nil
}

// movementRecords lists the epoch's flows, the departed-stake entries, the
// cooldown locks and the charged infractions, each in key order.
func (k *Keeper) movementRecords(ctx context.Context) (
	flows []types.ValidatorFlow, departed []types.DepartedEntry, locks []types.StakeLock, charged []types.ChargedInfraction, err error,
) {
	if err = k.Flows.Walk(ctx, nil, func(_ string, f types.ValidatorFlow) (bool, error) {
		flows = append(flows, f)
		return false, nil
	}); err != nil {
		return
	}
	if err = k.Departed.Walk(ctx, nil, func(_ departedKey, e types.DepartedEntry) (bool, error) {
		departed = append(departed, e)
		return false, nil
	}); err != nil {
		return
	}
	if err = k.Locks.Walk(ctx, nil, func(_ collections.Pair[string, int64], l types.StakeLock) (bool, error) {
		locks = append(locks, l)
		return false, nil
	}); err != nil {
		return
	}
	err = k.Charged.Walk(ctx, nil, func(_ collections.Pair[string, collections.Pair[int64, int64]], c types.ChargedInfraction) (bool, error) {
		charged = append(charged, c)
		return false, nil
	})
	return
}
