package tests_test

import (
	"testing"
	"time"

	"cosmossdk.io/math"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"

	test_helpers "github.com/terra-money/core/v2/x/alliance/testutil"
	"github.com/terra-money/core/v2/x/alliance/types"
)

func TestUnbondingMethods(t *testing.T) {
	// Setup the context with an alliance asset
	app, ctx := createTestContext(t)
	startTime := time.Now()
	ctx = ctx.WithBlockTime(startTime).WithBlockHeight(1)
	allianceAsset := types.AllianceAsset{
		Denom:                AllianceDenom,
		RewardWeight:         math.LegacyNewDec(1),
		TakeRate:             math.LegacyNewDec(0),
		TotalTokens:          math.ZeroInt(),
		TotalValidatorShares: math.LegacyZeroDec(),
		RewardStartTime:      startTime,
		RewardChangeRate:     math.LegacyNewDec(0),
		RewardChangeInterval: time.Duration(0),
		LastRewardChangeTime: startTime,
		RewardWeightRange:    types.RewardWeightRange{Min: math.LegacyNewDec(0), Max: math.LegacyNewDec(1)},
		IsInitialized:        true,
	}
	err := app.AllianceKeeper.SetAsset(ctx, allianceAsset)
	require.NoError(t, err)

	// Query staking module unbonding time to assert later on
	unbondingTime, err := app.StakingKeeper.UnbondingTime(ctx)
	require.NoError(t, err)

	// Get the native delegations to have a validator address where to delegate
	delegations, err := app.StakingKeeper.GetAllDelegations(ctx)
	require.NoError(t, err)
	valAddr, err := sdk.ValAddressFromBech32(delegations[0].ValidatorAddress)
	require.NoError(t, err)

	// Get a delegator address with funds
	delAddrs := test_helpers.AddTestAddrsIncremental(app, ctx, 2, sdk.NewCoins(sdk.NewCoin(AllianceDenom, math.NewInt(1000_000_000))))
	delAddr := delAddrs[0]
	delAddr1 := delAddrs[1]

	// Get an alliance validator
	val, err := app.AllianceKeeper.GetAllianceValidator(ctx, valAddr)
	require.NoError(t, err)

	// Delegate the alliance asset with both accounts
	res, err := app.AllianceKeeper.Delegate(ctx, delAddr, val, sdk.NewCoin(AllianceDenom, math.NewInt(1000_000_000)))
	require.Nil(t, err)
	require.Equal(t, math.LegacyNewDec(1000_000_000), *res)
	res2, err := app.AllianceKeeper.Delegate(ctx, delAddr1, val, sdk.NewCoin(AllianceDenom, math.NewInt(1000_000_000)))
	require.Nil(t, err)
	require.Equal(t, math.LegacyNewDec(1000_000_000), *res2)

	// Undelegate the alliance assets with both accounts
	undelRes, err := app.AllianceKeeper.Undelegate(ctx, delAddr, val, sdk.NewCoin(AllianceDenom, math.NewInt(1000_000_000)))
	require.Nil(t, err)
	require.Equal(t, ctx.BlockHeader().Time.Add(unbondingTime), *undelRes)
	undelRes2, err := app.AllianceKeeper.Undelegate(ctx, delAddr1, val, sdk.NewCoin(AllianceDenom, math.NewInt(1000_000_000)))
	require.Nil(t, err)
	require.Equal(t, ctx.BlockHeader().Time.Add(unbondingTime), *undelRes2)

	// Validate that both user delegations executed the unbonding process
	unbondings, err := app.AllianceKeeper.GetUnbondingsByDelegator(ctx, delAddr)
	require.NoError(t, err)
	require.Equal(t,
		[]types.UnbondingDelegation{{
			ValidatorAddress: valAddr.String(),
			Amount:           math.NewInt(1000_000_000),
			CompletionTime:   ctx.BlockHeader().Time.Add(unbondingTime),
			Denom:            AllianceDenom,
		}},
		unbondings,
	)

	// Validate that both user delegations executed the unbonding process
	unbondings, err = app.AllianceKeeper.GetUnbondingsByDenomAndDelegator(ctx, AllianceDenom, delAddr1)
	require.NoError(t, err)
	require.Equal(t,
		[]types.UnbondingDelegation{{
			ValidatorAddress: valAddr.String(),
			Amount:           math.NewInt(1000_000_000),
			CompletionTime:   ctx.BlockHeader().Time.Add(unbondingTime),
			Denom:            AllianceDenom,
		}},
		unbondings,
	)

	unbondings, err = app.AllianceKeeper.GetUnbondings(ctx, AllianceDenom, delAddr1, valAddr)
	require.NoError(t, err)
	require.Equal(t,
		[]types.UnbondingDelegation{{
			ValidatorAddress: valAddr.String(),
			Amount:           math.NewInt(1000_000_000),
			CompletionTime:   ctx.BlockHeader().Time.Add(unbondingTime),
			Denom:            AllianceDenom,
		}},
		unbondings,
	)
}

func TestUnbondingQueriesFilterSharedQueue(t *testing.T) {
	app, ctx := createTestContext(t)
	addrs := test_helpers.AddTestAddrsIncremental(app, ctx, 4, sdk.NewCoins())
	delegator, otherDelegator := addrs[0], addrs[1]
	valAddr, otherValAddr := sdk.ValAddress(addrs[2]), sdk.ValAddress(addrs[3])
	completion := time.Unix(3600, 0).UTC()
	newEntry := func(del sdk.AccAddress, val sdk.ValAddress, denom string, amount int64) *types.Undelegation {
		return &types.Undelegation{
			DelegatorAddress: del.String(),
			ValidatorAddress: val.String(),
			Balance:          sdk.NewInt64Coin(denom, amount),
		}
	}
	first := newEntry(delegator, valAddr, AllianceDenom, 10)
	second := newEntry(delegator, valAddr, AllianceDenom, 10)
	otherValidator := newEntry(delegator, otherValAddr, AllianceDenom, 20)
	otherDenom := newEntry(delegator, valAddr, AllianceDenomTwo, 30)
	otherAccount := newEntry(otherDelegator, valAddr, AllianceDenom, 40)
	app.AllianceKeeper.InitGenesis(ctx, &types.GenesisState{
		Params: types.DefaultParams(),
		Assets: []types.AllianceAsset{
			types.NewAllianceAsset(AllianceDenom, math.LegacyOneDec(), math.LegacyZeroDec(), math.LegacyOneDec(), math.LegacyZeroDec(), ctx.BlockTime()),
			types.NewAllianceAsset(AllianceDenomTwo, math.LegacyOneDec(), math.LegacyZeroDec(), math.LegacyOneDec(), math.LegacyZeroDec(), ctx.BlockTime()),
		},
		Undelegations: []types.UndelegationState{
			{
				CompletionTime: completion,
				Undelegation:   types.QueuedUndelegation{Entries: []*types.Undelegation{first, otherValidator, otherDenom, second}},
			},
			{
				CompletionTime: completion,
				Undelegation:   types.QueuedUndelegation{Entries: []*types.Undelegation{otherAccount}},
			},
		},
	})
	want := func(entries ...*types.Undelegation) []types.UnbondingDelegation {
		results := make([]types.UnbondingDelegation, 0, len(entries))
		for _, entry := range entries {
			results = append(results, types.UnbondingDelegation{
				ValidatorAddress: entry.ValidatorAddress,
				CompletionTime:   completion,
				Amount:           entry.Balance.Amount,
				Denom:            entry.Balance.Denom,
			})
		}
		return results
	}

	t.Run("validator and denomination", func(t *testing.T) {
		got, err := app.AllianceKeeper.GetUnbondings(ctx, AllianceDenom, delegator, valAddr)
		require.NoError(t, err)
		require.Equal(t, want(first, second), got)

		got, err = app.AllianceKeeper.GetUnbondings(ctx, AllianceDenomTwo, delegator, otherValAddr)
		require.NoError(t, err)
		require.Empty(t, got)
	})
	t.Run("denomination across validators", func(t *testing.T) {
		got, err := app.AllianceKeeper.GetUnbondingsByDenomAndDelegator(ctx, AllianceDenom, delegator)
		require.NoError(t, err)
		require.ElementsMatch(t, want(first, second, otherValidator), got)

		got, err = app.AllianceKeeper.GetUnbondingsByDenomAndDelegator(ctx, AllianceDenom, otherDelegator)
		require.NoError(t, err)
		require.Equal(t, want(otherAccount), got)
	})
	t.Run("all denominations for delegator", func(t *testing.T) {
		got, err := app.AllianceKeeper.GetUnbondingsByDelegator(ctx, delegator)
		require.NoError(t, err)
		require.ElementsMatch(t, want(first, second, otherValidator, otherDenom), got)
	})
}
