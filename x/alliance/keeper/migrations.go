package keeper

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"time"

	"cosmossdk.io/math"
	"github.com/cosmos/cosmos-sdk/runtime"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"

	"github.com/terra-money/core/v2/x/alliance/types"
)

// MigrateV7State builds the validator-first delegation index, queues any
// validator missing from x/staking whose Alliance record is still present
// (and logs any whose record was deleted before v7), and records the source
// slash provenance of pending undelegations. An immature redelegation that
// says more than an attributable undelegation and the destination delegation
// hold between them is lowered to what they hold unless multiple sources make
// a positive destination balance ambiguous.
func (k Keeper) MigrateV7State(ctx context.Context) error {
	if err := k.RebuildDelegationByValidatorIndex(ctx); err != nil {
		return fmt.Errorf("rebuild delegation validator index: %w", err)
	}
	if err := k.queueValidatorsMissingFromStaking(ctx); err != nil {
		return err
	}
	if err := k.resetRedelegationUnbondingBalances(ctx); err != nil {
		return err
	}

	type queueRecord struct {
		key        []byte
		completion time.Time
		queue      types.QueuedUndelegation
	}
	store := k.storeService.OpenKVStore(ctx)
	iter := storetypes.KVStorePrefixIterator(runtime.KVStoreAdapter(store), types.UndelegationQueueKey)
	var queues []queueRecord
	for ; iter.Valid(); iter.Next() {
		completion, err := types.ParseUndelegationQueueKeyForCompletionTime(iter.Key())
		if err != nil {
			_ = iter.Close()
			return fmt.Errorf("parse undelegation queue key %x: %w", iter.Key(), err)
		}
		var queue types.QueuedUndelegation
		k.cdc.MustUnmarshal(iter.Value(), &queue)
		queues = append(queues, queueRecord{key: bytes.Clone(iter.Key()), completion: completion, queue: queue})
	}
	if err := iter.Close(); err != nil {
		return err
	}

	for i := range queues {
		for _, entry := range queues[i].queue.Entries {
			if entry == nil || !entry.Balance.IsValid() || entry.Balance.Amount.IsNegative() {
				return fmt.Errorf("invalid undelegation in queue %x", queues[i].key)
			}
			delAddr, err := sdk.AccAddressFromBech32(entry.DelegatorAddress)
			if err != nil {
				return err
			}
			dstVal, err := sdk.ValAddressFromBech32(entry.ValidatorAddress)
			if err != nil {
				return err
			}
			entry.RedelegationLiabilities, err = k.backfillRedelegationLiabilities(
				ctx, delAddr, dstVal, entry.Balance, queues[i].completion,
			)
			if err != nil {
				return err
			}
			if len(entry.RedelegationLiabilities) > 0 {
				if err = k.setUndelegationLiabilityIndex(ctx, delAddr, entry.Balance.Denom, dstVal, queues[i].completion); err != nil {
					return err
				}
			}
		}
		if err := store.Set(queues[i].key, k.cdc.MustMarshal(&queues[i].queue)); err != nil {
			return err
		}
	}
	return k.capRedelegationsAtCoverage(ctx)
}

func (k Keeper) queueValidatorsMissingFromStaking(ctx context.Context) error {
	type entry struct {
		valAddr     sdk.ValAddress
		hasInfo     bool
		delegations int
	}
	entries := map[string]*entry{}
	var order []string
	seen := func(valAddr sdk.ValAddress) *entry {
		key := string(valAddr)
		e, found := entries[key]
		if !found {
			e = &entry{valAddr: bytes.Clone(valAddr)}
			entries[key] = e
			order = append(order, key)
		}
		return e
	}

	if err := k.IterateAllianceValidatorInfo(ctx, func(valAddr sdk.ValAddress, _ types.AllianceValidatorInfo) bool {
		seen(valAddr).hasInfo = true
		return false
	}); err != nil {
		return err
	}

	store := k.storeService.OpenKVStore(ctx)
	iter := storetypes.KVStorePrefixIterator(runtime.KVStoreAdapter(store), types.DelegationByValidatorIndexKey)
	for ; iter.Valid(); iter.Next() {
		seen(types.ParseDelegationByValidatorIndexKey(iter.Key())).delegations++
	}
	if err := iter.Close(); err != nil {
		return err
	}

	logger := k.Logger(sdk.UnwrapSDKContext(ctx))
	for _, key := range order {
		e := entries[key]
		_, err := k.stakingKeeper.GetValidator(ctx, e.valAddr)
		if err == nil {
			if !e.hasInfo && e.delegations > 0 {
				logger.Warn("leaving alliance delegations in place: validator record is gone and they cannot be valued",
					"validator", e.valAddr.String(),
					"delegations", e.delegations)
			}
			continue
		}
		if !errors.Is(err, stakingtypes.ErrNoValidatorFound) {
			return err
		}
		if e.hasInfo {
			logger.Info("queued removed validator missing from x/staking for alliance delegation release",
				"validator", e.valAddr.String(),
				"delegations", e.delegations)
			if err := k.QueueRemovedValidator(ctx, e.valAddr); err != nil {
				return err
			}
			continue
		}
		// Alliance up to v0.5.1 deleted the validator record on removal while
		// leaving delegations behind. Without that record their shares cannot
		// be valued or released, so leave them in place without adding a queue
		// marker that ReleaseRemovedValidators cannot drain; the remaining
		// delegation index entries keep the address closed to Alliance
		// operations.
		logger.Warn("leaving alliance delegations to a removed validator in place: its record is gone and they cannot be valued",
			"validator", e.valAddr.String(),
			"delegations", e.delegations)
	}
	return nil
}

func (k Keeper) resetRedelegationUnbondingBalances(ctx context.Context) error {
	store := k.storeService.OpenKVStore(ctx)
	iter := storetypes.KVStorePrefixIterator(runtime.KVStoreAdapter(store), types.RedelegationKey)
	type record struct {
		key   []byte
		value types.Redelegation
	}
	var records []record
	for ; iter.Valid(); iter.Next() {
		var value types.Redelegation
		k.cdc.MustUnmarshal(iter.Value(), &value)
		records = append(records, record{bytes.Clone(iter.Key()), value})
	}
	if err := iter.Close(); err != nil {
		return err
	}
	for _, record := range records {
		record.value.UnbondingBalance = sdk.NewCoin(record.value.Balance.Denom, math.ZeroInt())
		if err := store.Set(record.key, k.cdc.MustMarshal(&record.value)); err != nil {
			return err
		}
	}
	return nil
}

func (k Keeper) backfillRedelegationLiabilities(
	ctx context.Context,
	delAddr sdk.AccAddress,
	dstVal sdk.ValAddress,
	coin sdk.Coin,
	undelegationCompletion time.Time,
) ([]types.RedelegationLiability, error) {
	type record struct {
		key        []byte
		completion time.Time
		value      types.Redelegation
	}
	store := k.storeService.OpenKVStore(ctx)
	iter := storetypes.KVStorePrefixIterator(runtime.KVStoreAdapter(store), types.GetRedelegationsKey(delAddr, coin.Denom, dstVal))
	var records []record
	for ; iter.Valid(); iter.Next() {
		completion := types.ParseRedelegationKeyForCompletionTime(iter.Key())
		if completion.After(undelegationCompletion) || completion.Before(sdk.UnwrapSDKContext(ctx).BlockTime()) {
			continue
		}
		var value types.Redelegation
		k.cdc.MustUnmarshal(iter.Value(), &value)
		records = append(records, record{bytes.Clone(iter.Key()), completion, value})
	}
	if err := iter.Close(); err != nil {
		return nil, err
	}

	remaining := coin.Amount
	liabilities := make([]types.RedelegationLiability, 0, len(records))
	for _, record := range records {
		if remaining.IsZero() {
			break
		}
		available := record.value.Balance.Amount.Sub(record.value.UnbondingBalance.Amount)
		allocated := math.MinInt(remaining, available)
		if !allocated.IsPositive() {
			continue
		}
		liabilities = append(liabilities, types.RedelegationLiability{
			SourceValidatorAddress:     record.value.SrcValidatorAddress,
			RedelegationCompletionTime: record.completion,
			Balance:                    sdk.NewCoin(coin.Denom, allocated),
		})
		record.value.UnbondingBalance = record.value.UnbondingBalance.AddAmount(allocated)
		if err := store.Set(record.key, k.cdc.MustMarshal(&record.value)); err != nil {
			return nil, err
		}
		remaining = remaining.Sub(allocated)
	}
	return liabilities, nil
}

// capRedelegationsAtCoverage lowers what an immature redelegation is still
// liable for to what its destination holds.
//
// Alliance up to v0.5.1 slashed a redelegation by taking shares from the
// destination delegation and left the recorded balance as it was, and a slash
// of the destination or a take rate lowers the delegation in the same way. In
// each case the record says more than is there to slash. Nothing brings the
// difference back, and an upgrade that stopped on it would stop on state every
// earlier slash leaves behind, so the record is corrected instead. When a
// destination still holds tokens and several sources point at it, coverage
// cannot tell which source lost them, so those records are left as they are
// and logged instead of stopping the upgrade.
func (k Keeper) capRedelegationsAtCoverage(ctx context.Context) error {
	type record struct {
		key   []byte
		value types.Redelegation
	}
	type group struct {
		delAddr sdk.AccAddress
		dstVal  sdk.ValAddress
		denom   string
		records []record
		sources map[string]struct{}
		// free is what the records say is still delegated at the destination.
		free math.Int
	}
	store := k.storeService.OpenKVStore(ctx)
	iter := storetypes.KVStorePrefixIterator(runtime.KVStoreAdapter(store), types.RedelegationKey)
	groups := map[string]*group{}
	// Groups are written in the order the store lists them, not in map order.
	var order []string
	for ; iter.Valid(); iter.Next() {
		var redelegation types.Redelegation
		k.cdc.MustUnmarshal(iter.Value(), &redelegation)
		delAddr, err := sdk.AccAddressFromBech32(redelegation.DelegatorAddress)
		if err != nil {
			_ = iter.Close()
			return fmt.Errorf("decode redelegation coverage address: %w", err)
		}
		dstVal, err := sdk.ValAddressFromBech32(redelegation.DstValidatorAddress)
		if err != nil {
			_ = iter.Close()
			return fmt.Errorf("decode redelegation coverage address: %w", err)
		}
		if redelegation.UnbondingBalance.Denom == "" {
			redelegation.UnbondingBalance = sdk.NewCoin(redelegation.Balance.Denom, math.ZeroInt())
		}
		id := delAddr.String() + "\x00" + dstVal.String() + "\x00" + redelegation.Balance.Denom
		g, found := groups[id]
		if !found {
			g = &group{
				delAddr: delAddr,
				dstVal:  dstVal,
				denom:   redelegation.Balance.Denom,
				sources: map[string]struct{}{},
				free:    math.ZeroInt(),
			}
			groups[id] = g
			order = append(order, id)
		}
		g.records = append(g.records, record{key: bytes.Clone(iter.Key()), value: redelegation})
		free := redelegation.Balance.Amount.Sub(redelegation.UnbondingBalance.Amount)
		if free.IsPositive() {
			g.sources[redelegation.SrcValidatorAddress] = struct{}{}
		}
		g.free = g.free.Add(free)
	}
	if err := iter.Close(); err != nil {
		return err
	}

	logger := k.Logger(sdk.UnwrapSDKContext(ctx))
	for _, id := range order {
		g := groups[id]
		delegated := math.ZeroInt()
		if delegation, found := k.GetDelegation(ctx, g.delAddr, g.dstVal, g.denom); found {
			// A delegation left behind by a deleted asset or a validator whose
			// Alliance record is gone holds nothing that can be valued or slashed.
			if asset, found := k.GetAssetByDenom(ctx, g.denom); found {
				if info, found := k.GetAllianceValidatorInfo(ctx, g.dstVal); found {
					validator := types.AllianceValidator{
						Validator:             &stakingtypes.Validator{OperatorAddress: g.dstVal.String()},
						AllianceValidatorInfo: &info,
					}
					if validator.ValidatorSharesWithDenom(g.denom).IsPositive() &&
						validator.TotalDelegationSharesWithDenom(g.denom).IsPositive() {
						delegated = types.GetDelegationTokens(delegation, validator, asset).Amount
					}
				}
			}
		}
		// Token and share rounding can leave a destination one token below
		// what was redelegated to it. That is not a loss to correct.
		if g.free.LTE(delegated.Add(math.OneInt())) {
			continue
		}
		// Destination coverage does not say which source caused a historic
		// shortfall. Dividing one source's slash across several source records
		// would silently end part of another source's slash exposure, and
		// failing here would stop the upgrade on a state a validator operator
		// can arrange. When tokens remain delegated at the destination, leave
		// the records as they are and log the discrepancy; when nothing is left
		// there, every source has zero coverage at the destination and can be
		// lowered to its unbonding balance.
		if len(g.sources) > 1 && delegated.IsPositive() {
			logger.Warn("leaving alliance redelegations as they are: destination coverage is ambiguous across sources",
				"delegator", g.delAddr.String(),
				"destination", g.dstVal.String(),
				"denom", g.denom,
				"sources", len(g.sources),
				"remains", g.free.String(),
				"delegated", delegated.String())
			continue
		}
		for _, record := range g.records {
			free := record.value.Balance.Amount.Sub(record.value.UnbondingBalance.Amount)
			covered := free.Mul(delegated).Quo(g.free)
			if covered.Equal(free) {
				continue
			}
			lowered := record.value.UnbondingBalance.Amount.Add(covered)
			logger.Info("lowered an alliance redelegation to what its destination holds",
				"delegator", record.value.DelegatorAddress,
				"source", record.value.SrcValidatorAddress,
				"destination", record.value.DstValidatorAddress,
				"from", record.value.Balance.String(),
				"to", lowered.String())
			record.value.Balance = sdk.NewCoin(g.denom, lowered)
			if err := store.Set(record.key, k.cdc.MustMarshal(&record.value)); err != nil {
				return err
			}
		}
	}
	return nil
}
