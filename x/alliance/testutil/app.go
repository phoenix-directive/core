// Package testutil runs the Alliance module tests against the Pledge
// application. It stands in for the standalone test application of the
// upstream Alliance repository, which is not part of this tree.
package testutil

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"testing"

	"cosmossdk.io/log/v2"
	"cosmossdk.io/math"
	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	abci "github.com/cometbft/cometbft/abci/types"
	tmtypes "github.com/cometbft/cometbft/types"
	dbm "github.com/cosmos/cosmos-db"
	"github.com/stretchr/testify/require"

	"github.com/cosmos/cosmos-sdk/codec"
	"github.com/cosmos/cosmos-sdk/crypto/keys/ed25519"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	cryptotypes "github.com/cosmos/cosmos-sdk/crypto/types"
	"github.com/cosmos/cosmos-sdk/testutil/mock"
	simtestutil "github.com/cosmos/cosmos-sdk/testutil/sims"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	minttypes "github.com/cosmos/cosmos-sdk/x/mint/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"

	terraapp "github.com/terra-money/core/v2/app"
	"github.com/terra-money/core/v2/app/keepers"
	appparams "github.com/terra-money/core/v2/app/params"
)

// App is the Pledge application with its keepers promoted, so the tests can
// write app.AllianceKeeper as they do upstream.
type App struct {
	*terraapp.TerraApp
	*keepers.TerraAppKeepers
}

// AppCodec returns the application's protobuf codec.
func (a *App) AppCodec() codec.Codec {
	return a.GetAppCodec()
}

// Setup starts a chain with one bonded genesis validator and one funded
// account. The staking denomination is the SDK default, which the tests name
// directly, and inflation is zero so that only the tests create rewards.
func Setup(t *testing.T) *App {
	t.Helper()
	appparams.RegisterAddressesConfig()

	pubKey, err := mock.NewPV().GetPubKey()
	require.NoError(t, err)
	valSet := tmtypes.NewValidatorSet([]*tmtypes.Validator{tmtypes.NewValidator(pubKey, 1)})

	senderKey := secp256k1.GenPrivKey().PubKey()
	account := authtypes.NewBaseAccount(senderKey.Address().Bytes(), senderKey, 0, 0)
	balance := banktypes.Balance{
		Address: account.GetAddress().String(),
		Coins:   sdk.NewCoins(sdk.NewCoin(sdk.DefaultBondDenom, math.NewInt(100000000000000))),
	}

	encoding := terraapp.MakeEncodingConfig()
	app := terraapp.NewTerraApp(
		log.NewNopLogger(),
		dbm.NewMemDB(),
		nil,
		true,
		map[int64]bool{},
		t.TempDir(),
		5,
		encoding,
		simtestutil.EmptyAppOptions{},
		wasmtypes.DefaultNodeConfig(),
	)

	genesis, err := simtestutil.GenesisStateWithValSet(
		app.GetAppCodec(),
		terraapp.NewDefaultGenesisState(encoding.Marshaler),
		valSet,
		[]authtypes.GenesisAccount{account},
		balance,
	)
	require.NoError(t, err)

	var mint minttypes.GenesisState
	require.NoError(t, app.GetAppCodec().UnmarshalJSON(genesis[minttypes.ModuleName], &mint))
	mint.Params.InflationMin = math.LegacyZeroDec()
	mint.Params.InflationMax = math.LegacyZeroDec()
	mint.Params.InflationRateChange = math.LegacyZeroDec()
	genesis[minttypes.ModuleName] = app.GetAppCodec().MustMarshalJSON(&mint)

	state, err := json.MarshalIndent(genesis, "", " ")
	require.NoError(t, err)
	_, err = app.InitChain(&abci.RequestInitChain{
		Validators:      []abci.ValidatorUpdate{},
		ConsensusParams: simtestutil.DefaultConsensusParams,
		AppStateBytes:   state,
	})
	require.NoError(t, err)
	_, err = app.FinalizeBlock(&abci.RequestFinalizeBlock{
		Height:             app.LastBlockHeight() + 1,
		NextValidatorsHash: valSet.Hash(),
	})
	require.NoError(t, err)

	return &App{TerraApp: app, TerraAppKeepers: &app.Keepers}
}

// AddTestAddrsIncremental returns accNum new accounts with ascending
// addresses, each holding coins.
func AddTestAddrsIncremental(app *App, ctx sdk.Context, accNum int, coins sdk.Coins) []sdk.AccAddress {
	addresses := make([]sdk.AccAddress, 0, accNum)
	var buffer bytes.Buffer
	// Start at 100 so that every address has the same length.
	for i := 100; i < accNum+100; i++ {
		buffer.WriteString("A58856F0FD53BF058B4909A21AEC019107BA6")
		buffer.WriteString(strconv.Itoa(i))
		address, err := sdk.AccAddressFromHexUnsafe(buffer.String())
		if err != nil {
			panic(err)
		}
		buffer.Reset()

		if err := app.BankKeeper.MintCoins(ctx, minttypes.ModuleName, coins); err != nil {
			panic(err)
		}
		if err := app.BankKeeper.SendCoinsFromModuleToAccount(ctx, minttypes.ModuleName, address, coins); err != nil {
			panic(err)
		}
		addresses = append(addresses, address)
	}
	return addresses
}

// CreateTestPubKeys returns numPubKeys consensus public keys in ascending order.
func CreateTestPubKeys(numPubKeys int) []cryptotypes.PubKey {
	keys := make([]cryptotypes.PubKey, 0, numPubKeys)
	for i := 100; i < numPubKeys+100; i++ {
		key, err := hex.DecodeString("0B485CFC0EECC619440448436F8FC9DF40566F2369E72400281454CB552AF" + strconv.Itoa(i))
		if err != nil {
			panic(err)
		}
		if len(key) != ed25519.PubKeySize {
			panic("invalid public key size")
		}
		keys = append(keys, &ed25519.PubKey{Key: key})
	}
	return keys
}

// RegisterNewValidator stores val as a bonded validator and runs the hooks
// that follow a validator's creation.
func RegisterNewValidator(t *testing.T, app *App, ctx sdk.Context, val stakingtypes.Validator) {
	t.Helper()
	val.Status = stakingtypes.Bonded
	require.NoError(t, app.StakingKeeper.SetValidator(ctx, val))
	require.NoError(t, app.StakingKeeper.SetValidatorByConsAddr(ctx, val))
	require.NoError(t, app.StakingKeeper.SetNewValidatorByPowerIndex(ctx, val))
	valAddr, err := sdk.ValAddressFromBech32(val.GetOperator())
	require.NoError(t, err)
	require.NoError(t, app.StakingKeeper.Hooks().AfterValidatorCreated(ctx, valAddr))
}
