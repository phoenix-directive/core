// Package cli holds the liquid staking commands.
package cli

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strconv"

	"cosmossdk.io/math"
	"github.com/cosmos/cosmos-sdk/client"
	"github.com/cosmos/cosmos-sdk/client/flags"
	"github.com/cosmos/cosmos-sdk/client/tx"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/gogoproto/proto"
	"github.com/spf13/cobra"

	"github.com/terra-money/core/v2/x/liquidstaking/types"
)

const (
	flagRecipient   = "recipient"
	flagDeadline    = "deadline-height"
	flagOperationID = "operation-id"
)

func positiveInt(s, what string) (math.Int, error) {
	n, ok := math.NewIntFromString(s)
	if !ok || !n.IsPositive() {
		return n, fmt.Errorf("%s must be a positive integer in base units", what)
	}
	return n, nil
}

func txCmd(use, short string, args cobra.PositionalArgs, build func(ctx client.Context, cmd *cobra.Command, args []string) (sdk.Msg, error)) *cobra.Command {
	cmd := &cobra.Command{Use: use, Short: short, Args: args, RunE: func(cmd *cobra.Command, args []string) error {
		ctx, err := client.GetClientTxContext(cmd)
		if err != nil {
			return err
		}
		msg, err := build(ctx, cmd, args)
		if err != nil {
			return err
		}
		return tx.GenerateOrBroadcastTxCLI(ctx, cmd.Flags(), msg)
	}}
	flags.AddTxFlagsToCmd(cmd)
	return cmd
}

// NewTxCmd returns the transaction commands.
func NewTxCmd() *cobra.Command {
	root := &cobra.Command{Use: types.ModuleName, Short: "Native liquid staking transactions", RunE: client.ValidateCmd}

	deposit := txCmd("deposit [amount] [min-shares]", "Delegate native stake and receive xLUNA in the same transaction", cobra.ExactArgs(2),
		func(ctx client.Context, cmd *cobra.Command, args []string) (sdk.Msg, error) {
			amount, err := sdk.ParseCoinNormalized(args[0])
			if err != nil {
				return nil, err
			}
			min, ok := math.NewIntFromString(args[1])
			if !ok || min.IsNegative() {
				return nil, fmt.Errorf("minimum shares must be a non-negative integer in base units")
			}
			recipient, _ := cmd.Flags().GetString(flagRecipient)
			deadline, _ := cmd.Flags().GetInt64(flagDeadline)
			operation, _ := cmd.Flags().GetString(flagOperationID)
			if operation == "" {
				var b [16]byte
				if _, err := rand.Read(b[:]); err != nil {
					return nil, err
				}
				operation = hex.EncodeToString(b[:])
			}
			msg := &types.MsgDeposit{
				Signer: ctx.GetFromAddress().String(), Recipient: recipient, Amount: amount,
				MinShares: min, DeadlineHeight: deadline, OperationId: operation,
			}
			return msg, msg.ValidateBasic()
		})
	deposit.Flags().String(flagRecipient, "", "Address that receives the shares (default: the signer)")
	deposit.Flags().Int64(flagDeadline, 0, "Height at which the deposit expires (default: no deadline)")
	deposit.Flags().String(flagOperationID, "", "Operation ID that makes a retry safe (default: random)")

	donate := txCmd("donate [amount]", "Delegate native stake for every holder and receive nothing", cobra.ExactArgs(1),
		func(ctx client.Context, _ *cobra.Command, args []string) (sdk.Msg, error) {
			amount, err := sdk.ParseCoinNormalized(args[0])
			if err != nil {
				return nil, err
			}
			msg := &types.MsgDonate{Signer: ctx.GetFromAddress().String(), Amount: amount}
			return msg, msg.ValidateBasic()
		})

	redeem := txCmd("redeem [shares]", "Queue xLUNA base units for exit in the open batch", cobra.ExactArgs(1),
		func(ctx client.Context, cmd *cobra.Command, args []string) (sdk.Msg, error) {
			shares, err := positiveInt(args[0], "shares")
			if err != nil {
				return nil, err
			}
			recipient, _ := cmd.Flags().GetString(flagRecipient)
			msg := &types.MsgRedeem{Signer: ctx.GetFromAddress().String(), Recipient: recipient, Shares: shares}
			return msg, msg.ValidateBasic()
		})
	redeem.Flags().String(flagRecipient, "", "Address that owns the redemption record (default: the signer)")

	cancel := txCmd("cancel-redeem [shares]", "Take queued xLUNA back before the batch closes", cobra.ExactArgs(1),
		func(ctx client.Context, _ *cobra.Command, args []string) (sdk.Msg, error) {
			shares, err := positiveInt(args[0], "shares")
			if err != nil {
				return nil, err
			}
			msg := &types.MsgCancelRedeem{Recipient: ctx.GetFromAddress().String(), Shares: shares}
			return msg, msg.ValidateBasic()
		})

	claim := txCmd("claim [batch-id] [recipient...]", "Pay the recipients of a matured batch (default: the signer)", cobra.MinimumNArgs(1),
		func(ctx client.Context, _ *cobra.Command, args []string) (sdk.Msg, error) {
			batch, err := strconv.ParseUint(args[0], 10, 64)
			if err != nil {
				return nil, fmt.Errorf("batch ID must be a positive integer")
			}
			msg := &types.MsgClaim{Signer: ctx.GetFromAddress().String(), BatchId: batch, Recipients: args[1:]}
			return msg, msg.ValidateBasic()
		})

	root.AddCommand(deposit, donate, redeem, cancel, claim)
	return root
}

func queryCmd(use, short string, args cobra.PositionalArgs, run func(ctx client.Context, cmd *cobra.Command, q types.QueryClient, args []string) (proto.Message, error)) *cobra.Command {
	cmd := &cobra.Command{Use: use, Short: short, Args: args, RunE: func(cmd *cobra.Command, args []string) error {
		ctx, err := client.GetClientQueryContext(cmd)
		if err != nil {
			return err
		}
		res, err := run(ctx, cmd, types.NewQueryClient(ctx), args)
		if err != nil {
			return err
		}
		return ctx.PrintProto(res)
	}}
	flags.AddQueryFlagsToCmd(cmd)
	return cmd
}

// NewQueryCmd returns the query commands.
func NewQueryCmd() *cobra.Command {
	root := &cobra.Command{Use: types.ModuleName, Short: "Native liquid staking queries", RunE: client.ValidateCmd}
	batches := queryCmd("batches", "List exit batches", cobra.NoArgs,
		func(_ client.Context, cmd *cobra.Command, q types.QueryClient, _ []string) (proto.Message, error) {
			page, err := client.ReadPageRequest(cmd.Flags())
			if err != nil {
				return nil, err
			}
			return q.Batches(cmd.Context(), &types.QueryBatchesRequest{Pagination: page})
		})
	flags.AddPaginationFlagsToCmd(batches, "batches")
	redemptions := queryCmd("redemptions [recipient]", "List one address's redemption records", cobra.ExactArgs(1),
		func(_ client.Context, cmd *cobra.Command, q types.QueryClient, args []string) (proto.Message, error) {
			page, err := client.ReadPageRequest(cmd.Flags())
			if err != nil {
				return nil, err
			}
			return q.Redemptions(cmd.Context(), &types.QueryRedemptionsRequest{Recipient: args[0], Pagination: page})
		})
	flags.AddPaginationFlagsToCmd(redemptions, "redemptions")
	checkpoints := queryCmd("checkpoints", "List settlement checkpoints", cobra.NoArgs,
		func(_ client.Context, cmd *cobra.Command, q types.QueryClient, _ []string) (proto.Message, error) {
			page, err := client.ReadPageRequest(cmd.Flags())
			if err != nil {
				return nil, err
			}
			return q.Checkpoints(cmd.Context(), &types.QueryCheckpointsRequest{Pagination: page})
		})
	flags.AddPaginationFlagsToCmd(checkpoints, "checkpoints")
	arrivals := queryCmd("arrivals [validator]", "List the stake the module added to a validator, as running totals by height", cobra.ExactArgs(1),
		func(_ client.Context, cmd *cobra.Command, q types.QueryClient, args []string) (proto.Message, error) {
			page, err := client.ReadPageRequest(cmd.Flags())
			if err != nil {
				return nil, err
			}
			return q.Arrivals(cmd.Context(), &types.QueryArrivalsRequest{Validator: args[0], Pagination: page})
		})
	flags.AddPaginationFlagsToCmd(arrivals, "arrivals")
	root.AddCommand(
		queryCmd("params", "Show the governed limits", cobra.NoArgs,
			func(_ client.Context, cmd *cobra.Command, q types.QueryClient, _ []string) (proto.Message, error) {
				return q.Params(cmd.Context(), &types.QueryParamsRequest{})
			}),
		queryCmd("pool", "Show backing, supply, rate, accounts and pause state", cobra.NoArgs,
			func(_ client.Context, cmd *cobra.Command, q types.QueryClient, _ []string) (proto.Message, error) {
				return q.Pool(cmd.Context(), &types.QueryPoolRequest{})
			}),
		queryCmd("exchange-rate", "Show the live LUNA per xLUNA rate", cobra.NoArgs,
			func(_ client.Context, cmd *cobra.Command, q types.QueryClient, _ []string) (proto.Message, error) {
				return q.ExchangeRate(cmd.Context(), &types.QueryExchangeRateRequest{})
			}),
		queryCmd("committed-exchange-rate", "Show the last successful end-block xLUNA rate and its height", cobra.NoArgs,
			func(_ client.Context, cmd *cobra.Command, q types.QueryClient, _ []string) (proto.Message, error) {
				return q.CommittedExchangeRate(cmd.Context(), &types.QueryCommittedExchangeRateRequest{})
			}),
		queryCmd("epoch", "Show the epoch schedule and the last boundary report", cobra.NoArgs,
			func(_ client.Context, cmd *cobra.Command, q types.QueryClient, _ []string) (proto.Message, error) {
				return q.Epoch(cmd.Context(), &types.QueryEpochRequest{})
			}),
		queryCmd("policy", "Show the active and scheduled policy revisions", cobra.NoArgs,
			func(_ client.Context, cmd *cobra.Command, q types.QueryClient, _ []string) (proto.Message, error) {
				return q.Policy(cmd.Context(), &types.QueryPolicyRequest{})
			}),
		queryCmd("targets", "Show each validator's delegation against its target", cobra.NoArgs,
			func(_ client.Context, cmd *cobra.Command, q types.QueryClient, _ []string) (proto.Message, error) {
				return q.Targets(cmd.Context(), &types.QueryTargetsRequest{})
			}),
		queryCmd("batch [id]", "Show one exit batch with its unbonding entries and receipts", cobra.ExactArgs(1),
			func(_ client.Context, cmd *cobra.Command, q types.QueryClient, args []string) (proto.Message, error) {
				id, err := strconv.ParseUint(args[0], 10, 64)
				if err != nil {
					return nil, fmt.Errorf("batch ID must be a positive integer")
				}
				return q.Batch(cmd.Context(), &types.QueryBatchRequest{Id: id})
			}),
		batches, redemptions, checkpoints, arrivals,
		queryCmd("allocation", "Show the closed batch still being divided over its redemption records, if any", cobra.NoArgs,
			func(_ client.Context, cmd *cobra.Command, q types.QueryClient, _ []string) (proto.Message, error) {
				return q.Allocation(cmd.Context(), &types.QueryAllocationRequest{})
			}),
		queryCmd("movement", "Show the redelegation plan, the epoch's flows, departed stake and the reserve", cobra.NoArgs,
			func(_ client.Context, cmd *cobra.Command, q types.QueryClient, _ []string) (proto.Message, error) {
				return q.Movement(cmd.Context(), &types.QueryMovementRequest{})
			}),
	)
	return root
}
