package bank_test

import (
	"context"
	"testing"

	"cosmossdk.io/log/v2"
	"cosmossdk.io/math"
	"github.com/stretchr/testify/require"

	"github.com/cosmos/cosmos-sdk/codec/address"
	"github.com/cosmos/cosmos-sdk/runtime"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	"github.com/cosmos/cosmos-sdk/testutil"
	sdk "github.com/cosmos/cosmos-sdk/types"
	moduletestutil "github.com/cosmos/cosmos-sdk/types/module/testutil"
	authkeeper "github.com/cosmos/cosmos-sdk/x/auth/keeper"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	stakingkeeper "github.com/cosmos/cosmos-sdk/x/staking/keeper"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"

	bank "github.com/terra-money/core/v2/custom/bank"
	customkeeper "github.com/terra-money/core/v2/custom/bank/keeper"
	alliancekeeper "github.com/terra-money/core/v2/x/alliance/keeper"
	alliancetypes "github.com/terra-money/core/v2/x/alliance/types"
)

var _ alliancetypes.StakingKeeper = (*stakingkeeper.Keeper)(nil)

type bondedStake struct {
	alliancetypes.StakingKeeper
	validator stakingtypes.Validator
}

func (s bondedStake) BondDenom(context.Context) (string, error) { return "uluna", nil }

func (s bondedStake) IterateDelegatorDelegations(_ context.Context, _ sdk.AccAddress, visit func(stakingtypes.Delegation) bool) error {
	visit(stakingtypes.Delegation{ValidatorAddress: s.validator.OperatorAddress, Shares: math.LegacyNewDec(20)})
	return nil
}

func (s bondedStake) GetValidator(context.Context, sdk.ValAddress) (stakingtypes.Validator, error) {
	return s.validator, nil
}

type bankInvariants map[string]sdk.Invariant

func (routes bankInvariants) RegisterRoute(module, route string, check sdk.Invariant) {
	routes[module+"/"+route] = check
}

func TestAllianceSupplyAndBankInvariant(t *testing.T) {
	keys := storetypes.NewKVStoreKeys(authtypes.StoreKey, banktypes.StoreKey, alliancetypes.StoreKey)
	ctx := testutil.DefaultContextWithKeys(keys, nil, nil)
	cdc := moduletestutil.MakeTestEncodingConfig().Codec
	ac := address.NewBech32Codec("cosmos")
	authority := authtypes.NewModuleAddress("gov").String()
	accounts := authkeeper.NewAccountKeeper(cdc, runtime.NewKVStoreService(keys[authtypes.StoreKey]),
		authtypes.ProtoBaseAccount, map[string][]string{alliancetypes.ModuleName: nil}, ac, "cosmos", authority)
	bk := customkeeper.NewBaseKeeper(cdc, runtime.NewKVStoreService(keys[banktypes.StoreKey]), accounts, nil, authority, log.NewNopLogger())
	stake := bondedStake{validator: stakingtypes.Validator{
		OperatorAddress: sdk.ValAddress(authtypes.NewModuleAddress("validator")).String(),
		Status:          stakingtypes.Bonded, Tokens: math.NewInt(100), DelegatorShares: math.LegacyNewDec(100),
	}}
	ak := alliancekeeper.NewKeeper(cdc, runtime.NewKVStoreService(keys[alliancetypes.StoreKey]), accounts, bk, stake, nil, alliancetypes.ModuleName, authority)
	bk.RegisterKeepers(ak, stake)
	coin := sdk.NewInt64Coin("uluna", 100)
	require.NoError(t, bk.UncheckedSetBalance(ctx, authtypes.NewModuleAddress("holder"), coin))
	require.NoError(t, bk.Supply.Set(ctx, coin.Denom, coin.Amount))
	one, err := bk.SupplyOf(ctx, &banktypes.QuerySupplyOfRequest{Denom: coin.Denom})
	require.NoError(t, err)
	all, err := bk.TotalSupply(ctx, &banktypes.QueryTotalSupplyRequest{})
	require.NoError(t, err)
	require.Equal(t, sdk.NewInt64Coin("uluna", 80), one.Amount)
	require.Equal(t, sdk.NewCoins(one.Amount), all.Supply)

	routes := bankInvariants{}
	bank.NewAppModule(cdc, bk, accounts).RegisterInvariants(routes)
	check := routes["bank/total-supply"]
	require.NotNil(t, check)
	_, broken := check(ctx)
	require.False(t, broken)
	require.NoError(t, bk.Supply.Set(ctx, coin.Denom, one.Amount.Amount))
	_, broken = check(ctx)
	require.True(t, broken)
}
