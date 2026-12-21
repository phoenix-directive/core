package keeper_test

import (
	"encoding/json"
	"testing"
	"time"

	"cosmossdk.io/math"
	wasmkeeper "github.com/CosmWasm/wasmd/x/wasm/keeper"
	"github.com/CosmWasm/wasmd/x/wasm/keeper/testdata"
	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	wasmvmtypes "github.com/CosmWasm/wasmvm/v3/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"

	"github.com/terra-money/core/v2/app/custom_queriers"
	"github.com/terra-money/core/v2/x/liquidstaking/types"
)

// A contract reads the pool, and so the xLUNA rate: a CosmWasm 1.x contract
// with a Stargate query, and a CosmWasm 2.x contract with a gRPC query.
func TestContractReadsPoolRate(t *testing.T) {
	f := newFixture(t, 1, 1_000_000, nil)
	alice, bob := f.users[0], f.users[1]
	f.activate(1)
	f.mustDeposit(alice, 1_000_000)
	f.boundary()
	f.accrue(f.vals[0], 200_000)
	f.endBlock(time.Minute)
	f.mustDeposit(bob, 110_000) // prices the rewards in: B = 1,210,000, S = 1,100,000
	require.EqualValues(t, 1_210_000, f.backing())
	require.EqualValues(t, 1_100_000, f.supply())
	wantRate := math.LegacyNewDecWithPrec(11, 1)

	contracts := wasmkeeper.NewDefaultPermissionKeeper(f.app.WasmKeeper)
	instantiate := func(code []byte) sdk.AccAddress {
		codeID, _, err := contracts.Create(f.ctx, alice, code, &wasmtypes.AccessConfig{Permission: wasmtypes.AccessTypeEverybody})
		require.NoError(t, err)
		addr, _, err := contracts.Instantiate(f.ctx, codeID, alice, alice, []byte("{}"), "reflect", nil)
		require.NoError(t, err)
		return addr
	}
	reflect1 := instantiate(testdata.MigrateReflectContractWasm()) // cosmwasm 1.1
	reflect2 := instantiate(testdata.ReflectContractWasm())        // requires cosmwasm_2_0

	chain := func(contract sdk.AccAddress, req wasmvmtypes.QueryRequest) ([]byte, error) {
		msg, err := json.Marshal(testdata.ReflectQueryMsg{Chain: &testdata.ChainQuery{Request: &req}})
		require.NoError(t, err)
		bz, err := f.app.WasmKeeper.QuerySmart(f.ctx, contract, msg)
		if err != nil {
			return nil, err
		}
		var res testdata.ChainResponse
		require.NoError(t, json.Unmarshal(bz, &res))
		return res.Data, nil
	}
	request, err := (&types.QueryPoolRequest{}).Marshal()
	require.NoError(t, err)
	stargatePool := wasmvmtypes.QueryRequest{Stargate: &wasmvmtypes.StargateQuery{Path: custom_queriers.LiquidStakingPoolPath, Data: request}}
	grpcPool := wasmvmtypes.QueryRequest{Grpc: &wasmvmtypes.GrpcQuery{Path: custom_queriers.LiquidStakingPoolPath, Data: request}}
	cdc := f.s.EncodingConfig.Marshaler

	// Stargate answers in proto JSON.
	bz, err := chain(reflect1, stargatePool)
	require.NoError(t, err)
	var viaStargate types.QueryPoolResponse
	require.NoError(t, cdc.UnmarshalJSON(bz, &viaStargate))
	require.Equal(t, wantRate, viaStargate.Rate)
	require.EqualValues(t, 1_210_000, viaStargate.Backing.Int64())
	require.EqualValues(t, 1_100_000, viaStargate.Supply.Int64())
	require.Equal(t, types.ReceiptDenom, viaStargate.ReceiptDenom)
	var raw map[string]any
	require.NoError(t, json.Unmarshal(bz, &raw))
	require.Equal(t, "1.100000000000000000", raw["rate"], "a contract parses the rate as a decimal string")

	// gRPC answers in protobuf, where a Dec is its integer scaled by 10^18.
	bz, err = chain(reflect2, grpcPool)
	require.NoError(t, err)
	var viaGrpc types.QueryPoolResponse
	require.NoError(t, cdc.Unmarshal(bz, &viaGrpc))
	require.Equal(t, viaStargate, viaGrpc)

	// Any path not on the accept list is still refused, on both plugins.
	params := "/phoenix.liquidstaking.v1.Query/Params"
	_, err = chain(reflect1, wasmvmtypes.QueryRequest{Stargate: &wasmvmtypes.StargateQuery{Path: params, Data: []byte{}}})
	require.ErrorContains(t, err, "path is not allowed from the contract")
	_, err = chain(reflect2, wasmvmtypes.QueryRequest{Grpc: &wasmvmtypes.GrpcQuery{Path: params, Data: []byte{}}})
	require.ErrorContains(t, err, "path is not allowed from the contract")

	// A missing batch must not look like a healthy pool with an empty queue.
	id, err := f.k.OpenBatchID.Get(f.ctx)
	require.NoError(t, err)
	require.NoError(t, f.k.Batches.Remove(f.ctx, id))
	_, err = chain(reflect1, stargatePool)
	require.Error(t, err)
	_, err = chain(reflect2, grpcPool)
	require.Error(t, err)
}
