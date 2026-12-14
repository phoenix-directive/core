package v2_23

import (
	"bytes"
	"context"
	"fmt"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/module"
	upgradetypes "github.com/cosmos/cosmos-sdk/x/upgrade/types"
	pfm "github.com/cosmos/ibc-go/v11/modules/apps/packet-forward-middleware/types"

	"github.com/terra-money/core/v2/app/keepers"
)

func CreateUpgradeHandler(
	mm *module.Manager,
	cfg module.Configurator,
	k keepers.TerraAppKeepers,
) upgradetypes.UpgradeHandler {
	return func(ctx context.Context, _ upgradetypes.Plan, vm module.VersionMap) (module.VersionMap, error) {
		cacheCtx, write := sdk.UnwrapSDKContext(ctx).CacheContext()
		if vm[pfm.ModuleName] == 3 {
			// PFM v7 stored Params{fee_percentage: 0} under 0x00. PFM v8
			// retired the fee but left that row on upgraded chains. The
			// 3->4 migrator interprets every row as an in-flight packet.
			// Only retire the known zero-fee encoding. Real packet keys
			// have the form channel/port/sequence.
			store := cacheCtx.KVStore(k.GetKVStoreKey()[pfm.StoreKey])
			key := []byte{0x00}
			if value := store.Get(key); value != nil {
				if !bytes.Equal(value, []byte{0x0a, 0x01, '0'}) {
					return nil, fmt.Errorf("unexpected legacy packet-forward params at key %x", key)
				}
				store.Delete(key)
			}
		}

		// The ratelimit module is added in this upgrade. It starts with no rate limits
		// configured, so IBC transfers are unaffected until limits are added by governance
		// (MsgAddRateLimit).
		after, err := mm.RunMigrations(cacheCtx, cfg, vm)
		if err != nil {
			return nil, err
		}
		write()
		return after, nil
	}
}
