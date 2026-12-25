package keeper

import (
	"bytes"
	"sort"

	"cosmossdk.io/collections"
	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/terra-money/core/v2/x/liquidstaking/types"
)

// source is a validator the close may undelegate from, with the most it may
// take there. A pair at the native entry limit has zero capacity.
type source struct {
	addr     sdk.ValAddress
	capacity math.Int
}

// withdrawalOrder returns the sources of a close in the order they are drawn.
//
// Normally a source's capacity is its surplus against the post-exit targets,
// with positions that have no target first and then the largest surpluses.
// On the fallback path, used when settlement or retargeting failed or no
// validator is eligible, capacity is the whole undelegatable position and
// the order is capacity descending, then validator address.
func (k *Keeper) withdrawalOrder(ctx sdk.Context, b backing, slots []slot, fallback bool) ([]source, error) {
	native := make(map[string]math.Int, len(b.positions))
	for _, p := range b.positions {
		full, err := k.staking.HasMaxUnbondingDelegationEntries(ctx, k.delegator, p.addr)
		if err != nil {
			return nil, err
		}
		if full {
			native[string(p.addr)] = math.ZeroInt()
		} else {
			native[string(p.addr)] = p.tokens
		}
	}
	var out []source
	if fallback {
		for _, p := range b.positions {
			out = append(out, source{addr: p.addr, capacity: native[string(p.addr)]})
		}
		sort.SliceStable(out, func(i, j int) bool {
			if !out[i].capacity.Equal(out[j].capacity) {
				return out[i].capacity.GT(out[j].capacity)
			}
			return bytes.Compare(out[i].addr, out[j].addr) < 0
		})
		return out, nil
	}
	ordered := append([]slot(nil), slots...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].eligible != ordered[j].eligible {
			return !ordered[i].eligible
		}
		if si, sj := ordered[i].surplus(), ordered[j].surplus(); !si.Equal(sj) {
			return si.GT(sj)
		}
		return bytes.Compare(ordered[i].addr, ordered[j].addr) < 0
	})
	for _, s := range ordered {
		if surplus := s.surplus(); surplus.IsPositive() {
			out = append(out, source{addr: s.addr, capacity: math.MinInt(surplus, native[string(s.addr)])})
		}
	}
	return out, nil
}

// closeOutcome says what a close did, for the boundary report.
type closeOutcome struct {
	closedShares math.Int
	principal    math.Int
	carried      math.Int
}

// closeBatch closes the open exit batch against committed backing and
// supply. It burns the shares that can close, undelegates their value with
// at most one undelegation per validator and opens the next batch with the
// shares that did not close, all in the caller's cache. Dividing the result
// over the recipients' records is left to the allocation pages.
func (k *Keeper) closeBatch(ctx sdk.Context, epochNumber uint64, routing plan, fallback bool) (closeOutcome, error) {
	out := closeOutcome{closedShares: math.ZeroInt(), principal: math.ZeroInt(), carried: math.ZeroInt()}
	batch, err := k.openBatch(ctx)
	if err != nil {
		return out, err
	}
	queued := batch.Shares
	out.carried = queued
	if !queued.IsPositive() {
		return out, nil
	}
	// The previous batch may still owe this one carried shares.
	if earlier, pending, err := k.pendingAllocation(ctx); err != nil {
		return out, err
	} else if pending {
		ctx.EventManager().EmitEvent(sdk.NewEvent("liquidstaking_close_deferred",
			sdk.NewAttribute("batch_id", math.NewIntFromUint64(batch.Id).String()),
			sdk.NewAttribute("allocating_batch_id", math.NewIntFromUint64(earlier.BatchId).String())))
		return out, nil
	}
	supply := k.Supply(ctx).Amount
	before, err := k.readBacking(ctx)
	if err != nil {
		return out, err
	}
	if !before.floor.IsPositive() || supply.LT(queued) {
		return out, types.ErrNeedsReconcile.Wrapf("backing %s, supply %s, queued %s", before.floor, supply, queued)
	}
	requested := mulDivFloor(queued, before.floor, supply)

	if len(routing.eligible) == 0 {
		fallback = true
	}
	slots, _ := routing.slots(before.floor.Sub(requested), before)
	sources, err := k.withdrawalOrder(ctx, before, slots, fallback)
	if err != nil {
		return out, err
	}
	capacity := math.ZeroInt()
	for _, s := range sources {
		capacity = capacity.Add(s.capacity)
	}

	// The close may not take backing below the reserve that departed stake
	// requires. What it cannot close carries forward.
	required, _, err := k.reserveRequired(ctx)
	if err != nil {
		return out, err
	}
	capacity = math.MinInt(capacity, math.MaxInt(before.floor.Sub(required), math.ZeroInt()))

	closing, value := closeAmounts(queued, before.floor, supply, capacity)
	if !closing.IsPositive() || !value.IsPositive() {
		return out, nil
	}

	denom, err := k.staking.BondDenom(ctx)
	if err != nil {
		return out, err
	}
	principal := math.ZeroInt()
	left := value
	var entries []types.UnbondingEntry
	for _, s := range sources {
		take := math.MinInt(left, s.capacity)
		if !take.IsPositive() {
			continue
		}
		entry, err := k.undelegate(ctx, batch.Id, s.addr, take)
		if err != nil {
			return out, err
		}
		entries = append(entries, entry)
		principal = principal.Add(entry.Principal)
		left = left.Sub(take)
	}
	if left.IsPositive() || !principal.IsPositive() || principal.GT(value) {
		return out, types.ErrPostcondition.Wrapf("close planned %s and undelegated %s", value, principal)
	}
	if err := k.bank.BurnCoins(ctx, types.DelegatorAccount, sdk.NewCoins(sdk.NewCoin(types.ReceiptDenom, closing))); err != nil {
		return out, err
	}
	if err := k.adjust(ctx, func(a *types.Accounting) {
		a.Supply, a.EscrowedShares = a.Supply.Sub(closing), a.EscrowedShares.Sub(closing)
	}); err != nil {
		return out, err
	}

	// Check the delegations x/staking actually left. One base unit per
	// undelegation is allowed for its share conversion.
	after, err := k.readBacking(ctx)
	if err != nil {
		return out, err
	}
	if after.floor.LT(before.floor.Sub(value).SubRaw(int64(len(entries)))) {
		return out, types.ErrPostcondition.Wrapf("close left backing at %s, expected about %s", after.floor, before.floor.Sub(value))
	}
	if supplyAfter := k.Supply(ctx).Amount; !supplyAfter.Equal(supply.Sub(closing)) {
		return out, types.ErrPostcondition.Wrap("close burned the wrong number of shares")
	}
	if cash := k.bank.GetBalance(ctx, k.delegator, denom).Amount; !cash.IsZero() {
		return out, types.ErrPostcondition.Wrapf("delegator account holds %s%s after the close", cash, denom)
	}

	next := types.NewOpenBatch(batch.Id + 1)
	next.Shares = queued.Sub(closing)
	// The records are divided in pages, starting in this block.
	if err := k.Allocation.Set(ctx, types.Allocation{
		BatchId: batch.Id, Queued: queued, Closing: closing, Principal: principal,
		Seen: math.ZeroInt(), Closed: math.ZeroInt(),
	}); err != nil {
		return out, err
	}
	batch.Status = types.BATCH_STATUS_UNBONDING
	batch.Shares, batch.Principal = closing, principal
	batch.PendingEntries = uint32(len(entries))
	batch.ClosedEpoch, batch.ClosedHeight, batch.ClosedTime = epochNumber, ctx.BlockHeight(), ctx.BlockTime()
	batch.BackingAtClose, batch.SupplyAtClose = before.floor, supply
	if err := k.Batches.Set(ctx, batch.Id, batch); err != nil {
		return out, err
	}
	if err := k.Batches.Set(ctx, next.Id, next); err != nil {
		return out, err
	}
	if err := k.OpenBatchID.Set(ctx, next.Id); err != nil {
		return out, err
	}
	ctx.EventManager().EmitEvent(sdk.NewEvent("liquidstaking_close",
		sdk.NewAttribute("batch_id", math.NewIntFromUint64(batch.Id).String()),
		sdk.NewAttribute("closed_shares", closing.String()),
		sdk.NewAttribute("principal", principal.String()),
		sdk.NewAttribute("carried_shares", next.Shares.String()),
	))
	return closeOutcome{closedShares: closing, principal: principal, carried: next.Shares}, nil
}

// undelegate starts one native undelegation for a batch, puts the new entry
// on hold so that only the module completes it, and records it.
func (k *Keeper) undelegate(ctx sdk.Context, batch uint64, addr sdk.ValAddress, amount math.Int) (types.UnbondingEntry, error) {
	var entry types.UnbondingEntry
	if err := k.faultAt("close:undelegate"); err != nil {
		return entry, err
	}
	shares, err := k.sharesToTake(ctx, addr, amount)
	if err != nil {
		return entry, err
	}
	completion, returned, err := k.staking.Undelegate(ctx, k.delegator, addr, shares)
	if err != nil {
		return entry, err
	}
	if err := k.recordShares(ctx, addr, shares.Neg()); err != nil {
		return entry, err
	}
	ubd, err := k.staking.GetUnbondingDelegation(ctx, k.delegator, addr)
	if err != nil {
		return entry, err
	}
	// The module undelegates from a pair once per epoch, at a distinct
	// height, so the new entry is never merged into an earlier one. Refuse
	// the close if it was: the batch could not tell its part from the rest.
	last := ubd.Entries[len(ubd.Entries)-1]
	if last.CreationHeight != ctx.BlockHeight() || !last.InitialBalance.Equal(returned) || !last.CompletionTime.Equal(completion) {
		return entry, types.ErrPostcondition.Wrapf("undelegation from %s merged into an existing entry", addr)
	}
	if _, err := k.Entries.Get(ctx, last.UnbondingId); err == nil {
		return entry, types.ErrPostcondition.Wrapf("unbonding entry %d is already recorded", last.UnbondingId)
	}
	if err := k.staking.PutUnbondingOnHold(ctx, last.UnbondingId); err != nil {
		return entry, err
	}
	entry = types.UnbondingEntry{
		UnbondingId: last.UnbondingId, BatchId: batch, Validator: addr.String(),
		CreationHeight: last.CreationHeight, Principal: returned, CompletionTime: completion,
	}
	if err := k.Entries.Set(ctx, entry.UnbondingId, entry); err != nil {
		return entry, err
	}
	if err := k.EntryQueue.Set(ctx, collections.Join(completion.UnixNano(), entry.UnbondingId)); err != nil {
		return entry, err
	}
	return entry, k.BatchEntries.Set(ctx, collections.Join(batch, entry.UnbondingId))
}

// closeAmounts returns the shares c that close and their value v, given the
// queued shares s, backing B, supply S and the capacity P of the withdrawal
// plan. If P covers floor(s×B/S), every queued share closes. Otherwise
// c = min(s, floor(P×S/B)). In both cases v = floor(c×B/S).
func closeAmounts(queued, backing, supply, capacity math.Int) (closing, value math.Int) {
	closing = queued
	if capacity.LT(mulDivFloor(queued, backing, supply)) {
		closing = math.MinInt(queued, mulDivFloor(capacity, supply, backing))
	}
	return closing, mulDivFloor(closing, backing, supply)
}
