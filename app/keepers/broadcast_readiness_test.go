package keepers_test

import (
	"testing"

	"github.com/cometbft/cometbft/rpc/core"
	"github.com/stretchr/testify/require"
)

type syncingReactor struct{}

func (syncingReactor) WaitSync() bool { return true }

func TestCatchingUpRejectsBeforeMempool(t *testing.T) {
	// No mempool is installed. Any attempt to enqueue would panic.
	env := core.Environment{MempoolReactor: syncingReactor{}}
	_, err := env.BroadcastTxAsync(nil, nil)
	require.ErrorIs(t, err, core.ErrEndpointClosedCatchingUp)
	_, err = env.BroadcastTxSync(nil, nil)
	require.ErrorIs(t, err, core.ErrEndpointClosedCatchingUp)
	_, err = env.BroadcastTxCommit(nil, nil)
	require.ErrorIs(t, err, core.ErrEndpointClosedCatchingUp)
}
