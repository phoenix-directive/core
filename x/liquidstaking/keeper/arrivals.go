package keeper

import (
	"context"
	"errors"

	"cosmossdk.io/collections"
	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/terra-money/core/v2/x/liquidstaking/types"
)

// arrivalPrune is how many expired entries one new arrival removes from the
// same validator, so a validator's entries cannot outgrow the blocks of one
// unbonding period.
const arrivalPrune = 2

// minArrivalScale is the scale below which a validator's earlier arrivals
// are dropped instead of scaled further. Only slashes that together took
// all but a millionth of a validator's tokens reach it.
var minArrivalScale = math.LegacyNewDecWithPrec(1, 6)

func (k *Keeper) arrivalBase(ctx context.Context, operator string) (types.ArrivalBase, bool, error) {
	base, err := k.ArrivalBases.Get(ctx, operator)
	if errors.Is(err, collections.ErrNotFound) {
		return types.ArrivalBase{Validator: operator, Cumulative: math.ZeroInt(), Scale: math.LegacyOneDec()}, false, nil
	}
	if base.Scale.IsNil() {
		base.Scale = math.LegacyOneDec()
	}
	return base, err == nil, err
}

// arrivedThrough is everything the module had added to the validator by the
// newest entry below height, or by the newest entry of all when height is
// nil. Without such an entry it is the base.
func (k *Keeper) arrivedThrough(ctx context.Context, base types.ArrivalBase, height *int64) (math.Int, error) {
	rng := collections.NewPrefixedPairRange[string, int64](base.Validator)
	if height != nil {
		rng = rng.EndExclusive(*height)
	}
	iter, err := k.Arrivals.Iterate(ctx, rng.Descending())
	if err != nil {
		return math.Int{}, err
	}
	defer iter.Close()
	if !iter.Valid() {
		return base.Cumulative, nil
	}
	entry, err := iter.Value()
	return entry.Cumulative, err
}

// arrivedSince is the stake the module added to the validator at or after
// height, in the units of its arrival record, with the base that converts
// them: a unit is worth base.Scale now. That stake was not at the validator
// for an infraction at that height.
//
// The answer is never too large. Every conversion rounds down, arrivals
// before the validator's floor are left out, and when entries at or after
// height have expired and been removed, what they held is left out as well.
func (k *Keeper) arrivedSince(ctx context.Context, addr sdk.ValAddress, height int64) (math.Int, types.ArrivalBase, error) {
	base, found, err := k.arrivalBase(ctx, addr.String())
	if err != nil || !found {
		return math.ZeroInt(), base, err
	}
	if base.FloorHeight > height {
		height = base.FloorHeight
	}
	total, err := k.arrivedThrough(ctx, base, nil)
	if err != nil {
		return math.Int{}, base, err
	}
	before, err := k.arrivedThrough(ctx, base, &height)
	if err != nil {
		return math.Int{}, base, err
	}
	return total.Sub(before), base, nil
}

// arrivalUnits converts an amount of stake at the validator into the units
// of its arrival record at the scale now in force.
func arrivalUnits(base types.ArrivalBase, amount math.Int) math.Int {
	return math.LegacyNewDecFromInt(amount).QuoTruncate(base.Scale).TruncateInt()
}

// addArrival records stake the module added to a validator in this block,
// by deposit, compounding or redelegation.
func (k *Keeper) addArrival(goCtx context.Context, addr sdk.ValAddress, amount math.Int) error {
	if !amount.IsPositive() {
		return nil
	}
	ctx := sdk.UnwrapSDKContext(goCtx)
	operator := addr.String()
	base, found, err := k.arrivalBase(ctx, operator)
	if err != nil {
		return err
	}
	key := collections.Join(operator, ctx.BlockHeight())
	entry, err := k.Arrivals.Get(ctx, key)
	switch {
	case errors.Is(err, collections.ErrNotFound):
		total, err := k.arrivedThrough(ctx, base, nil)
		if err != nil {
			return err
		}
		unbonding, err := k.staking.UnbondingTime(ctx)
		if err != nil {
			return err
		}
		entry = types.ArrivalEntry{
			Validator: operator, Height: ctx.BlockHeight(), Cumulative: total, ExpiryTime: ctx.BlockTime().Add(unbonding),
		}
	case err != nil:
		return err
	}
	entry.Cumulative = entry.Cumulative.Add(arrivalUnits(base, amount))
	if err := k.Arrivals.Set(ctx, key, entry); err != nil {
		return err
	}

	// Remove the oldest expired entries and carry their total in the base.
	iter, err := k.Arrivals.Iterate(ctx, collections.NewPrefixedPairRange[string, int64](operator).EndExclusive(ctx.BlockHeight()))
	if err != nil {
		return err
	}
	var expired []types.ArrivalEntry
	for ; iter.Valid() && len(expired) < arrivalPrune; iter.Next() {
		old, err := iter.Value()
		if err != nil {
			iter.Close()
			return err
		}
		if old.ExpiryTime.After(ctx.BlockTime()) {
			break
		}
		expired = append(expired, old)
	}
	iter.Close()
	for _, old := range expired {
		if err := k.Arrivals.Remove(ctx, collections.Join(operator, old.Height)); err != nil {
			return err
		}
		base.Cumulative = old.Cumulative
	}
	if !found || len(expired) > 0 {
		return k.ArrivalBases.Set(ctx, operator, base)
	}
	return nil
}

// scaleArrivals applies a slash that burns fraction of the validator's
// tokens to the record of what the module added there before it. The stake
// those arrivals brought is now worth that much less.
func (k *Keeper) scaleArrivals(ctx context.Context, operator string, fraction math.LegacyDec, height int64) error {
	base, found, err := k.arrivalBase(ctx, operator)
	if err != nil || !found || fraction.IsNil() || !fraction.IsPositive() {
		return err
	}
	base.Scale = base.Scale.MulTruncate(math.LegacyOneDec().Sub(fraction))
	if base.Scale.LT(minArrivalScale) {
		// Next to nothing is left of the earlier arrivals: drop them.
		base.FloorHeight, base.Scale = height+1, math.LegacyOneDec()
	}
	return k.ArrivalBases.Set(ctx, operator, base)
}
