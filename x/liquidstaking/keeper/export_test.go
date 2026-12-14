package keeper

import (
	"math/big"

	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

// SetRaw writes one key of the module store, as the prototype did.
func (k *Keeper) SetRaw(ctx sdk.Context, key, value []byte) error {
	return k.store.OpenKVStore(ctx).Set(key, value)
}

// MovementPage and AllocatePage run one page in the caller's context, so a
// test can meter it.
func (k *Keeper) MovementPage(ctx sdk.Context) error {
	params, err := k.Params.Get(ctx)
	if err != nil {
		return err
	}
	return k.movementPage(ctx, params)
}

func (k *Keeper) AllocatePage(ctx sdk.Context, limit uint32) error { return k.allocatePage(ctx, limit) }

// CheckInvariants runs the block-level check in the caller's context.
func (k *Keeper) CheckInvariants(ctx sdk.Context) error { return k.checkInvariants(ctx) }

// SetFault makes a named point fail. Only tests can reach it.
func (k *Keeper) SetFault(f func(point string) error) { k.fault = f }

// Backing returns the rounded-down backing.
func (k *Keeper) Backing(ctx sdk.Context) math.Int {
	b, err := k.readBacking(ctx)
	if err != nil {
		panic(err)
	}
	return b.floor
}

// Delegated returns the module's delegation at one validator.
func (k *Keeper) Delegated(ctx sdk.Context, addr sdk.ValAddress) math.Int {
	b, err := k.readBacking(ctx)
	if err != nil {
		panic(err)
	}
	return b.byValidator(addr)
}

func CloseAmounts(queued, backing, supply, capacity math.Int) (math.Int, math.Int) {
	return closeAmounts(queued, backing, supply, capacity)
}

type ClosedPart struct{ Closed, Carried, Start, End math.Int }

func SplitClose(shares []math.Int, queued, closing, principal math.Int) []ClosedPart {
	parts := splitClose(shares, queued, closing, principal)
	out := make([]ClosedPart, len(parts))
	for i, p := range parts {
		out[i] = ClosedPart{p.closed, p.carried, p.start, p.end}
	}
	return out
}

func SharesForBacking(added *big.Rat, supply math.Int, before *big.Rat) math.Int {
	return sharesForBacking(added, supply, before)
}

// Targets returns target amounts for a weight table, in the order given.
func Targets(total math.Int, addrs []sdk.ValAddress, weights []uint64) []math.Int {
	eligible := make([]weighted, len(addrs))
	for i := range addrs {
		eligible[i] = weighted{addr: addrs[i], weight: weights[i]}
	}
	slots := buildSlots(total, eligible, backing{})
	out := make([]math.Int, len(slots))
	for i, s := range slots {
		out[i] = s.target
	}
	return out
}

// Move redelegates in the caller's context, as a movement page or a slash
// settlement does.
func (k *Keeper) Move(ctx sdk.Context, src, dst sdk.ValAddress, amount math.Int) (math.Int, error) {
	return k.move(ctx, src, dst, amount, 0)
}
