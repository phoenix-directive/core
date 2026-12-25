package keepers_test

import (
	"context"
	"testing"
	"time"

	"cosmossdk.io/math"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	"github.com/cosmos/cosmos-sdk/x/auth/vesting"
	vestingtypes "github.com/cosmos/cosmos-sdk/x/auth/vesting/types"
	distrkeeper "github.com/cosmos/cosmos-sdk/x/distribution/keeper"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"

	"github.com/terra-money/core/v2/x/alliance/testutil"
)

// A donation may clear delegations worth less than one base unit. Removing one
// must also settle x/distribution. Otherwise its starting info and historical
// reference outlive the delegation and distribution/reference-count breaks,
// which panics a zero-height export and any node using --inv-check-period.
func TestVestingDonationSettlesDustDelegation(t *testing.T) {
	app := testutil.Setup(t)
	ctx := app.NewContext(false).WithBlockHeight(2).WithBlockTime(time.Unix(1_700_000_000, 0).UTC())
	sk, dk := app.StakingKeeper, app.DistrKeeper
	vals, err := sk.GetAllValidators(ctx)
	require.NoError(t, err)
	require.Len(t, vals, 1)
	valAddr, err := sdk.ValAddressFromBech32(vals[0].GetOperator())
	require.NoError(t, err)
	checkReferences := func() {
		t.Helper()
		msg, broken := distrkeeper.ReferenceCountInvariant(dk)(ctx)
		require.False(t, broken, msg)
	}
	checkReferences()

	// After a 10% slash one token buys 1.11... shares, which are worth
	// fractionally less than one token when converted back.
	cons, err := vals[0].GetConsAddr()
	require.NoError(t, err)
	_, err = sk.Slash(ctx, cons, ctx.BlockHeight(), vals[0].GetConsensusPower(sk.PowerReduction(ctx)), math.LegacyNewDecWithPrec(1, 1))
	require.NoError(t, err)

	donor := testutil.AddTestAddrsIncremental(app, ctx, 1, sdk.NewCoins(sdk.NewInt64Coin(sdk.DefaultBondDenom, 1001)))[0]
	base := app.AccountKeeper.GetAccount(ctx, donor).(*authtypes.BaseAccount)
	now := ctx.BlockTime().Unix()
	vesting, err := vestingtypes.NewDelayedVestingAccount(base, sdk.NewCoins(sdk.NewInt64Coin(sdk.DefaultBondDenom, 1000)), now+100)
	require.NoError(t, err)
	app.AccountKeeper.SetAccount(ctx, vesting)

	delegate := stakingtypes.NewMsgDelegate(donor.String(), valAddr.String(), sdk.NewInt64Coin(sdk.DefaultBondDenom, 1))
	_, err = app.MsgServiceRouter().Handler(delegate)(ctx, delegate)
	require.NoError(t, err)
	checkReferences()

	donate := vestingtypes.NewMsgDonateAllVestingTokens(donor)
	_, err = app.MsgServiceRouter().Handler(donate)(ctx, donate)
	require.NoError(t, err)

	_, err = sk.GetDelegation(ctx, donor, valAddr)
	require.ErrorIs(t, err, stakingtypes.ErrNoDelegation)
	require.IsType(t, &authtypes.BaseAccount{}, app.AccountKeeper.GetAccount(ctx, donor))
	has, err := dk.HasDelegatorStartingInfo(ctx, valAddr, donor)
	require.NoError(t, err)
	require.False(t, has, "distribution still tracks the removed delegation")
	checkReferences()
}

// Capture the registered server so the test uses the production module wiring.
type donationRegistrar struct{ vestingtypes.MsgServer }

func (r *donationRegistrar) RegisterService(_ *grpc.ServiceDesc, service any) {
	r.MsgServer = service.(vestingtypes.MsgServer)
}

type donationStaking struct {
	reads     []uint16
	remaining int
}

func (s *donationStaking) GetUnbondingDelegations(_ context.Context, _ sdk.AccAddress, limit uint16) ([]stakingtypes.UnbondingDelegation, error) {
	s.reads = append(s.reads, limit)
	return nil, nil
}

func (s *donationStaking) GetRedelegations(_ context.Context, _ sdk.AccAddress, limit uint16) ([]stakingtypes.Redelegation, error) {
	s.reads = append(s.reads, limit)
	return nil, nil
}

func (s *donationStaking) GetDelegatorDelegations(_ context.Context, _ sdk.AccAddress, limit uint16) ([]stakingtypes.Delegation, error) {
	s.reads = append(s.reads, limit)
	batch := make([]stakingtypes.Delegation, min(int(limit), s.remaining))
	for i := range batch {
		addr := make(sdk.ValAddress, 20)
		addr[0] = byte(s.remaining - i)
		batch[i] = stakingtypes.Delegation{ValidatorAddress: addr.String(), Shares: math.LegacyOneDec()}
	}
	return batch, nil
}

func (s *donationStaking) Unbond(context.Context, sdk.AccAddress, sdk.ValAddress, math.LegacyDec) (math.Int, error) {
	s.remaining--
	if s.remaining == 0 {
		return math.OneInt(), nil // non-dust in the second batch
	}
	return math.ZeroInt(), nil
}

func TestVestingDonationBoundsStakingReads(t *testing.T) {
	app := testutil.Setup(t)
	ctx := app.NewContext(false).WithBlockTime(time.Unix(1_700_000_000, 0).UTC())
	coins := sdk.NewCoins(sdk.NewInt64Coin(sdk.DefaultBondDenom, 1000))
	donor := testutil.AddTestAddrsIncremental(app, ctx, 1, coins)[0]
	base := app.AccountKeeper.GetAccount(ctx, donor).(*authtypes.BaseAccount)
	staking := &donationStaking{remaining: 17}
	module := vesting.NewAppModule(app.AccountKeeper, app.BankKeeper).WithDonationKeepers(app.DistrKeeper, staking)
	var server donationRegistrar
	require.NoError(t, module.RegisterServices(&server))
	msg := vestingtypes.NewMsgDonateAllVestingTokens(donor)
	_, err := server.DonateAllVestingTokens(ctx, msg)
	require.ErrorContains(t, err, "not a vesting account")
	require.Empty(t, staking.reads)

	setVesting := func(end int64) {
		t.Helper()
		account, err := vestingtypes.NewDelayedVestingAccount(base, coins, end)
		require.NoError(t, err)
		app.AccountKeeper.SetAccount(ctx, account)
	}
	setVesting(ctx.BlockTime().Unix() - 1)
	_, err = server.DonateAllVestingTokens(ctx, msg)
	require.ErrorContains(t, err, "no vesting tokens")
	require.Empty(t, staking.reads)

	setVesting(ctx.BlockTime().Unix() + 100)
	_, err = server.DonateAllVestingTokens(ctx, msg)
	require.ErrorContains(t, err, "non-zero staking entry")
	require.Equal(t, []uint16{1, 1, 16, 16}, staking.reads)
	require.IsType(t, &vestingtypes.DelayedVestingAccount{}, app.AccountKeeper.GetAccount(ctx, donor))
}
