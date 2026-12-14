package tests_test

import (
	"testing"

	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"

	"github.com/terra-money/core/v2/x/alliance/keeper"
	test_helpers "github.com/terra-money/core/v2/x/alliance/testutil"
	"github.com/terra-money/core/v2/x/alliance/types"
)

// Protobuf permits an omitted non-nullable custom coin to decode to its Go
// zero value. Message handlers must reject it before calling math.Int methods,
// which panic on an uninitialized amount.
func TestMessagesRejectMalformedCoinsWithoutPanicking(t *testing.T) {
	app, ctx := createTestContext(t)
	server := keeper.MsgServer{Keeper: app.AllianceKeeper}

	tests := []struct {
		name string
		call func() error
	}{
		{
			name: "delegate",
			call: func() error {
				_, err := server.Delegate(ctx, &types.MsgDelegate{Amount: sdk.Coin{}})
				return err
			},
		},
		{
			name: "redelegate",
			call: func() error {
				_, err := server.Redelegate(ctx, &types.MsgRedelegate{Amount: sdk.Coin{}})
				return err
			},
		},
		{
			name: "undelegate",
			call: func() error {
				_, err := server.Undelegate(ctx, &types.MsgUndelegate{Amount: sdk.Coin{}})
				return err
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			require.NotPanics(t, func() {
				require.Error(t, test.call())
			})
		})
	}
}

// The module mints and burns the bond denom to carry voting power, and burns
// whatever it holds of it at the end of each block. An Alliance asset in that
// denom would have its deposits burned with it.
func TestBondDenomCannotBeAnAllianceAsset(t *testing.T) {
	app, ctx := createTestContext(t)
	bondDenom, err := app.StakingKeeper.BondDenom(ctx)
	require.NoError(t, err)
	server := keeper.MsgServer{Keeper: app.AllianceKeeper}
	create := func(denom string) error {
		_, err := server.CreateAlliance(ctx, &types.MsgCreateAlliance{
			Authority:         app.AllianceKeeper.GetAuthority(),
			Denom:             denom,
			RewardWeight:      math.LegacyOneDec(),
			RewardWeightRange: types.RewardWeightRange{Min: math.LegacyZeroDec(), Max: math.LegacyOneDec()},
			TakeRate:          math.LegacyZeroDec(),
			RewardChangeRate:  math.LegacyOneDec(),
		})
		return err
	}

	require.ErrorContains(t, create(bondDenom), "must not be the staking bond denom")
	_, found := app.AllianceKeeper.GetAssetByDenom(ctx, bondDenom)
	require.False(t, found)
	require.NoError(t, create(AllianceDenom))

	asset := types.NewAllianceAsset(bondDenom, math.LegacyOneDec(), math.LegacyZeroDec(), math.LegacyOneDec(), math.LegacyZeroDec(), ctx.BlockTime())
	require.PanicsWithError(t, "invalid genesis state: the staking bond denom "+bondDenom+" cannot be an alliance asset", func() {
		app.AllianceKeeper.InitGenesis(ctx, &types.GenesisState{Params: types.DefaultParams(), Assets: []types.AllianceAsset{asset}})
	})
}

// Should state hold a bond denom asset anyway, the end-of-block burn leaves
// the module's balance alone, because it would take the deposits with it.
func TestCompleteUnbondingsKeepsBondDenomDeposits(t *testing.T) {
	app, ctx := createTestContext(t)
	bondDenom, err := app.StakingKeeper.BondDenom(ctx)
	require.NoError(t, err)
	asset := types.NewAllianceAsset(bondDenom, math.LegacyOneDec(), math.LegacyZeroDec(), math.LegacyOneDec(), math.LegacyZeroDec(), ctx.BlockTime())
	require.NoError(t, app.AllianceKeeper.SetAsset(ctx, asset))
	deposit := sdk.NewInt64Coin(bondDenom, 100)
	delegator := test_helpers.AddTestAddrsIncremental(app, ctx, 1, sdk.NewCoins(deposit))[0]
	delegations, err := app.StakingKeeper.GetAllDelegations(ctx)
	require.NoError(t, err)
	valAddr, err := sdk.ValAddressFromBech32(delegations[0].ValidatorAddress)
	require.NoError(t, err)
	validator, err := app.AllianceKeeper.GetAllianceValidator(ctx, valAddr)
	require.NoError(t, err)
	_, err = app.AllianceKeeper.Delegate(ctx, delegator, validator, deposit)
	require.NoError(t, err)
	moduleAddr := app.AccountKeeper.GetModuleAddress(types.ModuleName)
	require.Equal(t, deposit, app.BankKeeper.GetBalance(ctx, moduleAddr, bondDenom))

	require.NoError(t, app.AllianceKeeper.CompleteUnbondings(ctx))

	require.Equal(t, deposit, app.BankKeeper.GetBalance(ctx, moduleAddr, bondDenom))
}
