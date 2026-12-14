package app_test

import (
	"encoding/json"
	"testing"
	"time"

	"cosmossdk.io/log/v2"
	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	abci "github.com/cometbft/cometbft/abci/types"
	simtestutil "github.com/cosmos/cosmos-sdk/testutil/sims"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	"github.com/stretchr/testify/require"

	"github.com/terra-money/core/v2/app"
)

func TestOptimisticExecution(t *testing.T) {
	cfg := simtestutil.DefaultStartUpConfig()
	chain := app.NewTerraApp(
		log.NewNopLogger(), cfg.DB, nil, false, nil, setupSimulationHome(t, t.TempDir()),
		0, app.MakeEncodingConfig(), simtestutil.EmptyAppOptions{}, wasmtypes.DefaultNodeConfig(),
	)
	t.Cleanup(func() { require.NoError(t, chain.Close()) })

	// Observe execution without changing the application's block handlers.
	started := make(chan string, 2)
	chain.SetBeginBlocker(func(ctx sdk.Context) (sdk.BeginBlock, error) {
		if ctx.BlockHeight() > 1 {
			started <- string(ctx.HeaderHash())
		}
		return chain.BeginBlocker(ctx)
	})
	require.NoError(t, chain.LoadLatestVersion())

	validators, err := cfg.ValidatorSet()
	require.NoError(t, err)
	account := cfg.GenesisAccounts[0]
	genesis, err := simtestutil.GenesisStateWithValSet(
		chain.GetAppCodec(), chain.DefaultGenesis(), validators,
		[]authtypes.GenesisAccount{account.GenesisAccount},
		banktypes.Balance{Address: account.GetAddress().String(), Coins: account.Coins},
	)
	require.NoError(t, err)
	state, err := json.Marshal(genesis)
	require.NoError(t, err)
	_, err = chain.InitChain(&abci.RequestInitChain{
		ConsensusParams: simtestutil.DefaultConsensusParams, AppStateBytes: state,
	})
	require.NoError(t, err)

	// The SDK skips optimistic execution at the initial height.
	_, err = chain.FinalizeBlock(&abci.RequestFinalizeBlock{Height: 1})
	require.NoError(t, err)
	_, err = chain.Commit()
	require.NoError(t, err)

	for _, tc := range []struct{ proposed, decided string }{
		{"a", "a"},
		{"b", "c"},
	} {
		height := chain.LastBlockHeight() + 1
		resp, err := chain.ProcessProposal(&abci.RequestProcessProposal{Height: height, Hash: []byte(tc.proposed)})
		require.NoError(t, err)
		require.Equal(t, abci.ResponseProcessProposal_ACCEPT, resp.Status)
		select {
		case hash := <-started:
			require.Equal(t, tc.proposed, hash)
		case <-time.After(5 * time.Second):
			t.Fatal("accepted proposal did not start execution before FinalizeBlock")
		}

		_, err = chain.FinalizeBlock(&abci.RequestFinalizeBlock{Height: height, Hash: []byte(tc.decided)})
		require.NoError(t, err)
		// Only a different decision should trigger another execution.
		if tc.decided != tc.proposed {
			require.Len(t, started, 1)
			require.Equal(t, tc.decided, <-started)
		}
		require.Empty(t, started)
		_, err = chain.Commit()
		require.NoError(t, err)
	}
}
