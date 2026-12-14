package keeper_test

import (
	"testing"
	"time"

	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	govkeeper "github.com/cosmos/cosmos-sdk/x/gov/keeper"
	v1 "github.com/cosmos/cosmos-sdk/x/gov/types/v1"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
	"github.com/stretchr/testify/require"

	"github.com/terra-money/core/v2/x/liquidstaking/keeper"
	"github.com/terra-money/core/v2/x/liquidstaking/types"
)

// Governance chooses how the module's stake counts in a tally. As the module
// starts, it counts with the validator it is delegated to, exactly as the
// SDK's own tally has it. Switched out, it gives no validator a vote and is
// left out of the quorum base, at the validator's current exchange rate. The
// application's governance keeper follows the switch from one tally to the
// next.
func TestGovernanceSwitchForModuleStake(t *testing.T) {
	require.False(t, types.DefaultParams().ExcludeStakeFromGovernance, "the module starts with its stake counted")

	f := newFixture(t, 2, 10_000_000, func(p *types.Params) { p.MinInitialDeposit = math.NewInt(1_000_000) })
	f.activate(1, 1)
	alice, bob := f.users[0], f.users[1]
	f.mustDeposit(alice, 10_000_000)

	pool := authtypes.NewModuleAddress(types.DelegatorAccount)
	held := f.vals[0]
	if _, err := f.app.StakingKeeper.GetDelegation(f.ctx, pool, held.addr); err != nil {
		held = f.vals[1]
	}
	v, err := f.app.StakingKeeper.GetValidator(f.ctx, held.addr)
	require.NoError(t, err)
	require.NoError(t, f.s.FundAcc(bob, sdk.NewCoins(sdk.NewInt64Coin(bond, 5_000_000))))
	_, err = f.app.StakingKeeper.Delegate(f.ctx, bob, math.NewInt(5_000_000), stakingtypes.Unbonded, v, true)
	require.NoError(t, err)

	// A 10% slash leaves 9 from the operator, 9 from the module and 4.5 from
	// bob. The infraction comes a block after the deposit.
	f.endBlock(time.Second)
	f.endBlock(time.Second)
	_, err = f.app.StakingKeeper.Slash(f.ctx, held.cons, f.ctx.BlockHeight()-1, 25, math.LegacyMustNewDecFromStr("0.1"))
	require.NoError(t, err)
	require.EqualValues(t, 9_000_000, f.backing())

	require.NoError(t, f.app.GovKeeper.Params.Set(f.ctx, v1.DefaultParams()))
	proposal, err := f.app.GovKeeper.SubmitProposal(f.ctx, nil, "", "title", "summary", alice, false)
	require.NoError(t, err)
	require.NoError(t, f.app.GovKeeper.ActivateVotingPeriod(f.ctx, proposal))
	vote := func(ctx sdk.Context, voter sdk.AccAddress, option v1.VoteOption) {
		require.NoError(t, f.app.GovKeeper.AddVote(ctx, proposal.Id, voter, v1.NewNonSplitVoteOption(option), ""))
	}
	vote(f.ctx, sdk.AccAddress(held.addr), v1.OptionYes)
	vote(f.ctx, bob, v1.OptionNo)

	// Each tally removes the votes it reads, so each runs on its own copy.
	native, _ := f.ctx.CacheContext()
	_, nativeBase, nativeResults, err := govkeeper.NewDefaultCalculateVoteResultsAndVotingPower(f.app.StakingKeeper)(native, f.app.GovKeeper, proposal)
	require.NoError(t, err)
	require.Equal(t, "18000000.000000000000000000", nativeResults[v1.OptionYes].String(), "natively the validator inherits the module's stake")

	tally := keeper.NewTally(f.app.StakingKeeper, f.app.AccountKeeper.AddressCodec(), f.k.StakeExcludedFromGovernance)
	wired := func() v1.TallyResult {
		ctx, _ := f.ctx.CacheContext()
		_, _, result, err := f.app.GovKeeper.Tally(ctx, proposal)
		require.NoError(t, err)
		return result
	}

	// Counted: the validator that voted carries the module's 9 with its own 9.
	require.False(t, f.k.StakeExcludedFromGovernance(f.ctx))
	counted, _ := f.ctx.CacheContext()
	voting, base, results, err := tally(counted, f.app.GovKeeper, proposal)
	require.NoError(t, err)
	require.Equal(t, nativeResults, results)
	require.Equal(t, "22500000.000000000000000000", voting.String())
	require.Equal(t, nativeBase, base, "the module's stake is in the quorum base")
	require.Equal(t, "18000000", wired().YesCount)
	require.Equal(t, "4500000", wired().NoCount)

	// Governance switches the module's stake out of the tally.
	params, err := f.k.Params.Get(f.ctx)
	require.NoError(t, err)
	params.ExcludeStakeFromGovernance = true
	_, err = keeper.NewMsgServerImpl(f.k).UpdateParams(f.ctx, &types.MsgUpdateParams{Authority: f.k.Authority(), Params: params})
	require.NoError(t, err)
	require.True(t, f.k.StakeExcludedFromGovernance(f.ctx))

	ours, _ := f.ctx.CacheContext()
	voting, base, results, err = tally(ours, f.app.GovKeeper, proposal)
	require.NoError(t, err)
	require.Equal(t, "9000000.000000000000000000", results[v1.OptionYes].String())
	require.Equal(t, "4500000.000000000000000000", results[v1.OptionNo].String())
	require.Equal(t, "13500000.000000000000000000", voting.String())
	require.Equal(t, nativeBase.SubRaw(9_000_000), base, "quorum is measured over stake that can vote")

	// The application's governance keeper uses this tally.
	require.Equal(t, "9000000", wired().YesCount)
	require.Equal(t, "4500000", wired().NoCount)

	// A validator that holds only module stake besides its own votes with its own.
	other := f.vals[0]
	if other.addr.Equals(held.addr) {
		other = f.vals[1]
	}
	alone, _ := f.ctx.CacheContext()
	vote(alone, sdk.AccAddress(other.addr), v1.OptionAbstain)
	_, _, results, err = tally(alone, f.app.GovKeeper, proposal)
	require.NoError(t, err)
	require.Equal(t, "10000000.000000000000000000", results[v1.OptionAbstain].String())

	// Switched back, the validator that holds the module's stake carries it
	// again.
	params.ExcludeStakeFromGovernance = false
	_, err = keeper.NewMsgServerImpl(f.k).UpdateParams(f.ctx, &types.MsgUpdateParams{Authority: f.k.Authority(), Params: params})
	require.NoError(t, err)
	back, _ := f.ctx.CacheContext()
	vote(back, sdk.AccAddress(other.addr), v1.OptionAbstain)
	_, _, results, err = tally(back, f.app.GovKeeper, proposal)
	require.NoError(t, err)
	require.Equal(t, "10000000.000000000000000000", results[v1.OptionAbstain].String(), "the whole deposit went to the other validator")
	require.Equal(t, "18000000.000000000000000000", results[v1.OptionYes].String())
}
