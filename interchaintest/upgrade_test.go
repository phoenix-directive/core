package interchaintest

import (
	"context"
	"encoding/json"
	"os"
	"strconv"
	"testing"
	"time"

	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	govv1 "github.com/cosmos/cosmos-sdk/x/gov/types/v1"
	transfer "github.com/cosmos/ibc-go/v8/modules/apps/transfer/types"
	ict "github.com/strangelove-ventures/interchaintest/v8"
	"github.com/strangelove-ventures/interchaintest/v8/chain/cosmos"
	"github.com/strangelove-ventures/interchaintest/v8/ibc"
	"github.com/strangelove-ventures/interchaintest/v8/relayer"
	"github.com/strangelove-ventures/interchaintest/v8/testreporter"
	"github.com/strangelove-ventures/interchaintest/v8/testutil"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zaptest"
)

// TestIBCUpgrade keeps the counterparty on v2.22.2 throughout. Use a local
// terramoneycore image that contains the direct v2.23 upgrade handler.
func TestIBCUpgrade(t *testing.T) {
	tag := os.Getenv("PLEDGE_IBC_UPGRADE_TAG")
	if testing.Short() || tag == "" {
		t.Skip("set PLEDGE_IBC_UPGRADE_TAG to a local candidate image tag")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	t.Cleanup(cancel)
	client, network := ict.DockerSetup(t)
	log := zaptest.NewLogger(t)
	report := testreporter.NewNopReporter().RelayerExecReporter(t)
	spec := func(id string) *ict.ChainSpec {
		cfg := config
		cfg.ChainID = id
		// interchaintest reserves the tag "local" to skip registry pulls.
		cfg.Images = []ibc.DockerImage{{Repository: "pledge-phoenix-ibc-fixture", Version: "local", UIDGID: "1000:1000"}}
		params := append([]cosmos.GenesisKV{}, defaultGenesisKV...)
		params = append(params, cosmos.GenesisKV{Key: "app_state.gov.params.voting_period", Value: "40s"}, cosmos.GenesisKV{Key: "app_state.gov.params.expedited_voting_period", Value: "5s"})
		cfg.ModifyGenesis = cosmos.ModifyGenesis(params)
		vals, nodes := 1, 0
		return &ict.ChainSpec{Name: "juno", ChainConfig: cfg, NumValidators: &vals, NumFullNodes: &nodes}
	}
	chains, err := ict.NewBuiltinChainFactory(log, []*ict.ChainSpec{spec("upgrade-1"), spec("peer-1")}).Chains(t.Name())
	require.NoError(t, err)
	a, b := chains[0].(*cosmos.CosmosChain), chains[1].(*cosmos.CosmosChain)
	r := ict.NewBuiltinRelayerFactory(ibc.CosmosRly, log, relayer.CustomDockerImage(IBCRelayerImage, "v2.5.2", "100:1000"), relayer.ImagePull(false), relayer.StartupFlags("--processor", "events", "--block-history", "300")).Build(t, client, network)
	const path = "upgrade"
	ic := ict.NewInterchain().AddChain(a).AddChain(b).AddRelayer(r, "relayer").AddLink(ict.InterchainLink{Chain1: a, Chain2: b, Relayer: r, Path: path})
	t.Cleanup(func() { _ = ic.Close() })
	require.NoError(t, ic.Build(ctx, report, ict.InterchainBuildOptions{TestName: t.Name(), Client: client, NetworkID: network}))
	users := ict.GetAndFundTestUsers(t, ctx, t.Name(), math.NewInt(10_000_000_000), a, b)
	ch, err := ibc.GetTransferChannel(ctx, r, report, a.Config().ChainID, b.Config().ChainID)
	require.NoError(t, err)
	escrow := sdk.MustBech32ifyAddressBytes("terra", transfer.GetEscrowAddress(ch.PortID, ch.ChannelID))
	voucher := transfer.ParseDenomTrace(transfer.GetPrefixedDenom(ch.Counterparty.PortID, ch.Counterparty.ChannelID, Denom)).IBCDenom()
	balance := func(c *cosmos.CosmosChain, addr, denom string) math.Int {
		t.Helper()
		v, err := c.GetBalance(ctx, addr, denom)
		require.NoError(t, err)
		return v
	}
	check := func(locked, minted int64) {
		t.Helper()
		require.Equal(t, math.NewInt(locked), balance(a, escrow, Denom))
		require.Equal(t, math.NewInt(minted), balance(b, users[1].FormattedAddress(), voucher))
	}
	send := func(amount int64, ttl time.Duration) ibc.Tx {
		t.Helper()
		tx, err := a.SendIBCTransfer(ctx, ch.ChannelID, users[0].KeyName(), ibc.WalletAmount{Address: users[1].FormattedAddress(), Amount: math.NewInt(amount), Denom: Denom}, ibc.TransferOptions{Timeout: &ibc.IBCTimeout{NanoSeconds: uint64(ttl)}})
		require.NoError(t, err)
		require.NoError(t, tx.Validate())
		return tx
	}
	ack := func(c *cosmos.CosmosChain, tx ibc.Tx) {
		t.Helper()
		result, err := testutil.PollForAck(ctx, c, tx.Height, tx.Height+300, tx.Packet)
		require.NoError(t, err)
		require.JSONEq(t, `{"result":"AQ=="}`, string(result.Acknowledgement))
	}
	height, err := a.Height(ctx)
	require.NoError(t, err)
	halt := height + 80
	proposal, err := a.UpgradeProposal(ctx, users[0].KeyName(), cosmos.SoftwareUpgradeProposal{Name: "v2.23", Height: halt, Deposit: "550000000uluna", Title: "Rehearse v2.23", Description: "Test transfer continuity"})
	require.NoError(t, err)
	id, err := strconv.ParseUint(proposal.ProposalID, 10, 64)
	require.NoError(t, err)
	require.NoError(t, a.VoteOnProposalAllValidators(ctx, id, cosmos.ProposalVoteYes))
	_, err = cosmos.PollForProposalStatusV1(ctx, a, height, halt-1, id, govv1.StatusPassed)
	require.NoError(t, err)
	// No relay process yet. One packet must be delivered after the migration,
	// the other must expire while the old counterparty continues producing blocks.
	check(0, 0)
	before := balance(a, users[0].FormattedAddress(), Denom)
	pending := send(100000, 10*time.Minute)
	expired := send(20000, 8*time.Second)
	check(120000, 0)
	node := a.GetFullNode()
	require.Eventually(t, func() bool {
		data, err := node.ReadFile(ctx, "data/upgrade-info.json")
		if err != nil {
			return false
		}
		var plan struct {
			Name   string
			Height json.Number
		}
		return json.Unmarshal(data, &plan) == nil && plan.Name == "v2.23" && plan.Height.String() == strconv.FormatInt(halt, 10)
	}, 4*time.Minute, 3*time.Second)
	require.NoError(t, a.StopAllNodes(ctx))
	// Change the validator image directly. UpgradeVersion would pull a local
	// candidate tag from the original registry.
	for _, v := range a.Validators {
		v.Image.Repository = Image.Repository
		v.Image.Version = tag
	}
	require.NoError(t, a.StartAllNodes(ctx))
	require.NoError(t, testutil.WaitForBlocks(ctx, 4, a, b))
	height, err = a.Height(ctx)
	require.NoError(t, err)
	require.Greater(t, height, halt)
	check(120000, 0)
	require.NoError(t, r.StartRelayer(ctx, report, path))
	t.Cleanup(func() { _ = r.StopRelayer(ctx, report) })
	ack(a, pending)
	_, err = testutil.PollForTimeout(ctx, a, expired.Height, expired.Height+300, expired.Packet)
	require.NoError(t, err)
	check(100000, 100000)
	require.Equal(t, before.SubRaw(100000), balance(a, users[0].FormattedAddress(), Denom))
	require.NoError(t, r.StopRelayer(ctx, report))
	out := send(30000, 10*time.Minute)
	require.NoError(t, r.StartRelayer(ctx, report, path))
	ack(a, out)
	check(130000, 130000)
	back, err := b.SendIBCTransfer(ctx, ch.Counterparty.ChannelID, users[1].KeyName(), ibc.WalletAmount{Address: users[0].FormattedAddress(), Amount: math.NewInt(130000), Denom: voucher}, ibc.TransferOptions{})
	require.NoError(t, err)
	ack(b, back)
	check(0, 0)
	require.Equal(t, before, balance(a, users[0].FormattedAddress(), Denom))
	t.Logf("v2.23 height=%d local candidate=%s original channel=%s peer=%s", halt, tag, ch.ChannelID, ch.Counterparty.ChannelID)
}
