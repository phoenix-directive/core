package keeper

import (
	"context"

	errorsmod "cosmossdk.io/errors"
	sdk "github.com/cosmos/cosmos-sdk/types"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"

	"github.com/terra-money/core/v2/x/liquidstaking/types"
)

type msgServer struct{ k *Keeper }

// NewMsgServerImpl returns the transaction service.
func NewMsgServerImpl(k *Keeper) types.MsgServer { return msgServer{k: k} }

var _ types.MsgServer = msgServer{}

func orSigner(recipient string, signer sdk.AccAddress) (sdk.AccAddress, error) {
	if recipient == "" {
		return signer, nil
	}
	return sdk.AccAddressFromBech32(recipient)
}

func (s msgServer) Deposit(goCtx context.Context, msg *types.MsgDeposit) (*types.MsgDepositResponse, error) {
	if err := msg.ValidateBasic(); err != nil {
		return nil, err
	}
	signer, err := sdk.AccAddressFromBech32(msg.Signer)
	if err != nil {
		return nil, err
	}
	recipient, err := orSigner(msg.Recipient, signer)
	if err != nil {
		return nil, err
	}
	minted, locked, err := s.k.Deposit(sdk.UnwrapSDKContext(goCtx), signer, recipient, msg.Amount, msg.MinShares, msg.DeadlineHeight, msg.OperationId)
	if err != nil {
		return nil, err
	}
	return &types.MsgDepositResponse{MintedShares: minted, LockedShares: locked}, nil
}

func (s msgServer) Donate(goCtx context.Context, msg *types.MsgDonate) (*types.MsgDonateResponse, error) {
	if err := msg.ValidateBasic(); err != nil {
		return nil, err
	}
	signer, err := sdk.AccAddressFromBech32(msg.Signer)
	if err != nil {
		return nil, err
	}
	if err := s.k.Donate(sdk.UnwrapSDKContext(goCtx), signer, msg.Amount); err != nil {
		return nil, err
	}
	return &types.MsgDonateResponse{}, nil
}

func (s msgServer) Redeem(goCtx context.Context, msg *types.MsgRedeem) (*types.MsgRedeemResponse, error) {
	if err := msg.ValidateBasic(); err != nil {
		return nil, err
	}
	signer, err := sdk.AccAddressFromBech32(msg.Signer)
	if err != nil {
		return nil, err
	}
	recipient, err := orSigner(msg.Recipient, signer)
	if err != nil {
		return nil, err
	}
	batch, err := s.k.Redeem(sdk.UnwrapSDKContext(goCtx), signer, recipient, msg.Shares)
	if err != nil {
		return nil, err
	}
	return &types.MsgRedeemResponse{BatchId: batch}, nil
}

func (s msgServer) CancelRedeem(goCtx context.Context, msg *types.MsgCancelRedeem) (*types.MsgCancelRedeemResponse, error) {
	if err := msg.ValidateBasic(); err != nil {
		return nil, err
	}
	recipient, err := sdk.AccAddressFromBech32(msg.Recipient)
	if err != nil {
		return nil, err
	}
	if err := s.k.CancelRedeem(sdk.UnwrapSDKContext(goCtx), recipient, msg.Shares); err != nil {
		return nil, err
	}
	return &types.MsgCancelRedeemResponse{}, nil
}

func (s msgServer) Claim(goCtx context.Context, msg *types.MsgClaim) (*types.MsgClaimResponse, error) {
	if err := msg.ValidateBasic(); err != nil {
		return nil, err
	}
	signer, err := sdk.AccAddressFromBech32(msg.Signer)
	if err != nil {
		return nil, err
	}
	recipients := []sdk.AccAddress{signer}
	if len(msg.Recipients) > 0 {
		recipients = recipients[:0]
		for _, r := range msg.Recipients {
			addr, err := sdk.AccAddressFromBech32(r)
			if err != nil {
				return nil, err
			}
			recipients = append(recipients, addr)
		}
	}
	paid, err := s.k.Claim(sdk.UnwrapSDKContext(goCtx), msg.BatchId, recipients)
	if err != nil {
		return nil, err
	}
	return &types.MsgClaimResponse{Paid: paid}, nil
}

func (s msgServer) SchedulePolicyRevision(goCtx context.Context, msg *types.MsgSchedulePolicyRevision) (*types.MsgSchedulePolicyRevisionResponse, error) {
	if msg.Authority != s.k.authority {
		return nil, errorsmod.Wrapf(govtypes.ErrInvalidSigner, "expected %s, got %s", s.k.authority, msg.Authority)
	}
	if err := s.k.SchedulePolicyRevision(sdk.UnwrapSDKContext(goCtx), msg.Revision); err != nil {
		return nil, err
	}
	return &types.MsgSchedulePolicyRevisionResponse{}, nil
}

func (s msgServer) AddValidator(goCtx context.Context, msg *types.MsgAddValidator) (*types.MsgAddValidatorResponse, error) {
	if msg.Authority != s.k.authority {
		return nil, errorsmod.Wrapf(govtypes.ErrInvalidSigner, "expected %s, got %s", s.k.authority, msg.Authority)
	}
	revision, err := s.k.AddValidators(sdk.UnwrapSDKContext(goCtx), msg.Validators)
	if err != nil {
		return nil, err
	}
	return &types.MsgAddValidatorResponse{Version: revision.Version, FirstEpoch: revision.FirstEpoch}, nil
}

func (s msgServer) RemoveValidator(goCtx context.Context, msg *types.MsgRemoveValidator) (*types.MsgRemoveValidatorResponse, error) {
	if msg.Authority != s.k.authority {
		return nil, errorsmod.Wrapf(govtypes.ErrInvalidSigner, "expected %s, got %s", s.k.authority, msg.Authority)
	}
	revision, err := s.k.RemoveValidators(sdk.UnwrapSDKContext(goCtx), msg.Validators)
	if err != nil {
		return nil, err
	}
	return &types.MsgRemoveValidatorResponse{Version: revision.Version, FirstEpoch: revision.FirstEpoch}, nil
}

func (s msgServer) SetParams(goCtx context.Context, msg *types.MsgSetParams) (*types.MsgSetParamsResponse, error) {
	if msg.Authority != s.k.authority {
		return nil, errorsmod.Wrapf(govtypes.ErrInvalidSigner, "expected %s, got %s", s.k.authority, msg.Authority)
	}
	if err := s.k.SetIssuance(sdk.UnwrapSDKContext(goCtx), msg.Params); err != nil {
		return nil, err
	}
	return &types.MsgSetParamsResponse{}, nil
}

func (s msgServer) UpdateParams(goCtx context.Context, msg *types.MsgUpdateParams) (*types.MsgUpdateParamsResponse, error) {
	if msg.Authority != s.k.authority {
		return nil, errorsmod.Wrapf(govtypes.ErrInvalidSigner, "expected %s, got %s", s.k.authority, msg.Authority)
	}
	if err := msg.Params.Validate(); err != nil {
		return nil, err
	}
	if err := s.k.Params.Set(goCtx, msg.Params); err != nil {
		return nil, err
	}
	return &types.MsgUpdateParamsResponse{}, nil
}

func (s msgServer) ClearPause(goCtx context.Context, msg *types.MsgClearPause) (*types.MsgClearPauseResponse, error) {
	if msg.Authority != s.k.authority {
		return nil, errorsmod.Wrapf(govtypes.ErrInvalidSigner, "expected %s, got %s", s.k.authority, msg.Authority)
	}
	if err := s.k.ClearPause(sdk.UnwrapSDKContext(goCtx)); err != nil {
		return nil, err
	}
	return &types.MsgClearPauseResponse{}, nil
}
