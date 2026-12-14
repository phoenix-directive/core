package integration_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"cosmossdk.io/log/v2"
	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	abci "github.com/cometbft/cometbft/abci/types"
	"github.com/cometbft/cometbft/crypto/ed25519"
	tmproto "github.com/cometbft/cometbft/proto/tendermint/types"
	tmtypes "github.com/cometbft/cometbft/types"
	dbm "github.com/cosmos/cosmos-db"
	"github.com/cosmos/cosmos-sdk/baseapp"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	cryptotypes "github.com/cosmos/cosmos-sdk/crypto/types"
	simutil "github.com/cosmos/cosmos-sdk/testutil/sims"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
	"github.com/stretchr/testify/require"

	"github.com/terra-money/core/v2/app"
	"github.com/terra-money/core/v2/app/config"
	"github.com/terra-money/core/v2/app/params"
	"github.com/terra-money/core/v2/app/recoverylock"
	"github.com/terra-money/core/v2/app/recoverylock/core"
)

// exitCase is one catalog exit message of a kind: the approved body and
// refused bodies of the same message (other payees, other fields). Every
// case is also sent without the fee payer and with funds attached, which the
// lock refuses.
type exitCase struct {
	approved string
	refused  []string
}

// exitCases returns the cases of every catalog kind. contract is the
// address of the fixture contract of the kind, so it can stand in for a
// token or a pool address.
func exitCases(wallet, vault, other, contract string) map[string][]exitCase {
	asset := fmt.Sprintf(`{"amount":"1","info":{"cw20":%q}}`, contract)
	return map[string][]exitCase{
		"cw20": {
			{fmt.Sprintf(`{"transfer":{"recipient":%q,"amount":"1"}}`, vault), []string{
				fmt.Sprintf(`{"transfer":{"recipient":%q,"amount":"1"}}`, other),
				fmt.Sprintf(`{"send":{"contract":%q,"amount":"1","msg":"e30="}}`, vault),
				`{"burn":{"amount":"1"}}`,
			}},
			{fmt.Sprintf(`{"decrease_allowance":{"spender":%q,"amount":"1"}}`, other), []string{
				fmt.Sprintf(`{"increase_allowance":{"spender":%q,"amount":"1"}}`, other),
				fmt.Sprintf(`{"decrease_allowance":{"spender":%q,"amount":"1","expires":{"never":{}}}}`, other),
			}},
		},
		"cw721": {
			{fmt.Sprintf(`{"transfer_nft":{"recipient":%q,"token_id":"1"}}`, vault), []string{
				fmt.Sprintf(`{"transfer_nft":{"recipient":%q,"token_id":"1"}}`, other),
				fmt.Sprintf(`{"send_nft":{"contract":%q,"token_id":"1","msg":"e30="}}`, vault),
				fmt.Sprintf(`{"approve":{"spender":%q,"token_id":"1"}}`, other),
				`{"burn":{"token_id":"1"}}`,
			}},
			{fmt.Sprintf(`{"revoke":{"spender":%q,"token_id":"1"}}`, other), []string{
				fmt.Sprintf(`{"approve_all":{"operator":%q}}`, other),
			}},
			{fmt.Sprintf(`{"revoke_all":{"operator":%q}}`, other), nil},
		},
		"astroport-generator": {
			{fmt.Sprintf(`{"withdraw":{"lp_token":%q,"amount":"1"}}`, contract), []string{
				fmt.Sprintf(`{"withdraw":{"lp_token":%q,"amount":"1","recipient":%q}}`, contract, other),
				fmt.Sprintf(`{"emergency_withdraw":{"lp_token":%q}}`, contract),
			}},
			{fmt.Sprintf(`{"claim_rewards":{"lp_tokens":[%q]}}`, contract), []string{
				fmt.Sprintf(`{"deposit":{"recipient":%q}}`, other),
			}},
		},
		"astroport-incentives": {
			{fmt.Sprintf(`{"withdraw":{"lp_token":%q,"amount":"1"}}`, contract), []string{
				fmt.Sprintf(`{"withdraw":{"lp_token":%q,"amount":"1","recipient":%q}}`, contract, other),
			}},
			{fmt.Sprintf(`{"claim_rewards":{"lp_tokens":[%q]}}`, contract), []string{
				fmt.Sprintf(`{"deposit":{"recipient":%q}}`, other),
			}},
		},
		"astroport-yastro": {
			{fmt.Sprintf(`{"transfer":{"recipient":%q,"amount":"1"}}`, vault), []string{
				fmt.Sprintf(`{"transfer":{"recipient":%q,"amount":"1"}}`, other),
				fmt.Sprintf(`{"send":{"contract":%q,"amount":"1","msg":"e30="}}`, vault),
			}},
			{fmt.Sprintf(`{"decrease_allowance":{"spender":%q,"amount":"1"}}`, other), []string{
				fmt.Sprintf(`{"increase_allowance":{"spender":%q,"amount":"1"}}`, other),
			}},
			{`{"unstake":{"amount":"1"}}`, []string{
				fmt.Sprintf(`{"stake":{"recipient":%q}}`, other),
			}},
			{`{"withdraw":{}}`, []string{
				fmt.Sprintf(`{"withdraw":{"recipient":%q}}`, other),
			}},
			{`{"claim":{}}`, []string{
				fmt.Sprintf(`{"claim":{"recipient":%q}}`, other),
				fmt.Sprintf(`{"claim_for":{"address":%q}}`, wallet),
				`{"set_claim_for":{"enabled":true}}`,
			}},
		},
		"dao-rewards-distributor": {
			{`{"claim":{"id":1}}`, []string{
				`{"claim":{"id":"1"}}`,
				`{"fund_latest":{}}`,
			}},
		},
		"dao-voting-cw721-staked": {
			{`{"unstake":{"token_ids":["1"]}}`, []string{
				fmt.Sprintf(`{"unstake":{"token_ids":["1"],"recipient":%q}}`, other),
			}},
			{`{"claim_nfts":{}}`, []string{
				fmt.Sprintf(`{"claim_nfts":{"recipient":%q}}`, other),
			}},
		},
		"white-whale-incentive": {
			{`{"take_global_weight_snapshot":{}}`, []string{
				fmt.Sprintf(`{"open_position":{"unbonding_duration":86400,"receiver":%q}}`, other),
			}},
			{`{"claim":{}}`, []string{
				fmt.Sprintf(`{"claim":{"receiver":%q}}`, other),
			}},
			{`{"close_position":{"unbonding_duration":31536000}}`, []string{
				`{"close_position":{"unbonding_duration":"31536000"}}`,
				fmt.Sprintf(`{"expand_position":{"unbonding_duration":86400,"receiver":%q}}`, other),
			}},
			{`{"withdraw":{}}`, []string{
				fmt.Sprintf(`{"withdraw":{"receiver":%q}}`, other),
			}},
		},
		"white-whale-fee-distributor": {
			{`{"claim":{}}`, []string{
				`{"new_epoch":{}}`,
			}},
		},
		"white-whale-lair": {
			{`{"unbond":{"asset":{"info":{"native_token":{"denom":"ubond"}},"amount":"1"}}}`, []string{
				fmt.Sprintf(`{"unbond":{"asset":{"info":{"token":{"contract_addr":%q}},"amount":"1"}}}`, contract),
				`{"unbond":{"asset":{"info":{"native_token":{"denom":"ubond"}},"amount":"0"}}}`,
				`{"bond":{"asset":{"info":{"native_token":{"denom":"ubond"}},"amount":"1"}}}`,
			}},
			{`{"withdraw":{"denom":"ubond"}}`, []string{
				fmt.Sprintf(`{"withdraw":{"denom":"ubond","receiver":%q}}`, other),
			}},
		},
		"enterprise-funds-distributor": {
			{fmt.Sprintf(`{"claim_rewards":{"user":%q,"native_denoms":["uluna"],"cw20_assets":[%q]}}`, wallet, contract), []string{
				fmt.Sprintf(`{"claim_rewards":{"user":%q,"native_denoms":[],"cw20_assets":[]}}`, other),
				fmt.Sprintf(`{"claim_rewards":{"user":%q,"native_denoms":[],"cw20_assets":[]}}`, vault),
				fmt.Sprintf(`{"update_user_weights":{"new_user_weights":[{"user":%q,"weight":"1"}]}}`, other),
			}},
		},
		"enterprise-token-staking": {
			{`{"unstake":{"amount":"1"}}`, []string{
				`{"unstake":{"amount":"0"}}`,
				`{"update_unlocking_period":{"new_unlocking_period":null}}`,
			}},
			{`{"claim":{}}`, []string{
				fmt.Sprintf(`{"claim":{"user":%q}}`, other),
				fmt.Sprintf(`{"claim":{"user":%q}}`, vault),
			}},
		},
		"capa-overseer": {
			{fmt.Sprintf(`{"unlock_collateral":{"collaterals":[[%q,"1"]]}}`, contract), []string{
				fmt.Sprintf(`{"unlock_collateral":{"collaterals":[[%q,"1"]],"recipient":%q}}`, contract, other),
				`{"unlock_collateral":{"collaterals":[]}}`,
				fmt.Sprintf(`{"lock_collateral":{"collaterals":[[%q,"1"]]}}`, contract),
			}},
		},
		"capa-custody": {
			{`{"withdraw_collateral":{"amount":"1"}}`, []string{
				fmt.Sprintf(`{"withdraw_collateral":{"amount":"1","recipient":%q}}`, other),
				fmt.Sprintf(`{"receive":{"sender":%q,"amount":"1","msg":"e30="}}`, other),
			}},
		},
		"capa-crystal-rewards": {
			{`{"claim":{}}`, []string{
				fmt.Sprintf(`{"admin_withdraw":{"amount":"1","recipient":%q}}`, other),
				fmt.Sprintf(`{"claim":{"recipient":%q}}`, other),
			}},
		},
		"ve3-asset-gauge": {
			{`{"claim_rebase":{}}`, []string{
				fmt.Sprintf(`{"claim_rebase":{"recipient":%q}}`, other),
				fmt.Sprintf(`{"claim_rebase":{"recipient":%q}}`, vault),
				`{"vote":{"gauge":"x","votes":[]}}`,
			}},
		},
		"ve3-voting-escrow": {
			{fmt.Sprintf(`{"transfer_nft":{"recipient":%q,"token_id":"1"}}`, vault), []string{
				fmt.Sprintf(`{"transfer_nft":{"recipient":%q,"token_id":"1"}}`, other),
				fmt.Sprintf(`{"send_nft":{"contract":%q,"token_id":"1","msg":"e30="}}`, vault),
				fmt.Sprintf(`{"split_lock":{"token_id":"1","amount":"1","recipient":%q}}`, vault),
			}},
			{`{"withdraw":{"token_id":"1"}}`, []string{
				fmt.Sprintf(`{"withdraw":{"token_id":"1","recipient":%q}}`, other),
				`{"unlock_permanent":{"token_id":"1"}}`,
			}},
			{fmt.Sprintf(`{"revoke":{"spender":%q,"token_id":"1"}}`, other), []string{
				fmt.Sprintf(`{"approve":{"spender":%q,"token_id":"1"}}`, other),
			}},
			{fmt.Sprintf(`{"revoke_all":{"operator":%q}}`, other), []string{
				fmt.Sprintf(`{"approve_all":{"operator":%q}}`, other),
			}},
		},
		"eris-voting-escrow": {
			{`{"withdraw":{}}`, []string{
				fmt.Sprintf(`{"withdraw":{"recipient":%q}}`, other),
				`{"extend_lock_time":{"time":1}}`,
			}},
		},
		"ve3-asset-staking": {
			{fmt.Sprintf(`{"unstake":{"asset":%s,"recipient":%q}}`, asset, wallet), []string{
				fmt.Sprintf(`{"unstake":{"asset":%s,"recipient":%q}}`, asset, other),
				fmt.Sprintf(`{"unstake":{"asset":%s,"recipient":%q}}`, asset, vault),
			}},
			{`{"claim_rewards":{}}`, []string{
				fmt.Sprintf(`{"claim_rewards":{"recipient":%q}}`, other),
				`{"stake":{}}`,
			}},
		},
	}
}

// TestRecoveryLockContractExits sends every exit message of every catalog
// kind as a signed transaction through CheckTx and FinalizeBlock to a
// fixture contract whose checksum is registered with that kind: the
// approved shape co-signed by the fee payer reaches the contract; refused
// shapes, the approved shape without the fee payer and the approved shape
// with funds attached are refused by the lock and leave the wallet's balance
// unchanged.
func TestRecoveryLockContractExits(t *testing.T) {
	params.RegisterAddressesConfig()
	encoding := app.MakeEncodingConfig()
	chain := app.NewTerraApp(log.NewNopLogger(), dbm.NewMemDB(), nil, true, nil,
		t.TempDir(), 0, encoding, simutil.EmptyAppOptions{}, wasmtypes.DefaultNodeConfig())

	listedKey, payerKey, otherKey := secp256k1.GenPrivKey(), secp256k1.GenPrivKey(), secp256k1.GenPrivKey()
	listed, payer, other := addr(listedKey), addr(payerKey), addr(otherKey)
	vault := addr(secp256k1.GenPrivKey())
	start := time.Unix(1_800_000_000, 0).UTC()
	expiry := start.Add(24 * time.Hour)
	kinds := recoverylock.ExitKindNames()
	// the lock activates after the fixtures are stored and instantiated
	activation := int64(2*len(kinds) + 2)
	cfg, err := core.NewConfig([][]byte{listed}, vault, [][]byte{payer}, activation, expiry.Unix())
	require.NoError(t, err)
	chain.Keepers.RecoveryLock.Cfg = cfg
	chain.Keepers.RecoveryLock.ChainID = recoverylock.ChainID
	baseapp.SetChainID(recoverylock.ChainID)(chain.BaseApp)

	val := tmtypes.NewValidator(ed25519.GenPrivKey().PubKey(), 1)
	funds := sdk.NewCoins(sdk.NewInt64Coin(config.BondDenom, 1_000_000))
	accounts := make([]authtypes.GenesisAccount, 0, 3)
	balances := make([]banktypes.Balance, 0, 3)
	for _, key := range []cryptotypes.PrivKey{listedKey, payerKey, otherKey} {
		accounts = append(accounts, authtypes.NewBaseAccount(addr(key), key.PubKey(), 0, 0))
		balances = append(balances, banktypes.Balance{Address: addr(key).String(), Coins: funds})
	}
	state, err := simutil.GenesisStateWithValSet(encoding.Marshaler, app.NewDefaultGenesisState(encoding.Marshaler), tmtypes.NewValidatorSet([]*tmtypes.Validator{val}), accounts, balances...)
	require.NoError(t, err)
	app.GenesisState(state).SetDefaultTerraConfig(encoding.Marshaler)
	var bankGenesis banktypes.GenesisState
	encoding.Marshaler.MustUnmarshalJSON(state[banktypes.ModuleName], &bankGenesis)
	if sdk.DefaultBondDenom != config.BondDenom {
		bonded := authtypes.NewModuleAddress(stakingtypes.BondedPoolName).String()
		for i, bal := range bankGenesis.Balances {
			if bal.Address == bonded {
				bankGenesis.Balances[i].Coins = sdk.NewCoins(sdk.NewCoin(config.BondDenom, bal.Coins.AmountOf(sdk.DefaultBondDenom)))
			}
		}
		bond := sdk.NewCoin(sdk.DefaultBondDenom, sdk.DefaultPowerReduction)
		bankGenesis.Supply = bankGenesis.Supply.Sub(bond).Add(sdk.NewCoin(config.BondDenom, bond.Amount))
	}
	state[banktypes.ModuleName] = encoding.Marshaler.MustMarshalJSON(&bankGenesis)
	genesis, err := json.Marshal(state)
	require.NoError(t, err)
	_, err = chain.InitChain(&abci.RequestInitChain{ChainId: recoverylock.ChainID, Time: start, AppStateBytes: genesis})
	require.NoError(t, err)

	height := int64(0)
	block := func(txs ...[]byte) []*abci.ExecTxResult {
		t.Helper()
		height++
		res, err := chain.FinalizeBlock(&abci.RequestFinalizeBlock{Height: height, Time: start.Add(time.Duration(height) * time.Second), Txs: txs, NextValidatorsHash: []byte{1}})
		require.NoError(t, err)
		_, err = chain.Commit()
		require.NoError(t, err)
		return res.TxResults
	}
	stateCtx := func() sdk.Context {
		return chain.NewUncachedContext(false, tmproto.Header{Height: chain.LastBlockHeight(), ChainID: recoverylock.ChainID})
	}
	sign := func(msg sdk.Msg, feePayer sdk.AccAddress, keys ...cryptotypes.PrivKey) []byte {
		t.Helper()
		return signTx(t, chain, stateCtx(), encoding.TxConfig, feePayer, nil, keys, msg)
	}
	check := func(tx []byte) *abci.ResponseCheckTx {
		t.Helper()
		res, err := chain.CheckTx(&abci.RequestCheckTx{Tx: tx})
		require.NoError(t, err)
		return res
	}
	balance := func(a sdk.AccAddress) sdk.Coins {
		return chain.Keepers.BankKeeper.GetAllBalances(stateCtx(), a)
	}
	block()

	// One fixture contract per kind, each with its own checksum. The
	// fixture answers every execute with a "fixture" event.
	contracts := map[string]string{}
	for i, kind := range kinds {
		code := bytes.Replace(catalogContract, []byte("catalog"), []byte(fmt.Sprintf("kind%03d", i)), 1)
		result := block(sign(&wasmtypes.MsgStoreCode{Sender: other.String(), WASMByteCode: code}, nil, otherKey))
		require.Zero(t, result[0].Code, result[0].Log)
		var data sdk.TxMsgData
		require.NoError(t, encoding.Marshaler.Unmarshal(result[0].Data, &data))
		var stored wasmtypes.MsgStoreCodeResponse
		require.NoError(t, encoding.Marshaler.Unmarshal(data.MsgResponses[0].Value, &stored))
		require.NoError(t, cfg.AddExitCode(stored.Checksum, kind))
		instantiate := &wasmtypes.MsgInstantiateContract{Sender: other.String(), CodeID: stored.CodeID, Label: kind, Msg: []byte("{}")}
		result = block(sign(instantiate, nil, otherKey))
		require.Zero(t, result[0].Code, result[0].Log)
		data.Reset()
		require.NoError(t, encoding.Marshaler.Unmarshal(result[0].Data, &data))
		var instance wasmtypes.MsgInstantiateContractResponse
		require.NoError(t, encoding.Marshaler.Unmarshal(data.MsgResponses[0].Value, &instance))
		contracts[kind] = instance.Address
	}
	for height < activation {
		block()
	}

	wallet := listed.String()
	locked := recoverylock.ErrLocked.Codespace()
	for _, kind := range kinds {
		contract := contracts[kind]
		cases := exitCases(wallet, vault.String(), other.String(), contract)[kind]
		require.NotEmpty(t, cases, "no cases for kind %s", kind)
		// every exit message of the kind has a case
		var covered []string
		for _, c := range cases {
			covered = append(covered, c.approved[2:strings.Index(c.approved[2:], `"`)+2])
		}
		require.ElementsMatch(t, recoverylock.ExitMessageNames(kind), covered, kind)
		for _, c := range cases {
			t.Run(kind+" "+c.approved, func(t *testing.T) {
				execute := func(body string, coins sdk.Coins) *wasmtypes.MsgExecuteContract {
					return &wasmtypes.MsgExecuteContract{Sender: wallet, Contract: contract, Msg: []byte(body), Funds: coins}
				}
				refused := [][]byte{
					sign(execute(c.approved, nil), nil, listedKey),
					sign(execute(c.approved, sdk.NewCoins(sdk.NewInt64Coin(config.BondDenom, 1))), payer, listedKey, payerKey),
				}
				for _, body := range c.refused {
					refused = append(refused, sign(execute(body, nil), payer, listedKey, payerKey))
				}
				for _, tx := range refused {
					res := check(tx)
					require.Equal(t, locked, res.Codespace, res.Log)
				}
				before := balance(listed)
				for _, res := range block(refused...) {
					require.Equal(t, locked, res.Codespace, res.Log)
				}
				require.Equal(t, before, balance(listed))

				approved := sign(execute(c.approved, nil), payer, listedKey, payerKey)
				res := check(approved)
				require.Zero(t, res.Code, res.Log)
				payerBefore := balance(payer)
				outcome := block(approved)[0]
				require.Zero(t, outcome.Code, outcome.Log)
				found := false
				for _, event := range outcome.Events {
					for _, attribute := range event.Attributes {
						found = found || (event.Type == "wasm" && attribute.Key == "fixture")
					}
				}
				require.True(t, found, "the contract did not run")
				require.Equal(t, before, balance(listed))
				require.Equal(t, payerBefore.Sub(sdk.NewInt64Coin(config.BondDenom, 1)), balance(payer))
			})
		}
	}
	require.ElementsMatch(t, kinds, slices.Collect(maps.Keys(exitCases(wallet, vault.String(), other.String(), ""))))
}
