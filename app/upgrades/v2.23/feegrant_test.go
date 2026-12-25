package v2_23_test

import (
	"bytes"
	"testing"
	"time"

	"cosmossdk.io/collections"
	"github.com/cosmos/cosmos-sdk/runtime"
	store "github.com/cosmos/cosmos-sdk/store/v2/types"
	"github.com/cosmos/cosmos-sdk/types/query"
	"github.com/cosmos/cosmos-sdk/x/feegrant"
	feegrantkeeper "github.com/cosmos/cosmos-sdk/x/feegrant/keeper"
	feegrantmodule "github.com/cosmos/cosmos-sdk/x/feegrant/module"
	"github.com/stretchr/testify/require"
	"github.com/terra-money/core/v2/x/alliance/testutil"
)

func TestFeeGrantPagination(t *testing.T) {
	app := testutil.Setup(t)
	// Mirror feegrantmodule.NewAppModule for grantees without accounts.
	k := app.FeeGrantKeeper.SetBankKeeper(app.BankKeeper)
	ctx := app.NewContext(false).WithBlockHeight(101).WithBlockTime(time.Unix(1800000000, 0).UTC())
	owner := grantAddress(100)
	expires := ctx.BlockTime().Add(time.Hour)
	var want []string
	for i := uint64(1); i <= 7; i++ {
		other := grantAddress(i)
		want = append(want, other.String())
		// Mix unrelated rows into the filtered granter scan.
		require.NoError(t, k.GrantAllowance(ctx, grantAddress(101), other, &feegrant.BasicAllowance{}))
		require.NoError(t, k.GrantAllowance(ctx, owner, other, &feegrant.BasicAllowance{Expiration: &expires}))
		require.NoError(t, k.GrantAllowance(ctx, other, owner, &feegrant.BasicAllowance{}))
	}
	// Phoenix wrote empty queue values. Restore that representation and
	// migrate before issuing any queries at the fixed height.
	key := app.GetKVStoreKey()[feegrant.StoreKey]
	kv := ctx.KVStore(key)
	it := store.KVStorePrefixIterator(kv, feegrant.FeeAllowanceQueueKeyPrefix.Bytes())
	var keys [][]byte
	for ; it.Valid(); it.Next() {
		keys = append(keys, bytes.Clone(it.Key()))
	}
	require.NoError(t, it.Close())
	require.Len(t, keys, len(want))
	for _, key := range keys {
		kv.Set(key, []byte{})
	}
	require.NoError(t, feegrantkeeper.NewMigrator(k).Migrate2to3(ctx))
	for _, byGranter := range []bool{true, false} {
		read := func(p *query.PageRequest) ([]string, *query.PageResponse) {
			t.Helper()
			var out []string
			if byGranter {
				res, err := k.AllowancesByGranter(ctx, &feegrant.QueryAllowancesByGranterRequest{Granter: owner.String(), Pagination: p})
				require.NoError(t, err)
				for _, g := range res.Allowances {
					require.Equal(t, owner.String(), g.Granter)
					out = append(out, g.Grantee)
				}
				return out, res.Pagination
			}
			res, err := k.Allowances(ctx, &feegrant.QueryAllowancesRequest{Grantee: owner.String(), Pagination: p})
			require.NoError(t, err)
			for _, g := range res.Allowances {
				require.Equal(t, owner.String(), g.Grantee)
				out = append(out, g.Granter)
			}
			return out, res.Pagination
		}
		var key []byte
		for _, offset := range []int{0, 3, 6} {
			expected := want[offset:min(offset+3, len(want))]
			got, meta := read(&query.PageRequest{Offset: uint64(offset), Limit: 3, CountTotal: true})
			require.Equal(t, expected, got)
			require.EqualValues(t, len(want), meta.Total)
			got, meta = read(&query.PageRequest{Key: key, Limit: 3})
			require.Equal(t, expected, got)
			require.Zero(t, meta.Total)
			key = meta.NextKey
			require.Equal(t, offset < 6, len(key) > 0)
		}
	}
	// Reopen the keeper on the migrated store before running EndBlock.
	reopened := feegrantkeeper.NewKeeper(app.AppCodec(), runtime.NewKVStoreService(key), app.AccountKeeper).SetBankKeeper(app.BankKeeper)
	expired := ctx.WithBlockTime(expires.Add(time.Second))
	require.NoError(t, feegrantmodule.EndBlocker(expired, reopened))
	for i := uint64(1); i <= 7; i++ {
		_, err := reopened.GetAllowance(expired, owner, grantAddress(i))
		require.ErrorIs(t, err, collections.ErrNotFound)
		_, err = reopened.GetAllowance(expired, grantAddress(i), owner)
		require.NoError(t, err)
	}
}
