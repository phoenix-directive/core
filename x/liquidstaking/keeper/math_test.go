package keeper_test

import (
	"math/big"
	"testing"

	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"

	"github.com/terra-money/core/v2/x/liquidstaking/keeper"
)

func ints(values ...int64) []math.Int {
	out := make([]math.Int, len(values))
	for i, v := range values {
		out[i] = math.NewInt(v)
	}
	return out
}

func int64s(values []math.Int) []int64 {
	out := make([]int64, len(values))
	for i, v := range values {
		out[i] = v.Int64()
	}
	return out
}

// The specification's partial-close examples.
func TestCloseAmounts(t *testing.T) {
	for _, tc := range []struct {
		name                              string
		queued, backing, supply, capacity int64
		wantClosing, wantValue            int64
	}{
		{"capacity covers the batch", 200, 1_100, 1_000, 1_000, 200, 220},
		{"B=S=1000, s=300, P=200", 300, 1_000, 1_000, 200, 200, 200},
		{"B=1500, S=1000, P=200 leaves one unit unused", 300, 1_500, 1_000, 200, 133, 199},
		{"no capacity carries everything", 300, 1_000, 1_000, 0, 0, 0},
		{"capacity below one share's value closes nothing", 300, 3_000, 1_000, 2, 0, 0},
	} {
		closing, value := keeper.CloseAmounts(math.NewInt(tc.queued), math.NewInt(tc.backing), math.NewInt(tc.supply), math.NewInt(tc.capacity))
		require.Equal(t, tc.wantClosing, closing.Int64(), tc.name)
		require.Equal(t, tc.wantValue, value.Int64(), tc.name)
		require.True(t, value.LTE(math.NewInt(tc.capacity)), tc.name)
	}
}

func TestSplitCloseAllocatesExactly(t *testing.T) {
	// Records of 100 and 200 shares with 200 closing: close 66 and 134,
	// carry 34 and 66.
	parts := keeper.SplitClose(ints(100, 200), math.NewInt(300), math.NewInt(200), math.NewInt(200))
	require.Equal(t, []int64{66, 134}, []int64{parts[0].Closed.Int64(), parts[1].Closed.Int64()})
	require.Equal(t, []int64{34, 66}, []int64{parts[0].Carried.Int64(), parts[1].Carried.Int64()})
	require.Equal(t, []int64{0, 66, 66, 200}, []int64{parts[0].Start.Int64(), parts[0].End.Int64(), parts[1].Start.Int64(), parts[1].End.Int64()})

	// Any split of the queue closes exactly c shares and covers the whole
	// principal with adjacent intervals.
	for _, shares := range [][]int64{{1, 1, 1}, {7, 11, 13, 17}, {1, 999}, {333, 333, 334}, {5}} {
		queued := int64(0)
		for _, s := range shares {
			queued += s
		}
		for closing := int64(1); closing <= queued; closing += 1 + queued/7 {
			principal := closing*3/2 + 1
			parts := keeper.SplitClose(ints(shares...), math.NewInt(queued), math.NewInt(closing), math.NewInt(principal))
			closed, carried, cursor := int64(0), int64(0), int64(0)
			for i, p := range parts {
				require.False(t, p.Closed.IsNegative())
				require.False(t, p.Carried.IsNegative())
				require.Equal(t, shares[i], p.Closed.Int64()+p.Carried.Int64())
				require.Equal(t, cursor, p.Start.Int64())
				cursor = p.End.Int64()
				closed += p.Closed.Int64()
				carried += p.Carried.Int64()
			}
			require.Equal(t, closing, closed)
			require.Equal(t, queued-closing, carried)
			require.Equal(t, principal, cursor)
		}
	}
}

func TestSharesRoundAgainstTheDepositor(t *testing.T) {
	rat := func(n, d int64) *big.Rat { return big.NewRat(n, d) }
	// 110 added to B=1100, S=1000 mints exactly 100.
	require.Equal(t, int64(100), keeper.SharesForBacking(rat(110, 1), math.NewInt(1_000), rat(1_100, 1)).Int64())
	// A fraction of a share is never issued.
	require.Equal(t, int64(99), keeper.SharesForBacking(rat(1_099, 10), math.NewInt(1_000), rat(1_100, 1)).Int64())
	require.Equal(t, int64(0), keeper.SharesForBacking(rat(1, 1), math.NewInt(1_000), rat(1_001, 1)).Int64())
	// Fractional backing is kept exact. With B = 100⅓ and S = 300, a deposit
	// of 100 mints 299; rounding B down to 100 first would have minted 300.
	require.Equal(t, int64(299), keeper.SharesForBacking(rat(100, 1), math.NewInt(300), rat(301, 3)).Int64())
	require.True(t, keeper.SharesForBacking(rat(0, 1), math.NewInt(1_000), rat(1_000, 1)).IsZero())
	require.True(t, keeper.SharesForBacking(rat(10, 1), math.NewInt(0), rat(1_000, 1)).IsZero())
}

func TestTargetsAssignRemaindersDeterministically(t *testing.T) {
	a, b, c := sdk.ValAddress{1}, sdk.ValAddress{2}, sdk.ValAddress{3}
	for _, tc := range []struct {
		total   int64
		weights []uint64
		want    []int64
	}{
		{100, []uint64{1, 1}, []int64{50, 50}},
		{80, []uint64{1, 1}, []int64{40, 40}},
		// Equal remainders go to the lower address.
		{1, []uint64{1, 1}, []int64{1, 0}},
		// 999 at 1:4 is 199.8 and 799.2: the unit goes to the larger remainder.
		{999, []uint64{1, 4}, []int64{200, 799}},
		{0, []uint64{1, 4}, []int64{0, 0}},
	} {
		got := keeper.Targets(math.NewInt(tc.total), []sdk.ValAddress{a, b}, tc.weights)
		require.Equal(t, tc.want, int64s(got))
	}
	got := keeper.Targets(math.NewInt(100), []sdk.ValAddress{a, b, c}, []uint64{1, 1, 1})
	require.Equal(t, []int64{34, 33, 33}, int64s(got))
}
