package keeper_test

import (
	"bytes"
	"errors"
	"sort"
	"testing"
	"time"

	"cosmossdk.io/collections"
	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"

	"github.com/terra-money/core/v2/x/liquidstaking/keeper"
	"github.com/terra-money/core/v2/x/liquidstaking/types"
)

func (f *fixture) allocation() (types.Allocation, bool) {
	res, err := keeper.NewQueryServerImpl(f.k).Allocation(f.ctx, &types.QueryAllocationRequest{})
	require.NoError(f.t, err)
	return res.Allocation, res.Pending
}

// records returns a batch's records by recipient.
func (f *fixture) records(batch uint64) map[string]types.RedemptionRecord {
	iter, err := f.k.Records.Iterate(f.ctx, collections.NewPrefixedPairRange[uint64, []byte](batch))
	require.NoError(f.t, err)
	all, err := iter.Values()
	require.NoError(f.t, err)
	out := make(map[string]types.RedemptionRecord, len(all))
	for _, r := range all {
		out[r.Recipient] = r
	}
	return out
}

// recipients returns n fresh addresses in canonical order.
func (f *fixture) recipients(n int) []sdk.AccAddress {
	out := f.s.CreateRandomAccounts(n)
	sort.Slice(out, func(i, j int) bool { return bytes.Compare(out[i], out[j]) < 0 })
	return out
}

// A batch with more records than one page is divided over several blocks.
// The result is the one a single pass gives. Until the last page the batch
// pays no claim and the next batch does not close.
func TestCloseIsDividedOverRecordsInPages(t *testing.T) {
	f := newFixture(t, 2, 1_000_000, func(p *types.Params) {
		p.MinInitialDeposit = math.NewInt(500)
		p.AllocationPageSize = 3
	})
	alice := f.users[0]
	a := f.vals[0]
	f.activate(1, 4)
	f.mustDeposit(alice, 8_010)
	f.mustDeposit(alice, 2_000)
	require.EqualValues(t, 2_000, f.k.Delegated(f.ctx, a.addr).Int64())

	// A batch that fits one page is divided in the block of its close.
	f.redeem(alice, 10)
	report := f.boundary()
	require.True(t, stepOK(t, report, types.StepClose), stepReason(report, types.StepClose))
	_, pending := f.allocation()
	require.False(t, pending)
	require.EqualValues(t, 10, f.record(1, alice).PrincipalEnd.Int64())

	// With one entry allowed per pair, validator b has no capacity left and
	// the next close is partial.
	sp, err := f.app.StakingKeeper.GetParams(f.ctx)
	require.NoError(t, err)
	sp.MaxEntries = 1
	require.NoError(t, f.app.StakingKeeper.SetParams(f.ctx, sp))

	recipients := f.recipients(10)
	shares := make([]math.Int, len(recipients))
	queued := int64(0)
	for i, r := range recipients {
		shares[i] = math.NewInt(int64(37*(i+1) + 5))
		_, err := f.k.Redeem(f.ctx, alice, r, shares[i])
		require.NoError(t, err)
		queued += shares[i].Int64()
	}
	require.EqualValues(t, 2_085, queued)
	report = f.boundary()
	require.True(t, stepOK(t, report, types.StepClose), stepReason(report, types.StepClose))

	// Post-exit targets on 7,915 are 1,583 and 6,332: validator a has a
	// surplus of 417, so 417 shares close and 1,668 carry forward.
	closed := f.batch(2)
	require.EqualValues(t, 417, closed.Shares.Int64())
	require.EqualValues(t, 417, closed.Principal.Int64())
	require.EqualValues(t, 3, f.openBatch().Id)
	require.EqualValues(t, 1_668, f.openBatch().Shares.Int64())
	want := keeper.SplitClose(shares, math.NewInt(queued), closed.Shares, closed.Principal)

	// The first page was written in the block of the close.
	progress, pending := f.allocation()
	require.True(t, pending)
	require.EqualValues(t, 2, progress.BatchId)
	require.EqualValues(t, 3, progress.Records)
	require.Equal(t, []byte(recipients[2]), progress.Cursor)
	first, last := recipients[0], recipients[9]
	require.Equal(t, want[0].Closed, f.records(2)[first.String()].Shares)
	require.Equal(t, shares[9], f.records(2)[last.String()].Shares, "a record not reached yet is as it was queued")
	require.Len(t, f.records(3), 3, "only the first page's carried shares are in the next batch")

	// A recipient whose carried shares have arrived may cancel them. One
	// whose page is still to come has nothing to cancel yet, and may queue
	// more: the carried shares join that record later.
	require.NoError(t, f.k.CancelRedeem(f.ctx, first, math.OneInt()))
	require.ErrorIs(t, f.k.CancelRedeem(f.ctx, last, math.OneInt()), types.ErrNoRecord)
	_, err = f.k.Redeem(f.ctx, alice, last, math.NewInt(7))
	require.NoError(t, err)
	require.EqualValues(t, 1_668-1+7, f.openBatch().Shares.Int64())

	// The unfinished allocation survives an export and import.
	exported, err := f.k.ExportGenesis(f.ctx)
	require.NoError(t, err)
	require.NoError(t, exported.Validate())
	require.EqualValues(t, 2, exported.Allocation.BatchId)
	cdc := f.s.EncodingConfig.Marshaler
	var decoded types.GenesisState
	require.NoError(t, cdc.UnmarshalJSON(cdc.MustMarshalJSON(exported), &decoded))
	require.NoError(t, f.k.InitGenesis(f.ctx, decoded))
	again, err := f.k.ExportGenesis(f.ctx)
	require.NoError(t, err)
	require.Equal(t, cdc.MustMarshalJSON(exported), cdc.MustMarshalJSON(again))
	broken := *exported
	broken.Allocation.Closed = broken.Allocation.Closing.AddRaw(1)
	require.Error(t, broken.Validate())

	// The next boundary arrives first. Batch 2 matures in that block, but it
	// pays nothing while records are still to be written, and batch 3 does
	// not close.
	report = f.boundary()
	require.True(t, stepOK(t, report, types.StepClose), stepReason(report, types.StepClose))
	require.Equal(t, types.BATCH_STATUS_CLAIMABLE, f.batch(2).Status)
	require.Equal(t, types.BATCH_STATUS_OPEN, f.batch(3).Status)
	require.EqualValues(t, 3, f.openBatch().Id)
	progress, pending = f.allocation()
	require.True(t, pending)
	require.EqualValues(t, 6, progress.Records)
	_, err = f.claim(2, first)
	require.ErrorIs(t, err, types.ErrBatchNotClaimable)
	require.ErrorContains(t, err, "still being divided")

	// A page that fails writes nothing and is tried again.
	f.k.SetFault(func(point string) error {
		if point == "allocate:page" {
			return errors.New("injected")
		}
		return nil
	})
	f.endBlock(time.Second)
	f.k.SetFault(nil)
	progress, _ = f.allocation()
	require.EqualValues(t, 6, progress.Records)

	// Pages are written while the module is paused.
	require.NoError(t, f.k.Pause.Set(f.ctx, types.PauseState{Paused: true, Reason: "test", Height: f.ctx.BlockHeight()}))
	f.endBlock(time.Second)
	progress, pending = f.allocation()
	require.True(t, pending)
	require.EqualValues(t, 9, progress.Records)
	f.endBlock(time.Second)
	_, pending = f.allocation()
	require.False(t, pending)
	require.NoError(t, f.k.Pause.Remove(f.ctx))

	// Every record holds what one pass over all ten would have given it.
	closedRecords, carriedRecords := f.records(2), f.records(3)
	carriedTotal := math.ZeroInt()
	for i, r := range recipients {
		record, ok := closedRecords[r.String()]
		require.Equal(t, want[i].Closed.IsPositive(), ok)
		if ok {
			require.Equal(t, want[i].Closed, record.Shares)
			require.Equal(t, want[i].Start, record.PrincipalStart)
			require.Equal(t, want[i].End, record.PrincipalEnd)
		}
		carried := want[i].Carried
		switch i {
		case 0:
			carried = carried.SubRaw(1)
		case 9:
			carried = carried.AddRaw(7)
		}
		require.Equal(t, carried, carriedRecords[r.String()].Shares, "recipient %d", i)
		carriedTotal = carriedTotal.Add(carried)
	}
	require.Equal(t, f.openBatch().Shares, carriedTotal)

	// The batch pays its proceeds exactly, in any order.
	paid := int64(0)
	for i := len(recipients) - 1; i >= 0; i-- {
		if !want[i].Closed.IsPositive() {
			continue
		}
		got, err := f.claim(2, recipients[i])
		require.NoError(t, err)
		require.Equal(t, want[i].End.Sub(want[i].Start).Int64(), got)
		paid += got
	}
	require.EqualValues(t, 417, paid)
	require.Zero(t, f.bal(f.k.ClaimsAddress(), bond)-f.batch(1).Proceeds.Int64()+f.batch(1).Paid.Int64())

	// With the allocation finished the next boundary closes batch 3.
	report = f.boundary()
	require.True(t, stepOK(t, report, types.StepClose), stepReason(report, types.StepClose))
	require.Equal(t, types.BATCH_STATUS_UNBONDING, f.batch(3).Status)
	progress, pending = f.allocation()
	require.True(t, pending)
	require.EqualValues(t, 3, progress.BatchId)
}

// A batch whose records fill its last page exactly finishes on that page.
func TestAllocationFinishesOnAFullLastPage(t *testing.T) {
	f := newFixture(t, 1, 1_000_000, func(p *types.Params) { p.AllocationPageSize = 3 })
	alice := f.users[0]
	f.activate(1)
	f.mustDeposit(alice, 10_000)
	recipients := f.recipients(6)
	for i, r := range recipients {
		_, err := f.k.Redeem(f.ctx, alice, r, math.NewInt(int64(100+i)))
		require.NoError(t, err)
	}
	f.boundary()
	progress, pending := f.allocation()
	require.True(t, pending)
	require.EqualValues(t, 3, progress.Records)
	f.endBlock(time.Second)
	_, pending = f.allocation()
	require.False(t, pending)

	// A full close carries nothing, and the intervals tile the principal.
	require.Empty(t, f.records(2))
	end := math.ZeroInt()
	for i, r := range recipients {
		record := f.records(1)[r.String()]
		require.Equal(t, end, record.PrincipalStart, "recipient %d", i)
		require.EqualValues(t, 100+i, record.PrincipalEnd.Sub(record.PrincipalStart).Int64())
		end = record.PrincipalEnd
	}
	require.Equal(t, f.batch(1).Principal, end)
}
