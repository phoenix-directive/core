package keeper

import (
	"errors"
	"fmt"

	"cosmossdk.io/collections"
	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/terra-money/core/v2/x/liquidstaking/types"
)

// A close burns and undelegates in one block, but it does not visit the
// batch's records there: their number is set by whoever queued, not by the
// roster. The close stores the batch's totals as an Allocation, and blocks
// divide the batch over its records one page at a time, starting in the
// block of the close. The result is the one a single pass would give,
// because the split depends only on the totals and on the shares of the
// records already visited, both of which the Allocation carries.
//
// Until the last page is written the batch pays no claim, and the next batch
// does not close, since it may still be owed carried shares.

// closedPart is one record's share of a close: the shares that closed, the
// shares carried forward and the closed part's interval of the principal.
type closedPart struct {
	closed, carried, start, end math.Int
}

// closeCursor divides c closing shares over records visited in canonical
// order. A record occupying [a,b) of the s queued shares closes
// floor(c×b/s) − floor(c×a/s) of them, so the parts sum to exactly c.
type closeCursor struct {
	queued, closing, principal math.Int
	// seen and closed are the queued and closed shares of the records
	// visited so far.
	seen, closed math.Int
}

func (c *closeCursor) next(shares math.Int) closedPart {
	c.seen = c.seen.Add(shares)
	through := mulDivFloor(c.closing, c.seen, c.queued)
	part := closedPart{
		closed: through.Sub(c.closed),
		start:  mulDivFloor(c.principal, c.closed, c.closing),
		end:    mulDivFloor(c.principal, through, c.closing),
	}
	part.carried = shares.Sub(part.closed)
	c.closed = through
	return part
}

// splitClose divides a close over all of a batch's records at once.
func splitClose(shares []math.Int, queued, closing, principal math.Int) []closedPart {
	cursor := closeCursor{queued: queued, closing: closing, principal: principal, seen: math.ZeroInt(), closed: math.ZeroInt()}
	parts := make([]closedPart, len(shares))
	for i, s := range shares {
		parts[i] = cursor.next(s)
	}
	return parts
}

// pendingAllocation returns the unfinished allocation, if there is one.
func (k *Keeper) pendingAllocation(ctx sdk.Context) (types.Allocation, bool, error) {
	a, err := k.Allocation.Get(ctx)
	if errors.Is(err, collections.ErrNotFound) {
		return types.NoAllocation(), false, nil
	}
	return a, err == nil, err
}

// allocatePage writes the next limit records of the pending allocation. A
// record's closed part gets its interval of the principal and stays in the
// closed batch; the rest moves under the same recipient into the next
// batch. The last page checks that the records held what the batch counted
// and removes the allocation.
func (k *Keeper) allocatePage(ctx sdk.Context, limit uint32) error {
	a, pending, err := k.pendingAllocation(ctx)
	if err != nil || !pending {
		return err
	}
	if err := k.faultAt("allocate:page"); err != nil {
		return err
	}
	rng := collections.NewPrefixedPairRange[uint64, []byte](a.BatchId)
	if len(a.Cursor) > 0 {
		rng = rng.StartExclusive(a.Cursor)
	}
	iter, err := k.Records.Iterate(ctx, rng)
	if err != nil {
		return err
	}
	// The recipient is taken from the record's key, the bytes the record
	// was stored under, so a page never depends on parsing stored text.
	var records []collections.KeyValue[collections.Pair[uint64, []byte], types.RedemptionRecord]
	more := false
	for ; iter.Valid(); iter.Next() {
		if uint32(len(records)) == limit {
			more = true
			break
		}
		record, err := iter.KeyValue()
		if err != nil {
			iter.Close()
			return err
		}
		records = append(records, record)
	}
	if err := iter.Close(); err != nil {
		return err
	}

	cursor := closeCursor{queued: a.Queued, closing: a.Closing, principal: a.Principal, seen: a.Seen, closed: a.Closed}
	next := a.BatchId + 1
	for _, kv := range records {
		recipient, record := sdk.AccAddress(kv.Key.K2()), kv.Value
		part := cursor.next(record.Shares)
		if part.carried.IsPositive() {
			if err := k.addToRecord(ctx, next, recipient, part.carried); err != nil {
				return err
			}
		}
		if part.closed.IsPositive() {
			record.Shares, record.PrincipalStart, record.PrincipalEnd = part.closed, part.start, part.end
			if err := k.Records.Set(ctx, collections.Join(a.BatchId, []byte(recipient)), record); err != nil {
				return err
			}
		} else if err := k.removeRecord(ctx, a.BatchId, recipient); err != nil {
			return err
		}
		a.Cursor = recipient
	}
	a.Seen, a.Closed, a.Records = cursor.seen, cursor.closed, a.Records+uint64(len(records))
	if more {
		return k.Allocation.Set(ctx, a)
	}
	if !a.Seen.Equal(a.Queued) || !a.Closed.Equal(a.Closing) {
		return types.ErrPostcondition.Wrapf("records of batch %d hold %s shares and closed %s; the batch counted %s and closed %s",
			a.BatchId, a.Seen, a.Closed, a.Queued, a.Closing)
	}
	ctx.EventManager().EmitEvent(sdk.NewEvent("liquidstaking_allocated",
		sdk.NewAttribute("batch_id", fmt.Sprint(a.BatchId)), sdk.NewAttribute("records", fmt.Sprint(a.Records))))
	return k.Allocation.Remove(ctx)
}

// runAllocationPage runs one page in its own cache under its own gas meter,
// and reports whether there was one to run. A page that fails commits
// nothing and is tried again in the next block. It runs while the module is
// paused: exits stay open.
func (k *Keeper) runAllocationPage(ctx sdk.Context) bool {
	if _, pending, err := k.pendingAllocation(ctx); err != nil || !pending {
		if err != nil {
			k.Logger(ctx).Error("cannot read the allocation", "error", err)
		}
		return false
	}
	params, err := k.Params.Get(ctx)
	if err != nil {
		k.Logger(ctx).Error("cannot read the parameters", "error", err)
		return false
	}
	res := k.runStep(ctx, types.StepAllocate, params.BoundaryStepGas, func(c sdk.Context) error {
		return k.allocatePage(c, params.AllocationPageSize)
	})
	if !res.Ok {
		k.Logger(ctx).Error("allocation page failed", "reason", res.Reason)
		ctx.EventManager().EmitEvent(sdk.NewEvent("liquidstaking_allocation_failed", sdk.NewAttribute("reason", res.Reason)))
	}
	return true
}
