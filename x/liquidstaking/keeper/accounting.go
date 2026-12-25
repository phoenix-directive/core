package keeper

import (
	"context"
	"errors"
	"fmt"

	"cosmossdk.io/collections"
	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"

	"github.com/terra-money/core/v2/x/liquidstaking/types"
)

// maxPauseReason bounds the diagnostic stored with a pause.
const maxPauseReason = 512

// accounting returns the totals the module maintains from its own
// operations, or zeros when none are stored.
func (k *Keeper) accounting(ctx context.Context) (types.Accounting, error) {
	a, err := k.Accounting.Get(ctx)
	if errors.Is(err, collections.ErrNotFound) {
		return types.ZeroAccounting(), nil
	}
	return a, err
}

// adjust applies one change to the totals. No total may go negative.
func (k *Keeper) adjust(ctx context.Context, change func(*types.Accounting)) error {
	a, err := k.accounting(ctx)
	if err != nil {
		return err
	}
	change(&a)
	if a.Supply.IsNegative() || a.EscrowedShares.IsNegative() || a.LockedShares.IsNegative() || a.UnpaidProceeds.IsNegative() || a.DepartedStake.IsNegative() {
		return types.ErrInvariant.Wrap("an accounting total would be negative")
	}
	return k.Accounting.Set(ctx, a)
}

// validatorRate is the validator's tokens per delegator share. Only a slash
// lowers it: delegations and undelegations round in the validator's favor.
func (k *Keeper) validatorRate(ctx context.Context, addr sdk.ValAddress) (math.LegacyDec, error) {
	v, err := k.staking.GetValidator(ctx, addr)
	if err != nil {
		return math.LegacyDec{}, err
	}
	if !v.DelegatorShares.IsPositive() {
		return math.LegacyOneDec(), nil
	}
	return math.LegacyNewDecFromInt(v.Tokens).QuoTruncate(v.DelegatorShares), nil
}

// recordShares adds the shares one delegation or undelegation changed to the
// module's record of its position at a validator.
func (k *Keeper) recordShares(ctx context.Context, addr sdk.ValAddress, delta math.LegacyDec) error {
	key := addr.String()
	pos, err := k.Positions.Get(ctx, key)
	if errors.Is(err, collections.ErrNotFound) {
		rate, err := k.validatorRate(ctx, addr)
		if err != nil {
			return err
		}
		pos = types.Position{Validator: key, Shares: math.LegacyZeroDec(), Rate: rate}
	} else if err != nil {
		return err
	}
	pos.Shares = pos.Shares.Add(delta)
	switch {
	case pos.Shares.IsNegative():
		return types.ErrInvariant.Wrapf("recorded shares at %s would be negative", key)
	case pos.Shares.IsZero():
		return k.Positions.Remove(ctx, key)
	}
	return k.Positions.Set(ctx, key, pos)
}

// checkInvariants compares the bank and staking state with the module's own
// records. Its cost follows the tracked positions and pending entries, never
// the history of receipts or claims. It also absorbs explained slashes into
// the records, so a caller that only asks the question runs it in a cache it
// discards.
func (k *Keeper) checkInvariants(ctx context.Context) error {
	broken := func(format string, args ...any) error {
		return types.ErrInvariant.Wrapf(format, args...)
	}
	acc, err := k.accounting(ctx)
	if err != nil {
		return err
	}
	// A holder may burn receipts, so the bank supply may be below what the
	// module issued. It may never be above.
	supply := k.Supply(ctx).Amount
	if supply.GT(acc.Supply) {
		return broken("receipt supply is %s; the module issued %s", supply, acc.Supply)
	}
	owed := acc.EscrowedShares.Add(acc.LockedShares)
	if held := k.bank.GetBalance(ctx, k.delegator, types.ReceiptDenom).Amount; held.LT(owed) {
		return broken("the module holds %s shares; %s are escrowed or locked", held, owed)
	}
	denom, err := k.staking.BondDenom(ctx)
	if err != nil {
		return err
	}
	if cash := k.bank.GetBalance(ctx, k.claims, denom).Amount; cash.LT(acc.UnpaidProceeds) {
		return broken("the claims account holds %s; %s of proceeds are unpaid", cash, acc.UnpaidProceeds)
	}

	// Every delegation matches its record, and its value per share has
	// fallen only where a slash was recorded.
	delegations, err := k.staking.GetAllDelegatorDelegations(ctx, k.delegator)
	if err != nil {
		return err
	}
	for _, d := range delegations {
		pos, err := k.Positions.Get(ctx, d.ValidatorAddress)
		if errors.Is(err, collections.ErrNotFound) {
			return broken("the delegation at %s has no module record", d.ValidatorAddress)
		} else if err != nil {
			return err
		}
		if !pos.Shares.Equal(d.Shares) {
			return broken("the delegation at %s is %s shares; the module recorded %s", d.ValidatorAddress, d.Shares, pos.Shares)
		}
		addr, err := sdk.ValAddressFromBech32(d.ValidatorAddress)
		if err != nil {
			return err
		}
		rate, err := k.validatorRate(ctx, addr)
		if err != nil {
			return err
		}
		// x/staking rounds shares at the eighteenth decimal, so at a
		// validator that was once slashed any delegation can move the
		// tokens per share by that much, and a position emptied to dust
		// can lose all of it. Only a fall worth more than one unit of the
		// position is a loss.
		if rate.LT(pos.Rate) && pos.Rate.Sub(rate).Mul(d.Shares).GT(math.LegacyOneDec()) {
			slashed, err := k.Slashed.Has(ctx, d.ValidatorAddress)
			if err != nil {
				return err
			}
			if !slashed {
				return broken("value per share at %s fell from %s to %s with no slash recorded", d.ValidatorAddress, pos.Rate, rate)
			}
		}
		if !rate.Equal(pos.Rate) {
			pos.Rate = rate
			if err := k.Positions.Set(ctx, d.ValidatorAddress, pos); err != nil {
				return err
			}
		}
	}
	recorded := 0
	if err := k.Positions.Walk(ctx, nil, func(string, types.Position) (bool, error) {
		recorded++
		return false, nil
	}); err != nil {
		return err
	}
	if recorded != len(delegations) {
		return broken("the module records %d positions; x/staking holds %d", recorded, len(delegations))
	}
	if supply.IsZero() && len(delegations) > 0 {
		return broken("supply is zero and the module holds %d delegations", len(delegations))
	}
	if err := k.Slashed.Clear(ctx, nil); err != nil {
		return err
	}

	// Every unbonding entry x/staking holds for the module is queued here,
	// and every queued entry is still held there.
	held := make(map[uint64]bool)
	unbonding, err := k.staking.GetAllUnbondingDelegations(ctx, k.delegator)
	if err != nil {
		return err
	}
	for _, ubd := range unbonding {
		for _, e := range ubd.Entries {
			held[e.UnbondingId] = true
		}
	}
	queued := 0
	if err := k.Entries.Walk(ctx, nil, func(id uint64, _ types.UnbondingEntry) (bool, error) {
		queued++
		if !held[id] {
			return true, broken("x/staking does not hold queued unbonding entry %d", id)
		}
		return false, nil
	}); err != nil {
		return err
	}
	if queued != len(held) {
		return broken("x/staking holds %d unbonding entries for the module; %d are queued", len(held), queued)
	}

	// The departed-stake total is the remaining balance of the entries, each
	// no larger than what first left.
	departed := math.ZeroInt()
	if err := k.Departed.Walk(ctx, nil, func(_ departedKey, e types.DepartedEntry) (bool, error) {
		if e.RemainingBalance.IsNegative() || e.RemainingBalance.GT(e.InitialBalance) {
			return true, broken("departed entry at %s height %d holds %s of %s", e.Validator, e.CreationHeight, e.RemainingBalance, e.InitialBalance)
		}
		departed = departed.Add(e.RemainingBalance)
		return false, nil
	}); err != nil {
		return err
	}
	if !departed.Equal(acc.DepartedStake) {
		return broken("departed entries hold %s; the module recorded %s", departed, acc.DepartedStake)
	}
	return nil
}

// preflight refuses an operation while the module is paused or the current
// state fails the invariants. It writes nothing: a failing transaction could
// not keep a pause anyway, and the block-level check records it.
func (k *Keeper) preflight(ctx sdk.Context) error {
	pause, err := k.pauseState(ctx)
	if err != nil {
		return err
	}
	if pause.Paused {
		return types.ErrPaused.Wrap(pause.Reason)
	}
	cache, _ := ctx.CacheContext()
	return k.checkInvariants(cache)
}

// runInvariantCheck is the block-level check. It runs on committed state in
// its own cache under a gas meter with panic recovery. A check that fails,
// panics or runs out of gas commits nothing of its own; the pause and its
// diagnostic are then written separately.
func (k *Keeper) runInvariantCheck(ctx sdk.Context) {
	params, err := k.Params.Get(ctx)
	if err != nil {
		k.Logger(ctx).Error("cannot read the parameters", "error", err)
		return
	}
	res := k.runStep(ctx, types.StepInvariants, params.BoundaryStepGas, func(c sdk.Context) error {
		return k.checkInvariants(c)
	})
	if res.Ok {
		return
	}
	if err := k.setPause(ctx, "invariant check failed: "+res.Reason); err != nil {
		k.Logger(ctx).Error("cannot record the pause", "error", err)
	}
}

// ClearPause lifts the pause. Only the authority may call it, and it fails
// while the invariants do not pass.
func (k *Keeper) ClearPause(ctx sdk.Context) error {
	pause, err := k.pauseState(ctx)
	if err != nil {
		return err
	}
	if !pause.Paused {
		return nil
	}
	if err := k.checkInvariants(ctx); err != nil {
		return err
	}
	if err := k.Pause.Remove(ctx); err != nil {
		return err
	}
	ctx.EventManager().EmitEvent(sdk.NewEvent("liquidstaking_pause_cleared",
		sdk.NewAttribute("reason", pause.Reason), sdk.NewAttribute("paused_height", fmt.Sprint(pause.Height))))
	return nil
}

// Hooks records slashes of validators the module delegates to, so that an
// ordinary slash explains the fall in value the invariant check then sees.
type Hooks struct{ k *Keeper }

var _ stakingtypes.StakingHooks = Hooks{}

// Hooks returns the module's staking hooks.
func (k *Keeper) Hooks() Hooks { return Hooks{k} }

// BeforeValidatorSlashed never fails: an error here would stop the slash.
func (h Hooks) BeforeValidatorSlashed(ctx context.Context, valAddr sdk.ValAddress, fraction math.LegacyDec) error {
	key := valAddr.String()
	// Stake that arrived before this slash is smaller than its record now.
	if err := h.k.scaleArrivals(ctx, key, fraction, sdk.UnwrapSDKContext(ctx).BlockHeight()); err != nil {
		h.k.Logger(ctx).Error("cannot scale the arrival records", "validator", key, "error", err)
	}
	if has, err := h.k.Positions.Has(ctx, key); err != nil || !has {
		return nil
	}
	if err := h.k.Slashed.Set(ctx, key); err != nil {
		h.k.Logger(ctx).Error("cannot record the slash", "validator", key, "error", err)
	}
	return nil
}

func (Hooks) AfterValidatorCreated(context.Context, sdk.ValAddress) error   { return nil }
func (Hooks) BeforeValidatorModified(context.Context, sdk.ValAddress) error { return nil }
func (Hooks) AfterValidatorRemoved(context.Context, sdk.ConsAddress, sdk.ValAddress) error {
	return nil
}

func (Hooks) AfterValidatorConsKeyUpdated(context.Context, sdk.ConsAddress, sdk.ConsAddress, sdk.ValAddress) error {
	return nil
}

func (Hooks) AfterValidatorBonded(context.Context, sdk.ConsAddress, sdk.ValAddress) error {
	return nil
}

func (Hooks) AfterValidatorBeginUnbonding(context.Context, sdk.ConsAddress, sdk.ValAddress) error {
	return nil
}

func (Hooks) BeforeDelegationCreated(context.Context, sdk.AccAddress, sdk.ValAddress) error {
	return nil
}

func (Hooks) BeforeDelegationSharesModified(context.Context, sdk.AccAddress, sdk.ValAddress) error {
	return nil
}

func (Hooks) BeforeDelegationRemoved(context.Context, sdk.AccAddress, sdk.ValAddress) error {
	return nil
}

func (Hooks) AfterDelegationModified(context.Context, sdk.AccAddress, sdk.ValAddress) error {
	return nil
}
func (Hooks) AfterUnbondingInitiated(context.Context, uint64) error { return nil }
