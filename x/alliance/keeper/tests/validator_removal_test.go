package tests_test

import (
	"bytes"
	"testing"
	"time"

	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	teststaking "github.com/cosmos/cosmos-sdk/x/staking/testutil"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
	"github.com/stretchr/testify/require"

	"github.com/terra-money/core/v2/x/alliance"
	"github.com/terra-money/core/v2/x/alliance/keeper"
	test_helpers "github.com/terra-money/core/v2/x/alliance/testutil"
	"github.com/terra-money/core/v2/x/alliance/types"
)

// removeValidator takes a validator out of x/staking the way the end of its
// unbonding period does.
func removeValidator(t *testing.T, app *test_helpers.App, ctx sdk.Context, valAddr sdk.ValAddress) {
	t.Helper()
	validator, err := app.StakingKeeper.GetValidator(ctx, valAddr)
	require.NoError(t, err)
	validator.Status = stakingtypes.Unbonded
	require.NoError(t, app.StakingKeeper.SetValidator(ctx, validator))
	require.NoError(t, app.StakingKeeper.RemoveValidator(ctx, valAddr))
	require.NoError(t, app.AllianceKeeper.ReleaseRemovedValidators(ctx, keeper.MaxRemovedValidatorDelegationsPerBlock))
}

// Undelegating, redelegating and claiming all need the staking validator, so
// what was delegated to a validator had no way out once x/staking removed it.
// Removal now undelegates it.
func TestRemovingAValidatorReleasesItsDelegations(t *testing.T) {
	app, ctx := createTestContext(t)
	ctx = ctx.WithBlockTime(time.Unix(1, 0).UTC()).WithBlockHeight(1)
	funds := sdk.NewCoins(sdk.NewInt64Coin(AllianceDenom, 1000), sdk.NewInt64Coin(AllianceDenomTwo, 1000))
	addrs := test_helpers.AddTestAddrsIncremental(app, ctx, 4, funds)
	leaving, staying := sdk.ValAddress(addrs[0]), sdk.ValAddress(addrs[1])
	alice, bob := addrs[2], addrs[3]
	pubKeys := test_helpers.CreateTestPubKeys(2)
	test_helpers.RegisterNewValidator(t, app, ctx, teststaking.NewValidator(t, leaving, pubKeys[0]))
	test_helpers.RegisterNewValidator(t, app, ctx, teststaking.NewValidator(t, staying, pubKeys[1]))
	app.AllianceKeeper.InitGenesis(ctx, &types.GenesisState{
		Params: types.DefaultParams(),
		Assets: []types.AllianceAsset{
			types.NewAllianceAsset(AllianceDenom, math.LegacyOneDec(), math.LegacyZeroDec(), math.LegacyOneDec(), math.LegacyZeroDec(), ctx.BlockTime()),
			types.NewAllianceAsset(AllianceDenomTwo, math.LegacyOneDec(), math.LegacyZeroDec(), math.LegacyOneDec(), math.LegacyZeroDec(), ctx.BlockTime()),
		},
	})
	delegate := func(delegator sdk.AccAddress, valAddr sdk.ValAddress, denom string, amount int64) {
		t.Helper()
		validator, err := app.AllianceKeeper.GetAllianceValidator(ctx, valAddr)
		require.NoError(t, err)
		_, err = app.AllianceKeeper.Delegate(ctx, delegator, validator, sdk.NewInt64Coin(denom, amount))
		require.NoError(t, err)
	}
	delegate(alice, leaving, AllianceDenom, 100)
	delegate(alice, leaving, AllianceDenomTwo, 30)
	delegate(bob, leaving, AllianceDenom, 50)
	delegate(bob, staying, AllianceDenom, 70)

	removeValidator(t, app, ctx, leaving)

	// Nothing is left delegated to the validator, and each delegation is
	// unbonding in full.
	for _, position := range []struct {
		delegator sdk.AccAddress
		denom     string
		amount    int64
	}{{alice, AllianceDenom, 100}, {alice, AllianceDenomTwo, 30}, {bob, AllianceDenom, 50}} {
		_, found := app.AllianceKeeper.GetDelegation(ctx, position.delegator, leaving, position.denom)
		require.False(t, found)
		unbondings, err := app.AllianceKeeper.GetUnbondings(ctx, position.denom, position.delegator, leaving)
		require.NoError(t, err)
		require.Len(t, unbondings, 1)
		require.Equal(t, math.NewInt(position.amount), unbondings[0].Amount)
	}
	_, found := app.AllianceKeeper.GetAllianceValidatorInfo(ctx, leaving)
	require.False(t, found)

	// The assets no longer count it, and the delegation elsewhere is as it was.
	asset, found := app.AllianceKeeper.GetAssetByDenom(ctx, AllianceDenom)
	require.True(t, found)
	require.Equal(t, math.NewInt(70), asset.TotalTokens)
	require.Equal(t, math.LegacyNewDec(70), asset.TotalValidatorShares)
	assetTwo, found := app.AllianceKeeper.GetAssetByDenom(ctx, AllianceDenomTwo)
	require.True(t, found)
	require.True(t, assetTwo.TotalTokens.IsZero())
	require.True(t, assetTwo.TotalValidatorShares.IsZero())
	remaining, err := app.AllianceKeeper.GetAllianceValidator(ctx, staying)
	require.NoError(t, err)
	delegation, found := app.AllianceKeeper.GetDelegation(ctx, bob, staying, AllianceDenom)
	require.True(t, found)
	require.Equal(t, sdk.NewInt64Coin(AllianceDenom, 70), types.GetDelegationTokens(delegation, remaining, asset))
	_, broken := alliance.RunAllInvariants(ctx, app.AllianceKeeper)
	require.False(t, broken)

	// The tokens come back after the unbonding time.
	unbondingTime, err := app.StakingKeeper.UnbondingTime(ctx)
	require.NoError(t, err)
	ctx = ctx.WithBlockTime(ctx.BlockTime().Add(unbondingTime).Add(time.Second))
	require.NoError(t, app.AllianceKeeper.CompleteUnbondings(ctx))
	require.Equal(t, math.NewInt(1000), app.BankKeeper.GetBalance(ctx, alice, AllianceDenom).Amount)
	require.Equal(t, math.NewInt(1000), app.BankKeeper.GetBalance(ctx, alice, AllianceDenomTwo).Amount)
	require.Equal(t, math.NewInt(930), app.BankKeeper.GetBalance(ctx, bob, AllianceDenom).Amount)
}

// A validator with nothing delegated to it is forgotten as before, and its
// leftover share of an asset no longer stays counted in the asset's total.
func TestRemovingAValidatorReturnsItsLeftoverShares(t *testing.T) {
	app, ctx := createTestContext(t)
	ctx = ctx.WithBlockTime(time.Unix(1, 0).UTC()).WithBlockHeight(1)
	addrs := test_helpers.AddTestAddrsIncremental(app, ctx, 3, sdk.NewCoins(sdk.NewInt64Coin(AllianceDenom, 1000)))
	leaving, staying := sdk.ValAddress(addrs[0]), sdk.ValAddress(addrs[1])
	pubKeys := test_helpers.CreateTestPubKeys(2)
	test_helpers.RegisterNewValidator(t, app, ctx, teststaking.NewValidator(t, leaving, pubKeys[0]))
	test_helpers.RegisterNewValidator(t, app, ctx, teststaking.NewValidator(t, staying, pubKeys[1]))
	asset := types.NewAllianceAsset(AllianceDenom, math.LegacyOneDec(), math.LegacyZeroDec(), math.LegacyOneDec(), math.LegacyZeroDec(), ctx.BlockTime())
	asset.TotalTokens = math.NewInt(70)
	asset.TotalValidatorShares = math.LegacyNewDec(71)
	app.AllianceKeeper.InitGenesis(ctx, &types.GenesisState{
		Params: types.DefaultParams(),
		Assets: []types.AllianceAsset{asset},
		ValidatorInfos: []types.ValidatorInfoState{
			{ValidatorAddress: leaving.String(), Validator: types.AllianceValidatorInfo{
				ValidatorShares: sdk.NewDecCoins(sdk.NewInt64DecCoin(AllianceDenom, 1)),
			}},
			{ValidatorAddress: staying.String(), Validator: types.AllianceValidatorInfo{
				ValidatorShares: sdk.NewDecCoins(sdk.NewInt64DecCoin(AllianceDenom, 70)),
			}},
		},
	})

	removeValidator(t, app, ctx, leaving)

	asset, found := app.AllianceKeeper.GetAssetByDenom(ctx, AllianceDenom)
	require.True(t, found)
	require.Equal(t, math.LegacyNewDec(70), asset.TotalValidatorShares)
	_, broken := alliance.RunAllInvariants(ctx, app.AllianceKeeper)
	require.False(t, broken)
}

// Rewards earned before the validator left are paid out with the release.
func TestRemovingAValidatorPaysOutstandingRewards(t *testing.T) {
	app, ctx := createTestContext(t)
	ctx = ctx.WithBlockTime(time.Unix(1, 0).UTC()).WithBlockHeight(1)
	addrs := test_helpers.AddTestAddrsIncremental(app, ctx, 2, sdk.NewCoins(sdk.NewInt64Coin(AllianceDenom, 1000)))
	leaving, alice := sdk.ValAddress(addrs[0]), addrs[1]
	test_helpers.RegisterNewValidator(t, app, ctx, teststaking.NewValidator(t, leaving, test_helpers.CreateTestPubKeys(1)[0]))
	app.AllianceKeeper.InitGenesis(ctx, &types.GenesisState{
		Params: types.DefaultParams(),
		Assets: []types.AllianceAsset{
			types.NewAllianceAsset(AllianceDenom, math.LegacyOneDec(), math.LegacyZeroDec(), math.LegacyOneDec(), math.LegacyZeroDec(), ctx.BlockTime()),
		},
	})
	validator, err := app.AllianceKeeper.GetAllianceValidator(ctx, leaving)
	require.NoError(t, err)
	_, err = app.AllianceKeeper.Delegate(ctx, alice, validator, sdk.NewInt64Coin(AllianceDenom, 100))
	require.NoError(t, err)

	// 40 of a reward denom reach the validator's delegators.
	rewards := sdk.NewCoins(sdk.NewInt64Coin("reward", 40))
	funder := test_helpers.AddTestAddrsIncremental(app, ctx, 3, rewards)[2]
	validator, err = app.AllianceKeeper.GetAllianceValidator(ctx, leaving)
	require.NoError(t, err)
	require.NoError(t, app.AllianceKeeper.AddAssetsToRewardPool(ctx, funder, validator, rewards))
	before := app.BankKeeper.GetBalance(ctx, alice, "reward").Amount

	removeValidator(t, app, ctx, leaving)

	require.Equal(t, math.NewInt(40), app.BankKeeper.GetBalance(ctx, alice, "reward").Amount.Sub(before))
	unbondings, err := app.AllianceKeeper.GetUnbondings(ctx, AllianceDenom, alice, leaving)
	require.NoError(t, err)
	require.Len(t, unbondings, 1)
	require.Equal(t, math.NewInt(100), unbondings[0].Amount)

	// With the validator gone the messages that name it still fail, as they
	// did, but there is nothing left behind them.
	server := keeper.MsgServer{Keeper: app.AllianceKeeper}
	_, err = server.Undelegate(ctx, &types.MsgUndelegate{
		DelegatorAddress: alice.String(), ValidatorAddress: leaving.String(), Amount: sdk.NewInt64Coin(AllianceDenom, 1),
	})
	require.Error(t, err)
}

// The path that needs no help from the test: an asset's reward weight drops to
// zero, the rebalance withdraws the module's stake from a validator that has
// already left the active set, x/staking removes the validator in the middle
// of that rebalance, and the delegation to it is released.
func TestRebalancingReleasesAValidatorItRemoves(t *testing.T) {
	app, ctx := createTestContext(t)
	ctx = ctx.WithBlockTime(time.Unix(1, 0).UTC()).WithBlockHeight(1)
	bondDenom, err := app.StakingKeeper.BondDenom(ctx)
	require.NoError(t, err)
	// A reward weight of one has the module stake as much for the asset as is
	// staked natively, which gives both validators consensus power.
	asset := types.NewAllianceAsset(AllianceDenom, math.LegacyOneDec(), math.LegacyZeroDec(), math.LegacyOneDec(), math.LegacyZeroDec(), ctx.BlockTime())
	app.AllianceKeeper.InitGenesis(ctx, &types.GenesisState{Params: types.DefaultParams(), Assets: []types.AllianceAsset{asset}})
	addrs := test_helpers.AddTestAddrsIncremental(app, ctx, 5, sdk.NewCoins(
		sdk.NewInt64Coin(bondDenom, 10_000_000), sdk.NewInt64Coin(AllianceDenom, 50_000_000),
	))
	leaving, staying := sdk.ValAddress(addrs[0]), sdk.ValAddress(addrs[1])
	alice, bob := addrs[2], addrs[3]

	// The genesis validator carries the native stake.
	native, err := app.StakingKeeper.GetAllDelegations(ctx)
	require.NoError(t, err)
	genesisAddr, err := sdk.ValAddressFromBech32(native[0].ValidatorAddress)
	require.NoError(t, err)
	genesisValidator, err := app.StakingKeeper.GetValidator(ctx, genesisAddr)
	require.NoError(t, err)
	_, err = app.StakingKeeper.Delegate(ctx, addrs[4], math.NewInt(9_000_000), stakingtypes.Unbonded, genesisValidator, true)
	require.NoError(t, err)

	pubKeys := test_helpers.CreateTestPubKeys(2)
	test_helpers.RegisterNewValidator(t, app, ctx, teststaking.NewValidator(t, leaving, pubKeys[0]))
	test_helpers.RegisterNewValidator(t, app, ctx, teststaking.NewValidator(t, staying, pubKeys[1]))
	for _, position := range []struct {
		delegator sdk.AccAddress
		valAddr   sdk.ValAddress
		amount    int64
	}{{alice, leaving, 10_000_000}, {bob, staying, 20_000_000}} {
		validator, err := app.AllianceKeeper.GetAllianceValidator(ctx, position.valAddr)
		require.NoError(t, err)
		_, err = app.AllianceKeeper.Delegate(ctx, position.delegator, validator, sdk.NewInt64Coin(AllianceDenom, position.amount))
		require.NoError(t, err)
	}
	rebalance := func() {
		t.Helper()
		require.NoError(t, app.AllianceKeeper.RebalanceBondTokenWeights(ctx, app.AllianceKeeper.GetAllAssets(ctx)))
		_, err := app.StakingKeeper.ApplyAndReturnValidatorSetUpdates(ctx)
		require.NoError(t, err)
	}
	rebalance()

	// The validator with the least stake drops out of the active set and
	// finishes unbonding. It is kept, because the module is still delegated
	// to it.
	params, err := app.StakingKeeper.GetParams(ctx)
	require.NoError(t, err)
	params.MaxValidators = 2
	require.NoError(t, app.StakingKeeper.SetParams(ctx, params))
	_, err = app.StakingKeeper.ApplyAndReturnValidatorSetUpdates(ctx)
	require.NoError(t, err)
	ctx = ctx.WithBlockTime(ctx.BlockTime().Add(params.UnbondingTime).Add(time.Second)).WithBlockHeight(2)
	require.NoError(t, app.StakingKeeper.UnbondAllMatureValidators(ctx))
	unbonded, err := app.StakingKeeper.GetValidator(ctx, leaving)
	require.NoError(t, err)
	require.Equal(t, stakingtypes.Unbonded, unbonded.Status)
	require.True(t, unbonded.DelegatorShares.IsPositive())

	// Governance takes the asset's reward weight to zero.
	asset, found := app.AllianceKeeper.GetAssetByDenom(ctx, AllianceDenom)
	require.True(t, found)
	asset.RewardWeight = math.LegacyZeroDec()
	require.NoError(t, app.AllianceKeeper.UpdateAllianceAsset(ctx, asset))
	rebalance()
	require.NoError(t, app.AllianceKeeper.ReleaseRemovedValidators(ctx, keeper.MaxRemovedValidatorDelegationsPerBlock))

	_, err = app.StakingKeeper.GetValidator(ctx, leaving)
	require.ErrorIs(t, err, stakingtypes.ErrNoValidatorFound)
	_, found = app.AllianceKeeper.GetAllianceValidatorInfo(ctx, leaving)
	require.False(t, found)
	_, found = app.AllianceKeeper.GetDelegation(ctx, alice, leaving, AllianceDenom)
	require.False(t, found)
	unbondings, err := app.AllianceKeeper.GetUnbondings(ctx, AllianceDenom, alice, leaving)
	require.NoError(t, err)
	require.Len(t, unbondings, 1)
	require.Equal(t, math.NewInt(10_000_000), unbondings[0].Amount)

	// The validator that stayed is untouched, and the next rebalance runs.
	asset, found = app.AllianceKeeper.GetAssetByDenom(ctx, AllianceDenom)
	require.True(t, found)
	require.Equal(t, math.NewInt(20_000_000), asset.TotalTokens)
	remaining, err := app.AllianceKeeper.GetAllianceValidator(ctx, staying)
	require.NoError(t, err)
	delegation, found := app.AllianceKeeper.GetDelegation(ctx, bob, staying, AllianceDenom)
	require.True(t, found)
	require.Equal(t, math.NewInt(20_000_000), types.GetDelegationTokens(delegation, remaining, asset).Amount)
	_, broken := alliance.RunAllInvariants(ctx, app.AllianceKeeper)
	require.False(t, broken)
	rebalance()
}

func TestRemovingAValidatorIsReleasedInBoundedBatches(t *testing.T) {
	app, ctx := createTestContext(t)
	ctx = ctx.WithBlockTime(time.Unix(1, 0).UTC()).WithBlockHeight(1)
	leaving := sdk.ValAddress(test_helpers.AddTestAddrsIncremental(app, ctx, 1, sdk.NewCoins())[0])
	test_helpers.RegisterNewValidator(t, app, ctx, teststaking.NewValidator(t, leaving, test_helpers.CreateTestPubKeys(1)[0]))
	app.AllianceKeeper.InitGenesis(ctx, &types.GenesisState{
		Params: types.DefaultParams(),
		Assets: []types.AllianceAsset{
			types.NewAllianceAsset(AllianceDenom, math.LegacyOneDec(), math.LegacyZeroDec(), math.LegacyOneDec(), math.LegacyZeroDec(), ctx.BlockTime()),
		},
	})
	delegators := test_helpers.AddTestAddrsIncremental(app, ctx, keeper.MaxRemovedValidatorDelegationsPerBlock+1,
		sdk.NewCoins(sdk.NewInt64Coin(AllianceDenom, 1)))
	for _, delegator := range delegators {
		validator, err := app.AllianceKeeper.GetAllianceValidator(ctx, leaving)
		require.NoError(t, err)
		_, err = app.AllianceKeeper.Delegate(ctx, delegator, validator, sdk.NewInt64Coin(AllianceDenom, 1))
		require.NoError(t, err)
	}

	validator, err := app.StakingKeeper.GetValidator(ctx, leaving)
	require.NoError(t, err)
	validator.Status = stakingtypes.Unbonded
	require.NoError(t, app.StakingKeeper.SetValidator(ctx, validator))
	require.NoError(t, app.StakingKeeper.RemoveValidator(ctx, leaving))
	require.True(t, app.AllianceKeeper.IsValidatorRemovalQueued(ctx, leaving))

	require.NoError(t, app.AllianceKeeper.ReleaseRemovedValidators(ctx, keeper.MaxRemovedValidatorDelegationsPerBlock))
	remaining := 0
	for _, delegator := range delegators {
		if _, found := app.AllianceKeeper.GetDelegation(ctx, delegator, leaving, AllianceDenom); found {
			remaining++
		}
	}
	require.Equal(t, 1, remaining)
	require.True(t, app.AllianceKeeper.IsValidatorRemovalQueued(ctx, leaving))

	require.NoError(t, app.AllianceKeeper.ReleaseRemovedValidators(ctx, keeper.MaxRemovedValidatorDelegationsPerBlock))
	for _, delegator := range delegators {
		_, found := app.AllianceKeeper.GetDelegation(ctx, delegator, leaving, AllianceDenom)
		require.False(t, found)
	}
	require.False(t, app.AllianceKeeper.IsValidatorRemovalQueued(ctx, leaving))
}

// An operator can create its validator again while what was delegated to the
// removed one is still being released. The release takes every delegation to
// that address, so a delegation made in between would be undelegated straight
// away and locked for the unbonding time. It is refused until the release is
// done.
func TestDelegatingToAValidatorBeingReleasedIsRefused(t *testing.T) {
	app, ctx, srcAddr, dstAddr, _ := redelegationFromSharedValidator(t)
	addrs := test_helpers.AddTestAddrsIncremental(app, ctx, 5, sdk.NewCoins(sdk.NewInt64Coin(AllianceDenom, 1000)))
	bystander, newcomer := addrs[2], addrs[4]

	validator, err := app.StakingKeeper.GetValidator(ctx, dstAddr)
	require.NoError(t, err)
	validator.Status = stakingtypes.Unbonded
	require.NoError(t, app.StakingKeeper.SetValidator(ctx, validator))
	require.NoError(t, app.StakingKeeper.RemoveValidator(ctx, dstAddr))
	require.True(t, app.AllianceKeeper.IsValidatorRemovalQueued(ctx, dstAddr))
	test_helpers.RegisterNewValidator(t, app, ctx, teststaking.NewValidator(t, dstAddr, test_helpers.CreateTestPubKeys(3)[2]))

	dst, err := app.AllianceKeeper.GetAllianceValidator(ctx, dstAddr)
	require.NoError(t, err)
	_, err = app.AllianceKeeper.Delegate(ctx, newcomer, dst, sdk.NewInt64Coin(AllianceDenom, 500))
	require.ErrorIs(t, err, types.ErrValidatorBeingReleased)
	require.Equal(t, math.NewInt(1000), app.BankKeeper.GetBalance(ctx, newcomer, AllianceDenom).Amount)
	src, err := app.AllianceKeeper.GetAllianceValidator(ctx, srcAddr)
	require.NoError(t, err)
	_, err = app.AllianceKeeper.Redelegate(ctx, bystander, src, dst, sdk.NewInt64Coin(AllianceDenom, 500))
	require.ErrorIs(t, err, types.ErrValidatorBeingReleased)

	require.NoError(t, app.AllianceKeeper.ReleaseRemovedValidators(ctx, keeper.MaxRemovedValidatorDelegationsPerBlock))
	require.False(t, app.AllianceKeeper.IsValidatorRemovalQueued(ctx, dstAddr))
	dst, err = app.AllianceKeeper.GetAllianceValidator(ctx, dstAddr)
	require.NoError(t, err)
	_, err = app.AllianceKeeper.Delegate(ctx, newcomer, dst, sdk.NewInt64Coin(AllianceDenom, 500))
	require.NoError(t, err)
	_, found := app.AllianceKeeper.GetDelegation(ctx, newcomer, dstAddr, AllianceDenom)
	require.True(t, found)
}

// A change of reward weight claims each validator's rewards and records the
// weight they were earned at. A removed validator keeps its record until its
// delegations are released, and the change used to stop at it without an
// error, which left the validators after it with neither.
func TestRewardWeightChangeReachesValidatorsBehindOneBeingReleased(t *testing.T) {
	app, ctx, srcAddr, dstAddr, _ := redelegationFromSharedValidator(t)
	// Validators are visited in order of address. The one that leaves has to
	// come first for the other to be behind it.
	leaving, staying := srcAddr, dstAddr
	if bytes.Compare(leaving, staying) > 0 {
		leaving, staying = staying, leaving
	}
	validator, err := app.StakingKeeper.GetValidator(ctx, leaving)
	require.NoError(t, err)
	validator.Status = stakingtypes.Unbonded
	require.NoError(t, app.StakingKeeper.SetValidator(ctx, validator))
	require.NoError(t, app.StakingKeeper.RemoveValidator(ctx, leaving))
	require.True(t, app.AllianceKeeper.IsValidatorRemovalQueued(ctx, leaving))
	_, hasRecord := app.AllianceKeeper.GetAllianceValidatorInfo(ctx, leaving)
	require.True(t, hasRecord)

	asset, found := app.AllianceKeeper.GetAssetByDenom(ctx, AllianceDenom)
	require.True(t, found)
	asset.RewardWeight = math.LegacyNewDecWithPrec(5, 1)
	require.NoError(t, app.AllianceKeeper.UpdateAllianceAsset(ctx, asset))
	asset, found = app.AllianceKeeper.GetAssetByDenom(ctx, AllianceDenom)
	require.True(t, found)
	require.Equal(t, math.LegacyNewDecWithPrec(5, 1), asset.RewardWeight)

	oldWeights := map[string][]math.LegacyDec{}
	app.AllianceKeeper.IterateAllWeightChangeSnapshot(ctx, func(denom string, valAddr sdk.ValAddress, height uint64, snapshot types.RewardWeightChangeSnapshot) bool {
		require.Equal(t, AllianceDenom, denom)
		require.Equal(t, uint64(ctx.BlockHeight()), height)
		oldWeights[valAddr.String()] = append(oldWeights[valAddr.String()], snapshot.PrevRewardWeight)
		return false
	})
	require.Equal(t, map[string][]math.LegacyDec{
		leaving.String(): {math.LegacyOneDec()},
		staying.String(): {math.LegacyOneDec()},
	}, oldWeights)

	// The release still finishes, and takes the removed validator's record.
	require.NoError(t, app.AllianceKeeper.ReleaseRemovedValidators(ctx, keeper.MaxRemovedValidatorDelegationsPerBlock))
	require.False(t, app.AllianceKeeper.IsValidatorRemovalQueued(ctx, leaving))
	_, hasRecord = app.AllianceKeeper.GetAllianceValidatorInfo(ctx, leaving)
	require.False(t, hasRecord)
}

// A queued validator whose Alliance record is gone cannot have its delegations
// valued or released. ReleaseRemovedValidators clears its queue marker instead
// of panicking every block or starving validators behind it in the queue, while
// leaving the legacy delegations in place and the address closed.
func TestReleaseRemovedValidatorsHandlesMissingRecordWithoutStarvingQueue(t *testing.T) {
	app, ctx := createTestContext(t)
	ctx = ctx.WithBlockTime(time.Unix(1, 0).UTC()).WithBlockHeight(1)
	addrs := test_helpers.AddTestAddrsIncremental(app, ctx, 4, sdk.NewCoins(sdk.NewInt64Coin(AllianceDenom, 1_000)))
	holder := addrs[0]
	recordless, releasable, emptyMarker := sdk.ValAddress(addrs[1]), sdk.ValAddress(addrs[2]), sdk.ValAddress(addrs[3])
	if bytes.Compare(recordless, releasable) > 0 {
		recordless, releasable = releasable, recordless
	}

	pubKeys := test_helpers.CreateTestPubKeys(2)
	test_helpers.RegisterNewValidator(t, app, ctx, teststaking.NewValidator(t, recordless, pubKeys[0]))
	test_helpers.RegisterNewValidator(t, app, ctx, teststaking.NewValidator(t, releasable, pubKeys[1]))
	app.AllianceKeeper.InitGenesis(ctx, &types.GenesisState{
		Params: types.DefaultParams(),
		Assets: []types.AllianceAsset{
			types.NewAllianceAsset(AllianceDenom, math.LegacyOneDec(), math.LegacyZeroDec(), math.LegacyOneDec(), math.LegacyZeroDec(), ctx.BlockTime()),
		},
	})
	for _, valAddr := range []sdk.ValAddress{recordless, releasable} {
		val, err := app.AllianceKeeper.GetAllianceValidator(ctx, valAddr)
		require.NoError(t, err)
		_, err = app.AllianceKeeper.Delegate(ctx, holder, val, sdk.NewInt64Coin(AllianceDenom, 100))
		require.NoError(t, err)
	}

	// Remove recordless the v0.5.1 way, then queue it explicitly as a stale marker.
	removeValidatorTheWayV051Did(t, app, ctx, recordless)
	require.NoError(t, app.AllianceKeeper.QueueRemovedValidator(ctx, recordless))

	// Remove releasable the normal way (keeps AllianceValidatorInfo while queued).
	val, err := app.StakingKeeper.GetValidator(ctx, releasable)
	require.NoError(t, err)
	val.Status = stakingtypes.Unbonded
	require.NoError(t, app.StakingKeeper.SetValidator(ctx, val))
	require.NoError(t, app.StakingKeeper.RemoveValidator(ctx, releasable))

	// Also queue a validator with neither a record nor delegations.
	require.NoError(t, app.AllianceKeeper.QueueRemovedValidator(ctx, emptyMarker))

	// With limit=1, the recordless validator sorts ahead of releasable. Three
	// passes must drain all three markers without starving releasable.
	for range 3 {
		require.NoError(t, app.AllianceKeeper.ReleaseRemovedValidators(ctx, 1))
	}
	require.False(t, app.AllianceKeeper.IsValidatorRemovalQueued(ctx, recordless))
	require.False(t, app.AllianceKeeper.IsValidatorRemovalQueued(ctx, releasable))
	require.False(t, app.AllianceKeeper.IsValidatorRemovalQueued(ctx, emptyMarker))

	// Recordless delegation stays untouched and creates no record.
	_, found := app.AllianceKeeper.GetDelegation(ctx, holder, recordless, AllianceDenom)
	require.True(t, found)
	_, hasInfo := app.AllianceKeeper.GetAllianceValidatorInfo(ctx, recordless)
	require.False(t, hasInfo)

	// Releasable validator was released cleanly.
	_, found = app.AllianceKeeper.GetDelegation(ctx, holder, releasable, AllianceDenom)
	require.False(t, found)
	_, hasInfo = app.AllianceKeeper.GetAllianceValidatorInfo(ctx, releasable)
	require.False(t, hasInfo)
	require.Equal(t, math.NewInt(100), queuedAt(t, app, ctx, holder, releasable))
}
