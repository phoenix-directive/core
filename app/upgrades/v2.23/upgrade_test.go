package v2_23_test

import (
	"testing"

	upgradetypes "github.com/cosmos/cosmos-sdk/x/upgrade/types"
	"github.com/cosmos/ibc-go/v11/modules/apps/packet-forward-middleware/migrations/v4/legacy"
	pfm "github.com/cosmos/ibc-go/v11/modules/apps/packet-forward-middleware/types"
	"github.com/stretchr/testify/require"

	upgrade "github.com/terra-money/core/v2/app/upgrades/v2.23"
	"github.com/terra-money/core/v2/x/alliance/testutil"
)

func TestPacketForwardMigration(t *testing.T) {
	paramsKey := []byte{0}
	zeroFee := []byte{0x0a, 0x01, '0'}
	for _, tc := range []struct {
		name          string
		from          uint64
		params        []byte
		nonrefundable bool
		wantErr       string
	}{
		{name: "historical zero fee", from: 3, params: zeroFee},
		{name: "no legacy params", from: 3},
		{name: "unknown value preserved", from: 3, params: []byte{0x0a, 0x01, '1'}, wantErr: "unexpected legacy"},
		{name: "packet rejection rolls back cleanup", from: 3, params: zeroFee, nonrefundable: true, wantErr: "nonrefundable"},
		{name: "already migrated", from: 4, params: zeroFee},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := testutil.Setup(t)
			ctx := app.NewContext(false)
			store := ctx.KVStore(app.Keepers.GetKVStoreKey()[pfm.StoreKey])
			if tc.params != nil {
				store.Set(paramsKey, tc.params)
			}
			packet := legacy.InFlightPacket{
				OriginalSenderAddress: "sender", RefundChannelId: "channel-1", RefundPortId: "transfer",
				PacketSrcChannelId: "channel-251", PacketSrcPortId: "transfer",
				PacketTimeoutHeight: "1-7320720", PacketData: []byte("packet"), RefundSequence: 17811,
				RetriesRemaining: 5, Timeout: 600000000000, Nonrefundable: tc.nonrefundable,
			}
			key := pfm.RefundPacketKey("channel-0", "transfer", 1966)
			raw, err := packet.Marshal()
			require.NoError(t, err)
			store.Set(key, raw)
			vm := app.GetModuleManager().GetVersionMap()
			vm[pfm.ModuleName] = tc.from
			handler := upgrade.CreateUpgradeHandler(app.GetModuleManager(), app.GetConfigurator(), app.Keepers)
			after, err := handler(ctx, upgradetypes.Plan{Name: "v2.23"}, vm)
			require.Equal(t, raw, store.Get(key))
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				require.Equal(t, tc.params, store.Get(paramsKey))
				return
			}
			require.NoError(t, err)
			require.EqualValues(t, 4, after[pfm.ModuleName])
			if tc.from == 3 {
				require.Nil(t, store.Get(paramsKey))
			} else {
				require.Equal(t, tc.params, store.Get(paramsKey))
			}
		})
	}
}
