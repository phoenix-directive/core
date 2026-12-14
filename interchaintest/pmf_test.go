package interchaintest

import (
	"context"
	"encoding/json"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/strangelove-ventures/interchaintest/v8"
	"github.com/strangelove-ventures/interchaintest/v8/chain/cosmos"
	"github.com/strangelove-ventures/interchaintest/v8/ibc"
	interchaintestrelayer "github.com/strangelove-ventures/interchaintest/v8/relayer"
	"github.com/strangelove-ventures/interchaintest/v8/testreporter"
	"github.com/strangelove-ventures/interchaintest/v8/testutil"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zaptest"

	transfertypes "github.com/cosmos/ibc-go/v8/modules/apps/transfer/types"

	math "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	govv1 "github.com/cosmos/cosmos-sdk/x/gov/types/v1"
)

type PacketMetadata struct {
	Forward *ForwardMetadata `json:"forward"`
}

type ForwardMetadata struct {
	Receiver       string        `json:"receiver"`
	Port           string        `json:"port"`
	Channel        string        `json:"channel"`
	Timeout        time.Duration `json:"timeout"`
	Retries        *uint8        `json:"retries,omitempty"`
	Next           *string       `json:"next,omitempty"`
	RefundSequence *uint64       `json:"refund_sequence,omitempty"`
}

// TestPMF exercises packet forwarding and governance-controlled IBC quotas on the middle chain.
func TestPMF(t *testing.T) {
	if testing.Short() {
		t.Skip()
	}

	var (
		ctx                                        = context.Background()
		client, network                            = interchaintest.DockerSetup(t)
		rep                                        = testreporter.NewNopReporter()
		eRep                                       = rep.RelayerExecReporter(t)
		chainID_A, chainID_B, chainID_C, chainID_D = "chain-a", "chain-b", "chain-c", "chain-d"
		chainA, chainB, chainC, chainD             *cosmos.CosmosChain
	)

	baseCfg := config
	// Leave enough time for the proposal/query/vote Docker commands on slower hosts.
	genesis := append([]cosmos.GenesisKV{}, defaultGenesisKV...)
	genesis = append(genesis, cosmos.GenesisKV{Key: "app_state.gov.params.voting_period", Value: "40s"})
	baseCfg.ModifyGenesis = cosmos.ModifyGenesis(genesis)
	// Allow testing a freshly built image without replacing the default image.
	if tag := os.Getenv("PFM_IMAGE_TAG"); tag != "" {
		image := Image
		image.Version = tag
		baseCfg.Images = []ibc.DockerImage{image}
	}

	// Set specific chain ids for each so they are their own unique networks
	baseCfg.ChainID = chainID_A
	configA := baseCfg

	baseCfg.ChainID = chainID_B
	configB := baseCfg

	baseCfg.ChainID = chainID_C
	configC := baseCfg

	baseCfg.ChainID = chainID_D
	configD := baseCfg

	// Start four independent Terra chains.
	numVals := 1
	numFullNodes := 0

	cf := interchaintest.NewBuiltinChainFactory(zaptest.NewLogger(t), []*interchaintest.ChainSpec{
		{
			Name:          "juno",
			ChainConfig:   configA,
			NumValidators: &numVals,
			NumFullNodes:  &numFullNodes,
		},
		{
			Name:          "juno",
			ChainConfig:   configB,
			NumValidators: &numVals,
			NumFullNodes:  &numFullNodes,
		},
		{
			Name:          "juno",
			ChainConfig:   configC,
			NumValidators: &numVals,
			NumFullNodes:  &numFullNodes,
		},
		{
			Name:          "juno",
			ChainConfig:   configD,
			NumValidators: &numVals,
			NumFullNodes:  &numFullNodes,
		},
	})

	// Get chains from the chain factory
	chains, err := cf.Chains(t.Name())
	require.NoError(t, err)

	chainA, chainB, chainC, chainD = chains[0].(*cosmos.CosmosChain), chains[1].(*cosmos.CosmosChain), chains[2].(*cosmos.CosmosChain), chains[3].(*cosmos.CosmosChain)

	r := interchaintest.NewBuiltinRelayerFactory(
		ibc.CosmosRly,
		zaptest.NewLogger(t),
		// interchaintestrelayer.CustomDockerImage(IBCRelayerImage, IBCRelayerVersion, "100:1000"),
		interchaintestrelayer.StartupFlags("--processor", "events", "--block-history", "100"),
	).Build(t, client, network)

	const pathAB = "ab"
	const pathBC = "bc"
	const pathCD = "cd"

	ic := interchaintest.NewInterchain().
		AddChain(chainA).
		AddChain(chainB).
		AddChain(chainC).
		AddChain(chainD).
		AddRelayer(r, "relayer").
		AddLink(interchaintest.InterchainLink{
			Chain1:  chainA,
			Chain2:  chainB,
			Relayer: r,
			Path:    pathAB,
		}).
		AddLink(interchaintest.InterchainLink{
			Chain1:  chainB,
			Chain2:  chainC,
			Relayer: r,
			Path:    pathBC,
		}).
		AddLink(interchaintest.InterchainLink{
			Chain1:  chainC,
			Chain2:  chainD,
			Relayer: r,
			Path:    pathCD,
		})

	require.NoError(t, ic.Build(ctx, eRep, interchaintest.InterchainBuildOptions{
		TestName:          t.Name(),
		Client:            client,
		NetworkID:         network,
		BlockDatabaseFile: interchaintest.DefaultBlockDatabaseFilepath(),

		SkipPathCreation: false,
	}))
	t.Cleanup(func() {
		_ = ic.Close()
	})

	userFunds := math.NewInt(10_000_000_000)
	users := interchaintest.GetAndFundTestUsers(t, ctx, t.Name(), userFunds, chainA, chainB, chainC, chainD)

	abChan, err := ibc.GetTransferChannel(ctx, r, eRep, chainID_A, chainID_B)
	require.NoError(t, err)

	baChan := abChan.Counterparty

	cbChan, err := ibc.GetTransferChannel(ctx, r, eRep, chainID_C, chainID_B)
	require.NoError(t, err)

	bcChan := cbChan.Counterparty

	dcChan, err := ibc.GetTransferChannel(ctx, r, eRep, chainID_D, chainID_C)
	require.NoError(t, err)

	cdChan := dcChan.Counterparty

	// Start the relayer on all paths
	err = r.StartRelayer(ctx, eRep, pathAB, pathBC, pathCD)
	require.NoError(t, err)

	t.Cleanup(
		func() {
			err := r.StopRelayer(ctx, eRep)
			if err != nil {
				t.Logf("an error occurred while stopping the relayer: %s", err)
			}
		},
	)

	// Get original account balances
	userA, userB, userC, userD := users[0], users[1], users[2], users[3]

	transferAmount := math.NewInt(100000)

	// Compose the prefixed denoms and ibc denom for asserting balances
	firstHopDenom := transfertypes.GetPrefixedDenom(baChan.PortID, baChan.ChannelID, chainA.Config().Denom)
	secondHopDenom := transfertypes.GetPrefixedDenom(cbChan.PortID, cbChan.ChannelID, firstHopDenom)
	thirdHopDenom := transfertypes.GetPrefixedDenom(dcChan.PortID, dcChan.ChannelID, secondHopDenom)

	firstHopDenomTrace := transfertypes.ParseDenomTrace(firstHopDenom)
	secondHopDenomTrace := transfertypes.ParseDenomTrace(secondHopDenom)
	thirdHopDenomTrace := transfertypes.ParseDenomTrace(thirdHopDenom)

	firstHopIBCDenom := firstHopDenomTrace.IBCDenom()
	secondHopIBCDenom := secondHopDenomTrace.IBCDenom()
	thirdHopIBCDenom := thirdHopDenomTrace.IBCDenom()

	firstHopEscrowAccount := sdk.MustBech32ifyAddressBytes(chainA.Config().Bech32Prefix, transfertypes.GetEscrowAddress(abChan.PortID, abChan.ChannelID))
	secondHopEscrowAccount := sdk.MustBech32ifyAddressBytes(chainB.Config().Bech32Prefix, transfertypes.GetEscrowAddress(bcChan.PortID, bcChan.ChannelID))
	thirdHopEscrowAccount := sdk.MustBech32ifyAddressBytes(chainC.Config().Bech32Prefix, transfertypes.GetEscrowAddress(cdChan.PortID, cdChan.ChannelID))

	t.Run("multi-hop a->b->c->d", func(t *testing.T) {
		// Send packet from Chain A->Chain B->Chain C->Chain D

		transfer := ibc.WalletAmount{
			Address: userB.FormattedAddress(),
			Denom:   chainA.Config().Denom,
			Amount:  transferAmount,
		}

		secondHopMetadata := &PacketMetadata{
			Forward: &ForwardMetadata{
				Receiver: userD.FormattedAddress(),
				Channel:  cdChan.ChannelID,
				Port:     cdChan.PortID,
			},
		}
		nextBz, err := json.Marshal(secondHopMetadata)
		require.NoError(t, err)
		next := string(nextBz)

		firstHopMetadata := &PacketMetadata{
			Forward: &ForwardMetadata{
				Receiver: userC.FormattedAddress(),
				Channel:  bcChan.ChannelID,
				Port:     bcChan.PortID,
				Next:     &next,
			},
		}

		memo, err := json.Marshal(firstHopMetadata)
		require.NoError(t, err)

		chainAHeight, err := chainA.Height(ctx)
		require.NoError(t, err)

		transferTx, err := chainA.SendIBCTransfer(ctx, abChan.ChannelID, userA.KeyName(), transfer, ibc.TransferOptions{Memo: string(memo)})
		require.NoError(t, err)
		_, err = testutil.PollForAck(ctx, chainA, chainAHeight, chainAHeight+90, transferTx.Packet)
		require.NoError(t, err)
		err = testutil.WaitForBlocks(ctx, 2, chainA)
		require.NoError(t, err)

		chainABalance, err := chainA.GetBalance(ctx, userA.FormattedAddress(), chainA.Config().Denom)
		require.NoError(t, err)

		chainBBalance, err := chainB.GetBalance(ctx, userB.FormattedAddress(), firstHopIBCDenom)
		require.NoError(t, err)

		chainCBalance, err := chainC.GetBalance(ctx, userC.FormattedAddress(), secondHopIBCDenom)
		require.NoError(t, err)

		chainDBalance, err := chainD.GetBalance(ctx, userD.FormattedAddress(), thirdHopIBCDenom)
		require.NoError(t, err)

		require.Equal(t, userFunds.Sub(transferAmount), chainABalance)
		require.Equal(t, math.ZeroInt(), chainBBalance)
		require.Equal(t, math.ZeroInt(), chainCBalance)
		require.Equal(t, transferAmount, chainDBalance)

		firstHopEscrowBalance, err := chainA.GetBalance(ctx, firstHopEscrowAccount, chainA.Config().Denom)
		require.NoError(t, err)

		secondHopEscrowBalance, err := chainB.GetBalance(ctx, secondHopEscrowAccount, firstHopIBCDenom)
		require.NoError(t, err)

		thirdHopEscrowBalance, err := chainC.GetBalance(ctx, thirdHopEscrowAccount, secondHopIBCDenom)
		require.NoError(t, err)

		require.Equal(t, transferAmount, firstHopEscrowBalance)
		require.Equal(t, transferAmount, secondHopEscrowBalance)
		require.Equal(t, transferAmount, thirdHopEscrowBalance)
	})
	if t.Failed() {
		return
	}

	// The first transfer seeds B with A's voucher. Its supply is stable, unlike
	// native uluna, so the quota snapshot and the expected flow are deterministic.
	authority, err := chainB.GetGovernanceAddress(ctx)
	require.NoError(t, err)
	node := chainB.GetNode()
	// Submit through the v11 daemon. The v8 test harness cannot unpack the new
	// rate-limit messages inside a MsgSubmitProposal with its own tx codec.
	passLimits := func(t *testing.T, add bool) {
		t.Helper()
		var messages []json.RawMessage
		for _, limit := range []struct{ channel, send string }{
			{baChan.ChannelID, "10"}, {bcChan.ChannelID, "5"},
		} {
			msg := map[string]string{
				"@type":  "/ibc.applications.rate_limiting.v1.MsgRemoveRateLimit",
				"signer": authority, "denom": firstHopIBCDenom, "channel_or_client_id": limit.channel,
			}
			if add {
				msg["@type"] = "/ibc.applications.rate_limiting.v1.MsgAddRateLimit"
				msg["max_percent_send"] = limit.send
				msg["max_percent_recv"] = "10"
				msg["duration_hours"] = "24"
			}
			raw, err := json.Marshal(msg)
			require.NoError(t, err)
			messages = append(messages, raw)
		}
		hash, err := node.SubmitProposal(ctx, userB.KeyName(), cosmos.TxProposalv1{
			Messages: messages, Deposit: "550000000" + chainB.Config().Denom,
			Title: "Change IBC transfer limits", Summary: "Test packet forwarding quotas",
		})
		require.NoError(t, err)
		data, _, err := node.ExecQuery(ctx, "tx", hash)
		require.NoError(t, err)
		var result struct {
			Events []struct {
				Type       string
				Attributes []struct{ Key, Value string }
			}
		}
		require.NoError(t, json.Unmarshal(data, &result))
		var id uint64
		for _, event := range result.Events {
			if event.Type != "submit_proposal" {
				continue
			}
			for _, attr := range event.Attributes {
				if attr.Key == "proposal_id" {
					id, err = strconv.ParseUint(attr.Value, 10, 64)
					require.NoError(t, err)
				}
			}
		}
		require.NotZero(t, id, "proposal ID missing from %s", data)
		height, err := chainB.Height(ctx)
		require.NoError(t, err)
		require.NoError(t, chainB.VoteOnProposalAllValidators(ctx, id, cosmos.ProposalVoteYes))
		_, err = cosmos.PollForProposalStatusV1(ctx, chainB, height, height+90, id, govv1.StatusPassed)
		require.NoError(t, err)
	}
	checkLimitCount := func(t *testing.T, want int) {
		t.Helper()
		data, _, err := node.ExecQuery(ctx, "ratelimiting", "list-rate-limits")
		require.NoError(t, err)
		var result struct {
			Limits []json.RawMessage `json:"rate_limits"`
		}
		require.NoError(t, json.Unmarshal(data, &result))
		require.Len(t, result.Limits, want, "%s", data)
	}
	type flow struct {
		Inflow       math.Int `json:"inflow"`
		Outflow      math.Int `json:"outflow"`
		ChannelValue math.Int `json:"channel_value"`
	}
	queryFlow := func(t *testing.T, channel string) flow {
		t.Helper()
		response, _, err := chainB.GetNode().ExecQuery(ctx, "ratelimiting", "rate-limit", channel, "--denom", firstHopIBCDenom)
		require.NoError(t, err)
		var limit struct {
			Flow flow `json:"flow"`
			Path struct {
				Denom   string
				Channel string `json:"channel_or_client_id"`
			}
			Quota struct {
				Send  string `json:"max_percent_send"`
				Recv  string `json:"max_percent_recv"`
				Hours string `json:"duration_hours"`
			}
		}
		require.NoError(t, json.Unmarshal(response, &limit))
		require.Equal(t, firstHopIBCDenom, limit.Path.Denom)
		require.Equal(t, channel, limit.Path.Channel)
		wantSend := "10"
		if channel == bcChan.ChannelID {
			wantSend = "5"
		}
		require.Equal(t, wantSend, limit.Quota.Send)
		require.Equal(t, "10", limit.Quota.Recv)
		require.Equal(t, "24", limit.Quota.Hours)
		require.True(t, limit.Flow.ChannelValue.Equal(transferAmount), "unexpected quota snapshot: %s", response)
		return limit.Flow
	}
	assertFlows := func(t *testing.T, amount math.Int) {
		t.Helper()
		incoming := queryFlow(t, baChan.ChannelID)
		outgoing := queryFlow(t, bcChan.ChannelID)
		require.True(t, incoming.Inflow.Equal(amount), "incoming flow: %s != %s", incoming.Inflow, amount)
		require.True(t, incoming.Outflow.IsZero())
		require.True(t, outgoing.Outflow.Equal(amount), "outgoing flow: %s != %s", outgoing.Outflow, amount)
		require.True(t, outgoing.Inflow.IsZero())
	}
	sendForward := func(t *testing.T, receiver string, amount math.Int, timeout time.Duration, retries *uint8) (ibc.Tx, int64) {
		t.Helper()
		memo, err := json.Marshal(PacketMetadata{Forward: &ForwardMetadata{
			Receiver: receiver, Port: bcChan.PortID, Channel: bcChan.ChannelID,
			Timeout: timeout, Retries: retries,
		}})
		require.NoError(t, err)
		height, err := chainA.Height(ctx)
		require.NoError(t, err)
		tx, err := chainA.SendIBCTransfer(ctx, abChan.ChannelID, userA.KeyName(), ibc.WalletAmount{
			Address: userB.FormattedAddress(), Denom: chainA.Config().Denom, Amount: amount,
		}, ibc.TransferOptions{Memo: string(memo)})
		require.NoError(t, err)
		return tx, height
	}
	waitAckOn := func(t *testing.T, source *cosmos.CosmosChain, tx ibc.Tx, height int64, success bool) {
		t.Helper()
		ack, err := testutil.PollForAck(ctx, source, height, height+90, tx.Packet)
		require.NoError(t, err)
		// PollForAck finds the message in a block before its application state is
		// necessarily committed. Wait before asserting refunds and flow counters.
		require.NoError(t, testutil.WaitForBlocks(ctx, 2, chainA, chainB))
		var response struct {
			Result string `json:"result"`
			Error  string `json:"error"`
		}
		require.NoError(t, json.Unmarshal(ack.Acknowledgement, &response))
		if success {
			require.Empty(t, response.Error)
			require.NotEmpty(t, response.Result)
		} else {
			require.NotEmpty(t, response.Error)
		}
	}

	waitAck := func(t *testing.T, tx ibc.Tx, h int64, success bool) {
		t.Helper()
		waitAckOn(t, chainA, tx, h, success)
	}
	t.Run("governance adds channel quotas", func(t *testing.T) {
		checkLimitCount(t, 0)
		passLimits(t, true)
		checkLimitCount(t, 2)
		assertFlows(t, math.ZeroInt())
	})
	if t.Failed() {
		return
	}
	forwardAmount := transferAmount.QuoRaw(100) // 1% of the quota snapshot
	t.Run("forwarded success is counted on both B channels", func(t *testing.T) {
		tx, height := sendForward(t, userC.FormattedAddress(), forwardAmount, time.Minute, nil)
		waitAck(t, tx, height, true)
		assertFlows(t, forwardAmount)
		balance, err := chainC.GetBalance(ctx, userC.FormattedAddress(), secondHopIBCDenom)
		require.NoError(t, err)
		require.True(t, balance.Equal(forwardAmount))
	})
	if t.Failed() {
		return
	}

	assertRefund := func(t *testing.T, send func() (ibc.Tx, int64)) {
		t.Helper()
		before, err := chainA.GetBalance(ctx, userA.FormattedAddress(), chainA.Config().Denom)
		require.NoError(t, err)
		tx, height := send()
		waitAck(t, tx, height, false)
		after, err := chainA.GetBalance(ctx, userA.FormattedAddress(), chainA.Config().Denom)
		require.NoError(t, err)
		require.True(t, before.Equal(after), "source funds were not refunded")
		assertFlows(t, forwardAmount)
	}
	t.Run("destination error undoes forwarded inflow and outflow", func(t *testing.T) {
		assertRefund(t, func() (ibc.Tx, int64) {
			return sendForward(t, "invalid-receiver", forwardAmount, time.Minute, nil)
		})
	})
	if t.Failed() {
		return
	}
	t.Run("terminal forward timeout undoes inflow and outflow", func(t *testing.T) {
		// Relay A->B but leave B->C unrelayed until its short timeout expires.
		require.NoError(t, r.StopRelayer(ctx, eRep))
		require.NoError(t, r.StartRelayer(ctx, eRep, pathAB))
		assertRefund(t, func() (ibc.Tx, int64) {
			noRetries := uint8(0)
			tx, height := sendForward(t, userC.FormattedAddress(), forwardAmount, 5*time.Second, &noRetries)
			require.NoError(t, testutil.WaitForBlocks(ctx, 8, chainA, chainB, chainC))
			// The receive is asynchronous: retain its accounting until the final ack.
			assertFlows(t, forwardAmount.MulRaw(2))
			require.NoError(t, r.StopRelayer(ctx, eRep))
			require.NoError(t, r.StartRelayer(ctx, eRep, pathAB, pathBC, pathCD))
			return tx, height
		})
	})
	if t.Failed() {
		return
	}
	t.Run("forward cannot exceed B outbound quota", func(t *testing.T) {
		assertRefund(t, func() (ibc.Tx, int64) {
			// 1% already sent + 5% exceeds B->C's 5% send limit, but not A->B's 10% receive limit.
			return sendForward(t, userC.FormattedAddress(), forwardAmount.MulRaw(5), time.Minute, nil)
		})
	})
	t.Run("forward cannot exceed B inbound quota", func(t *testing.T) {
		assertRefund(t, func() (ibc.Tx, int64) {
			return sendForward(t, userC.FormattedAddress(), transferAmount.QuoRaw(10), time.Minute, nil)
		})
	})

	if t.Failed() {
		return
	}
	direct := func(t *testing.T, amount math.Int) (ibc.Tx, int64) {
		t.Helper()
		height, err := chainA.Height(ctx)
		require.NoError(t, err)
		tx, err := chainA.SendIBCTransfer(ctx, abChan.ChannelID, userA.KeyName(), ibc.WalletAmount{
			Address: userB.FormattedAddress(), Denom: chainA.Config().Denom, Amount: amount,
		}, ibc.TransferOptions{})
		require.NoError(t, err)
		return tx, height
	}
	t.Run("direct transfer isolates B inbound quota", func(t *testing.T) {
		assertRefund(t, func() (ibc.Tx, int64) { return direct(t, transferAmount.QuoRaw(10)) })
		tx, h := direct(t, forwardAmount)
		waitAck(t, tx, h, true)
		balance, err := chainB.GetBalance(ctx, userB.FormattedAddress(), firstHopIBCDenom)
		require.NoError(t, err)
		require.True(t, balance.Equal(forwardAmount))
		require.True(t, queryFlow(t, baChan.ChannelID).Inflow.Equal(forwardAmount.MulRaw(2)))
		height, err := chainB.Height(ctx)
		require.NoError(t, err)
		back, err := chainB.SendIBCTransfer(ctx, baChan.ChannelID, userB.KeyName(), ibc.WalletAmount{
			Address: userA.FormattedAddress(), Denom: firstHopIBCDenom, Amount: forwardAmount,
		}, ibc.TransferOptions{})
		require.NoError(t, err)
		waitAckOn(t, chainB, back, height, true)
		require.True(t, queryFlow(t, baChan.ChannelID).Outflow.Equal(forwardAmount))
	})
	if t.Failed() {
		return
	}
	t.Run("governance removes limits and the same transfer succeeds", func(t *testing.T) {
		passLimits(t, false)
		checkLimitCount(t, 0)
		tx, h := direct(t, transferAmount.QuoRaw(10))
		waitAck(t, tx, h, true)
	})
}
