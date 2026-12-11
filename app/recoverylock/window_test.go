package recoverylock

import (
	"bytes"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/terra-money/core/v2/app/recoverylock/core"
)

func TestRecoveryLockWindow(t *testing.T) {
	listed := bytes.Repeat([]byte{1}, core.AddrLen)
	recovery := bytes.Repeat([]byte{2}, core.AddrLen)
	payer := bytes.Repeat([]byte{3}, core.AddrLen)
	cfg, err := core.NewConfig([][]byte{listed}, recovery, [][]byte{payer}, 10, 1000)
	require.NoError(t, err)
	lock := &Lock{ChainID: ChainID, Cfg: cfg, lastHeight: func() int64 { return 9 }}
	atStart := sdk.Context{}.WithChainID(ChainID).WithBlockHeight(10).WithBlockTime(time.Unix(999, 0))

	require.False(t, lock.active(atStart.WithBlockHeight(9)))
	require.True(t, lock.active(atStart))
	require.False(t, lock.active(atStart.WithBlockTime(time.Unix(1000, 0))))
	require.True(t, lock.active(atStart.WithBlockHeight(9).WithIsCheckTx(true)))
	require.True(t, lock.active(sdk.Context{}.WithChainID(ChainID).WithIsCheckTx(true)))
	require.False(t, lock.active(atStart.WithIsCheckTx(true).WithBlockTime(time.Unix(1000, 0))))
}

// TestRecoveryLockSendRestriction checks the bank restriction: while active,
// coins of a listed account may only go to the recovery address, and credits
// to a listed account (unbonding maturity, rewards, ICS20 and deposit refunds)
// pass unchanged. Outside the window nothing is restricted.
func TestRecoveryLockSendRestriction(t *testing.T) {
	listed := sdk.AccAddress(bytes.Repeat([]byte{1}, core.AddrLen))
	recovery := sdk.AccAddress(bytes.Repeat([]byte{2}, core.AddrLen))
	payer := sdk.AccAddress(bytes.Repeat([]byte{3}, core.AddrLen))
	other := sdk.AccAddress(bytes.Repeat([]byte{4}, core.AddrLen))
	module := sdk.AccAddress(bytes.Repeat([]byte{5}, 32))
	cfg, err := core.NewConfig([][]byte{listed}, recovery, [][]byte{payer}, 10, 1000)
	require.NoError(t, err)
	restrict := (&Lock{ChainID: ChainID, Cfg: cfg}).SendRestriction()
	active := sdk.Context{}.WithChainID(ChainID).WithBlockHeight(10).WithBlockTime(time.Unix(999, 0))

	for _, tc := range []struct {
		name     string
		from, to sdk.AccAddress
		refused  bool
	}{
		{"listed to recovery", listed, recovery, false},
		{"listed to another account", listed, other, true},
		{"listed to a fee payer", listed, payer, true},
		{"listed to a module account", listed, module, true},
		{"listed to itself", listed, listed, true},
		{"module to listed", module, listed, false},
		{"another account to listed", other, listed, false},
		{"another account to another account", other, payer, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			to, err := restrict(active, tc.from, tc.to, nil)
			if tc.refused {
				require.ErrorIs(t, err, ErrLocked)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.to, to)
		})
	}
	for _, ctx := range []sdk.Context{
		active.WithBlockHeight(9),
		active.WithBlockTime(time.Unix(1000, 0)),
		active.WithChainID("pisco-1"),
	} {
		to, err := restrict(ctx, listed, other, nil)
		require.NoError(t, err)
		require.Equal(t, other, to)
	}
}
