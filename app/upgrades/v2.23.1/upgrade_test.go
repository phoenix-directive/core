package v2_23_1_test

import (
	"bytes"
	"testing"
	"time"

	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	upgradetypes "github.com/cosmos/cosmos-sdk/x/upgrade/types"
	"github.com/stretchr/testify/require"

	v2_23_1 "github.com/terra-money/core/v2/app/upgrades/v2.23.1"
	"github.com/terra-money/core/v2/x/alliance/testutil"
	alliancetypes "github.com/terra-money/core/v2/x/alliance/types"
)

// A chain that ran the prototype has Alliance at consensus version 6 already,
// with its pending redelegations under the retired key prefixes. The upgrade
// must preserve their slash exposure and transitive lock under the new keys.
func TestUpgradeMigratesRedelegationsUnderRetiredKeys(t *testing.T) {
	app := testutil.Setup(t)
	ctx := app.NewContext(false).WithBlockTime(time.Unix(1_750_000_000, 0).UTC())
	store := app.AllianceKeeper.StoreService().OpenKVStore(ctx)

	delAddr := sdk.AccAddress(bytes.Repeat([]byte{0x01}, 20))
	srcVal := sdk.ValAddress(bytes.Repeat([]byte{0x02}, 20))
	dstVal := sdk.ValAddress(bytes.Repeat([]byte{0x03}, 20))
	completion := ctx.BlockTime().Add(time.Hour)
	redelegation := &alliancetypes.Redelegation{
		DelegatorAddress: delAddr.String(), SrcValidatorAddress: srcVal.String(), DstValidatorAddress: dstVal.String(),
		Balance: sdk.NewInt64Coin("alliance", 10),
	}
	asset := alliancetypes.NewAllianceAsset(
		redelegation.Balance.Denom, math.LegacyOneDec(), math.LegacyZeroDec(), math.LegacyOneDec(), math.LegacyZeroDec(), ctx.BlockTime(),
	)
	asset.TotalTokens = math.NewInt(10)
	asset.TotalValidatorShares = math.LegacyNewDec(10)
	require.NoError(t, app.AllianceKeeper.SetAsset(ctx, asset))
	require.NoError(t, app.AllianceKeeper.SetValidatorInfo(ctx, dstVal, alliancetypes.AllianceValidatorInfo{
		TotalDelegatorShares: sdk.NewDecCoins(sdk.NewInt64DecCoin(redelegation.Balance.Denom, 10)),
		ValidatorShares:      sdk.NewDecCoins(sdk.NewInt64DecCoin(redelegation.Balance.Denom, 10)),
	}))
	require.NoError(t, app.AllianceKeeper.SetDelegation(ctx, delAddr, dstVal, redelegation.Balance.Denom, alliancetypes.Delegation{
		DelegatorAddress: delAddr.String(), ValidatorAddress: dstVal.String(), Denom: redelegation.Balance.Denom, Shares: math.LegacyNewDec(10),
	}))
	legacyPrimary := append(alliancetypes.GetRedelegationsKey(delAddr, redelegation.Balance.Denom, dstVal), sdk.FormatTimeBytes(completion)...)
	legacyQueue := alliancetypes.GetRedelegationQueueKey(completion)
	legacyIndex := alliancetypes.GetRedelegationIndexKey(srcVal, completion, redelegation.Balance.Denom, dstVal, delAddr)
	legacyPrimary[0], legacyQueue[0], legacyIndex[0] = 0x22, 0x23, 0x31
	primaryValue, err := redelegation.Marshal()
	require.NoError(t, err)
	queueValue, err := (&alliancetypes.QueuedRedelegation{Entries: []*alliancetypes.Redelegation{redelegation}}).Marshal()
	require.NoError(t, err)
	require.NoError(t, store.Set(legacyPrimary, primaryValue))
	require.NoError(t, store.Set(legacyQueue, queueValue))
	require.NoError(t, store.Set(legacyIndex, []byte{}))

	retired := [][]byte{legacyPrimary, legacyQueue, legacyIndex}
	kept := [][]byte{
		append(append([]byte{}, alliancetypes.UndelegationByValidatorIndexKey...), 0x08),
		append(append([]byte{}, alliancetypes.AssetRebalanceQueueKey...), 0x09),
	}
	for _, key := range kept {
		require.NoError(t, store.Set(key, []byte{0x01}))
	}

	versions := app.GetModuleManager().GetVersionMap()
	versions[alliancetypes.ModuleName] = 6
	handler := v2_23_1.CreateUpgradeHandler(app.GetModuleManager(), app.GetConfigurator(), app.Keepers)
	after, err := handler(ctx, upgradetypes.Plan{}, versions)
	require.NoError(t, err)
	require.Equal(t, uint64(7), after[alliancetypes.ModuleName])

	for _, key := range retired {
		found, err := store.Has(key)
		require.NoError(t, err)
		require.False(t, found, "retired key %x", key)
	}
	for _, key := range kept {
		found, err := store.Has(key)
		require.NoError(t, err)
		require.True(t, found, "current key %x", key)
	}

	newPrimary := alliancetypes.GetRedelegationKey(delAddr, redelegation.Balance.Denom, srcVal, dstVal, completion)
	b, err := store.Get(newPrimary)
	require.NoError(t, err)
	require.NotNil(t, b)
	var migrated alliancetypes.Redelegation
	require.NoError(t, migrated.Unmarshal(b))
	redelegation.UnbondingBalance = sdk.NewCoin(redelegation.Balance.Denom, math.ZeroInt())
	require.Equal(t, *redelegation, migrated)
	for _, key := range [][]byte{
		alliancetypes.GetRedelegationQueueKey(completion),
		alliancetypes.GetRedelegationIndexKey(srcVal, completion, redelegation.Balance.Denom, dstVal, delAddr),
	} {
		found, err := store.Has(key)
		require.NoError(t, err)
		require.True(t, found, "migrated key %x", key)
	}
}
