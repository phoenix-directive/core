package keeper

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	stdmath "math"

	"cosmossdk.io/collections"
	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"

	"github.com/terra-money/core/v2/x/liquidstaking/types"
)

var _ stakingtypes.MovedStakeSettler = (*Keeper)(nil)

// settlementSequence keys the departed-stake entry for stake that leaves a
// validator while a slash is settled, apart from any movement page.
const settlementSequence = stdmath.MaxUint64

// addDeparted records stake that left a validator in this block without a
// native record. It stays liable there for one unbonding period.
func (k *Keeper) addDeparted(ctx sdk.Context, source string, sequence uint64, amount math.Int) error {
	if !amount.IsPositive() {
		return nil
	}
	key := newDepartedKey(source, ctx.BlockHeight(), sequence)
	entry, err := k.Departed.Get(ctx, key)
	switch {
	case errors.Is(err, collections.ErrNotFound):
		unbonding, err := k.staking.UnbondingTime(ctx)
		if err != nil {
			return err
		}
		entry = types.DepartedEntry{
			Validator: source, CreationHeight: ctx.BlockHeight(), Sequence: sequence, CreationTime: ctx.BlockTime(),
			InitialBalance: math.ZeroInt(), RemainingBalance: math.ZeroInt(), ExpiryTime: ctx.BlockTime().Add(unbonding),
		}
	case err != nil:
		return err
	}
	base, _, err := k.arrivalBase(ctx, source)
	if err != nil {
		return err
	}
	if entry.ArrivalUnits.IsNil() {
		entry.ArrivalUnits = math.ZeroInt()
	}
	entry.ArrivalUnits = entry.ArrivalUnits.Add(arrivalUnits(base, amount))
	entry.InitialBalance, entry.RemainingBalance = entry.InitialBalance.Add(amount), entry.RemainingBalance.Add(amount)
	if err := k.Departed.Set(ctx, key, entry); err != nil {
		return err
	}
	return k.adjust(ctx, func(a *types.Accounting) { a.DepartedStake = a.DepartedStake.Add(amount) })
}

// sharesToTake converts tokens the module takes from its delegation at a
// validator into shares. An amount that is all the delegation is worth takes
// all of its shares. Converting the amount instead can leave shares worth
// less than one unit behind: a position the module would follow for ever
// and could never move.
func (k *Keeper) sharesToTake(ctx context.Context, addr sdk.ValAddress, amount math.Int) (math.LegacyDec, error) {
	d, err := k.staking.GetDelegation(ctx, k.delegator, addr)
	if err != nil {
		return math.LegacyDec{}, err
	}
	v, err := k.staking.GetValidator(ctx, addr)
	if err != nil {
		return math.LegacyDec{}, err
	}
	if amount.IsPositive() && amount.Equal(v.TokensFromShares(d.Shares).TruncateInt()) {
		return d.Shares, nil
	}
	return k.staking.ValidateUnbondAmount(ctx, k.delegator, addr, amount)
}

// move redelegates amount from one validator to another without the native
// wait and records it at both ends: as an arrival at the destination and as
// departed stake, still liable, at the source. It returns the tokens moved.
//
// At a validator that was once slashed a share is worth less than a token,
// and an amount of a unit or two can convert to shares worth less than one
// unit. x/staking refuses to redelegate that. Nothing is moved then and no
// error is returned: a caller that could not move dust has not failed.
func (k *Keeper) move(ctx sdk.Context, src, dst sdk.ValAddress, amount math.Int, sequence uint64) (math.Int, error) {
	shares, err := k.sharesToTake(ctx, src, amount)
	if err != nil {
		return math.Int{}, err
	}
	// x/staking has already taken the shares when it finds them worth
	// nothing, so the attempt runs in a cache of its own.
	attempt, commit := ctx.CacheContext()
	moved, added, err := k.staking.InstantRedelegate(attempt, k.delegator, src, dst, shares)
	if errors.Is(err, stakingtypes.ErrTinyRedelegationAmount) {
		return math.ZeroInt(), nil
	}
	if err != nil {
		return math.Int{}, err
	}
	commit()
	if err := k.recordShares(ctx, src, shares.Neg()); err != nil {
		return math.Int{}, err
	}
	if err := k.recordShares(ctx, dst, added); err != nil {
		return math.Int{}, err
	}
	if err := k.addFlow(ctx, src, math.ZeroInt(), moved); err != nil {
		return math.Int{}, err
	}
	if err := k.addFlow(ctx, dst, moved, math.ZeroInt()); err != nil {
		return math.Int{}, err
	}
	if err := k.addArrival(ctx, dst, moved); err != nil {
		return math.Int{}, err
	}
	return moved, k.addDeparted(ctx, src.String(), sequence, moved)
}

// SettleMovedStake is called by x/staking while it slashes a validator,
// before any of the validator's stake is burned. The liability for an
// infraction belongs to the stake that was at the validator at the
// infraction height, and the module's stake there at that height is
//
//	its stake now - what it has added since + what has left since.
//
// Stake that left without a native record is charged here, less the stake
// that arrived: stake that came and went again was never liable. The charge
// is burned from the module's delegations, and x/staking deducts it from
// what the validator's other delegators pay. Arrived stake still at the
// validator is moved to other validators before the burn. Arrived stake
// that has since been undelegated is returned as the amount x/staking
// leaves out when it slashes the module's unbonding entries.
//
// It never fails the slash. If the settlement cannot be completed, nothing
// of it is kept, the module pauses with the reason, and the slash proceeds
// as it would without this module.
func (k *Keeper) SettleMovedStake(
	goCtx context.Context, valAddr sdk.ValAddress, infractionHeight int64, slashFactor math.LegacyDec, infraction stakingtypes.Infraction,
) (charged, exemptUnbonding math.Int, err error) {
	ctx := sdk.UnwrapSDKContext(goCtx)
	failed := func(reason string) {
		charged, exemptUnbonding, err = math.ZeroInt(), math.ZeroInt(), nil
		if pauseErr := k.setPause(ctx, "moved stake could not be settled for a slash of "+valAddr.String()+": "+reason); pauseErr != nil {
			k.Logger(ctx).Error("cannot record the pause", "error", pauseErr)
		}
	}
	defer func() {
		if r := recover(); r != nil {
			failed(fmt.Sprintf("panic: %v", r))
		}
	}()
	cache, commit := ctx.CacheContext()
	charged, exemptUnbonding, settleErr := k.settleMoved(cache, valAddr, infractionHeight, slashFactor, infraction)
	if settleErr != nil {
		failed(settleErr.Error())
		return charged, exemptUnbonding, nil
	}
	commit()
	return charged, exemptUnbonding, nil
}

func (k *Keeper) settleMoved(
	ctx sdk.Context, valAddr sdk.ValAddress, infractionHeight int64, slashFactor math.LegacyDec, infraction stakingtypes.Infraction,
) (math.Int, math.Int, error) {
	zero := math.ZeroInt()
	if err := k.faultAt("settle:moved"); err != nil {
		return zero, zero, err
	}
	source := valAddr.String()
	// One settlement per validator, infraction height and reason.
	chargeKey := collections.Join(source, collections.Join(infractionHeight, int64(infraction)))
	if has, err := k.Charged.Has(ctx, chargeKey); err != nil || has {
		return zero, zero, err
	}
	now := ctx.BlockTime()

	arrivedUnits, base, err := k.arrivedSince(ctx, valAddr, infractionHeight)
	if err != nil {
		return zero, zero, err
	}
	// What the arrived stake is worth now, after the slashes since.
	arrived := base.Scale.MulInt(arrivedUnits).TruncateInt()
	type liable struct {
		key   departedKey
		entry types.DepartedEntry
	}
	var entries []liable
	departed := zero
	if err := k.Departed.Walk(ctx, collections.NewPrefixedPairRange[string, collections.Pair[int64, uint64]](source),
		func(key departedKey, e types.DepartedEntry) (bool, error) {
			// Stake that left before the infraction was not there to commit
			// it, and an expired entry is no longer liable.
			if e.CreationHeight >= infractionHeight && e.ExpiryTime.After(now) {
				entries = append(entries, liable{key, e})
				departed = departed.Add(e.InitialBalance)
			}
			return false, nil
		}); err != nil {
		return zero, zero, err
	}
	if arrived.IsZero() && departed.IsZero() {
		return zero, zero, nil
	}

	// Arrived stake first cancels departed stake, oldest entry first. What
	// is left of each entry pays the slash factor on what first left, as
	// far as its remaining balance goes. The two are compared in the units
	// of the arrival record, which a slash does not change: stake that
	// came and went cancels in full, although a slash since then has made
	// a unit worth less than the amount that left.
	exemptUnits := arrivedUnits
	charged, owed := zero, zero
	for _, l := range entries {
		e := l.entry
		units := e.ArrivalUnits
		if units.IsNil() || !units.IsPositive() || e.CreationHeight < base.FloorHeight {
			// The entry is older than the arrival record: compare it at
			// what a unit is worth now.
			units = arrivalUnits(base, e.InitialBalance)
		}
		skip := math.MinInt(exemptUnits, units)
		exemptUnits = exemptUnits.Sub(skip)
		liable := e.InitialBalance
		if skip.IsPositive() {
			liable = e.InitialBalance.Mul(units.Sub(skip)).Quo(units)
		}
		charge := slashFactor.MulInt(liable).TruncateInt()
		pay := math.MinInt(charge, e.RemainingBalance)
		charged, owed = charged.Add(charge), owed.Add(pay)
		if !pay.IsPositive() {
			continue
		}
		e.RemainingBalance = e.RemainingBalance.Sub(pay)
		if err := k.Departed.Set(ctx, l.key, e); err != nil {
			return zero, zero, err
		}
	}
	if owed.IsPositive() {
		if err := k.adjust(ctx, func(a *types.Accounting) { a.DepartedStake = a.DepartedStake.Sub(owed) }); err != nil {
			return zero, zero, err
		}
	}

	// Arrived stake that is still here leaves before the burn.
	exempt := base.Scale.MulInt(exemptUnits).TruncateInt()
	b, err := k.readBacking(ctx)
	if err != nil {
		return zero, zero, err
	}
	want := math.MinInt(exempt, b.byValidator(valAddr))
	exempt = exempt.Sub(want)
	sheltered := zero
	if want.IsPositive() {
		if sheltered, err = k.shelter(ctx, valAddr, want, b); err != nil {
			return zero, zero, err
		}
	}

	// The rest of it can only be in the module's unbonding entries.
	unbonding, err := k.unbondingSince(ctx, valAddr, infractionHeight)
	if err != nil {
		return zero, zero, err
	}
	exemptUnbonding := math.MinInt(exempt, unbonding)

	// Burn the charge from the module's delegations to other validators,
	// in validator-address order. The path the stake took is not tracked.
	// Nothing is burned at the slashed validator: its tokens are about to
	// be burned in proportion, and taking the module's stake out first
	// would leave more of that for its other delegators. What the other
	// delegations cannot cover is not collected, as x/staking does not
	// collect what a redelegation's destination can no longer cover. What
	// is burned at a validator leaves it without a native record, like a
	// move, and stays liable there.
	burned := zero
	if owed.IsPositive() {
		if b, err = k.readBacking(ctx); err != nil {
			return zero, zero, err
		}
		left := owed
		for _, p := range b.positions {
			take := math.MinInt(left, p.tokens)
			if !take.IsPositive() || bytes.Equal(p.addr, valAddr) {
				continue
			}
			got, shares, err := k.staking.BurnDelegation(ctx, k.delegator, p.addr, take)
			if err != nil {
				return zero, zero, err
			}
			if err := k.recordShares(ctx, p.addr, shares.Neg()); err != nil {
				return zero, zero, err
			}
			if err := k.addDeparted(ctx, p.addr.String(), settlementSequence, got); err != nil {
				return zero, zero, err
			}
			left, burned = left.Sub(got), burned.Add(got)
		}
		if left.GT(math.NewInt(int64(len(b.positions)))) {
			k.Logger(ctx).Error("the module's delegations did not cover a departed-stake charge", "validator", source, "short", left.String())
		}
	}

	period, err := k.staking.UnbondingTime(ctx)
	if err != nil {
		return zero, zero, err
	}
	if err := k.Charged.Set(ctx, chargeKey, types.ChargedInfraction{
		Validator: source, InfractionHeight: infractionHeight, Reason: int32(infraction), ExpiryTime: now.Add(period),
		Charged: charged, Burned: burned, Arrived: arrived, Departed: departed,
		Sheltered: sheltered, Unsheltered: want.Sub(sheltered), UnbondingExempt: exemptUnbonding,
	}); err != nil {
		return zero, zero, err
	}
	ctx.EventManager().EmitEvent(sdk.NewEvent("liquidstaking_moved_stake_settled",
		sdk.NewAttribute("validator", source), sdk.NewAttribute("infraction_height", fmt.Sprint(infractionHeight)),
		sdk.NewAttribute("arrived", arrived.String()), sdk.NewAttribute("departed", departed.String()),
		sdk.NewAttribute("charged", charged.String()), sdk.NewAttribute("burned", burned.String()),
		sdk.NewAttribute("sheltered", sheltered.String()), sdk.NewAttribute("unbonding_exempt", exemptUnbonding.String())))
	return charged, exemptUnbonding, nil
}

// shelter moves up to amount of the module's stake away from a validator
// that is about to be slashed, to the eligible validators furthest below
// their targets and within their ceilings. Like a deposit it uses at most
// max_deposit_targets of them, so one slash cannot cause a move for every
// validator on the roster. It returns what it moved, which is less than
// amount when those validators cannot take it all.
func (k *Keeper) shelter(ctx sdk.Context, from sdk.ValAddress, amount math.Int, b backing) (math.Int, error) {
	moved := math.ZeroInt()
	epoch, err := k.Epoch.Get(ctx)
	if err != nil {
		return moved, err
	}
	routing, err := k.readPlan(ctx, epoch, b)
	if err != nil {
		return moved, err
	}
	slots, _ := routing.slots(b.floor, b)
	var others []slot
	for _, s := range byDeficit(slots) {
		if !bytes.Equal(s.addr, from) {
			others = append(others, s)
		}
	}
	params, err := k.Params.Get(ctx)
	if err != nil {
		return moved, err
	}
	if uint32(len(others)) > params.MaxDepositTargets {
		others = others[:params.MaxDepositTargets]
	}
	v, err := k.staking.GetValidator(ctx, from)
	if err != nil {
		return moved, err
	}
	// Leaving a bonded validator for another keeps the bonded total.
	plan, _, err := planCompound(amount, others, routing.limits.headroom(b.floor, !v.IsBonded()))
	if errors.Is(err, types.ErrNoEligible) {
		return moved, nil
	}
	if err != nil {
		return moved, err
	}
	for _, a := range plan {
		dst, err := k.staking.GetValidator(ctx, a.addr)
		if err != nil {
			return moved, err
		}
		if routing.gates.refuse(dst, routing.gates.size) != "" {
			continue
		}
		got, err := k.move(ctx, from, a.addr, a.amount, settlementSequence)
		if err != nil {
			return moved, err
		}
		moved = moved.Add(got)
	}
	return moved, nil
}

// unbondingSince is what the module began undelegating from a validator at
// or after height and x/staking can still slash.
func (k *Keeper) unbondingSince(ctx sdk.Context, addr sdk.ValAddress, height int64) (math.Int, error) {
	total := math.ZeroInt()
	ubd, err := k.staking.GetUnbondingDelegation(ctx, k.delegator, addr)
	if errors.Is(err, stakingtypes.ErrNoUnbondingDelegation) {
		return total, nil
	}
	if err != nil {
		return total, err
	}
	for _, e := range ubd.Entries {
		if e.CreationHeight >= height && (!e.IsMature(ctx.BlockTime()) || e.OnHold()) {
			total = total.Add(e.InitialBalance)
		}
	}
	return total, nil
}
