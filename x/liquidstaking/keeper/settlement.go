package keeper

import (
	"context"
	"errors"
	"time"

	"cosmossdk.io/collections"
	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"

	"github.com/terra-money/core/v2/x/liquidstaking/types"
)

// EpochLength is ceil(unbonding_time / max_entries). With one undelegation
// per validator per epoch, a pair then never reaches the native entry limit.
func (k *Keeper) EpochLength(ctx context.Context) (time.Duration, error) {
	unbonding, err := k.staking.UnbondingTime(ctx)
	if err != nil {
		return 0, err
	}
	entries, err := k.staking.MaxEntries(ctx)
	if err != nil {
		return 0, err
	}
	if entries == 0 || unbonding <= 0 {
		return 0, errors.New("staking parameters give no epoch length")
	}
	n := time.Duration(entries)
	return (unbonding + n - 1) / n, nil
}

func (k *Keeper) settlementState(ctx context.Context) (types.SettlementState, bool, error) {
	s, err := k.Settlement.Get(ctx)
	if errors.Is(err, collections.ErrNotFound) {
		return types.SettlementState{}, false, nil
	}
	return s, err == nil, err
}

// delegate moves amount from the delegator account's balance into a
// delegation, after rechecking that the validator may receive it.
func (k *Keeper) delegate(ctx context.Context, plan []allocation) error {
	for _, a := range plan {
		if !a.amount.IsPositive() {
			continue
		}
		v, err := k.staking.GetValidator(ctx, a.addr)
		if err != nil {
			return err
		}
		if !v.IsBonded() || v.IsJailed() || v.InvalidExRate() {
			return types.ErrNoEligible.Wrapf("validator %s cannot receive stake", a.addr)
		}
		if err := k.faultAt("delegate"); err != nil {
			return err
		}
		added, err := k.staking.Delegate(ctx, k.delegator, a.amount, stakingtypes.Unbonded, v, true)
		if err != nil {
			return err
		}
		if err := k.recordShares(ctx, a.addr, added); err != nil {
			return err
		}
		if err := k.addFlow(ctx, a.addr, a.amount, math.ZeroInt()); err != nil {
			return err
		}
		if err := k.addArrival(ctx, a.addr, a.amount); err != nil {
			return err
		}
	}
	return nil
}

func toValidatorAmounts(plan []allocation) []types.ValidatorAmount {
	out := make([]types.ValidatorAmount, 0, len(plan))
	for _, a := range plan {
		out = append(out, types.ValidatorAmount{Validator: a.addr.String(), Amount: a.amount})
	}
	return out
}

func (k *Keeper) recordCheckpoint(ctx sdk.Context, cp types.Checkpoint) (types.Checkpoint, error) {
	state, _, err := k.settlementState(ctx)
	if err != nil {
		return cp, err
	}
	cp.Id = state.LastCheckpoint + 1
	cp.Height = ctx.BlockHeight()
	cp.Time = ctx.BlockTime()
	if err := k.Checkpoints.Set(ctx, cp.Id, cp); err != nil {
		return cp, err
	}
	return cp, k.Settlement.Set(ctx, types.SettlementState{LastTime: cp.Time, LastHeight: cp.Height, LastCheckpoint: cp.Id})
}

// settle brings rewards into the price. It withdraws every delegation's
// pending rewards to the rewards account, delegates that account's whole
// bond-denom balance to the largest deficits and records a checkpoint.
//
// While supply is zero it does nothing and reports settled=false: backing
// without supply would make the bootstrap unavailable and every later
// deposit price to zero shares. The caller runs it inside a cache, so an
// error discards the withdrawals as well.
func (k *Keeper) settle(ctx sdk.Context, trigger string) (settled bool, err error) {
	supply := k.Supply(ctx).Amount
	if !supply.IsPositive() {
		return false, nil
	}
	if err := k.ensureWithdrawAddress(ctx); err != nil {
		return false, err
	}
	denom, err := k.staking.BondDenom(ctx)
	if err != nil {
		return false, err
	}
	before, err := k.readBacking(ctx)
	if err != nil {
		return false, err
	}
	cp := types.Checkpoint{Trigger: trigger, BackingBefore: before.floor, SupplyBefore: supply}
	for _, p := range before.positions {
		if err := k.faultAt("settle:withdraw"); err != nil {
			return false, err
		}
		coins, err := k.distr.WithdrawDelegationRewards(ctx, k.delegator, p.addr)
		if err != nil {
			return false, err
		}
		if amount := coins.AmountOf(denom); amount.IsPositive() {
			cp.Withdrawn = append(cp.Withdrawn, types.ValidatorAmount{Validator: p.addr.String(), Amount: amount})
		}
	}
	pending := k.bank.GetBalance(ctx, k.rewards, denom).Amount
	if pending.IsPositive() {
		epoch, err := k.Epoch.Get(ctx)
		if err != nil {
			return false, err
		}
		routing, err := k.readPlan(ctx, epoch, before)
		if err != nil {
			return false, err
		}
		budget := before.floor.Add(pending)
		slots, _ := routing.slots(budget, before)
		plan, held, err := planCompound(pending, slots, routing.limits.headroom(budget, true))
		if err != nil {
			return false, err
		}
		// Rewards no eligible validator can accept under the ceilings stay
		// in the rewards account. They are not backing until delegated.
		pending = pending.Sub(held)
		if pending.IsPositive() {
			if err := k.bank.SendCoinsFromModuleToModule(ctx, types.RewardsAccount, types.DelegatorAccount, sdk.NewCoins(sdk.NewCoin(denom, pending))); err != nil {
				return false, err
			}
			if err := k.delegate(ctx, plan); err != nil {
				return false, err
			}
			cp.Delegated = toValidatorAmounts(plan)
		}
	}
	after, err := k.readBacking(ctx)
	if err != nil {
		return false, err
	}
	// A settlement only adds backing. One base unit per delegation is allowed
	// for the share conversion x/staking applies.
	if after.floor.LT(before.floor.Add(pending).SubRaw(int64(len(cp.Delegated)))) {
		return false, types.ErrPostcondition.Wrapf("settlement left backing at %s, expected at least %s", after.floor, before.floor.Add(pending))
	}
	cp.BackingAfter, cp.SupplyAfter = after.floor, k.Supply(ctx).Amount
	if !cp.SupplyAfter.Equal(supply) {
		return false, types.ErrPostcondition.Wrap("settlement changed the supply")
	}
	if cp, err = k.recordCheckpoint(ctx, cp); err != nil {
		return false, err
	}
	ctx.EventManager().EmitEvent(sdk.NewEvent("liquidstaking_settle",
		sdk.NewAttribute("checkpoint", math.NewIntFromUint64(cp.Id).String()),
		sdk.NewAttribute("trigger", trigger),
		sdk.NewAttribute("delegated", pending.String()),
		sdk.NewAttribute("backing", cp.BackingAfter.String()),
		sdk.NewAttribute("supply", cp.SupplyAfter.String()),
	))
	return true, nil
}
