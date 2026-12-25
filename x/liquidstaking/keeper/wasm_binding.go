package keeper

import (
	"context"
	"math/big"

	errorsmod "cosmossdk.io/errors"
	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/terra-money/core/v2/x/liquidstaking/types"
)

// The converter uses Uint128. Never silently truncate a quantity or return an
// out-of-range decimal that a contract cannot deserialize.
func checkAmounts(values ...math.Int) error {
	for _, v := range values {
		if v.IsNil() || v.IsNegative() || v.BigInt().BitLen() > 128 {
			return status.Error(codes.OutOfRange, "liquid staking quantity outside Uint128")
		}
	}
	return nil
}

func (b backing) safe() math.Int {
	exactFloor := new(big.Int).Quo(b.exact.Num(), b.exact.Denom())
	return math.MinInt(b.floor, math.NewIntFromBigInt(exactFloor))
}

// (pool + x) * 10000 <= (bonded + x) * bps. A governance change
// can leave the existing pool above the limit, in which case x is zero.
func (k *Keeper) poolCapacity(ctx sdk.Context, pool math.Int, bps uint32) (string, error) {
	if bps == types.BasisPoints {
		return "", nil
	}
	bonded, err := k.staking.TotalValidatorPower(ctx)
	if err != nil {
		return "", err
	}
	room := bonded.MulRaw(int64(bps)).Sub(pool.MulRaw(types.BasisPoints))
	cap := pool.Add(math.MaxInt(room, math.ZeroInt()).QuoRaw(types.BasisPoints - int64(bps)))
	if err := checkAmounts(cap); err != nil {
		return "", err
	}
	return cap.String(), nil
}

func (q queryServer) WasmSnapshot(goCtx context.Context, _ *types.QueryWasmSnapshotRequest) (*types.QueryWasmSnapshotResponse, error) {
	ctx := sdk.UnwrapSDKContext(goCtx)
	k := q.k
	params, err := k.Params.Get(ctx)
	if err != nil {
		return nil, err
	}
	epoch, err := k.Epoch.Get(ctx)
	if err != nil {
		return nil, err
	}
	pause, err := k.pauseState(ctx)
	if err != nil {
		return nil, err
	}
	denom, err := k.staking.BondDenom(ctx)
	if err != nil {
		return nil, err
	}
	b, err := k.readBacking(ctx)
	if err != nil {
		return nil, err
	}
	supply := k.Supply(ctx).Amount
	rewards := k.bank.GetBalance(ctx, k.rewards, denom).Amount
	allowance := epochMintAllowance(params, epoch)
	if err := checkAmounts(b.floor, supply, rewards, epoch.SupplyAtBoundary, params.MaxEpochMintFloor, epoch.Minted, allowance); err != nil {
		return nil, err
	}
	cap, err := k.poolCapacity(ctx, b.floor, params.MaxPoolShareBps)
	if err != nil {
		return nil, err
	}
	return &types.QueryWasmSnapshotResponse{
		BondDenom: denom, ReceiptDenom: types.ReceiptDenom, DelegatorAddress: k.delegator.String(),
		ReportedBacking: b.floor.String(), BSafe: b.safe().String(), Supply: supply.String(),
		Paused: pause.Paused, DepositsDisabled: params.DepositsDisabled, PoolCap: cap, RewardsHeld: rewards.String(),
		Epoch: types.EpochCapacity{Epoch: epoch.Number, SupplyAtBoundary: epoch.SupplyAtBoundary.String(),
			MaxEpochMintBps: params.MaxEpochMintBps, MaxEpochMintFloor: params.MaxEpochMintFloor.String(),
			Minted: epoch.Minted.String(), Allowance: allowance.String()}, Height: ctx.BlockHeight(),
	}, nil
}

// depositQuote captures the exact values used by the real mint decision.
// requested includes locked bootstrap shares, just like the epoch counter.
type depositQuote struct {
	requested math.Int
	before    *big.Rat
	supply    math.Int
	after     backing
}

func (d depositQuote) rateCeil() *big.Int {
	// Bootstrap uses a 1:1 mint price before locking the initial shares.
	if d.supply.IsZero() {
		return big.NewInt(types.BasisPoints)
	}
	n := new(big.Int).Mul(d.before.Num(), big.NewInt(types.BasisPoints))
	den := new(big.Int).Mul(d.before.Denom(), d.supply.BigInt())
	quo, rem := new(big.Int).QuoRem(n, den, new(big.Int))
	if rem.Sign() != 0 {
		quo.Add(quo, big.NewInt(1))
	}
	return quo
}

func (q queryServer) DepositPreview(goCtx context.Context, req *types.QueryDepositPreviewRequest) (*types.QueryDepositPreviewResponse, error) {
	if req == nil || len(req.Amount) == 0 || len(req.Amount) > 39 {
		return nil, status.Error(codes.InvalidArgument, "expected a Uint128 amount")
	}
	for _, c := range req.Amount {
		if c < '0' || c > '9' {
			return nil, status.Error(codes.InvalidArgument, "expected decimal digits")
		}
	}
	n, ok := new(big.Int).SetString(req.Amount, 10)
	if !ok || n.BitLen() > 128 {
		return nil, status.Error(codes.InvalidArgument, "amount exceeds Uint128")
	}
	addr, err := sdk.AccAddressFromBech32(req.Depositor)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid depositor")
	}
	// Inherit the caller's gas meter and isolate all writes and events, including
	// reward withdrawals, hypothetical funding and the receipt mint.
	ctx, _ := sdk.UnwrapSDKContext(goCtx).CacheContext()
	snap, err := q.WasmSnapshot(ctx, &types.QueryWasmSnapshotRequest{})
	if err != nil {
		return nil, err
	}
	res := &types.QueryDepositPreviewResponse{Snapshot: *snap}
	var quote depositQuote
	amount := sdk.NewCoin(snap.BondDenom, math.NewIntFromBigInt(n))
	switch {
	case amount.IsZero():
		err = types.ErrInvalidAmount
	case snap.DepositsDisabled:
		err = types.ErrDepositsDisabled
	default:
		coins := sdk.NewCoins(amount)
		if err := q.k.bank.MintCoins(ctx, types.DelegatorAccount, coins); err != nil {
			return nil, err
		}
		if err := q.k.bank.SendCoinsFromModuleToAccount(ctx, types.DelegatorAccount, addr, coins); err != nil {
			return nil, err
		}
		_, _, err = q.k.deposit(ctx, addr, addr, amount, math.ZeroInt(), 0, &quote)
	}
	if !quote.requested.IsNil() {
		if e := checkAmounts(quote.requested); e != nil {
			return nil, e
		}
		res.Requested = quote.requested.String()
	}
	if err != nil {
		res.Codespace, res.Code, _ = errorsmod.ABCIInfo(err, false)
		if res.Codespace != types.ModuleName {
			return nil, err
		}
		return res, nil
	}
	rate := quote.rateCeil()
	if rate.BitLen() > 128 {
		return nil, status.Error(codes.OutOfRange, "deposit price exceeds Uint128")
	}
	b, s := quote.after.safe(), q.k.Supply(ctx).Amount
	if err := checkAmounts(b, s); err != nil {
		return nil, err
	}
	res.Ok = true
	res.BHat, res.SHat, res.RateCeilBps = b.String(), s.String(), rate.String()
	return res, nil
}
