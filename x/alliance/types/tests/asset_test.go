package tests_test

import (
	"testing"

	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
	"github.com/stretchr/testify/require"

	"github.com/terra-money/core/v2/x/alliance/types"
)

const valuedDenom = "alliance"

// pool is one validator holding all of an asset: the asset's tokens and
// validator shares, and the delegator shares issued against them.
func pool(tokens math.Int, validatorShares, delegatorShares math.LegacyDec) (types.AllianceValidator, types.AllianceAsset) {
	asset := types.AllianceAsset{Denom: valuedDenom, TotalTokens: tokens, TotalValidatorShares: validatorShares}
	validator := types.AllianceValidator{
		Validator: &stakingtypes.Validator{},
		AllianceValidatorInfo: &types.AllianceValidatorInfo{
			ValidatorShares:      sdk.NewDecCoins(sdk.NewDecCoinFromDec(valuedDenom, validatorShares)),
			TotalDelegatorShares: sdk.NewDecCoins(sdk.NewDecCoinFromDec(valuedDenom, delegatorShares)),
		},
	}
	return validator, asset
}

// A holding is worth the whole tokens its shares stand for. Upstream added
// 0.01 before cutting to whole tokens, so 9.995 counted as 10 and the
// difference came out of the other delegators.
func TestDelegationValueIsNotRoundedUp(t *testing.T) {
	// 2000 shares stand for 1999 tokens, so 10 shares stand for 9.995.
	validator, asset := pool(math.NewInt(1999), math.LegacyNewDec(2000), math.LegacyNewDec(2000))
	require.Equal(t, math.NewInt(9), types.GetDelegationTokensWithShares(math.LegacyNewDec(10), validator, asset).Amount)

	// A value short of a whole token by more than the tolerance is not that token.
	validator, asset = pool(math.NewInt(1_000_000_000), math.LegacyNewDec(1_000_000_000), math.LegacyNewDec(1_000_000_000))
	justShort := math.LegacyNewDec(10).Sub(types.ValuationTolerance.MulInt64(2))
	require.Equal(t, math.NewInt(9), types.GetDelegationTokensWithShares(justShort, validator, asset).Amount)
}

// Tokens delegated are worth the same tokens straight afterwards, in pools of
// any size and at exchange rates that do not divide evenly. Upstream needed
// its 0.01 for this, and still fell short once a pool passed about 1e16.
func TestDelegatedTokensKeepTheirValue(t *testing.T) {
	huge, ok := math.NewIntFromString("1000000000000000000000000000") // 1e27
	require.True(t, ok)
	pools := []struct {
		name            string
		tokens          math.Int
		validatorShares math.LegacyDec
		delegatorShares math.LegacyDec
	}{
		{"three tokens for seven shares", math.NewInt(3), math.LegacyNewDec(7), math.LegacyNewDec(7)},
		{"after a take rate", math.NewInt(999_999_999_937), math.LegacyNewDec(1_000_000_000_000), math.LegacyNewDec(1_000_000_000_000)},
		{"after slashes", math.NewInt(1_000_000_000_000), math.LegacyMustNewDecFromStr("912345678901.123456789012345678"), math.LegacyMustNewDecFromStr("987654321098.765432109876543211")},
		{"1e16 tokens", math.NewInt(10_000_000_000_000_000), math.LegacyMustNewDecFromStr("9999999999999999.999999999999999999"), math.LegacyMustNewDecFromStr("3333333333333333.333333333333333333")},
		{"1e27 tokens", huge, math.LegacyNewDecFromInt(huge).QuoInt64(3), math.LegacyNewDecFromInt(huge).QuoInt64(7)},
	}
	amounts := []math.Int{math.NewInt(1), math.NewInt(10), math.NewInt(999_999), math.NewInt(123_456_789_012_345), huge.QuoRaw(11)}
	for _, p := range pools {
		for _, amount := range amounts {
			validator, asset := pool(p.tokens, p.validatorShares, p.delegatorShares)
			delegatorShares := types.GetDelegationSharesFromTokens(validator, asset, amount)
			validatorShares := types.GetValidatorShares(asset, amount)
			asset.TotalTokens = asset.TotalTokens.Add(amount)
			asset.TotalValidatorShares = asset.TotalValidatorShares.Add(validatorShares)
			validator.AddShares(
				sdk.NewDecCoins(sdk.NewDecCoinFromDec(valuedDenom, delegatorShares)),
				sdk.NewDecCoins(sdk.NewDecCoinFromDec(valuedDenom, validatorShares)),
			)

			value := types.GetDelegationTokensWithShares(delegatorShares, validator, asset)
			require.Equal(t, amount, value.Amount, "%s, delegating %s", p.name, amount)
		}
	}
}
