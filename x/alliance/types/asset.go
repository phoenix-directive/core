package types

import (
	"math/big"
	"time"

	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

func NewAllianceAsset(denom string, rewardWeight math.LegacyDec, minRewardWeight math.LegacyDec, maxRewardWeight math.LegacyDec, takeRate math.LegacyDec, rewardStartTime time.Time) AllianceAsset {
	return AllianceAsset{
		Denom:        denom,
		RewardWeight: rewardWeight,
		RewardWeightRange: RewardWeightRange{
			Min: minRewardWeight,
			Max: maxRewardWeight,
		},
		TakeRate:             takeRate,
		TotalTokens:          math.ZeroInt(),
		TotalValidatorShares: math.LegacyZeroDec(),
		RewardStartTime:      rewardStartTime,
		RewardChangeRate:     math.LegacyOneDec(),
		RewardChangeInterval: time.Duration(0),
		LastRewardChangeTime: rewardStartTime,
		IsInitialized:        false,
	}
}

// mulQuoTruncate returns a*b/c cut to the 18 places a LegacyDec holds.
//
// Upstream divided first: a.Quo(c).Mul(b). That cuts the quotient to 18 places
// and then multiplies what was cut off by b, so the result was out by up to
// b*1e-18, which is a hundredth of a token once b is a pool of 1e16. Carrying
// the whole product into the division leaves a result that is short of the
// true value by less than 1e-18, whatever the size of the pool.
func mulQuoTruncate(a, b, c math.LegacyDec) math.LegacyDec {
	product := new(big.Int).Mul(a.BigInt(), b.BigInt())
	return math.LegacyNewDecFromBigIntWithPrec(product.Quo(product, c.BigInt()), math.LegacyPrecision)
}

func ConvertNewTokenToShares(totalTokens math.LegacyDec, totalShares math.LegacyDec, newTokens math.Int) (shares math.LegacyDec) {
	if totalShares.IsZero() {
		return math.LegacyNewDecFromInt(newTokens)
	}
	return mulQuoTruncate(totalShares, math.LegacyNewDecFromInt(newTokens), totalTokens)
}

func ConvertNewShareToDecToken(totalTokens math.LegacyDec, totalShares math.LegacyDec, shares math.LegacyDec) (token math.LegacyDec) {
	if totalShares.IsZero() {
		return totalTokens
	}
	return mulQuoTruncate(shares, totalTokens, totalShares)
}

func GetDelegationTokens(del Delegation, val AllianceValidator, asset AllianceAsset) sdk.Coin {
	return GetDelegationTokensWithShares(del.Shares, val, asset)
}

// GetDelegationTokensWithShares returns the whole tokens that delegatorShares
// of the validator stand for.
//
// Shares are issued, and valued again, by divisions that are each cut to 18
// places, so tokens that were delegated a moment ago can come back as
// 9.999999999999999999. ValuationTolerance is added before cutting to whole
// tokens so that those read as 10. Upstream added 0.01 here, which also turned
// a holding really worth 9.995 into 10, at the expense of the other delegators.
func GetDelegationTokensWithShares(delegatorShares math.LegacyDec, val AllianceValidator, asset AllianceAsset) sdk.Coin {
	valTokens := val.TotalTokensWithAsset(asset)
	totalDelegationShares := val.TotalDelegationSharesWithDenom(asset.Denom)
	delTokens := ConvertNewShareToDecToken(valTokens, totalDelegationShares, delegatorShares)
	return sdk.NewCoin(asset.Denom, delTokens.Add(ValuationTolerance).TruncateInt())
}

func GetDelegationSharesFromTokens(val AllianceValidator, asset AllianceAsset, token math.Int) math.LegacyDec {
	valTokens := val.TotalTokensWithAsset(asset)
	totalDelegationShares := val.TotalDelegationSharesWithDenom(asset.Denom)
	if totalDelegationShares.TruncateInt().Equal(math.ZeroInt()) {
		return math.LegacyNewDecFromInt(token)
	}
	return ConvertNewTokenToShares(valTokens, totalDelegationShares, token)
}

func (a AllianceAsset) HasPositiveDecay() bool {
	return a.RewardChangeInterval > 0 && a.RewardChangeRate.IsPositive()
}

// RewardsStarted helper function to check if rewards for the alliance has started
func (a AllianceAsset) RewardsStarted(blockTime time.Time) bool {
	return blockTime.After(a.RewardStartTime) || blockTime.Equal(a.RewardStartTime)
}
