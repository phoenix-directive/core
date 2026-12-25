package keepers_test

import (
	"testing"

	abci "github.com/cometbft/cometbft/abci/types"
	cmtjson "github.com/cometbft/cometbft/libs/json"
	ctypes "github.com/cometbft/cometbft/rpc/core/types"
	"github.com/stretchr/testify/require"
)

func TestLegacyBlockEvents(t *testing.T) {
	begin, end := ctypes.LegacyBlockEvents(nil)
	require.Empty(t, begin)
	require.Empty(t, end)
	events := []abci.Event{
		{Type: "pre"},
		{Type: "begin", Attributes: []abci.EventAttribute{{Key: "mode", Value: "EndBlock"}, {Key: "mode", Value: "BeginBlock"}}},
		{Type: "end", Attributes: []abci.EventAttribute{{Key: "mode", Value: "EndBlock"}}},
	}
	begin, end = ctypes.LegacyBlockEvents(events)
	require.Equal(t, events[:2], begin)
	require.Equal(t, events[2:], end)
	original := ctypes.ResultBlockResults{Height: 9, BeginBlockEvents: begin, EndBlockEvents: end, FinalizeBlockEvents: events, TxsResults: []*abci.ExecTxResult{{Events: []abci.Event{{Type: "tx", Attributes: []abci.EventAttribute{{Key: "id", Value: "7"}}}}}}}
	raw, err := cmtjson.Marshal(original)
	require.NoError(t, err)
	var result ctypes.ResultBlockResults
	require.NoError(t, cmtjson.Unmarshal(raw, &result))
	require.Equal(t, original, result)
}
