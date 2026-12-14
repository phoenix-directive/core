package keeper

import (
	"bytes"
	"context"
	"strings"

	"github.com/cosmos/cosmos-sdk/runtime"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"

	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/terra-money/core/v2/x/alliance/types"
)

// GetUnbondings returns the unbondings for a denomination, delegator, and validator.
func (k Keeper) GetUnbondings(
	ctx sdk.Context,
	denom string,
	delAddr sdk.AccAddress,
	valAddr sdk.ValAddress,
) ([]types.UnbondingDelegation, error) {
	if valAddr.Empty() {
		return nil, nil
	}
	return k.getIndexedUnbondings(ctx, denom, delAddr, types.GetUndelegationsIndexOrderedByValidatorKey(valAddr))
}

// CompleteUnbondings Go through all queued undelegations and send the tokens to the delAddrs
func (k Keeper) CompleteUnbondings(ctx context.Context) error {
	store := k.storeService.OpenKVStore(ctx)
	sdkCtx := sdk.UnwrapSDKContext(ctx)
	iter := k.IterateUndelegationsByCompletionTime(ctx, sdkCtx.BlockTime())
	defer iter.Close()
	for ; iter.Valid(); iter.Next() {
		var queued types.QueuedUndelegation
		completionTime, err := types.ParseUndelegationQueueKeyForCompletionTime(iter.Key())
		if err != nil {
			return err
		}
		k.cdc.MustUnmarshal(iter.Value(), &queued)
		for _, undel := range queued.Entries {
			delAddr, err := sdk.AccAddressFromBech32(undel.DelegatorAddress)
			if err != nil {
				return err
			}
			if err = k.bankKeeper.SendCoinsFromModuleToAccount(ctx, types.ModuleName, delAddr, sdk.NewCoins(undel.Balance)); err != nil {
				return err
			}
			valAddr, err := sdk.ValAddressFromBech32(undel.ValidatorAddress)
			if err != nil {
				return err
			}
			indexKey := types.GetUnbondingIndexKey(valAddr, completionTime, undel.Balance.Denom, delAddr)
			if err = store.Delete(indexKey); err != nil {
				return err
			}
			if err = store.Delete(types.GetUndelegationLiabilityIndexKey(delAddr, undel.Balance.Denom, valAddr, completionTime)); err != nil {
				return err
			}
		}
		if err := store.Delete(iter.Key()); err != nil {
			return err
		}
	}

	// Burn all "virtual" staking tokens in the module account
	moduleAddr := k.accountKeeper.GetModuleAddress(types.ModuleName)
	bondDenom, err := k.stakingKeeper.BondDenom(ctx)
	if err != nil {
		return err
	}
	// Those tokens are bond denom, and so would be the deposits of an Alliance
	// asset in that denom. CreateAlliance and InitGenesis refuse such an asset.
	// Should state hold one anyway, its deposits are not to be burned.
	if _, found := k.GetAssetByDenom(ctx, bondDenom); found {
		return nil
	}
	coin := k.bankKeeper.GetBalance(ctx, moduleAddr, bondDenom)
	if !coin.IsZero() {
		err := k.bankKeeper.BurnCoins(ctx, types.ModuleName, sdk.NewCoins(coin))
		if err != nil {
			return err
		}
	}
	return nil
}

// This method retun all in-progress unbondings for a given delegator address
func (k Keeper) GetUnbondingsByDelegator(
	ctx context.Context,
	delAddr sdk.AccAddress,
) (unbondingDelegations []types.UnbondingDelegation, err error) {
	// Get and iterate over all alliances
	for _, alliance := range k.GetAllAssets(ctx) {
		// Get the unbonding delegations for the current alliance
		unbondings, err := k.GetUnbondingsByDenomAndDelegator(ctx, alliance.Denom, delAddr)
		if err != nil {
			return nil, err
		}
		unbondingDelegations = append(unbondingDelegations, unbondings...)
	}
	return unbondingDelegations, err
}

// GetUnbondingsByDenomAndDelegator returns the matching unbondings across all validators.
func (k Keeper) GetUnbondingsByDenomAndDelegator(
	ctx context.Context,
	denom string,
	delAddr sdk.AccAddress,
) ([]types.UnbondingDelegation, error) {
	return k.getIndexedUnbondings(ctx, denom, delAddr, types.UndelegationByValidatorIndexKey)
}

func (k Keeper) getIndexedUnbondings(ctx context.Context, denom string, delAddr sdk.AccAddress, indexPrefix []byte) ([]types.UnbondingDelegation, error) {
	store := k.storeService.OpenKVStore(ctx)
	iter := storetypes.KVStorePrefixIterator(runtime.KVStoreAdapter(store), indexPrefix)
	defer iter.Close()
	suffix := types.GetPartialUnbondingKeySuffix(denom, delAddr)
	delegatorAddress := delAddr.String()
	var unbondings []types.UnbondingDelegation
	for ; iter.Valid(); iter.Next() {
		key := iter.Key()
		if !bytes.HasSuffix(key, suffix) {
			continue
		}
		completionTime, err := types.GetTimeFromUndelegationKey(key)
		if err != nil {
			return nil, err
		}
		b, err := store.Get(types.GetUndelegationQueueKey(completionTime, delAddr))
		if err != nil {
			return nil, err
		}

		var queue types.QueuedUndelegation
		if err := k.cdc.Unmarshal(b, &queue); err != nil {
			return nil, err
		}

		// Multiple index entries can point to the same queue. Match the full index so
		// each queued undelegation appears only under its own validator and denomination.
		for _, entry := range queue.Entries {
			if entry.Balance.Denom != denom || !strings.EqualFold(entry.DelegatorAddress, delegatorAddress) {
				continue
			}
			valAddr, err := sdk.ValAddressFromBech32(entry.ValidatorAddress)
			if err != nil || !bytes.Equal(key, types.GetUnbondingIndexKey(valAddr, completionTime, denom, delAddr)) {
				continue
			}
			unbondings = append(unbondings, types.UnbondingDelegation{
				ValidatorAddress: entry.ValidatorAddress,
				CompletionTime:   completionTime,
				Amount:           entry.Balance.Amount,
				Denom:            entry.Balance.Denom,
			})
		}
	}
	return unbondings, nil
}
