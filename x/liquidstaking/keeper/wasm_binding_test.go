package keeper_test

import (
	"bytes"
	"strconv"
	"testing"

	"cosmossdk.io/math"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"

	"github.com/terra-money/core/v2/x/liquidstaking/keeper"
	"github.com/terra-money/core/v2/x/liquidstaking/types"
)

func (f *fixture) preview(addr sdk.AccAddress, amount string) *types.QueryDepositPreviewResponse {
	f.t.Helper()
	q := keeper.NewQueryServerImpl(f.k)
	state, err := q.WasmSnapshot(f.ctx, &types.QueryWasmSnapshotRequest{})
	require.NoError(f.t, err)
	before := f.snapshot(addr)
	supply := f.app.BankKeeper.GetSupply(f.ctx, bond)
	events := len(f.ctx.EventManager().Events())
	req := &types.QueryDepositPreviewRequest{Depositor: addr.String(), Amount: amount}
	gas := f.ctx.GasMeter().GasConsumed()
	res, err := q.DepositPreview(f.ctx, req)
	require.NoError(f.t, err)
	require.Greater(f.t, f.ctx.GasMeter().GasConsumed(), gas)
	require.Equal(f.t, *state, res.Snapshot)
	again, err := q.DepositPreview(f.ctx, req)
	require.NoError(f.t, err)
	require.Equal(f.t, res, again)
	require.Equal(f.t, before, f.snapshot(addr))
	require.Equal(f.t, supply, f.app.BankKeeper.GetSupply(f.ctx, bond))
	require.Len(f.t, f.ctx.EventManager().Events(), events)
	if !res.Ok {
		require.Equal(f.t, types.ModuleName, res.Codespace)
		require.Empty(f.t, res.BHat)
		require.Empty(f.t, res.SHat)
		require.Empty(f.t, res.RateCeilBps)
	}
	return res
}

func TestPreviewCompoundsWithoutFundingOrCommitting(t *testing.T) {
	f := newFixture(t, 1, 1_000_000, nil)
	f.activate(1)
	alice, bob := f.users[0], f.users[1]
	unfunded := sdk.AccAddress(bytes.Repeat([]byte{55}, 32))
	bootstrap := f.preview(unfunded, "1000")
	require.True(t, bootstrap.Ok)
	require.Equal(t, "1000", bootstrap.Requested)
	require.Equal(t, "10000", bootstrap.RateCeilBps)
	require.Nil(t, f.app.AccountKeeper.GetAccount(f.ctx, unfunded))
	f.mustDeposit(alice, 1000)
	f.sendToRewards(alice, 100)
	r := f.preview(unfunded, "110")
	require.True(t, r.Ok)
	require.Equal(t, "100", r.Snapshot.RewardsHeld)
	require.Equal(t, "1000", r.Snapshot.BSafe)
	require.Equal(t, "100", r.Requested)
	require.Equal(t, "11000", r.RateCeilBps)
	require.Equal(t, r, f.preview(bob, "110"))
	require.Equal(t, r.Requested, strconv.FormatInt(f.mustDeposit(bob, 110), 10))
	require.Equal(t, r.BHat, strconv.FormatInt(f.backing(), 10))
	require.Equal(t, r.SHat, strconv.FormatInt(f.supply(), 10))
}

func TestPreviewRefusals(t *testing.T) {
	f := newFixture(t, 2, 10_000_000, nil)
	f.activate(1, 0)
	a := f.users[0]
	f.setParams(func(p *types.Params) { p.MaxValidatorNetworkShareBps = 6000 })
	require.EqualValues(t, 21, f.preview(a, "6000000").Code)
	f.setParams(func(p *types.Params) { p.MaxPoolShareBps = 1000 })
	r := f.preview(a, "2222223")
	require.Equal(t, "2222222", r.Snapshot.PoolCap)
	require.EqualValues(t, 9, r.Code)
	require.Empty(t, r.Requested)
	require.True(t, f.preview(a, "2222222").Ok)
	f.mustDeposit(a, 1000)
	f.setParams(func(p *types.Params) { p.MaxEpochMintFloor = math.NewInt(1050) })
	r = f.preview(a, "51")
	require.EqualValues(t, 8, r.Code)
	require.Equal(t, "51", r.Requested)
	require.Equal(t, "1000", r.Snapshot.Epoch.Minted)
	require.Equal(t, "1050", r.Snapshot.Epoch.Allowance)
	_, err := f.deposit(a, 51, 0)
	require.ErrorIs(t, err, types.ErrMintLimit)
	f.setParams(func(p *types.Params) { p.DepositsDisabled = true })
	r = f.preview(a, "51")
	require.True(t, r.Snapshot.DepositsDisabled)
	require.EqualValues(t, 25, r.Code)
	require.Empty(t, r.Requested)
	f.setParams(func(p *types.Params) { p.DepositsDisabled = false })
	require.NoError(t, f.k.Pause.Set(f.ctx, types.PauseState{Paused: true}))
	r = f.preview(a, "51")
	require.True(t, r.Snapshot.Paused)
	require.EqualValues(t, 2, r.Code)
}

func TestPreviewRejectsInvalidInputAndMissingState(t *testing.T) {
	f := newFixture(t, 1, 1_000_000, nil)
	q := keeper.NewQueryServerImpl(f.k)
	for _, amount := range []string{"", "-1", "+1", "1.1", "340282366920938463463374607431768211456"} {
		_, err := q.DepositPreview(f.ctx, &types.QueryDepositPreviewRequest{Depositor: f.users[0].String(), Amount: amount})
		require.Error(t, err)
	}
	require.EqualValues(t, 3, f.preview(f.users[0], "0").Code)
	require.NoError(t, f.k.Epoch.Remove(f.ctx))
	_, err := q.WasmSnapshot(f.ctx, &types.QueryWasmSnapshotRequest{})
	require.Error(t, err)
	_, err = q.DepositPreview(f.ctx, &types.QueryDepositPreviewRequest{Depositor: f.users[0].String(), Amount: "1000"})
	require.Error(t, err)
}

func TestBindingGasLimit(t *testing.T) {
	f := newFixture(t, 1, 1_000_000, nil)
	f.activate(1)
	q := keeper.NewQueryServerImpl(f.k)
	addr := f.users[0]
	before := f.snapshot(addr)
	cost, _ := f.metered(func(ctx sdk.Context) {
		_, err := q.WasmSnapshot(ctx, &types.QueryWasmSnapshotRequest{})
		require.NoError(t, err)
	})
	require.Positive(t, cost)
	require.Panics(t, func() {
		_, _ = q.WasmSnapshot(f.ctx.WithGasMeter(storetypes.NewGasMeter(cost-1)), &types.QueryWasmSnapshotRequest{})
	})
	req := &types.QueryDepositPreviewRequest{Depositor: addr.String(), Amount: "1000"}
	previewCost, _ := f.metered(func(ctx sdk.Context) {
		r, err := q.DepositPreview(ctx, req)
		require.NoError(t, err)
		require.True(t, r.Ok)
	})
	require.Greater(t, previewCost, cost)
	require.Panics(t, func() {
		_, _ = q.DepositPreview(f.ctx.WithGasMeter(storetypes.NewGasMeter(previewCost-1)), req)
	})
	require.Equal(t, before, f.snapshot(addr))
}
