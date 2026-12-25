package keeper

import (
	"errors"
	"fmt"
	"time"

	"cosmossdk.io/math"
	abci "github.com/cometbft/cometbft/abci/types"
	"github.com/cosmos/cosmos-sdk/runtime"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"

	"github.com/terra-money/core/v2/x/alliance/types"
)

func (k Keeper) InitGenesis(ctx sdk.Context, g *types.GenesisState) []abci.ValidatorUpdate {
	if err := k.SetParams(ctx, g.Params); err != nil {
		panic(err)
	}
	bondDenom, err := k.stakingKeeper.BondDenom(ctx)
	if err != nil {
		panic(err)
	}
	for _, asset := range g.Assets {
		if err := sdk.ValidateDenom(asset.Denom); err != nil {
			panic(err)
		}
		if asset.Denom == bondDenom {
			panic(fmt.Errorf("%w: the staking bond denom %s cannot be an alliance asset", types.ErrInvalidGenesisState, bondDenom))
		}
		if err := k.SetAsset(ctx, asset); err != nil {
			panic(err)
		}

	}

	// Import the queue before the state that can infer legacy entries. The
	// explicit list preserves removals even when an operator created the
	// validator again at the same address before the bounded release finished.
	for _, validatorAddress := range g.RemovedValidators {
		valAddr, err := sdk.ValAddressFromBech32(validatorAddress)
		if err != nil {
			panic(err)
		}
		if err = k.QueueRemovedValidator(ctx, valAddr); err != nil {
			panic(err)
		}
	}

	// Genesis files written before removed_validators existed still need a
	// safe way out for Alliance validator records whose staking validator is
	// absent. Delegations whose validator record is already gone cannot be
	// valued or released; their index entries keep the address closed without
	// queueing work that ReleaseRemovedValidators cannot drain.
	queueIfRemoved := func(valAddr sdk.ValAddress) {
		if _, err := k.stakingKeeper.GetValidator(ctx, valAddr); !errors.Is(err, stakingtypes.ErrNoValidatorFound) {
			return
		}
		if err := k.QueueRemovedValidator(ctx, valAddr); err != nil {
			panic(err)
		}
	}

	for _, val := range g.ValidatorInfos {
		valAddr, _ := sdk.ValAddressFromBech32(val.ValidatorAddress)
		if err := k.SetValidatorInfo(ctx, valAddr, val.Validator); err != nil {
			panic(err)
		}
		queueIfRemoved(valAddr)
	}

	for _, delegation := range g.Delegations {
		delAddr, _ := sdk.AccAddressFromBech32(delegation.DelegatorAddress)
		valAddr, _ := sdk.ValAddressFromBech32(delegation.ValidatorAddress)
		if err := k.SetDelegation(ctx, delAddr, valAddr, delegation.Denom, delegation); err != nil {
			panic(err)
		}
	}

	for _, redelegationState := range g.Redelegations {
		delAddr, _ := sdk.AccAddressFromBech32(redelegationState.Redelegation.DelegatorAddress)
		srcValAddr, _ := sdk.ValAddressFromBech32(redelegationState.Redelegation.SrcValidatorAddress)
		dstValAddr, _ := sdk.ValAddressFromBech32(redelegationState.Redelegation.DstValidatorAddress)

		if err := k.addRedelegation(ctx, delAddr, srcValAddr, dstValAddr, redelegationState.Redelegation.Balance, redelegationState.CompletionTime); err != nil {
			panic(err)
		}
		// addRedelegation knows only the balance. What the queued undelegations
		// below hold of it has to come back with it, or a slash finds
		// liabilities the redelegation does not account for.
		if err := k.addRedelegationUnbonding(ctx, delAddr, srcValAddr, dstValAddr, redelegationState.Redelegation, redelegationState.CompletionTime); err != nil {
			panic(err)
		}
	}

	for _, undelegationState := range g.Undelegations {
		if len(undelegationState.Undelegation.Entries) == 0 {
			continue
		}
		delAddr, _ := sdk.AccAddressFromBech32(undelegationState.Undelegation.Entries[0].DelegatorAddress)
		if err := k.setQueuedUndelegations(ctx, undelegationState.CompletionTime, delAddr, undelegationState.Undelegation); err != nil {
			panic(err)
		}
		for _, undelegation := range undelegationState.Undelegation.Entries {
			valAddr, _ := sdk.ValAddressFromBech32(undelegation.ValidatorAddress)
			if err := k.setUnbondingIndexByVal(ctx, valAddr, undelegationState.CompletionTime, delAddr, undelegation.Balance.Denom); err != nil {
				panic(err)
			}
			if len(undelegation.RedelegationLiabilities) == 0 {
				continue
			}
			if err := k.setUndelegationLiabilityIndex(ctx, delAddr, undelegation.Balance.Denom, valAddr, undelegationState.CompletionTime); err != nil {
				panic(err)
			}
		}
	}

	for _, rewardWeightSnapshot := range g.RewardWeightChangeSnaphots {
		valAddr, _ := sdk.ValAddressFromBech32(rewardWeightSnapshot.Validator)
		if err := k.setRewardWeightChangeSnapshot(ctx, rewardWeightSnapshot.Denom, valAddr, rewardWeightSnapshot.Height, rewardWeightSnapshot.Snapshot); err != nil {
			panic(err)
		}
	}

	return []abci.ValidatorUpdate{}
}

// addRedelegationUnbonding adds to a stored redelegation the part of an
// imported one that is held in undelegation queues.
func (k Keeper) addRedelegationUnbonding(
	ctx sdk.Context,
	delAddr sdk.AccAddress,
	srcVal sdk.ValAddress,
	dstVal sdk.ValAddress,
	imported types.Redelegation,
	completionTime time.Time,
) error {
	unbonding := imported.UnbondingBalance
	// A redelegation that never had anything unbonding carries no denom here.
	if unbonding.Denom == "" {
		return nil
	}
	if unbonding.Denom != imported.Balance.Denom || unbonding.Amount.IsNil() || unbonding.Amount.IsNegative() {
		return fmt.Errorf("%w: unbonding balance %s of a redelegation of %s", types.ErrInvalidGenesisState, unbonding, imported.Balance)
	}
	store := k.storeService.OpenKVStore(ctx)
	key := types.GetRedelegationKey(delAddr, imported.Balance.Denom, srcVal, dstVal, completionTime)
	b, err := store.Get(key)
	if err != nil {
		return err
	}
	var redelegation types.Redelegation
	k.cdc.MustUnmarshal(b, &redelegation)
	if redelegation.UnbondingBalance.Denom == "" {
		redelegation.UnbondingBalance = sdk.NewCoin(unbonding.Denom, math.ZeroInt())
	}
	redelegation.UnbondingBalance = redelegation.UnbondingBalance.Add(unbonding)
	if redelegation.UnbondingBalance.Amount.GT(redelegation.Balance.Amount) {
		return fmt.Errorf("%w: a redelegation of %s has %s unbonding", types.ErrInvalidGenesisState, redelegation.Balance, redelegation.UnbondingBalance)
	}
	return store.Set(key, k.cdc.MustMarshal(&redelegation))
}

func (k Keeper) ExportGenesis(ctx sdk.Context) *types.GenesisState {
	state := types.GenesisState{}
	store := k.storeService.OpenKVStore(ctx)
	removed := storetypes.KVStorePrefixIterator(runtime.KVStoreAdapter(store), types.RemovedValidatorQueueKey)
	for ; removed.Valid(); removed.Next() {
		state.RemovedValidators = append(state.RemovedValidators, types.ParseRemovedValidatorQueueKey(removed.Key()).String())
	}
	if err := removed.Close(); err != nil {
		panic(err)
	}
	assets := k.GetAllAssets(ctx)
	for _, asset := range assets {
		state.Assets = append(state.Assets, *asset)
	}

	if err := k.IterateAllianceValidatorInfo(ctx, func(valAddr sdk.ValAddress, info types.AllianceValidatorInfo) (stop bool) {
		state.ValidatorInfos = append(state.ValidatorInfos, types.ValidatorInfoState{
			ValidatorAddress: valAddr.String(),
			Validator:        info,
		})
		return false
	}); err != nil {
		panic(err)
	}

	if err := k.IterateDelegations(ctx, func(d types.Delegation) (stop bool) {
		state.Delegations = append(state.Delegations, d)
		return false
	}); err != nil {
		panic(err)
	}

	k.IterateRedelegations(ctx, func(r types.Redelegation, completionTime time.Time) (stop bool) {
		state.Redelegations = append(state.Redelegations, types.RedelegationState{
			CompletionTime: completionTime,
			Redelegation:   r,
		})
		return false
	})

	k.IterateUndelegations(ctx, func(u types.QueuedUndelegation, completionTime time.Time) (stop bool) {
		state.Undelegations = append(state.Undelegations, types.UndelegationState{
			CompletionTime: completionTime,
			Undelegation:   u,
		})
		return false
	})

	k.IterateAllWeightChangeSnapshot(ctx, func(denom string, valAddr sdk.ValAddress, height uint64, snapshot types.RewardWeightChangeSnapshot) bool {
		state.RewardWeightChangeSnaphots = append(state.RewardWeightChangeSnaphots, types.RewardWeightChangeSnapshotState{
			Height:    height,
			Validator: valAddr.String(),
			Denom:     denom,
			Snapshot:  snapshot,
		})
		return false
	})

	state.Params = types.Params{
		RewardDelayTime:       k.RewardDelayTime(ctx),
		TakeRateClaimInterval: k.RewardClaimInterval(ctx),
		LastTakeRateClaimTime: k.LastRewardClaimTime(ctx),
	}

	return &state
}
