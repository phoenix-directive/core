package app_test

import (
	"os"
	"path/filepath"
	"testing"

	log "cosmossdk.io/log/v2"
	dbm "github.com/cosmos/cosmos-db"

	simtestutil "github.com/cosmos/cosmos-sdk/testutil/sims"
	"github.com/stretchr/testify/require"
	"github.com/terra-money/core/v2/app"
	"github.com/terra-money/core/v2/app/keepers"
	"github.com/terra-money/core/v2/app/params"

	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"

	simulationtypes "github.com/cosmos/cosmos-sdk/types/simulation"
	"github.com/cosmos/cosmos-sdk/x/simulation"
	simcli "github.com/cosmos/cosmos-sdk/x/simulation/client/cli"
)

func init() {
	simcli.GetSimulatorFlags()
	err := params.RegisterDenomsConfig()
	if err != nil {
		panic(err)
	}
	sdkConfig := params.RegisterAddressesConfig()
	sdkConfig.Seal()
}

// BenchmarkSimulation run the chain simulation
// Running using starport command:
// `starport chain simulate -v --numBlocks 200 --blockSize 50`
// Running as go benchmark test:
// `go test -benchmem -run=^$ -bench ^BenchmarkSimulation ./app -NumBlocks=200 -BlockSize 50 -Commit=true -Verbose=true -Enabled=true`
func BenchmarkSimulation(b *testing.B) {
	config := simcli.NewConfigFromFlags()
	simcli.FlagEnabledValue = true
	simcli.FlagCommitValue = true
	enabled := simcli.FlagEnabledValue

	db, dir, logger, _, err := simtestutil.SetupSimulation(config, "goleveldb-app-sim", "Simulation", true, enabled)
	require.NoError(b, err, "simulation setup failed")

	b.Cleanup(func() {
		db.Close()
		err = os.RemoveAll(dir)
		require.NoError(b, err)
	})

	encoding := app.MakeEncodingConfig()
	homeDir := setupSimulationHome(b, dir)

	terraApp := app.NewTerraApp(
		logger,
		db,
		nil,
		true,
		map[int64]bool{},
		homeDir,
		0,
		encoding,
		simtestutil.EmptyAppOptions{},
		wasmtypes.DefaultNodeConfig(),
	)

	// Run randomized simulations
	_, simParams, simErr := simulation.SimulateFromSeed(
		b,
		os.Stdout,
		terraApp.BaseApp,
		simtestutil.AppStateFn(terraApp.GetAppCodec(), terraApp.SimulationManager(), terraApp.DefaultGenesis()),
		simulationtypes.RandomAccounts,
		simtestutil.BuildSimulationOperations(terraApp, terraApp.GetAppCodec(), config, encoding.TxConfig),
		keepers.ModuleAccountAddrs(),
		config,
		terraApp.GetAppCodec(),
	)

	// export state and simParams before the simulation error is checked
	err = simtestutil.CheckExportSimulation(terraApp, config, simParams)
	require.NoError(b, err)
	require.NoError(b, simErr)

	if config.Commit {
		simtestutil.PrintStats(db)
	}
}

func TestSimulationManager(t *testing.T) {
	db := dbm.NewMemDB()
	encoding := app.MakeEncodingConfig()
	homeDir := setupSimulationHome(t, t.TempDir())

	terraApp := app.NewTerraApp(
		log.NewNopLogger(),
		db,
		nil,
		true,
		map[int64]bool{},
		homeDir,
		0,
		encoding,
		simtestutil.EmptyAppOptions{},
		wasmtypes.DefaultNodeConfig(),
	)
	sm := terraApp.SimulationManager()
	require.NotNil(t, sm)
	// Simulation only randomizes a subset of modules; the rest must retain
	// their default genesis state so their block handlers are initialized.
	require.Equal(t, app.NewDefaultGenesisState(terraApp.GetAppCodec()), app.GenesisState(terraApp.DefaultGenesis()))
}

func setupSimulationHome(tb testing.TB, homeDir string) string {
	tb.Helper()
	require.NoError(tb, os.MkdirAll(filepath.Join(homeDir, "data"), 0o755))
	return homeDir
}
