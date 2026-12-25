package v2_23_test

import (
	"context"
	"flag"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	errorsmod "cosmossdk.io/errors"
	"github.com/cosmos/cosmos-sdk/client/tx"
	"github.com/cosmos/cosmos-sdk/codec"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	"github.com/cosmos/cosmos-sdk/std"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/tx/signing"
	"github.com/cosmos/cosmos-sdk/x/auth/ante"
	authsigning "github.com/cosmos/cosmos-sdk/x/auth/signing"
	authtx "github.com/cosmos/cosmos-sdk/x/auth/tx"
	bank "github.com/cosmos/cosmos-sdk/x/bank/types"
)

// This file also runs standalone with Phoenix v2.22.2's go.mod and go.sum.
// go test -v /path/to/timeout_test.go -args -phoenix
var phoenix = flag.Bool("phoenix", false, "check timeout boundaries using the v2.22.2 SDK")

func TestTransactionTimeout(t *testing.T) {
	registry := codectypes.NewInterfaceRegistry()
	std.RegisterInterfaces(registry)
	bank.RegisterInterfaces(registry)
	cfg := authtx.NewTxConfig(codec.NewProtoCodec(registry), authtx.DefaultSignModes)
	key := secp256k1.GenPrivKey()
	from := sdk.AccAddress(key.PubKey().Address())
	data := authsigning.SignerData{Address: from.String(), ChainID: "timeout-fixture", AccountNumber: 8, Sequence: 2, PubKey: key.PubKey()}
	send := bank.NewMsgSend(from, sdk.AccAddress(make([]byte, 20)), sdk.NewCoins(sdk.NewInt64Coin("uluna", 1)))
	sign := func(height uint64, when time.Time) sdk.Tx {
		b := cfg.NewTxBuilder()
		require.NoError(t, b.SetMsgs(send))
		b.SetGasLimit(200000)
		b.SetTimeoutHeight(height)
		if !when.IsZero() {
			b.(interface{ SetTimeoutTimestamp(time.Time) }).SetTimeoutTimestamp(when)
		}
		mode := signing.SignMode_SIGN_MODE_DIRECT
		require.NoError(t, b.SetSignatures(signing.SignatureV2{PubKey: key.PubKey(), Data: &signing.SingleSignatureData{SignMode: mode}, Sequence: data.Sequence}))
		sig, err := tx.SignWithPrivKey(context.Background(), mode, data, b, key, cfg, data.Sequence)
		require.NoError(t, err)
		require.NoError(t, b.SetSignatures(sig))
		raw, err := cfg.TxEncoder()(b.GetTx())
		require.NoError(t, err)
		decoded, err := cfg.TxDecoder()(raw)
		require.NoError(t, err)
		signBytes, err := authsigning.GetSignBytesAdapter(context.Background(), cfg.SignModeHandler(), mode, data, decoded)
		require.NoError(t, err)
		require.True(t, key.PubKey().VerifySignature(signBytes, sig.Data.(*signing.SingleSignatureData).Signature))
		return decoded
	}
	now := time.Unix(1800000000, 0).UTC()
	ctx := sdk.Context{}.WithBlockHeight(100).WithBlockTime(now).WithChainID(data.ChainID)
	check := ctx.WithIsCheckTx(true)
	recheck := check.WithIsReCheckTx(true)
	run := func(c sdk.Context, msg sdk.Tx, simulate bool) uint32 {
		_, err := ante.NewTxTimeoutHeightDecorator().AnteHandle(c, msg, simulate, func(c sdk.Context, _ sdk.Tx, _ bool) (sdk.Context, error) { return c, nil })
		_, code, _ := errorsmod.ABCIInfo(err, false)
		return code

	}
	for _, timestamp := range []bool{false, true} {
		if timestamp && *phoenix {
			continue
		}
		for _, delta := range []int{-1, 0, 1, 30} {
			height := uint64(100 + delta)
			var when time.Time
			code := uint32(30)
			if timestamp {
				when = now.Add(time.Duration(delta) * time.Second)
				height = 0
				code = 42
			}
			msg := sign(height, when)
			var admit, execute uint32
			if delta < 0 || (delta == 0 && !*phoenix) {
				admit = code
			}
			if delta < 0 {
				execute = code
			}
			actual := []uint32{run(check, msg, false), run(recheck, msg, false), run(ctx, msg, false), run(ctx, msg, true)}
			t.Logf("timestamp=%t delta=%+d CheckTx/ReCheckTx/execution/simulation=%v", timestamp, delta, actual)
			require.Equal(t, []uint32{admit, admit, execute, execute}, actual)
		}
	}
	control := sign(0, time.Time{})
	require.Zero(t, run(check, control, false))
	require.Zero(t, run(recheck, control, false))
	require.Zero(t, run(ctx, control, false))
	// A one-block timeout passes admission at H. A delayed signer or a
	// transaction still queued at H+1 must contend with equality on recheck.
	queued := sign(101, time.Time{})
	require.Zero(t, run(check, queued, false))
	require.Zero(t, run(ctx.WithBlockHeight(101), queued, false))
	if !*phoenix {
		require.EqualValues(t, 30, run(recheck.WithBlockHeight(101), queued, false))
		require.EqualValues(t, 30, run(check.WithBlockHeight(101), queued, false))
		initial := any(check).(interface{ WithIsInitialBlock(bool) sdk.Context }).WithIsInitialBlock(true)
		require.Zero(t, run(initial, sign(100, time.Time{}), false))
	}
	require.EqualValues(t, 30, run(ctx.WithBlockHeight(102), queued, false))
}
