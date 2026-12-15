package recoverylock

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	authcodec "github.com/cosmos/cosmos-sdk/codec/address"
	sdk "github.com/cosmos/cosmos-sdk/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"

	"github.com/stretchr/testify/require"
	"github.com/terra-money/core/v2/app/ante/blacklist"
	"github.com/terra-money/core/v2/app/recoverylock/core"
)

func TestRecoveryLockManifestKeys(t *testing.T) {
	for _, pair := range []struct {
		typ  reflect.Type
		keys []string
	}{
		{reflect.TypeOf(manifest{}), manifestKeys},
		{reflect.TypeOf(exitCode{}), exitCodeKeys},
	} {
		tags := make([]string, 0, pair.typ.NumField())
		for i := 0; i < pair.typ.NumField(); i++ {
			tags = append(tags, pair.typ.Field(i).Tag.Get("json"))
		}
		require.True(t, slices.Equal(tags, pair.keys))
	}
}

func TestRecoveryLockStartupManifest(t *testing.T) {
	ac := authcodec.NewBech32Codec(AccountPrefix)
	wallet, err := ac.BytesToString(bytes.Repeat([]byte{7}, 20))
	require.NoError(t, err)
	list := []byte(wallet + "\n")
	digest := sha256.Sum256(list)
	base := manifest{
		ChainID: ChainID, RecoveryAddress: recoveryAddress, FeePayers: []string{firstFeePayer, secondFeePayer},
		ActivationHeight: json.RawMessage("25000000"), ExpiryTime: json.RawMessage("1900000000"),
		ListSHA256: hex.EncodeToString(digest[:]), ListCount: 1,
		ExitCodes: []exitCode{{Checksum: strings.Repeat("12", 32), Kind: "ve3-asset-staking"}},
	}
	t.Run("valid", func(t *testing.T) {
		params, err := json.Marshal(base)
		require.NoError(t, err)
		cfg := mustConfig(ChainID, list, params, nil)
		require.NotNil(t, cfg)
		height, expiry := cfg.Window()
		require.EqualValues(t, 25000000, height)
		require.EqualValues(t, 1900000000, expiry)
	})
	pending := json.RawMessage(`"` + pendingTiming + `"`)
	for _, tc := range []struct {
		name   string
		change func(*manifest)
		error  string
	}{
		{"pending activation", func(p *manifest) { p.ActivationHeight = pending }, "activation_height must be set before tagging"},
		{"pending expiry", func(p *manifest) { p.ExpiryTime = pending }, "expiry_time must be set before tagging"},
		{"both pending", func(p *manifest) {
			p.ActivationHeight = pending
			p.ExpiryTime = p.ActivationHeight
		}, "activation_height must be set before tagging"},
		{"test values", func(p *manifest) { p.TestValues = true }, "test_values must be false"},
		{"list digest", func(p *manifest) { p.ListSHA256 = strings.Repeat("0", 64) }, "list_sha256"},
		{"list count", func(p *manifest) { p.ListCount++ }, "list_count"},
		{"fee payers", func(p *manifest) { p.FeePayers = []string{wallet, secondFeePayer} }, "fee payers"},
		{"missing exits", func(p *manifest) { p.ExitCodes = nil }, "exit_codes"},
		{"empty exits", func(p *manifest) { p.ExitCodes = []exitCode{} }, "verified contract exit codes are required"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := base
			tc.change(&p)
			params, err := json.Marshal(p)
			require.NoError(t, err)
			var result any
			func() {
				defer func() { result = recover() }()
				mustConfig(ChainID, list, params, nil)
			}()
			err, ok := result.(error)
			require.True(t, ok, "expected startup panic, got %v", result)
			require.ErrorContains(t, err, tc.error)
			require.ErrorContains(t, err, ChainID)
		})
	}

}

func TestRecoveryLockProductionAddressPolicy(t *testing.T) {
	const wallet = "terra1uaspcnh3r5etr3szfmgn6ecuum00dm3l7fstvz"
	const other = "terra1xa3pmdxxudegk9wysvjundsknlaa6frgs864vz"
	require.False(t, blacklist.Blacklist[wallet])
	require.True(t, blacklist.Blacklist[other])

	cfg := productionFixture(t)

	lock := New(ChainID, cfg, nil, ac, nil, nil, nil)
	from, err := lock.AddrBytes(wallet)
	require.NoError(t, err)
	require.True(t, cfg.IsListed(from))
	vault, err := lock.AddrString(cfg.Recovery())
	require.NoError(t, err)
	msg := &banktypes.MsgSend{FromAddress: wallet, ToAddress: vault,
		Amount: sdk.NewCoins(sdk.NewInt64Coin("uluna", 1))}
	require.NoError(t, lock.Rules.Check(cfg, sdk.Context{}, sdk.MsgTypeURL(msg), msg, from))
	msg.ToAddress = other
	require.Error(t, lock.Rules.Check(cfg, sdk.Context{}, sdk.MsgTypeURL(msg), msg, from))
}

func productionFixture(tb testing.TB) *core.Config {
	tb.Helper()
	var params manifest
	require.NoError(tb, json.Unmarshal(paramsFile, &params))
	params.ActivationHeight = json.RawMessage("25000000")
	params.ExpiryTime = json.RawMessage("1900000000")
	data, err := json.Marshal(params)
	require.NoError(tb, err)
	cfg, err := parseManifest(ChainID, listedFile, data, blacklist.Blacklist)
	require.NoError(tb, err)

	return cfg
}

func BenchmarkRecoveryLockFullList(b *testing.B) {
	cfg := productionFixture(b)
	lock := New(ChainID, cfg, nil, ac, nil, nil, nil)
	guard := lock.SendRestriction()
	addresses := cfg.Listed()
	recovery := sdk.AccAddress(cfg.Recovery())
	height, expiry := cfg.Window()
	var ctx context.Context = sdk.Context{}.WithContext(context.Background()).WithChainID(ChainID).
		WithBlockHeight(height).WithBlockTime(time.Unix(expiry-1, 0))

	b.ReportAllocs()
	for b.Loop() {
		for _, address := range addresses {
			if _, err := guard(ctx, sdk.AccAddress(address), recovery, nil); err != nil {
				b.Fatal(err)
			}
		}
	}
}

func TestPiscoManifest(t *testing.T) {
	require.Nil(t, MustConfig("unknown-1", nil))
	require.Nil(t, MustConfig("PISCO-1", nil))

	var p manifest
	require.NoError(t, json.Unmarshal(piscoParamsFile, &p))
	pending := json.RawMessage(`"` + pendingTiming + `"`)
	p.ActivationHeight = json.RawMessage("3")
	p.ExpiryTime = json.RawMessage("1900000000")

	for _, tc := range []struct {
		name    string
		change  func(*manifest)
		message string
	}{
		{"activation", func(p *manifest) { p.ActivationHeight = pending }, "activation_height must be set before tagging"},
		{"expiry", func(p *manifest) { p.ExpiryTime = pending }, "expiry_time must be set before tagging"},
		{"test values", func(p *manifest) { p.TestValues = true }, "test_values must be false"},
		{"wrong chain", func(p *manifest) { p.ChainID = ChainID }, `chain_id must be "pisco-1"`},
		{"wrong payer", func(p *manifest) { p.FeePayers = []string{firstFeePayer, secondFeePayer} }, "unexpected recovery address or fee payers"},
		{"wrong list hash", func(p *manifest) { p.ListSHA256 = strings.Repeat("0", 64) }, "list_sha256"},
		{"wrong list count", func(p *manifest) { p.ListCount++ }, "list_count"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			invalid := p
			tc.change(&invalid)
			params, err := json.Marshal(invalid)
			require.NoError(t, err)
			_, err = parseManifest(piscoChainID, piscoListedFile, params, nil)
			require.ErrorContains(t, err, tc.message)
		})
	}

	params, err := json.Marshal(p)
	require.NoError(t, err)
	cfg := mustConfig(piscoChainID, piscoListedFile, params, nil)
	require.Len(t, cfg.Listed(), 5)
	require.Zero(t, cfg.ExitCodeCount())
	require.Len(t, cfg.FeePayers(), 2)
	lock := New(piscoChainID, cfg, nil, ac, nil, nil, nil)
	require.True(t, lock.active(sdk.Context{}.WithChainID(piscoChainID).WithBlockHeight(3).WithBlockTime(time.Unix(1899999999, 0))))
	require.False(t, lock.active(sdk.Context{}.WithChainID(ChainID).WithBlockHeight(3).WithBlockTime(time.Unix(1899999999, 0))))
}
