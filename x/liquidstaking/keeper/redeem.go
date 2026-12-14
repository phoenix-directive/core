package keeper

import (
	"errors"

	"cosmossdk.io/collections"
	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/terra-money/core/v2/x/liquidstaking/types"
)

func (k *Keeper) openBatch(ctx sdk.Context) (types.Batch, error) {
	id, err := k.OpenBatchID.Get(ctx)
	if err != nil {
		return types.Batch{}, err
	}
	return k.Batches.Get(ctx, id)
}

func newRecord(batch uint64, recipient sdk.AccAddress, shares math.Int) types.RedemptionRecord {
	return types.RedemptionRecord{
		BatchId: batch, Recipient: recipient.String(), Shares: shares,
		PrincipalStart: math.ZeroInt(), PrincipalEnd: math.ZeroInt(), PaidAmount: math.ZeroInt(),
	}
}

// addToRecord merges shares into the recipient's record in a batch.
func (k *Keeper) addToRecord(ctx sdk.Context, batch uint64, recipient sdk.AccAddress, shares math.Int) error {
	key := collections.Join(batch, []byte(recipient))
	record, err := k.Records.Get(ctx, key)
	switch {
	case errors.Is(err, collections.ErrNotFound):
		record = newRecord(batch, recipient, shares)
		if err := k.Recipients.Set(ctx, collections.Join([]byte(recipient), batch)); err != nil {
			return err
		}
	case err != nil:
		return err
	default:
		record.Shares = record.Shares.Add(shares)
	}
	return k.Records.Set(ctx, key, record)
}

func (k *Keeper) removeRecord(ctx sdk.Context, batch uint64, recipient sdk.AccAddress) error {
	if err := k.Records.Remove(ctx, collections.Join(batch, []byte(recipient))); err != nil {
		return err
	}
	return k.Recipients.Remove(ctx, collections.Join([]byte(recipient), batch))
}

// Redeem escrows shares into the open batch under the recipient's record.
// The shares keep earning rewards and bearing losses until the batch closes.
func (k *Keeper) Redeem(ctx sdk.Context, holder, recipient sdk.AccAddress, shares math.Int) (uint64, error) {
	if shares.IsNil() || !shares.IsPositive() {
		return 0, types.ErrInvalidAmount.Wrap("shares must be positive")
	}
	// A claim pays through the bank's blocked-recipient check. Refuse a
	// recipient now that could never be paid.
	if err := sdk.VerifyAddressFormat(recipient); err != nil {
		return 0, types.ErrInvalidAmount.Wrapf("recipient: %s", err)
	}
	if k.bank.BlockedAddr(recipient) {
		return 0, types.ErrInvalidAmount.Wrapf("%s cannot receive funds", recipient)
	}
	cache, commit := ctx.CacheContext()
	batch, err := k.openBatch(cache)
	if err != nil {
		return 0, err
	}
	coins := sdk.NewCoins(sdk.NewCoin(types.ReceiptDenom, shares))
	if err := k.bank.SendCoinsFromAccountToModule(cache, holder, types.DelegatorAccount, coins); err != nil {
		return 0, err
	}
	if err := k.adjust(cache, func(a *types.Accounting) { a.EscrowedShares = a.EscrowedShares.Add(shares) }); err != nil {
		return 0, err
	}
	if err := k.addToRecord(cache, batch.Id, recipient, shares); err != nil {
		return 0, err
	}
	batch.Shares = batch.Shares.Add(shares)
	if err := k.Batches.Set(cache, batch.Id, batch); err != nil {
		return 0, err
	}
	cache.EventManager().EmitEvent(sdk.NewEvent("liquidstaking_redeem",
		sdk.NewAttribute("holder", holder.String()), sdk.NewAttribute("recipient", recipient.String()),
		sdk.NewAttribute("shares", shares.String()), sdk.NewAttribute("batch_id", math.NewIntFromUint64(batch.Id).String())))
	commit()
	return batch.Id, nil
}

// CancelRedeem returns queued shares to the record's recipient before the
// batch closes.
func (k *Keeper) CancelRedeem(ctx sdk.Context, recipient sdk.AccAddress, shares math.Int) error {
	if shares.IsNil() || !shares.IsPositive() {
		return types.ErrInvalidAmount.Wrap("shares must be positive")
	}
	cache, commit := ctx.CacheContext()
	batch, err := k.openBatch(cache)
	if err != nil {
		return err
	}
	key := collections.Join(batch.Id, []byte(recipient))
	record, err := k.Records.Get(cache, key)
	if errors.Is(err, collections.ErrNotFound) {
		return types.ErrNoRecord
	}
	if err != nil {
		return err
	}
	if record.Shares.LT(shares) {
		return types.ErrInsufficientShares.Wrapf("%s queued", record.Shares)
	}
	record.Shares = record.Shares.Sub(shares)
	if record.Shares.IsZero() {
		err = k.removeRecord(cache, batch.Id, recipient)
	} else {
		err = k.Records.Set(cache, key, record)
	}
	if err != nil {
		return err
	}
	batch.Shares = batch.Shares.Sub(shares)
	if err := k.Batches.Set(cache, batch.Id, batch); err != nil {
		return err
	}
	coins := sdk.NewCoins(sdk.NewCoin(types.ReceiptDenom, shares))
	if err := k.bank.SendCoinsFromModuleToAccount(cache, types.DelegatorAccount, recipient, coins); err != nil {
		return err
	}
	if err := k.adjust(cache, func(a *types.Accounting) { a.EscrowedShares = a.EscrowedShares.Sub(shares) }); err != nil {
		return err
	}
	cache.EventManager().EmitEvent(sdk.NewEvent("liquidstaking_cancel_redeem",
		sdk.NewAttribute("recipient", recipient.String()), sdk.NewAttribute("shares", shares.String()),
		sdk.NewAttribute("batch_id", math.NewIntFromUint64(batch.Id).String())))
	commit()
	return nil
}
