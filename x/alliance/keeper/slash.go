package keeper

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"cosmossdk.io/math"

	"github.com/cosmos/cosmos-sdk/runtime"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"

	"github.com/terra-money/core/v2/x/alliance/types"
)

// SlashValidator works by reducing the amount of validator shares for all alliance assets by a `fraction`
// This effectively reallocates tokens from slashed validators to good validators
// On top of slashing currently bonded delegations, we also slash re-delegations and un-delegations
// that are still in the progress of unbonding
func (k Keeper) SlashValidator(ctx context.Context, valAddr sdk.ValAddress, fraction math.LegacyDec) error {
	// Slashing must be checked otherwise we can end up slashing incorrect amounts
	if fraction.LTE(math.LegacyZeroDec()) || fraction.GT(math.LegacyOneDec()) {
		return fmt.Errorf("slashed fraction must be greater than 0 and less than or equal to 1: %d", fraction)
	}

	// Commit the share and balance updates together.
	slashCtx, writeSlash := sdk.UnwrapSDKContext(ctx).CacheContext()
	if _, err := k.stakingKeeper.GetValidator(slashCtx, valAddr); err != nil {
		return fmt.Errorf("validator with address %s does not exist", valAddr.String())
	}
	if valInfo, found := k.GetAllianceValidatorInfo(slashCtx, valAddr); found {
		// slashedValidatorShares accumulates the final validator shares after slashing
		slashedValidatorShares := sdk.NewDecCoins()
		for _, share := range valInfo.ValidatorShares {
			sharesToSlash := share.Amount.Mul(fraction)
			sharesAfterSlashing := sdk.NewDecCoinFromDec(share.Denom, share.Amount.Sub(sharesToSlash))
			slashedValidatorShares = slashedValidatorShares.Add(sharesAfterSlashing)
			asset, found := k.GetAssetByDenom(slashCtx, share.Denom)
			if !found {
				return types.ErrUnknownAsset
			}
			asset.TotalValidatorShares = asset.TotalValidatorShares.Sub(sharesToSlash)
			if err := k.SetAsset(slashCtx, asset); err != nil {
				return err
			}
		}
		valInfo.ValidatorShares = slashedValidatorShares
		if err := k.SetValidatorInfo(slashCtx, valAddr, valInfo); err != nil {
			return err
		}
	}

	err := k.slashRedelegations(slashCtx, valAddr, fraction)
	if err != nil {
		return err
	}

	err = k.slashUndelegations(slashCtx, valAddr, fraction)
	if err != nil {
		return err
	}
	writeSlash()
	return nil
}

// slashRedelegations slashes what was redelegated away from valAddr and has
// not matured. Each redelegation is slashed on its own branch of state: one
// that cannot be slashed is logged and skipped, because an error returned from
// here would discard the slash of every other delegation to valAddr.
func (k Keeper) slashRedelegations(ctx context.Context, valAddr sdk.ValAddress, fraction math.LegacyDec) error {
	sdkCtx := sdk.UnwrapSDKContext(ctx)
	type immature struct {
		key        []byte
		completion time.Time
	}
	var redelegations []immature
	redelegationIterator := k.IterateRedelegationsBySrcValidator(ctx, valAddr)
	for ; redelegationIterator.Valid(); redelegationIterator.Next() {
		redelegationKey, completion, err := types.ParseRedelegationIndexForRedelegationKey(redelegationIterator.Key())
		if err != nil {
			_ = redelegationIterator.Close()
			return err
		}
		// Skip if redelegation is already mature
		if completion.Before(sdkCtx.BlockTime()) {
			continue
		}
		redelegations = append(redelegations, immature{key: redelegationKey, completion: completion})
	}
	if err := redelegationIterator.Close(); err != nil {
		return err
	}

	for _, redelegation := range redelegations {
		err := isolated(ctx, func(ctx context.Context) error {
			return k.slashRedelegation(ctx, redelegation.key, redelegation.completion, fraction)
		})
		if err != nil {
			k.Logger(sdkCtx).Error("failed to slash an alliance redelegation",
				"validator", valAddr.String(), "completion", redelegation.completion, "error", err)
		}
	}
	return nil
}

// slashRedelegation takes the slash of one redelegation at its destination:
// first from what the delegator has since started unbonding there, then from
// what is still delegated, which is the order x/staking uses.
func (k Keeper) slashRedelegation(ctx context.Context, redelegationKey []byte, completion time.Time, fraction math.LegacyDec) error {
	store := k.storeService.OpenKVStore(ctx)
	b, err := store.Get(redelegationKey)
	if err != nil {
		return err
	}
	if b == nil {
		return nil
	}
	var redelegation types.Redelegation
	k.cdc.MustUnmarshal(b, &redelegation)
	tokensToSlash := fraction.MulInt(redelegation.Balance.Amount).TruncateInt()
	if tokensToSlash.IsZero() {
		return nil
	}
	denom := redelegation.Balance.Denom

	delAddr, err := sdk.AccAddressFromBech32(redelegation.DelegatorAddress)
	if err != nil {
		return err
	}
	dstValAddr, err := sdk.ValAddressFromBech32(redelegation.DstValidatorAddress)
	if err != nil {
		return err
	}
	srcValAddr, err := sdk.ValAddressFromBech32(redelegation.SrcValidatorAddress)
	if err != nil {
		return err
	}

	queued, err := k.liableUnbondings(ctx, delAddr, denom, dstValAddr)
	if err != nil {
		return err
	}
	remaining, err := k.slashUnbondingAtDestination(ctx, delAddr, srcValAddr, dstValAddr, denom, completion, tokensToSlash, queued)
	if err != nil {
		return err
	}
	takenFromUnbonding := tokensToSlash.Sub(remaining)
	if remaining.IsPositive() {
		if err = k.slashDelegationAtDestination(ctx, delAddr, dstValAddr, sdk.NewCoin(denom, remaining)); err != nil {
			return err
		}
	}

	// The whole slash is written off, including any part the destination could
	// not pay. Redelegated tokens leave the destination only through the
	// unbonding queue, where they keep their liability, so what the two
	// together could not pay has already been lost to a slash of the
	// destination or to the take rate.
	redelegation.Balance = redelegation.Balance.SubAmount(tokensToSlash)
	if redelegation.UnbondingBalance.Denom == "" {
		redelegation.UnbondingBalance = sdk.NewCoin(denom, math.ZeroInt())
	}
	if takenFromUnbonding.GT(redelegation.UnbondingBalance.Amount) {
		return fmt.Errorf("redelegation unbonding liability underflow at %x", redelegationKey)
	}
	redelegation.UnbondingBalance = redelegation.UnbondingBalance.SubAmount(takenFromUnbonding)
	return store.Set(redelegationKey, k.cdc.MustMarshal(&redelegation))
}

// liableUnbondings returns the keys of the queues that hold the delegator's
// undelegations of denom from the validator with a redelegation liability, in
// order of completion.
func (k Keeper) liableUnbondings(ctx context.Context, delAddr sdk.AccAddress, denom string, valAddr sdk.ValAddress) ([][]byte, error) {
	prefix := types.GetUndelegationLiabilityIndexPrefix(delAddr, denom, valAddr)
	iter := storetypes.KVStorePrefixIterator(runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx)), prefix)
	var queueKeys [][]byte
	for ; iter.Valid(); iter.Next() {
		completion, err := types.ParseUndelegationLiabilityIndexKey(iter.Key(), len(prefix))
		if err != nil {
			_ = iter.Close()
			return nil, err
		}
		queueKeys = append(queueKeys, types.GetUndelegationQueueKey(completion, delAddr))
	}
	return queueKeys, iter.Close()
}

// slashUnbondingAtDestination takes up to amount from what the delegator has
// unbonding at the destination of a redelegation and sends it to the fee
// collector, as slashUndelegations does. It returns what is left to take.
//
// Only the persisted liability for this exact source and redelegation is
// eligible. Completion-time ordering is not used as provenance.
func (k Keeper) slashUnbondingAtDestination(
	ctx context.Context,
	delAddr sdk.AccAddress,
	srcValAddr sdk.ValAddress,
	dstValAddr sdk.ValAddress,
	denom string,
	redelegationCompletion time.Time,
	amount math.Int,
	queueKeys [][]byte,
) (remaining math.Int, err error) {
	store := k.storeService.OpenKVStore(ctx)
	remaining = amount
	delegatorAddress, sourceValidatorAddress, validatorAddress := delAddr.String(), srcValAddr.String(), dstValAddr.String()
	for _, queueKey := range queueKeys {
		if remaining.IsZero() {
			break
		}
		b, err := store.Get(queueKey)
		if err != nil {
			return amount, err
		}
		if b == nil {
			continue
		}
		var queue types.QueuedUndelegation
		k.cdc.MustUnmarshal(b, &queue)
		taken := math.ZeroInt()
		for _, entry := range queue.Entries {
			if entry.Balance.Denom != denom ||
				!strings.EqualFold(entry.ValidatorAddress, validatorAddress) ||
				!strings.EqualFold(entry.DelegatorAddress, delegatorAddress) {
				continue
			}
			for i := range entry.RedelegationLiabilities {
				liability := &entry.RedelegationLiabilities[i]
				if liability.Balance.Denom != denom ||
					!strings.EqualFold(liability.SourceValidatorAddress, sourceValidatorAddress) ||
					!liability.RedelegationCompletionTime.Equal(redelegationCompletion) {
					continue
				}
				slashed := math.MinInt(remaining, math.MinInt(entry.Balance.Amount, liability.Balance.Amount))
				entry.Balance = entry.Balance.SubAmount(slashed)
				liability.Balance = liability.Balance.SubAmount(slashed)
				remaining = remaining.Sub(slashed)
				taken = taken.Add(slashed)
				if remaining.IsZero() {
					break
				}
			}
		}
		if taken.IsZero() {
			continue
		}
		if err = store.Set(queueKey, k.cdc.MustMarshal(&queue)); err != nil {
			return amount, err
		}
		err = k.bankKeeper.SendCoinsFromModuleToModule(ctx, types.ModuleName, k.feeCollectorName, sdk.NewCoins(sdk.NewCoin(denom, taken)))
		if err != nil {
			return amount, err
		}
	}
	return remaining, nil
}

// slashDelegationAtDestination removes the shares that stand for slashedCoin
// from what the delegator still has delegated at the destination of a
// redelegation, or all of them when there are fewer.
func (k Keeper) slashDelegationAtDestination(ctx context.Context, delAddr sdk.AccAddress, dstValAddr sdk.ValAddress, slashedCoin sdk.Coin) error {
	asset, found := k.GetAssetByDenom(ctx, slashedCoin.Denom)
	if !found {
		return nil
	}
	// The delegator may have undelegated everything it moved here.
	if _, found = k.GetDelegation(ctx, delAddr, dstValAddr, asset.Denom); !found {
		return nil
	}
	// A delegation whose validator record was deleted before v7 cannot be
	// valued or slashed. Returning nil lets slashRedelegation keep anything it
	// already took from the unbonding queue and write off the rest.
	if _, found = k.GetAllianceValidatorInfo(ctx, dstValAddr); !found {
		return nil
	}

	var dstVal types.AllianceValidator
	if _, err := k.stakingKeeper.GetValidator(ctx, dstValAddr); err == nil {
		dstVal, err = k.GetAllianceValidator(ctx, dstValAddr)
		if err != nil {
			return err
		}
		if _, err = k.ClaimDelegationRewards(ctx, delAddr, dstVal, asset.Denom); err != nil {
			return err
		}
	} else if errors.Is(err, stakingtypes.ErrNoValidatorFound) {
		// The staking validator is gone, but its Alliance delegation is still
		// live until the bounded removal release reaches it. Slash the stored
		// shares; rewards are left for the release path, which already knows
		// how to pay a removed validator.
		dstVal = k.removedAllianceValidator(ctx, dstValAddr)
	} else {
		return err
	}

	// Claiming rewards rewrites the delegation.
	delegation, found := k.GetDelegation(ctx, delAddr, dstValAddr, asset.Denom)
	if !found {
		return nil
	}

	sharesToSlash, err := k.ValidateDelegatedAmount(delegation, slashedCoin, dstVal, asset)
	if errors.Is(err, stakingtypes.ErrInsufficientShares) {
		// Less is delegated here than the slash asks for. Take what there is.
		sharesToSlash, err = delegation.Shares, nil
	}
	if err != nil {
		return err
	}
	if !sharesToSlash.IsPositive() {
		return nil
	}

	// The validator gives up the same part of its share of the asset as the
	// delegator gives up of the validator, which moves the slashed tokens to
	// every holder of the asset, as SlashValidator does. Taking delegator
	// shares alone would hand the tokens to the other delegators of this
	// validator, and back to the delegator itself when it is the only one.
	totalDelegationShares := dstVal.TotalDelegationSharesWithDenom(asset.Denom)
	if !totalDelegationShares.IsPositive() {
		return nil
	}
	validatorSharesToSlash := dstVal.ValidatorSharesWithDenom(asset.Denom).
		Mul(sharesToSlash).Quo(totalDelegationShares)
	asset.TotalValidatorShares = asset.TotalValidatorShares.Sub(validatorSharesToSlash)
	if err = k.SetAsset(ctx, asset); err != nil {
		return err
	}
	dstVal.ReduceShares(
		sdk.NewDecCoins(sdk.NewDecCoinFromDec(asset.Denom, sharesToSlash)),
		sdk.NewDecCoins(sdk.NewDecCoinFromDec(asset.Denom, validatorSharesToSlash)),
	)
	if err = k.SetValidator(ctx, dstVal); err != nil {
		return err
	}

	delegation.Shares = delegation.Shares.Sub(sharesToSlash)
	return k.SetDelegation(ctx, delAddr, dstValAddr, asset.Denom, delegation)
}

func (k Keeper) slashUndelegations(ctx context.Context, valAddr sdk.ValAddress, fraction math.LegacyDec) error {
	store := k.storeService.OpenKVStore(ctx)
	sdkCtx := sdk.UnwrapSDKContext(ctx)
	validatorAddress := valAddr.String()
	undelegationIterator := k.IterateUndelegationsBySrcValidator(ctx, valAddr)
	defer undelegationIterator.Close()
	for ; undelegationIterator.Valid(); undelegationIterator.Next() {
		undelegationKey, completion, denom, err := types.ParseUnbondingIndexKey(undelegationIterator.Key())
		if err != nil {
			return err
		}
		// Skip if undelegation is already mature
		if completion.Before(sdkCtx.BlockTime()) {
			continue
		}
		b, err := store.Get(undelegationKey)
		if err != nil {
			return err
		}
		var undelegations types.QueuedUndelegation
		k.cdc.MustUnmarshal(b, &undelegations)

		// Slash undelegations by sending slashed tokens to fee pool
		for _, entry := range undelegations.Entries {
			if entry.Balance.Denom != denom || !strings.EqualFold(entry.ValidatorAddress, validatorAddress) {
				continue
			}
			tokensToSlash := fraction.MulInt(entry.Balance.Amount).TruncateInt()
			if err = k.reduceUndelegationLiabilities(ctx, entry, fraction, tokensToSlash); err != nil {
				return err
			}
			entry.Balance = sdk.NewCoin(entry.Balance.Denom, entry.Balance.Amount.Sub(tokensToSlash))
			coinToSlash := sdk.NewCoin(entry.Balance.Denom, tokensToSlash)
			err = k.bankKeeper.SendCoinsFromModuleToModule(ctx, types.ModuleName, k.feeCollectorName, sdk.NewCoins(coinToSlash))
			if err != nil {
				return err
			}
		}
		b = k.cdc.MustMarshal(&undelegations)
		err = store.Set(undelegationKey, b)
		if err != nil {
			return err
		}
	}
	return nil
}

// reduceUndelegationLiabilities removes provenance along with funds slashed at
// the destination. Each redelegation liability receives the same slash
// fraction; rounding dust is consumed from direct funds first and then
// assigned deterministically.
//
// A redelegation record is deleted when it matures, but an undelegation it
// backed can complete later. Such a liability is stale: the source exposure
// has ended and no later source slash can reach the record. It is dropped
// before the destination slash is allocated; a missing record that is still
// immature is corruption.
func (k Keeper) reduceUndelegationLiabilities(ctx context.Context, entry *types.Undelegation, fraction math.LegacyDec, amount math.Int) error {
	delAddr, err := sdk.AccAddressFromBech32(entry.DelegatorAddress)
	if err != nil {
		return err
	}
	dstValAddr, err := sdk.ValAddressFromBech32(entry.ValidatorAddress)
	if err != nil {
		return err
	}
	now := sdk.UnwrapSDKContext(ctx).BlockTime()
	store := k.storeService.OpenKVStore(ctx)
	live := make([]types.RedelegationLiability, 0, len(entry.RedelegationLiabilities))
	for _, liability := range entry.RedelegationLiabilities {
		if liability.Balance.Denom != entry.Balance.Denom || liability.Balance.Amount.IsNegative() {
			return fmt.Errorf("invalid redelegation liability on undelegation for %s", entry.DelegatorAddress)
		}
		srcValAddr, err := sdk.ValAddressFromBech32(liability.SourceValidatorAddress)
		if err != nil {
			return err
		}
		key := types.GetRedelegationKey(
			delAddr, entry.Balance.Denom, srcValAddr, dstValAddr, liability.RedelegationCompletionTime,
		)
		b, err := store.Get(key)
		if err != nil {
			return err
		}
		if b == nil {
			if liability.RedelegationCompletionTime.After(now) {
				return fmt.Errorf("redelegation liability points to missing record %x", key)
			}
			continue
		}
		live = append(live, liability)
	}
	entry.RedelegationLiabilities = live

	liabilityTotal := math.ZeroInt()
	reductions := make([]math.Int, len(entry.RedelegationLiabilities))
	reducedTotal := math.ZeroInt()
	for i, liability := range entry.RedelegationLiabilities {
		liabilityTotal = liabilityTotal.Add(liability.Balance.Amount)
		reductions[i] = fraction.MulInt(liability.Balance.Amount).TruncateInt()
		reducedTotal = reducedTotal.Add(reductions[i])
	}
	if liabilityTotal.GT(entry.Balance.Amount) {
		return fmt.Errorf("redelegation liabilities exceed undelegation balance for %s", entry.DelegatorAddress)
	}
	remaining := amount.Sub(reducedTotal)
	if remaining.IsNegative() {
		return fmt.Errorf("liability slash exceeds undelegation slash for %s", entry.DelegatorAddress)
	}
	remaining = remaining.Sub(math.MinInt(remaining, entry.Balance.Amount.Sub(liabilityTotal)))
	for i, liability := range entry.RedelegationLiabilities {
		if remaining.IsZero() {
			break
		}
		extra := math.MinInt(remaining, liability.Balance.Amount.Sub(reductions[i]))
		reductions[i] = reductions[i].Add(extra)
		remaining = remaining.Sub(extra)
	}
	if remaining.IsPositive() {
		return fmt.Errorf("could not allocate undelegation liability slash of %s", amount)
	}

	for i := range entry.RedelegationLiabilities {
		liability := &entry.RedelegationLiabilities[i]
		reduced := reductions[i]
		if !reduced.IsPositive() {
			continue
		}
		srcValAddr, err := sdk.ValAddressFromBech32(liability.SourceValidatorAddress)
		if err != nil {
			return err
		}
		key := types.GetRedelegationKey(
			delAddr, entry.Balance.Denom, srcValAddr, dstValAddr, liability.RedelegationCompletionTime,
		)
		b, err := store.Get(key)
		if err != nil {
			return err
		}
		if b == nil {
			return fmt.Errorf("redelegation liability points to missing record %x", key)
		}
		var redelegation types.Redelegation
		k.cdc.MustUnmarshal(b, &redelegation)
		if redelegation.UnbondingBalance.Denom == "" {
			redelegation.UnbondingBalance = sdk.NewCoin(entry.Balance.Denom, math.ZeroInt())
		}
		if reduced.GT(redelegation.Balance.Amount) || reduced.GT(redelegation.UnbondingBalance.Amount) {
			return fmt.Errorf("redelegation liability underflow at %x", key)
		}
		redelegation.Balance = redelegation.Balance.SubAmount(reduced)
		redelegation.UnbondingBalance = redelegation.UnbondingBalance.SubAmount(reduced)
		if err := store.Set(key, k.cdc.MustMarshal(&redelegation)); err != nil {
			return err
		}
		liability.Balance = liability.Balance.SubAmount(reduced)
	}
	return nil
}
