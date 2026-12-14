package integration_test

import (
	"fmt"
	"testing"

	sdk "github.com/cosmos/cosmos-sdk/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	"github.com/cosmos/gogoproto/proto"
	ibchooks "github.com/cosmos/ibc-apps/modules/ibc-hooks/v11"
	icahosttypes "github.com/cosmos/ibc-go/v11/modules/apps/27-interchain-accounts/host/types"
	icatypes "github.com/cosmos/ibc-go/v11/modules/apps/27-interchain-accounts/types"
	transfertypes "github.com/cosmos/ibc-go/v11/modules/apps/transfer/types"
	clienttypes "github.com/cosmos/ibc-go/v11/modules/core/02-client/types"
	channeltypes "github.com/cosmos/ibc-go/v11/modules/core/04-channel/types"
	porttypes "github.com/cosmos/ibc-go/v11/modules/core/05-port/types"
	ibcexported "github.com/cosmos/ibc-go/v11/modules/core/exported"
	"github.com/stretchr/testify/require"

	"github.com/terra-money/core/v2/app"
	"github.com/terra-money/core/v2/app/config"
	"github.com/terra-money/core/v2/app/recoverylock"
)

type transferRecorder struct {
	porttypes.IBCModule
	called  bool
	version string
}

func (r *transferRecorder) OnRecvPacket(_ sdk.Context, version string, _ channeltypes.Packet, _ sdk.AccAddress) ibcexported.Acknowledgement {
	r.version = version
	r.called = true
	return channeltypes.NewResultAcknowledgement([]byte{1})
}

func checkPacketDispatch(t *testing.T, chain *app.TerraApp, ctx sdk.Context, listed, recovery, other sdk.AccAddress) {
	t.Helper()
	ctx, _ = ctx.CacheContext()
	const sourceChannel, destChannel = "channel-0", "channel-1"
	timeout := clienttypes.NewHeight(1, 200)
	recorder := &transferRecorder{}
	middleware := ibchooks.NewIBCMiddleware(recorder, &chain.Keepers.HooksICS4Wrapper)
	memo := fmt.Sprintf(`{"wasm":{"contract":%q,"msg":{"burn_from":{"owner":%q,"amount":"1"}}}}`, other.String(), listed.String())
	data := transfertypes.NewFungibleTokenPacketData(config.BondDenom, "1", other.String(), other.String(), memo)
	packet := channeltypes.NewPacket(data.GetBytes(), 1, transfertypes.PortID, sourceChannel, transfertypes.PortID, destChannel, timeout, 0)
	require.False(t, middleware.OnRecvPacket(ctx, transfertypes.V1, packet, other).Success())
	require.False(t, recorder.called)
	data.Memo = ""
	packet.Data = data.GetBytes()
	require.True(t, middleware.OnRecvPacket(ctx, transfertypes.V1, packet, other).Success())
	require.True(t, recorder.called)
	require.Equal(t, transfertypes.V1, recorder.version)

	const connection = "connection-0"
	host := chain.Keepers.ICAHostKeeper
	host.WithICS4Wrapper(chain.Keepers.IBCKeeper.ChannelKeeper)
	host.SetParams(ctx, icahosttypes.NewParams(true, []string{sdk.MsgTypeURL(&banktypes.MsgSend{})}))
	for _, sender := range []sdk.AccAddress{listed, other} {
		from := sender.String()
		port, err := icatypes.NewControllerPortID(from)
		require.NoError(t, err)
		version := icatypes.NewDefaultMetadata(connection, connection)
		version.Address = from
		encodedVersion, err := icatypes.ModuleCdc.MarshalJSON(&version)
		require.NoError(t, err)
		chain.Keepers.IBCKeeper.ChannelKeeper.SetChannel(ctx, icatypes.HostPortID, destChannel, channeltypes.NewChannel(
			channeltypes.OPEN, channeltypes.ORDERED, channeltypes.NewCounterparty(port, sourceChannel),
			[]string{connection}, string(encodedVersion)))
		host.SetInterchainAccountAddress(ctx, connection, port, from)
		coins := sdk.NewCoins(sdk.NewInt64Coin(config.BondDenom, 1))
		messages := []proto.Message{&banktypes.MsgSend{FromAddress: from, ToAddress: recovery.String(), Amount: coins}}
		raw, err := icatypes.SerializeCosmosTx(chain.GetAppCodec(), messages, version.Encoding)
		require.NoError(t, err)
		payload := icatypes.InterchainAccountPacketData{Type: icatypes.EXECUTE_TX, Data: raw}
		packet := channeltypes.NewPacket(payload.GetBytes(), 1, port, sourceChannel, icatypes.HostPortID, destChannel, timeout, 0)
		bank := chain.Keepers.BankKeeper
		before := bank.GetBalance(ctx, sender, config.BondDenom)
		_, err = host.OnRecvPacket(ctx, packet)
		if sender.Equals(listed) {
			require.ErrorContains(t, err, recoverylock.ErrLocked.Error())
			require.Equal(t, before, bank.GetBalance(ctx, sender, config.BondDenom))
		} else {
			require.NoError(t, err)
			require.Equal(t, before.Sub(coins[0]), bank.GetBalance(ctx, sender, config.BondDenom))
		}
	}
}
