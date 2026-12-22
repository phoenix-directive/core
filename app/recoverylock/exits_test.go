package recoverylock

import (
	"bytes"
	"context"
	"encoding/hex"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	"github.com/stretchr/testify/require"

	errorsmod "cosmossdk.io/errors"

	authcodec "github.com/cosmos/cosmos-sdk/codec/address"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/terra-money/core/v2/app/recoverylock/core"
)

var ac = authcodec.NewBech32Codec(AccountPrefix)

// fakeWasm maps contract addresses to code ids and code ids to checksums.
type fakeWasm struct {
	contracts map[string]uint64
	codes     map[uint64][]byte
}

func (w fakeWasm) GetContractInfo(_ context.Context, a sdk.AccAddress) *wasmtypes.ContractInfo {
	id, ok := w.contracts[string(a)]
	if !ok {
		return nil
	}
	return &wasmtypes.ContractInfo{CodeID: id}
}

func (w fakeWasm) GetCodeInfo(_ context.Context, id uint64) *wasmtypes.CodeInfo {
	sum, ok := w.codes[id]
	if !ok {
		return nil
	}
	return &wasmtypes.CodeInfo{CodeHash: sum}
}

// TestContractExitRule checks the rule for a listed signer's contract
// execute against every exit message of every kind and the refused variants.
func TestContractExitRule(t *testing.T) {
	listed := bytes.Repeat([]byte{1}, core.AddrLen)
	recovery := bytes.Repeat([]byte{2}, core.AddrLen)
	payer := bytes.Repeat([]byte{3}, core.AddrLen)
	other := bytes.Repeat([]byte{4}, core.AddrLen)
	cfg, err := core.NewConfig([][]byte{listed}, recovery, [][]byte{payer}, 2, 1000)
	require.NoError(t, err)

	// one contract per kind, code id i+1, checksum {i+1, ...}; one contract
	// on an unknown code; one address without a contract
	wasm := fakeWasm{contracts: map[string]uint64{}, codes: map[uint64][]byte{}}
	kinds := append(slices.Sorted(maps.Keys(exitKinds)), "cw20")
	contractOf := map[string]string{}
	for i, kind := range kinds {
		id := uint64(i + 1)
		sum := bytes.Repeat([]byte{byte(id)}, core.ChecksumLen)
		require.NoError(t, cfg.AddExitCode(sum, kind))
		addr := bytes.Repeat([]byte{byte(0x40 + id)}, 32)
		wasm.contracts[string(addr)] = id
		wasm.codes[id] = sum
		contractOf[kind] = mustString(t, addr)
	}
	unknown := bytes.Repeat([]byte{0x7f}, 32)
	wasm.contracts[string(unknown)] = 99
	wasm.codes[99] = bytes.Repeat([]byte{0x7f}, core.ChecksumLen)
	noContract := mustString(t, bytes.Repeat([]byte{0x7e}, 32))

	l := New(ChainID, cfg, nil, ac, nil, wasm, nil)
	sender, rec, oth := mustString(t, listed), mustString(t, recovery), mustString(t, other)
	check := func(contract, body string, funds sdk.Coins) error {
		m := &wasmtypes.MsgExecuteContract{Sender: sender, Contract: contract, Msg: []byte(body), Funds: funds}
		// checkMsg wraps rule errors in ErrLocked the same way
		if err := l.Rules.Check(cfg, sdk.Context{}, sdk.MsgTypeURL(m), m, listed); err != nil {
			return errorsmod.Wrap(ErrLocked, err.Error())
		}
		return nil
	}

	ve3, token := contractOf["ve3-asset-staking"], contractOf["cw20"]
	asset := fmt.Sprintf(`{"amount":"1","info":{"cw20":%q}}`, token)
	allowed := map[string][]string{
		"ve3-asset-staking": {
			`{"claim_rewards":{}}`,
			fmt.Sprintf(`{"unstake":{"asset":%s}}`, asset),
			fmt.Sprintf(`{"unstake":{"asset":%s,"recipient":null}}`, asset),
			fmt.Sprintf(`{"unstake":{"asset":%s,"recipient":%q}}`, asset, sender),
			fmt.Sprintf(`{"unstake":{"asset":{"amount":"340282366920938463463374607431768211455","info":{"cw20":%q}},"recipient":%q}}`, token, sender),
		},
		"ve3-asset-gauge": {
			`{"claim_rebase":{}}`,
			`{"claim_rebase":{"recipient":null}}`,
			fmt.Sprintf(`{"claim_rebase":{"recipient":%q}}`, sender),
		},
		"ve3-voting-escrow": {
			fmt.Sprintf(`{"transfer_nft":{"recipient":%q,"token_id":"1087"}}`, rec),
			`{"withdraw":{"token_id":"1087"}}`,
			fmt.Sprintf(`{"revoke":{"spender":%q,"token_id":"1087"}}`, oth),
			fmt.Sprintf(`{"revoke_all":{"operator":%q}}`, oth),
		},
		"eris-voting-escrow": {
			`{"withdraw":{}}`,
		},
		"astroport-generator": {
			fmt.Sprintf(`{"withdraw":{"lp_token":%q,"amount":"18179151705"}}`, token),
			fmt.Sprintf(`{"claim_rewards":{"lp_tokens":[%q]}}`, token),
		},
		"astroport-incentives": {
			`{"withdraw":{"lp_token":"factory/x/astroport/share","amount":"1"}}`,
			fmt.Sprintf(`{"claim_rewards":{"lp_tokens":[%q,"factory/x/astroport/share"]}}`, token),
		},
		"astroport-yastro": {
			fmt.Sprintf(`{"transfer":{"recipient":%q,"amount":"1142866012543"}}`, rec),
			fmt.Sprintf(`{"decrease_allowance":{"spender":%q,"amount":"1"}}`, oth),
			fmt.Sprintf(`{"decrease_allowance":{"spender":%q,"amount":"1","expires":null}}`, oth),
			`{"unstake":{"amount":"1142866012543"}}`,
			`{"withdraw":{}}`,
			`{"claim":{}}`,
			fmt.Sprintf(`{"claim":{"recipient":%q}}`, sender),
		},
		"dao-rewards-distributor": {
			`{"claim":{"id":1}}`,
		},
		"dao-voting-cw721-staked": {
			`{"unstake":{"token_ids":["10608","5324"]}}`,
			`{"claim_nfts":{}}`,
		},
		"white-whale-incentive": {
			`{"take_global_weight_snapshot":{}}`,
			`{"claim":{}}`,
			`{"close_position":{"unbonding_duration":31536000}}`,
			`{"withdraw":{}}`,
		},
		"white-whale-fee-distributor": {
			`{"claim":{}}`,
		},
		"white-whale-lair": {
			`{"unbond":{"asset":{"info":{"native_token":{"denom":"ibc/B3F639855EE7478750CC8F82072307ED6E131A8EFF20345E1D136B50C4E5EC36"}},"amount":"386503030"}}}`,
			`{"withdraw":{"denom":"ibc/B3F639855EE7478750CC8F82072307ED6E131A8EFF20345E1D136B50C4E5EC36"}}`,
		},
		"enterprise-funds-distributor": {
			fmt.Sprintf(`{"claim_rewards":{"user":%q,"native_denoms":["uluna"],"cw20_assets":[%q]}}`, sender, token),
			fmt.Sprintf(`{"claim_rewards":{"user":%q,"native_denoms":[],"cw20_assets":[]}}`, sender),
		},
		"enterprise-token-staking": {
			`{"unstake":{"amount":"700000000"}}`,
			`{"claim":{}}`,
			fmt.Sprintf(`{"claim":{"user":%q}}`, sender),
		},
		"capa-overseer": {
			fmt.Sprintf(`{"unlock_collateral":{"collaterals":[[%q,"2600000"]]}}`, token),
		},
		"capa-custody": {
			`{"withdraw_collateral":{}}`,
			`{"withdraw_collateral":{"amount":"2600000"}}`,
		},
		"capa-crystal-rewards": {
			`{"claim":{}}`,
		},
		"cw721": {
			fmt.Sprintf(`{"transfer_nft":{"recipient":%q,"token_id":"x"}}`, rec),
			fmt.Sprintf(`{"revoke":{"spender":%q,"token_id":"x"}}`, oth),
			fmt.Sprintf(`{"revoke_all":{"operator":%q}}`, oth),
		},
	}
	require.Len(t, allowed, len(exitKinds))
	for _, kind := range slices.Sorted(maps.Keys(allowed)) {
		bodies := allowed[kind]
		for _, body := range bodies {
			t.Run("allowed "+kind+" "+body, func(t *testing.T) {
				require.NoError(t, check(contractOf[kind], body, nil))
			})
		}
		// every message of the kind is covered above
		for _, name := range slices.Sorted(maps.Keys(exitKinds[kind])) {
			found := false
			for _, body := range bodies {
				found = found || strings.HasPrefix(body, `{"`+name+`"`)
			}
			require.True(t, found, "%s %s", kind, name)
		}
	}
	for _, body := range []string{
		fmt.Sprintf(`{"transfer":{"recipient":%q,"amount":"1"}}`, rec),
		fmt.Sprintf(`{"decrease_allowance":{"spender":%q,"amount":"1"}}`, oth),
	} {
		t.Run("allowed cw20 "+body, func(t *testing.T) {
			require.NoError(t, check(token, body, nil))
		})
	}

	for _, tc := range []struct {
		name, contract, body string
		funds                sdk.Coins
		want                 string
	}{
		{"unstake to another address", ve3, fmt.Sprintf(`{"unstake":{"asset":%s,"recipient":%q}}`, asset, oth), nil, "may only be the wallet"},
		{"unstake to the recovery address", ve3, fmt.Sprintf(`{"unstake":{"asset":%s,"recipient":%q}}`, asset, rec), nil, "may only be the wallet"},
		{"unstake to the contract", ve3, fmt.Sprintf(`{"unstake":{"asset":%s,"recipient":%q}}`, asset, ve3), nil, "may only be the wallet"},
		{"unstake recipient empty", ve3, fmt.Sprintf(`{"unstake":{"asset":%s,"recipient":""}}`, asset), nil, "may only be the wallet"},
		{"unstake recipient not a string", ve3, fmt.Sprintf(`{"unstake":{"asset":%s,"recipient":[%q]}}`, asset, sender), nil, "must be an address"},
		{"unstake missing asset", ve3, `{"unstake":{}}`, nil, "field asset is required"},
		{"unstake native asset", ve3, `{"unstake":{"asset":{"amount":"1","info":{"native":"uluna"}}}}`, nil, "requires a CW20 asset"},
		{"unstake zero amount", ve3, fmt.Sprintf(`{"unstake":{"asset":{"amount":"0","info":{"cw20":%q}}}}`, token), nil, "requires a CW20 asset"},
		{"unstake numeric amount", ve3, fmt.Sprintf(`{"unstake":{"asset":{"amount":1,"info":{"cw20":%q}}}}`, token), nil, "requires a CW20 asset"},
		{"unstake amount above 128 bits", ve3, fmt.Sprintf(`{"unstake":{"asset":{"amount":"340282366920938463463374607431768211456","info":{"cw20":%q}}}}`, token), nil, "requires a CW20 asset"},
		{"unstake invalid token", ve3, `{"unstake":{"asset":{"amount":"1","info":{"cw20":"terra1invalid"}}}}`, nil, "requires a CW20 asset"},
		{"unstake extra asset field", ve3, fmt.Sprintf(`{"unstake":{"asset":{"amount":"1","info":{"cw20":%q},"x":1}}}`, token), nil, "requires a CW20 asset"},
		{"unstake extra field", ve3, fmt.Sprintf(`{"unstake":{"asset":%s,"receiver":%q}}`, asset, oth), nil, "is not allowed"},
		{"claim to another address", ve3, fmt.Sprintf(`{"claim_rewards":{"recipient":%q}}`, oth), nil, "is not allowed"},
		{"claim of selected assets", ve3, `{"claim_rewards":{"assets":[]}}`, nil, "is not allowed"},
		{"stake through receive", ve3, `{"receive":{"sender":"x","amount":"1","msg":"e30="}}`, nil, "not an exit message"},
		{"stake native", ve3, `{"stake":{}}`, nil, "not an exit message"},
		{"update rewards", ve3, `{"update_rewards":{}}`, nil, "not an exit message"},
		{"key in another case", ve3, `{"Claim_rewards":{}}`, nil, "not an exit message"},
		{"two top-level keys", ve3, fmt.Sprintf(`{"claim_rewards":{},"unstake":{"asset":%s}}`, asset), nil, "exactly one key"},
		{"duplicate top-level key", ve3, `{"claim_rewards":{},"claim_rewards":{}}`, nil, "duplicate"},
		{"duplicate field", ve3, fmt.Sprintf(`{"unstake":{"asset":%s,"recipient":%q,"recipient":%q}}`, asset, sender, oth), nil, "duplicate"},
		{"trailing data", ve3, `{"claim_rewards":{}} {}`, nil, "trailing"},
		{"body not an object", ve3, `{"claim_rewards":null}`, nil, "must hold an object"},
		{"message not an object", ve3, `["claim_rewards"]`, nil, "exactly one key"},
		{"empty message", ve3, `{}`, nil, "exactly one key"},
		{"funds attached", ve3, `{"claim_rewards":{}}`, sdk.NewCoins(sdk.NewInt64Coin("uluna", 1)), "with funds"},
		{"ve3 exit on a cw20 code", token, `{"claim_rewards":{}}`, nil, "is not allowed"},
		{"cw20 transfer elsewhere", token, fmt.Sprintf(`{"transfer":{"recipient":%q,"amount":"1"}}`, oth), nil, "recovery address"},
		{"cw20 send", token, fmt.Sprintf(`{"send":{"contract":%q,"amount":"1","msg":""}}`, rec), nil, "is not allowed"},
		{"cw20 burn", token, `{"burn":{"amount":"1"}}`, nil, "is not allowed"},
		{"cw20 increase allowance", token, fmt.Sprintf(`{"increase_allowance":{"spender":%q,"amount":"1"}}`, oth), nil, "is not allowed"},
		{"cw20 transfer on the ve3 code", ve3, fmt.Sprintf(`{"transfer":{"recipient":%q,"amount":"1"}}`, rec), nil, "not an exit message"},
		{"cw20 transfer with funds", token, fmt.Sprintf(`{"transfer":{"recipient":%q,"amount":"1"}}`, rec), sdk.NewCoins(sdk.NewInt64Coin("uluna", 1)), "with funds"},
		{"gauge rebase to another address", contractOf["ve3-asset-gauge"], fmt.Sprintf(`{"claim_rebase":{"recipient":%q}}`, oth), nil, "may only be the wallet"},
		{"gauge rebase to the recovery address", contractOf["ve3-asset-gauge"], fmt.Sprintf(`{"claim_rebase":{"recipient":%q}}`, rec), nil, "may only be the wallet"},
		{"gauge vote", contractOf["ve3-asset-gauge"], `{"vote":{"gauge":"x","votes":[]}}`, nil, "not an exit message"},
		{"escrow lock to another address", contractOf["ve3-voting-escrow"], fmt.Sprintf(`{"transfer_nft":{"recipient":%q,"token_id":"1"}}`, oth), nil, "must be the recovery address"},
		{"escrow lock to the wallet", contractOf["ve3-voting-escrow"], fmt.Sprintf(`{"transfer_nft":{"recipient":%q,"token_id":"1"}}`, sender), nil, "must be the recovery address"},
		{"escrow lock without recipient", contractOf["ve3-voting-escrow"], `{"transfer_nft":{"token_id":"1"}}`, nil, "field recipient is required"},
		{"escrow lock sent to a contract", contractOf["ve3-voting-escrow"], fmt.Sprintf(`{"send_nft":{"contract":%q,"token_id":"1","msg":"e30="}}`, rec), nil, "not an exit message"},
		{"escrow approve", contractOf["ve3-voting-escrow"], fmt.Sprintf(`{"approve":{"spender":%q,"token_id":"1"}}`, oth), nil, "not an exit message"},
		{"escrow split to another address", contractOf["ve3-voting-escrow"], fmt.Sprintf(`{"split_lock":{"token_id":"1","amount":"1","recipient":%q}}`, oth), nil, "not an exit message"},
		{"escrow withdraw with recipient", contractOf["ve3-voting-escrow"], fmt.Sprintf(`{"withdraw":{"token_id":"1","recipient":%q}}`, oth), nil, "is not allowed"},
		{"escrow withdraw numeric id", contractOf["ve3-voting-escrow"], `{"withdraw":{"token_id":1}}`, nil, "must be a non-empty string"},
		{"escrow withdraw empty id", contractOf["ve3-voting-escrow"], `{"withdraw":{"token_id":""}}`, nil, "must be a non-empty string"},
		{"escrow revoke invalid spender", contractOf["ve3-voting-escrow"], `{"revoke":{"spender":"x","token_id":"1"}}`, nil, "must be an address"},
		{"ampROAR withdraw with field", contractOf["eris-voting-escrow"], fmt.Sprintf(`{"withdraw":{"recipient":%q}}`, oth), nil, "is not allowed"},
		{"ampROAR extend", contractOf["eris-voting-escrow"], `{"extend_lock_time":{"time":1}}`, nil, "not an exit message"},
		{"nft to another address", contractOf["cw721"], fmt.Sprintf(`{"transfer_nft":{"recipient":%q,"token_id":"x"}}`, oth), nil, "must be the recovery address"},
		{"nft recipient invalid", contractOf["cw721"], `{"transfer_nft":{"recipient":"x","token_id":"x"}}`, nil, "must be the recovery address"},
		{"nft send", contractOf["cw721"], fmt.Sprintf(`{"send_nft":{"contract":%q,"token_id":"x","msg":"e30="}}`, rec), nil, "not an exit message"},
		{"nft approve", contractOf["cw721"], fmt.Sprintf(`{"approve":{"spender":%q,"token_id":"x"}}`, oth), nil, "not an exit message"},
		{"nft approve all", contractOf["cw721"], fmt.Sprintf(`{"approve_all":{"operator":%q}}`, oth), nil, "not an exit message"},
		{"nft burn", contractOf["cw721"], `{"burn":{"token_id":"x"}}`, nil, "not an exit message"},
		{"nft transfer extra field", contractOf["cw721"], fmt.Sprintf(`{"transfer_nft":{"recipient":%q,"token_id":"x","memo":"y"}}`, rec), nil, "is not allowed"},
		{"nft token id too long", contractOf["cw721"], fmt.Sprintf(`{"transfer_nft":{"recipient":%q,"token_id":%q}}`, rec, strings.Repeat("x", 257)), nil, "must be a non-empty string"},
		{"incentive position for another receiver", contractOf["white-whale-incentive"], fmt.Sprintf(`{"open_position":{"unbonding_duration":86400,"receiver":%q}}`, oth), nil, "not an exit message"},
		{"incentive close with string duration", contractOf["white-whale-incentive"], `{"close_position":{"unbonding_duration":"86400"}}`, nil, "must be an integer"},
		{"incentive close with negative duration", contractOf["white-whale-incentive"], `{"close_position":{"unbonding_duration":-1}}`, nil, "must be an integer"},
		{"incentive close with fractional duration", contractOf["white-whale-incentive"], `{"close_position":{"unbonding_duration":1.5}}`, nil, "must be an integer"},
		{"incentive close with duration above 64 bits", contractOf["white-whale-incentive"], `{"close_position":{"unbonding_duration":18446744073709551616}}`, nil, "must be an integer"},
		{"fee distributor new epoch", contractOf["white-whale-fee-distributor"], `{"new_epoch":{}}`, nil, "not an exit message"},
		{"lair bond", contractOf["white-whale-lair"], `{"bond":{"asset":{"info":{"native_token":{"denom":"x"}},"amount":"1"}}}`, nil, "not an exit message"},
		{"lair unbond token asset", contractOf["white-whale-lair"], fmt.Sprintf(`{"unbond":{"asset":{"info":{"token":{"contract_addr":%q}},"amount":"1"}}}`, token), nil, "requires a native asset"},
		{"lair unbond zero", contractOf["white-whale-lair"], `{"unbond":{"asset":{"info":{"native_token":{"denom":"x"}},"amount":"0"}}}`, nil, "requires a native asset"},
		{"lair unbond extra asset field", contractOf["white-whale-lair"], `{"unbond":{"asset":{"info":{"native_token":{"denom":"x","y":1}},"amount":"1"}}}`, nil, "requires a native asset"},
		{"lair unbond without asset", contractOf["white-whale-lair"], `{"unbond":{}}`, nil, "field asset is required"},
		{"lair withdraw empty denom", contractOf["white-whale-lair"], `{"withdraw":{"denom":""}}`, nil, "must be a non-empty string"},
		{"enterprise rewards of another user", contractOf["enterprise-funds-distributor"], fmt.Sprintf(`{"claim_rewards":{"user":%q,"native_denoms":[],"cw20_assets":[]}}`, oth), nil, "may only be the wallet"},
		{"enterprise rewards to the recovery address", contractOf["enterprise-funds-distributor"], fmt.Sprintf(`{"claim_rewards":{"user":%q,"native_denoms":[],"cw20_assets":[]}}`, rec), nil, "may only be the wallet"},
		{"enterprise rewards denoms not strings", contractOf["enterprise-funds-distributor"], fmt.Sprintf(`{"claim_rewards":{"user":%q,"native_denoms":[1],"cw20_assets":[]}}`, sender), nil, "non-empty strings"},
		{"enterprise rewards too many denoms", contractOf["enterprise-funds-distributor"], fmt.Sprintf(`{"claim_rewards":{"user":%q,"native_denoms":[%s"x"],"cw20_assets":[]}}`, sender, strings.Repeat(`"x",`, 64)), nil, "at most 64"},
		{"enterprise claim for another user", contractOf["enterprise-token-staking"], fmt.Sprintf(`{"claim":{"user":%q}}`, oth), nil, "may only be the wallet"},
		{"enterprise unstake zero", contractOf["enterprise-token-staking"], `{"unstake":{"amount":"0"}}`, nil, "positive integer"},
		{"enterprise unstake leading sign", contractOf["enterprise-token-staking"], `{"unstake":{"amount":"+1"}}`, nil, "positive integer"},
		{"capa lock", contractOf["capa-overseer"], fmt.Sprintf(`{"lock_collateral":{"collaterals":[[%q,"1"]]}}`, token), nil, "not an exit message"},
		{"capa unlock empty", contractOf["capa-overseer"], `{"unlock_collateral":{"collaterals":[]}}`, nil, "collaterals"},
		{"capa unlock bad pair", contractOf["capa-overseer"], fmt.Sprintf(`{"unlock_collateral":{"collaterals":[[%q]]}}`, token), nil, "pairs"},
		{"capa unlock bad token", contractOf["capa-overseer"], `{"unlock_collateral":{"collaterals":[["x","1"]]}}`, nil, "pairs"},
		{"capa custody deposit", contractOf["capa-custody"], fmt.Sprintf(`{"receive":{"sender":%q,"amount":"1","msg":"e30="}}`, oth), nil, "not an exit message"},
		{"crystal admin withdraw", contractOf["capa-crystal-rewards"], fmt.Sprintf(`{"admin_withdraw":{"amount":"1","recipient":%q}}`, oth), nil, "not an exit message"},
		{"crystal claim with field", contractOf["capa-crystal-rewards"], fmt.Sprintf(`{"claim":{"recipient":%q}}`, oth), nil, "is not allowed"},
		{"generator deposit", contractOf["astroport-generator"], fmt.Sprintf(`{"deposit":{"recipient":%q}}`, oth), nil, "not an exit message"},
		{"generator withdraw with recipient", contractOf["astroport-generator"], fmt.Sprintf(`{"withdraw":{"lp_token":%q,"amount":"1","recipient":%q}}`, token, oth), nil, "is not allowed"},
		{"generator withdraw zero", contractOf["astroport-generator"], fmt.Sprintf(`{"withdraw":{"lp_token":%q,"amount":"0"}}`, token), nil, "positive integer"},
		{"generator claim lp not a list", contractOf["astroport-generator"], fmt.Sprintf(`{"claim_rewards":{"lp_tokens":%q}}`, token), nil, "list"},
		{"generator emergency withdraw", contractOf["astroport-generator"], fmt.Sprintf(`{"emergency_withdraw":{"lp_token":%q}}`, token), nil, "not an exit message"},
		{"incentives deposit", contractOf["astroport-incentives"], fmt.Sprintf(`{"deposit":{"recipient":%q}}`, oth), nil, "not an exit message"},
		{"incentives claim for another", contractOf["astroport-incentives"], fmt.Sprintf(`{"claim_rewards":{"lp_tokens":[],"receiver":%q}}`, oth), nil, "is not allowed"},
		{"yastro transfer elsewhere", contractOf["astroport-yastro"], fmt.Sprintf(`{"transfer":{"recipient":%q,"amount":"1"}}`, oth), nil, "must be the recovery address"},
		{"yastro send", contractOf["astroport-yastro"], fmt.Sprintf(`{"send":{"contract":%q,"amount":"1","msg":"e30="}}`, rec), nil, "not an exit message"},
		{"yastro claim to another address", contractOf["astroport-yastro"], fmt.Sprintf(`{"claim":{"recipient":%q}}`, oth), nil, "may only be the wallet"},
		{"yastro claim for", contractOf["astroport-yastro"], fmt.Sprintf(`{"claim_for":{"address":%q}}`, sender), nil, "not an exit message"},
		{"yastro set claim for", contractOf["astroport-yastro"], `{"set_claim_for":{"enabled":true}}`, nil, "not an exit message"},
		{"yastro allowance with expiry", contractOf["astroport-yastro"], fmt.Sprintf(`{"decrease_allowance":{"spender":%q,"amount":"1","expires":{"never":{}}}}`, oth), nil, "must be absent"},
		{"yastro increase allowance", contractOf["astroport-yastro"], fmt.Sprintf(`{"increase_allowance":{"spender":%q,"amount":"1"}}`, oth), nil, "not an exit message"},
		{"yastro stake", contractOf["astroport-yastro"], fmt.Sprintf(`{"stake":{"recipient":%q}}`, oth), nil, "not an exit message"},
		{"dao rewards id as string", contractOf["dao-rewards-distributor"], `{"claim":{"id":"1"}}`, nil, "must be an integer"},
		{"dao rewards fund", contractOf["dao-rewards-distributor"], `{"fund_latest":{}}`, nil, "not an exit message"},
		{"dao nft stake hook", contractOf["dao-voting-cw721-staked"], `{"receive_nft":{"sender":"x","token_id":"1","msg":"e30="}}`, nil, "not an exit message"},
		{"dao nft unstake ids not strings", contractOf["dao-voting-cw721-staked"], `{"unstake":{"token_ids":[1]}}`, nil, "non-empty strings"},
		{"unknown code", mustString(t, unknown), `{"claim_rewards":{}}`, nil, "is not allowed"},
		{"cw20 transfer on an unknown code", mustString(t, unknown), fmt.Sprintf(`{"transfer":{"recipient":%q,"amount":"1"}}`, rec), nil, "is not allowed"},
		{"no contract at the address", noContract, `{"claim_rewards":{}}`, nil, "is not allowed"},
		{"invalid contract address", "terra1invalid", `{"claim_rewards":{}}`, nil, "is not allowed"},
	} {
		t.Run("refused "+tc.name, func(t *testing.T) {
			err := check(tc.contract, tc.body, tc.funds)
			require.ErrorIs(t, err, ErrLocked)
			require.ErrorContains(t, err, tc.want)
		})
	}

	t.Run("migrated contract with an unapproved checksum", func(t *testing.T) {
		addr, err := ac.StringToBytes(ve3)
		require.NoError(t, err)
		id := wasm.contracts[string(addr)]
		wasm.contracts[string(addr)] = 99
		defer func() { wasm.contracts[string(addr)] = id }()
		err = check(ve3, `{"claim_rewards":{}}`, nil)
		require.ErrorIs(t, err, ErrLocked)
		require.ErrorContains(t, err, "is not allowed")
	})
	t.Run("no wasm reader", func(t *testing.T) {
		bare := New(ChainID, cfg, nil, ac, nil, nil, nil)
		m := &wasmtypes.MsgExecuteContract{Sender: sender, Contract: ve3, Msg: []byte(`{"claim_rewards":{}}`)}
		require.Error(t, bare.Rules.Check(cfg, sdk.Context{}, sdk.MsgTypeURL(m), m, listed))
	})
	t.Run("sender is not the signer", func(t *testing.T) {
		m := &wasmtypes.MsgExecuteContract{Sender: oth, Contract: ve3, Msg: []byte(`{"claim_rewards":{}}`)}
		require.ErrorContains(t, l.Rules.Check(cfg, sdk.Context{}, sdk.MsgTypeURL(m), m, listed), "is not the signer")
	})
}

func TestPhoenixTLAExits(t *testing.T) {
	cfg := productionFixture(t)
	sender := mustString(t, cfg.Listed()[0])
	recovery := mustString(t, cfg.Recovery())
	staking := bytes.Repeat([]byte{1}, 32)
	gauge := bytes.Repeat([]byte{2}, 32)
	escrow := bytes.Repeat([]byte{4}, 32)
	escrowHash, err := hex.DecodeString("35fb6b70d887e3b6081758a10bf98f9bfd7f93bfea42adbdfa0b41ea59d8d4bb")
	require.NoError(t, err)
	stakingHash, err := hex.DecodeString("814ad478aa883d23ba5effc9591ad683d31db329a645972001c0d426eeb31ee2")
	require.NoError(t, err)
	gaugeHash, err := hex.DecodeString("3c7ccde810e6670e8453305b5db06cdc5939406f5fdeb5e748a9dd170a74cc7e")
	require.NoError(t, err)
	wasm := fakeWasm{
		contracts: map[string]uint64{string(staking): 4038, string(gauge): 3436, string(escrow): 3694},
		codes:     map[uint64][]byte{4038: stakingHash, 3436: gaugeHash, 3694: escrowHash},
	}
	ctx := sdk.Context{}.WithChainID(ChainID).WithContext(context.Background()).WithBlockHeight(25000000)
	token := mustString(t, bytes.Repeat([]byte{3}, 32))
	asset := fmt.Sprintf(`{"amount":"1","info":{"cw20":%q}}`, token)
	for _, tc := range []struct {
		name     string
		contract []byte
		body     string
		refusal  string
	}{
		{"unstake", staking, fmt.Sprintf(`{"unstake":{"asset":%s}}`, asset), ""},
		{"unstake null", staking, fmt.Sprintf(`{"unstake":{"asset":%s,"recipient":null}}`, asset), ""},
		{"unstake self", staking, fmt.Sprintf(`{"unstake":{"asset":%s,"recipient":%q}}`, asset, sender), ""},
		{"unstake other", staking, fmt.Sprintf(`{"unstake":{"asset":%s,"recipient":%q}}`, asset, recovery), "may only be the wallet"},
		{"rewards", staking, `{"claim_rewards":{}}`, ""},
		{"rewards other", staking, fmt.Sprintf(`{"claim_rewards":{"recipient":%q}}`, recovery), "is not allowed"},
		{"rebase", gauge, `{"claim_rebase":{}}`, ""},
		{"rebase other", gauge, fmt.Sprintf(`{"claim_rebase":{"recipient":%q}}`, recovery), "may only be the wallet"},
		{"withdraw", escrow, `{"withdraw":{"token_id":"1"}}`, ""},
		{"withdraw recipient", escrow, fmt.Sprintf(`{"withdraw":{"token_id":"1","recipient":%q}}`, recovery), "is not allowed"},
		{"transfer to recovery", escrow, fmt.Sprintf(`{"transfer_nft":{"token_id":"1","recipient":%q}}`, recovery), ""},
		{"transfer to signer", escrow, fmt.Sprintf(`{"transfer_nft":{"token_id":"1","recipient":%q}}`, sender), "must be the recovery address"},
		{"revoke", escrow, fmt.Sprintf(`{"revoke":{"token_id":"1","spender":%q}}`, recovery), ""},
		{"revoke all", escrow, fmt.Sprintf(`{"revoke_all":{"operator":%q}}`, recovery), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inner := &innerWasm{}
			server := WasmMsgServer{MsgServer: inner, L: New(ChainID, cfg, nil, ac, nil, wasm, nil)}
			msg := &wasmtypes.MsgExecuteContract{Sender: sender, Contract: mustString(t, tc.contract), Msg: []byte(tc.body)}
			_, err := server.ExecuteContract(ctx, msg)
			if tc.refusal != "" {
				require.ErrorIs(t, err, ErrLocked)
				require.ErrorContains(t, err, tc.refusal)
				require.Zero(t, inner.executes)
				return
			}
			require.NoError(t, err)
			require.Equal(t, 1, inner.executes)
		})
	}
}

// TestProductionExitCatalog checks that the embedded manifest registers
// exactly the verified code checksums of the catalog with their kinds (code
// ids on phoenix-1 in the comments).
func TestProductionExitCatalog(t *testing.T) {
	cfg := productionFixture(t)
	want := map[string]string{
		"0c9ebf441815e6f75df8ebd2d10f41e0e7bc53972794b3f2f2c133eb9f79f904": "astroport-incentives",         // code 4054
		"0eea32e375f054708ff07d1ea26021e68034f4be47565a200f3f68244a9d06c3": "cw20",                         // code 4
		"102b5c64c14b85ae1371ea80559fc02e2d68b9d8d63c7ecd6bb9c3ed771423f0": "cw721",                        // code 1589
		"15c87b1d120b3d92088e266cc75f75452b7f8a119c298632a2d2647e42e7520a": "cw20",                         // code 27
		"1a21357c83e9916a09f893c053dc7e936346ea8ca3c126e93f4a4cd18d7b4d84": "cw721",                        // code 268
		"1a498d05ca56d3e48d3bc6a87796b5a57277961a0532b16f297b8c2f7a711415": "cw20",                         // code 376
		"1b5ca4004c4e2ef8596a7b6007aa0dd55d161331c0943f6fa149f61f77c704ae": "ve3-asset-staking",            // code 4092
		"2199e6faae7ade9cf514d4a2fe2a403cd8bfc3972e97c32ffc9d80783e26a35a": "capa-crystal-rewards",         // code 3841
		"2515a4c5ee20b0c8b655fcfe664b583242b82aac1ef85c9295694223a5347ed1": "cw20",                         // code 12
		"28d09ad252293efb2d0f2bb9e7cb0a742dddc9b9f99e116af48edb26a6c91efa": "cw721",                        // code 133
		"29ce9530cfdd913bf49ddeb5c488fdc4d08ddab8c3bf0c117996f6e269fbce17": "cw20",                         // code 726
		"2c262d18911f4cc10fe68f7ac7f61fff34d9990a1909c1f2a055618859595d1d": "cw20",                         // code 859
		"2cd72f11eeefd39d84a8fd09d165e5aac0a805de361d6aff1830f1b5352f7bcb": "cw20",                         // code 488
		"31627da14476b4a1ae291a0281f62d0e01d55eb6ac1f0b9dd744dc78b9626036": "white-whale-lair",             // code 2827
		"382d49bff684e18bdacc46783fedc9315e323e7fd9b30791fb961c485fd40cd0": "enterprise-token-staking",     // code 3092
		"35fb6b70d887e3b6081758a10bf98f9bfd7f93bfea42adbdfa0b41ea59d8d4bb": "ve3-voting-escrow",            // code 3694
		"3c7ccde810e6670e8453305b5db06cdc5939406f5fdeb5e748a9dd170a74cc7e": "ve3-asset-gauge",              // code 3436
		"4710636393ee3732a541cf87ebfeb58aa7391469e72b3b5ee96e4d8b5d51e45b": "enterprise-token-staking",     // code 2693
		"4b05ab17cdd523c688f49922a4157f3438d2feff5e42643f1e219b812ad51835": "capa-overseer",                // code 1431
		"4d2cd21bec825c0d2e106cf3fb4a8671778b5bd592611e87cb9bf51f83256057": "enterprise-funds-distributor", // code 3091
		"4f66296991991d003a6802b276651571799d4d2eeedbbee243de08a967899e72": "eris-voting-escrow",           // code 2686
		"5d56bd8834fadfabda95e3d18f8d03a4a06966e7e4e4cfb83174dc0d0ee05a1e": "white-whale-incentive",        // code 3550
		"75d3d58869149f7fecdf8d31bd56f897a288460567c5329e5167a13de3061a3c": "ve3-asset-gauge",              // code 4091
		"7b57fe7a4ef418a7be7d3bb7bfbba3d9a258dff25bce62fe4e4df558be33aa14": "cw20",                         // code 69
		"7d6db4e68b83c26a73d299c3be480d80e24ec02fe032ffe537cf311ad16f5b3c": "cw20",                         // code 241
		"7ee93043e8877d7982a8a33ea382cda03dc1db6b4f064a22dabfe643c028cf8e": "cw20",                         // code 370
		"814ad478aa883d23ba5effc9591ad683d31db329a645972001c0d426eeb31ee2": "ve3-asset-staking",            // code 4038
		"976464b21b2fcc9e3ce54c3254fffb15213e5836b8616f6a6cf7ffbf0fc05b33": "cw721",                        // code 128
		"9c6bb4da6c39f888080c43fbd102bf0728a4604e3c01db6169539e897dc27e1e": "cw721",                        // code 2981
		"a06f7fbc4016f323f915395a893a42b822ad8d1c2f81a43cb906a4b287195bb0": "cw721",                        // code 1834
		"a9ae0179e1017ef06b4e26cb084e8d3f3b86fc8d44799937efadee7a45a5d672": "cw721",                        // code 2629
		"aca60597aef8f4f26020ae2cb4d5e6a56bfb51d5fee2b711e946862b825486ef": "cw20",                         // code 148
		"ad46f6e8fd7d73bb53fc0be4a820dc6c2af6876def7a93c798dc22161d3fed5c": "astroport-yastro",             // code 4055
		"adee26401f62fa49e1119e2f42d68e816a4989f6d1d8f948f82d6e04657e04c9": "cw20",                         // code 73
		"b90930ff0f09546ff6b89e3e563f272451c945d376d8be5658bd8de93ba7ede2": "astroport-generator",          // code 1715
		"ba81e10d053814f1dfbb92f20f77ce1cccf64b27b639db9e2afa8ab5d6ea3cf7": "cw721",                        // code 3815
		"ba94f468d04bcb1515d28fff280410e46986a1a515b687fbedd17265c83c7158": "dao-voting-cw721-staked",      // code 3193
		"c1f6f8c04b293569611daacfbcb22b3383cd0a039ca489e90f05c95161ce5280": "cw20",                         // code 1220
		"c33e33da519b667a4fa0e548484cc425686fa8efacb1b169b19f2ae06b38f75a": "cw20",                         // code 163
		"c61231b2e3bf34420805a53dee4091ecad000bfa94fbf3c66265fba41eca77b3": "cw721",                        // code 1016
		"c80d675cf356edf5b88c8d3fc78d13f0451309502b300d3850b8a596b54c31b1": "white-whale-fee-distributor",  // code 2815
		"d0e006eda0fe9d47e9b4848a0e749925b2a7bc679915291ede9cbcd15b2346ca": "dao-rewards-distributor",      // code 3191
		"d82b2fc7060ac26ac973016b7d453393d92aae9e8d20b4c7daac02a5ff709546": "cw20",                         // code 464
		"db366741dcbad5f2e4933cda49133cd2a11fdb32b08c67cb1d22379bd392448e": "cw20",                         // code 319
		"dba30bcea6d5997c00a7922b475e42f172e72b8ef6ad522c09bc1868bc6caff4": "cw20",                         // code 25
		"dc49524ac6e479d6b10cc0681c60dea5d7d6a1a81c136c0d7090616a2babf758": "ve3-voting-escrow",            // code 4095
		"e0bf768b31483f37fe54a0fd837c7eca2dc728ea7742e809ad12c8fc161adfa1": "cw721",                        // code 2564
		"e0cf5519211615faa1673d49b2c289318273f028394710c3d9235392a9dcc134": "capa-custody",                 // code 1231
		"ebe9f75de629dad59c4dcce2e730485439c99774c3ac8543dc9d6b32de4dd1b4": "enterprise-funds-distributor", // code 2692
		"eef650207172dfd7ecc4848c8d16fdb5f9010e169b5e2468908275c4da11c2da": "cw20",                         // code 353
		"f9bb961bc525c0fa948ea59ad0597d20dc65cd66573e966e2b2c50353ee7dca8": "cw20",                         // code 88
		"fcb281deb400263469d408fc30f6cf17bf831b2b921e9b1546cfec95528e8676": "cw20",                         // codes 706, 1317
	}
	require.Equal(t, len(want), cfg.ExitCodeCount())
	for _, checksum := range slices.Sorted(maps.Keys(want)) {
		sum, err := hex.DecodeString(checksum)
		require.NoError(t, err)
		kind, ok := cfg.ExitKind(sum)
		require.True(t, ok, checksum)
		require.Equal(t, want[checksum], kind, checksum)
	}
	// every kind of the catalog is used
	used := map[string]bool{}
	for _, kind := range slices.Sorted(maps.Values(want)) {
		used[kind] = true
	}
	for _, kind := range ExitKindNames() {
		require.True(t, used[kind], kind)
	}
}

// TestDelegatedRewards checks the withdraw_rewards check for any sender.
func TestDelegatedRewards(t *testing.T) {
	listed := bytes.Repeat([]byte{1}, core.AddrLen)
	recovery := bytes.Repeat([]byte{2}, core.AddrLen)
	payer := bytes.Repeat([]byte{3}, core.AddrLen)
	cfg, err := core.NewConfig([][]byte{listed}, recovery, [][]byte{payer}, 2, 1000)
	require.NoError(t, err)
	l := New(ChainID, cfg, nil, ac, nil, nil, nil)
	owner, rec := mustString(t, listed), mustString(t, recovery)
	delegate := mustString(t, bytes.Repeat([]byte{5}, core.AddrLen))
	for _, tc := range []struct {
		name, body string
		denied     bool
	}{
		{"to the delegate", fmt.Sprintf(`{"withdraw_rewards":{"owner":%q,"receiver":%q}}`, owner, delegate), true},
		{"receiver absent", fmt.Sprintf(`{"withdraw_rewards":{"owner":%q}}`, owner), true},
		{"receiver null", fmt.Sprintf(`{"withdraw_rewards":{"owner":%q,"receiver":null}}`, owner), true},
		{"receiver invalid", fmt.Sprintf(`{"withdraw_rewards":{"owner":%q,"receiver":"x"}}`, owner), true},
		{"owner in upper case", fmt.Sprintf(`{"withdraw_rewards":{"owner":%q,"receiver":%q}}`, strings.ToUpper(owner), delegate), true},
		{"next to another key", fmt.Sprintf(`{"other":{},"withdraw_rewards":{"owner":%q}}`, owner), true},
		{"to the recovery address", fmt.Sprintf(`{"withdraw_rewards":{"owner":%q,"receiver":%q}}`, owner, rec), true},
		{"to the owner", fmt.Sprintf(`{"withdraw_rewards":{"owner":%q,"receiver":%q}}`, owner, owner), true},
		{"unlisted owner", fmt.Sprintf(`{"withdraw_rewards":{"owner":%q,"receiver":%q}}`, delegate, delegate), false},
		{"no owner", `{"withdraw_rewards":{}}`, false},
		{"owner not a string", fmt.Sprintf(`{"withdraw_rewards":{"owner":[%q]}}`, owner), false},
		{"body not an object", `{"withdraw_rewards":"x"}`, false},
		{"other message", fmt.Sprintf(`{"claim":{"owner":%q}}`, owner), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &wasmtypes.MsgExecuteContract{Sender: delegate, Contract: delegate, Msg: []byte(tc.body)}
			err := l.checkSpends(m)
			if tc.denied {
				require.ErrorIs(t, err, ErrLocked)
				require.ErrorContains(t, err, "withdraw_rewards of a listed owner")
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func mustString(t *testing.T, b []byte) string {
	t.Helper()
	s, err := ac.BytesToString(b)
	require.NoError(t, err)
	return s
}

// innerWasm counts the contract executes that reach it.
type innerWasm struct {
	wasmtypes.MsgServer
	executes int
}

func (s *innerWasm) ExecuteContract(context.Context, *wasmtypes.MsgExecuteContract) (*wasmtypes.MsgExecuteContractResponse, error) {
	s.executes++
	return &wasmtypes.MsgExecuteContractResponse{}, nil
}

// TestWasmMsgServerChecksCurrentCode checks that WasmMsgServer applies the
// contract exit rule of a listed sender to the code the contract runs when
// the execute runs, so a migration earlier in the transaction is seen.
func TestWasmMsgServerChecksCurrentCode(t *testing.T) {
	listed := bytes.Repeat([]byte{1}, core.AddrLen)
	recovery := bytes.Repeat([]byte{2}, core.AddrLen)
	payer := bytes.Repeat([]byte{3}, core.AddrLen)
	contract := bytes.Repeat([]byte{4}, 32)
	cfg, err := core.NewConfig([][]byte{listed}, recovery, [][]byte{payer}, 2, 1000)
	require.NoError(t, err)
	allowed := bytes.Repeat([]byte{1}, core.ChecksumLen)
	require.NoError(t, cfg.AddExitCode(allowed, "ve3-asset-staking"))
	wasm := fakeWasm{
		contracts: map[string]uint64{string(contract): 1},
		codes:     map[uint64][]byte{1: allowed, 2: bytes.Repeat([]byte{2}, core.ChecksumLen)},
	}
	inner := &innerWasm{}
	server := WasmMsgServer{MsgServer: inner, L: New(ChainID, cfg, nil, ac, nil, wasm, nil)}
	ctx := sdk.Context{}.WithChainID(ChainID).WithContext(context.Background()).WithBlockHeight(2)
	claim := &wasmtypes.MsgExecuteContract{Sender: mustString(t, listed), Contract: mustString(t, contract), Msg: []byte(`{"claim_rewards":{}}`)}

	_, err = server.ExecuteContract(ctx, claim)
	require.NoError(t, err)
	require.Equal(t, 1, inner.executes)

	// the contract now runs a code whose checksum is not in exit_codes
	wasm.contracts[string(contract)] = 2
	res, err := server.ExecuteContract(ctx, claim)
	require.ErrorIs(t, err, ErrLocked)
	require.ErrorContains(t, err, "contract code is not allowed")
	require.Nil(t, res)
	require.Equal(t, 1, inner.executes)
}
