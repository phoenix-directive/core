package types

import (
	"encoding/hex"
	"testing"

	"cosmossdk.io/math"
	"github.com/stretchr/testify/require"
)

func TestPhoenixV2FeeShareParamsEncoding(t *testing.T) {
	// Encoded with Terra e4ce2cf's Params.Marshal, using non-default fee and denom values.
	wire, err := hex.DecodeString("080112123337303030303030303030303030303030301a05756c756e611a0475757364")
	require.NoError(t, err)
	var params Params
	require.NoError(t, params.Unmarshal(wire))
	require.Equal(t, NewParams(true, math.LegacyNewDecWithPrec(37, 2), []string{"uluna", "uusd"}), params)
	require.NoError(t, params.Validate())
	encoded, err := params.Marshal()
	require.NoError(t, err)
	require.Equal(t, wire, encoded)
}
