package types

import (
	"time"

	errorsmod "cosmossdk.io/errors"
	"cosmossdk.io/math"
)

// DefaultGenesis is an empty module: no supply, no policy and one open batch.
func DefaultGenesis() *GenesisState {
	return &GenesisState{
		Params:      DefaultParams(),
		Epoch:       EpochState{SupplyAtBoundary: math.ZeroInt(), Minted: math.ZeroInt()},
		OpenBatchId: 1,
		Batches:     []Batch{NewOpenBatch(1)},
		Accounting:  ZeroAccounting(),
		Movement:    MovementState{CutoffBonded: math.ZeroInt(), Moved: math.ZeroInt()},
		Allocation:  NoAllocation(),
	}
}

// NoAllocation is the allocation of a module with no batch left to divide.
func NoAllocation() Allocation {
	return Allocation{
		Queued: math.ZeroInt(), Closing: math.ZeroInt(), Principal: math.ZeroInt(), Seen: math.ZeroInt(), Closed: math.ZeroInt(),
	}
}

// ZeroAccounting is the totals of a module that has done nothing.
func ZeroAccounting() Accounting {
	return Accounting{
		Supply: math.ZeroInt(), EscrowedShares: math.ZeroInt(), LockedShares: math.ZeroInt(), UnpaidProceeds: math.ZeroInt(),
		DepartedStake: math.ZeroInt(),
	}
}

// NewOpenBatch returns an empty open batch.
func NewOpenBatch(id uint64) Batch {
	return Batch{
		Id: id, Status: BATCH_STATUS_OPEN,
		Shares: math.ZeroInt(), Principal: math.ZeroInt(), Proceeds: math.ZeroInt(), Paid: math.ZeroInt(),
		BackingAtClose: math.ZeroInt(), SupplyAtClose: math.ZeroInt(), ClosedTime: time.Time{},
	}
}

// Validate checks the internal consistency a genesis file can be checked for
// without the other modules' state.
func (g GenesisState) Validate() error {
	if err := g.Params.Validate(); err != nil {
		return err
	}
	if g.Epoch.SupplyAtBoundary.IsNil() || g.Epoch.Minted.IsNil() || g.Epoch.SupplyAtBoundary.IsNegative() || g.Epoch.Minted.IsNegative() {
		return errorsmod.Wrap(ErrInvalidAmount, "epoch counters must be set and not negative")
	}
	versions := make(map[uint64]bool, len(g.Revisions))
	for _, r := range g.Revisions {
		if err := r.Validate(); err != nil {
			return err
		}
		if versions[r.Version] {
			return errorsmod.Wrapf(ErrInvalidRevision, "revision %d appears twice", r.Version)
		}
		versions[r.Version] = true
	}
	if g.Epoch.ActiveRevision != 0 && !versions[g.Epoch.ActiveRevision] {
		return errorsmod.Wrapf(ErrInvalidRevision, "active revision %d is missing", g.Epoch.ActiveRevision)
	}
	batches := make(map[uint64]Batch, len(g.Batches))
	open := 0
	for _, b := range g.Batches {
		if _, dup := batches[b.Id]; dup || b.Id == 0 {
			return errorsmod.Wrapf(ErrInvalidAmount, "batch %d is zero or appears twice", b.Id)
		}
		if b.Shares.IsNil() || b.Principal.IsNil() || b.Proceeds.IsNil() || b.Paid.IsNil() || b.Shares.IsNegative() || b.Paid.GT(b.Proceeds) {
			return errorsmod.Wrapf(ErrInvalidAmount, "batch %d has invalid amounts", b.Id)
		}
		if b.Status == BATCH_STATUS_OPEN {
			open++
			if b.Id != g.OpenBatchId {
				return errorsmod.Wrapf(ErrInvalidAmount, "batch %d is open but is not the open batch", b.Id)
			}
		}
		batches[b.Id] = b
	}
	if open != 1 {
		return errorsmod.Wrapf(ErrInvalidAmount, "expected exactly one open batch, found %d", open)
	}
	for _, r := range g.Records {
		if _, ok := batches[r.BatchId]; !ok {
			return errorsmod.Wrapf(ErrNoRecord, "record refers to unknown batch %d", r.BatchId)
		}
		if r.Shares.IsNil() || !r.Shares.IsPositive() || r.PrincipalStart.IsNil() || r.PrincipalEnd.IsNil() || r.PrincipalEnd.LT(r.PrincipalStart) || r.PaidAmount.IsNil() {
			return errorsmod.Wrapf(ErrInvalidAmount, "record of %s in batch %d has invalid amounts", r.Recipient, r.BatchId)
		}
	}
	pending := make(map[uint64]uint32)
	for _, e := range g.Entries {
		b, ok := batches[e.BatchId]
		if !ok || b.Status != BATCH_STATUS_UNBONDING {
			return errorsmod.Wrapf(ErrInvalidAmount, "entry %d does not belong to an unbonding batch", e.UnbondingId)
		}
		pending[e.BatchId]++
	}
	for id, b := range batches {
		if b.PendingEntries != pending[id] {
			return errorsmod.Wrapf(ErrInvalidAmount, "batch %d counts %d pending entries but %d are listed", id, b.PendingEntries, pending[id])
		}
	}
	for _, r := range g.Receipts {
		if _, ok := batches[r.BatchId]; !ok {
			return errorsmod.Wrapf(ErrInvalidAmount, "receipt %d refers to unknown batch %d", r.UnbondingId, r.BatchId)
		}
	}
	if a := g.Allocation; a.BatchId != 0 {
		b, ok := batches[a.BatchId]
		switch {
		case !ok || b.Status == BATCH_STATUS_OPEN || a.BatchId+1 != g.OpenBatchId:
			return errorsmod.Wrapf(ErrInvalidAmount, "allocation refers to batch %d, which is not the last closed batch", a.BatchId)
		case a.Queued.IsNil() || a.Closing.IsNil() || a.Principal.IsNil() || a.Seen.IsNil() || a.Closed.IsNil():
			return errorsmod.Wrap(ErrInvalidAmount, "allocation has unset amounts")
		case !a.Closing.IsPositive() || a.Closing.GT(a.Queued) || a.Principal.IsNegative():
			return errorsmod.Wrap(ErrInvalidAmount, "allocation has invalid totals")
		case a.Seen.IsNegative() || a.Seen.GT(a.Queued) || a.Closed.IsNegative() || a.Closed.GT(a.Closing):
			return errorsmod.Wrap(ErrInvalidAmount, "allocation has invalid progress")
		}
	}
	return g.validateMovement()
}

// validateMovement checks the redelegation plan and the records that keep
// moved stake liable. The departed-stake total must equal what the entries
// still hold.
func (g GenesisState) validateMovement() error {
	bad := func(format string, args ...any) error { return errorsmod.Wrapf(ErrInvalidAmount, format, args...) }
	unset := func(amounts ...math.Int) bool {
		for _, a := range amounts {
			if a.IsNil() || a.IsNegative() {
				return true
			}
		}
		return false
	}
	m := g.Movement
	if unset(m.CutoffBonded, m.Moved) || int(m.Cursor) > len(m.Moves) {
		return bad("movement plan has invalid counters")
	}
	for _, move := range m.Moves {
		if unset(move.Amount) || !move.Amount.IsPositive() || move.Source == move.Destination {
			return bad("planned move from %s to %s is invalid", move.Source, move.Destination)
		}
	}
	for _, f := range g.Flows {
		if unset(f.Incoming, f.Outgoing) {
			return bad("flow of %s is invalid", f.Validator)
		}
	}
	type entryKey struct {
		validator string
		height    int64
		sequence  uint64
	}
	entries := make(map[entryKey]bool, len(g.Departed))
	departed := math.ZeroInt()
	for _, e := range g.Departed {
		key := entryKey{e.Validator, e.CreationHeight, e.Sequence}
		if entries[key] || unset(e.InitialBalance, e.RemainingBalance) || e.RemainingBalance.GT(e.InitialBalance) {
			return bad("departed entry at %s height %d is repeated or has invalid balances", e.Validator, e.CreationHeight)
		}
		entries[key] = true
		departed = departed.Add(e.RemainingBalance)
	}
	if recorded := g.Accounting.DepartedStake; !recorded.IsNil() && !recorded.Equal(departed) || recorded.IsNil() && departed.IsPositive() {
		return bad("departed entries hold %s but the accounting records %s", departed, recorded)
	}
	for _, c := range g.Charged {
		if unset(c.Charged, c.Burned, c.Arrived, c.Departed, c.Sheltered, c.Unsheltered, c.UnbondingExempt) || c.Burned.GT(c.Charged) {
			return bad("charged infraction of %s at height %d has invalid amounts", c.Validator, c.InfractionHeight)
		}
	}
	// A validator's arrival entries carry a running total that starts at
	// its base and never falls.
	bases := make(map[string]math.Int, len(g.ArrivalBases))
	for _, b := range g.ArrivalBases {
		badScale := !b.Scale.IsNil() && (!b.Scale.IsPositive() || b.Scale.GT(math.LegacyOneDec()))
		if _, dup := bases[b.Validator]; dup || unset(b.Cumulative) || b.FloorHeight < 0 || badScale {
			return bad("arrival base of %s is repeated or invalid", b.Validator)
		}
		bases[b.Validator] = b.Cumulative
	}
	type arrival struct {
		height     int64
		cumulative math.Int
	}
	last := make(map[string]arrival, len(bases))
	for _, a := range g.Arrivals {
		base, ok := bases[a.Validator]
		if !ok || unset(a.Cumulative) {
			return bad("arrival at %s height %d has no base or an invalid total", a.Validator, a.Height)
		}
		prev, seen := last[a.Validator]
		if !seen {
			prev = arrival{height: -1, cumulative: base}
		}
		if a.Height <= prev.height || a.Cumulative.LT(prev.cumulative) {
			return bad("arrivals at %s are out of order at height %d", a.Validator, a.Height)
		}
		last[a.Validator] = arrival{a.Height, a.Cumulative}
	}
	for _, l := range g.Locks {
		if unset(l.Amount) {
			return bad("lock at %s has an invalid amount", l.Validator)
		}
	}
	return nil
}
