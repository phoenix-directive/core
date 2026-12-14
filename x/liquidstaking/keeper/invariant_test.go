package keeper_test

import (
	"errors"
	"testing"
	"time"

	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
	"github.com/stretchr/testify/require"

	"github.com/terra-money/core/v2/x/liquidstaking/keeper"
	"github.com/terra-money/core/v2/x/liquidstaking/types"
)

func (f *fixture) paused() types.PauseState {
	res, err := keeper.NewQueryServerImpl(f.k).Pool(f.ctx, &types.QueryPoolRequest{})
	require.NoError(f.t, err)
	return res.Pause
}

func (f *fixture) accounting() types.Accounting {
	res, err := keeper.NewQueryServerImpl(f.k).Pool(f.ctx, &types.QueryPoolRequest{})
	require.NoError(f.t, err)
	return res.Accounting
}

func (f *fixture) clearPause(authority string) error {
	// A message runs in its own cache, so a refused clear keeps nothing.
	cache, commit := f.ctx.CacheContext()
	_, err := keeper.NewMsgServerImpl(f.k).ClearPause(cache, &types.MsgClearPause{Authority: authority})
	if err == nil {
		commit()
	}
	return err
}

// The module's totals follow every operation, and ordinary events - a slash,
// a holder burning receipts, a transfer into a module account - never pause it.
func TestOrdinaryEventsDoNotPause(t *testing.T) {
	f := newFixture(t, 2, 10_000_000, nil)
	f.activate(1, 1)
	alice, bob := f.users[0], f.users[1]
	f.mustDeposit(alice, 10_000_000)
	f.mustDeposit(bob, 10_000_000)
	require.Equal(t, "20000000", f.accounting().Supply.String())
	require.Equal(t, "100", f.accounting().LockedShares.String())

	_, err := f.k.Redeem(f.ctx, alice, alice, math.NewInt(4_000_000))
	require.NoError(t, err)
	require.Equal(t, "4000000", f.accounting().EscrowedShares.String())
	require.NoError(t, f.k.CancelRedeem(f.ctx, alice, math.NewInt(1_000_000)))
	require.Equal(t, "3000000", f.accounting().EscrowedShares.String())

	// A slash is recorded by the staking hook and explains the lower value.
	f.endBlock(time.Minute)
	f.endBlock(time.Minute)
	_, err = f.app.StakingKeeper.Slash(f.ctx, f.vals[0].cons, f.ctx.BlockHeight()-1, 20, math.LegacyMustNewDecFromStr("0.1"))
	require.NoError(t, err)
	// A deposit in the block of the slash passes its preflight.
	f.mustDeposit(bob, 1_000_000)
	f.endBlock(time.Minute)
	require.False(t, f.paused().Paused, f.paused().Reason)

	// A holder burns receipts through another module. Supply falls below what
	// the module issued, which only raises the rate.
	burn := sdk.NewCoins(sdk.NewInt64Coin(receipt, 500_000))
	require.NoError(t, f.app.BankKeeper.SendCoinsFromAccountToModule(f.ctx, bob, govtypes.ModuleName, burn))
	require.NoError(t, f.app.BankKeeper.BurnCoins(f.ctx, govtypes.ModuleName, burn))
	// Receipts sent to the module account are not escrow and break nothing.
	require.NoError(t, f.app.BankKeeper.SendCoinsFromAccountToModule(f.ctx, bob, types.DelegatorAccount, burn))
	f.mustDeposit(bob, 1_000_000)

	// The close burns the escrow; maturity and the claim settle the proceeds.
	report := f.boundary()
	require.True(t, stepOK(t, report, types.StepClose), stepReason(report, types.StepClose))
	acc := f.accounting()
	require.True(t, acc.EscrowedShares.IsZero(), acc.EscrowedShares.String())
	require.Equal(t, f.supply()+500_000, acc.Supply.Int64(), "issued shares exceed supply by exactly the outside burn")
	f.endBlock(22 * 24 * time.Hour)
	unpaid := f.accounting().UnpaidProceeds
	require.True(t, unpaid.IsPositive())
	paid, err := f.claim(1, alice)
	require.NoError(t, err)
	require.Equal(t, unpaid.Int64(), paid)
	require.True(t, f.accounting().UnpaidProceeds.IsZero())
	f.endBlock(time.Minute)
	require.False(t, f.paused().Paused, f.paused().Reason)
}

// State the module cannot explain refuses deposits at once, pauses at the end
// of the block and stays paused until the invariants pass and governance
// clears it. Exits stay open throughout.
func TestUnexplainedStatePausesTheModule(t *testing.T) {
	authority := func(f *fixture) string { return f.k.Authority() }

	t.Run("unbacked receipts", func(t *testing.T) {
		f := newFixture(t, 2, 10_000_000, nil)
		f.activate(1, 1)
		alice, bob := f.users[0], f.users[1]
		f.mustDeposit(alice, 10_000_000)
		_, err := f.k.Redeem(f.ctx, alice, alice, math.NewInt(2_000_000))
		require.NoError(t, err)

		forged := sdk.NewCoins(sdk.NewInt64Coin(receipt, 5_000_000))
		require.NoError(t, f.app.BankKeeper.MintCoins(f.ctx, types.DelegatorAccount, forged))
		require.NoError(t, f.app.BankKeeper.SendCoinsFromModuleToAccount(f.ctx, types.DelegatorAccount, bob, forged))

		before := f.snapshot(alice)
		_, err = f.deposit(alice, 1_000_000, 0)
		require.ErrorIs(t, err, types.ErrInvariant)
		require.ErrorIs(t, f.k.Donate(f.ctx, alice, sdk.NewInt64Coin(bond, 1_000)), types.ErrInvariant)
		require.Equal(t, before, f.snapshot(alice))
		require.False(t, f.paused().Paused, "a refused transaction cannot keep a pause")

		f.endBlock(time.Minute)
		pause := f.paused()
		require.True(t, pause.Paused)
		require.Contains(t, pause.Reason, "receipt supply is 15000000; the module issued 10000000")
		require.Equal(t, f.ctx.BlockHeight(), pause.Height)
		_, err = f.deposit(alice, 1_000_000, 0)
		require.ErrorIs(t, err, types.ErrPaused)

		// Exits stay open: queue, close, mature and claim.
		_, err = f.k.Redeem(f.ctx, alice, alice, math.NewInt(1_000_000))
		require.NoError(t, err)
		report := f.boundary()
		require.True(t, stepOK(t, report, types.StepClose), stepReason(report, types.StepClose))
		f.endBlock(22 * 24 * time.Hour)
		paid, err := f.claim(1, alice)
		require.NoError(t, err)
		require.Positive(t, paid)

		// Governance cannot clear the pause while the state is still wrong.
		require.ErrorIs(t, f.clearPause(authority(f)), types.ErrInvariant)
		require.True(t, f.paused().Paused)
		// Once the forged receipts are gone it can, and only governance.
		require.NoError(t, f.app.BankKeeper.SendCoinsFromAccountToModule(f.ctx, bob, govtypes.ModuleName, forged))
		require.NoError(t, f.app.BankKeeper.BurnCoins(f.ctx, govtypes.ModuleName, forged))
		require.Error(t, f.clearPause(alice.String()))
		require.True(t, f.paused().Paused)
		require.NoError(t, f.clearPause(authority(f)))
		require.False(t, f.paused().Paused)
		f.mustDeposit(alice, 1_000_000)
		f.endBlock(time.Minute)
		require.False(t, f.paused().Paused, f.paused().Reason)
	})

	t.Run("stake the module did not delegate", func(t *testing.T) {
		f := newFixture(t, 2, 10_000_000, nil)
		f.activate(1, 1)
		f.mustDeposit(f.users[0], 10_000_000)
		pool := f.k.DelegatorAddress()
		v, err := f.app.StakingKeeper.GetValidator(f.ctx, f.vals[0].addr)
		require.NoError(t, err)
		stray := sdk.NewCoins(sdk.NewInt64Coin(bond, 1_000))
		require.NoError(t, f.s.FundAcc(f.users[1], stray))
		require.NoError(t, f.app.BankKeeper.SendCoinsFromAccountToModule(f.ctx, f.users[1], types.DelegatorAccount, stray))
		_, err = f.app.StakingKeeper.Delegate(f.ctx, pool, math.NewInt(1_000), stakingtypes.Unbonded, v, true)
		require.NoError(t, err)
		f.endBlock(time.Minute)
		require.True(t, f.paused().Paused)
		require.Regexp(t, "has no module record|shares; the module recorded", f.paused().Reason)
	})

	t.Run("value lost without a slash", func(t *testing.T) {
		f := newFixture(t, 1, 10_000_000, nil)
		f.activate(1)
		f.mustDeposit(f.users[0], 10_000_000)
		f.endBlock(time.Minute)
		v, err := f.app.StakingKeeper.GetValidator(f.ctx, f.vals[0].addr)
		require.NoError(t, err)
		v.Tokens = v.Tokens.SubRaw(1_000_000)
		require.NoError(t, f.app.StakingKeeper.SetValidator(f.ctx, v))
		_, err = f.deposit(f.users[0], 1_000_000, 0)
		require.ErrorIs(t, err, types.ErrInvariant)
		f.endBlock(time.Minute)
		require.True(t, f.paused().Paused)
		require.Contains(t, f.paused().Reason, "with no slash recorded")
	})

	t.Run("an unbonding entry the module does not know", func(t *testing.T) {
		f := newFixture(t, 1, 10_000_000, nil)
		f.activate(1)
		f.mustDeposit(f.users[0], 10_000_000)
		_, _, err := f.app.StakingKeeper.Undelegate(f.ctx, f.k.DelegatorAddress(), f.vals[0].addr, math.LegacyNewDec(1_000))
		require.NoError(t, err)
		f.endBlock(time.Minute)
		require.True(t, f.paused().Paused)
	})

	t.Run("a check that cannot finish", func(t *testing.T) {
		for name, fault := range map[string]func(string) error{
			"error": func(p string) error {
				if p == "step:"+types.StepInvariants {
					return errors.New("injected")
				}
				return nil
			},
			"panic": func(p string) error {
				if p == "step:"+types.StepInvariants {
					panic("injected panic")
				}
				return nil
			},
		} {
			f := newFixture(t, 1, 10_000_000, nil)
			f.activate(1)
			f.mustDeposit(f.users[0], 10_000_000)
			f.k.SetFault(fault)
			f.endBlock(time.Minute)
			f.k.SetFault(nil)
			require.True(t, f.paused().Paused, name)
			require.Contains(t, f.paused().Reason, "injected", name)
			// The state was sound all along, so governance can clear it.
			require.NoError(t, f.clearPause(authority(f)), name)
			f.mustDeposit(f.users[0], 1_000_000)
		}
		// Running out of gas pauses too.
		f := newFixture(t, 1, 10_000_000, func(p *types.Params) { p.BoundaryStepGas = 1_000 })
		f.endBlock(time.Minute)
		require.True(t, f.paused().Paused)
		require.Contains(t, f.paused().Reason, "gas limit")
	})
}

// The records survive export and import, and the imported state passes.
func TestAccountingSurvivesGenesis(t *testing.T) {
	f := newFixture(t, 2, 10_000_000, nil)
	f.activate(1, 1)
	f.mustDeposit(f.users[0], 10_000_000)
	_, err := f.k.Redeem(f.ctx, f.users[0], f.users[0], math.NewInt(1_000_000))
	require.NoError(t, err)
	exported, err := f.k.ExportGenesis(f.ctx)
	require.NoError(t, err)
	require.NoError(t, exported.Validate())
	require.Len(t, exported.Positions, 1)
	require.Equal(t, "10000000", exported.Accounting.Supply.String())
	require.Equal(t, "1000000", exported.Accounting.EscrowedShares.String())
}
