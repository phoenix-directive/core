package capacity_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"slices"
	"testing"
	"time"

	"cosmossdk.io/log/v2"
	"cosmossdk.io/math"
	wasmkeeper "github.com/CosmWasm/wasmd/x/wasm/keeper"
	"github.com/CosmWasm/wasmd/x/wasm/keeper/testdata"
	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	abci "github.com/cometbft/cometbft/abci/types"
	"github.com/cometbft/cometbft/crypto/ed25519"
	tmproto "github.com/cometbft/cometbft/proto/tendermint/types"
	tmtypes "github.com/cometbft/cometbft/types"
	dbm "github.com/cosmos/cosmos-db"
	"github.com/cosmos/cosmos-sdk/baseapp"
	"github.com/cosmos/cosmos-sdk/client"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	simutil "github.com/cosmos/cosmos-sdk/testutil/sims"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/tx/signing"
	authsign "github.com/cosmos/cosmos-sdk/x/auth/signing"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
	"github.com/stretchr/testify/require"
	"github.com/terra-money/core/v2/app"
	"github.com/terra-money/core/v2/app/config"
	"github.com/terra-money/core/v2/app/params"
	"github.com/terra-money/core/v2/x/liquidstaking/keeper"
	ls "github.com/terra-money/core/v2/x/liquidstaking/types"
)

const (
	chainID = "capacity-1"
	roster  = 8
	samples = 30
)

var start = time.Unix(1800000000, 0).UTC()

// The control runs identical module end blockers without publishing a rate.
// Both candidate instances must agree at every height, including after reopen.
func TestBlockCapacity(t *testing.T) {
	if os.Getenv("PLEDGE_CAPACITY") != "1" {
		t.Skip("set PLEDGE_CAPACITY=1 to run the full block workload")
	}
	params.RegisterAddressesConfig()
	t.Logf("Go=%s platform=%s/%s GOMAXPROCS=%d", runtime.Version(), runtime.GOOS, runtime.GOARCH, runtime.GOMAXPROCS(0))
	key := secp256k1.GenPrivKeyFromSecret([]byte("capacity fixture only"))
	encoding := app.MakeEncodingConfig()
	genesis := initialState(t, encoding, sdk.AccAddress(key.PubKey().Address()), key)
	run(t, encoding, genesis, key, false, false)
	a := run(t, encoding, genesis, key, true, false)
	b := run(t, encoding, genesis, key, true, true)
	require.Equal(t, a, b)
}

func initialState(t *testing.T, enc params.EncodingConfig, addr sdk.AccAddress, key *secp256k1.PrivKey) []byte {
	c := enc.Marshaler
	var vals []*tmtypes.Validator
	g := ls.DefaultGenesis()
	g.Params.MaxPoolShareBps = ls.BasisPoints
	g.Epoch.ActiveRevision = 1
	g.Epoch.NextBoundary = start.Add((2 + samples + samples/2) * time.Second)
	r := ls.PolicyRevision{Version: 1}
	for i := range roster {
		v := tmtypes.NewValidator(ed25519.GenPrivKeyFromSecret([]byte{byte(i)}).PubKey(), 1)
		vals = append(vals, v)
		r.Weights = append(r.Weights, ls.ValidatorWeight{Validator: sdk.ValAddress(v.Address).String(), Weight: 1})
	}
	g.Revisions = []ls.PolicyRevision{r}
	g.Epoch.Eligible = r.Weights
	funds := sdk.NewCoins(sdk.NewInt64Coin(config.BondDenom, 1_000_000_000))
	state, err := simutil.GenesisStateWithValSet(c, app.NewDefaultGenesisState(c), tmtypes.NewValidatorSet(vals), []authtypes.GenesisAccount{authtypes.NewBaseAccount(addr, key.PubKey(), 0, 0)}, banktypes.Balance{Address: addr.String(), Coins: funds})
	require.NoError(t, err)
	app.GenesisState(state).SetDefaultTerraConfig(c)
	// The SDK fixture funds the bonded pool for only one validator.
	var bank banktypes.GenesisState
	c.MustUnmarshalJSON(state[banktypes.ModuleName], &bank)
	bonded := authtypes.NewModuleAddress(stakingtypes.BondedPoolName).String()
	coins := sdk.NewCoins(sdk.NewCoin(config.BondDenom, sdk.DefaultPowerReduction.MulRaw(roster)))
	for i, b := range bank.Balances {
		if b.Address == bonded {
			bank.Balances[i].Coins = coins
		}
	}
	bank.Supply = funds.Add(coins...)
	state[banktypes.ModuleName] = c.MustMarshalJSON(&bank)
	state[ls.ModuleName] = c.MustMarshalJSON(g)
	bz, err := json.Marshal(state)
	require.NoError(t, err)
	return bz
}

func signed(t *testing.T, tc client.TxConfig, key *secp256k1.PrivKey, number, seq uint64, msg sdk.Msg) []byte {
	t.Helper()
	builder := tc.NewTxBuilder()
	require.NoError(t, builder.SetMsgs(msg))
	builder.SetFeeAmount(sdk.NewCoins(sdk.NewInt64Coin(config.BondDenom, 1)))
	builder.SetGasLimit(1_000_000)
	data := &signing.SingleSignatureData{SignMode: signing.SignMode_SIGN_MODE_DIRECT}
	sig := signing.SignatureV2{PubKey: key.PubKey(), Sequence: seq, Data: data}
	require.NoError(t, builder.SetSignatures(sig))
	signer := authsign.SignerData{Address: sdk.AccAddress(key.PubKey().Address()).String(), PubKey: key.PubKey(), ChainID: chainID, AccountNumber: number, Sequence: seq}
	bz, err := authsign.GetSignBytesAdapter(context.Background(), tc.SignModeHandler(), data.SignMode, signer, builder.GetTx())
	require.NoError(t, err)
	data.Signature, err = key.Sign(bz)
	require.NoError(t, err)
	require.NoError(t, builder.SetSignatures(sig))
	out, err := tc.TxEncoder()(builder.GetTx())
	require.NoError(t, err)
	return out
}

type metrics struct {
	durations                []time.Duration
	total, end               time.Duration
	bytes, wanted, used, txs int64
}

func (m metrics) report(t *testing.T, phase string) {
	slices.Sort(m.durations)
	n := int64(len(m.durations))
	p := func(i int) time.Duration { return m.durations[(i*len(m.durations)+99)/100-1] }
	t.Logf("%s blocks=%d tx/block=%d bytes/block=%d wanted/block=%d used/block=%d mean_end=%s p50=%s p95=%s p99=%s app_tps=%.0f", phase, n, m.txs/n, m.bytes/n, m.wanted/n, m.used/n, m.end/time.Duration(n), p(50), p(95), p(99), float64(m.txs)/m.total.Seconds())
}

func run(t *testing.T, enc params.EncodingConfig, genesis []byte, key *secp256k1.PrivKey, cache, restart bool) [][]byte {
	t.Helper()
	var contract sdk.AccAddress
	addr := sdk.AccAddress(key.PubKey().Address())
	db := dbm.NewMemDB()
	home := t.TempDir()
	var end time.Duration
	open := func() *app.TerraApp {
		a := app.NewTerraApp(log.NewNopLogger(), db, nil, false, nil, home, 0, enc, simutil.EmptyAppOptions{}, wasmtypes.DefaultNodeConfig(), baseapp.SetChainID(chainID))
		a.SetBeginBlocker(func(ctx sdk.Context) (sdk.BeginBlock, error) {
			b, err := a.BeginBlocker(ctx)
			if err != nil || ctx.BlockHeight() != 1 {
				return b, err
			}
			w := wasmkeeper.NewDefaultPermissionKeeper(a.Keepers.WasmKeeper)
			id, _, err := w.Create(ctx, addr, testdata.ReflectContractWasm(), &wasmtypes.AccessConfig{Permission: wasmtypes.AccessTypeEverybody})
			if err != nil {
				return b, err
			}
			contract, _, err = w.Instantiate(ctx, id, addr, addr, []byte("{}"), "capacity", nil)
			return b, err
		})
		a.SetEndBlocker(func(ctx sdk.Context) (sdk.EndBlock, error) {
			began := time.Now()
			defer func() { end = time.Since(began) }()
			if !cache {
				return a.GetModuleManager().EndBlock(ctx)
			}
			return a.EndBlocker(ctx)
		})
		require.NoError(t, a.LoadLatestVersion())
		return a
	}
	a := open()
	defer func() { require.NoError(t, a.Close()) }()
	_, err := a.InitChain(&abci.RequestInitChain{ChainId: chainID, Time: start, ConsensusParams: simutil.DefaultConsensusParams, AppStateBytes: genesis})
	require.NoError(t, err)
	ctx := func() sdk.Context {
		return a.NewUncachedContext(false, tmproto.Header{ChainID: chainID, Time: start.Add(time.Duration(a.LastBlockHeight()) * time.Second), Height: a.LastBlockHeight()})
	}
	var hashes [][]byte
	var steady, saturated metrics
	var queryElapsed time.Duration
	for h := 1; h <= 2+2*samples; h++ {
		if restart && h == 3+samples {
			require.NoError(t, a.Close())
			next := t.TempDir()
			require.NoError(t, os.CopyFS(next, os.DirFS(home)))
			home = next
			a = open()
			require.EqualValues(t, h-1, a.LastBlockHeight())
			require.Equal(t, hashes[h-2], a.LastCommitID().Hash)
		}
		m := &steady
		offered := 10
		if h == 1 {
			offered = 0
		} else if h == 2 {
			offered = roster
		} else if h > samples+2 {
			offered = 110
			m = &saturated
		}
		txs := make([][]byte, offered)
		if h > 1 {
			acc := a.Keepers.AccountKeeper.GetAccount(ctx(), addr)
			for i := range txs {
				seq := acc.GetSequence() + uint64(i)
				dest := sdk.AccAddress(make([]byte, 20))
				if i%5 == 1 {
					dest[0], dest[1] = byte(h), byte(i)
				}
				var msg sdk.Msg = &banktypes.MsgSend{FromAddress: addr.String(), ToAddress: dest.String(), Amount: sdk.NewCoins(sdk.NewInt64Coin(config.BondDenom, 1))}
				if i%5 == 0 {
					msg = &wasmtypes.MsgExecuteContract{
						Sender: addr.String(), Contract: contract.String(), Funds: sdk.NewCoins(sdk.NewInt64Coin(config.BondDenom, 1)),
						Msg: []byte(fmt.Sprintf(`{"reflect_msg":{"msgs":[{"bank":{"send":{"to_address":"%s","amount":[{"denom":"%s","amount":"1"}]}}}]}}`, dest.String(), config.BondDenom)),
					}
				}
				if h == 2 {
					msg = &ls.MsgDeposit{Signer: addr.String(), Amount: sdk.NewInt64Coin(config.BondDenom, 1_000_000), MinShares: math.ZeroInt(), OperationId: fmt.Sprintf("capacity-%d", i)}
				}
				txs[i] = signed(t, enc.TxConfig, key, acc.GetAccountNumber(), seq, msg)
			}
		}
		height := int64(h)
		when := start.Add(time.Duration(h) * time.Second)
		hash := []byte{byte(h)}
		before := time.Now()
		proposal, err := a.PrepareProposal(&abci.RequestPrepareProposal{Height: height, Time: when, MaxTxBytes: 200000, Txs: txs})
		require.NoError(t, err)
		require.Len(t, proposal.Txs, min(offered, 100))
		accepted, err := a.ProcessProposal(&abci.RequestProcessProposal{Height: height, Time: when, Hash: hash, Txs: proposal.Txs})
		require.NoError(t, err)
		require.Equal(t, abci.ResponseProcessProposal_ACCEPT, accepted.Status)
		res, err := a.FinalizeBlock(&abci.RequestFinalizeBlock{Height: height, Time: when, Hash: hash, Txs: proposal.Txs})
		require.NoError(t, err)
		_, err = a.Commit()
		require.NoError(t, err)
		elapsed := time.Since(before)
		hashes = append(hashes, a.LastCommitID().Hash)
		require.Len(t, res.TxResults, len(proposal.Txs))
		for i, r := range res.TxResults {
			require.Zerof(t, r.Code, "height=%d tx=%d %s", h, i, r.Log)
			if h > 2 {
				m.bytes += int64(len(proposal.Txs[i]))
				m.wanted += r.GasWanted
				m.used += r.GasUsed
				m.txs++
			}
		}
		k := a.Keepers.LiquidStakingKeeper
		if cache {
			r, err := keeper.NewQueryServerImpl(k).CommittedExchangeRate(ctx(), &ls.QueryCommittedExchangeRateRequest{})
			require.NoError(t, err)
			require.Equal(t, height, r.Height)
		}
		if h == 2 {
			p := a.GetConsensusParams(ctx()).Block
			t.Logf("cache=%v restart=%v mempool=%T max_bytes=%d max_gas=%d", cache, restart, a.Mempool(), p.MaxBytes, p.MaxGas)
			ds, err := a.Keepers.StakingKeeper.GetAllDelegatorDelegations(ctx(), k.DelegatorAddress())
			require.NoError(t, err)
			require.Len(t, ds, roster)
		}
		if h > 2 {
			// A separate smart query is timed after commit. RPC work is outside consensus.
			qStart := time.Now()
			_, err := a.Keepers.WasmKeeper.QuerySmart(ctx(), contract, []byte(`{"chain":{"request":{"grpc":{"path":"/phoenix.liquidstaking.v1.Query/ExchangeRate","data":""}}}}`))
			queryElapsed += time.Since(qStart)
			require.NoError(t, err)
			m.durations = append(m.durations, elapsed)
			m.total += elapsed
			m.end += end
		}
		if h == 2+samples+samples/2 {
			e, err := k.Epoch.Get(ctx())
			require.NoError(t, err)
			require.EqualValues(t, 1, e.Number)
			t.Logf("boundary=%d elapsed=%s end=%s", h, elapsed, end)
		}
	}
	t.Logf("mean post-commit Wasm live rate query=%s", queryElapsed/(2*samples))
	steady.report(t, "steady")
	saturated.report(t, "saturated")
	t.Logf("height=%d hash=%X", len(hashes), hashes[len(hashes)-1])
	return hashes
}
