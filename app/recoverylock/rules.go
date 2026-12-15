package recoverylock

import (
	"bytes"
	"context"

	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/x/authz"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	distrtypes "github.com/cosmos/cosmos-sdk/x/distribution/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"

	alliancetypes "github.com/terra-money/alliance/x/alliance/types"

	"github.com/terra-money/core/v2/app/recoverylock/core"
)

// DistrReader is the part of the distribution keeper the rules need.
type DistrReader interface {
	GetDelegatorWithdrawAddr(ctx context.Context, delAddr sdk.AccAddress) (sdk.AccAddress, error)
}

func registerStandardRules(l *Lock, distr DistrReader) {
	// Contract exits require a verified checksum and an allowed message.
	l.Rules.Register(sdk.MsgTypeURL(&wasmtypes.MsgExecuteContract{}), func(c *core.Config, ctx any, msg any, signer []byte) error {
		m := msg.(*wasmtypes.MsgExecuteContract)
		if err := sameAddr(l, m.Sender, signer); err != nil {
			return err
		}
		if len(m.Funds) != 0 {
			return lockedf("contract execute with funds is not allowed")
		}
		kind, ok := l.contractKind(ctx.(sdk.Context), c, m.Contract)
		if !ok {
			return lockedf("contract code is not allowed")
		}
		if kind != cw20Kind {
			return l.checkPositionExit(c, kind, m.Msg, signer)
		}
		recovery, err := l.AddrString(c.Recovery())
		if err != nil {
			return err
		}
		return core.CheckCW20Exit(m.Msg, recovery, func(a string) error {
			_, err := l.AddrBytes(a)
			return err
		})
	})

	l.Rules.Register(sdk.MsgTypeURL(&banktypes.MsgSend{}), func(c *core.Config, _ any, msg any, _ []byte) error {
		m := msg.(*banktypes.MsgSend)
		to, err := l.AddrBytes(m.ToAddress)
		if err != nil {
			return err
		}
		if !c.IsRecovery(to) {
			return lockedf("send to %s: only the recovery address is allowed", m.ToAddress)
		}
		return nil
	})
	l.Rules.Register(sdk.MsgTypeURL(&banktypes.MsgMultiSend{}), func(c *core.Config, _ any, msg any, _ []byte) error {
		for _, o := range msg.(*banktypes.MsgMultiSend).Outputs {
			to, err := l.AddrBytes(o.Address)
			if err != nil {
				return err
			}
			if !c.IsRecovery(to) {
				return lockedf("multi-send output %s: only the recovery address is allowed", o.Address)
			}
		}
		return nil
	})
	// Undelegation and reward withdrawal require a safe reward receiver.
	l.Rules.Register(sdk.MsgTypeURL(&stakingtypes.MsgUndelegate{}), func(c *core.Config, ctx any, msg any, signer []byte) error {
		if err := sameAddr(l, msg.(*stakingtypes.MsgUndelegate).DelegatorAddress, signer); err != nil {
			return err
		}
		return safeWithdrawAddr(c, ctx, distr, signer)
	})
	// Alliance credits unbonded assets and rewards to the delegator.
	l.Rules.Register(sdk.MsgTypeURL(&alliancetypes.MsgUndelegate{}), func(_ *core.Config, _ any, msg any, signer []byte) error {
		return sameAddr(l, msg.(*alliancetypes.MsgUndelegate).DelegatorAddress, signer)
	})
	l.Rules.Register(sdk.MsgTypeURL(&alliancetypes.MsgClaimDelegationRewards{}), func(_ *core.Config, _ any, msg any, signer []byte) error {
		return sameAddr(l, msg.(*alliancetypes.MsgClaimDelegationRewards).DelegatorAddress, signer)
	})
	l.Rules.Register(sdk.MsgTypeURL(&authz.MsgRevoke{}), func(_ *core.Config, _ any, msg any, signer []byte) error {
		return sameAddr(l, msg.(*authz.MsgRevoke).Granter, signer)
	})
	l.Rules.Register(sdk.MsgTypeURL(&distrtypes.MsgWithdrawDelegatorReward{}), func(c *core.Config, ctx any, msg any, signer []byte) error {
		if err := sameAddr(l, msg.(*distrtypes.MsgWithdrawDelegatorReward).DelegatorAddress, signer); err != nil {
			return err
		}
		return safeWithdrawAddr(c, ctx, distr, signer)
	})
	// Commission of a listed validator operator is paid to the operator
	// account's withdraw address, so the same rule applies. The only signer
	// field of the message is validator_address, so the signer bytes are the
	// validator address bytes (sdk.AccAddress(valAddr)).
	l.Rules.Register(sdk.MsgTypeURL(&distrtypes.MsgWithdrawValidatorCommission{}), func(c *core.Config, ctx any, _ any, signer []byte) error {
		return safeWithdrawAddr(c, ctx, distr, signer)
	})
	l.Rules.Register(sdk.MsgTypeURL(&distrtypes.MsgSetWithdrawAddress{}), func(c *core.Config, _ any, msg any, signer []byte) error {
		m := msg.(*distrtypes.MsgSetWithdrawAddress)
		if err := sameAddr(l, m.DelegatorAddress, signer); err != nil {
			return err
		}
		w, err := l.AddrBytes(m.WithdrawAddress)
		if err != nil {
			return err
		}
		if !bytes.Equal(w, signer) && !c.IsRecovery(w) {
			return lockedf("withdraw address may only be the wallet or the recovery address")
		}
		return nil
	})
}

func safeWithdrawAddr(c *core.Config, ctx any, distr DistrReader, signer []byte) error {
	w, err := distr.GetDelegatorWithdrawAddr(ctx.(sdk.Context), signer)
	if err != nil {
		return err
	}
	if !bytes.Equal(w, signer) && !c.IsRecovery(w) {
		return lockedf("withdraw address %s is neither the wallet nor the recovery address; set it first", w)
	}
	return nil
}

// sameAddr requires a bech32 field of the message to be the signer itself.
func sameAddr(l *Lock, field string, signer []byte) error {
	b, err := l.AddrBytes(field)
	if err != nil {
		return err
	}
	if !bytes.Equal(b, signer) {
		return lockedf("address %s is not the signer", field)
	}
	return nil
}
