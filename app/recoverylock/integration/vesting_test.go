package integration_test

import (
	"testing"

	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	vestingcli "github.com/cosmos/cosmos-sdk/x/auth/vesting/client/cli"
	vestingtypes "github.com/cosmos/cosmos-sdk/x/auth/vesting/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	distrtypes "github.com/cosmos/cosmos-sdk/x/distribution/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
	"github.com/stretchr/testify/require"

	"github.com/terra-money/core/v2/app"
	"github.com/terra-money/core/v2/app/config"
)

// Exercise the Phoenix wire format through the real app router, using the
// unrestricted account from the signed recovery-lock fixture.
func checkVestingDonation(t *testing.T, chain *app.TerraApp, parent sdk.Context, donor sdk.AccAddress, val sdk.ValAddress) {
	t.Helper()
	ak, bk, sk := chain.Keepers.AccountKeeper, chain.Keepers.BankKeeper, chain.Keepers.StakingKeeper
	const url = "/cosmos.vesting.v1beta1.MsgDonateAllVestingTokens"
	msg, err := chain.GetAppCodec().InterfaceRegistry().Resolve(url)
	require.NoError(t, err)
	require.IsType(t, &vestingtypes.MsgDonateAllVestingTokens{}, msg)
	// v2.22.2 encoded the donor's Terra address as field 1.
	require.NoError(t, chain.GetAppCodec().Unmarshal(append([]byte{0x0a, 0x2c}, donor.String()...), msg))
	signers, _, err := chain.GetAppCodec().GetMsgV1Signers(msg)
	require.NoError(t, err)
	require.Equal(t, [][]byte{donor.Bytes()}, signers)
	cmd, _, err := vestingcli.GetTxCmd(ak.AddressCodec()).Find([]string{"donate-all-vesting-tokens"})
	require.NoError(t, err)
	require.Equal(t, "donate-all-vesting-tokens", cmd.Name())
	handler := chain.MsgServiceRouter().Handler(msg)
	require.NotNil(t, handler)
	for _, tc := range []struct{ name, refusal string }{
		{"half vested", ""}, {"base", "not a vesting account"}, {"expired", "no vesting tokens"},
		{"staked", "non-zero staking entry"}, {"unbonding", "has staking entry"}, {"redelegating", "has staking entry"},
		{"insufficient funds", "insufficient funds"},
	} {
		t.Run("vesting donation/"+tc.name, func(t *testing.T) {
			ctx, _ := parent.CacheContext()
			base := ak.GetAccount(ctx, donor).(*authtypes.BaseAccount)
			now := ctx.BlockTime().Unix()
			end := now + 50
			original := int64(1000)
			switch tc.name {
			case "expired":
				end = now
			case "insufficient funds":
				original = 30_000
			case "staked":
				v, err := sk.GetValidator(ctx, val)
				require.NoError(t, err)
				_, err = sk.Delegate(ctx, donor, math.NewInt(100), stakingtypes.Unbonded, v, true)
				require.NoError(t, err)
			case "unbonding":
				require.NoError(t, sk.SetUnbondingDelegation(ctx, stakingtypes.UnbondingDelegation{DelegatorAddress: donor.String(), ValidatorAddress: val.String()}))
			case "redelegating":
				require.NoError(t, sk.SetRedelegation(ctx, stakingtypes.Redelegation{DelegatorAddress: donor.String(), ValidatorSrcAddress: val.String(), ValidatorDstAddress: sdk.ValAddress(donor).String()}))
			}
			if tc.name != "base" {
				vesting, err := vestingtypes.NewContinuousVestingAccount(base, sdk.NewCoins(sdk.NewInt64Coin(config.BondDenom, original)), now-50, end)
				require.NoError(t, err)
				ak.SetAccount(ctx, vesting)
			}
			pool := func() sdk.DecCoins {
				p, err := chain.Keepers.DistrKeeper.FeePool.Get(ctx)
				require.NoError(t, err)
				return p.CommunityPool
			}
			validator := func() stakingtypes.Validator {
				v, err := sk.GetValidator(ctx, val)
				require.NoError(t, err)
				return v
			}
			before, coins, community, v := ak.GetAccount(ctx, donor), bk.GetAllBalances(ctx, donor), pool(), validator()
			donated := sdk.NewInt64Coin(config.BondDenom, 500)
			if tc.refusal == "" {
				require.Equal(t, coins.Sub(donated), bk.SpendableCoins(ctx, donor))
			}
			res, err := handler(ctx, msg)
			if tc.refusal != "" {
				require.ErrorContains(t, err, tc.refusal)
				require.Equal(t, before, ak.GetAccount(ctx, donor))
				require.Equal(t, coins, bk.GetAllBalances(ctx, donor))
				require.Equal(t, community, pool())
				require.Equal(t, v, validator())
				return
			}
			require.NoError(t, err)
			require.Equal(t, base, ak.GetAccount(ctx, donor))
			require.Equal(t, coins.Sub(donated), bk.GetAllBalances(ctx, donor))
			require.Equal(t, community.Add(sdk.NewDecCoinFromCoin(donated)), pool())
			for _, event := range res.Events {
				if event.Type == banktypes.EventTypeTransfer {
					attrs := map[string]string{}
					for _, attr := range event.Attributes {
						attrs[attr.Key] = attr.Value
					}
					require.Equal(t, donated.String(), attrs[sdk.AttributeKeyAmount])
					require.Equal(t, donor.String(), attrs[sdk.AttributeKeySender])
					require.Equal(t, ak.GetModuleAddress(distrtypes.ModuleName).String(), attrs[banktypes.AttributeKeyRecipient])
					return
				}
			}
			t.Fatal("missing donation transfer event")
		})
	}
}
