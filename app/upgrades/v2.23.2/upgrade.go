package v2_23_2

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/cosmos/cosmos-sdk/types/module"
	upgradetypes "github.com/cosmos/cosmos-sdk/x/upgrade/types"
)

// CreateUpgradeHandler requires a stored version for every registered module
// and runs no migrations. The SDK can retain entries for retired modules, so
// those entries pass through unchanged.
//
// All nodes switch binaries at the same height to enable these changes:
//
//   - contracts may query /phoenix.liquidstaking.v1.Query/Pool through
//     QueryRequest::Stargate and QueryRequest::Grpc;
//   - code built for CosmWasm 2.0, 2.1 and 2.2 may be stored.
//
// A chain coming from v2.22.1 takes the v2.23 upgrade into this binary and
// does not need this one.
func CreateUpgradeHandler(mm *module.Manager) upgradetypes.UpgradeHandler {
	return func(_ context.Context, _ upgradetypes.Plan, vm module.VersionMap) (module.VersionMap, error) {
		current := mm.GetVersionMap()
		for _, name := range slices.Sorted(maps.Keys(current)) {
			version, ok := vm[name]
			if !ok {
				return nil, fmt.Errorf("v2.23.2 requires a version entry for %s", name)
			}
			if version != current[name] {
				return nil, fmt.Errorf("v2.23.2 requires %s at version %d, found %d; apply prerequisite upgrades first", name, current[name], version)
			}
		}
		return vm, nil
	}
}
