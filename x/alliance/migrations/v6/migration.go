package v6

import (
	"bytes"
	"context"
	"fmt"
	"time"

	storetypes "cosmossdk.io/core/store"
	"cosmossdk.io/math"
	kvtypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"

	"github.com/terra-money/core/v2/x/alliance/types"
)

// Migrate reconciles the staking pools and moves pending v5 redelegations to
// their source-aware keys without ending slash exposure or transitive locks.
func Migrate(storeService storetypes.KVStoreService, sk types.StakingKeeper, bk types.BankKeeper) func(ctx sdk.Context) error {
	return func(ctx sdk.Context) error {
		cacheCtx, write := ctx.CacheContext()
		if err := migrateLegacyRedelegations(cacheCtx, storeService); err != nil {
			return err
		}
		if err := reconcileBondedPool(cacheCtx, sk, bk); err != nil {
			return fmt.Errorf("reconcile staking pools: %w", err)
		}
		write()
		return nil
	}
}

// MigrateLegacyRedelegations moves the v5 primary records, completion queue and
// source-validator index into their source-aware v6 keyspaces. Keeping the
// records is security critical: deleting an immature redelegation would let it
// evade a later slash of its source validator and remove its transitive lock.
//
// The v5 primary key omitted the source validator and therefore merged records
// from multiple sources. Its queue retained each source, so the queue is the
// authoritative input used to reconstruct the v6 primary records. The old
// primary balance and index are checked before any old key is removed.
func MigrateLegacyRedelegations(ctx context.Context, storeService storetypes.KVStoreService) error {
	cacheCtx, write := sdk.UnwrapSDKContext(ctx).CacheContext()
	if err := migrateLegacyRedelegations(cacheCtx, storeService); err != nil {
		return err
	}
	write()
	return nil
}

// legacyEntry is one completion queue entry with its addresses decoded and the
// v5 primary key it was merged under.
type legacyEntry struct {
	redelegation types.Redelegation
	delAddr      sdk.AccAddress
	srcVal       sdk.ValAddress
	dstVal       sdk.ValAddress
	primaryKey   string
}

func migrateLegacyRedelegations(ctx context.Context, storeService storetypes.KVStoreService) error {
	store := storeService.OpenKVStore(ctx)
	legacyPrimaryPrefix := []byte{0x22}
	legacyQueuePrefix := []byte{0x23}
	legacyIndexPrefix := []byte{0x31}

	// Decode the whole legacy queue before writing anything.
	var items []legacyQueueItem
	iter, err := store.Iterator(legacyQueuePrefix, kvtypes.PrefixEndBytes(legacyQueuePrefix))
	if err != nil {
		return err
	}
	for ; iter.Valid(); iter.Next() {
		item, err := decodeLegacyQueueItem(iter.Key()[len(legacyQueuePrefix):], iter.Value(), legacyPrimaryPrefix[0])
		if err != nil {
			_ = iter.Close()
			return err
		}
		items = append(items, item)
	}
	if err := iter.Close(); err != nil {
		return err
	}

	expectedPrimaries := map[string]struct{}{}
	expectedIndexes := map[string]struct{}{}
	migratedPrimary := map[string]struct{}{}
	migratedIndexes := map[string]struct{}{}
	for _, item := range items {
		newQueueKey := types.GetRedelegationQueueKey(item.completion)
		b, err := store.Get(newQueueKey)
		if err != nil {
			return err
		}
		if b != nil {
			return fmt.Errorf("redelegation queue key collision at %x", newQueueKey)
		}

		entries, err := reconcileWithPrimaries(store, item.entries)
		if err != nil {
			return err
		}
		queued := types.QueuedRedelegation{Entries: make([]*types.Redelegation, 0, len(entries))}
		for i := range entries {
			entry := entries[i]
			denom := entry.redelegation.Balance.Denom
			expectedPrimaries[entry.primaryKey] = struct{}{}

			legacyIndex := types.GetRedelegationIndexKey(entry.srcVal, item.completion, denom, entry.dstVal, entry.delAddr)
			legacyIndex[0] = legacyIndexPrefix[0]
			hasIndex, err := store.Has(legacyIndex)
			if err != nil {
				return err
			}
			if !hasIndex {
				return fmt.Errorf("legacy redelegation index %x is missing", legacyIndex)
			}
			expectedIndexes[string(legacyIndex)] = struct{}{}

			newKey := types.GetRedelegationKey(entry.delAddr, denom, entry.srcVal, entry.dstVal, item.completion)
			b, err := store.Get(newKey)
			if err != nil {
				return err
			}
			migrated := entry.redelegation
			if b != nil {
				if _, created := migratedPrimary[string(newKey)]; !created {
					return fmt.Errorf("redelegation primary key collision at %x", newKey)
				}
				// Two entries with one source, destination and completion
				// share a record, as they do when the keeper adds them.
				var existing types.Redelegation
				if err := existing.Unmarshal(b); err != nil {
					return fmt.Errorf("decode migrated redelegation: %w", err)
				}
				migrated.Balance = existing.Balance.Add(entry.redelegation.Balance)
			}
			b, err = migrated.Marshal()
			if err != nil {
				return err
			}
			if err := store.Set(newKey, b); err != nil {
				return err
			}
			migratedPrimary[string(newKey)] = struct{}{}

			newIndex := types.GetRedelegationIndexKey(entry.srcVal, item.completion, denom, entry.dstVal, entry.delAddr)
			hasNewIndex, err := store.Has(newIndex)
			if err != nil {
				return err
			}
			if hasNewIndex {
				if _, created := migratedIndexes[string(newIndex)]; !created {
					return fmt.Errorf("redelegation index key collision at %x", newIndex)
				}
			}
			if err := store.Set(newIndex, []byte{}); err != nil {
				return err
			}
			migratedIndexes[string(newIndex)] = struct{}{}
			queued.Entries = append(queued.Entries, &entries[i].redelegation)
		}
		b, err = queued.Marshal()
		if err != nil {
			return err
		}
		if err := store.Set(newQueueKey, b); err != nil {
			return err
		}
	}

	if err := rejectUnexpectedKeys(store, legacyPrimaryPrefix, expectedPrimaries); err != nil {
		return err
	}
	if err := rejectUnexpectedKeys(store, legacyIndexPrefix, expectedIndexes); err != nil {
		return err
	}

	for _, prefix := range [][]byte{legacyPrimaryPrefix, legacyQueuePrefix, legacyIndexPrefix} {
		if err := clearPrefix(store, prefix); err != nil {
			return fmt.Errorf("clear legacy redelegations at prefix 0x%02x: %w", prefix[0], err)
		}
	}
	return nil
}

type legacyQueueItem struct {
	completion time.Time
	entries    []legacyEntry
}

func decodeLegacyQueueItem(completionBytes, value []byte, primaryPrefix byte) (legacyQueueItem, error) {
	completion, err := sdk.ParseTimeBytes(completionBytes)
	if err != nil {
		return legacyQueueItem{}, fmt.Errorf("parse legacy redelegation completion: %w", err)
	}
	var queued types.QueuedRedelegation
	if err := queued.Unmarshal(value); err != nil {
		return legacyQueueItem{}, fmt.Errorf("decode legacy redelegation queue: %w", err)
	}
	if len(queued.Entries) == 0 {
		return legacyQueueItem{}, fmt.Errorf("legacy redelegation queue at %s is empty", completion)
	}
	item := legacyQueueItem{completion: completion, entries: make([]legacyEntry, 0, len(queued.Entries))}
	for _, queuedEntry := range queued.Entries {
		if queuedEntry == nil || !queuedEntry.Balance.IsValid() || !queuedEntry.Balance.IsPositive() {
			return legacyQueueItem{}, fmt.Errorf("legacy redelegation queue at %s has an invalid entry", completion)
		}
		entry := legacyEntry{redelegation: *queuedEntry}
		if entry.delAddr, err = sdk.AccAddressFromBech32(queuedEntry.DelegatorAddress); err != nil {
			return legacyQueueItem{}, fmt.Errorf("decode legacy redelegation delegator: %w", err)
		}
		if entry.srcVal, err = sdk.ValAddressFromBech32(queuedEntry.SrcValidatorAddress); err != nil {
			return legacyQueueItem{}, fmt.Errorf("decode legacy redelegation source: %w", err)
		}
		if entry.dstVal, err = sdk.ValAddressFromBech32(queuedEntry.DstValidatorAddress); err != nil {
			return legacyQueueItem{}, fmt.Errorf("decode legacy redelegation destination: %w", err)
		}
		primaryKey := append(types.GetRedelegationsKey(entry.delAddr, queuedEntry.Balance.Denom, entry.dstVal), sdk.FormatTimeBytes(completion)...)
		primaryKey[0] = primaryPrefix
		entry.primaryKey = string(primaryKey)
		item.entries = append(item.entries, entry)
	}
	return item, nil
}

// reconcileWithPrimaries checks the entries of one completion time against
// the v5 primary records they were merged into and returns the entries to
// migrate, in queue order.
//
// The keeper added each amount to the primary record and to the queue, so the
// entries of a primary add up to its balance. The v5 genesis import queued
// every imported redelegation twice: such a primary holds half of what its
// entries add up to, and each entry has an identical twin. One of each pair
// is the redelegation and the other is dropped. Anything else is refused.
func reconcileWithPrimaries(store storetypes.KVStore, entries []legacyEntry) ([]legacyEntry, error) {
	type group struct {
		denom string
		total math.Int
	}
	groups := map[string]group{}
	var order []string
	for _, entry := range entries {
		g, seen := groups[entry.primaryKey]
		if !seen {
			g = group{denom: entry.redelegation.Balance.Denom, total: math.ZeroInt()}
			order = append(order, entry.primaryKey)
		}
		g.total = g.total.Add(entry.redelegation.Balance.Amount)
		groups[entry.primaryKey] = g
	}

	disagrees := func(key string) error {
		return fmt.Errorf("legacy redelegation primary %x disagrees with its queue", key)
	}
	queuedTwice := map[string]bool{}
	for _, key := range order {
		b, err := store.Get([]byte(key))
		if err != nil {
			return nil, err
		}
		if b == nil {
			return nil, fmt.Errorf("legacy redelegation primary %x is missing", key)
		}
		var primary types.Redelegation
		if err := primary.Unmarshal(b); err != nil {
			return nil, fmt.Errorf("decode legacy redelegation primary: %w", err)
		}
		g := groups[key]
		switch {
		case primary.Balance.Denom != g.denom || primary.Balance.Amount.IsNil():
			return nil, disagrees(key)
		case primary.Balance.Amount.Equal(g.total):
		case primary.Balance.Amount.MulRaw(2).Equal(g.total):
			queuedTwice[key] = true
		default:
			return nil, disagrees(key)
		}
	}
	if len(queuedTwice) == 0 {
		return entries, nil
	}

	// Keep the first of each pair of identical entries under a twice-queued
	// primary, so the survivors stay in queue order.
	type identity struct{ primaryKey, entry string }
	unpaired := map[identity]bool{}
	kept := make([]legacyEntry, 0, len(entries))
	for _, entry := range entries {
		if !queuedTwice[entry.primaryKey] {
			kept = append(kept, entry)
			continue
		}
		b, err := entry.redelegation.Marshal()
		if err != nil {
			return nil, err
		}
		id := identity{entry.primaryKey, string(b)}
		if unpaired[id] {
			delete(unpaired, id)
			continue
		}
		unpaired[id] = true
		kept = append(kept, entry)
	}
	for id := range unpaired {
		return nil, disagrees(id.primaryKey)
	}
	return kept, nil
}

func rejectUnexpectedKeys[T any](store storetypes.KVStore, prefix []byte, expected map[string]T) error {
	iter, err := store.Iterator(prefix, kvtypes.PrefixEndBytes(prefix))
	if err != nil {
		return err
	}
	defer iter.Close() //nolint:errcheck
	for ; iter.Valid(); iter.Next() {
		if _, ok := expected[string(iter.Key())]; !ok {
			return fmt.Errorf("legacy redelegation key %x is not represented in its completion queue", iter.Key())
		}
	}
	return nil
}

func reconcileBondedPool(ctx sdk.Context, sk types.StakingKeeper, bk types.BankKeeper) error {
	validators, err := sk.GetAllValidators(ctx)
	if err != nil {
		return err
	}
	bondedValidatorTokens := math.ZeroInt()
	for _, validator := range validators {
		if validator.IsBonded() {
			bondedValidatorTokens = bondedValidatorTokens.Add(validator.Tokens)
		}
	}

	bondedPoolTokens, err := sk.TotalValidatorPower(ctx)
	if err != nil {
		return err
	}
	difference := bondedValidatorTokens.Sub(bondedPoolTokens)
	if difference.IsZero() {
		return nil
	}

	bondDenom, err := sk.BondDenom(ctx)
	if err != nil {
		return err
	}
	from, to := stakingtypes.NotBondedPoolName, stakingtypes.BondedPoolName
	if difference.IsNegative() {
		from, to = to, from
	}
	return bk.SendCoinsFromModuleToModule(ctx, from, to, sdk.NewCoins(sdk.NewCoin(bondDenom, difference.Abs())))
}

func clearPrefix(store storetypes.KVStore, prefix []byte) error {
	iter, err := store.Iterator(prefix, kvtypes.PrefixEndBytes(prefix))
	if err != nil {
		return err
	}
	var keys [][]byte
	for ; iter.Valid(); iter.Next() {
		keys = append(keys, bytes.Clone(iter.Key()))
	}
	if err := iter.Close(); err != nil {
		return err
	}
	for _, key := range keys {
		if err := store.Delete(key); err != nil {
			return err
		}
	}
	return nil
}
