package keeper

import (
	"errors"
	"fmt"

	"cosmossdk.io/collections"
	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/terra-money/core/v2/x/liquidstaking/types"
)

// completeMatured completes every module-owned unbonding entry whose time
// has come. Each entry runs in its own cache. A failed entry commits
// nothing, stays queued and is retried; it never blocks another entry or an
// ordinary delegator, whose entries x/staking completes by its own path.
func (k *Keeper) completeMatured(ctx sdk.Context) {
	params, err := k.Params.Get(ctx)
	if err != nil {
		return
	}
	due := collections.NewPrefixUntilPairRange[int64, uint64](ctx.BlockTime().UnixNano())
	iter, err := k.EntryQueue.Iterate(ctx, due)
	if err != nil {
		k.Logger(ctx).Error("cannot read the completion queue", "error", err)
		return
	}
	keys, err := iter.Keys()
	if err != nil {
		k.Logger(ctx).Error("cannot read the completion queue", "error", err)
		return
	}
	for _, key := range keys {
		entry, err := k.Entries.Get(ctx, key.K2())
		if err != nil {
			k.Logger(ctx).Error("queued entry has no record", "unbonding_id", key.K2(), "error", err)
			continue
		}
		if entry.NextAttemptHeight > ctx.BlockHeight() {
			continue
		}
		err = k.tryComplete(ctx, entry)
		if err == nil {
			continue
		}
		// Record the failure outside the discarded cache. The queue entry is
		// untouched, so the trigger is never lost.
		entry.Attempts++
		entry.LastError = err.Error()
		entry.NextAttemptHeight = ctx.BlockHeight() + 1
		if entry.Attempts >= params.CompletionRetryThreshold {
			entry.NextAttemptHeight = ctx.BlockHeight() + int64(params.CompletionRetryInterval)
		}
		if setErr := k.Entries.Set(ctx, entry.UnbondingId, entry); setErr != nil {
			k.Logger(ctx).Error("cannot record a failed completion", "unbonding_id", entry.UnbondingId, "error", setErr)
		}
		if errors.Is(err, types.ErrCompletionConflict) {
			if pauseErr := k.setPause(ctx, fmt.Sprintf("completion conflict on unbonding entry %d: %s", entry.UnbondingId, err)); pauseErr != nil {
				k.Logger(ctx).Error("cannot record the pause", "error", pauseErr)
			}
		}
		ctx.EventManager().EmitEvent(sdk.NewEvent("liquidstaking_completion_failed",
			sdk.NewAttribute("unbonding_id", math.NewIntFromUint64(entry.UnbondingId).String()),
			sdk.NewAttribute("attempts", math.NewIntFromUint64(uint64(entry.Attempts)).String()),
			sdk.NewAttribute("reason", entry.LastError)))
	}
}

// tryComplete runs one completion in a cache and commits it only if every
// part succeeded. A panic is treated as a failure of that entry.
func (k *Keeper) tryComplete(ctx sdk.Context, entry types.UnbondingEntry) (err error) {
	cache, commit := ctx.CacheContext()
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	if err := k.completeEntry(cache, entry); err != nil {
		return err
	}
	commit()
	return nil
}

// completeEntry releases the hold so x/staking pays the entry, moves the
// coins to the claims account, writes the receipt keyed by unbonding ID and
// credits the batch. The receipt makes the step idempotent: an identical
// duplicate changes nothing and a conflicting one is an invariant failure.
func (k *Keeper) completeEntry(ctx sdk.Context, entry types.UnbondingEntry) error {
	queueKey := collections.Join(entry.CompletionTime.UnixNano(), entry.UnbondingId)
	if prior, err := k.Receipts.Get(ctx, entry.UnbondingId); err == nil {
		if prior.BatchId != entry.BatchId || prior.Validator != entry.Validator || prior.CreationHeight != entry.CreationHeight {
			return types.ErrCompletionConflict.Wrapf("receipt names batch %d, validator %s, height %d", prior.BatchId, prior.Validator, prior.CreationHeight)
		}
		// Already credited. Only the stale queue entry remains to remove.
		if err := k.Entries.Remove(ctx, entry.UnbondingId); err != nil {
			return err
		}
		return k.EntryQueue.Remove(ctx, queueKey)
	} else if !errors.Is(err, collections.ErrNotFound) {
		return err
	}

	ubd, err := k.staking.GetUnbondingDelegationByUnbondingID(ctx, entry.UnbondingId)
	if err != nil {
		return err
	}
	if ubd.DelegatorAddress != k.delegator.String() || ubd.ValidatorAddress != entry.Validator {
		return types.ErrCompletionConflict.Wrapf("entry belongs to %s at %s", ubd.DelegatorAddress, ubd.ValidatorAddress)
	}
	balance, found := math.ZeroInt(), false
	for _, e := range ubd.Entries {
		if e.UnbondingId == entry.UnbondingId {
			if e.CreationHeight != entry.CreationHeight {
				return types.ErrCompletionConflict.Wrapf("entry was created at height %d", e.CreationHeight)
			}
			balance, found = e.Balance, true
		}
	}
	if !found {
		return types.ErrCompletionConflict.Wrap("x/staking no longer holds the entry")
	}

	denom, err := k.staking.BondDenom(ctx)
	if err != nil {
		return err
	}
	cashBefore := k.bank.GetBalance(ctx, k.delegator, denom).Amount
	if err := k.staking.UnbondingCanComplete(ctx, entry.UnbondingId); err != nil {
		return err
	}
	if paid := k.bank.GetBalance(ctx, k.delegator, denom).Amount.Sub(cashBefore); !paid.Equal(balance) {
		return types.ErrPostcondition.Wrapf("x/staking paid %s for an entry of %s", paid, balance)
	}
	if err := k.faultAt("completion:after-transfer"); err != nil {
		return err
	}
	if balance.IsPositive() {
		if err := k.bank.SendCoinsFromModuleToModule(ctx, types.DelegatorAccount, types.ClaimsAccount, sdk.NewCoins(sdk.NewCoin(denom, balance))); err != nil {
			return err
		}
		if err := k.adjust(ctx, func(a *types.Accounting) { a.UnpaidProceeds = a.UnpaidProceeds.Add(balance) }); err != nil {
			return err
		}
	}
	receipt := types.CompletionReceipt{
		UnbondingId: entry.UnbondingId, BatchId: entry.BatchId, Validator: entry.Validator,
		CreationHeight: entry.CreationHeight, Balance: balance, Height: ctx.BlockHeight(),
	}
	if err := k.Receipts.Set(ctx, receipt.UnbondingId, receipt); err != nil {
		return err
	}
	batch, err := k.Batches.Get(ctx, entry.BatchId)
	if err != nil {
		return err
	}
	if batch.Status != types.BATCH_STATUS_UNBONDING || batch.PendingEntries == 0 {
		return types.ErrCompletionConflict.Wrapf("batch %d is not waiting for an entry", batch.Id)
	}
	batch.Proceeds = batch.Proceeds.Add(balance)
	batch.PendingEntries--
	if batch.PendingEntries == 0 {
		batch.Status = types.BATCH_STATUS_CLAIMABLE
	}
	if err := k.Batches.Set(ctx, batch.Id, batch); err != nil {
		return err
	}
	if err := k.Entries.Remove(ctx, entry.UnbondingId); err != nil {
		return err
	}
	if err := k.EntryQueue.Remove(ctx, queueKey); err != nil {
		return err
	}
	ctx.EventManager().EmitEvent(sdk.NewEvent("liquidstaking_complete",
		sdk.NewAttribute("unbonding_id", math.NewIntFromUint64(entry.UnbondingId).String()),
		sdk.NewAttribute("batch_id", math.NewIntFromUint64(entry.BatchId).String()),
		sdk.NewAttribute("validator", entry.Validator),
		sdk.NewAttribute("balance", balance.String())))
	return nil
}
