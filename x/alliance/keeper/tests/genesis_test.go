package tests_test

import (
	"bytes"
	"fmt"
	"sort"
	"testing"
	"time"

	"cosmossdk.io/math"

	minttypes "github.com/cosmos/cosmos-sdk/x/mint/types"
	teststaking "github.com/cosmos/cosmos-sdk/x/staking/testutil"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"

	"github.com/terra-money/core/v2/x/alliance/keeper"
	test_helpers "github.com/terra-money/core/v2/x/alliance/testutil"
	"github.com/terra-money/core/v2/x/alliance/types"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"
)

func TestGenesis(t *testing.T) {
	app, ctx := createTestContext(t)
	app.AllianceKeeper.InitGenesis(ctx, &types.GenesisState{
		Params: types.Params{
			RewardDelayTime:       time.Duration(1000000),
			TakeRateClaimInterval: time.Duration(1000000),
			LastTakeRateClaimTime: time.Unix(0, 0).UTC(),
		},
		Assets: []types.AllianceAsset{
			types.NewAllianceAsset(AllianceDenom, math.LegacyNewDec(1), math.LegacyZeroDec(), math.LegacyNewDec(2), math.LegacyZeroDec(), ctx.BlockTime()),
		},
	})

	delay := app.AllianceKeeper.RewardDelayTime(ctx)
	require.Equal(t, time.Duration(1000000), delay)

	interval := app.AllianceKeeper.RewardClaimInterval(ctx)
	require.Equal(t, time.Duration(1000000), interval)

	lastClaimTime := app.AllianceKeeper.LastRewardClaimTime(ctx)
	require.Equal(t, time.Unix(0, 0).UTC(), lastClaimTime)

	assets := app.AllianceKeeper.GetAllAssets(ctx)
	require.Equal(t, 1, len(assets))
	require.Equal(t, &types.AllianceAsset{
		Denom:                AllianceDenom,
		RewardWeight:         math.LegacyNewDec(1.0),
		RewardWeightRange:    types.RewardWeightRange{Min: math.LegacyZeroDec(), Max: math.LegacyNewDec(2.0)},
		TakeRate:             math.LegacyNewDec(0.0),
		TotalTokens:          math.ZeroInt(),
		TotalValidatorShares: math.LegacyZeroDec(),
		RewardStartTime:      ctx.BlockTime(),
		RewardChangeRate:     math.LegacyOneDec(),
		RewardChangeInterval: 0,
	}, assets[0])
}

func TestExportAndImportGenesis(t *testing.T) {
	app, ctx := createTestContext(t)
	ctx = ctx.WithBlockTime(time.Now()).WithBlockHeight(1)
	app.AllianceKeeper.InitGenesis(ctx, &types.GenesisState{
		Params: types.Params{
			RewardDelayTime:       time.Duration(1000000),
			TakeRateClaimInterval: time.Duration(1000000),
			LastTakeRateClaimTime: time.Unix(0, 0).UTC(),
		},
		Assets: []types.AllianceAsset{},
	})

	// All the addresses needed
	delegations, err := app.StakingKeeper.GetAllDelegations(ctx)
	require.NoError(t, err)
	require.Len(t, delegations, 1)
	delAddr, err := sdk.AccAddressFromBech32(delegations[0].DelegatorAddress)
	require.NoError(t, err)
	valAddr, err := sdk.ValAddressFromBech32(delegations[0].ValidatorAddress)
	require.NoError(t, err)
	val1, err := app.AllianceKeeper.GetAllianceValidator(ctx, valAddr)
	require.NoError(t, err)
	addrs := test_helpers.AddTestAddrsIncremental(app, ctx, 3, sdk.NewCoins(
		sdk.NewCoin(AllianceDenom, math.NewInt(1000_000)),
		sdk.NewCoin(AllianceDenomTwo, math.NewInt(1000_000)),
	))
	valAddr2 := sdk.ValAddress(addrs[0])
	_val2 := teststaking.NewValidator(t, valAddr2, test_helpers.CreateTestPubKeys(1)[0])
	test_helpers.RegisterNewValidator(t, app, ctx, _val2)
	val2, err := app.AllianceKeeper.GetAllianceValidator(ctx, valAddr2)
	require.NoError(t, err)

	// Add alliance asset
	err = app.AllianceKeeper.CreateAlliance(ctx, &types.MsgCreateAllianceProposal{
		Title:                "",
		Description:          "",
		Denom:                AllianceDenom,
		RewardWeight:         math.LegacyNewDec(1),
		RewardWeightRange:    types.RewardWeightRange{Min: math.LegacyNewDec(0), Max: math.LegacyNewDec(5)},
		TakeRate:             math.LegacyNewDec(0),
		RewardChangeRate:     math.LegacyMustNewDecFromStr("0.5"),
		RewardChangeInterval: time.Hour * 24,
	})
	require.NoError(t, err)

	// Delegate
	delegationCoin := sdk.NewCoin(AllianceDenom, math.NewInt(1000_000_000))
	err = app.BankKeeper.MintCoins(ctx, minttypes.ModuleName, sdk.NewCoins(delegationCoin))
	require.NoError(t, err)
	err = app.BankKeeper.SendCoinsFromModuleToAccount(ctx, minttypes.ModuleName, delAddr, sdk.NewCoins(delegationCoin))
	require.NoError(t, err)
	_, err = app.AllianceKeeper.Delegate(ctx, delAddr, val1, delegationCoin)
	require.NoError(t, err)

	// Redelegate
	_, err = app.AllianceKeeper.Redelegate(ctx, delAddr, val1, val2, sdk.NewCoin(AllianceDenom, math.NewInt(500_000_000)))
	require.NoError(t, err)

	// Undelegate
	_, err = app.AllianceKeeper.Undelegate(ctx, delAddr, val1, sdk.NewCoin(AllianceDenom, math.NewInt(500_000_000)))
	require.NoError(t, err)

	// Trigger update asset
	ctx = ctx.WithBlockTime(ctx.BlockTime().Add(time.Hour * 25)).WithBlockHeight(ctx.BlockHeight() + 1)
	err = app.AllianceKeeper.UpdateAllianceAsset(ctx, types.NewAllianceAsset(AllianceDenom, math.LegacyMustNewDecFromStr("0.5"), math.LegacyZeroDec(), math.LegacyOneDec(), math.LegacyZeroDec(), ctx.BlockTime()))
	require.NoError(t, err)

	genesisState := app.AllianceKeeper.ExportGenesis(ctx)
	require.NotNil(t, genesisState.Params)
	require.Greater(t, len(genesisState.Assets), 0)
	require.Greater(t, len(genesisState.ValidatorInfos), 0)
	require.Greater(t, len(genesisState.Delegations), 0)
	require.Greater(t, len(genesisState.Undelegations), 0)
	require.Greater(t, len(genesisState.Redelegations), 0)
	require.Greater(t, len(genesisState.RewardWeightChangeSnaphots), 0)

	store := app.AllianceKeeper.StoreService().OpenKVStore(ctx)
	iter, err := store.Iterator(nil, nil)
	require.NoError(t, err)

	// Init a new app
	app, ctx = createTestContext(t)
	ctx = ctx.WithBlockTime(time.Now()).WithBlockHeight(1)

	app.AllianceKeeper.InitGenesis(ctx, genesisState)

	// Check all items in the alliance store match
	iter2, err := store.Iterator(nil, nil)
	require.NoError(t, err)
	for ; iter.Valid(); iter.Next() {
		require.Equal(t, iter.Key(), iter2.Key())
		require.Equal(t, iter.Value(), iter2.Value())
		iter2.Next()
	}
}

func TestGenesisLastRewardClaimTime(t *testing.T) {
	app, ctx := createTestContext(t)
	ctx = ctx.WithBlockTime(time.Now()).WithBlockHeight(1)
	params := types.DefaultParams()
	app.AllianceKeeper.InitGenesis(ctx, &types.GenesisState{
		Params: params,
		Assets: []types.AllianceAsset{},
	})

	assets := app.AllianceKeeper.GetAllAssets(ctx)
	_, err := app.AllianceKeeper.DeductAssetsHook(ctx, assets)
	require.NoError(t, err)
	require.Equal(t, app.AllianceKeeper.LastRewardClaimTime(ctx), ctx.BlockTime())
}

// allianceStore returns what the module has stored and a genesis export is
// expected to carry.
func allianceStore(t *testing.T, app *test_helpers.App, ctx sdk.Context) map[string][]byte {
	t.Helper()
	iter, err := app.AllianceKeeper.StoreService().OpenKVStore(ctx).Iterator(nil, nil)
	require.NoError(t, err)
	stored := map[string][]byte{}
	for ; iter.Valid(); iter.Next() {
		// The flag that a rebalance is due is not part of the genesis state.
		if bytes.Equal(iter.Key(), types.AssetRebalanceQueueKey) {
			continue
		}
		stored[string(iter.Key())] = append([]byte{}, iter.Value()...)
	}
	require.NoError(t, iter.Close())
	return stored
}

// requireSameStore fails with the keys that differ, which is easier to read
// than two dumps of the store.
func requireSameStore(t *testing.T, before, after map[string][]byte) {
	t.Helper()
	var differing []string
	for key, value := range before {
		if stored, found := after[key]; !found || !bytes.Equal(stored, value) {
			differing = append(differing, fmt.Sprintf("%x: %x -> %x", key, value, after[key]))
		}
	}
	for key, value := range after {
		if _, found := before[key]; !found {
			differing = append(differing, fmt.Sprintf("%x: added %x", key, value))
		}
	}
	sort.Strings(differing)
	require.Empty(t, differing)
}

// roundTripGenesis exports the module's state, empties its store and imports
// what was exported, as a chain restarted from an export does.
func roundTripGenesis(t *testing.T, app *test_helpers.App, ctx sdk.Context) {
	t.Helper()
	exported := app.AllianceKeeper.ExportGenesis(ctx)
	store := app.AllianceKeeper.StoreService().OpenKVStore(ctx)
	for key := range allianceStore(t, app, ctx) {
		require.NoError(t, store.Delete([]byte(key)))
	}
	app.AllianceKeeper.InitGenesis(ctx, exported)
}

// A redelegation records how much of it is in undelegation queues, and the
// queued undelegations record which redelegation they are liable for. Import
// used to restore the second without the first, after which a slash of the
// source took nothing and a slash of the destination failed outright.
func TestGenesisRoundTripKeepsRedelegationLiabilities(t *testing.T) {
	setup := func(t *testing.T) (*test_helpers.App, sdk.Context, sdk.ValAddress, sdk.ValAddress, sdk.AccAddress) {
		app, ctx, srcAddr, dstAddr, mover := redelegationFromSharedValidator(t)
		dst, err := app.AllianceKeeper.GetAllianceValidator(ctx, dstAddr)
		require.NoError(t, err)
		_, err = app.AllianceKeeper.Undelegate(ctx, mover, dst, sdk.NewInt64Coin(AllianceDenom, 95))
		require.NoError(t, err)
		before := allianceStore(t, app, ctx)
		roundTripGenesis(t, app, ctx)
		requireSameStore(t, before, allianceStore(t, app, ctx))
		return app, ctx, srcAddr, dstAddr, mover
	}

	t.Run("source slash", func(t *testing.T) {
		app, ctx, srcAddr, dstAddr, mover := setup(t)
		require.NoError(t, app.AllianceKeeper.SlashValidator(ctx, srcAddr, math.LegacyNewDecWithPrec(1, 1)))
		require.Equal(t, math.NewInt(85), queuedAt(t, app, ctx, mover, dstAddr))
	})
	t.Run("destination slash", func(t *testing.T) {
		app, ctx, _, dstAddr, mover := setup(t)
		require.NoError(t, app.AllianceKeeper.SlashValidator(ctx, dstAddr, math.LegacyNewDecWithPrec(1, 1)))
		require.Equal(t, math.NewInt(86), queuedAt(t, app, ctx, mover, dstAddr))
	})
}

// Import preserves an explicit removal marker. This also exercises the legacy
// fallback that infers the marker when x/staking no longer has the validator.
func TestGenesisImportQueuesRemovedValidators(t *testing.T) {
	app, ctx, _, dstAddr, mover := redelegationFromSharedValidator(t)
	validator, err := app.StakingKeeper.GetValidator(ctx, dstAddr)
	require.NoError(t, err)
	validator.Status = stakingtypes.Unbonded
	require.NoError(t, app.StakingKeeper.SetValidator(ctx, validator))
	require.NoError(t, app.StakingKeeper.RemoveValidator(ctx, dstAddr))
	require.True(t, app.AllianceKeeper.IsValidatorRemovalQueued(ctx, dstAddr))

	before := allianceStore(t, app, ctx)
	roundTripGenesis(t, app, ctx)
	requireSameStore(t, before, allianceStore(t, app, ctx))

	require.NoError(t, app.AllianceKeeper.ReleaseRemovedValidators(ctx, 100))
	_, found := app.AllianceKeeper.GetDelegation(ctx, mover, dstAddr, AllianceDenom)
	require.False(t, found)
	require.Equal(t, math.NewInt(100), queuedAt(t, app, ctx, mover, dstAddr))
	require.False(t, app.AllianceKeeper.IsValidatorRemovalQueued(ctx, dstAddr))
}

// A validator can be created again at the same operator address before the
// bounded release reaches all of its Alliance delegations. The explicit
// genesis marker must survive that state: x/staking presence alone cannot
// distinguish the new validator from the old one being released.
func TestGenesisRoundTripKeepsRemovedValidatorQueueAfterRecreation(t *testing.T) {
	app, ctx, _, dstAddr, mover := redelegationFromSharedValidator(t)
	validator, err := app.StakingKeeper.GetValidator(ctx, dstAddr)
	require.NoError(t, err)
	validator.Status = stakingtypes.Unbonded
	require.NoError(t, app.StakingKeeper.SetValidator(ctx, validator))
	require.NoError(t, app.StakingKeeper.RemoveValidator(ctx, dstAddr))
	require.True(t, app.AllianceKeeper.IsValidatorRemovalQueued(ctx, dstAddr))

	test_helpers.RegisterNewValidator(t, app, ctx, teststaking.NewValidator(t, dstAddr, test_helpers.CreateTestPubKeys(1)[0]))
	before := allianceStore(t, app, ctx)
	exported := app.AllianceKeeper.ExportGenesis(ctx)
	require.Equal(t, []string{dstAddr.String()}, exported.RemovedValidators)
	roundTripGenesis(t, app, ctx)
	requireSameStore(t, before, allianceStore(t, app, ctx))
	require.True(t, app.AllianceKeeper.IsValidatorRemovalQueued(ctx, dstAddr))

	require.NoError(t, app.AllianceKeeper.ReleaseRemovedValidators(ctx, 100))
	_, found := app.AllianceKeeper.GetDelegation(ctx, mover, dstAddr, AllianceDenom)
	require.False(t, found)
	require.False(t, app.AllianceKeeper.IsValidatorRemovalQueued(ctx, dstAddr))
}

func TestGenesisRefusesMoreUnbondingThanWasRedelegated(t *testing.T) {
	app, ctx, _, dstAddr, mover := redelegationFromSharedValidator(t)
	dst, err := app.AllianceKeeper.GetAllianceValidator(ctx, dstAddr)
	require.NoError(t, err)
	_, err = app.AllianceKeeper.Undelegate(ctx, mover, dst, sdk.NewInt64Coin(AllianceDenom, 95))
	require.NoError(t, err)
	exported := app.AllianceKeeper.ExportGenesis(ctx)
	require.Len(t, exported.Redelegations, 1)
	exported.Redelegations[0].Redelegation.UnbondingBalance = sdk.NewInt64Coin(AllianceDenom, 101)

	store := app.AllianceKeeper.StoreService().OpenKVStore(ctx)
	for key := range allianceStore(t, app, ctx) {
		require.NoError(t, store.Delete([]byte(key)))
	}
	require.PanicsWithError(t,
		"invalid genesis state: a redelegation of 100alliance has 101alliance unbonding",
		func() { app.AllianceKeeper.InitGenesis(ctx, exported) })
}

// Genesis export/import of a pre-v7 removed validator (delegation present,
// validator record gone) preserves the exact store without re-queueing work
// that ReleaseRemovedValidators cannot drain, and keeps the address closed if
// the validator is later created again.
func TestGenesisRoundTripPreservesRecordlessRemovedValidator(t *testing.T) {
	app, ctx, _, dstAddr, mover := redelegationFromSharedValidator(t)
	removeValidatorTheWayV051Did(t, app, ctx, dstAddr)

	before := allianceStore(t, app, ctx)
	roundTripGenesis(t, app, ctx)
	requireSameStore(t, before, allianceStore(t, app, ctx))
	require.False(t, app.AllianceKeeper.IsValidatorRemovalQueued(ctx, dstAddr))

	require.NoError(t, app.AllianceKeeper.ReleaseRemovedValidators(ctx, 100))
	_, found := app.AllianceKeeper.GetDelegation(ctx, mover, dstAddr, AllianceDenom)
	require.True(t, found)
	_, hasInfo := app.AllianceKeeper.GetAllianceValidatorInfo(ctx, dstAddr)
	require.False(t, hasInfo)

	test_helpers.RegisterNewValidator(t, app, ctx, teststaking.NewValidator(t, dstAddr, test_helpers.CreateTestPubKeys(1)[0]))
	msgServer := keeper.MsgServer{Keeper: app.AllianceKeeper}
	_, err := msgServer.Delegate(ctx, &types.MsgDelegate{
		DelegatorAddress: mover.String(),
		ValidatorAddress: dstAddr.String(),
		Amount:           sdk.NewInt64Coin(AllianceDenom, 10),
	})
	require.ErrorIs(t, err, types.ErrValidatorRecordMissing)
}
