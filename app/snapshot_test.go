package app_test

import (
	_ "embed"
	"testing"

	"cosmossdk.io/log"
	"cosmossdk.io/store/snapshots"
	snapshottypes "cosmossdk.io/store/snapshots/types"
	wasmkeeper "github.com/CosmWasm/wasmd/x/wasm/keeper"
	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	tmproto "github.com/cometbft/cometbft/proto/tendermint/types"
	dbm "github.com/cosmos/cosmos-db"
	"github.com/cosmos/cosmos-sdk/baseapp"
	simutil "github.com/cosmos/cosmos-sdk/testutil/sims"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"
	"github.com/terra-money/core/v2/app"
)

//go:embed recoverylock/integration/testdata/catalog.wasm
var snapshotContract []byte

func TestWasmSnapshotRoundTrip(t *testing.T) {
	newNode := func() *app.TerraApp {
		t.Helper()
		store, err := snapshots.NewStore(dbm.NewMemDB(), t.TempDir())
		require.NoError(t, err)
		node := app.NewTerraApp(
			log.NewNopLogger(), dbm.NewMemDB(), nil, true, nil, t.TempDir(), 0,
			app.MakeEncodingConfig(), simutil.EmptyAppOptions{}, wasmtypes.DefaultNodeConfig(),
			baseapp.SetSnapshot(store, snapshottypes.SnapshotOptions{Interval: 500, KeepRecent: 2}),
		)
		t.Cleanup(func() { require.NoError(t, node.Close()) })
		return node
	}

	// Separate homes prevent a shared VM directory from masking missing code.
	source, target := newNode(), newNode()
	ctx := source.NewUncachedContext(false, tmproto.Header{Height: 1})
	keeper := source.Keepers.WasmKeeper.Keeper
	require.NoError(t, keeper.SetParams(ctx, wasmtypes.DefaultParams()))
	creator := sdk.AccAddress(make([]byte, 20))
	id, _, err := wasmkeeper.NewGovPermissionKeeper(keeper).Create(ctx, creator, snapshotContract, nil)
	require.NoError(t, err)
	commit := source.CommitMultiStore().Commit()

	producer, consumer := source.SnapshotManager(), target.SnapshotManager()
	snapshot, err := producer.Create(uint64(commit.Version))
	require.NoError(t, err)
	require.NoError(t, consumer.Restore(*snapshot))
	for i := uint32(0); i < snapshot.Chunks; i++ {
		chunk, err := producer.LoadChunk(snapshot.Height, snapshot.Format, i)
		require.NoError(t, err)
		done, err := consumer.RestoreChunk(chunk)
		require.NoError(t, err)
		require.Equal(t, i+1 == snapshot.Chunks, done)
	}

	// The app hash can match even when the restored node lacks the executable.
	require.Equal(t, commit.Hash, target.CommitMultiStore().LastCommitID().Hash)
	restored := target.NewUncachedContext(false, tmproto.Header{Height: commit.Version})
	require.NotNil(t, target.Keepers.WasmKeeper.GetCodeInfo(restored, id))
	code, err := target.Keepers.WasmKeeper.GetByteCode(restored, id)
	require.NoError(t, err)
	require.Equal(t, snapshotContract, code)
}
