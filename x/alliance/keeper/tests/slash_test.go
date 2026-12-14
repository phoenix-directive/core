package tests_test

import (
	"strings"
	"testing"
	"time"

	"cosmossdk.io/math"

	"github.com/terra-money/core/v2/x/alliance"
	"github.com/terra-money/core/v2/x/alliance/keeper"
	test_helpers "github.com/terra-money/core/v2/x/alliance/testutil"
	"github.com/terra-money/core/v2/x/alliance/types"

	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	teststaking "github.com/cosmos/cosmos-sdk/x/staking/testutil"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
	"github.com/stretchr/testify/require"
)

func TestSlashingEvent(t *testing.T) {
	var err error
	app, ctx := createTestContext(t)
	startTime := time.Now()
	ctx = ctx.WithBlockTime(startTime).WithBlockHeight(1)
	app.AllianceKeeper.InitGenesis(ctx, &types.GenesisState{
		Params: types.DefaultParams(),
		Assets: []types.AllianceAsset{
			{
				Denom:        AllianceDenom,
				RewardWeight: math.LegacyNewDec(2),
				TakeRate:     math.LegacyNewDec(0),
				TotalTokens:  math.ZeroInt(),
			},
			{
				Denom:        AllianceDenomTwo,
				RewardWeight: math.LegacyNewDec(10),
				TakeRate:     math.LegacyNewDec(0),
				TotalTokens:  math.ZeroInt(),
			},
		},
	})

	// Set tax and rewards to be zero for easier calculation
	distParams, err := app.DistrKeeper.Params.Get(ctx)
	require.NoError(t, err)
	distParams.CommunityTax = math.LegacyZeroDec()
	err = app.DistrKeeper.Params.Set(ctx, distParams)
	require.NoError(t, err)

	// Accounts
	addrs := test_helpers.AddTestAddrsIncremental(app, ctx, 4, sdk.NewCoins(
		sdk.NewCoin(AllianceDenom, math.NewInt(20_000_000)),
		sdk.NewCoin(AllianceDenomTwo, math.NewInt(20_000_000)),
	))
	pks := test_helpers.CreateTestPubKeys(2)

	// Creating two validators: 1 with 0% commission, 1 with 100% commission
	valAddr1 := sdk.ValAddress(addrs[0])
	_val1 := teststaking.NewValidator(t, valAddr1, pks[0])
	_val1.Commission = stakingtypes.Commission{
		CommissionRates: stakingtypes.CommissionRates{
			Rate:          math.LegacyNewDec(0),
			MaxRate:       math.LegacyNewDec(0),
			MaxChangeRate: math.LegacyNewDec(0),
		},
		UpdateTime: time.Now(),
	}
	test_helpers.RegisterNewValidator(t, app, ctx, _val1)
	val1, err := app.AllianceKeeper.GetAllianceValidator(ctx, valAddr1)
	require.NoError(t, err)

	valAddr2 := sdk.ValAddress(addrs[1])
	_val2 := teststaking.NewValidator(t, valAddr2, pks[1])
	_val2.Commission = stakingtypes.Commission{
		CommissionRates: stakingtypes.CommissionRates{
			Rate:          math.LegacyNewDec(1),
			MaxRate:       math.LegacyNewDec(1),
			MaxChangeRate: math.LegacyNewDec(0),
		},
		UpdateTime: time.Now(),
	}
	test_helpers.RegisterNewValidator(t, app, ctx, _val2)
	val2, err := app.AllianceKeeper.GetAllianceValidator(ctx, valAddr2)
	require.NoError(t, err)

	user1 := addrs[2]
	user2 := addrs[3]

	// Users add delegations
	_, err = app.AllianceKeeper.Delegate(ctx, user1, val1, sdk.NewCoin(AllianceDenom, math.NewInt(10_000_000)))
	require.NoError(t, err)
	_, err = app.AllianceKeeper.Delegate(ctx, user1, val2, sdk.NewCoin(AllianceDenom, math.NewInt(10_000_000)))
	require.NoError(t, err)
	_, err = app.AllianceKeeper.Delegate(ctx, user2, val1, sdk.NewCoin(AllianceDenom, math.NewInt(10_000_000)))
	require.NoError(t, err)
	_, err = app.AllianceKeeper.Delegate(ctx, user2, val2, sdk.NewCoin(AllianceDenom, math.NewInt(10_000_000)))
	require.NoError(t, err)

	_, err = app.AllianceKeeper.Delegate(ctx, user1, val1, sdk.NewCoin(AllianceDenomTwo, math.NewInt(10_000_000)))
	require.NoError(t, err)
	_, err = app.AllianceKeeper.Delegate(ctx, user1, val2, sdk.NewCoin(AllianceDenomTwo, math.NewInt(10_000_000)))
	require.NoError(t, err)
	_, err = app.AllianceKeeper.Delegate(ctx, user2, val1, sdk.NewCoin(AllianceDenomTwo, math.NewInt(10_000_000)))
	require.NoError(t, err)
	_, err = app.AllianceKeeper.Delegate(ctx, user2, val2, sdk.NewCoin(AllianceDenomTwo, math.NewInt(10_000_000)))
	require.NoError(t, err)

	assets := app.AllianceKeeper.GetAllAssets(ctx)
	err = app.AllianceKeeper.RebalanceBondTokenWeights(ctx, assets)
	require.NoError(t, err)
	totalBonded, err := app.StakingKeeper.TotalValidatorPower(ctx)
	require.NoError(t, err)
	require.Equal(t, math.NewInt(13_000_000), totalBonded)

	val1, _ = app.AllianceKeeper.GetAllianceValidator(ctx, valAddr1)
	valPower1 := val1.GetConsensusPower(app.StakingKeeper.PowerReduction(ctx))
	valConAddr1, _ := val1.GetConsAddr()

	// Tokens should remain the same before slashing
	asset1, _ := app.AllianceKeeper.GetAssetByDenom(ctx, AllianceDenom)
	tokens := val1.TotalTokensWithAsset(asset1).TruncateInt()
	require.Equal(t, math.NewInt(20_000_000), tokens)
	asset2, _ := app.AllianceKeeper.GetAssetByDenom(ctx, AllianceDenomTwo)
	tokens = val1.TotalTokensWithAsset(asset2).TruncateInt()
	require.Equal(t, math.NewInt(20_000_000), tokens)

	fraction, err := app.SlashingKeeper.SlashFractionDoubleSign(ctx)
	require.NoError(t, err)
	err = app.SlashingKeeper.Slash(ctx, valConAddr1, fraction, valPower1, 1)
	require.NoError(t, err)
	// Slashing will first reduce tokens from validator
	totalBonded, err = app.StakingKeeper.TotalValidatorPower(ctx)
	require.NoError(t, err)
	require.NotEqual(t, math.NewInt(13_000_000), totalBonded)

	// After rebalancing, it should recover the tokens
	assets = app.AllianceKeeper.GetAllAssets(ctx)
	err = app.AllianceKeeper.RebalanceBondTokenWeights(ctx, assets)
	require.NoError(t, err)

	totalBonded, err = app.StakingKeeper.TotalValidatorPower(ctx)
	require.NoError(t, err)
	require.Equal(t, math.NewInt(12_999_999), totalBonded)

	// Expect that total tokens with validator 1 are reduced
	val1, _ = app.AllianceKeeper.GetAllianceValidator(ctx, valAddr1)
	asset1, _ = app.AllianceKeeper.GetAssetByDenom(ctx, AllianceDenom)
	tokens = val1.TotalTokensWithAsset(asset1).TruncateInt()
	require.Greater(t, math.NewInt(20_000_000).Int64(), tokens.Int64())
	asset2, _ = app.AllianceKeeper.GetAssetByDenom(ctx, AllianceDenomTwo)
	tokens = val1.TotalTokensWithAsset(asset2).TruncateInt()
	require.Greater(t, math.NewInt(20_000_000).Int64(), tokens.Int64())

	// Expect that total tokens with validator 2 increased (redistributed from slashing)
	val2, _ = app.AllianceKeeper.GetAllianceValidator(ctx, valAddr2)
	asset1, _ = app.AllianceKeeper.GetAssetByDenom(ctx, AllianceDenom)
	tokens = val2.TotalTokensWithAsset(asset1).TruncateInt()
	require.Less(t, math.NewInt(20_000_000).Int64(), tokens.Int64())
	asset2, _ = app.AllianceKeeper.GetAssetByDenom(ctx, AllianceDenomTwo)
	tokens = val2.TotalTokensWithAsset(asset2).TruncateInt()
	require.Less(t, math.NewInt(20_000_000).Int64(), tokens.Int64())

	// Expect that consensus power for val1 dropped
	newValPower1 := val1.GetConsensusPower(app.StakingKeeper.PowerReduction(ctx))
	require.Less(t, newValPower1, valPower1)

	_, stop := alliance.RunAllInvariants(ctx, app.AllianceKeeper)
	require.False(t, stop)
}

func TestSlashingAfterRedelegation(t *testing.T) {
	var err error
	app, ctx := createTestContext(t)
	startTime := time.Now()
	ctx = ctx.WithBlockTime(startTime).WithBlockHeight(1)
	app.AllianceKeeper.InitGenesis(ctx, &types.GenesisState{
		Params: types.DefaultParams(),
		Assets: []types.AllianceAsset{
			{
				Denom:        AllianceDenom,
				RewardWeight: math.LegacyNewDec(2),
				TakeRate:     math.LegacyNewDec(0),
				TotalTokens:  math.ZeroInt(),
			},
			{
				Denom:        AllianceDenomTwo,
				RewardWeight: math.LegacyNewDec(10),
				TakeRate:     math.LegacyNewDec(0),
				TotalTokens:  math.ZeroInt(),
			},
		},
	})

	// Set tax and rewards to be zero for easier calculation
	distParams, err := app.DistrKeeper.Params.Get(ctx)
	require.NoError(t, err)
	distParams.CommunityTax = math.LegacyZeroDec()
	err = app.DistrKeeper.Params.Set(ctx, distParams)
	require.NoError(t, err)

	// Accounts
	addrs := test_helpers.AddTestAddrsIncremental(app, ctx, 4, sdk.NewCoins(
		sdk.NewCoin(AllianceDenom, math.NewInt(20_000_000)),
		sdk.NewCoin(AllianceDenomTwo, math.NewInt(20_000_000)),
	))
	pks := test_helpers.CreateTestPubKeys(2)

	// Creating two validators: 1 with 0% commission, 1 with 100% commission
	valAddr1 := sdk.ValAddress(addrs[0])
	_val1 := teststaking.NewValidator(t, valAddr1, pks[0])
	_val1.Commission = stakingtypes.Commission{
		CommissionRates: stakingtypes.CommissionRates{
			Rate:          math.LegacyNewDec(0),
			MaxRate:       math.LegacyNewDec(0),
			MaxChangeRate: math.LegacyNewDec(0),
		},
		UpdateTime: time.Now(),
	}
	test_helpers.RegisterNewValidator(t, app, ctx, _val1)
	val1, err := app.AllianceKeeper.GetAllianceValidator(ctx, valAddr1)
	require.NoError(t, err)

	valAddr2 := sdk.ValAddress(addrs[1])
	_val2 := teststaking.NewValidator(t, valAddr2, pks[1])
	_val2.Commission = stakingtypes.Commission{
		CommissionRates: stakingtypes.CommissionRates{
			Rate:          math.LegacyNewDec(1),
			MaxRate:       math.LegacyNewDec(1),
			MaxChangeRate: math.LegacyNewDec(0),
		},
		UpdateTime: time.Now(),
	}
	test_helpers.RegisterNewValidator(t, app, ctx, _val2)
	val2, err := app.AllianceKeeper.GetAllianceValidator(ctx, valAddr2)
	require.NoError(t, err)

	user1 := addrs[2]
	user2 := addrs[3]

	// Users add delegations
	_, err = app.AllianceKeeper.Delegate(ctx, user1, val1, sdk.NewCoin(AllianceDenom, math.NewInt(10_000_000)))
	require.NoError(t, err)
	_, err = app.AllianceKeeper.Delegate(ctx, user1, val2, sdk.NewCoin(AllianceDenom, math.NewInt(10_000_000)))
	require.NoError(t, err)
	_, err = app.AllianceKeeper.Delegate(ctx, user2, val2, sdk.NewCoin(AllianceDenom, math.NewInt(10_000_000)))
	require.NoError(t, err)

	_, err = app.AllianceKeeper.Delegate(ctx, user1, val1, sdk.NewCoin(AllianceDenomTwo, math.NewInt(10_000_000)))
	require.NoError(t, err)
	_, err = app.AllianceKeeper.Delegate(ctx, user1, val2, sdk.NewCoin(AllianceDenomTwo, math.NewInt(10_000_000)))
	require.NoError(t, err)
	_, err = app.AllianceKeeper.Delegate(ctx, user2, val1, sdk.NewCoin(AllianceDenomTwo, math.NewInt(10_000_000)))
	require.NoError(t, err)
	_, err = app.AllianceKeeper.Delegate(ctx, user2, val2, sdk.NewCoin(AllianceDenomTwo, math.NewInt(10_000_000)))
	require.NoError(t, err)

	assets := app.AllianceKeeper.GetAllAssets(ctx)
	err = app.AllianceKeeper.RebalanceBondTokenWeights(ctx, assets)
	require.NoError(t, err)
	totalBonded, err := app.StakingKeeper.TotalValidatorPower(ctx)
	require.NoError(t, err)
	require.Equal(t, math.NewInt(12_999_999), totalBonded)

	_, err = app.AllianceKeeper.Redelegate(ctx, user1, val1, val2, sdk.NewCoin(AllianceDenom, math.NewInt(10_000_000)))
	require.NoError(t, err)

	assets = app.AllianceKeeper.GetAllAssets(ctx)
	err = app.AllianceKeeper.RebalanceBondTokenWeights(ctx, assets)
	require.NoError(t, err)
	totalBonded, err = app.StakingKeeper.TotalValidatorPower(ctx)
	require.NoError(t, err)
	require.Equal(t, math.NewInt(13_000_000), totalBonded)

	// Expect that delegation has increased
	delegation, _ := app.AllianceKeeper.GetDelegation(ctx, user1, valAddr2, AllianceDenom)
	asset, _ := app.AllianceKeeper.GetAssetByDenom(ctx, AllianceDenom)
	tokens := types.GetDelegationTokens(delegation, val2, asset)
	require.Equal(t, math.NewInt(20_000_000), tokens.Amount)

	// Now we slash val 1
	val1, _ = app.AllianceKeeper.GetAllianceValidator(ctx, valAddr1)
	valPower1 := val1.GetConsensusPower(app.StakingKeeper.PowerReduction(ctx))
	valConAddr1, _ := val1.GetConsAddr()
	slashFraction, err := app.SlashingKeeper.SlashFractionDoubleSign(ctx)
	require.NoError(t, err)
	err = app.SlashingKeeper.Slash(ctx, valConAddr1, slashFraction, valPower1, 1)
	require.NoError(t, err)

	// Expect that delegation decreased
	delegation, _ = app.AllianceKeeper.GetDelegation(ctx, user1, valAddr2, AllianceDenom)
	asset, _ = app.AllianceKeeper.GetAssetByDenom(ctx, AllianceDenom)
	tokens = types.GetDelegationTokens(delegation, val2, asset)
	require.Greater(t, math.NewInt(20_000_000).Int64(), tokens.Amount.Int64())

	// Move time to after redelegation completes
	unbondingTime, err := app.StakingKeeper.UnbondingTime(ctx)
	require.NoError(t, err)
	ctx = ctx.WithBlockTime(ctx.BlockTime().Add(unbondingTime).Add(time.Second))

	// Now we slash val 1
	_, err = app.AllianceKeeper.GetAllianceValidator(ctx, valAddr1)
	require.NoError(t, err)
	err = app.SlashingKeeper.Slash(ctx, valConAddr1, slashFraction, valPower1, 1)
	require.NoError(t, err)

	// Expect that delegation stayed the same
	delegation, _ = app.AllianceKeeper.GetDelegation(ctx, user1, valAddr2, AllianceDenom)
	asset, _ = app.AllianceKeeper.GetAssetByDenom(ctx, AllianceDenom)
	require.Equal(t, tokens.Amount.Int64(), types.GetDelegationTokens(delegation, val2, asset).Amount.Int64())

	_, stop := alliance.RunAllInvariants(ctx, app.AllianceKeeper)
	require.False(t, stop)
}

func TestRedelegationSlashUsesRemainingBalance(t *testing.T) {
	app, ctx := createTestContext(t)
	ctx = ctx.WithBlockTime(time.Unix(1, 0).UTC()).WithBlockHeight(1)
	initialBalance := sdk.NewInt64Coin(AllianceDenom, 100)
	addrs := test_helpers.AddTestAddrsIncremental(app, ctx, 3, sdk.NewCoins(initialBalance))
	srcAddr, dstAddr := sdk.ValAddress(addrs[0]), sdk.ValAddress(addrs[1])
	delegator := addrs[2]
	pubKeys := test_helpers.CreateTestPubKeys(2)
	test_helpers.RegisterNewValidator(t, app, ctx, teststaking.NewValidator(t, srcAddr, pubKeys[0]))
	test_helpers.RegisterNewValidator(t, app, ctx, teststaking.NewValidator(t, dstAddr, pubKeys[1]))
	completion := ctx.BlockTime().Add(time.Hour)
	app.AllianceKeeper.InitGenesis(ctx, &types.GenesisState{
		Params: types.DefaultParams(),
		Assets: []types.AllianceAsset{
			types.NewAllianceAsset(AllianceDenom, math.LegacyOneDec(), math.LegacyZeroDec(), math.LegacyOneDec(), math.LegacyZeroDec(), ctx.BlockTime()),
		},
		Redelegations: []types.RedelegationState{{
			CompletionTime: completion,
			Redelegation: types.Redelegation{
				DelegatorAddress:    delegator.String(),
				SrcValidatorAddress: srcAddr.String(),
				DstValidatorAddress: dstAddr.String(),
				Balance:             initialBalance,
			},
		}},
	})
	dst, err := app.AllianceKeeper.GetAllianceValidator(ctx, dstAddr)
	require.NoError(t, err)
	_, err = app.AllianceKeeper.Delegate(ctx, delegator, dst, initialBalance)
	require.NoError(t, err)

	half := math.LegacyNewDecWithPrec(5, 1)
	steps := []struct {
		fraction math.LegacyDec
		balance  int64
		shares   math.LegacyDec
	}{
		{fraction: math.LegacyNewDecWithPrec(1, 3), balance: 100, shares: math.LegacyNewDec(100)},
		{fraction: half, balance: 50, shares: math.LegacyNewDec(50)},
		{fraction: half, balance: 25, shares: math.LegacyNewDecWithPrec(375, 1)},
		{fraction: math.LegacyOneDec(), balance: 0, shares: math.LegacyNewDecWithPrec(28125, 3)},
		{fraction: half, balance: 0, shares: math.LegacyNewDecWithPrec(28125, 3)},
	}
	for i, step := range steps {
		require.NoError(t, app.AllianceKeeper.SlashValidator(ctx, srcAddr, step.fraction), "slash %d", i+1)
		var balance sdk.Coin
		app.AllianceKeeper.IterateRedelegations(ctx, func(redelegation types.Redelegation, _ time.Time) bool {
			balance = redelegation.Balance
			return true
		})
		require.Equal(t, sdk.NewInt64Coin(AllianceDenom, step.balance), balance, "balance after slash %d", i+1)
		delegation, found := app.AllianceKeeper.GetDelegation(ctx, delegator, dstAddr, AllianceDenom)
		require.True(t, found)
		require.Equal(t, step.shares, delegation.Shares, "delegation shares after slash %d", i+1)
		updatedDst, err := app.AllianceKeeper.GetAllianceValidator(ctx, dstAddr)
		require.NoError(t, err)
		require.Equal(t, step.shares, updatedDst.TotalDelegationSharesWithDenom(AllianceDenom), "validator shares after slash %d", i+1)
	}

	app.AllianceKeeper.CompleteRedelegations(ctx.WithBlockTime(completion.Add(time.Second)))
	require.False(t, app.AllianceKeeper.HasRedelegation(ctx, delegator, dstAddr, AllianceDenom))
	index := app.AllianceKeeper.IterateRedelegationsBySrcValidator(ctx, srcAddr)
	defer index.Close()
	require.False(t, index.Valid())
}

// redelegationFromSharedValidator has a bystander with 1000 and a mover with
// 100 delegated to the source validator, and the mover's 100 redelegated to
// the destination.
func redelegationFromSharedValidator(t *testing.T) (app *test_helpers.App, ctx sdk.Context, srcAddr, dstAddr sdk.ValAddress, mover sdk.AccAddress) {
	t.Helper()
	app, ctx = createTestContext(t)
	ctx = ctx.WithBlockTime(time.Unix(1, 0).UTC()).WithBlockHeight(1)
	addrs := test_helpers.AddTestAddrsIncremental(app, ctx, 4, sdk.NewCoins(sdk.NewInt64Coin(AllianceDenom, 1000)))
	srcAddr, dstAddr = sdk.ValAddress(addrs[0]), sdk.ValAddress(addrs[1])
	bystander, mover := addrs[2], addrs[3]
	pubKeys := test_helpers.CreateTestPubKeys(2)
	test_helpers.RegisterNewValidator(t, app, ctx, teststaking.NewValidator(t, srcAddr, pubKeys[0]))
	test_helpers.RegisterNewValidator(t, app, ctx, teststaking.NewValidator(t, dstAddr, pubKeys[1]))
	app.AllianceKeeper.InitGenesis(ctx, &types.GenesisState{
		Params: types.DefaultParams(),
		Assets: []types.AllianceAsset{
			types.NewAllianceAsset(AllianceDenom, math.LegacyOneDec(), math.LegacyZeroDec(), math.LegacyOneDec(), math.LegacyZeroDec(), ctx.BlockTime()),
		},
	})
	for delegator, amount := range map[string]int64{bystander.String(): 1000, mover.String(): 100} {
		src, err := app.AllianceKeeper.GetAllianceValidator(ctx, srcAddr)
		require.NoError(t, err)
		_, err = app.AllianceKeeper.Delegate(ctx, sdk.MustAccAddressFromBech32(delegator), src, sdk.NewInt64Coin(AllianceDenom, amount))
		require.NoError(t, err)
	}
	src, err := app.AllianceKeeper.GetAllianceValidator(ctx, srcAddr)
	require.NoError(t, err)
	dst, err := app.AllianceKeeper.GetAllianceValidator(ctx, dstAddr)
	require.NoError(t, err)
	_, err = app.AllianceKeeper.Redelegate(ctx, mover, src, dst, sdk.NewInt64Coin(AllianceDenom, 100))
	require.NoError(t, err)
	return app, ctx, srcAddr, dstAddr, mover
}

func requireSourceSlashedByTenth(t *testing.T, app *test_helpers.App, ctx sdk.Context, srcAddr sdk.ValAddress) {
	t.Helper()
	require.NoError(t, app.StakingKeeper.Hooks().BeforeValidatorSlashed(ctx, srcAddr, math.LegacyNewDecWithPrec(1, 1)))
	src, err := app.AllianceKeeper.GetAllianceValidator(ctx, srcAddr)
	require.NoError(t, err)
	require.Equal(t, math.LegacyNewDec(900), sdk.DecCoins(src.ValidatorShares).AmountOf(AllianceDenom))
}

// queuedAt returns what the delegator has unbonding at the validator.
func queuedAt(t *testing.T, app *test_helpers.App, ctx sdk.Context, delegator sdk.AccAddress, valAddr sdk.ValAddress) math.Int {
	t.Helper()
	unbondings, err := app.AllianceKeeper.GetUnbondings(ctx, AllianceDenom, delegator, valAddr)
	require.NoError(t, err)
	total := math.ZeroInt()
	for _, unbonding := range unbondings {
		total = total.Add(unbonding.Amount)
	}
	return total
}

func feesCollected(app *test_helpers.App, ctx sdk.Context) math.Int {
	collector := app.AccountKeeper.GetModuleAddress(authtypes.FeeCollectorName)
	return app.BankKeeper.GetBalance(ctx, collector, AllianceDenom).Amount
}

// A delegator that redelegates and then undelegates most of it at the
// destination still owes the source validator's slash on all of it. The slash
// used to fail there, and x/staking only logs the error, so every Alliance
// delegation to the source validator went unslashed. It is now taken from what
// is unbonding at the destination, as x/staking does, and the 5 still
// delegated are left alone because the unbonding covers it.
func TestSlashingAfterRedelegationAndUndelegationAtDestination(t *testing.T) {
	app, ctx, srcAddr, dstAddr, mover := redelegationFromSharedValidator(t)
	dst, err := app.AllianceKeeper.GetAllianceValidator(ctx, dstAddr)
	require.NoError(t, err)
	_, err = app.AllianceKeeper.Undelegate(ctx, mover, dst, sdk.NewInt64Coin(AllianceDenom, 95))
	require.NoError(t, err)
	feesBefore := feesCollected(app, ctx)

	requireSourceSlashedByTenth(t, app, ctx, srcAddr)

	require.Equal(t, math.NewInt(85), queuedAt(t, app, ctx, mover, dstAddr))
	require.Equal(t, math.NewInt(10), feesCollected(app, ctx).Sub(feesBefore))
	delegation, found := app.AllianceKeeper.GetDelegation(ctx, mover, dstAddr, AllianceDenom)
	require.True(t, found)
	require.Equal(t, math.LegacyNewDec(5), delegation.Shares)
	var balance sdk.Coin
	app.AllianceKeeper.IterateRedelegations(ctx, func(redelegation types.Redelegation, _ time.Time) bool {
		balance = redelegation.Balance
		return true
	})
	require.Equal(t, sdk.NewInt64Coin(AllianceDenom, 90), balance)

	// What matures is what the slash left.
	unbondingTime, err := app.StakingKeeper.UnbondingTime(ctx)
	require.NoError(t, err)
	ctx = ctx.WithBlockTime(ctx.BlockTime().Add(unbondingTime).Add(time.Second))
	require.NoError(t, app.AllianceKeeper.CompleteUnbondings(ctx))
	require.Equal(t, math.NewInt(1000-100+85), app.BankKeeper.GetBalance(ctx, mover, AllianceDenom).Amount)
}

// With everything undelegated at the destination there is no delegation left
// there at all, and the slash comes out of the unbonding alone.
func TestSlashingAfterRedelegationAndFullUndelegationAtDestination(t *testing.T) {
	app, ctx, srcAddr, dstAddr, mover := redelegationFromSharedValidator(t)
	dst, err := app.AllianceKeeper.GetAllianceValidator(ctx, dstAddr)
	require.NoError(t, err)
	_, err = app.AllianceKeeper.Undelegate(ctx, mover, dst, sdk.NewInt64Coin(AllianceDenom, 100))
	require.NoError(t, err)
	_, found := app.AllianceKeeper.GetDelegation(ctx, mover, dstAddr, AllianceDenom)
	require.False(t, found)

	requireSourceSlashedByTenth(t, app, ctx, srcAddr)

	require.Equal(t, math.NewInt(90), queuedAt(t, app, ctx, mover, dstAddr))
}

// Shortening the staking unbonding period after a redelegation must neither
// make the moved tokens withdrawable before their slash exposure ends nor
// hide the destination undelegation from a source slash.
func TestSlashingAfterRedelegationAndShorterUnbondingPeriod(t *testing.T) {
	app, ctx, srcAddr, dstAddr, mover := redelegationFromSharedValidator(t)
	var redelegationCompletion time.Time
	app.AllianceKeeper.IterateRedelegations(ctx, func(_ types.Redelegation, completion time.Time) bool {
		redelegationCompletion = completion
		return true
	})
	require.False(t, redelegationCompletion.IsZero())

	params, err := app.StakingKeeper.GetParams(ctx)
	require.NoError(t, err)
	params.UnbondingTime = time.Hour
	require.NoError(t, app.StakingKeeper.SetParams(ctx, params))
	dst, err := app.AllianceKeeper.GetAllianceValidator(ctx, dstAddr)
	require.NoError(t, err)
	undelegationCompletion, err := app.AllianceKeeper.Undelegate(ctx, mover, dst, sdk.NewInt64Coin(AllianceDenom, 100))
	require.NoError(t, err)
	require.Equal(t, redelegationCompletion, *undelegationCompletion)

	feesBefore := feesCollected(app, ctx)
	requireSourceSlashedByTenth(t, app, ctx, srcAddr)
	require.Equal(t, math.NewInt(90), queuedAt(t, app, ctx, mover, dstAddr))
	require.Equal(t, math.NewInt(10), feesCollected(app, ctx).Sub(feesBefore))
}

// When the unbonding does not cover the slash, the rest comes out of what is
// still delegated at the destination.
func TestSlashingAfterRedelegationSplitsBetweenUnbondingAndDelegation(t *testing.T) {
	app, ctx, srcAddr, dstAddr, mover := redelegationFromSharedValidator(t)
	dst, err := app.AllianceKeeper.GetAllianceValidator(ctx, dstAddr)
	require.NoError(t, err)
	_, err = app.AllianceKeeper.Undelegate(ctx, mover, dst, sdk.NewInt64Coin(AllianceDenom, 4))
	require.NoError(t, err)

	requireSourceSlashedByTenth(t, app, ctx, srcAddr)

	require.True(t, queuedAt(t, app, ctx, mover, dstAddr).IsZero())
	delegation, found := app.AllianceKeeper.GetDelegation(ctx, mover, dstAddr, AllianceDenom)
	require.True(t, found)
	// A slash moves the slashed tokens to every other holder of the asset. So
	// the 96 delegated here stood for 105 once the source was slashed, and the
	// remaining 6 came out of that even though nobody else is delegated to this
	// validator. A little of those 6 comes back as this holder's own part.
	dst, err = app.AllianceKeeper.GetAllianceValidator(ctx, dstAddr)
	require.NoError(t, err)
	asset, found := app.AllianceKeeper.GetAssetByDenom(ctx, AllianceDenom)
	require.True(t, found)
	require.Equal(t, sdk.NewInt64Coin(AllianceDenom, 100), types.GetDelegationTokens(delegation, dst, asset))
	_, broken := alliance.RunAllInvariants(ctx, app.AllianceKeeper)
	require.False(t, broken)
}

// What was already unbonding at the destination before the redelegation did
// not come from the source validator and is not slashed for it.
func TestSlashingAfterRedelegationSparesEarlierUnbondingAtDestination(t *testing.T) {
	app, ctx, srcAddr, dstAddr, mover := redelegationFromSharedValidator(t)
	dst, err := app.AllianceKeeper.GetAllianceValidator(ctx, dstAddr)
	require.NoError(t, err)

	// A second delegator sets up the same position, but with an undelegation
	// at the destination an hour before its redelegation.
	early := test_helpers.AddTestAddrsIncremental(app, ctx, 5, sdk.NewCoins(sdk.NewInt64Coin(AllianceDenom, 1000)))[4]
	src, err := app.AllianceKeeper.GetAllianceValidator(ctx, srcAddr)
	require.NoError(t, err)
	_, err = app.AllianceKeeper.Delegate(ctx, early, src, sdk.NewInt64Coin(AllianceDenom, 100))
	require.NoError(t, err)
	_, err = app.AllianceKeeper.Delegate(ctx, early, dst, sdk.NewInt64Coin(AllianceDenom, 50))
	require.NoError(t, err)
	dst, err = app.AllianceKeeper.GetAllianceValidator(ctx, dstAddr)
	require.NoError(t, err)
	_, err = app.AllianceKeeper.Undelegate(ctx, early, dst, sdk.NewInt64Coin(AllianceDenom, 50))
	require.NoError(t, err)
	ctx = ctx.WithBlockTime(ctx.BlockTime().Add(time.Hour))
	src, err = app.AllianceKeeper.GetAllianceValidator(ctx, srcAddr)
	require.NoError(t, err)
	dst, err = app.AllianceKeeper.GetAllianceValidator(ctx, dstAddr)
	require.NoError(t, err)
	_, err = app.AllianceKeeper.Redelegate(ctx, early, src, dst, sdk.NewInt64Coin(AllianceDenom, 100))
	require.NoError(t, err)

	require.NoError(t, app.StakingKeeper.Hooks().BeforeValidatorSlashed(ctx, srcAddr, math.LegacyNewDecWithPrec(1, 1)))

	require.Equal(t, math.NewInt(50), queuedAt(t, app, ctx, early, dstAddr))
	for _, delegator := range []sdk.AccAddress{early, mover} {
		delegation, found := app.AllianceKeeper.GetDelegation(ctx, delegator, dstAddr, AllianceDenom)
		require.True(t, found)
		require.True(t, delegation.Shares.LT(math.LegacyNewDec(100)), delegation.Shares.String())
	}
}

// The same holds when the destination validator has been removed.
func TestSlashingAfterRedelegationToRemovedValidator(t *testing.T) {
	app, ctx, srcAddr, dstAddr, mover := redelegationFromSharedValidator(t)
	dst, err := app.StakingKeeper.GetValidator(ctx, dstAddr)
	require.NoError(t, err)
	dst.Status = stakingtypes.Unbonded
	require.NoError(t, app.StakingKeeper.SetValidator(ctx, dst))
	require.NoError(t, app.StakingKeeper.RemoveValidator(ctx, dstAddr))
	require.NoError(t, app.AllianceKeeper.ReleaseRemovedValidators(ctx, keeper.MaxRemovedValidatorDelegationsPerBlock))

	// Removal started the undelegation of the 100 that had moved there, and
	// the slash comes out of that.
	requireSourceSlashedByTenth(t, app, ctx, srcAddr)
	require.Equal(t, math.NewInt(90), queuedAt(t, app, ctx, mover, dstAddr))
}

// A removed destination's release is bounded. A source slash that arrives
// before the release reaches the redelegation must still slash the live
// destination delegation.
func TestSlashingAfterRedelegationToRemovedValidatorBeforeRelease(t *testing.T) {
	app, ctx, srcAddr, dstAddr, mover := redelegationFromSharedValidator(t)
	// A delegation whose address sorts before the mover consumes the first
	// release slot.
	addrs := test_helpers.AddTestAddrsIncremental(app, ctx, 3, sdk.NewCoins(sdk.NewInt64Coin(AllianceDenom, 1000)))
	dummy := addrs[2]
	dst, err := app.AllianceKeeper.GetAllianceValidator(ctx, dstAddr)
	require.NoError(t, err)
	_, err = app.AllianceKeeper.Delegate(ctx, dummy, dst, sdk.NewInt64Coin(AllianceDenom, 1))
	require.NoError(t, err)

	validator, err := app.StakingKeeper.GetValidator(ctx, dstAddr)
	require.NoError(t, err)
	validator.Status = stakingtypes.Unbonded
	require.NoError(t, app.StakingKeeper.SetValidator(ctx, validator))
	require.NoError(t, app.StakingKeeper.RemoveValidator(ctx, dstAddr))
	require.NoError(t, app.AllianceKeeper.ReleaseRemovedValidators(ctx, 1))
	_, found := app.AllianceKeeper.GetDelegation(ctx, mover, dstAddr, AllianceDenom)
	require.True(t, found)

	require.NoError(t, app.AllianceKeeper.SlashValidator(ctx, srcAddr, math.LegacyNewDecWithPrec(1, 1)))
	delegation, found := app.AllianceKeeper.GetDelegation(ctx, mover, dstAddr, AllianceDenom)
	require.True(t, found)
	// The live destination delegation loses shares. Its token value stays at
	// 100 because the slash is socialized across the asset; it must not gain
	// the 10 that the source validator's delegators lost.
	require.True(t, delegation.Shares.LT(math.LegacyNewDec(100)), "slash did not take shares: %s", delegation.Shares)
	info, found := app.AllianceKeeper.GetAllianceValidatorInfo(ctx, dstAddr)
	require.True(t, found)
	dstVal := types.AllianceValidator{Validator: &stakingtypes.Validator{OperatorAddress: dstAddr.String()}, AllianceValidatorInfo: &info}
	asset, found := app.AllianceKeeper.GetAssetByDenom(ctx, AllianceDenom)
	require.True(t, found)
	require.Equal(t, sdk.NewInt64Coin(AllianceDenom, 100), types.GetDelegationTokens(delegation, dstVal, asset))

	require.NoError(t, app.AllianceKeeper.ReleaseRemovedValidators(ctx, keeper.MaxRemovedValidatorDelegationsPerBlock))
	require.Equal(t, math.NewInt(100), queuedAt(t, app, ctx, mover, dstAddr))
}

// A redelegation matures while an undelegation it backed is still queued. The
// stale liability must not abort a later destination slash.
func TestSlashingAfterRedelegationMaturesBeforeUndelegation(t *testing.T) {
	app, ctx, srcAddr, dstAddr, _ := redelegationFromSharedValidator(t)

	params, err := app.StakingKeeper.GetParams(ctx)
	require.NoError(t, err)
	params.UnbondingTime = time.Hour
	require.NoError(t, app.StakingKeeper.SetParams(ctx, params))

	// A second delegator makes a one-hour redelegation to the same destination.
	addrs := test_helpers.AddTestAddrsIncremental(app, ctx, 3, sdk.NewCoins(sdk.NewInt64Coin(AllianceDenom, 1000)))
	bystander := addrs[2]
	src, err := app.AllianceKeeper.GetAllianceValidator(ctx, srcAddr)
	require.NoError(t, err)
	dst, err := app.AllianceKeeper.GetAllianceValidator(ctx, dstAddr)
	require.NoError(t, err)
	_, err = app.AllianceKeeper.Redelegate(ctx, bystander, src, dst, sdk.NewInt64Coin(AllianceDenom, 100))
	require.NoError(t, err)

	// Half an hour later, undelegate at the destination: the undelegation
	// completes half an hour after the redelegation does.
	ctx = ctx.WithBlockTime(ctx.BlockTime().Add(30 * time.Minute))
	dst, err = app.AllianceKeeper.GetAllianceValidator(ctx, dstAddr)
	require.NoError(t, err)
	_, err = app.AllianceKeeper.Undelegate(ctx, bystander, dst, sdk.NewInt64Coin(AllianceDenom, 100))
	require.NoError(t, err)

	// Past the redelegation maturity, before the undelegation completes.
	ctx = ctx.WithBlockTime(ctx.BlockTime().Add(31 * time.Minute))
	app.AllianceKeeper.CompleteRedelegations(ctx)
	require.False(t, app.AllianceKeeper.HasRedelegation(ctx, bystander, dstAddr, AllianceDenom))
	require.Equal(t, math.NewInt(100), queuedAt(t, app, ctx, bystander, dstAddr))

	require.NoError(t, app.AllianceKeeper.SlashValidator(ctx, dstAddr, math.LegacyNewDecWithPrec(1, 1)))
	require.Equal(t, math.NewInt(90), queuedAt(t, app, ctx, bystander, dstAddr))
}

// A slash of a redelegation's source finds the undelegations that are liable
// for it through a list kept per delegator, validator and denomination. An
// undelegation with no liability is not listed, and a listed one leaves the
// list when it completes.
func TestUndelegationLiabilityIndexFollowsTheQueue(t *testing.T) {
	app, ctx, srcAddr, dstAddr, mover := redelegationFromSharedValidator(t)
	listed := func(delegator sdk.AccAddress, valAddr sdk.ValAddress) (n int) {
		prefix := types.GetUndelegationLiabilityIndexPrefix(delegator, AllianceDenom, valAddr)
		iter, err := app.AllianceKeeper.StoreService().OpenKVStore(ctx).Iterator(prefix, storetypes.PrefixEndBytes(prefix))
		require.NoError(t, err)
		for ; iter.Valid(); iter.Next() {
			n++
		}
		require.NoError(t, iter.Close())
		return n
	}

	// The bystander undelegates what it delegated itself: no liability.
	bystander := test_helpers.AddTestAddrsIncremental(app, ctx, 3, sdk.NewCoins())[2]
	src, err := app.AllianceKeeper.GetAllianceValidator(ctx, srcAddr)
	require.NoError(t, err)
	_, err = app.AllianceKeeper.Undelegate(ctx, bystander, src, sdk.NewInt64Coin(AllianceDenom, 100))
	require.NoError(t, err)
	require.Zero(t, listed(bystander, srcAddr))

	// The mover undelegates what it redelegated.
	dst, err := app.AllianceKeeper.GetAllianceValidator(ctx, dstAddr)
	require.NoError(t, err)
	_, err = app.AllianceKeeper.Undelegate(ctx, mover, dst, sdk.NewInt64Coin(AllianceDenom, 95))
	require.NoError(t, err)
	require.Equal(t, 1, listed(mover, dstAddr))

	unbondingTime, err := app.StakingKeeper.UnbondingTime(ctx)
	require.NoError(t, err)
	ctx = ctx.WithBlockTime(ctx.BlockTime().Add(unbondingTime).Add(time.Second))
	require.NoError(t, app.AllianceKeeper.CompleteUnbondings(ctx))
	require.Zero(t, listed(mover, dstAddr))
}

func TestSlashingAfterUndelegation(t *testing.T) {
	app, ctx := createTestContext(t)
	startTime := time.Now()
	ctx = ctx.WithBlockTime(startTime).WithBlockHeight(1)
	app.AllianceKeeper.InitGenesis(ctx, &types.GenesisState{
		Params: types.DefaultParams(),
		Assets: []types.AllianceAsset{
			{
				Denom:        AllianceDenom,
				RewardWeight: math.LegacyNewDec(2),
				TakeRate:     math.LegacyNewDec(0),
				TotalTokens:  math.ZeroInt(),
			},
			{
				Denom:        AllianceDenomTwo,
				RewardWeight: math.LegacyNewDec(10),
				TakeRate:     math.LegacyNewDec(0),
				TotalTokens:  math.ZeroInt(),
			},
		},
	})

	// Set tax and rewards to be zero for easier calculation
	distParams, err := app.DistrKeeper.Params.Get(ctx)
	require.NoError(t, err)
	distParams.CommunityTax = math.LegacyZeroDec()
	err = app.DistrKeeper.Params.Set(ctx, distParams)
	require.NoError(t, err)

	// Accounts
	addrs := test_helpers.AddTestAddrsIncremental(app, ctx, 4, sdk.NewCoins(
		sdk.NewCoin(AllianceDenom, math.NewInt(20_000_000)),
		sdk.NewCoin(AllianceDenomTwo, math.NewInt(20_000_000)),
	))
	pks := test_helpers.CreateTestPubKeys(2)

	// Creating two validators: 1 with 0% commission, 1 with 100% commission
	valAddr1 := sdk.ValAddress(addrs[0])
	_val1 := teststaking.NewValidator(t, valAddr1, pks[0])
	_val1.Commission = stakingtypes.Commission{
		CommissionRates: stakingtypes.CommissionRates{
			Rate:          math.LegacyNewDec(0),
			MaxRate:       math.LegacyNewDec(0),
			MaxChangeRate: math.LegacyNewDec(0),
		},
		UpdateTime: time.Now(),
	}
	test_helpers.RegisterNewValidator(t, app, ctx, _val1)
	val1, err := app.AllianceKeeper.GetAllianceValidator(ctx, valAddr1)
	require.NoError(t, err)

	valAddr2 := sdk.ValAddress(addrs[1])
	_val2 := teststaking.NewValidator(t, valAddr2, pks[1])
	_val2.Commission = stakingtypes.Commission{
		CommissionRates: stakingtypes.CommissionRates{
			Rate:          math.LegacyNewDec(1),
			MaxRate:       math.LegacyNewDec(1),
			MaxChangeRate: math.LegacyNewDec(0),
		},
		UpdateTime: time.Now(),
	}
	test_helpers.RegisterNewValidator(t, app, ctx, _val2)
	val2, err := app.AllianceKeeper.GetAllianceValidator(ctx, valAddr2)
	require.NoError(t, err)

	user1 := addrs[2]
	user2 := addrs[3]

	// Users add delegations
	_, err = app.AllianceKeeper.Delegate(ctx, user1, val1, sdk.NewCoin(AllianceDenom, math.NewInt(10_000_000)))
	require.NoError(t, err)
	_, err = app.AllianceKeeper.Delegate(ctx, user1, val2, sdk.NewCoin(AllianceDenom, math.NewInt(10_000_000)))
	require.NoError(t, err)
	_, err = app.AllianceKeeper.Delegate(ctx, user2, val2, sdk.NewCoin(AllianceDenom, math.NewInt(10_000_000)))
	require.NoError(t, err)

	_, err = app.AllianceKeeper.Delegate(ctx, user1, val1, sdk.NewCoin(AllianceDenomTwo, math.NewInt(10_000_000)))
	require.NoError(t, err)
	_, err = app.AllianceKeeper.Delegate(ctx, user1, val2, sdk.NewCoin(AllianceDenomTwo, math.NewInt(10_000_000)))
	require.NoError(t, err)
	_, err = app.AllianceKeeper.Delegate(ctx, user2, val1, sdk.NewCoin(AllianceDenomTwo, math.NewInt(10_000_000)))
	require.NoError(t, err)
	_, err = app.AllianceKeeper.Delegate(ctx, user2, val2, sdk.NewCoin(AllianceDenomTwo, math.NewInt(10_000_000)))
	require.NoError(t, err)

	assets := app.AllianceKeeper.GetAllAssets(ctx)
	err = app.AllianceKeeper.RebalanceBondTokenWeights(ctx, assets)
	require.NoError(t, err)
	totalBonded, err := app.StakingKeeper.TotalValidatorPower(ctx)
	require.NoError(t, err)
	require.Equal(t, math.NewInt(12_999_999), totalBonded)

	_, err = app.AllianceKeeper.Undelegate(ctx, user1, val1, sdk.NewCoin(AllianceDenom, math.NewInt(10_000_000)))
	require.NoError(t, err)

	// Expect to have undelegation index saved
	undelegationIndexIter := app.AllianceKeeper.IterateUndelegationsBySrcValidator(ctx, valAddr1)
	require.True(t, undelegationIndexIter.Valid())

	assets = app.AllianceKeeper.GetAllAssets(ctx)
	err = app.AllianceKeeper.RebalanceBondTokenWeights(ctx, assets)
	require.NoError(t, err)

	totalBonded, err = app.StakingKeeper.TotalValidatorPower(ctx)
	require.NoError(t, err)
	require.Equal(t, math.NewInt(13_000_000), totalBonded)

	// Now we slash val 1
	val1, _ = app.AllianceKeeper.GetAllianceValidator(ctx, valAddr1)
	valPower1 := val1.GetConsensusPower(app.StakingKeeper.PowerReduction(ctx))
	valConAddr1, _ := val1.GetConsAddr()
	slashFraction, err := app.SlashingKeeper.SlashFractionDoubleSign(ctx)
	require.NoError(t, err)
	err = app.SlashingKeeper.Slash(ctx, valConAddr1, slashFraction, valPower1, 1)
	require.NoError(t, err)

	// Expect something to be slashed from undelegation entry
	unbondingTime, err := app.StakingKeeper.UnbondingTime(ctx)
	require.NoError(t, err)
	undelegationsIter := app.AllianceKeeper.IterateUndelegationsByCompletionTime(ctx, ctx.BlockTime().Add(unbondingTime).Add(time.Second))
	require.True(t, undelegationsIter.Valid())
	var undelegations types.QueuedUndelegation
	app.AppCodec().MustUnmarshal(undelegationsIter.Value(), &undelegations)
	require.Equal(t, 1, len(undelegations.Entries))
	entry := undelegations.Entries[0]
	require.Greater(t, math.NewInt(10_000_000).Int64(), entry.Balance.Amount.Int64())

	// Move time to after undelegation completes
	ctx = ctx.WithBlockTime(ctx.BlockTime().Add(unbondingTime).Add(time.Second))

	// Now we slash val 1
	_, err = app.AllianceKeeper.GetAllianceValidator(ctx, valAddr1)
	require.NoError(t, err)
	err = app.SlashingKeeper.Slash(ctx, valConAddr1, slashFraction, valPower1, 1)
	require.NoError(t, err)

	// Expect that delegation stayed the same
	undelegationsIter = app.AllianceKeeper.IterateUndelegationsByCompletionTime(ctx, ctx.BlockTime())
	require.True(t, undelegationsIter.Valid())
	var newUndelegations types.QueuedUndelegation
	app.AppCodec().MustUnmarshal(undelegationsIter.Value(), &newUndelegations)
	require.Equal(t, 1, len(newUndelegations.Entries))
	entry2 := newUndelegations.Entries[0]
	require.Equal(t, entry.Balance.Amount.Int64(), entry2.Balance.Amount.Int64())

	_, stop := alliance.RunAllInvariants(ctx, app.AllianceKeeper)
	require.False(t, stop)
}

func TestSlashUndelegationsMatchesValidatorAndDenomination(t *testing.T) {
	app, ctx := createTestContext(t)
	ctx = ctx.WithBlockTime(time.Unix(1, 0).UTC())
	addrs := test_helpers.AddTestAddrsIncremental(app, ctx, 3, sdk.NewCoins())
	target, other := sdk.ValAddress(addrs[0]), sdk.ValAddress(addrs[1])
	pubKeys := test_helpers.CreateTestPubKeys(2)
	test_helpers.RegisterNewValidator(t, app, ctx, teststaking.NewValidator(t, target, pubKeys[0]))
	test_helpers.RegisterNewValidator(t, app, ctx, teststaking.NewValidator(t, other, pubKeys[1]))
	delegator := addrs[2].String()
	queued := types.QueuedUndelegation{Entries: []*types.Undelegation{
		{DelegatorAddress: delegator, ValidatorAddress: target.String(), Balance: sdk.NewInt64Coin(AllianceDenom, 100)},
		{DelegatorAddress: delegator, ValidatorAddress: other.String(), Balance: sdk.NewInt64Coin(AllianceDenom, 120)},
		{DelegatorAddress: delegator, ValidatorAddress: target.String(), Balance: sdk.NewInt64Coin(AllianceDenomTwo, 60)},
		{DelegatorAddress: delegator, ValidatorAddress: strings.ToUpper(target.String()), Balance: sdk.NewInt64Coin(AllianceDenom, 80)},
	}}
	completion := ctx.BlockTime().Add(time.Hour)
	app.AllianceKeeper.InitGenesis(ctx, &types.GenesisState{
		Params: types.DefaultParams(),
		Undelegations: []types.UndelegationState{
			{CompletionTime: completion, Undelegation: queued},
		},
	})
	escrow := sdk.NewCoins()
	for _, entry := range queued.Entries {
		escrow = escrow.Add(entry.Balance)
	}
	require.NoError(t, app.BankKeeper.MintCoins(ctx, types.ModuleName, escrow))
	feeCollectorAddr := app.AccountKeeper.GetModuleAddress(authtypes.FeeCollectorName)
	feesBefore := app.BankKeeper.GetAllBalances(ctx, feeCollectorAddr)

	require.NoError(t, app.AllianceKeeper.SlashValidator(ctx, target, math.LegacyNewDecWithPrec(5, 1)))

	iter := app.AllianceKeeper.IterateUndelegationsByCompletionTime(ctx, completion.Add(time.Second))
	defer iter.Close()
	require.True(t, iter.Valid())
	var updated types.QueuedUndelegation
	require.NoError(t, app.AppCodec().Unmarshal(iter.Value(), &updated))
	queued.Entries[0].Balance = sdk.NewInt64Coin(AllianceDenom, 50)
	queued.Entries[2].Balance = sdk.NewInt64Coin(AllianceDenomTwo, 30)
	queued.Entries[3].Balance = sdk.NewInt64Coin(AllianceDenom, 40)
	require.Equal(t, queued, updated)
	require.Equal(t, feesBefore.Add(sdk.NewInt64Coin(AllianceDenom, 90), sdk.NewInt64Coin(AllianceDenomTwo, 30)),
		app.BankKeeper.GetAllBalances(ctx, feeCollectorAddr))
}

func TestSlashingIncorrectAmount(t *testing.T) {
	// SETUP
	app, ctx := createTestContext(t)
	startTime := time.Now()
	ctx = ctx.WithBlockTime(startTime).WithBlockHeight(1)
	app.AllianceKeeper.InitGenesis(ctx, &types.GenesisState{
		Params: types.DefaultParams(),
		Assets: []types.AllianceAsset{
			{
				Denom:        AllianceDenom,
				RewardWeight: math.LegacyNewDec(2),
				TakeRate:     math.LegacyNewDec(0),
				TotalTokens:  math.ZeroInt(),
			},
		},
	})

	// Create and register the validator
	addrs := test_helpers.AddTestAddrsIncremental(app, ctx, 4, sdk.NewCoins(
		sdk.NewCoin(AllianceDenom, math.NewInt(20_000_000)),
	))
	pks := test_helpers.CreateTestPubKeys(2)
	valAddr1 := sdk.ValAddress(addrs[0])

	_val1 := teststaking.NewValidator(t, valAddr1, pks[0])
	_val1.Commission = stakingtypes.Commission{
		CommissionRates: stakingtypes.CommissionRates{
			Rate:          math.LegacyNewDec(0),
			MaxRate:       math.LegacyNewDec(0),
			MaxChangeRate: math.LegacyNewDec(0),
		},
		UpdateTime: time.Now(),
	}
	test_helpers.RegisterNewValidator(t, app, ctx, _val1)

	// Slash validator with incorrect amounts
	err := app.AllianceKeeper.SlashValidator(ctx, sdk.ValAddress(addrs[0]), math.LegacyNewDec(2))
	require.EqualErrorf(t, err, "slashed fraction must be greater than 0 and less than or equal to 1: 2.000000000000000000", "")

	err = app.AllianceKeeper.SlashValidator(ctx, sdk.ValAddress(addrs[0]), math.LegacyNewDec(-1))
	require.EqualErrorf(t, err, "slashed fraction must be greater than 0 and less than or equal to 1: -1.000000000000000000", "")
}
