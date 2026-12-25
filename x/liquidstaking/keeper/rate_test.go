package keeper_test

import (
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"cosmossdk.io/math"
	wasmkeeper "github.com/CosmWasm/wasmd/x/wasm/keeper"
	"github.com/CosmWasm/wasmd/x/wasm/keeper/testdata"
	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	vm "github.com/CosmWasm/wasmvm/v3/types"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/terra-money/core/v2/app/custom_queriers"
	"github.com/terra-money/core/v2/x/liquidstaking/keeper"
	"github.com/terra-money/core/v2/x/liquidstaking/types"
)

func (f *fixture) rateReader(code []byte, pin bool) func(sdk.Context, string, bool) []byte {
	t := f.t
	contracts := wasmkeeper.NewDefaultPermissionKeeper(f.app.WasmKeeper)
	a := f.users[0]
	id, _, err := contracts.Create(f.ctx, a, code, &wasmtypes.AccessConfig{Permission: wasmtypes.AccessTypeEverybody})
	require.NoError(t, err)
	addr, _, err := contracts.Instantiate(f.ctx, id, a, a, []byte("{}"), "reflect", nil)
	require.NoError(t, err)
	if pin {
		require.NoError(t, contracts.PinCode(f.ctx, id))
	}
	return func(ctx sdk.Context, path string, grpc bool) []byte {
		t.Helper()
		req := vm.QueryRequest{Grpc: &vm.GrpcQuery{Path: path, Data: []byte{}}}
		if !grpc {
			req = vm.QueryRequest{Stargate: &vm.StargateQuery{Path: path, Data: []byte{}}}
		}
		msg, err := json.Marshal(testdata.ReflectQueryMsg{Chain: &testdata.ChainQuery{Request: &req}})
		require.NoError(t, err)
		bz, err := f.app.WasmKeeper.QuerySmart(ctx, addr, msg)
		require.NoError(t, err)
		var response testdata.ChainResponse
		require.NoError(t, json.Unmarshal(bz, &response))
		return response.Data
	}
}

func TestCommittedRateRecoversOnFollowingBlock(t *testing.T) {
	f := newFixture(t, 1, 10*luna, nil)
	f.activate(1)
	q := keeper.NewQueryServerImpl(f.k)
	read := func() *types.QueryCommittedExchangeRateResponse {
		t.Helper()
		r, err := q.CommittedExchangeRate(f.ctx, &types.QueryCommittedExchangeRateRequest{})
		require.NoError(t, err)
		return r
	}
	f.k.RefreshCommittedExchangeRate(f.ctx)
	before := read()
	f.endBlock(time.Minute)
	f.mustDeposit(f.users[0], 10*luna)
	failedHeight := f.ctx.BlockHeight()
	f.k.RefreshCommittedExchangeRate(f.ctx.WithGasMeter(storetypes.NewGasMeter(1)))
	require.Less(t, before.Height, failedHeight)
	require.Equal(t, before, read())

	// No second attempt in the failed block. Simulate the next app end block.
	f.endBlock(time.Minute)
	require.Equal(t, before, read())
	f.k.RefreshCommittedExchangeRate(f.ctx)
	recovered := read()
	require.Equal(t, failedHeight+1, recovered.Height)
	live, err := q.ExchangeRate(f.ctx, &types.QueryExchangeRateRequest{})
	require.NoError(t, err)
	require.NotEqual(t, before.Rate, recovered.Rate)
	require.Equal(t, live.Rate, recovered.Rate)
}

func TestExchangeRateLifecycle(t *testing.T) {
	f := newFixture(t, 1, 10*luna, nil)
	q := keeper.NewQueryServerImpl(f.k)
	committed := func(ctx sdk.Context) *types.QueryCommittedExchangeRateResponse {
		t.Helper()
		r, err := q.CommittedExchangeRate(ctx, &types.QueryCommittedExchangeRateRequest{})
		require.NoError(t, err)
		return r
	}
	_, err := q.CommittedExchangeRate(f.ctx, &types.QueryCommittedExchangeRateRequest{})
	require.Equal(t, codes.NotFound, status.Code(err))
	f.activate(1)
	old := f.rateReader(testdata.MigrateReflectContractWasm(), false)
	modern := f.rateReader(testdata.ReflectContractWasm(), false)
	check := func() {
		t.Helper()
		p, err := q.Pool(f.ctx, &types.QueryPoolRequest{})
		require.NoError(t, err)
		live, err := q.ExchangeRate(f.ctx, &types.QueryExchangeRateRequest{})
		require.NoError(t, err)
		require.Equal(t, p.Rate.String(), live.Rate)
		require.Equal(t, f.ctx.BlockHeight(), live.Height)
		f.k.RefreshCommittedExchangeRate(f.ctx)
		want := &types.QueryCommittedExchangeRateResponse{Rate: live.Rate, Height: live.Height}
		require.Equal(t, want, committed(f.ctx))
		for _, path := range []string{custom_queriers.LiquidStakingRatePath, custom_queriers.LiquidStakingCommittedRatePath} {
			var fields map[string]string
			require.NoError(t, json.Unmarshal(old(f.ctx, path, false), &fields))
			require.Equal(t, map[string]string{"rate": live.Rate, "height": strconv.FormatInt(live.Height, 10)}, fields)
			var decoded types.QueryExchangeRateResponse
			require.NoError(t, decoded.Unmarshal(modern(f.ctx, path, true)))
			require.Equal(t, live, &decoded)
		}
	}
	check()
	empty := committed(f.ctx)
	require.Equal(t, "0.000000000000000000", empty.Rate)
	f.endBlock(time.Minute)
	f.mustDeposit(f.users[0], 10*luna)
	// A transaction and even a discarded end-block refresh cannot
	// overwrite the last committed observation.
	cache, _ := f.ctx.CacheContext()
	f.k.RefreshCommittedExchangeRate(cache)
	require.Equal(t, "1.000000000000000000", committed(cache).Rate)
	require.Equal(t, empty, committed(f.ctx))
	f.k.RefreshCommittedExchangeRate(f.ctx.WithGasMeter(storetypes.NewGasMeter(1)))
	require.Equal(t, empty, committed(f.ctx))
	check()

	f.endBlock(time.Minute)
	f.endBlock(time.Minute)
	beforeSlash := committed(f.ctx)
	_, err = f.app.StakingKeeper.Slash(f.ctx, f.vals[0].cons, f.ctx.BlockHeight()-1, 20, math.LegacyMustNewDecFromStr("0.1"))
	require.NoError(t, err)
	require.Equal(t, beforeSlash, committed(f.ctx))
	// The real mint must price on the slash despite the older stored rate.
	require.EqualValues(t, 1_000_000, f.mustDeposit(f.users[1], 900_000))
	check()
	require.Equal(t, "0.900000000000000000", committed(f.ctx).Rate)

	f.accrue(f.vals[0], 200_000)
	f.endBlock(time.Minute)
	f.mustDeposit(f.users[2], 2*luna)
	check()
	f.endBlock(time.Minute)
	burn := sdk.NewCoins(sdk.NewInt64Coin(receipt, 500_000))
	require.NoError(t, f.app.BankKeeper.SendCoinsFromAccountToModule(f.ctx, f.users[1], govtypes.ModuleName, burn))
	require.NoError(t, f.app.BankKeeper.BurnCoins(f.ctx, govtypes.ModuleName, burn))
	check()
	f.redeem(f.users[0], luna)
	require.True(t, stepOK(t, f.boundary(), types.StepClose))
	check()

	// Neither public query swallows a caller's out-of-gas panic.
	require.Panics(t, func() {
		_, _ = q.ExchangeRate(f.ctx.WithGasMeter(storetypes.NewGasMeter(1)), &types.QueryExchangeRateRequest{})
	})
	require.Panics(t, func() {
		_, _ = q.CommittedExchangeRate(f.ctx.WithGasMeter(storetypes.NewGasMeter(1)), &types.QueryCommittedExchangeRateRequest{})
	})
}

func TestExchangeRateAfterMovement(t *testing.T) {
	f := concentrated(t, moving(nil))
	f.boundary()
	f.endBlock(time.Minute)
	require.Positive(t, f.held(f.vals[1])+f.held(f.vals[2]))
	q := keeper.NewQueryServerImpl(f.k)
	f.k.RefreshCommittedExchangeRate(f.ctx)
	pool, err := q.Pool(f.ctx, &types.QueryPoolRequest{})
	require.NoError(t, err)
	rate, err := q.CommittedExchangeRate(f.ctx, &types.QueryCommittedExchangeRateRequest{})
	require.NoError(t, err)
	require.Equal(t, pool.Rate.String(), rate.Rate)
}

// Unequal deposits to equal-weight targets isolate query work from
// routing. The SDK gas limits are regression budgets for this fixture.
func TestExchangeRateGas(t *testing.T) {
	for _, n := range []int{0, 1, 4, 8, 16, 32} {
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			f := newFixture(t, max(n, 1), 10_000*luna, func(p *types.Params) {
				p.MaxDepositTargets = 1
				p.MaxPoolShareBps = 2_500
			})
			weights := make([]uint64, len(f.vals))
			for i, val := range f.vals {
				weights[i] = 1
				v, err := f.app.StakingKeeper.GetValidator(f.ctx, val.addr)
				require.NoError(t, err)
				v.Description.Identity = "1234567890ABCDEF"
				v.Description.Website = "https://validator.example.org/staking"
				v.Description.SecurityContact = "security@validator.example.org"
				v.Description.Details = "A validator with geographically distributed sentries, independent infrastructure and continuous monitoring."
				require.NoError(t, f.app.StakingKeeper.SetValidator(f.ctx, v))
			}
			f.activate(weights...)
			require.NoError(t, f.s.FundAcc(f.users[0], sdk.NewCoins(sdk.NewInt64Coin(bond, 1_000*luna))))
			for i := range n {
				f.mustDeposit(f.users[0], int64(10+i)*luna)
			}
			ds, err := f.app.StakingKeeper.GetAllDelegatorDelegations(f.ctx, f.k.DelegatorAddress())
			require.NoError(t, err)
			require.Len(t, ds, n)
			q := keeper.NewQueryServerImpl(f.k)
			meter := func(fn func(sdk.Context)) uint64 { g, _ := f.metered(fn); return g }
			pool := meter(func(c sdk.Context) { _, err := q.Pool(c, &types.QueryPoolRequest{}); require.NoError(t, err) })
			live := meter(func(c sdk.Context) {
				_, err := q.ExchangeRate(c, &types.QueryExchangeRateRequest{})
				require.NoError(t, err)
			})
			refresh, elapsed := f.metered(f.k.RefreshCommittedExchangeRate)
			cached := meter(func(c sdk.Context) {
				r, err := q.CommittedExchangeRate(c, &types.QueryCommittedExchangeRateRequest{})
				require.NoError(t, err)
				require.Equal(t, c.BlockHeight(), r.Height)
			})
			require.Less(t, live, pool)
			require.LessOrEqual(t, cached, uint64(3_000))
			require.LessOrEqual(t, refresh, uint64(150_000))
			t.Logf("positions=%d pool=%d live=%d cached=%d end_block_refresh=%d (%s)", n, pool, live, cached, refresh, elapsed)

			plugins := wasmkeeper.QueryPlugins{Grpc: wasmkeeper.AcceptListGrpcQuerier(custom_queriers.AcceptedQueries(), f.s.App.GRPCQueryRouter(), f.s.EncodingConfig.Marshaler)}
			paths := []string{custom_queriers.LiquidStakingRatePath, custom_queriers.LiquidStakingCommittedRatePath}
			// Measure just the query handler in an already-running execution.
			for _, path := range paths {
				cost := meter(func(c sdk.Context) {
					h := wasmkeeper.NewQueryHandler(c, plugins, f.users[0], wasmtypes.NewDefaultWasmGasRegister())
					for range 10 {
						_, err := h.Query(vm.QueryRequest{Grpc: &vm.GrpcQuery{Path: path, Data: []byte{}}}, 100_000_000_000)
						require.NoError(t, err)
					}
				})
				t.Logf("%s ten host gRPC calls=%d", path, cost)
			}

			// The first read must precede pinning; both instances share code.
			for _, pin := range []bool{false, true} {
				read := f.rateReader(testdata.ReflectContractWasm(), pin)
				for _, path := range paths {
					grpc := meter(func(c sdk.Context) { read(c, path, true) })
					stargate := meter(func(c sdk.Context) { read(c, path, false) })
					t.Logf("%s pinned=%v gRPC=%d Stargate=%d", path, pin, grpc, stargate)
				}
			}
		})
	}
}
