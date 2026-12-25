package app

import (
	"slices"
	"testing"

	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
	"github.com/stretchr/testify/require"

	liquidstakingtypes "github.com/terra-money/core/v2/x/liquidstaking/types"
)

// x/staking computes a block's validator update in its end block, and a
// slash is sized from the power in that update. The stake x/liquidstaking
// moves in its own end block must be in the same block's update, so it has
// to run first. Run second, a slash for the next height is sized from stake
// whose entries say it had already left, and the delegators who stayed pay
// for it.
func TestLiquidStakingEndsTheBlockBeforeStaking(t *testing.T) {
	liquid := slices.Index(endBlockerOrder, liquidstakingtypes.ModuleName)
	staking := slices.Index(endBlockerOrder, stakingtypes.ModuleName)
	require.GreaterOrEqual(t, liquid, 0)
	require.GreaterOrEqual(t, staking, 0)
	require.Less(t, liquid, staking)
}
