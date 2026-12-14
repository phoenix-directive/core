package types

import (
	"strings"
	"time"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/address"
)

const (
	// ModuleName is the name of the alliance module
	ModuleName = "alliance"

	// RewardsPoolName is the name of the module account for rewards
	RewardsPoolName = "alliance_rewards"

	// StoreKey is the string store representation
	StoreKey = ModuleName

	// QuerierRoute is the querier route for the alliance module
	QuerierRoute = ModuleName

	// RouterKey is the msg router key for the alliance module
	RouterKey = ModuleName

	// MemStoreKey defines the in-memory store key
	MemStoreKey = "mem_signletimemodule"
)

var (
	ModuleAccKey = []byte{0x01}
	ParamsKey    = []byte{0x02}

	AssetKey                      = []byte{0x11}
	ValidatorInfoKey              = []byte{0x12}
	AssetRebalanceQueueKey        = []byte{0x13}
	RewardWeightChangeSnapshotKey = []byte{0x14}
	RewardWeightDecayQueueKey     = []byte{0x15}

	DelegationKey        = []byte{0x21}
	UndelegationQueueKey = []byte{0x24}
	// The migration retires the previous redelegation keyspaces 0x22 and 0x23.
	RedelegationKey      = []byte{0x25}
	RedelegationQueueKey = []byte{0x26}

	// Indexes for querying
	// The migration retires the previous redelegation index keyspace 0x31.
	RedelegationByValidatorIndexKey = []byte{0x33}
	DelegationByValidatorIndexKey   = []byte{0x34}
	RemovedValidatorQueueKey        = []byte{0x35}
	// UndelegationLiabilityIndexKey lists the undelegation queues that carry a
	// redelegation liability:
	// 0x36 + delAddr + denom + valAddr + completionTime
	UndelegationLiabilityIndexKey = []byte{0x36}
	// The full index looks like:
	// 0x32 + valAddr + completionTime + denom + delAddr
	// TODO: Simplify this index
	UndelegationByValidatorIndexKey = []byte{0x32}
)

func GetAssetKey(denom string) []byte {
	return append(AssetKey, address.MustLengthPrefix([]byte(denom))...)
}

// GetDelegationKey key is in the format of delegator|validator|denom
func GetDelegationKey(delAddr sdk.AccAddress, valAddr sdk.ValAddress, denom string) []byte {
	return append(GetDelegationsKeyForAllDenoms(delAddr, valAddr), address.MustLengthPrefix(CreateDenomAddressPrefix(denom))...)
}

func GetDelegationsByValidatorKey(valAddr sdk.ValAddress) []byte {
	return append(DelegationByValidatorIndexKey, address.MustLengthPrefix(valAddr)...)
}

func GetDelegationByValidatorIndexKey(valAddr sdk.ValAddress, delAddr sdk.AccAddress, denom string) []byte {
	key := append(GetDelegationsByValidatorKey(valAddr), address.MustLengthPrefix(delAddr)...)
	return append(key, address.MustLengthPrefix(CreateDenomAddressPrefix(denom))...)
}

func ParseDelegationByValidatorIndexKey(key []byte) sdk.ValAddress {
	offset := len(DelegationByValidatorIndexKey)
	length := int(key[offset])
	return sdk.ValAddress(key[offset+1 : offset+1+length])
}

// GetUndelegationLiabilityIndexPrefix covers the undelegations of denom that
// the delegator has queued from the validator with a redelegation liability.
func GetUndelegationLiabilityIndexPrefix(delAddr sdk.AccAddress, denom string, valAddr sdk.ValAddress) []byte {
	key := append(UndelegationLiabilityIndexKey, address.MustLengthPrefix(delAddr)...) //nolint:gocritic // we intend to append this way
	key = append(key, address.MustLengthPrefix(CreateDenomAddressPrefix(denom))...)
	return append(key, address.MustLengthPrefix(valAddr)...)
}

func GetUndelegationLiabilityIndexKey(delAddr sdk.AccAddress, denom string, valAddr sdk.ValAddress, completion time.Time) []byte {
	return append(GetUndelegationLiabilityIndexPrefix(delAddr, denom, valAddr), sdk.FormatTimeBytes(completion)...)
}

// ParseUndelegationLiabilityIndexKey returns the completion time that follows
// a prefix from GetUndelegationLiabilityIndexPrefix.
func ParseUndelegationLiabilityIndexKey(key []byte, prefixLength int) (time.Time, error) {
	return sdk.ParseTimeBytes(key[prefixLength:])
}

func GetRemovedValidatorQueueKey(valAddr sdk.ValAddress) []byte {
	return append(RemovedValidatorQueueKey, address.MustLengthPrefix(valAddr)...)
}

func ParseRemovedValidatorQueueKey(key []byte) sdk.ValAddress {
	offset := len(RemovedValidatorQueueKey)
	length := int(key[offset])
	return sdk.ValAddress(key[offset+1 : offset+1+length])
}

// GetDelegationsKeyForAllDenoms creates the key for delegator bond with validator for all denoms
func GetDelegationsKeyForAllDenoms(delAddr sdk.AccAddress, valAddr sdk.ValAddress) []byte {
	return append(GetDelegationsKey(delAddr), address.MustLengthPrefix(valAddr)...)
}

// GetDelegationsKey creates the prefix for a delegator for all validators
func GetDelegationsKey(delAddr sdk.AccAddress) []byte {
	return append(DelegationKey, address.MustLengthPrefix(delAddr)...)
}

func GetRedelegationsKeyByDelegator(delAddr sdk.AccAddress) []byte {
	return append(RedelegationKey, address.MustLengthPrefix(delAddr)...)
}

func GetRedelegationsKeyByDelegatorAndDenom(delAddr sdk.AccAddress, denom string) []byte {
	return append(GetRedelegationsKeyByDelegator(delAddr), address.MustLengthPrefix(CreateDenomAddressPrefix(denom))...)
}

func GetRedelegationsKey(delAddr sdk.AccAddress, denom string, dstValAddr sdk.ValAddress) []byte {
	return append(GetRedelegationsKeyByDelegatorAndDenom(delAddr, denom), address.MustLengthPrefix(dstValAddr)...)
}

func GetRedelegationKey(delAddr sdk.AccAddress, denom string, srcValAddr, dstValAddr sdk.ValAddress, completion time.Time) []byte {
	key := append(GetRedelegationsKey(delAddr, denom, dstValAddr), address.MustLengthPrefix(srcValAddr)...)
	return append(key, sdk.FormatTimeBytes(completion)...)
}

func GetRedelegationQueueKey(completion time.Time) []byte {
	bz := sdk.FormatTimeBytes(completion)
	return append(RedelegationQueueKey, bz...)
}

func GetRedelegationIndexKey(srcVal sdk.ValAddress, completion time.Time, denom string, dstVal sdk.ValAddress, delAddr sdk.AccAddress) []byte {
	key := append(GetRedelegationsIndexOrderedByValidatorKey(srcVal), address.MustLengthPrefix(sdk.FormatTimeBytes(completion))...)
	key = append(key, address.MustLengthPrefix(CreateDenomAddressPrefix(denom))...)
	key = append(key, address.MustLengthPrefix(dstVal)...)
	key = append(key, address.MustLengthPrefix(delAddr)...)
	return key
}

func GetRedelegationsIndexOrderedByValidatorKey(srcVal sdk.ValAddress) []byte {
	key := append(RedelegationByValidatorIndexKey, address.MustLengthPrefix(srcVal)...) //nolint:gocritic // we intend to append this way
	return key
}

func ParseRedelegationIndexForRedelegationKey(key []byte) ([]byte, time.Time, error) {
	offset := len(RedelegationByValidatorIndexKey)

	srcValAddrLen := int(key[offset])
	offset++
	srcValAddrBytes := key[offset : offset+srcValAddrLen]
	offset += srcValAddrLen

	timeLen := int(key[offset])
	offset++
	timeBytes := key[offset : offset+timeLen]
	offset += timeLen

	denomLen := int(key[offset])
	offset++
	denomBytes := key[offset : offset+denomLen]
	offset += denomLen

	dstValAddrLen := int(key[offset])
	offset++
	dstValAddrBytes := key[offset : offset+dstValAddrLen]
	offset += dstValAddrLen

	delAddrLen := int(key[offset])
	offset++
	delAddrBytes := key[offset : offset+delAddrLen]

	newKey := append(RedelegationKey, address.MustLengthPrefix(delAddrBytes)...) //nolint:gocritic // we intend to append this way
	newKey = append(newKey, address.MustLengthPrefix(denomBytes)...)
	newKey = append(newKey, address.MustLengthPrefix(dstValAddrBytes)...)
	newKey = append(newKey, address.MustLengthPrefix(srcValAddrBytes)...)
	newKey = append(newKey, timeBytes...)
	completionTime, err := sdk.ParseTimeBytes(timeBytes)
	return newKey, completionTime, err
}

func GetUnbondingIndexKey(valAddr sdk.ValAddress, completion time.Time, denom string, delAddress sdk.AccAddress) (key []byte) {
	key = GetUndelegationsIndexOrderedByValidatorKey(valAddr)
	key = append(key, address.MustLengthPrefix(sdk.FormatTimeBytes(completion))...)
	key = append(key, address.MustLengthPrefix(CreateDenomAddressPrefix(denom))...)
	key = append(key, address.MustLengthPrefix(delAddress)...)
	return key
}

func GetPartialUnbondingKeySuffix(denom string, delAddress sdk.AccAddress) (key []byte) {
	key = append(key, address.MustLengthPrefix(CreateDenomAddressPrefix(denom))...)
	key = append(key, address.MustLengthPrefix(delAddress)...)
	return key
}

func GetTimeFromUndelegationKey(key []byte) (time.Time, error) {
	offset := len(UndelegationByValidatorIndexKey)

	valAddrLen := int(key[offset])
	offset++
	offset += valAddrLen

	timeLen := int(key[offset])
	offset++
	timeBytes := key[offset : offset+timeLen]

	return sdk.ParseTimeBytes(timeBytes)
}

func GetUndelegationsIndexOrderedByValidatorKey(valAddr sdk.ValAddress) []byte {
	key := append(UndelegationByValidatorIndexKey, address.MustLengthPrefix(valAddr)...) //nolint:gocritic // we intend to append this way
	return key
}

func ParseUnbondingIndexKeyToUndelegationKey(key []byte) ([]byte, time.Time, error) {
	queueKey, completion, _, err := ParseUnbondingIndexKey(key)
	return queueKey, completion, err
}

// ParseUnbondingIndexKey returns the shared queue key, completion time, and indexed denomination.
func ParseUnbondingIndexKey(key []byte) ([]byte, time.Time, string, error) {
	offset := len(UndelegationByValidatorIndexKey)

	valAddrLen := int(key[offset])
	offset++
	offset += valAddrLen

	timeLen := int(key[offset])
	offset++
	timeBytes := key[offset : offset+timeLen]
	offset += timeLen

	denomLen := int(key[offset])
	offset++
	denom := strings.TrimSuffix(string(key[offset:offset+denomLen]), "\x00")
	offset += denomLen

	delAddrLen := int(key[offset])
	offset++
	delAddrBytes := key[offset : offset+delAddrLen]
	newKey := append(UndelegationQueueKey, address.MustLengthPrefix(timeBytes)...) //nolint:gocritic // we intend to append this way
	newKey = append(newKey, address.MustLengthPrefix(delAddrBytes)...)
	completionTime, err := sdk.ParseTimeBytes(timeBytes)
	return newKey, completionTime, denom, err
}

func ParseRedelegationQueueKey(key []byte) time.Time {
	offset := len(RedelegationQueueKey)
	b := key[offset:]
	t, err := sdk.ParseTimeBytes(b)
	if err != nil {
		panic(err)
	}
	return t
}

func CreateDenomAddressPrefix(denom string) []byte {
	// we add a "zero" byte at the end - null byte terminator, to allow prefix denom prefix
	// scan. Setting it is not needed (key[last] = 0) - because this is the default.
	key := make([]byte, len(denom)+1)
	copy(key, denom)
	return key
}

// ParseRedelegationKeyForCompletionTime reads the time suffix after the destination and source.
func ParseRedelegationKeyForCompletionTime(key []byte) time.Time {
	return ParseRedelegationPaginationKeyTime(key)
}

func ParseRedelegationPaginationKeyTime(key []byte) time.Time {
	timestampLength := len(sdk.SortableTimeFormat)
	timestampStart := len(key) - timestampLength
	t, err := sdk.ParseTimeBytes(key[timestampStart:])
	if err != nil {
		panic(err)
	}
	return t
}

func ParseUndelegationQueueKeyForCompletionTime(key []byte) (time.Time, error) {
	offset := len(UndelegationQueueKey)

	timeLen := int(key[offset])
	offset++
	b := key[offset : offset+timeLen]
	t, err := sdk.ParseTimeBytes(b)
	return t, err
}

func GetUndelegationQueueKeyByTime(completion time.Time) (key []byte) {
	bz := sdk.FormatTimeBytes(completion)
	key = append(UndelegationQueueKey, address.MustLengthPrefix(bz)...) //nolint:gocritic // we intend to append this way
	return key
}

func GetUndelegationDelAddressKey(delAddr sdk.AccAddress) (key []byte) {
	return append(key, address.MustLengthPrefix(delAddr)...)
}

func GetUndelegationQueueKey(completion time.Time, delAddr sdk.AccAddress) (key []byte) {
	key = GetUndelegationQueueKeyByTime(completion)
	key = append(key, address.MustLengthPrefix(delAddr)...)
	return key
}

func GetAllianceValidatorInfoKey(valAddr sdk.ValAddress) []byte {
	return append(ValidatorInfoKey, address.MustLengthPrefix(valAddr)...)
}

func ParseAllianceValidatorKey(key []byte) sdk.ValAddress {
	b := key[2:]
	return b
}

func GetRewardWeightChangeSnapshotKey(denom string, val sdk.ValAddress, height uint64) (key []byte) {
	key = append(RewardWeightChangeSnapshotKey, address.MustLengthPrefix(CreateDenomAddressPrefix(denom))...) //nolint:gocritic // we intend to append this way
	key = append(key, address.MustLengthPrefix(val)...)
	key = append(key, sdk.Uint64ToBigEndian(height)...)
	return
}

func ParseRewardWeightChangeSnapshotKey(key []byte) (denom string, val sdk.ValAddress, height uint64) {
	offset := len(RewardWeightChangeSnapshotKey)
	denomLen := int(key[offset])
	offset++
	denom = string(key[offset : offset+denomLen-1])
	offset += denomLen

	valLen := int(key[offset])
	offset++
	val = key[offset : offset+valLen]
	offset += valLen

	height = sdk.BigEndianToUint64(key[offset:])
	return
}

func GetRewardWeightDecayQueueByTimestampKey(triggerTime time.Time) (key []byte) {
	key = append(RewardWeightDecayQueueKey, address.MustLengthPrefix(sdk.FormatTimeBytes(triggerTime))...) //nolint:gocritic // we intend to append this way
	return
}

func GetRewardWeightDecayQueueKey(triggerTime time.Time, denom string) (key []byte) {
	key = GetRewardWeightDecayQueueByTimestampKey(triggerTime)
	key = append(key, address.MustLengthPrefix(CreateDenomAddressPrefix(denom))...)
	return
}

func ParseRewardWeightDecayQueueKeyForDenom(key []byte) (triggerTime time.Time, denom string) {
	offset := len(RewardWeightDecayQueueKey)
	timeLen := int(key[offset])
	offset++
	triggerTime, _ = sdk.ParseTimeBytes(key[offset : offset+timeLen])
	offset += timeLen
	denomLen := int(key[offset])
	offset++
	return triggerTime, string(key[offset : offset+denomLen-1])
}
