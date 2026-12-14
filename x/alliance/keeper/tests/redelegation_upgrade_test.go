package tests_test

import (
	"testing"
	"time"

	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/query"
	minttypes "github.com/cosmos/cosmos-sdk/x/mint/types"
	teststaking "github.com/cosmos/cosmos-sdk/x/staking/testutil"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
	"github.com/stretchr/testify/require"

	"github.com/terra-money/core/v2/x/alliance/keeper"
	test_helpers "github.com/terra-money/core/v2/x/alliance/testutil"
	"github.com/terra-money/core/v2/x/alliance/types"
)

func TestRedelegationUpgradeReplay(t *testing.T) {
	app := test_helpers.Setup(t)
	ctx := app.NewContext(false).WithBlockTime(time.Unix(1_750_000_000, 0).UTC()).WithBlockHeight(100)
	const denom = "alliance"
	addrs := test_helpers.AddTestAddrsIncremental(app, ctx, 4, sdk.NewCoins(sdk.NewInt64Coin(denom, 1_000)))
	delAddr := addrs[0]
	srcA, srcB, dst := sdk.ValAddress(addrs[1]), sdk.ValAddress(addrs[2]), sdk.ValAddress(addrs[3])
	pubKeys := test_helpers.CreateTestPubKeys(3)
	asset := types.NewAllianceAsset(denom, math.LegacyOneDec(), math.LegacyZeroDec(), math.LegacyOneDec(), math.LegacyZeroDec(), ctx.BlockTime())
	require.NoError(t, app.AllianceKeeper.SetAsset(ctx, asset))
	for i, addr := range []sdk.ValAddress{srcA, srcB, dst} {
		test_helpers.RegisterNewValidator(t, app, ctx, teststaking.NewValidator(t, addr, pubKeys[i]))
		val, err := app.AllianceKeeper.GetAllianceValidator(ctx, addr)
		require.NoError(t, err)
		_, err = app.AllianceKeeper.Delegate(ctx, delAddr, val, sdk.NewInt64Coin(denom, 100))
		require.NoError(t, err)
	}

	store := app.AllianceKeeper.StoreService().OpenKVStore(ctx)
	legacyCompletion := ctx.BlockTime().Add(time.Hour)
	legacyA := types.Redelegation{
		DelegatorAddress: delAddr.String(), SrcValidatorAddress: srcA.String(), DstValidatorAddress: dst.String(),
		Balance: sdk.NewInt64Coin(denom, 30),
	}
	legacyB := legacyA
	legacyB.SrcValidatorAddress = srcB.String()
	legacyB.Balance = sdk.NewInt64Coin(denom, 40)
	merged := legacyA
	merged.Balance = legacyA.Balance.Add(legacyB.Balance)

	// Seed the v5 snapshot directly. The old primary key omitted the source.
	legacyPrimary := append(types.GetRedelegationsKey(delAddr, denom, dst), sdk.FormatTimeBytes(legacyCompletion)...)
	legacyQueue := types.GetRedelegationQueueKey(legacyCompletion)
	legacyIndexA := types.GetRedelegationIndexKey(srcA, legacyCompletion, denom, dst, delAddr)
	legacyIndexB := types.GetRedelegationIndexKey(srcB, legacyCompletion, denom, dst, delAddr)
	legacyPrimary[0], legacyQueue[0], legacyIndexA[0], legacyIndexB[0] = 0x22, 0x23, 0x31, 0x31
	require.NoError(t, store.Set(legacyPrimary, app.AppCodec().MustMarshal(&merged)))
	require.NoError(t, store.Set(legacyQueue, app.AppCodec().MustMarshal(&types.QueuedRedelegation{Entries: []*types.Redelegation{&legacyA, &legacyB}})))
	require.NoError(t, store.Set(legacyIndexA, []byte{}))
	require.NoError(t, store.Set(legacyIndexB, []byte{}))

	unbondingKey := types.GetUndelegationQueueKey(legacyCompletion, delAddr)
	unbondingIndex := types.GetUnbondingIndexKey(dst, legacyCompletion, denom, delAddr)
	unbonding := &types.QueuedUndelegation{Entries: []*types.Undelegation{{
		DelegatorAddress: delAddr.String(), ValidatorAddress: dst.String(), Balance: sdk.NewInt64Coin(denom, 5),
	}}}
	unbondingValue := app.AppCodec().MustMarshal(unbonding)
	require.NoError(t, store.Set(unbondingKey, unbondingValue))
	require.NoError(t, store.Set(unbondingIndex, []byte{}))
	priorDelegation, found := app.AllianceKeeper.GetDelegation(ctx, delAddr, dst, denom)
	require.True(t, found)
	moduleAddr := app.AccountKeeper.GetModuleAddress(types.ModuleName)
	priorBalance := app.BankKeeper.GetBalance(ctx, moduleAddr, denom)

	bondDenom, err := app.StakingKeeper.BondDenom(ctx)
	require.NoError(t, err)
	adjustment := sdk.NewCoins(sdk.NewInt64Coin(bondDenom, 10))
	require.NoError(t, app.BankKeeper.MintCoins(ctx, minttypes.ModuleName, adjustment))
	require.NoError(t, app.BankKeeper.SendCoinsFromModuleToModule(ctx, minttypes.ModuleName, stakingtypes.NotBondedPoolName, adjustment))
	bondedAddr := app.AccountKeeper.GetModuleAddress(stakingtypes.BondedPoolName)
	notBondedAddr := app.AccountKeeper.GetModuleAddress(stakingtypes.NotBondedPoolName)
	bondedBefore := app.BankKeeper.GetBalance(ctx, bondedAddr, bondDenom)
	notBondedBefore := app.BankKeeper.GetBalance(ctx, notBondedAddr, bondDenom)
	assertPoolsRestored := func() {
		t.Helper()
		require.Equal(t, bondedBefore, app.BankKeeper.GetBalance(ctx, bondedAddr, bondDenom))
		require.Equal(t, notBondedBefore, app.BankKeeper.GetBalance(ctx, notBondedAddr, bondDenom))
	}

	fromVersion := app.GetModuleManager().GetVersionMap()
	fromVersion[types.ModuleName] = 5
	t.Run("failed reconciliation rolls back the redelegation reset", func(t *testing.T) {
		failureCtx, _ := ctx.CacheContext()
		val, err := app.StakingKeeper.GetValidator(failureCtx, dst)
		require.NoError(t, err)
		val.Tokens = val.Tokens.Add(notBondedBefore.Amount).AddRaw(1)
		require.NoError(t, app.StakingKeeper.SetValidator(failureCtx, val))
		_, err = app.GetModuleManager().RunMigrations(failureCtx, app.GetConfigurator(), fromVersion)
		require.ErrorContains(t, err, "reconcile staking pools")
		failureStore := app.AllianceKeeper.StoreService().OpenKVStore(failureCtx)
		for _, key := range [][]byte{legacyPrimary, legacyQueue, legacyIndexA, legacyIndexB} {
			found, err := failureStore.Has(key)
			require.NoError(t, err)
			require.True(t, found, "legacy key %x", key)
		}
	})

	runMigration := func() {
		t.Helper()
		version, err := app.GetModuleManager().RunMigrations(ctx, app.GetConfigurator(), fromVersion)
		require.NoError(t, err)
		require.Equal(t, uint64(7), version[types.ModuleName])
	}
	require.NoError(t, app.BankKeeper.SendCoinsFromModuleToModule(ctx, stakingtypes.BondedPoolName, stakingtypes.NotBondedPoolName, adjustment))
	runMigration()
	assertPoolsRestored()
	for _, key := range [][]byte{legacyPrimary, legacyQueue, legacyIndexA, legacyIndexB} {
		found, err := store.Has(key)
		require.NoError(t, err)
		require.False(t, found, "legacy key %x", key)
	}
	require.True(t, app.AllianceKeeper.HasRedelegation(ctx, delAddr, dst, denom))
	for i, entry := range []types.Redelegation{legacyA, legacyB} {
		src, err := sdk.ValAddressFromBech32(entry.SrcValidatorAddress)
		require.NoError(t, err)
		key := types.GetRedelegationKey(delAddr, denom, src, dst, legacyCompletion)
		b, err := store.Get(key)
		require.NoError(t, err)
		require.NotNil(t, b)
		var migrated types.Redelegation
		require.NoError(t, migrated.Unmarshal(b))
		require.Equal(t, entry.Balance, migrated.Balance)
		require.Equal(t, entry.SrcValidatorAddress, migrated.SrcValidatorAddress)
		expectedUnbonding := math.ZeroInt()
		if i == 0 {
			expectedUnbonding = math.NewInt(5)
		}
		require.Equal(t, sdk.NewCoin(denom, expectedUnbonding), migrated.UnbondingBalance)
		hasIndex, err := store.Has(types.GetRedelegationIndexKey(src, legacyCompletion, denom, dst, delAddr))
		require.NoError(t, err)
		require.True(t, hasIndex)
	}
	queue, err := store.Get(types.GetRedelegationQueueKey(legacyCompletion))
	require.NoError(t, err)
	require.NotNil(t, queue)
	afterMigration, found := app.AllianceKeeper.GetDelegation(ctx, delAddr, dst, denom)
	require.True(t, found)
	require.Equal(t, priorDelegation, afterMigration)
	require.Equal(t, priorBalance, app.BankKeeper.GetBalance(ctx, moduleAddr, denom))
	unbondingAfter, err := store.Get(unbondingKey)
	require.NoError(t, err)
	var migratedUnbonding types.QueuedUndelegation
	app.AppCodec().MustUnmarshal(unbondingAfter, &migratedUnbonding)
	require.Len(t, migratedUnbonding.Entries, 1)
	require.Equal(t, sdk.NewInt64Coin(denom, 5), migratedUnbonding.Entries[0].Balance)
	require.Len(t, migratedUnbonding.Entries[0].RedelegationLiabilities, 1)
	require.Equal(t, srcA.String(), migratedUnbonding.Entries[0].RedelegationLiabilities[0].SourceValidatorAddress)
	unbondingIndexFound, err := store.Has(unbondingIndex)
	require.NoError(t, err)
	require.True(t, unbondingIndexFound)

	// The migrated source index keeps destination stake exposed to a slash
	// whose evidence arrives after the software upgrade.
	destinationBeforeSlash, found := app.AllianceKeeper.GetDelegation(ctx, delAddr, dst, denom)
	require.True(t, found)
	require.NoError(t, app.AllianceKeeper.SlashValidator(ctx, srcA, math.LegacyNewDecWithPrec(5, 1)))
	destinationAfterSlash, found := app.AllianceKeeper.GetDelegation(ctx, delAddr, dst, denom)
	require.True(t, found)
	require.True(t, destinationAfterSlash.Shares.LT(destinationBeforeSlash.Shares))
	require.Equal(t, 2, app.AllianceKeeper.CompleteRedelegations(ctx.WithBlockTime(legacyCompletion.Add(time.Second))))
	require.False(t, app.AllianceKeeper.HasRedelegation(ctx, delAddr, dst, denom))

	redelegate := func(src sdk.ValAddress, amount int64) time.Time {
		t.Helper()
		srcVal, err := app.AllianceKeeper.GetAllianceValidator(ctx, src)
		require.NoError(t, err)
		dstVal, err := app.AllianceKeeper.GetAllianceValidator(ctx, dst)
		require.NoError(t, err)
		completion, err := app.AllianceKeeper.Redelegate(ctx, delAddr, srcVal, dstVal, sdk.NewInt64Coin(denom, amount))
		require.NoError(t, err)
		return *completion
	}
	completion := redelegate(srcA, 30)
	require.Equal(t, completion, redelegate(srcB, 50))
	require.Equal(t, completion, redelegate(srcA, 10))
	require.NoError(t, app.BankKeeper.SendCoinsFromModuleToModule(ctx, stakingtypes.NotBondedPoolName, stakingtypes.BondedPoolName, adjustment))
	runMigration()
	assertPoolsRestored()
	runMigration()
	assertPoolsRestored()
	require.True(t, app.AllianceKeeper.HasRedelegation(ctx, delAddr, dst, denom))

	queryServer := keeper.NewQueryServerImpl(app.AllianceKeeper)
	request := &types.QueryAllianceRedelegationsRequest{
		Denom: denom, DelegatorAddr: delAddr.String(), Pagination: &query.PageRequest{Limit: 1},
	}
	first, err := queryServer.AllianceRedelegations(ctx, request)
	require.NoError(t, err)
	require.Len(t, first.Redelegations, 1)
	require.NotEmpty(t, first.Pagination.NextKey)
	request.Pagination.Key = first.Pagination.NextKey
	second, err := queryServer.AllianceRedelegations(ctx, request)
	require.NoError(t, err)
	require.Len(t, second.Redelegations, 1)
	require.Empty(t, second.Pagination.NextKey)
	balances := map[string]sdk.Coin{
		srcA.String(): sdk.NewInt64Coin(denom, 40),
		srcB.String(): sdk.NewInt64Coin(denom, 50),
	}
	for _, record := range []types.RedelegationEntry{first.Redelegations[0], second.Redelegations[0]} {
		require.Equal(t, completion, record.CompletionTime)
		require.Equal(t, balances[record.SrcValidatorAddress], record.Balance)
	}
	require.ElementsMatch(t, []string{srcA.String(), srcB.String()},
		[]string{first.Redelegations[0].SrcValidatorAddress, second.Redelegations[0].SrcValidatorAddress})

	delegationBeforeSlash, found := app.AllianceKeeper.GetDelegation(ctx, delAddr, dst, denom)
	require.True(t, found)
	dstBeforeSlash, err := app.AllianceKeeper.GetAllianceValidator(ctx, dst)
	require.NoError(t, err)
	srcABeforeSlash, err := app.AllianceKeeper.GetAllianceValidator(ctx, srcA)
	require.NoError(t, err)
	assetAtSlash, found := app.AllianceKeeper.GetAssetByDenom(ctx, denom)
	require.True(t, found)
	require.NoError(t, app.AllianceKeeper.SlashValidator(ctx, srcA, math.LegacyNewDecWithPrec(5, 1)))
	// The destination loses shares for half of source A's 40 tokens at the
	// exchange rate that follows the slash of source A's own shares.
	assetAtSlash.TotalValidatorShares = assetAtSlash.TotalValidatorShares.Sub(srcABeforeSlash.ValidatorSharesWithDenom(denom).QuoInt64(2))
	sharesToSlash := types.GetDelegationSharesFromTokens(dstBeforeSlash, assetAtSlash, math.NewInt(20))
	delegationAfterSlash, found := app.AllianceKeeper.GetDelegation(ctx, delAddr, dst, denom)
	require.True(t, found)
	require.Equal(t, delegationBeforeSlash.Shares.Sub(sharesToSlash), delegationAfterSlash.Shares)
	require.Equal(t, 3, app.AllianceKeeper.CompleteRedelegations(ctx.WithBlockTime(completion.Add(time.Second))))
	require.False(t, app.AllianceKeeper.HasRedelegation(ctx, delAddr, dst, denom))
	for _, src := range []sdk.ValAddress{srcA, srcB} {
		indexExists, err := store.Has(types.GetRedelegationIndexKey(src, completion, denom, dst, delAddr))
		require.NoError(t, err)
		require.False(t, indexExists)
	}
}

// A pending redelegation to a validator that was slashed during the unbonding
// window is valid state. The v7 coverage check must not refuse it.
func TestV7MigrationAllowsSlashedDestination(t *testing.T) {
	app, ctx, _, dstAddr, _ := redelegationFromSharedValidator(t)
	require.NoError(t, app.StakingKeeper.Hooks().BeforeValidatorSlashed(ctx, dstAddr, math.LegacyNewDecWithPrec(1, 1)))
	require.NoError(t, app.AllianceKeeper.MigrateV7State(ctx))
}

// Alliance up to v0.5.1, which is what an upgrading chain ran, slashes a
// redelegation by taking delegator shares at the destination and leaves the
// recorded balance alone. The record then says more than the destination
// holds. The migration refused that state, which stopped the upgrade after any
// slash of a validator someone had redelegated away from. It lowers the record
// instead.
func TestV7MigrationLowersRedelegationSlashedBeforeTheUpgrade(t *testing.T) {
	app, ctx, srcAddr, dstAddr, mover := redelegationFromSharedValidator(t)
	// With a second delegator at the destination, the shares the old slash
	// takes are worth something to someone else.
	addrs := test_helpers.AddTestAddrsIncremental(app, ctx, 5, sdk.NewCoins(sdk.NewInt64Coin(AllianceDenom, 1000)))
	dst, err := app.AllianceKeeper.GetAllianceValidator(ctx, dstAddr)
	require.NoError(t, err)
	_, err = app.AllianceKeeper.Delegate(ctx, addrs[4], dst, sdk.NewInt64Coin(AllianceDenom, 1000))
	require.NoError(t, err)

	// The source validator loses a tenth, the way v0.5.1 took it.
	fraction := math.LegacyNewDecWithPrec(1, 1)
	srcInfo, found := app.AllianceKeeper.GetAllianceValidatorInfo(ctx, srcAddr)
	require.True(t, found)
	asset, found := app.AllianceKeeper.GetAssetByDenom(ctx, AllianceDenom)
	require.True(t, found)
	for i, share := range srcInfo.ValidatorShares {
		cut := share.Amount.Mul(fraction)
		srcInfo.ValidatorShares[i].Amount = share.Amount.Sub(cut)
		asset.TotalValidatorShares = asset.TotalValidatorShares.Sub(cut)
	}
	require.NoError(t, app.AllianceKeeper.SetValidatorInfo(ctx, srcAddr, srcInfo))
	require.NoError(t, app.AllianceKeeper.SetAsset(ctx, asset))
	dst, err = app.AllianceKeeper.GetAllianceValidator(ctx, dstAddr)
	require.NoError(t, err)
	delegation, found := app.AllianceKeeper.GetDelegation(ctx, mover, dstAddr, AllianceDenom)
	require.True(t, found)
	sharesToSlash, err := app.AllianceKeeper.ValidateDelegatedAmount(delegation, sdk.NewInt64Coin(AllianceDenom, 10), dst, asset)
	require.NoError(t, err)
	dstInfo := *dst.AllianceValidatorInfo
	dstInfo.TotalDelegatorShares = sdk.DecCoins(dstInfo.TotalDelegatorShares).Sub(sdk.NewDecCoins(sdk.NewDecCoinFromDec(AllianceDenom, sharesToSlash)))
	require.NoError(t, app.AllianceKeeper.SetValidatorInfo(ctx, dstAddr, dstInfo))
	delegation.Shares = delegation.Shares.Sub(sharesToSlash)
	require.NoError(t, app.AllianceKeeper.SetDelegation(ctx, mover, dstAddr, AllianceDenom, delegation))

	redelegationBalance := func() (balance sdk.Coin) {
		app.AllianceKeeper.IterateRedelegations(ctx, func(redelegation types.Redelegation, _ time.Time) bool {
			balance = redelegation.Balance
			return true
		})
		return balance
	}
	dst, err = app.AllianceKeeper.GetAllianceValidator(ctx, dstAddr)
	require.NoError(t, err)
	require.Equal(t, sdk.NewInt64Coin(AllianceDenom, 95), types.GetDelegationTokens(delegation, dst, asset))
	require.Equal(t, sdk.NewInt64Coin(AllianceDenom, 100), redelegationBalance())

	require.NoError(t, app.AllianceKeeper.MigrateV7State(ctx))
	require.Equal(t, sdk.NewInt64Coin(AllianceDenom, 95), redelegationBalance())
}

// Destination coverage cannot identify which source produced a historic
// shortfall. Dividing the shortfall across two sources would silently lower
// the unslashed source's future liability, while failing the upgrade would
// halt the chain on a state a validator operator can arrange. The migration
// leaves the records as they are and logs the discrepancy.
func TestV7MigrationLeavesAmbiguousCoverageAcrossSources(t *testing.T) {
	app := test_helpers.Setup(t)
	ctx := app.NewContext(false).WithBlockTime(time.Unix(1_750_000_000, 0).UTC()).WithBlockHeight(100)
	addrs := test_helpers.AddTestAddrsIncremental(app, ctx, 5, sdk.NewCoins(sdk.NewInt64Coin(AllianceDenom, 1_000)))
	mover := addrs[0]
	srcA, srcB, dstAddr := sdk.ValAddress(addrs[1]), sdk.ValAddress(addrs[2]), sdk.ValAddress(addrs[3])
	bystander := addrs[4]
	asset := types.NewAllianceAsset(AllianceDenom, math.LegacyOneDec(), math.LegacyZeroDec(), math.LegacyOneDec(), math.LegacyZeroDec(), ctx.BlockTime())
	require.NoError(t, app.AllianceKeeper.SetAsset(ctx, asset))
	pubKeys := test_helpers.CreateTestPubKeys(3)
	for i, valAddr := range []sdk.ValAddress{srcA, srcB, dstAddr} {
		test_helpers.RegisterNewValidator(t, app, ctx, teststaking.NewValidator(t, valAddr, pubKeys[i]))
	}
	dst, err := app.AllianceKeeper.GetAllianceValidator(ctx, dstAddr)
	require.NoError(t, err)
	_, err = app.AllianceKeeper.Delegate(ctx, bystander, dst, sdk.NewInt64Coin(AllianceDenom, 1_000))
	require.NoError(t, err)
	for i, srcAddr := range []sdk.ValAddress{srcA, srcB} {
		if i == 1 {
			ctx = ctx.WithBlockTime(ctx.BlockTime().Add(time.Minute))
		}
		src, err := app.AllianceKeeper.GetAllianceValidator(ctx, srcAddr)
		require.NoError(t, err)
		_, err = app.AllianceKeeper.Delegate(ctx, mover, src, sdk.NewInt64Coin(AllianceDenom, 100))
		require.NoError(t, err)
		dst, err := app.AllianceKeeper.GetAllianceValidator(ctx, dstAddr)
		require.NoError(t, err)
		_, err = app.AllianceKeeper.Redelegate(ctx, mover, src, dst, sdk.NewInt64Coin(AllianceDenom, 100))
		require.NoError(t, err)
	}

	// Reproduce a v0.5.1 slash of source A: source and destination shares are
	// reduced, but both source records still say 100.
	asset, found := app.AllianceKeeper.GetAssetByDenom(ctx, AllianceDenom)
	require.True(t, found)
	fraction := math.LegacyNewDecWithPrec(1, 1)
	srcInfo, found := app.AllianceKeeper.GetAllianceValidatorInfo(ctx, srcA)
	require.True(t, found)
	for i, share := range srcInfo.ValidatorShares {
		cut := share.Amount.Mul(fraction)
		srcInfo.ValidatorShares[i].Amount = share.Amount.Sub(cut)
		asset.TotalValidatorShares = asset.TotalValidatorShares.Sub(cut)
	}
	require.NoError(t, app.AllianceKeeper.SetValidatorInfo(ctx, srcA, srcInfo))
	require.NoError(t, app.AllianceKeeper.SetAsset(ctx, asset))
	dst, err = app.AllianceKeeper.GetAllianceValidator(ctx, dstAddr)
	require.NoError(t, err)
	delegation, found := app.AllianceKeeper.GetDelegation(ctx, mover, dstAddr, AllianceDenom)
	require.True(t, found)
	sharesToSlash, err := app.AllianceKeeper.ValidateDelegatedAmount(delegation, sdk.NewInt64Coin(AllianceDenom, 10), dst, asset)
	require.NoError(t, err)
	dstInfo := *dst.AllianceValidatorInfo
	dstInfo.TotalDelegatorShares = sdk.DecCoins(dstInfo.TotalDelegatorShares).Sub(
		sdk.NewDecCoins(sdk.NewDecCoinFromDec(AllianceDenom, sharesToSlash)),
	)
	require.NoError(t, app.AllianceKeeper.SetValidatorInfo(ctx, dstAddr, dstInfo))
	delegation.Shares = delegation.Shares.Sub(sharesToSlash)
	require.NoError(t, app.AllianceKeeper.SetDelegation(ctx, mover, dstAddr, AllianceDenom, delegation))

	require.NoError(t, app.AllianceKeeper.MigrateV7State(ctx))
	balances := func() map[string]math.Int {
		got := map[string]math.Int{}
		app.AllianceKeeper.IterateRedelegations(ctx, func(redelegation types.Redelegation, _ time.Time) bool {
			got[redelegation.SrcValidatorAddress] = redelegation.Balance.Amount
			return false
		})
		return got
	}
	got := balances()
	require.Equal(t, math.NewInt(100), got[srcA.String()])
	require.Equal(t, math.NewInt(100), got[srcB.String()])

	// A subsequent slash of either source still succeeds against the destination.
	require.NoError(t, app.AllianceKeeper.StakingHooks().BeforeValidatorSlashed(ctx, srcA, math.LegacyNewDecWithPrec(1, 1)))
	got = balances()
	require.Equal(t, math.NewInt(90), got[srcA.String()])
	require.Equal(t, math.NewInt(100), got[srcB.String()])
}

// removeValidatorTheWayV051Did reproduces Alliance v0.5.1's AfterValidatorRemoved:
// x/staking removes the validator, Alliance deletes its validator record and
// leaves delegations to that validator behind without queueing a release.
func removeValidatorTheWayV051Did(t *testing.T, app *test_helpers.App, ctx sdk.Context, valAddr sdk.ValAddress) {
	t.Helper()
	validator, err := app.StakingKeeper.GetValidator(ctx, valAddr)
	require.NoError(t, err)
	validator.Status = stakingtypes.Unbonded
	require.NoError(t, app.StakingKeeper.SetValidator(ctx, validator))
	require.NoError(t, app.StakingKeeper.RemoveValidator(ctx, valAddr))
	store := app.AllianceKeeper.StoreService().OpenKVStore(ctx)
	require.NoError(t, store.Delete(types.GetRemovedValidatorQueueKey(valAddr)))
	require.NoError(t, app.AllianceKeeper.DeleteValidatorInfo(ctx, valAddr))
}

// When the destination validator's Alliance record is gone (removed before v7),
// nothing at the destination can be valued or slashed. Even with multiple
// sources, every record in the group has zero coverage at the destination and
// is lowered to its unbonding balance so a later source slash does not divide
// by zero on an empty destination pool.
func TestV7MigrationLowersMultiSourceGroupWhenDestinationRecordIsGone(t *testing.T) {
	setup := func(t *testing.T) (*test_helpers.App, sdk.Context, sdk.AccAddress, sdk.ValAddress, sdk.ValAddress, sdk.ValAddress) {
		t.Helper()
		app := test_helpers.Setup(t)
		ctx := app.NewContext(false).WithBlockTime(time.Unix(1_750_000_000, 0).UTC()).WithBlockHeight(100)
		addrs := test_helpers.AddTestAddrsIncremental(app, ctx, 4, sdk.NewCoins(sdk.NewInt64Coin(AllianceDenom, 1_000)))
		mover := addrs[0]
		srcA, srcB, dstAddr := sdk.ValAddress(addrs[1]), sdk.ValAddress(addrs[2]), sdk.ValAddress(addrs[3])
		asset := types.NewAllianceAsset(AllianceDenom, math.LegacyOneDec(), math.LegacyZeroDec(), math.LegacyOneDec(), math.LegacyZeroDec(), ctx.BlockTime())
		require.NoError(t, app.AllianceKeeper.SetAsset(ctx, asset))
		pubKeys := test_helpers.CreateTestPubKeys(3)
		for i, valAddr := range []sdk.ValAddress{srcA, srcB, dstAddr} {
			test_helpers.RegisterNewValidator(t, app, ctx, teststaking.NewValidator(t, valAddr, pubKeys[i]))
		}
		for i, srcAddr := range []sdk.ValAddress{srcA, srcB} {
			if i == 1 {
				ctx = ctx.WithBlockTime(ctx.BlockTime().Add(time.Minute))
			}
			src, err := app.AllianceKeeper.GetAllianceValidator(ctx, srcAddr)
			require.NoError(t, err)
			_, err = app.AllianceKeeper.Delegate(ctx, mover, src, sdk.NewInt64Coin(AllianceDenom, 100))
			require.NoError(t, err)
			dst, err := app.AllianceKeeper.GetAllianceValidator(ctx, dstAddr)
			require.NoError(t, err)
			_, err = app.AllianceKeeper.Redelegate(ctx, mover, src, dst, sdk.NewInt64Coin(AllianceDenom, 100))
			require.NoError(t, err)
		}
		return app, ctx, mover, srcA, srcB, dstAddr
	}

	t.Run("no unbonding", func(t *testing.T) {
		app, ctx, _, srcA, srcB, dstAddr := setup(t)
		removeValidatorTheWayV051Did(t, app, ctx, dstAddr)

		require.NoError(t, app.AllianceKeeper.MigrateV7State(ctx))
		balances := map[string]math.Int{}
		app.AllianceKeeper.IterateRedelegations(ctx, func(redelegation types.Redelegation, _ time.Time) bool {
			balances[redelegation.SrcValidatorAddress] = redelegation.Balance.Amount
			return false
		})
		require.Equal(t, math.ZeroInt(), balances[srcA.String()])
		require.Equal(t, math.ZeroInt(), balances[srcB.String()])

		require.NoError(t, app.AllianceKeeper.StakingHooks().BeforeValidatorSlashed(ctx, srcA, math.LegacyNewDecWithPrec(1, 1)))
	})

	t.Run("partial unbonding preserved", func(t *testing.T) {
		app, ctx, mover, srcA, srcB, dstAddr := setup(t)
		dst, err := app.AllianceKeeper.GetAllianceValidator(ctx, dstAddr)
		require.NoError(t, err)
		completion, err := app.AllianceKeeper.Undelegate(ctx, mover, dst, sdk.NewInt64Coin(AllianceDenom, 60))
		require.NoError(t, err)
		removeValidatorTheWayV051Did(t, app, ctx, dstAddr)

		// Strip v7 liabilities/index to simulate pre-upgrade state.
		store := app.AllianceKeeper.StoreService().OpenKVStore(ctx)
		require.NoError(t, store.Delete(types.GetUndelegationLiabilityIndexKey(mover, AllianceDenom, dstAddr, *completion)))
		queueKey := types.GetUndelegationQueueKey(*completion, mover)
		b, err := store.Get(queueKey)
		require.NoError(t, err)
		var queue types.QueuedUndelegation
		app.AppCodec().MustUnmarshal(b, &queue)
		queue.Entries[0].RedelegationLiabilities = nil
		require.NoError(t, store.Set(queueKey, app.AppCodec().MustMarshal(&queue)))

		require.NoError(t, app.AllianceKeeper.MigrateV7State(ctx))
		balances := map[string]math.Int{}
		unbonding := map[string]math.Int{}
		app.AllianceKeeper.IterateRedelegations(ctx, func(redelegation types.Redelegation, _ time.Time) bool {
			balances[redelegation.SrcValidatorAddress] = redelegation.Balance.Amount
			unbonding[redelegation.SrcValidatorAddress] = redelegation.UnbondingBalance.Amount
			return false
		})
		require.Equal(t, math.NewInt(60), balances[srcA.String()])
		require.Equal(t, math.NewInt(60), unbonding[srcA.String()])
		require.Equal(t, math.ZeroInt(), balances[srcB.String()])

		require.NoError(t, app.AllianceKeeper.StakingHooks().BeforeValidatorSlashed(ctx, srcA, math.LegacyNewDecWithPrec(1, 1)))
		require.Equal(t, math.NewInt(54), queuedAt(t, app, ctx, mover, dstAddr))
	})
}

// A redelegation the destination still holds in full is left as it is.
func TestV7MigrationKeepsCoveredRedelegation(t *testing.T) {
	app, ctx, _, _, _ := redelegationFromSharedValidator(t)
	require.NoError(t, app.AllianceKeeper.MigrateV7State(ctx))
	app.AllianceKeeper.IterateRedelegations(ctx, func(redelegation types.Redelegation, _ time.Time) bool {
		require.Equal(t, sdk.NewInt64Coin(AllianceDenom, 100), redelegation.Balance)
		return false
	})
}

// The migration attributes queued undelegations to the redelegations they
// came from and lists them where a slash of the source looks for them.
func TestV7MigrationIndexesUndelegationsWithLiabilities(t *testing.T) {
	app, ctx, srcAddr, dstAddr, mover := redelegationFromSharedValidator(t)
	dst, err := app.AllianceKeeper.GetAllianceValidator(ctx, dstAddr)
	require.NoError(t, err)
	_, err = app.AllianceKeeper.Undelegate(ctx, mover, dst, sdk.NewInt64Coin(AllianceDenom, 95))
	require.NoError(t, err)

	// State from before the upgrade has neither the liabilities nor the list.
	store := app.AllianceKeeper.StoreService().OpenKVStore(ctx)
	unbondingTime, err := app.StakingKeeper.UnbondingTime(ctx)
	require.NoError(t, err)
	completion := ctx.BlockTime().Add(unbondingTime)
	indexKey := types.GetUndelegationLiabilityIndexKey(mover, AllianceDenom, dstAddr, completion)
	indexed, err := store.Has(indexKey)
	require.NoError(t, err)
	require.True(t, indexed)
	require.NoError(t, store.Delete(indexKey))
	queueKey := types.GetUndelegationQueueKey(completion, mover)
	b, err := store.Get(queueKey)
	require.NoError(t, err)
	var queue types.QueuedUndelegation
	app.AppCodec().MustUnmarshal(b, &queue)
	require.Len(t, queue.Entries, 1)
	queue.Entries[0].RedelegationLiabilities = nil
	require.NoError(t, store.Set(queueKey, app.AppCodec().MustMarshal(&queue)))

	require.NoError(t, app.AllianceKeeper.MigrateV7State(ctx))
	indexed, err = store.Has(indexKey)
	require.NoError(t, err)
	require.True(t, indexed)
	require.NoError(t, app.AllianceKeeper.SlashValidator(ctx, srcAddr, math.LegacyNewDecWithPrec(1, 1)))
	require.Equal(t, math.NewInt(85), queuedAt(t, app, ctx, mover, dstAddr))
}

// Validators removed from x/staking before v7 need a defined outcome:
// - If the Alliance validator record is gone (v0.5.1 AfterValidatorRemoved),
//   the delegations cannot be valued or released, so they stay in place
//   without sticking in the release queue, and the address stays closed to
//   Alliance operations (while staking slashes still pass through).
// - If the Alliance validator record is still present without a queue marker,
//   the migration queues it so ReleaseRemovedValidators releases it normally.
func TestV7MigrationHandlesValidatorsRemovedBeforeTheUpgrade(t *testing.T) {
	setup := func(t *testing.T) (*test_helpers.App, sdk.Context, sdk.AccAddress, sdk.AccAddress, sdk.ValAddress, sdk.ValAddress) {
		t.Helper()
		app := test_helpers.Setup(t)
		ctx := app.NewContext(false).WithBlockTime(time.Unix(1_750_000_000, 0).UTC()).WithBlockHeight(100)
		addrs := test_helpers.AddTestAddrsIncremental(app, ctx, 4, sdk.NewCoins(sdk.NewInt64Coin(AllianceDenom, 1_000)))
		holder, newcomer := addrs[0], addrs[1]
		leaving, other := sdk.ValAddress(addrs[2]), sdk.ValAddress(addrs[3])
		asset := types.NewAllianceAsset(AllianceDenom, math.LegacyOneDec(), math.LegacyZeroDec(), math.LegacyOneDec(), math.LegacyZeroDec(), ctx.BlockTime())
		require.NoError(t, app.AllianceKeeper.SetAsset(ctx, asset))
		pubKeys := test_helpers.CreateTestPubKeys(2)
		test_helpers.RegisterNewValidator(t, app, ctx, teststaking.NewValidator(t, leaving, pubKeys[0]))
		test_helpers.RegisterNewValidator(t, app, ctx, teststaking.NewValidator(t, other, pubKeys[1]))
		for _, valAddr := range []sdk.ValAddress{leaving, other} {
			val, err := app.AllianceKeeper.GetAllianceValidator(ctx, valAddr)
			require.NoError(t, err)
			_, err = app.AllianceKeeper.Delegate(ctx, holder, val, sdk.NewInt64Coin(AllianceDenom, 100))
			require.NoError(t, err)
		}
		return app, ctx, holder, newcomer, leaving, other
	}

	t.Run("record deleted by v0.5.1", func(t *testing.T) {
		app, ctx, holder, newcomer, legacyVal, otherVal := setup(t)
		removeValidatorTheWayV051Did(t, app, ctx, legacyVal)
		// Strip the v7 validator-first index to simulate pre-upgrade state.
		store := app.AllianceKeeper.StoreService().OpenKVStore(ctx)
		require.NoError(t, store.Delete(types.GetDelegationByValidatorIndexKey(legacyVal, holder, AllianceDenom)))

		require.NoError(t, app.AllianceKeeper.MigrateV7State(ctx))
		require.False(t, app.AllianceKeeper.IsValidatorRemovalQueued(ctx, legacyVal))
		_, found := app.AllianceKeeper.GetDelegation(ctx, holder, legacyVal, AllianceDenom)
		require.True(t, found)
		_, hasInfo := app.AllianceKeeper.GetAllianceValidatorInfo(ctx, legacyVal)
		require.False(t, hasInfo)

		require.NoError(t, app.AllianceKeeper.ReleaseRemovedValidators(ctx, keeper.MaxRemovedValidatorDelegationsPerBlock))
		_, found = app.AllianceKeeper.GetDelegation(ctx, holder, legacyVal, AllianceDenom)
		require.True(t, found)
		_, hasInfo = app.AllianceKeeper.GetAllianceValidatorInfo(ctx, legacyVal)
		require.False(t, hasInfo)

		// Recreate the validator at the same operator address.
		test_helpers.RegisterNewValidator(t, app, ctx, teststaking.NewValidator(t, legacyVal, test_helpers.CreateTestPubKeys(3)[2]))
		msgServer := keeper.MsgServer{Keeper: app.AllianceKeeper}

		_, err := msgServer.Delegate(ctx, &types.MsgDelegate{
			DelegatorAddress: newcomer.String(),
			ValidatorAddress: legacyVal.String(),
			Amount:           sdk.NewInt64Coin(AllianceDenom, 50),
		})
		require.ErrorIs(t, err, types.ErrValidatorRecordMissing)

		_, err = msgServer.Undelegate(ctx, &types.MsgUndelegate{
			DelegatorAddress: holder.String(),
			ValidatorAddress: legacyVal.String(),
			Amount:           sdk.NewInt64Coin(AllianceDenom, 50),
		})
		require.ErrorIs(t, err, types.ErrValidatorRecordMissing)

		_, err = msgServer.ClaimDelegationRewards(ctx, &types.MsgClaimDelegationRewards{
			DelegatorAddress: holder.String(),
			ValidatorAddress: legacyVal.String(),
			Denom:            AllianceDenom,
		})
		require.ErrorIs(t, err, types.ErrValidatorRecordMissing)

		_, err = msgServer.Redelegate(ctx, &types.MsgRedelegate{
			DelegatorAddress:    holder.String(),
			ValidatorSrcAddress: legacyVal.String(),
			ValidatorDstAddress: otherVal.String(),
			Amount:              sdk.NewInt64Coin(AllianceDenom, 50),
		})
		require.ErrorIs(t, err, types.ErrValidatorRecordMissing)

		_, err = msgServer.Redelegate(ctx, &types.MsgRedelegate{
			DelegatorAddress:    holder.String(),
			ValidatorSrcAddress: otherVal.String(),
			ValidatorDstAddress: legacyVal.String(),
			Amount:              sdk.NewInt64Coin(AllianceDenom, 50),
		})
		require.ErrorIs(t, err, types.ErrValidatorRecordMissing)

		_, hasInfo = app.AllianceKeeper.GetAllianceValidatorInfo(ctx, legacyVal)
		require.False(t, hasInfo)

		// A staking slash on the recreated validator must still succeed so
		// later staking hooks run, and must not fabricate an empty record.
		require.NoError(t, app.AllianceKeeper.StakingHooks().BeforeValidatorSlashed(ctx, legacyVal, math.LegacyNewDecWithPrec(1, 1)))
		_, hasInfo = app.AllianceKeeper.GetAllianceValidatorInfo(ctx, legacyVal)
		require.False(t, hasInfo)

		// Removing the recreated validator queues it via the staking hook; the
		// release clears the marker without failing or deleting the legacy shares.
		val, err := app.StakingKeeper.GetValidator(ctx, legacyVal)
		require.NoError(t, err)
		val.Status = stakingtypes.Unbonded
		require.NoError(t, app.StakingKeeper.SetValidator(ctx, val))
		require.NoError(t, app.StakingKeeper.RemoveValidator(ctx, legacyVal))
		require.True(t, app.AllianceKeeper.IsValidatorRemovalQueued(ctx, legacyVal))

		require.NoError(t, app.AllianceKeeper.ReleaseRemovedValidators(ctx, keeper.MaxRemovedValidatorDelegationsPerBlock))
		require.False(t, app.AllianceKeeper.IsValidatorRemovalQueued(ctx, legacyVal))
		_, found = app.AllianceKeeper.GetDelegation(ctx, holder, legacyVal, AllianceDenom)
		require.True(t, found)
		_, hasInfo = app.AllianceKeeper.GetAllianceValidatorInfo(ctx, legacyVal)
		require.False(t, hasInfo)
	})

	t.Run("record deleted by v0.5.1 and recreated before upgrade", func(t *testing.T) {
		app, ctx, holder, newcomer, legacyVal, _ := setup(t)
		removeValidatorTheWayV051Did(t, app, ctx, legacyVal)
		store := app.AllianceKeeper.StoreService().OpenKVStore(ctx)
		require.NoError(t, store.Delete(types.GetDelegationByValidatorIndexKey(legacyVal, holder, AllianceDenom)))
		test_helpers.RegisterNewValidator(t, app, ctx, teststaking.NewValidator(t, legacyVal, test_helpers.CreateTestPubKeys(3)[2]))

		require.NoError(t, app.AllianceKeeper.MigrateV7State(ctx))
		msgServer := keeper.MsgServer{Keeper: app.AllianceKeeper}
		_, err := msgServer.Delegate(ctx, &types.MsgDelegate{
			DelegatorAddress: newcomer.String(),
			ValidatorAddress: legacyVal.String(),
			Amount:           sdk.NewInt64Coin(AllianceDenom, 50),
		})
		require.ErrorIs(t, err, types.ErrValidatorRecordMissing)
		_, hasInfo := app.AllianceKeeper.GetAllianceValidatorInfo(ctx, legacyVal)
		require.False(t, hasInfo)
	})

	t.Run("record still present without queue marker", func(t *testing.T) {
		app, ctx, holder, _, leavingVal, _ := setup(t)
		val, err := app.StakingKeeper.GetValidator(ctx, leavingVal)
		require.NoError(t, err)
		val.Status = stakingtypes.Unbonded
		require.NoError(t, app.StakingKeeper.SetValidator(ctx, val))
		require.NoError(t, app.StakingKeeper.RemoveValidator(ctx, leavingVal))
		store := app.AllianceKeeper.StoreService().OpenKVStore(ctx)
		require.NoError(t, store.Delete(types.GetRemovedValidatorQueueKey(leavingVal)))
		require.NoError(t, store.Delete(types.GetDelegationByValidatorIndexKey(leavingVal, holder, AllianceDenom)))

		require.NoError(t, app.AllianceKeeper.MigrateV7State(ctx))
		require.True(t, app.AllianceKeeper.IsValidatorRemovalQueued(ctx, leavingVal))

		require.NoError(t, app.AllianceKeeper.ReleaseRemovedValidators(ctx, keeper.MaxRemovedValidatorDelegationsPerBlock))
		require.False(t, app.AllianceKeeper.IsValidatorRemovalQueued(ctx, leavingVal))
		_, found := app.AllianceKeeper.GetDelegation(ctx, holder, leavingVal, AllianceDenom)
		require.False(t, found)
		_, hasInfo := app.AllianceKeeper.GetAllianceValidatorInfo(ctx, leavingVal)
		require.False(t, hasInfo)
		require.Equal(t, math.NewInt(100), queuedAt(t, app, ctx, holder, leavingVal))
	})
}
