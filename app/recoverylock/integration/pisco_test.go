package integration_test

import (
	"encoding/json"
	"testing"
	"time"

	"cosmossdk.io/log"
	upgradetypes "cosmossdk.io/x/upgrade/types"
	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	abci "github.com/cometbft/cometbft/abci/types"
	"github.com/cometbft/cometbft/crypto/ed25519"
	tmproto "github.com/cometbft/cometbft/proto/tendermint/types"
	tmtypes "github.com/cometbft/cometbft/types"
	dbm "github.com/cosmos/cosmos-db"
	"github.com/cosmos/cosmos-sdk/baseapp"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	simutil "github.com/cosmos/cosmos-sdk/testutil/sims"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
	"github.com/stretchr/testify/require"

	"github.com/terra-money/core/v2/app"
	"github.com/terra-money/core/v2/app/config"
	"github.com/terra-money/core/v2/app/params"
)

func TestPiscoAppConstruction(t *testing.T) {
	const chainID = "pisco-1"
	params.RegisterAddressesConfig()
	encoding := app.MakeEncodingConfig()
	home := t.TempDir()

	var chain *app.TerraApp
	func() {
		defer func() {
			if failure := recover(); failure != nil {
				err, ok := failure.(error)
				require.True(t, ok, "expected a manifest error, got %v", failure)
				require.ErrorContains(t, err, `recovery lock manifest for chain "pisco-1": `)
				require.ErrorContains(t, err, "must be set before tagging")
				t.Log("pisco-1 startup refused unset manifest timing")
			}
		}()
		chain = app.NewTerraApp(log.NewNopLogger(), dbm.NewMemDB(), nil, true, nil,
			home, 0, encoding, simutil.EmptyAppOptions{}, wasmtypes.DefaultNodeConfig(), baseapp.SetChainID(chainID))
	}()
	if chain == nil {
		return
	}

	cfg := chain.Keepers.RecoveryLock.Cfg
	require.NotNil(t, cfg)
	require.Len(t, cfg.Listed(), 5)
	require.Len(t, cfg.FeePayers(), 2)
	require.Zero(t, cfg.ExitCodeCount())

	key := secp256k1.GenPrivKey()
	account := authtypes.NewBaseAccount(addr(key), key.PubKey(), 0, 0)
	val := tmtypes.NewValidator(ed25519.GenPrivKey().PubKey(), 1)
	balance := banktypes.Balance{
		Address: addr(key).String(),
		Coins:   sdk.NewCoins(sdk.NewInt64Coin(config.BondDenom, 10_000)),
	}
	state, err := simutil.GenesisStateWithValSet(encoding.Marshaler, app.NewDefaultGenesisState(encoding.Marshaler),
		tmtypes.NewValidatorSet([]*tmtypes.Validator{val}), []authtypes.GenesisAccount{account}, balance)
	require.NoError(t, err)
	app.GenesisState(state).SetDefaultTerraConfig(encoding.Marshaler)
	configureBankGenesis(encoding, state)
	genesis, err := json.Marshal(state)
	require.NoError(t, err)

	height, expiry := cfg.Window()
	start := time.Unix(expiry-60, 0).UTC()
	_, err = chain.InitChain(&abci.RequestInitChain{ChainId: chainID, Time: start, AppStateBytes: genesis})
	require.NoError(t, err)
	plan := upgradetypes.Plan{Name: "v2.22.2-rc", Height: 3}
	for h := int64(1); h <= plan.Height; h++ {
		if h == plan.Height {
			// Simulate switching to the release candidate at the upgrade block.
			ctx := chain.NewUncachedContext(false, tmproto.Header{ChainID: chainID, Height: h - 1})
			require.NoError(t, chain.Keepers.UpgradeKeeper.ScheduleUpgrade(ctx, plan))
		}
		result, err := chain.FinalizeBlock(&abci.RequestFinalizeBlock{
			Height: h, Time: start.Add(time.Duration(h) * time.Second), NextValidatorsHash: []byte{1},
		})
		require.NoError(t, err)
		require.NotEmpty(t, result.AppHash)
		_, err = chain.Commit()
		require.NoError(t, err)
		require.Equal(t, h, chain.LastBlockHeight())
	}
	ctx := chain.NewUncachedContext(false, tmproto.Header{ChainID: chainID, Height: chain.LastBlockHeight()})
	done, err := chain.Keepers.UpgradeKeeper.GetDoneHeight(ctx, plan.Name)
	require.NoError(t, err)
	require.Equal(t, plan.Height, done)
	t.Logf("pisco-1 InitChain and three blocks completed with activation height %d", height)
}

func configureBankGenesis(encoding params.EncodingConfig, state map[string]json.RawMessage) {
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
}
