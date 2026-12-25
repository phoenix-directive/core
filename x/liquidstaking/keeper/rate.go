package keeper

import (
	"context"
	"errors"

	"cosmossdk.io/collections"
	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/terra-money/core/v2/x/liquidstaking/types"
)

// poolRate is a reporting convention, not the exact ratio used to mint.
func poolRate(reported, supply math.Int) math.LegacyDec {
	if !supply.IsPositive() {
		return math.LegacyZeroDec()
	}
	return math.LegacyNewDecFromInt(reported).QuoInt(supply)
}

func (q queryServer) ExchangeRate(goCtx context.Context, _ *types.QueryExchangeRateRequest) (*types.QueryExchangeRateResponse, error) {
	ctx := sdk.UnwrapSDKContext(goCtx)
	b, err := q.k.readBacking(ctx)
	if err != nil {
		return nil, err
	}
	rate := poolRate(b.floor, q.k.Supply(ctx).Amount)
	return &types.QueryExchangeRateResponse{Rate: rate.String(), Height: ctx.BlockHeight()}, nil
}

// RefreshCommittedExchangeRate publishes only a complete observation. Like
// the module end blocker, a failed observation must not halt the network.
// Never re-stamp an earlier rate or fall back to a live scan on a cache miss.
func (k *Keeper) RefreshCommittedExchangeRate(ctx sdk.Context) {
	defer func() {
		if r := recover(); r != nil {
			k.Logger(ctx).Error("xLUNA rate refresh panicked", "panic", r)
		}
	}()
	cache, commit := ctx.CacheContext()
	initialized, err := k.Epoch.Has(cache)
	if err != nil {
		k.Logger(ctx).Error("cannot read xLUNA initialization state", "error", err)
		return
	}
	if !initialized {
		return
	}
	r, err := (queryServer{k: k}).ExchangeRate(cache, &types.QueryExchangeRateRequest{})
	if err == nil {
		err = k.committedRate.Set(cache, types.QueryCommittedExchangeRateResponse{Rate: r.Rate, Height: r.Height})
	}
	if err != nil {
		k.Logger(ctx).Error("xLUNA rate refresh failed", "error", err)
		return
	}
	commit()
}

func (q queryServer) CommittedExchangeRate(ctx context.Context, _ *types.QueryCommittedExchangeRateRequest) (*types.QueryCommittedExchangeRateResponse, error) {
	r, err := q.k.committedRate.Get(ctx)
	if errors.Is(err, collections.ErrNotFound) {
		return nil, status.Error(codes.NotFound, "no end-block xLUNA exchange rate yet")
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}
