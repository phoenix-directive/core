package blacklist

import (
	"errors"
	"strings"
	"testing"

	sdk "github.com/cosmos/cosmos-sdk/types"
	authsigning "github.com/cosmos/cosmos-sdk/x/auth/signing"
	"github.com/cosmos/cosmos-sdk/x/authz"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"

	"github.com/terra-money/core/v2/app/params"
)

type testSignedTx struct {
	authsigning.SigVerifiableTx
	signers [][]byte
	msgs    []sdk.Msg
	err     error
}

func (tx testSignedTx) GetSigners() ([][]byte, error) {
	return tx.signers, tx.err
}

func (tx testSignedTx) GetMsgs() []sdk.Msg {
	return tx.msgs
}

type testUnsignedTx struct {
	sdk.Tx
}

func (testUnsignedTx) GetMsgs() []sdk.Msg {
	return nil
}

type testFeeTx struct {
	sdk.FeeTx
	granter []byte
}

func (tx testFeeTx) FeeGranter() []byte {
	return tx.granter
}

func (testFeeTx) GetMsgs() []sdk.Msg {
	return nil
}

func TestBlacklistDecorator(t *testing.T) {
	sdk.GetConfig().SetBech32PrefixForAccount("terra", "terrapub")
	addresses := map[string]string{
		// All additions from the corrected October 21 report must reject signed transactions.
		"October 21 victim 1":    "terra18qrnsf3ezfpupp2q3kzvdcdes70zes0awn7vzs",
		"October 21 victim 2":    "terra1lhhuy83tal3mvv7tj06457zdfnjcx977hj58g5",
		"October 21 victim 3":    "terra1f66y5zw73eazq8h6fj5ys2xaj3nv4txja0qtan",
		"October 21 victim 4":    "terra10zwy3xhhhacsd9tjqpas6wpfst5ztnetflugfd",
		"October 21 victim 5":    "terra18322n4kk8sw5x3lp4kaa2wujps83h9gpvftg9x",
		"October 21 attacker 6":  "terra19djtx5u9lrx26n9x9k6g09qk6rc9a0nr0h3gh6",
		"October 21 attacker 7":  "terra15xm7vu6htukf92htynx6gaemfxvafsp4gqknk9",
		"October 21 attacker 8":  "terra1y9e9uu65x2qfdqyjcevrzwnsxldltldq4mesj4",
		"October 21 attacker 9":  "terra1s6qty8hr0j47s4msscrhf4stukv23pkhz8lzkw",
		"October 21 attacker 10": "terra1xgcangjrxqpxttzsea0eac59ty07uuvnwh4jgr",
		"October 21 attacker 11": "terra1andm8a06zarvxgg58yjupmhehl03xc35zrgecy",
		"October 21 attacker 12": "terra10jgnetp0hguyya92drmm23lmx8lckd85hzyu6r",
		"October 21 attacker 13": "terra1m842k7xzlfmmgckv63ktc3uylh8zyap6gfz2kj",
		"October 21 attacker 14": "terra1sfjlvddju0zdp5ce6wuvtw9l4y5lp9swkk3nmn",
		"victim":                 "terra1kvwkvurw4xexw69ef772p95jajnjjjsq6d5uca",
		"attacker":               "terra1agp4wwzgn6fuxqrsqgjvfhvmfqf63ekvn9nvyh",
	}
	for role, address := range addresses {
		if !Blacklist[address] {
			t.Fatalf("%s address %s is missing from the blacklist", role, address)
		}
	}

	allowed := sdk.AccAddress(make([]byte, 20))
	decorator := NewBlacklistDecorator(params.MakeEncodingConfig().Marshaler)
	ctx := sdk.Context{}
	called := false
	next := func(ctx sdk.Context, tx sdk.Tx, simulate bool) (sdk.Context, error) {
		called = true
		return ctx, nil
	}

	for _, address := range addresses {
		blocked, err := sdk.AccAddressFromBech32(address)
		if err != nil {
			t.Fatal(err)
		}
		called = false
		_, err = decorator.AnteHandle(ctx, testSignedTx{signers: [][]byte{allowed, blocked}}, false, next)
		if err == nil || !strings.Contains(err.Error(), "is blacklisted") || called {
			t.Fatalf("blacklisted signer %s was not rejected: err=%v, next called=%t", address, err, called)
		}
	}

	_, err := decorator.AnteHandle(ctx, testSignedTx{signers: [][]byte{allowed}}, false, next)
	if err != nil || !called {
		t.Fatalf("allowed signer was not passed to next decorator: err=%v, next called=%t", err, called)
	}

	called = false
	signerErr := errors.New("invalid signers")
	_, err = decorator.AnteHandle(ctx, testSignedTx{err: signerErr}, false, next)
	if !errors.Is(err, signerErr) || called {
		t.Fatalf("signer error was not returned: err=%v, next called=%t", err, called)
	}

	_, err = decorator.AnteHandle(ctx, testUnsignedTx{}, false, next)
	if err != nil || !called {
		t.Fatalf("unsigned transaction was not passed to next decorator: err=%v, next called=%t", err, called)
	}
}

func TestBlacklistDecoratorAuthz(t *testing.T) {
	sdk.GetConfig().SetBech32PrefixForAccount("terra", "terrapub")
	blocked, err := sdk.AccAddressFromBech32("terra1kvwkvurw4xexw69ef772p95jajnjjjsq6d5uca")
	if err != nil {
		t.Fatal(err)
	}
	grantee := sdk.AccAddress(make([]byte, 20))
	decorator := NewBlacklistDecorator(params.MakeEncodingConfig().Marshaler)
	ctx := sdk.Context{}
	nextCalled := false
	next := func(ctx sdk.Context, tx sdk.Tx, simulate bool) (sdk.Context, error) {
		nextCalled = true
		return ctx, nil
	}

	for _, depth := range []int{0, 1, 11} {
		inner := &banktypes.MsgSend{FromAddress: blocked.String(), ToAddress: grantee.String()}
		exec := authz.NewMsgExec(grantee, []sdk.Msg{inner})
		for i := 0; i < depth; i++ {
			innerExec := exec
			exec = authz.NewMsgExec(grantee, []sdk.Msg{&innerExec})
		}
		nextCalled = false
		_, err = decorator.AnteHandle(ctx, testSignedTx{
			signers: [][]byte{grantee},
			msgs:    []sdk.Msg{&exec},
		}, false, next)
		if err == nil || !strings.Contains(err.Error(), "is blacklisted") || nextCalled {
			t.Fatalf("authz bypass was not rejected (depth=%d): err=%v, next called=%t", depth, err, nextCalled)
		}
	}

	allowed := &banktypes.MsgSend{FromAddress: grantee.String(), ToAddress: grantee.String()}
	exec := authz.NewMsgExec(grantee, []sdk.Msg{allowed})
	for i := 0; i < 11; i++ {
		innerExec := exec
		exec = authz.NewMsgExec(grantee, []sdk.Msg{&innerExec})
	}
	nextCalled = false
	_, err = decorator.AnteHandle(ctx, testSignedTx{
		signers: [][]byte{grantee},
		msgs:    []sdk.Msg{&exec},
	}, false, next)
	if err != nil || !nextCalled {
		t.Fatalf("allowed deeply nested authz message was rejected: err=%v, next called=%t", err, nextCalled)
	}
}

func TestBlacklistDecoratorFeeGranter(t *testing.T) {
	sdk.GetConfig().SetBech32PrefixForAccount("terra", "terrapub")
	blocked, err := sdk.AccAddressFromBech32("terra1kvwkvurw4xexw69ef772p95jajnjjjsq6d5uca")
	if err != nil {
		t.Fatal(err)
	}
	allowed := sdk.AccAddress(make([]byte, 20))
	decorator := NewBlacklistDecorator(params.MakeEncodingConfig().Marshaler)
	called := false
	next := func(ctx sdk.Context, tx sdk.Tx, simulate bool) (sdk.Context, error) {
		called = true
		return ctx, nil
	}

	for _, tc := range []struct {
		name    string
		granter []byte
		blocked bool
	}{
		{name: "blacklisted", granter: blocked, blocked: true},
		{name: "allowed", granter: allowed},
		{name: "absent"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			called = false
			_, err := decorator.AnteHandle(sdk.Context{}, testFeeTx{granter: tc.granter}, false, next)
			if tc.blocked {
				if err == nil || !strings.Contains(err.Error(), "fee granter "+blocked.String()+" is blacklisted") || called {
					t.Fatalf("blacklisted fee granter was not rejected: err=%v, next called=%t", err, called)
				}
			} else if err != nil || !called {
				t.Fatalf("allowed fee granter was rejected: err=%v, next called=%t", err, called)
			}
		})
	}
}

func TestBlacklistDecoratorTestChainAddress(t *testing.T) {
	sdk.GetConfig().SetBech32PrefixForAccount("terra", "terrapub")
	address, err := sdk.AccAddressFromBech32("terra1a698u5rm2x6y50x5m3q37tnn0k6d4rjpfc8e7h")
	if err != nil {
		t.Fatal(err)
	}
	decorator := NewBlacklistDecorator(params.MakeEncodingConfig().Marshaler)

	for _, tc := range []struct {
		chainID string
		blocked bool
	}{
		{chainID: "blacklist-v222-test-1", blocked: true},
		{chainID: "phoenix-1", blocked: false},
	} {
		t.Run(tc.chainID, func(t *testing.T) {
			called := false
			next := func(ctx sdk.Context, tx sdk.Tx, simulate bool) (sdk.Context, error) {
				called = true
				return ctx, nil
			}
			_, err := decorator.AnteHandle(sdk.Context{}.WithChainID(tc.chainID), testSignedTx{
				signers: [][]byte{address},
			}, false, next)
			if tc.blocked && (err == nil || !strings.Contains(err.Error(), "is blacklisted") || called) {
				t.Fatalf("test address was not blocked on %s: err=%v, next called=%t", tc.chainID, err, called)
			}
			if !tc.blocked && (err != nil || !called) {
				t.Fatalf("test address was blocked on %s: err=%v, next called=%t", tc.chainID, err, called)
			}
		})
	}
}

// Upstream v2.23 correction ae4a837 removes all three. The v2.22.2
// recovery release had only removed the last one from the signer list.
func TestMisclassifiedSignersRemainRemoved(t *testing.T) {
	for _, address := range []string{
		"terra14hwe4te0aeyg7wtatxc6xk2yd420e7zyu076pw",
		"terra1xa3pmdxxudegk9wysvjundsknlaa6frgs864vz",
		"terra1uaspcnh3r5etr3szfmgn6ecuum00dm3l7fstvz",
	} {
		if Blacklist[address] {
			t.Errorf("misclassified signer %s was reintroduced", address)
		}
	}
}
