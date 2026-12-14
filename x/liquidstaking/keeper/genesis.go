package keeper

import (
	"cosmossdk.io/math"
	"errors"

	"cosmossdk.io/collections"
	sdk "github.com/cosmos/cosmos-sdk/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	"github.com/cosmos/gogoproto/proto"

	"github.com/terra-money/core/v2/x/liquidstaking/types"
)

// receiptMetadata is the bank metadata wallets show for the receipt.
func receiptMetadata() banktypes.Metadata {
	return banktypes.Metadata{
		Description: "Native liquid staking receipt", Base: types.ReceiptDenom, Display: "xluna",
		Name: "Staked LUNA", Symbol: "xLUNA",
		DenomUnits: []*banktypes.DenomUnit{{Denom: types.ReceiptDenom}, {Denom: "xluna", Exponent: 6}},
	}
}

// ensureMetadata registers the receipt's metadata. A denom that already
// carries different metadata is never rebranded.
func (k *Keeper) ensureMetadata(ctx sdk.Context) error {
	want := receiptMetadata()
	if prev, ok := k.bank.GetDenomMetaData(ctx, types.ReceiptDenom); ok {
		if !proto.Equal(&prev, &want) {
			return errors.New("receipt denom already has different bank metadata")
		}
		return nil
	}
	k.bank.SetDenomMetaData(ctx, want)
	return nil
}

// InitGenesis loads the module state, creates the three accounts, points the
// delegator's rewards at the rewards account and schedules the first
// boundary one epoch from this block when the state does not carry one.
func (k *Keeper) InitGenesis(ctx sdk.Context, g types.GenesisState) error {
	if err := g.Validate(); err != nil {
		return err
	}
	for _, name := range []string{types.DelegatorAccount, types.RewardsAccount, types.ClaimsAccount} {
		k.account.GetModuleAccount(ctx, name) // creates the account when absent
	}
	if err := k.ensureMetadata(ctx); err != nil {
		return err
	}
	if err := k.ensureWithdrawAddress(ctx); err != nil {
		return err
	}
	if err := k.Params.Set(ctx, g.Params); err != nil {
		return err
	}
	epoch := g.Epoch
	if epoch.NextBoundary.IsZero() {
		length, err := k.EpochLength(ctx)
		if err != nil {
			return err
		}
		epoch.NextBoundary = ctx.BlockTime().Add(length)
	}
	if err := k.Epoch.Set(ctx, epoch); err != nil {
		return err
	}
	if g.Settlement.LastCheckpoint != 0 {
		if err := k.Settlement.Set(ctx, g.Settlement); err != nil {
			return err
		}
	}
	if g.Pause.Paused {
		if err := k.Pause.Set(ctx, g.Pause); err != nil {
			return err
		}
	}
	acc := g.Accounting
	for _, total := range []*math.Int{&acc.Supply, &acc.EscrowedShares, &acc.LockedShares, &acc.UnpaidProceeds, &acc.DepartedStake} {
		if total.IsNil() {
			*total = math.ZeroInt()
		}
	}
	if err := k.Accounting.Set(ctx, acc); err != nil {
		return err
	}
	for _, p := range g.Positions {
		if err := k.Positions.Set(ctx, p.Validator, p); err != nil {
			return err
		}
	}
	for _, v := range g.Slashed {
		if err := k.Slashed.Set(ctx, v); err != nil {
			return err
		}
	}
	movement := g.Movement
	if movement.CutoffBonded.IsNil() {
		movement.CutoffBonded = math.ZeroInt()
	}
	if movement.Moved.IsNil() {
		movement.Moved = math.ZeroInt()
	}
	if err := k.Movement.Set(ctx, movement); err != nil {
		return err
	}
	for _, f := range g.Flows {
		if err := k.Flows.Set(ctx, f.Validator, f); err != nil {
			return err
		}
	}
	for _, e := range g.Departed {
		if err := k.Departed.Set(ctx, newDepartedKey(e.Validator, e.CreationHeight, e.Sequence), e); err != nil {
			return err
		}
	}
	for _, c := range g.Charged {
		if err := k.Charged.Set(ctx, collections.Join(c.Validator, collections.Join(c.InfractionHeight, int64(c.Reason))), c); err != nil {
			return err
		}
	}
	for _, l := range g.Locks {
		if err := k.Locks.Set(ctx, collections.Join(l.Validator, l.UnlockTime.UnixNano()), l); err != nil {
			return err
		}
	}
	for _, a := range g.Arrivals {
		if err := k.Arrivals.Set(ctx, collections.Join(a.Validator, a.Height), a); err != nil {
			return err
		}
	}
	for _, b := range g.ArrivalBases {
		if b.Scale.IsNil() {
			b.Scale = math.LegacyOneDec()
		}
		if err := k.ArrivalBases.Set(ctx, b.Validator, b); err != nil {
			return err
		}
	}
	if err := k.OpenBatchID.Set(ctx, g.OpenBatchId); err != nil {
		return err
	}
	if g.Allocation.BatchId != 0 {
		if err := k.Allocation.Set(ctx, g.Allocation); err != nil {
			return err
		}
	}
	for _, r := range g.Revisions {
		if err := k.Revisions.Set(ctx, r.Version, r.Canonical()); err != nil {
			return err
		}
	}
	for _, b := range g.Batches {
		if err := k.Batches.Set(ctx, b.Id, b); err != nil {
			return err
		}
	}
	for _, r := range g.Records {
		recipient, err := sdk.AccAddressFromBech32(r.Recipient)
		if err != nil {
			return err
		}
		if err := k.Records.Set(ctx, collections.Join(r.BatchId, []byte(recipient)), r); err != nil {
			return err
		}
		if err := k.Recipients.Set(ctx, collections.Join([]byte(recipient), r.BatchId)); err != nil {
			return err
		}
	}
	for _, e := range g.Entries {
		if err := k.Entries.Set(ctx, e.UnbondingId, e); err != nil {
			return err
		}
		if err := k.EntryQueue.Set(ctx, collections.Join(e.CompletionTime.UnixNano(), e.UnbondingId)); err != nil {
			return err
		}
		if err := k.BatchEntries.Set(ctx, collections.Join(e.BatchId, e.UnbondingId)); err != nil {
			return err
		}
	}
	for _, r := range g.Receipts {
		if err := k.Receipts.Set(ctx, r.UnbondingId, r); err != nil {
			return err
		}
		if err := k.BatchEntries.Set(ctx, collections.Join(r.BatchId, r.UnbondingId)); err != nil {
			return err
		}
	}
	for _, c := range g.Checkpoints {
		if err := k.Checkpoints.Set(ctx, c.Id, c); err != nil {
			return err
		}
	}
	for _, r := range g.Reports {
		if err := k.Reports.Set(ctx, r.Epoch, r); err != nil {
			return err
		}
	}
	for _, o := range g.Operations {
		signer, err := sdk.AccAddressFromBech32(o.Signer)
		if err != nil {
			return err
		}
		if err := k.setOperation(ctx, signer, o); err != nil {
			return err
		}
	}
	return nil
}

func values[K, V any](ctx sdk.Context, m collections.Map[K, V]) ([]V, error) {
	iter, err := m.Iterate(ctx, nil)
	if err != nil {
		return nil, err
	}
	return iter.Values()
}

// ExportGenesis returns the complete module state. The queue and the two
// indexes are rebuilt on import and are not exported.
func (k *Keeper) ExportGenesis(ctx sdk.Context) (*types.GenesisState, error) {
	var (
		g   types.GenesisState
		err error
	)
	if g.Params, err = k.Params.Get(ctx); err != nil {
		return nil, err
	}
	if g.Epoch, err = k.Epoch.Get(ctx); err != nil {
		return nil, err
	}
	if g.Settlement, _, err = k.settlementState(ctx); err != nil {
		return nil, err
	}
	if g.Pause, err = k.pauseState(ctx); err != nil {
		return nil, err
	}
	if g.Accounting, err = k.accounting(ctx); err != nil {
		return nil, err
	}
	if err := k.Positions.Walk(ctx, nil, func(_ string, p types.Position) (bool, error) {
		g.Positions = append(g.Positions, p)
		return false, nil
	}); err != nil {
		return nil, err
	}
	if err := k.Slashed.Walk(ctx, nil, func(v string) (bool, error) {
		g.Slashed = append(g.Slashed, v)
		return false, nil
	}); err != nil {
		return nil, err
	}
	if g.Movement, err = k.movementState(ctx); err != nil {
		return nil, err
	}
	if g.Flows, g.Departed, g.Locks, g.Charged, err = k.movementRecords(ctx); err != nil {
		return nil, err
	}
	if g.Arrivals, err = values(ctx, k.Arrivals); err != nil {
		return nil, err
	}
	if g.ArrivalBases, err = values(ctx, k.ArrivalBases); err != nil {
		return nil, err
	}
	if g.OpenBatchId, err = k.OpenBatchID.Get(ctx); err != nil {
		return nil, err
	}
	if g.Allocation, _, err = k.pendingAllocation(ctx); err != nil {
		return nil, err
	}
	if g.Revisions, err = values(ctx, k.Revisions); err != nil {
		return nil, err
	}
	if g.Batches, err = values(ctx, k.Batches); err != nil {
		return nil, err
	}
	if g.Records, err = values(ctx, k.Records); err != nil {
		return nil, err
	}
	if g.Entries, err = values(ctx, k.Entries); err != nil {
		return nil, err
	}
	if g.Receipts, err = values(ctx, k.Receipts); err != nil {
		return nil, err
	}
	if g.Checkpoints, err = values(ctx, k.Checkpoints); err != nil {
		return nil, err
	}
	if g.Reports, err = values(ctx, k.Reports); err != nil {
		return nil, err
	}
	if g.Operations, err = values(ctx, k.Operations); err != nil {
		return nil, err
	}
	return &g, nil
}
