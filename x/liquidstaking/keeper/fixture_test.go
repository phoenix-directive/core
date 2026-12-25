package keeper_test

import (
	"fmt"
	"testing"
	"time"

	"cosmossdk.io/math"
	"github.com/cosmos/cosmos-sdk/crypto/keys/ed25519"
	sdk "github.com/cosmos/cosmos-sdk/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	distrtypes "github.com/cosmos/cosmos-sdk/x/distribution/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
	"github.com/stretchr/testify/require"

	"github.com/terra-money/core/v2/app/keepers"
	"github.com/terra-money/core/v2/app/test_helpers"
	custombankkeeper "github.com/terra-money/core/v2/x/bank/keeper"
	"github.com/terra-money/core/v2/x/liquidstaking/keeper"
	"github.com/terra-money/core/v2/x/liquidstaking/types"
)

const (
	bond    = "uluna"
	receipt = types.ReceiptDenom
)

type validator struct {
	addr sdk.ValAddress
	cons sdk.ConsAddress
}

// fixture is the real application with bonded validators and the module
// initialised from its default genesis.
type fixture struct {
	t     *testing.T
	s     *test_helpers.AppTestSuite
	ctx   sdk.Context
	app   keepers.TerraAppKeepers
	k     *keeper.Keeper
	vals  []validator
	users []sdk.AccAddress
	ops   int
}

// newFixture bonds n validators with selfStake each. Small test amounts are
// used as written: params lets a test set the minimum sizes it needs.
func newFixture(t *testing.T, n int, selfStake int64, params func(*types.Params)) *fixture {
	t.Helper()
	f := bareFixture(t, n, selfStake)
	g := types.DefaultGenesis()
	g.Params.MinInitialDeposit = math.NewInt(1_000)
	g.Params.MinLockedShares = math.NewInt(100)
	g.Params.MaxPoolShareBps = types.BasisPoints
	// Tests of redelegation switch it on; the rest keep stake where deposits put it.
	g.Params.MovementPageSize = 0
	if params != nil {
		params(&g.Params)
	}
	require.NoError(t, f.k.InitGenesis(f.ctx, *g))
	return f
}

// bareFixture is the application with n bonded validators and a module that
// has no state yet.
func bareFixture(t *testing.T, n int, selfStake int64) *fixture {
	t.Helper()
	s := new(test_helpers.AppTestSuite)
	s.SetT(t)
	s.Setup()
	f := &fixture{t: t, s: s, app: s.App.Keepers, k: s.App.Keepers.LiquidStakingKeeper}
	f.ctx = s.Ctx.WithBlockHeight(10).WithBlockTime(time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC))

	sp := stakingtypes.DefaultParams()
	sp.BondDenom, sp.UnbondingTime, sp.MaxEntries, sp.MaxValidators = bond, 21*24*time.Hour, 7, 100
	require.NoError(t, f.app.StakingKeeper.SetParams(f.ctx, sp))

	for i := 0; i < n; i++ {
		pub := ed25519.GenPrivKey().PubKey()
		operator := s.CreateRandomAccounts(1)[0]
		addr := sdk.ValAddress(operator)
		v, err := stakingtypes.NewValidator(addr.String(), pub, stakingtypes.Description{Moniker: fmt.Sprintf("v%d", i)})
		require.NoError(t, err)
		v.Status = stakingtypes.Bonded
		require.NoError(t, f.app.StakingKeeper.SetValidator(f.ctx, v))
		require.NoError(t, f.app.StakingKeeper.SetValidatorByConsAddr(f.ctx, v))
		require.NoError(t, f.app.StakingKeeper.Hooks().AfterValidatorCreated(f.ctx, addr))
		require.NoError(t, s.FundAcc(operator, sdk.NewCoins(sdk.NewInt64Coin(bond, selfStake))))
		_, err = f.app.StakingKeeper.Delegate(f.ctx, operator, math.NewInt(selfStake), stakingtypes.Unbonded, v, true)
		require.NoError(t, err)
		f.vals = append(f.vals, validator{addr: addr, cons: sdk.ConsAddress(pub.Address())})
	}
	// Order the validators by address, the order the module uses for ties.
	for i := range f.vals {
		for j := i + 1; j < len(f.vals); j++ {
			if string(f.vals[j].addr) < string(f.vals[i].addr) {
				f.vals[i], f.vals[j] = f.vals[j], f.vals[i]
			}
		}
	}
	f.users = s.CreateRandomAccounts(4)
	return f
}

func (f *fixture) epoch() types.EpochState {
	e, err := f.k.Epoch.Get(f.ctx)
	require.NoError(f.t, err)
	return e
}

// endBlock moves to the next block and runs the module's end block and
// then x/staking's, the order the application uses.
func (f *fixture) endBlock(elapsed time.Duration) {
	f.ctx = f.ctx.WithBlockHeight(f.ctx.BlockHeight() + 1).WithBlockTime(f.ctx.BlockTime().Add(elapsed))
	require.NoError(f.t, f.k.EndBlocker(f.ctx))
	_, err := f.app.StakingKeeper.EndBlocker(f.ctx)
	require.NoError(f.t, err)
}

// boundary runs the next epoch boundary and returns its report.
func (f *fixture) boundary() types.BoundaryReport {
	before := f.epoch()
	f.endBlock(before.NextBoundary.Sub(f.ctx.BlockTime()))
	after := f.epoch()
	require.Equal(f.t, before.Number+1, after.Number, "the boundary did not run")
	report, err := f.k.Reports.Get(f.ctx, after.Number)
	require.NoError(f.t, err)
	return report
}

func stepOK(t *testing.T, report types.BoundaryReport, step string) bool {
	t.Helper()
	for _, s := range report.Steps {
		if s.Step == step {
			return s.Ok
		}
	}
	t.Fatalf("report has no %s step", step)
	return false
}

func stepReason(report types.BoundaryReport, step string) string {
	for _, s := range report.Steps {
		if s.Step == step {
			return s.Reason
		}
	}
	return ""
}

// activate schedules a weight table for the next epoch and runs the boundary
// that activates it. Weights are given in validator order.
func (f *fixture) activate(weights ...uint64) types.BoundaryReport {
	f.schedule(weights...)
	return f.boundary()
}

func (f *fixture) schedule(weights ...uint64) {
	e := f.epoch()
	latest := e.ActiveRevision
	require.NoError(f.t, f.k.Revisions.Walk(f.ctx, nil, func(v uint64, _ types.PolicyRevision) (bool, error) {
		if v > latest {
			latest = v
		}
		return false, nil
	}))
	rev := types.PolicyRevision{Version: latest + 1, FirstEpoch: e.Number + 1}
	for i, w := range weights {
		if w > 0 {
			rev.Weights = append(rev.Weights, types.ValidatorWeight{Validator: f.vals[i].addr.String(), Weight: w})
		}
	}
	require.NoError(f.t, f.k.SchedulePolicyRevision(f.ctx, rev))
}

func (f *fixture) deposit(user sdk.AccAddress, amount, minShares int64) (math.Int, error) {
	f.ops++
	minted, _, err := f.k.Deposit(f.ctx, user, user, sdk.NewInt64Coin(bond, amount), math.NewInt(minShares), 0, fmt.Sprintf("op-%d", f.ops))
	return minted, err
}

func (f *fixture) mustDeposit(user sdk.AccAddress, amount int64) int64 {
	minted, err := f.deposit(user, amount, 0)
	require.NoError(f.t, err)
	return minted.Int64()
}

func (f *fixture) bal(addr sdk.AccAddress, denom string) int64 {
	return f.app.BankKeeper.GetBalance(f.ctx, addr, denom).Amount.Int64()
}

func (f *fixture) supply() int64  { return f.k.Supply(f.ctx).Amount.Int64() }
func (f *fixture) backing() int64 { return f.k.Backing(f.ctx).Int64() }

// accrue gives a validator's delegators rewards through x/distribution, as a
// block's fees and inflation would. They stay at the validator until they
// are withdrawn.
func (f *fixture) accrue(v validator, amount int64) {
	reward := sdk.NewCoins(sdk.NewInt64Coin(bond, amount))
	require.NoError(f.t, f.s.FundModule(distrtypes.ModuleName, reward))
	val, err := f.app.StakingKeeper.GetValidator(f.ctx, v.addr)
	require.NoError(f.t, err)
	require.NoError(f.t, f.app.DistrKeeper.AllocateTokensToValidator(f.ctx, val, sdk.NewDecCoinsFromCoins(reward...)))
}

// sendToRewards puts coins in the rewards account by an ordinary transfer.
func (f *fixture) sendToRewards(from sdk.AccAddress, amount int64) {
	_, err := custombankkeeper.NewMsgServerImpl(f.app.BankKeeper).Send(f.ctx, &banktypes.MsgSend{
		FromAddress: from.String(), ToAddress: f.k.RewardsAddress().String(), Amount: sdk.NewCoins(sdk.NewInt64Coin(bond, amount)),
	})
	require.NoError(f.t, err)
}

func (f *fixture) batch(id uint64) types.Batch {
	b, err := f.k.Batches.Get(f.ctx, id)
	require.NoError(f.t, err)
	return b
}

func (f *fixture) openBatch() types.Batch {
	id, err := f.k.OpenBatchID.Get(f.ctx)
	require.NoError(f.t, err)
	return f.batch(id)
}

func (f *fixture) claim(batch uint64, recipient sdk.AccAddress) (int64, error) {
	paid, err := f.k.Claim(f.ctx, batch, []sdk.AccAddress{recipient})
	return paid.Int64(), err
}

// snapshot returns the balances and module totals a refused operation must
// leave unchanged.
func (f *fixture) snapshot(user sdk.AccAddress) [5]int64 {
	return [5]int64{f.bal(user, bond), f.bal(user, receipt), f.supply(), f.backing(), f.bal(f.k.DelegatorAddress(), bond)}
}
