package tests_test

import (
	"testing"
	"time"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"

	"github.com/terra-money/core/v2/x/alliance/types"
)

func TestRedelegationKey(t *testing.T) {
	delAddr, err := sdk.AccAddressFromHexUnsafe("aa")
	require.NoError(t, err)
	srcValAddr, err := sdk.ValAddressFromHex("bb")
	require.NoError(t, err)
	dstValAddr, err := sdk.ValAddressFromHex("cc")
	require.NoError(t, err)
	completion := time.Now().UTC()
	key := types.GetRedelegationKey(delAddr, "denom", srcValAddr, dstValAddr, completion)
	require.NotEqual(t, key, types.GetRedelegationKey(delAddr, "denom", sdk.ValAddress{0xdd}, dstValAddr, completion))
	parsedCompletion := types.ParseRedelegationKeyForCompletionTime(key)
	require.Equal(t, completion, parsedCompletion)
	prefix := types.GetRedelegationsKeyByDelegatorAndDenom(delAddr, "denom")
	require.Equal(t, completion, types.ParseRedelegationPaginationKeyTime(key[len(prefix):]))
}

func TestRedelegationQueueKey(t *testing.T) {
	completion := time.Now().UTC()
	key := types.GetRedelegationQueueKey(completion)
	parsedCompletion := types.ParseRedelegationQueueKey(key)
	require.Equal(t, completion, parsedCompletion)
}

func TestRedelegationIndex(t *testing.T) {
	delAddr, err := sdk.AccAddressFromHexUnsafe("aa")
	require.NoError(t, err)
	srcValAddr, err := sdk.ValAddressFromHex("bb")
	require.NoError(t, err)
	dstValAddr, err := sdk.ValAddressFromHex("cc")
	require.NoError(t, err)
	completion := time.Now().UTC()
	denom := "token"
	indexKey := types.GetRedelegationIndexKey(srcValAddr, completion, denom, dstValAddr, delAddr)
	parsedDelKey, parsedTime, err := types.ParseRedelegationIndexForRedelegationKey(indexKey)
	require.NoError(t, err)
	require.Equal(t, parsedTime, completion)
	delKey := types.GetRedelegationKey(delAddr, denom, srcValAddr, dstValAddr, completion)
	require.Equal(t, parsedDelKey, delKey)
}

func TestUndelegationIndex(t *testing.T) {
	delAddr, err := sdk.AccAddressFromHexUnsafe("aa")
	require.NoError(t, err)
	srcValAddr, err := sdk.ValAddressFromHex("bb")
	require.NoError(t, err)
	completion := time.Now().UTC()
	denom := "token"

	indexKey := types.GetUnbondingIndexKey(srcValAddr, completion, denom, delAddr)
	parsedUndelKey, parsedTime, err := types.ParseUnbondingIndexKeyToUndelegationKey(indexKey)
	require.NoError(t, err)
	require.Equal(t, parsedTime, completion)
	delKey := types.GetUndelegationQueueKey(completion, delAddr)
	require.Equal(t, delKey, parsedUndelKey)
}

func TestRewardWeightDecayQueueKey(t *testing.T) {
	triggerTime := time.Now().UTC()
	key := types.GetRewardWeightDecayQueueKey(triggerTime, "denom")
	parsedTime, denom := types.ParseRewardWeightDecayQueueKeyForDenom(key)
	require.Equal(t, "denom", denom)
	require.Equal(t, triggerTime, parsedTime)
}

func TestRewardSnapshotKey(t *testing.T) {
	denom := "denom"
	valAddr, err := sdk.ValAddressFromHex("bb")
	require.NoError(t, err)
	height := uint64(100)
	key := types.GetRewardWeightChangeSnapshotKey(denom, valAddr, height)

	parsedDenom, parsedValAddr, parsedHeight := types.ParseRewardWeightChangeSnapshotKey(key)
	require.Equal(t, denom, parsedDenom)
	require.Equal(t, valAddr, parsedValAddr)
	require.Equal(t, height, parsedHeight)
}

func TestValidatorKey(t *testing.T) {
	valAddr, err := sdk.ValAddressFromHex("bb")
	require.NoError(t, err)
	key := types.GetAllianceValidatorInfoKey(valAddr)

	parseValAddr := types.ParseAllianceValidatorKey(key)
	require.Equal(t, parseValAddr, valAddr)
}

func TestDelegationByValidatorIndexKey(t *testing.T) {
	delAddr, err := sdk.AccAddressFromHexUnsafe("aa")
	require.NoError(t, err)
	valAddr, err := sdk.ValAddressFromHex("bb")
	require.NoError(t, err)

	key := types.GetDelegationByValidatorIndexKey(valAddr, delAddr, "alliance")
	require.Equal(t, valAddr, types.ParseDelegationByValidatorIndexKey(key))
}

func TestRemovedValidatorQueueKey(t *testing.T) {
	valAddr, err := sdk.ValAddressFromHex("cc")
	require.NoError(t, err)

	key := types.GetRemovedValidatorQueueKey(valAddr)
	require.Equal(t, valAddr, types.ParseRemovedValidatorQueueKey(key))
}
