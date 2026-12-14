package v7

import (
	"fmt"

	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/terra-money/core/v2/x/alliance/keeper"
)

// Migrate adds bounded validator-removal indexing, queues removed validators
// whose records remain, and backfills exact undelegation provenance. Nothing
// is committed if the stored state cannot be read.
func Migrate(k keeper.Keeper) func(ctx sdk.Context) error {
	return func(ctx sdk.Context) error {
		cacheCtx, write := ctx.CacheContext()
		if err := k.MigrateV7State(cacheCtx); err != nil {
			return fmt.Errorf("migrate alliance state to v7: %w", err)
		}
		write()
		return nil
	}
}
