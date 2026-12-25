package keeper

import (
	"errors"

	"cosmossdk.io/collections"
	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/terra-money/core/v2/x/liquidstaking/types"
)

// Claim pays the named recipients of a claimable batch. A record occupying
// [a,b) of the batch principal P receives floor(V×b/P) − floor(V×a/P) of the
// proceeds V, which pays exactly V in any claim order. Anyone may trigger a
// payment, the recorded recipient always receives it, and a record that was
// already paid is skipped. The right never expires.
func (k *Keeper) Claim(ctx sdk.Context, batchID uint64, recipients []sdk.AccAddress) (math.Int, error) {
	total := math.ZeroInt()
	params, err := k.Params.Get(ctx)
	if err != nil {
		return total, err
	}
	if uint32(len(recipients)) > params.MaxClaimsPerTx {
		return total, types.ErrTooManyClaims.Wrapf("at most %d", params.MaxClaimsPerTx)
	}
	cache, commit := ctx.CacheContext()
	batch, err := k.Batches.Get(cache, batchID)
	if errors.Is(err, collections.ErrNotFound) {
		return total, types.ErrBatchNotClaimable.Wrapf("batch %d does not exist", batchID)
	}
	if err != nil {
		return total, err
	}
	if batch.Status != types.BATCH_STATUS_CLAIMABLE {
		return total, types.ErrBatchNotClaimable.Wrapf("batch %d has %d entries still unbonding", batchID, batch.PendingEntries)
	}
	// A record has no interval of the principal until its page is written.
	if a, pending, err := k.pendingAllocation(cache); err != nil {
		return total, err
	} else if pending && a.BatchId == batchID {
		return total, types.ErrBatchNotClaimable.Wrapf("batch %d is still being divided over its records", batchID)
	}
	if !batch.Principal.IsPositive() {
		return total, types.ErrBatchNotClaimable.Wrapf("batch %d has no principal", batchID)
	}
	denom, err := k.staking.BondDenom(cache)
	if err != nil {
		return total, err
	}
	for _, recipient := range recipients {
		key := collections.Join(batchID, []byte(recipient))
		record, err := k.Records.Get(cache, key)
		if errors.Is(err, collections.ErrNotFound) {
			return total, types.ErrNoRecord.Wrapf("%s in batch %d", recipient, batchID)
		}
		if err != nil {
			return total, err
		}
		if record.Paid {
			continue
		}
		amount := mulDivFloor(batch.Proceeds, record.PrincipalEnd, batch.Principal).
			Sub(mulDivFloor(batch.Proceeds, record.PrincipalStart, batch.Principal))
		if amount.IsPositive() {
			if err := k.bank.SendCoinsFromModuleToAccount(cache, types.ClaimsAccount, recipient, sdk.NewCoins(sdk.NewCoin(denom, amount))); err != nil {
				return total, err
			}
			if err := k.adjust(cache, func(a *types.Accounting) { a.UnpaidProceeds = a.UnpaidProceeds.Sub(amount) }); err != nil {
				return total, err
			}
		}
		record.Paid, record.PaidAmount = true, amount
		if err := k.Records.Set(cache, key, record); err != nil {
			return total, err
		}
		total = total.Add(amount)
		cache.EventManager().EmitEvent(sdk.NewEvent("liquidstaking_claim",
			sdk.NewAttribute("batch_id", math.NewIntFromUint64(batchID).String()),
			sdk.NewAttribute("recipient", recipient.String()),
			sdk.NewAttribute("amount", amount.String())))
	}
	batch.Paid = batch.Paid.Add(total)
	if batch.Paid.GT(batch.Proceeds) {
		return math.ZeroInt(), types.ErrPostcondition.Wrapf("batch %d would pay %s of %s", batchID, batch.Paid, batch.Proceeds)
	}
	if err := k.Batches.Set(cache, batchID, batch); err != nil {
		return math.ZeroInt(), err
	}
	commit()
	return total, nil
}
