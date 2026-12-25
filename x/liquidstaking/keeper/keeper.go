// Package keeper implements native liquid staking: synchronous deposits,
// settlement of rewards into the price, epoch exit batches, per-entry
// completion and claims.
package keeper

import (
	"context"
	"errors"

	"cosmossdk.io/collections"
	corestore "cosmossdk.io/core/store"
	"cosmossdk.io/log/v2"
	"github.com/cosmos/cosmos-sdk/codec"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/terra-money/core/v2/x/liquidstaking/types"
)

// Keeper owns the module state. Backing lives in x/staking and supply in
// x/bank; this store holds the schedule, the exit ledger and the records
// that let every step be reconstructed.
type Keeper struct {
	authority string
	account   types.AccountKeeper
	bank      types.BankKeeper
	staking   types.StakingKeeper
	distr     types.DistrKeeper
	slashing  types.SlashingKeeper

	delegator sdk.AccAddress
	rewards   sdk.AccAddress
	claims    sdk.AccAddress

	Schema     collections.Schema
	Params     collections.Item[types.Params]
	Epoch      collections.Item[types.EpochState]
	Settlement collections.Item[types.SettlementState]
	Pause      collections.Item[types.PauseState]
	// Positions, Accounting and Slashed are the module's own records, which
	// the invariant check compares with the bank and staking state.
	Positions  collections.Map[string, types.Position]
	Accounting collections.Item[types.Accounting]
	Slashed    collections.KeySet[string]
	// Movement is the epoch's redelegation plan. Flows count the stake added
	// to and redelegated from each validator this epoch. Departed entries
	// keep moved stake liable at its source, Charged marks slashes already
	// billed to them, and Locks hold moved stake inside the cooldown.
	Movement collections.Item[types.MovementState]
	Flows    collections.Map[string, types.ValidatorFlow]
	Departed collections.Map[collections.Pair[string, collections.Pair[int64, uint64]], types.DepartedEntry]
	Charged  collections.Map[collections.Pair[string, collections.Pair[int64, int64]], types.ChargedInfraction]
	Locks    collections.Map[collections.Pair[string, int64], types.StakeLock]
	// Arrivals record, by validator and height, the running total of stake
	// the module added there. ArrivalBases hold each validator's total at
	// the last entry removed and the height before which arrivals no longer
	// count.
	Arrivals     collections.Map[collections.Pair[string, int64], types.ArrivalEntry]
	ArrivalBases collections.Map[string, types.ArrivalBase]
	OpenBatchID  collections.Item[uint64]
	// Allocation is the unfinished division of a closed batch over its
	// records. It is absent when there is none.
	Allocation collections.Item[types.Allocation]
	Revisions  collections.Map[uint64, types.PolicyRevision]
	Batches    collections.Map[uint64, types.Batch]
	// Records are keyed by batch and raw recipient bytes, so iterating one
	// batch visits recipients in canonical address order.
	Records    collections.Map[collections.Pair[uint64, []byte], types.RedemptionRecord]
	Recipients collections.KeySet[collections.Pair[[]byte, uint64]]
	Entries    collections.Map[uint64, types.UnbondingEntry]
	// EntryQueue orders pending entries by completion time in Unix nanoseconds.
	EntryQueue   collections.KeySet[collections.Pair[int64, uint64]]
	BatchEntries collections.KeySet[collections.Pair[uint64, uint64]]
	Receipts     collections.Map[uint64, types.CompletionReceipt]
	Checkpoints  collections.Map[uint64, types.Checkpoint]
	Reports      collections.Map[uint64, types.BoundaryReport]
	Operations   collections.Map[collections.Pair[[]byte, string], types.OperationRecord]
	// OperationExpiry lists the operation records of deposits that named
	// a deadline, by that deadline, so that those whose time has come are
	// found without a scan.
	OperationExpiry collections.KeySet[collections.Triple[int64, []byte, string]]

	// The end-block quote is derived and rebuilt after genesis import.
	committedRate collections.Item[types.QueryCommittedExchangeRateResponse]

	// fault lets tests fail a named point. It is nil in a running node.
	fault func(point string) error
}

// NewKeeper wires the keeper. It panics when a module account is missing
// from the application's account permissions.
func NewKeeper(
	cdc codec.BinaryCodec, storeService corestore.KVStoreService,
	account types.AccountKeeper, bank types.BankKeeper, staking types.StakingKeeper, distr types.DistrKeeper,
	slashing types.SlashingKeeper, authority string,
) *Keeper {
	k := &Keeper{authority: authority, account: account, bank: bank, staking: staking, distr: distr, slashing: slashing}
	for name, dst := range map[string]*sdk.AccAddress{
		types.DelegatorAccount: &k.delegator, types.RewardsAccount: &k.rewards, types.ClaimsAccount: &k.claims,
	} {
		addr := account.GetModuleAddress(name)
		if addr == nil {
			panic("liquidstaking: module account " + name + " has no permissions entry")
		}
		*dst = addr
	}
	sb := collections.NewSchemaBuilder(storeService)
	k.Params = collections.NewItem(sb, types.ParamsKey, "params", codec.CollValue[types.Params](cdc))
	k.Epoch = collections.NewItem(sb, types.EpochKey, "epoch", codec.CollValue[types.EpochState](cdc))
	k.Settlement = collections.NewItem(sb, types.SettlementKey, "settlement", codec.CollValue[types.SettlementState](cdc))
	k.Pause = collections.NewItem(sb, types.PauseKey, "pause", codec.CollValue[types.PauseState](cdc))
	k.OpenBatchID = collections.NewItem(sb, types.OpenBatchKey, "open_batch_id", collections.Uint64Value)
	k.Revisions = collections.NewMap(sb, types.RevisionsKey, "revisions", collections.Uint64Key, codec.CollValue[types.PolicyRevision](cdc))
	k.Batches = collections.NewMap(sb, types.BatchesKey, "batches", collections.Uint64Key, codec.CollValue[types.Batch](cdc))
	k.Records = collections.NewMap(sb, types.RecordsKey, "records", collections.PairKeyCodec(collections.Uint64Key, collections.BytesKey), codec.CollValue[types.RedemptionRecord](cdc))
	k.Recipients = collections.NewKeySet(sb, types.RecipientsKey, "recipients", collections.PairKeyCodec(collections.BytesKey, collections.Uint64Key))
	k.Entries = collections.NewMap(sb, types.EntriesKey, "entries", collections.Uint64Key, codec.CollValue[types.UnbondingEntry](cdc))
	k.EntryQueue = collections.NewKeySet(sb, types.EntryQueueKey, "entry_queue", collections.PairKeyCodec(collections.Int64Key, collections.Uint64Key))
	k.BatchEntries = collections.NewKeySet(sb, types.BatchEntriesKey, "batch_entries", collections.PairKeyCodec(collections.Uint64Key, collections.Uint64Key))
	k.Receipts = collections.NewMap(sb, types.ReceiptsKey, "receipts", collections.Uint64Key, codec.CollValue[types.CompletionReceipt](cdc))
	k.Checkpoints = collections.NewMap(sb, types.CheckpointsKey, "checkpoints", collections.Uint64Key, codec.CollValue[types.Checkpoint](cdc))
	k.Reports = collections.NewMap(sb, types.ReportsKey, "reports", collections.Uint64Key, codec.CollValue[types.BoundaryReport](cdc))
	k.Operations = collections.NewMap(sb, types.OperationsKey, "operations", collections.PairKeyCodec(collections.BytesKey, collections.StringKey), codec.CollValue[types.OperationRecord](cdc))
	k.OperationExpiry = collections.NewKeySet(sb, types.OperationExpiryKey, "operation_expiry",
		collections.TripleKeyCodec(collections.Int64Key, collections.BytesKey, collections.StringKey))
	k.Positions = collections.NewMap(sb, types.PositionsKey, "positions", collections.StringKey, codec.CollValue[types.Position](cdc))
	k.Accounting = collections.NewItem(sb, types.AccountingKey, "accounting", codec.CollValue[types.Accounting](cdc))
	k.Slashed = collections.NewKeySet(sb, types.SlashedKey, "slashed", collections.StringKey)
	k.Movement = collections.NewItem(sb, types.MovementKey, "movement", codec.CollValue[types.MovementState](cdc))
	k.Flows = collections.NewMap(sb, types.FlowsKey, "flows", collections.StringKey, codec.CollValue[types.ValidatorFlow](cdc))
	k.Departed = collections.NewMap(sb, types.DepartedKey, "departed",
		collections.PairKeyCodec(collections.StringKey, collections.PairKeyCodec(collections.Int64Key, collections.Uint64Key)), codec.CollValue[types.DepartedEntry](cdc))
	k.Charged = collections.NewMap(sb, types.ChargedKey, "charged",
		collections.PairKeyCodec(collections.StringKey, collections.PairKeyCodec(collections.Int64Key, collections.Int64Key)), codec.CollValue[types.ChargedInfraction](cdc))
	k.Locks = collections.NewMap(sb, types.LocksKey, "locks", collections.PairKeyCodec(collections.StringKey, collections.Int64Key), codec.CollValue[types.StakeLock](cdc))
	k.Arrivals = collections.NewMap(sb, types.ArrivalsKey, "arrivals", collections.PairKeyCodec(collections.StringKey, collections.Int64Key), codec.CollValue[types.ArrivalEntry](cdc))
	k.ArrivalBases = collections.NewMap(sb, types.ArrivalBasesKey, "arrival_bases", collections.StringKey, codec.CollValue[types.ArrivalBase](cdc))
	k.Allocation = collections.NewItem(sb, types.AllocationKey, "allocation", codec.CollValue[types.Allocation](cdc))
	k.committedRate = collections.NewItem(sb, types.CommittedRateKey, "committed_rate", codec.CollValue[types.QueryCommittedExchangeRateResponse](cdc))
	schema, err := sb.Build()
	if err != nil {
		panic(err)
	}
	k.Schema = schema
	return k
}

// Authority is the only address that may schedule a policy revision or
// change the parameters.
func (k *Keeper) Authority() string { return k.authority }

// DelegatorAddress, RewardsAddress and ClaimsAddress are the three accounts.
func (k *Keeper) DelegatorAddress() sdk.AccAddress { return k.delegator }
func (k *Keeper) RewardsAddress() sdk.AccAddress   { return k.rewards }
func (k *Keeper) ClaimsAddress() sdk.AccAddress    { return k.claims }

func (k *Keeper) Logger(ctx context.Context) log.Logger {
	return sdk.UnwrapSDKContext(ctx).Logger().With("module", "x/"+types.ModuleName)
}

// Supply is the outstanding receipt supply, queued and locked shares included.
func (k *Keeper) Supply(ctx context.Context) sdk.Coin {
	return k.bank.GetSupply(ctx, types.ReceiptDenom)
}

func (k *Keeper) faultAt(point string) error {
	if k.fault == nil {
		return nil
	}
	return k.fault(point)
}

// pauseState returns the stored pause, or the zero state when none is stored.
func (k *Keeper) pauseState(ctx context.Context) (types.PauseState, error) {
	p, err := k.Pause.Get(ctx)
	if errors.Is(err, collections.ErrNotFound) {
		return types.PauseState{}, nil
	}
	return p, err
}

// setPause records the first reason. A later reason does not replace it.
func (k *Keeper) setPause(ctx sdk.Context, reason string) error {
	p, err := k.pauseState(ctx)
	if err != nil {
		return err
	}
	if p.Paused {
		return nil
	}
	ctx.EventManager().EmitEvent(sdk.NewEvent("liquidstaking_pause", sdk.NewAttribute("reason", reason)))
	if len(reason) > maxPauseReason {
		reason = reason[:maxPauseReason]
	}
	return k.Pause.Set(ctx, types.PauseState{Paused: true, Reason: reason, Height: ctx.BlockHeight()})
}

// ensureWithdrawAddress points the delegator account's rewards at the
// rewards account. The store-level setter is used because the message path
// is disabled on chains that turn withdraw addresses off.
func (k *Keeper) ensureWithdrawAddress(ctx context.Context) error {
	current, err := k.distr.GetDelegatorWithdrawAddr(ctx, k.delegator)
	if err != nil {
		return err
	}
	if current.Equals(k.rewards) {
		return nil
	}
	if k.bank.BlockedAddr(k.rewards) {
		return types.ErrWithdrawAddress.Wrap("the rewards account is a blocked recipient; distribution could not pay it")
	}
	return k.distr.SetDelegatorWithdrawAddr(ctx, k.delegator, k.rewards)
}
