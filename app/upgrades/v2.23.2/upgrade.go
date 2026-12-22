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
// Both v2.23.2 and v2.23.3 switch Wasm query behavior without changing
// storage. An upstream v2.22.2 chain must instead run the v2.23 migrations.
func CreateUpgradeHandler(mm *module.Manager) upgradetypes.UpgradeHandler {
	return func(_ context.Context, plan upgradetypes.Plan, vm module.VersionMap) (module.VersionMap, error) {
		current := mm.GetVersionMap()
		for _, name := range slices.Sorted(maps.Keys(current)) {
			version, ok := vm[name]
			if !ok {
				return nil, fmt.Errorf("%s requires a version entry for %s", plan.Name, name)
			}
			if version != current[name] {
				return nil, fmt.Errorf("%s requires %s at version %d, found %d; apply prerequisite upgrades first", plan.Name, name, current[name], version)
			}
		}
		return vm, nil
	}
}
