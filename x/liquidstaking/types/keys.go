// Package types holds the liquid staking module's state, messages and limits.
package types

import "cosmossdk.io/collections"

const (
	// ModuleName is the store and module name. The delegator module account
	// carries the same name, so the prototype's delegations stay where they are.
	ModuleName = "liquidstaking"
	StoreKey   = ModuleName

	// DelegatorAccount owns the delegations and holds escrowed and locked
	// receipt shares. Its bond-denom balance is expected to be zero.
	DelegatorAccount = ModuleName
	// RewardsAccount is the reward withdraw address. It must stay able to
	// receive coins, because distribution refuses a blocked recipient.
	RewardsAccount = "liquidstaking_rewards"
	// ClaimsAccount holds matured exit proceeds until they are claimed.
	ClaimsAccount = "liquidstaking_claims"

	// ReceiptDenom is the bank denom of the receipt share.
	ReceiptDenom = "uxluna"

	// OperationPrunePage bounds the operation records one block removes.
	OperationPrunePage = 128
	// MaxOperationIDLength bounds the operation ID of a deposit.
	MaxOperationIDLength = 64
	// BasisPoints is the denominator of every bps parameter.
	BasisPoints = 10_000
)

var (
	ParamsKey          = collections.NewPrefix(1)
	EpochKey           = collections.NewPrefix(2)
	SettlementKey      = collections.NewPrefix(3)
	PauseKey           = collections.NewPrefix(4)
	OpenBatchKey       = collections.NewPrefix(5)
	RevisionsKey       = collections.NewPrefix(6)
	BatchesKey         = collections.NewPrefix(7)
	RecordsKey         = collections.NewPrefix(8)
	RecipientsKey      = collections.NewPrefix(9)
	EntriesKey         = collections.NewPrefix(10)
	EntryQueueKey      = collections.NewPrefix(11)
	ReceiptsKey        = collections.NewPrefix(12)
	CheckpointsKey     = collections.NewPrefix(13)
	ReportsKey         = collections.NewPrefix(14)
	OperationsKey      = collections.NewPrefix(15)
	BatchEntriesKey    = collections.NewPrefix(16)
	PositionsKey       = collections.NewPrefix(17)
	AccountingKey      = collections.NewPrefix(18)
	SlashedKey         = collections.NewPrefix(19)
	MovementKey        = collections.NewPrefix(20)
	FlowsKey           = collections.NewPrefix(21)
	DepartedKey        = collections.NewPrefix(22)
	ChargedKey         = collections.NewPrefix(23)
	LocksKey           = collections.NewPrefix(24)
	ArrivalsKey        = collections.NewPrefix(25)
	ArrivalBasesKey    = collections.NewPrefix(26)
	AllocationKey      = collections.NewPrefix(27)
	OperationExpiryKey = collections.NewPrefix(28)
)

// Triggers recorded on a settlement checkpoint.
const (
	TriggerBootstrap = "bootstrap"
	TriggerBoundary  = "boundary"
	TriggerDeposit   = "deposit"
)

// Boundary step names recorded in a boundary report.
const (
	StepSettle   = "settle"
	StepRetarget = "retarget"
	StepClose    = "close"
	// StepInvariants names the block-level invariant check in its diagnostics.
	StepInvariants = "invariants"
	// StepPlan plans the epoch's redelegations. StepMove executes one page.
	StepPlan = "plan"
	StepMove = "move"
	// StepAllocate divides a closed batch over one page of its records.
	StepAllocate = "allocate"
)
