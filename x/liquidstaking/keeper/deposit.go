package keeper

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"math/big"

	"cosmossdk.io/collections"
	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/terra-money/core/v2/x/liquidstaking/types"
)

// operationVersion is part of the hashed request, so a later change to the
// deposit terms cannot be mistaken for a retry of an old operation.
const operationVersion = 1

// requestHash is the canonical form of a deposit that an operation ID is
// bound to.
func requestHash(signer, recipient sdk.AccAddress, amount sdk.Coin, minShares math.Int, deadline int64) []byte {
	h := sha256.New()
	field := func(b []byte) {
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(b)))
		h.Write(n[:])
		h.Write(b)
	}
	field([]byte{operationVersion})
	field(signer)
	field(recipient)
	field([]byte(amount.Denom))
	field(amount.Amount.BigInt().Bytes())
	field(minShares.BigInt().Bytes())
	var d [8]byte
	binary.BigEndian.PutUint64(d[:], uint64(deadline))
	field(d[:])
	return h.Sum(nil)
}

// epochMintAllowance is the larger of the governed fraction of the supply at
// the last boundary and the absolute floor.
func epochMintAllowance(params types.Params, epoch types.EpochState) math.Int {
	byShare := mulDivFloor(epoch.SupplyAtBoundary, math.NewIntFromUint64(uint64(params.MaxEpochMintBps)), math.NewInt(types.BasisPoints))
	return math.MaxInt(byShare, params.MaxEpochMintFloor)
}

// Deposit delegates the amount and mints receipt shares to the recipient in
// the caller's transaction. Either every effect commits or none does. A
// retry under the same operation ID and terms returns the stored result.
//
// Other modules call it under their own authority; the signer is whoever
// they resolved from the transaction.
func (k *Keeper) Deposit(
	ctx sdk.Context, signer, recipient sdk.AccAddress, amount sdk.Coin, minShares math.Int, deadline int64, operationID string,
) (minted, locked math.Int, err error) {
	zero := math.ZeroInt()
	if operationID == "" || len(operationID) > types.MaxOperationIDLength {
		return zero, zero, types.ErrOperationConflict.Wrap("operation ID is required")
	}
	if amount.Amount.IsNil() || !amount.IsValid() || !amount.IsPositive() || minShares.IsNil() || minShares.IsNegative() {
		return zero, zero, types.ErrInvalidAmount.Wrap("deposit must be positive and minimum shares not negative")
	}
	hash := requestHash(signer, recipient, amount, minShares, deadline)
	opKey := collections.Join([]byte(signer), operationID)
	// A missing record does not prove the request is new: pruneOperationsPage
	// removes a record once its deadline is operation_retention_blocks in the
	// past. The deadline check below then refuses the repeat, which is why
	// that cutoff must never run ahead of the deadline.
	if prior, err := k.Operations.Get(ctx, opKey); err == nil {
		if !bytes.Equal(prior.RequestHash, hash) {
			return zero, zero, types.ErrOperationConflict
		}
		return prior.MintedShares, prior.LockedShares, nil
	} else if !errors.Is(err, collections.ErrNotFound) {
		return zero, zero, err
	}

	// Governance's switch stops new deposits. A repeated request for a
	// deposit that was already made is answered above.
	if params, err := k.Params.Get(ctx); err != nil {
		return zero, zero, err
	} else if params.DepositsDisabled {
		return zero, zero, types.ErrDepositsDisabled
	}
	cache, commit := ctx.CacheContext()
	minted, locked, err = k.deposit(cache, signer, recipient, amount, minShares, deadline, nil)
	if err != nil {
		return zero, zero, err
	}
	record := types.OperationRecord{
		Signer: signer.String(), OperationId: operationID, RequestHash: hash,
		MintedShares: minted, LockedShares: locked, Height: ctx.BlockHeight(), DeadlineHeight: deadline,
	}
	if err := k.setOperation(cache, signer, record); err != nil {
		return zero, zero, err
	}
	cache.EventManager().EmitEvent(sdk.NewEvent("liquidstaking_deposit",
		sdk.NewAttribute("signer", signer.String()),
		sdk.NewAttribute("recipient", recipient.String()),
		sdk.NewAttribute("amount", amount.String()),
		sdk.NewAttribute("minted_shares", minted.String()),
		sdk.NewAttribute("locked_shares", locked.String()),
		sdk.NewAttribute("operation_id", operationID),
	))
	commit()
	return minted, locked, nil
}

func (k *Keeper) deposit(
	ctx sdk.Context, signer, recipient sdk.AccAddress, amount sdk.Coin, minShares math.Int, deadline int64, quote *depositQuote,
) (minted, locked math.Int, err error) {
	zero := math.ZeroInt()
	fail := func(err error) (math.Int, math.Int, error) { return zero, zero, err }

	if err := k.preflight(ctx); err != nil {
		return fail(err)
	}
	// A deadline expires at equality.
	if deadline != 0 && ctx.BlockHeight() >= deadline {
		return fail(types.ErrDeadlinePassed)
	}
	denom, err := k.staking.BondDenom(ctx)
	if err != nil {
		return fail(err)
	}
	if amount.Denom != denom || denom == types.ReceiptDenom {
		return fail(types.ErrInvalidAmount.Wrapf("deposit must be in %s", denom))
	}
	params, err := k.Params.Get(ctx)
	if err != nil {
		return fail(err)
	}
	if err := k.ensureWithdrawAddress(ctx); err != nil {
		return fail(err)
	}

	supply := k.Supply(ctx).Amount
	before, err := k.readBacking(ctx)
	if err != nil {
		return fail(err)
	}
	bootstrap := supply.IsZero()
	switch {
	case bootstrap && before.exact.Sign() != 0:
		return fail(types.ErrNeedsReconcile.Wrap("backing exists with zero supply"))
	case bootstrap && amount.Amount.LT(params.MinInitialDeposit):
		return fail(types.ErrInitialDeposit.Wrapf("minimum is %s", params.MinInitialDeposit))
	case !bootstrap && before.exact.Sign() == 0:
		// Positive supply with zero backing never restarts at 1:1.
		return fail(types.ErrNeedsReconcile.Wrap("supply exists with zero backing"))
	}
	if !bootstrap {
		// New shares take part in every reward that enters the price after
		// they are minted, so the rewards the present holders have earned
		// go in first: each deposit withdraws and compounds them before it
		// prices, whenever the last settlement was. Pricing without them,
		// even for a short interval, would hand part of them to the
		// depositor.
		if _, err := k.settle(ctx, types.TriggerDeposit); err != nil {
			return fail(err)
		}
		if before, err = k.readBacking(ctx); err != nil {
			return fail(err)
		}
		// What the settlement could not delegate stays in the rewards
		// account and still belongs to the present holders. No validator
		// has room for it, so none has room for this deposit either.
		if k.bank.GetBalance(ctx, k.rewards, denom).Amount.IsPositive() {
			return fail(types.ErrHeadroom.Wrap("earlier rewards are waiting for room at a validator"))
		}
	}

	if err := k.checkPoolCap(ctx, before.floor, amount.Amount, params.MaxPoolShareBps); err != nil {
		return fail(err)
	}

	epoch, err := k.Epoch.Get(ctx)
	if err != nil {
		return fail(err)
	}
	routing, err := k.readPlan(ctx, epoch, before)
	if err != nil {
		return fail(err)
	}
	budget := before.floor.Add(amount.Amount)
	slots, _ := routing.slots(budget, before)
	plan, err := planDeposit(amount.Amount, slots, params.MaxDepositTargets, routing.limits.headroom(budget, true))
	if err != nil {
		return fail(err)
	}

	cashBefore := k.bank.GetBalance(ctx, k.delegator, denom).Amount
	if err := k.bank.SendCoinsFromAccountToModule(ctx, signer, types.DelegatorAccount, sdk.NewCoins(amount)); err != nil {
		return fail(err)
	}
	if err := k.delegate(ctx, plan); err != nil {
		return fail(err)
	}
	after, err := k.readBacking(ctx)
	if err != nil {
		return fail(err)
	}
	// Mint against the backing the delegation actually added, so the share
	// conversion in x/staking can never be paid for by existing holders.
	added := new(big.Rat).Sub(after.exact, before.exact)
	if added.Sign() <= 0 {
		return fail(types.ErrPostcondition.Wrap("the delegation added no backing"))
	}
	// The module never holds deposited principal as cash.
	if cash := k.bank.GetBalance(ctx, k.delegator, denom).Amount; !cash.Equal(cashBefore) {
		return fail(types.ErrPostcondition.Wrapf("delegator account balance moved from %s to %s", cashBefore, cash))
	}

	shares := amount.Amount
	locked = zero
	if bootstrap {
		locked = params.MinLockedShares
	} else {
		shares = sharesForBacking(added, supply, before.exact)
	}
	if !shares.IsPositive() {
		return fail(types.ErrZeroShares)
	}
	minted = shares.Sub(locked)
	if !minted.IsPositive() || minted.LT(minShares) {
		return fail(types.ErrBelowMinShares.Wrapf("recipient would receive %s", minted))
	}
	if quote != nil {
		*quote = depositQuote{requested: shares, before: before.exact, supply: supply, after: after}
	}
	if allowance := epochMintAllowance(params, epoch); epoch.Minted.Add(shares).GT(allowance) {
		return fail(types.ErrMintLimit.Wrapf("%s of %s already minted this epoch", epoch.Minted, allowance))
	}

	if err := k.faultAt("deposit:mint"); err != nil {
		return fail(err)
	}
	if err := k.bank.MintCoins(ctx, types.DelegatorAccount, sdk.NewCoins(sdk.NewCoin(types.ReceiptDenom, shares))); err != nil {
		return fail(err)
	}
	if err := k.adjust(ctx, func(a *types.Accounting) {
		a.Supply, a.LockedShares = a.Supply.Add(shares), a.LockedShares.Add(locked)
	}); err != nil {
		return fail(err)
	}
	// The locked shares of a first deposit stay in the delegator account.
	if err := k.bank.SendCoinsFromModuleToAccount(ctx, types.DelegatorAccount, recipient, sdk.NewCoins(sdk.NewCoin(types.ReceiptDenom, minted))); err != nil {
		return fail(err)
	}
	epoch.Minted = epoch.Minted.Add(shares)
	if err := k.Epoch.Set(ctx, epoch); err != nil {
		return fail(err)
	}
	if bootstrap {
		// The bootstrap is the first checkpoint. A balance already sitting in
		// the rewards account compounds at the next settlement.
		cp := types.Checkpoint{
			Trigger: types.TriggerBootstrap, Delegated: toValidatorAmounts(plan),
			BackingBefore: zero, SupplyBefore: zero, BackingAfter: after.floor, SupplyAfter: shares,
		}
		if _, err := k.recordCheckpoint(ctx, cp); err != nil {
			return fail(err)
		}
	}
	return minted, locked, nil
}

// Donate delegates the amount and mints nothing, so every holder gains. It
// is refused while supply is zero, because it would create backing without
// supply.
func (k *Keeper) Donate(ctx sdk.Context, signer sdk.AccAddress, amount sdk.Coin) error {
	cache, commit := ctx.CacheContext()
	if err := k.donate(cache, signer, amount); err != nil {
		return err
	}
	cache.EventManager().EmitEvent(sdk.NewEvent("liquidstaking_donate",
		sdk.NewAttribute("signer", signer.String()), sdk.NewAttribute("amount", amount.String())))
	commit()
	return nil
}

func (k *Keeper) donate(ctx sdk.Context, signer sdk.AccAddress, amount sdk.Coin) error {
	if err := k.preflight(ctx); err != nil {
		return err
	}
	denom, err := k.staking.BondDenom(ctx)
	if err != nil {
		return err
	}
	if amount.Amount.IsNil() || !amount.IsValid() || !amount.IsPositive() || amount.Denom != denom {
		return types.ErrInvalidAmount.Wrapf("donation must be a positive amount of %s", denom)
	}
	if !k.Supply(ctx).Amount.IsPositive() {
		return types.ErrZeroSupply
	}
	if err := k.ensureWithdrawAddress(ctx); err != nil {
		return err
	}
	params, err := k.Params.Get(ctx)
	if err != nil {
		return err
	}
	epoch, err := k.Epoch.Get(ctx)
	if err != nil {
		return err
	}
	before, err := k.readBacking(ctx)
	if err != nil {
		return err
	}
	// A donation is a delegation too, so the pool cap binds it as it binds
	// a deposit.
	if err := k.checkPoolCap(ctx, before.floor, amount.Amount, params.MaxPoolShareBps); err != nil {
		return err
	}
	routing, err := k.readPlan(ctx, epoch, before)
	if err != nil {
		return err
	}
	budget := before.floor.Add(amount.Amount)
	slots, _ := routing.slots(budget, before)
	plan, err := planDeposit(amount.Amount, slots, params.MaxDepositTargets, routing.limits.headroom(budget, true))
	if err != nil {
		return err
	}
	cashBefore := k.bank.GetBalance(ctx, k.delegator, denom).Amount
	if err := k.bank.SendCoinsFromAccountToModule(ctx, signer, types.DelegatorAccount, sdk.NewCoins(amount)); err != nil {
		return err
	}
	if err := k.delegate(ctx, plan); err != nil {
		return err
	}
	after, err := k.readBacking(ctx)
	if err != nil {
		return err
	}
	if after.exact.Cmp(before.exact) <= 0 {
		return types.ErrPostcondition.Wrap("the donation added no backing")
	}
	if cash := k.bank.GetBalance(ctx, k.delegator, denom).Amount; !cash.Equal(cashBefore) {
		return types.ErrPostcondition.Wrapf("delegator account balance moved from %s to %s", cashBefore, cash)
	}
	return nil
}

// checkPoolCap refuses an addition to the pool that would take the module's
// delegations over maxPoolShareBps of the bonded stake. The share is
// measured after the addition, which raises both the pool and the bonded
// total.
func (k *Keeper) checkPoolCap(ctx sdk.Context, pool, add math.Int, maxPoolShareBps uint32) error {
	bonded, err := k.staking.TotalValidatorPower(ctx)
	if err != nil {
		return err
	}
	if pool.Add(add).MulRaw(types.BasisPoints).GT(bonded.Add(add).MulRaw(int64(maxPoolShareBps))) {
		return types.ErrPoolCap.Wrapf("pool would exceed %d bps of bonded stake", maxPoolShareBps)
	}
	return nil
}

// setOperation stores a deposit's operation record. A record with a
// deadline is listed under it for removal.
func (k *Keeper) setOperation(ctx context.Context, signer sdk.AccAddress, record types.OperationRecord) error {
	if err := k.Operations.Set(ctx, collections.Join([]byte(signer), record.OperationId), record); err != nil {
		return err
	}
	if record.DeadlineHeight <= 0 {
		return nil
	}
	return k.OperationExpiry.Set(ctx, collections.Join3(record.DeadlineHeight, []byte(signer), record.OperationId))
}

// pruneOperations removes the operation records whose deadline passed more
// than the retention ago, the oldest deadline first and at most a page a
// block. The shared replay contract keeps a consumed operation ID for as
// long as its request could run again. A request with a deadline cannot
// run once the deadline has passed, so its record is not needed after
// that; the retention keeps it somewhat longer, so that a late retry still
// gets the stored result and not a refusal. A request without a deadline
// could run again at any time, and its record is kept. It commits nothing
// if it fails.
func (k *Keeper) pruneOperations(ctx sdk.Context) {
	cache, commit := ctx.CacheContext()
	if err := k.pruneOperationsPage(cache, types.OperationPrunePage); err != nil {
		k.Logger(ctx).Error("operation records were not pruned", "error", err)
		return
	}
	commit()
}

func (k *Keeper) pruneOperationsPage(ctx sdk.Context, page int) error {
	params, err := k.Params.Get(ctx)
	if err != nil {
		return err
	}
	if params.OperationRetentionBlocks == 0 || params.OperationRetentionBlocks > uint64(ctx.BlockHeight()) {
		return nil
	}
	// A deadline expires at equality: at this height and above, a deposit
	// with a deadline of cutoff or less has been refused for the whole
	// retention.
	cutoff := ctx.BlockHeight() - int64(params.OperationRetentionBlocks)
	var expired []collections.Triple[int64, []byte, string]
	if err := k.OperationExpiry.Walk(ctx, nil, func(key collections.Triple[int64, []byte, string]) (bool, error) {
		if key.K1() > cutoff || len(expired) >= page {
			return true, nil
		}
		expired = append(expired, key)
		return false, nil
	}); err != nil {
		return err
	}
	for _, key := range expired {
		if err := k.OperationExpiry.Remove(ctx, key); err != nil {
			return err
		}
		opKey := collections.Join(key.K2(), key.K3())
		// The ID may have been used again, for a request with another
		// deadline, after an earlier record under it was removed.
		record, err := k.Operations.Get(ctx, opKey)
		if errors.Is(err, collections.ErrNotFound) || (err == nil && record.DeadlineHeight != key.K1()) {
			continue
		}
		if err != nil {
			return err
		}
		if err := k.Operations.Remove(ctx, opKey); err != nil {
			return err
		}
	}
	return nil
}
