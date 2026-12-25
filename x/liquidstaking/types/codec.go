package types

import (
	"github.com/cosmos/cosmos-sdk/codec"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/msgservice"
)

// RegisterLegacyAminoCodec registers the amino names used for JSON signing.
func RegisterLegacyAminoCodec(c *codec.LegacyAmino) {
	c.RegisterConcrete(&MsgDeposit{}, "liquidstaking/MsgDeposit", nil)
	c.RegisterConcrete(&MsgDonate{}, "liquidstaking/MsgDonate", nil)
	c.RegisterConcrete(&MsgRedeem{}, "liquidstaking/MsgRedeem", nil)
	c.RegisterConcrete(&MsgCancelRedeem{}, "liquidstaking/MsgCancelRedeem", nil)
	c.RegisterConcrete(&MsgClaim{}, "liquidstaking/MsgClaim", nil)
	c.RegisterConcrete(&MsgSchedulePolicyRevision{}, "liquidstaking/MsgSchedulePolicyRevision", nil)
	c.RegisterConcrete(&MsgAddValidator{}, "liquidstaking/MsgAddValidator", nil)
	c.RegisterConcrete(&MsgRemoveValidator{}, "liquidstaking/MsgRemoveValidator", nil)
	c.RegisterConcrete(&MsgSetParams{}, "liquidstaking/MsgSetParams", nil)
	c.RegisterConcrete(&MsgUpdateParams{}, "liquidstaking/MsgUpdateParams", nil)
	c.RegisterConcrete(&MsgClearPause{}, "liquidstaking/MsgClearPause", nil)
	c.RegisterConcrete(&Params{}, "liquidstaking/Params", nil)
}

// RegisterInterfaces registers the messages and the Msg service.
func RegisterInterfaces(r codectypes.InterfaceRegistry) {
	r.RegisterImplementations((*sdk.Msg)(nil),
		&MsgDeposit{}, &MsgDonate{}, &MsgRedeem{}, &MsgCancelRedeem{}, &MsgClaim{},
		&MsgSchedulePolicyRevision{}, &MsgUpdateParams{}, &MsgClearPause{},
		&MsgAddValidator{}, &MsgRemoveValidator{}, &MsgSetParams{},
	)
	msgservice.RegisterMsgServiceDesc(r, &_Msg_serviceDesc)
}
