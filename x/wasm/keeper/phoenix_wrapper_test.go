package keeper

import (
	"encoding/json"
	"testing"

	wasmkeeper "github.com/CosmWasm/wasmd/x/wasm/keeper"
	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	"github.com/cosmos/cosmos-sdk/runtime"
	"github.com/stretchr/testify/require"
)

func TestTerraExecuteContractTracking(t *testing.T) {
	ctx, fixture := wasmkeeper.CreateTestInput(t, false, wasmkeeper.BuiltInCapabilities())
	contract := wasmkeeper.InstantiateReflectExampleContract(t, ctx, fixture)
	k := Keeper{
		Keeper: fixture.WasmKeeper, cdc: fixture.EncodingConfig.Codec,
		storeService: runtime.NewKVStoreService(fixture.WasmStoreKey),
	}
	server := NewCustomMsgServerImpl(&k)
	msg := &wasmtypes.MsgExecuteContract{
		Sender: contract.CreatorAddr.String(), Contract: contract.Contract.String(), Msg: []byte(`{"invalid":{}}`),
	}
	_, err := server.ExecuteContract(ctx, msg)
	require.Error(t, err)
	_, found := k.GetExecutedContractAddresses(ctx)
	require.False(t, found)

	msg.Msg, err = json.Marshal(map[string]map[string]string{"change_owner": {"owner": msg.Sender}})
	require.NoError(t, err)
	for i := 0; i < 2; i++ {
		_, err := server.ExecuteContract(ctx, msg)
		require.NoError(t, err)
	}
	recorded, found := k.GetExecutedContractAddresses(ctx)
	require.True(t, found)
	require.Equal(t, []string{msg.Contract}, recorded.ContractAddresses)
	require.NoError(t, k.DeleteExecutedContractAddresses(ctx))
	_, found = k.GetExecutedContractAddresses(ctx)
	require.False(t, found)
}
