package recoverylock

import (
	"context"

	sdk "github.com/cosmos/cosmos-sdk/types"

	feesharetypes "github.com/terra-money/core/v2/x/feeshare/types"
	tokenfactorytypes "github.com/terra-money/core/v2/x/tokenfactory/types"
)

// FeeShareReader reads the current stream beneficiary.
type FeeShareReader interface {
	GetFeeShare(sdk.Context, sdk.Address) (feesharetypes.FeeShare, bool)
}

// SetFeeShareReader supplies the keeper after construction.
func (l *Lock) SetFeeShareReader(r FeeShareReader) { l.feeShare = r }

func (l *Lock) isListedAddress(s string) bool {
	addr, err := l.AddrBytes(s)
	return err == nil && l.Cfg.IsListed(addr)
}

func (l *Lock) checkTerraMessage(ctx sdk.Context, msg sdk.Msg) error {
	switch m := msg.(type) {
	case *tokenfactorytypes.MsgBurn:
		if l.isListedAddress(m.BurnFromAddress) {
			return lockedf("cannot burn coins of a listed account")
		}
	case *tokenfactorytypes.MsgForceTransfer:
		if l.isListedAddress(m.TransferFromAddress) {
			return lockedf("cannot force transfer coins of a listed account")
		}
	case *feesharetypes.MsgRegisterFeeShare:
		return l.checkFeeShare(ctx, m.ContractAddress)
	case *feesharetypes.MsgUpdateFeeShare:
		return l.checkFeeShare(ctx, m.ContractAddress)
	case *feesharetypes.MsgCancelFeeShare:
		return l.checkFeeShare(ctx, m.ContractAddress)
	}
	return nil
}

func (l *Lock) checkFeeShare(ctx sdk.Context, contract string) error {
	addr, err := l.AddrBytes(contract)
	if err != nil {
		return nil
	}
	if info := l.wasm.GetContractInfo(ctx, addr); info != nil {
		if l.isListedAddress(info.Creator) || l.isListedAddress(info.Admin) {
			return lockedf("cannot change fee share for a listed contract creator or administrator")
		}
	}
	if share, found := l.feeShare.GetFeeShare(ctx, sdk.AccAddress(addr)); found {
		if l.isListedAddress(share.DeployerAddress) || l.isListedAddress(share.WithdrawerAddress) {
			return lockedf("cannot change fee share for a listed deployer or withdrawer")
		}
	}
	return nil
}

type feeShareMsgServer struct {
	feesharetypes.MsgServer
	lock *Lock
}

func (s feeShareMsgServer) RegisterFeeShare(ctx context.Context, m *feesharetypes.MsgRegisterFeeShare) (*feesharetypes.MsgRegisterFeeShareResponse, error) {
	if err := s.check(ctx, m); err != nil {
		return nil, err
	}
	return s.MsgServer.RegisterFeeShare(ctx, m)
}

func (s feeShareMsgServer) UpdateFeeShare(ctx context.Context, m *feesharetypes.MsgUpdateFeeShare) (*feesharetypes.MsgUpdateFeeShareResponse, error) {
	if err := s.check(ctx, m); err != nil {
		return nil, err
	}
	return s.MsgServer.UpdateFeeShare(ctx, m)
}

func (s feeShareMsgServer) CancelFeeShare(ctx context.Context, m *feesharetypes.MsgCancelFeeShare) (*feesharetypes.MsgCancelFeeShareResponse, error) {
	if err := s.check(ctx, m); err != nil {
		return nil, err
	}
	return s.MsgServer.CancelFeeShare(ctx, m)
}

func (s feeShareMsgServer) check(goCtx context.Context, msg sdk.Msg) error {
	ctx := sdk.UnwrapSDKContext(goCtx)
	if s.lock.active(ctx) {
		return s.lock.checkTerraMessage(ctx, msg)
	}
	return nil
}
