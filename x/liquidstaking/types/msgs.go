package types

import (
	errorsmod "cosmossdk.io/errors"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
)

func optionalAddress(s string) error {
	if s == "" {
		return nil
	}
	_, err := sdk.AccAddressFromBech32(s)
	return err
}

// ValidateBasic checks the terms that need no state.
func (m MsgDeposit) ValidateBasic() error {
	if _, err := sdk.AccAddressFromBech32(m.Signer); err != nil {
		return errorsmod.Wrap(sdkerrors.ErrInvalidAddress, err.Error())
	}
	if err := optionalAddress(m.Recipient); err != nil {
		return errorsmod.Wrap(sdkerrors.ErrInvalidAddress, err.Error())
	}
	if !m.Amount.IsValid() || !m.Amount.IsPositive() {
		return errorsmod.Wrap(ErrInvalidAmount, "deposit must be positive")
	}
	if m.MinShares.IsNil() || m.MinShares.IsNegative() {
		return errorsmod.Wrap(ErrInvalidAmount, "minimum shares must not be negative")
	}
	if m.DeadlineHeight < 0 {
		return errorsmod.Wrap(ErrDeadlinePassed, "deadline height must not be negative")
	}
	if m.OperationId == "" || len(m.OperationId) > MaxOperationIDLength {
		return errorsmod.Wrapf(sdkerrors.ErrInvalidRequest, "operation ID must have 1 to %d bytes", MaxOperationIDLength)
	}
	return nil
}

func (m MsgDonate) ValidateBasic() error {
	if _, err := sdk.AccAddressFromBech32(m.Signer); err != nil {
		return errorsmod.Wrap(sdkerrors.ErrInvalidAddress, err.Error())
	}
	if !m.Amount.IsValid() || !m.Amount.IsPositive() {
		return errorsmod.Wrap(ErrInvalidAmount, "donation must be positive")
	}
	return nil
}

func (m MsgRedeem) ValidateBasic() error {
	if _, err := sdk.AccAddressFromBech32(m.Signer); err != nil {
		return errorsmod.Wrap(sdkerrors.ErrInvalidAddress, err.Error())
	}
	if err := optionalAddress(m.Recipient); err != nil {
		return errorsmod.Wrap(sdkerrors.ErrInvalidAddress, err.Error())
	}
	if m.Shares.IsNil() || !m.Shares.IsPositive() {
		return errorsmod.Wrap(ErrInvalidAmount, "shares must be positive")
	}
	return nil
}

func (m MsgCancelRedeem) ValidateBasic() error {
	if _, err := sdk.AccAddressFromBech32(m.Recipient); err != nil {
		return errorsmod.Wrap(sdkerrors.ErrInvalidAddress, err.Error())
	}
	if m.Shares.IsNil() || !m.Shares.IsPositive() {
		return errorsmod.Wrap(ErrInvalidAmount, "shares must be positive")
	}
	return nil
}

func (m MsgClaim) ValidateBasic() error {
	if _, err := sdk.AccAddressFromBech32(m.Signer); err != nil {
		return errorsmod.Wrap(sdkerrors.ErrInvalidAddress, err.Error())
	}
	seen := make(map[string]bool, len(m.Recipients))
	for _, r := range m.Recipients {
		if _, err := sdk.AccAddressFromBech32(r); err != nil {
			return errorsmod.Wrap(sdkerrors.ErrInvalidAddress, err.Error())
		}
		if seen[r] {
			return errorsmod.Wrapf(sdkerrors.ErrInvalidRequest, "recipient %s is listed twice", r)
		}
		seen[r] = true
	}
	return nil
}

func (m MsgSchedulePolicyRevision) ValidateBasic() error {
	if _, err := sdk.AccAddressFromBech32(m.Authority); err != nil {
		return errorsmod.Wrap(sdkerrors.ErrInvalidAddress, err.Error())
	}
	return m.Revision.Validate()
}

func (m MsgUpdateParams) ValidateBasic() error {
	if _, err := sdk.AccAddressFromBech32(m.Authority); err != nil {
		return errorsmod.Wrap(sdkerrors.ErrInvalidAddress, err.Error())
	}
	return m.Params.Validate()
}
