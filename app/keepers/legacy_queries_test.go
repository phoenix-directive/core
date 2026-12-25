package keepers_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	wasm "github.com/CosmWasm/wasmd/x/wasm/keeper"
	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	"github.com/cosmos/cosmos-sdk/baseapp"
	"github.com/cosmos/cosmos-sdk/client"
	"github.com/cosmos/cosmos-sdk/server/api"
	"github.com/cosmos/cosmos-sdk/server/config"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/query"
	transfer "github.com/cosmos/ibc-go/v11/modules/apps/transfer/types"
	"github.com/stretchr/testify/require"
	"github.com/terra-money/core/v2/x/alliance/testutil"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestLegacyQueries(t *testing.T) {
	app := testutil.Setup(t)
	ctx := app.NewContext(false)
	conn := &baseapp.QueryServiceTestHelper{GRPCQueryRouter: app.GRPCQueryRouter(), Ctx: ctx}
	cl := transfer.NewQueryClient(conn)
	d := transfer.NewDenom("factory/issuer/sub/coin", transfer.NewHop("transfer", "channel-9"), transfer.NewHop("transfer", "channel-1"))
	denoms := []transfer.Denom{d, transfer.NewDenom("zzzz", transfer.NewHop("transfer", "channel-2")), transfer.NewDenom("aaaa", transfer.NewHop("transfer", "channel-3"))}
	for _, v := range denoms {
		app.TransferKeeper.SetDenom(ctx, v)
	}
	for _, hash := range []string{d.Hash().String(), d.IBCDenom()} {
		trace, err := cl.DenomTrace(ctx, &transfer.QueryDenomTraceRequest{Hash: hash})
		require.NoError(t, err)
		require.Equal(t, "transfer/channel-9/transfer/channel-1", trace.DenomTrace.Path)
		require.Equal(t, d.Base, trace.DenomTrace.BaseDenom)
		require.Equal(t, d.Hash(), trace.DenomTrace.Hash())
		modern, err := cl.Denom(ctx, &transfer.QueryDenomRequest{Hash: hash})
		require.NoError(t, err)
		require.Equal(t, d, *modern.Denom)
	}
	for hash, code := range map[string]codes.Code{"zz": codes.InvalidArgument, strings.Repeat("aa", 32): codes.NotFound} {
		_, err := cl.DenomTrace(ctx, &transfer.QueryDenomTraceRequest{Hash: hash})
		require.Equal(t, code, status.Code(err))
	}
	full, err := cl.DenomTraces(ctx, &transfer.QueryDenomTracesRequest{Pagination: &query.PageRequest{CountTotal: true}})
	require.NoError(t, err)
	require.Equal(t, uint64(3), full.Pagination.Total)
	require.Equal(t, "zzzz", full.DenomTraces[0].BaseDenom)
	page, err := cl.DenomTraces(ctx, &transfer.QueryDenomTracesRequest{Pagination: &query.PageRequest{Limit: 2}})
	require.NoError(t, err)
	require.Len(t, page.DenomTraces, 2)
	tail, err := cl.DenomTraces(ctx, &transfer.QueryDenomTracesRequest{Pagination: &query.PageRequest{Limit: 2, Key: page.Pagination.NextKey}})
	require.NoError(t, err)
	require.Len(t, tail.DenomTraces, 1)
	require.ElementsMatch(t, full.DenomTraces, append(page.DenomTraces, tail.DenomTraces...))

	srv := api.New(client.Context{}.WithInterfaceRegistry(app.AppCodec().InterfaceRegistry()).WithCodec(app.AppCodec()), app.Logger(), nil)

	// Use a local gateway with in-process application clients.
	direct := srv.GRPCGatewayRouter
	require.NoError(t, transfer.RegisterQueryHandlerClient(context.Background(), direct, cl))
	require.NoError(t, wasmtypes.RegisterQueryHandlerClient(context.Background(), direct, wasmtypes.NewQueryClient(conn)))
	app.RegisterAPIRoutes(srv, config.APIConfig{})
	srv.Router.PathPrefix("/").Handler(direct) // api.Server.Start registers this after the aliases.
	get := func(path string, want int) string {
		w := httptest.NewRecorder()
		srv.Router.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		require.Equal(t, want, w.Code, w.Body.String())
		return w.Body.String()
	}
	prefix := "/ibc/apps/transfer/v1/"
	require.Contains(t, get(prefix+"denom_traces/"+d.IBCDenom(), 200), d.Base)
	require.Contains(t, get(prefix+"denom_traces?pagination.limit=2", 200), "next_key")
	require.Contains(t, get(prefix+"denoms/"+d.IBCDenom(), 200), "channel-9")
	for _, denom := range []string{"uluna", d.IBCDenom(), d.Base} {
		require.JSONEq(t, get(prefix+"total_escrow/"+denom, 200), get(prefix+"denoms/"+denom+"/total_escrow", 200))
	}
	for _, arg := range []string{"", "&init_args=" + url.QueryEscape("e30=")} {
		creator := sdk.AccAddress([]byte("01234567890123456789")).String()
		hash := strings.Repeat("aa", 32)
		queryString := "?code_hash=" + hash + "&creator_address=" + creator + "&salt=01" + arg
		v := get("/cosmwasm/wasm/v1/build_address"+queryString, 200)
		require.JSONEq(t, v, get("/cosmwasm/wasm/v1/contract/build_address"+queryString, 200))
		var res wasmtypes.QueryBuildAddressResponse
		require.NoError(t, json.Unmarshal([]byte(v), &res))
		var init []byte
		if arg != "" {
			init = []byte("{}")
		}
		expected, err := wasm.BuildAddressPredictable(&wasmtypes.QueryBuildAddressRequest{CodeHash: hash, CreatorAddress: creator, Salt: "01", InitArgs: init})
		require.NoError(t, err)
		require.Equal(t, expected.Address, res.Address)
		gen := wasm.PredictableAddressGenerator(sdk.AccAddress([]byte("01234567890123456789")), []byte{1}, []byte("{}"), arg != "")
		require.Equal(t, gen(ctx, 1, bytes.Repeat([]byte{0xaa}, 32)).String(), res.Address)
	}

	for _, path := range []string{"/cosmwasm/wasm/v1/build_address", "/cosmwasm/wasm/v1/contract/build_address"} {
		creator := sdk.AccAddress([]byte("01234567890123456789")).String()
		base := "?creator_address=" + creator + "&code_hash="
		get(path+base+"aa&salt=01", 400)
		get(path+base+strings.Repeat("aa", 32)+"&salt="+strings.Repeat("01", 65), 400)
	}
}
