package keeper_test

import (
	"testing"
	"time"

	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
	"github.com/stretchr/testify/require"

	"github.com/terra-money/core/v2/x/liquidstaking/types"
)

// prototype builds the state the deposit-only prototype leaves behind: a
// delegator account that may only mint, rewards paid to the pool itself,
// delegations by fixed weight, a receipt supply held by depositors and one
// stored key.
func prototype(t *testing.T, enabled bool, staked []int64, weights []uint64, supply, cash int64) *fixture {
	t.Helper()
	f := bareFixture(t, 3, 10_000_000)
	pool := f.k.DelegatorAddress()
	account := authtypes.NewEmptyModuleAccount(types.DelegatorAccount, authtypes.Minter)
	f.app.AccountKeeper.SetModuleAccount(f.ctx, f.app.AccountKeeper.NewAccount(f.ctx, account).(sdk.ModuleAccountI))
	require.NoError(t, f.app.DistrKeeper.SetDelegatorWithdrawAddr(f.ctx, pool, pool))

	var old types.PrototypeParams
	old.Enabled = enabled
	for i, amount := range staked {
		coins := sdk.NewCoins(sdk.NewInt64Coin(bond, amount))
		require.NoError(t, f.app.BankKeeper.MintCoins(f.ctx, types.DelegatorAccount, coins))
		v, err := f.app.StakingKeeper.GetValidator(f.ctx, f.vals[i].addr)
		require.NoError(t, err)
		_, err = f.app.StakingKeeper.Delegate(f.ctx, pool, math.NewInt(amount), stakingtypes.Unbonded, v, true)
		require.NoError(t, err)
	}
	for i, w := range weights {
		old.Targets = append(old.Targets, types.ValidatorWeight{Validator: f.vals[i].addr.String(), Weight: w})
	}
	if supply > 0 {
		receipts := sdk.NewCoins(sdk.NewInt64Coin(receipt, supply))
		require.NoError(t, f.app.BankKeeper.MintCoins(f.ctx, types.DelegatorAccount, receipts))
		require.NoError(t, f.app.BankKeeper.SendCoinsFromModuleToAccount(f.ctx, types.DelegatorAccount, f.users[0], receipts))
	}
	if cash > 0 {
		require.NoError(t, f.app.BankKeeper.MintCoins(f.ctx, types.DelegatorAccount, sdk.NewCoins(sdk.NewInt64Coin(bond, cash))))
	}
	raw, err := f.s.EncodingConfig.Marshaler.Marshal(&old)
	require.NoError(t, err)
	require.NoError(t, f.k.SetRaw(f.ctx, types.ParamsKey.Bytes(), raw))
	return f
}

// A chain that ran the prototype keeps its pool: the delegations become
// positions, the receipts keep their value, the roster becomes the first
// policy revision and the pool can then do what the prototype could not,
// close an exit batch.
func TestPrototypeStateIsImported(t *testing.T) {
	f := prototype(t, true, []int64{600_000, 400_000}, []uint64{3, 2}, 1_000_000, 77)
	alice := f.users[0]
	require.NoError(t, f.k.MigratePrototype(f.ctx))

	params, err := f.k.Params.Get(f.ctx)
	require.NoError(t, err)
	require.Equal(t, types.DefaultParams(), params)
	require.False(t, f.paused().Paused, f.paused().Reason)
	account := f.app.AccountKeeper.GetModuleAccount(f.ctx, types.DelegatorAccount)
	require.True(t, account.HasPermission(authtypes.Burner))
	withdraw, err := f.app.DistrKeeper.GetDelegatorWithdrawAddr(f.ctx, f.k.DelegatorAddress())
	require.NoError(t, err)
	require.Equal(t, f.k.RewardsAddress(), withdraw)

	// The pool is where it was. The balance the prototype never counted has
	// left the delegator account, and the locked shares are the only new
	// receipts.
	require.EqualValues(t, 600_000, f.k.Delegated(f.ctx, f.vals[0].addr).Int64())
	require.EqualValues(t, 400_000, f.k.Delegated(f.ctx, f.vals[1].addr).Int64())
	require.Zero(t, f.bal(f.k.DelegatorAddress(), bond))
	require.EqualValues(t, 77, f.bal(f.k.RewardsAddress(), bond))
	require.EqualValues(t, 1_000_000, f.bal(alice, receipt))
	require.EqualValues(t, 1_001_000, f.supply())
	require.EqualValues(t, 1_000, f.bal(f.k.DelegatorAddress(), receipt))
	exported, err := f.k.ExportGenesis(f.ctx)
	require.NoError(t, err)
	require.NoError(t, exported.Validate())
	require.Len(t, exported.Positions, 2)
	require.Equal(t, "1001000", exported.Accounting.Supply.String())
	require.Equal(t, "1000", exported.Accounting.LockedShares.String())
	require.Equal(t, "1001000", exported.Epoch.SupplyAtBoundary.String())
	require.Len(t, exported.Revisions, 1)
	require.EqualValues(t, 1, exported.Revisions[0].FirstEpoch)
	require.Len(t, exported.Revisions[0].Weights, 2)

	// No validator is eligible before the first boundary.
	_, err = f.deposit(alice, 1_000_000, 0)
	require.ErrorIs(t, err, types.ErrNoEligible)
	f.boundary()
	require.EqualValues(t, 1, f.epoch().ActiveRevision)
	require.Len(t, f.epoch().Eligible, 2)

	// The first deposit settles before it prices, so it takes no part of
	// what the pool held before it: 1,000,077 backs 1,001,000 shares.
	minted, err := f.deposit(alice, 1_000_077, 0)
	require.NoError(t, err)
	require.EqualValues(t, 1_001_000, minted.Int64())
	require.EqualValues(t, 2_000_154, f.backing())
	require.Zero(t, f.bal(f.k.RewardsAddress(), bond))

	// A batch closes, which needs the burn permission the import added.
	f.redeem(alice, 500_500)
	report := f.boundary()
	require.True(t, stepOK(t, report, types.StepClose), stepReason(report, types.StepClose))
	closed := f.batch(1)
	require.Equal(t, types.BATCH_STATUS_UNBONDING, closed.Status)
	require.EqualValues(t, 500_038, closed.Principal.Int64())
	require.EqualValues(t, 1_501_500, f.supply())
	f.endBlock(time.Second)
	require.False(t, f.paused().Paused, f.paused().Reason)
}

// Deposits stay off when governance had switched the prototype off, and a
// prototype that was never configured imports as an empty module.
func TestPrototypeImportKeepsDepositsOffAndHandlesAnEmptyPool(t *testing.T) {
	f := prototype(t, false, []int64{500_000}, []uint64{1}, 500_000, 0)
	require.NoError(t, f.k.MigratePrototype(f.ctx))
	// Governance's switch carries over. It is not the automatic pause.
	require.False(t, f.paused().Paused, f.paused().Reason)
	params, err := f.k.Params.Get(f.ctx)
	require.NoError(t, err)
	require.True(t, params.DepositsDisabled)
	f.boundary()
	_, err = f.deposit(f.users[0], 1_000_000, 0)
	require.ErrorIs(t, err, types.ErrDepositsDisabled)
	// Exits do not depend on the switch.
	f.redeem(f.users[0], 100_000)
	report := f.boundary()
	require.True(t, stepOK(t, report, types.StepClose), stepReason(report, types.StepClose))
	require.Equal(t, types.BATCH_STATUS_UNBONDING, f.batch(1).Status)

	empty := prototype(t, false, nil, nil, 0, 0)
	require.NoError(t, empty.k.MigratePrototype(empty.ctx))
	require.False(t, empty.paused().Paused)
	require.Zero(t, empty.supply())
	exported, err := empty.k.ExportGenesis(empty.ctx)
	require.NoError(t, err)
	require.Empty(t, exported.Revisions)
	require.True(t, exported.Accounting.LockedShares.IsZero())

	// Receipts with nothing delegated import, and deposits are refused
	// until the two are reconciled.
	odd := prototype(t, true, nil, []uint64{1}, 1_000, 0)
	require.NoError(t, odd.k.MigratePrototype(odd.ctx))
	odd.boundary()
	_, err = odd.deposit(odd.users[0], 1_000_000, 0)
	require.ErrorIs(t, err, types.ErrNeedsReconcile)

	// State the module cannot account for pauses it and does not stop the
	// upgrade: here, an undelegation no batch owns.
	odd = prototype(t, true, []int64{500_000}, []uint64{1}, 500_000, 0)
	_, _, err = odd.app.StakingKeeper.Undelegate(odd.ctx, odd.k.DelegatorAddress(), odd.vals[0].addr, math.LegacyNewDec(1_000))
	require.NoError(t, err)
	require.NoError(t, odd.k.MigratePrototype(odd.ctx))
	require.True(t, odd.paused().Paused)
	require.Contains(t, odd.paused().Reason, "imported state failed the invariant check")
	exported, err = odd.k.ExportGenesis(odd.ctx)
	require.NoError(t, err)
	require.NoError(t, exported.Validate())
}
