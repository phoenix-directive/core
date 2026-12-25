package tests_test

import (
	"bytes"
	"testing"
	"time"

	corestore "cosmossdk.io/core/store"
	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"

	migrationsv6 "github.com/terra-money/core/v2/x/alliance/migrations/v6"
	"github.com/terra-money/core/v2/x/alliance/types"
)

// legacyRedelegations writes redelegation state under the retired v5 keys.
type legacyRedelegations struct {
	t          *testing.T
	store      corestore.KVStore
	completion time.Time
	queue      []*types.Redelegation
}

func (l *legacyRedelegations) entry(del sdk.AccAddress, src, dst sdk.ValAddress, amount int64) *types.Redelegation {
	return &types.Redelegation{
		DelegatorAddress: del.String(), SrcValidatorAddress: src.String(), DstValidatorAddress: dst.String(),
		Balance: sdk.NewInt64Coin(AllianceDenom, amount),
	}
}

func (l *legacyRedelegations) primaryKey(del sdk.AccAddress, dst sdk.ValAddress) []byte {
	key := append(types.GetRedelegationsKey(del, AllianceDenom, dst), sdk.FormatTimeBytes(l.completion)...)
	key[0] = 0x22
	return key
}

// add stores what the v5 keeper stored for one redelegation: the amount added
// to the primary record, the source index and one queue entry.
func (l *legacyRedelegations) add(del sdk.AccAddress, src, dst sdk.ValAddress, amount int64) {
	l.t.Helper()
	primary := l.entry(del, src, dst, amount)
	key := l.primaryKey(del, dst)
	b, err := l.store.Get(key)
	require.NoError(l.t, err)
	if b != nil {
		require.NoError(l.t, primary.Unmarshal(b))
		primary.Balance = primary.Balance.AddAmount(sdk.NewInt64Coin(AllianceDenom, amount).Amount)
	}
	b, err = primary.Marshal()
	require.NoError(l.t, err)
	require.NoError(l.t, l.store.Set(key, b))

	index := types.GetRedelegationIndexKey(src, l.completion, AllianceDenom, dst, del)
	index[0] = 0x31
	require.NoError(l.t, l.store.Set(index, []byte{}))
	l.enqueue(l.entry(del, src, dst, amount))
}

// enqueue appends one queue entry and nothing else.
func (l *legacyRedelegations) enqueue(entry *types.Redelegation) {
	l.t.Helper()
	l.queue = append(l.queue, entry)
	b, err := (&types.QueuedRedelegation{Entries: l.queue}).Marshal()
	require.NoError(l.t, err)
	key := types.GetRedelegationQueueKey(l.completion)
	key[0] = 0x23
	require.NoError(l.t, l.store.Set(key, b))
}

// importFromGenesis stores what the v5 InitGenesis stored for one exported
// redelegation. It called the keeper, which queued the entry, and then queued
// the same entry again.
func (l *legacyRedelegations) importFromGenesis(del sdk.AccAddress, src, dst sdk.ValAddress, amount int64) {
	l.t.Helper()
	l.add(del, src, dst, amount)
	l.enqueue(l.entry(del, src, dst, amount))
}

func (l *legacyRedelegations) migrated(del sdk.AccAddress, src, dst sdk.ValAddress) (types.Redelegation, bool) {
	l.t.Helper()
	b, err := l.store.Get(types.GetRedelegationKey(del, AllianceDenom, src, dst, l.completion))
	require.NoError(l.t, err)
	var redelegation types.Redelegation
	if b == nil {
		return redelegation, false
	}
	require.NoError(l.t, redelegation.Unmarshal(b))
	return redelegation, true
}

func (l *legacyRedelegations) migratedQueue() []*types.Redelegation {
	l.t.Helper()
	b, err := l.store.Get(types.GetRedelegationQueueKey(l.completion))
	require.NoError(l.t, err)
	var queued types.QueuedRedelegation
	require.NoError(l.t, queued.Unmarshal(b))
	return queued.Entries
}

func newLegacyRedelegations(t *testing.T) (*legacyRedelegations, sdk.Context, corestore.KVStoreService) {
	t.Helper()
	app, ctx := createTestContext(t)
	ctx = ctx.WithBlockTime(time.Unix(1_750_000_000, 0).UTC())
	service := app.AllianceKeeper.StoreService()
	return &legacyRedelegations{t: t, store: service.OpenKVStore(ctx), completion: ctx.BlockTime().Add(time.Hour)}, ctx, service
}

func testAddress(b byte) []byte { return bytes.Repeat([]byte{b}, 20) }

// A chain started from an exported genesis under v5 holds every imported
// redelegation twice in its completion queue. The migration must carry the
// redelegation over once, with the balance of its primary record.
func TestMigrationOfRedelegationsImportedFromGenesis(t *testing.T) {
	legacy, ctx, service := newLegacyRedelegations(t)
	del, other := sdk.AccAddress(testAddress(1)), sdk.AccAddress(testAddress(2))
	srcA, srcB, dst := sdk.ValAddress(testAddress(3)), sdk.ValAddress(testAddress(4)), sdk.ValAddress(testAddress(5))

	legacy.importFromGenesis(del, srcA, dst, 10)
	// Made on this chain after the import, with the same completion time:
	// two sources merged under one primary record, each queued once.
	legacy.add(other, srcA, dst, 7)
	legacy.add(other, srcB, dst, 5)
	// Two identical redelegations made in one block are not an import: their
	// primary record holds both.
	legacy.add(del, srcB, srcA, 3)
	legacy.add(del, srcB, srcA, 3)

	require.NoError(t, migrationsv6.MigrateLegacyRedelegations(ctx, service))

	imported, found := legacy.migrated(del, srcA, dst)
	require.True(t, found)
	require.Equal(t, sdk.NewInt64Coin(AllianceDenom, 10), imported.Balance)
	fromA, found := legacy.migrated(other, srcA, dst)
	require.True(t, found)
	require.Equal(t, sdk.NewInt64Coin(AllianceDenom, 7), fromA.Balance)
	fromB, found := legacy.migrated(other, srcB, dst)
	require.True(t, found)
	require.Equal(t, sdk.NewInt64Coin(AllianceDenom, 5), fromB.Balance)
	twice, found := legacy.migrated(del, srcB, srcA)
	require.True(t, found)
	require.Equal(t, sdk.NewInt64Coin(AllianceDenom, 6), twice.Balance)

	queue := legacy.migratedQueue()
	require.Len(t, queue, 5)
	require.Equal(t, sdk.NewInt64Coin(AllianceDenom, 10), queue[0].Balance)
	require.Equal(t, sdk.NewInt64Coin(AllianceDenom, 7), queue[1].Balance)
	require.Equal(t, sdk.Coin{Amount: math.ZeroInt()}, queue[0].UnbondingBalance)
	require.Equal(t, sdk.Coin{Amount: math.ZeroInt()}, queue[1].UnbondingBalance)

	for _, prefix := range []byte{0x22, 0x23, 0x31} {
		iter, err := legacy.store.Iterator([]byte{prefix}, []byte{prefix + 1})
		require.NoError(t, err)
		require.False(t, iter.Valid(), "retired prefix %x", prefix)
		require.NoError(t, iter.Close())
	}
}

// A primary record that holds neither the sum of its queue entries nor, with
// every entry queued twice, half of it has no reading the migration can
// trust. It refuses and leaves the state as it found it.
func TestMigrationRefusesRedelegationsItCannotReconcile(t *testing.T) {
	del := sdk.AccAddress(testAddress(1))
	srcA, srcB, dst := sdk.ValAddress(testAddress(3)), sdk.ValAddress(testAddress(4)), sdk.ValAddress(testAddress(5))

	for name, corrupt := range map[string]func(*legacyRedelegations){
		"queue holds more than the primary": func(l *legacyRedelegations) {
			l.add(del, srcA, dst, 10)
			l.enqueue(l.entry(del, srcA, dst, 5))
		},
		"twice the primary without identical pairs": func(l *legacyRedelegations) {
			l.add(del, srcA, dst, 10)
			l.enqueue(l.entry(del, srcB, dst, 10))
		},
		"three copies of one entry": func(l *legacyRedelegations) {
			l.add(del, srcA, dst, 10)
			l.enqueue(l.entry(del, srcA, dst, 10))
			l.enqueue(l.entry(del, srcA, dst, 10))
		},
	} {
		t.Run(name, func(t *testing.T) {
			legacy, ctx, service := newLegacyRedelegations(t)
			corrupt(legacy)
			require.ErrorContains(t, migrationsv6.MigrateLegacyRedelegations(ctx, service), "disagrees with its queue")

			primary, err := legacy.store.Has(legacy.primaryKey(del, dst))
			require.NoError(t, err)
			require.True(t, primary)
			_, found := legacy.migrated(del, srcA, dst)
			require.False(t, found)
		})
	}
}
