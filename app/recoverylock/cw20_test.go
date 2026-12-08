package recoverylock

import (
	"bytes"
	"fmt"
	"testing"

	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	"github.com/stretchr/testify/require"

	"github.com/terra-money/core/v2/app/recoverylock/core"
)

func TestRecoveryLockCW20Allowance(t *testing.T) {
	listed := bytes.Repeat([]byte{1}, core.AddrLen)
	recovery := bytes.Repeat([]byte{2}, core.AddrLen)
	payer := bytes.Repeat([]byte{3}, core.AddrLen)
	other := bytes.Repeat([]byte{4}, core.AddrLen)
	cfg, err := core.NewConfig([][]byte{listed}, recovery, [][]byte{payer}, 2, 1000)
	require.NoError(t, err)
	lock := New(ChainID, cfg, nil, ac, nil, nil, nil)
	for _, action := range []string{"transfer_from", "send_from", "burn_from"} {
		t.Run(action, func(t *testing.T) {
			payload := func(owner []byte) *wasmtypes.MsgExecuteContract {
				return &wasmtypes.MsgExecuteContract{
					Sender: mustString(t, other),
					Msg:    []byte(fmt.Sprintf(`{%q:{"owner":%q,"amount":"1"}}`, action, mustString(t, owner))),
				}
			}
			require.ErrorIs(t, lock.checkCW20Allowance(payload(listed)), ErrLocked)
			require.NoError(t, lock.checkCW20Allowance(payload(other)))
		})
	}
}
