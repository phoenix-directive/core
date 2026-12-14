package keeper

import (
	"context"
	"errors"

	"cosmossdk.io/collections"
	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/query"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/terra-money/core/v2/x/liquidstaking/types"
)

type queryServer struct{ k *Keeper }

// NewQueryServerImpl returns the query service.
func NewQueryServerImpl(k *Keeper) types.QueryServer { return queryServer{k: k} }

var _ types.QueryServer = queryServer{}

func (q queryServer) Params(ctx context.Context, _ *types.QueryParamsRequest) (*types.QueryParamsResponse, error) {
	params, err := q.k.Params.Get(ctx)
	if err != nil {
		return nil, status.Error(codes.NotFound, "liquid staking has not been initialized")
	}
	return &types.QueryParamsResponse{Params: params}, nil
}

func (q queryServer) Pool(goCtx context.Context, _ *types.QueryPoolRequest) (*types.QueryPoolResponse, error) {
	ctx := sdk.UnwrapSDKContext(goCtx)
	b, err := q.k.readBacking(ctx)
	if err != nil {
		return nil, err
	}
	denom, err := q.k.staking.BondDenom(ctx)
	if err != nil {
		return nil, err
	}
	res := &types.QueryPoolResponse{
		Backing: b.floor, Supply: q.k.Supply(ctx).Amount, Rate: math.LegacyZeroDec(),
		ReceiptDenom: types.ReceiptDenom, BondDenom: denom,
		DelegatorAddress: q.k.delegator.String(), RewardsAddress: q.k.rewards.String(), ClaimsAddress: q.k.claims.String(),
		PendingRewards: q.k.bank.GetBalance(ctx, q.k.rewards, denom).Amount, QueuedShares: math.ZeroInt(),
	}
	if res.Supply.IsPositive() {
		res.Rate = math.LegacyNewDecFromInt(res.Backing).QuoInt(res.Supply)
	}
	if batch, err := q.k.openBatch(ctx); err == nil {
		res.QueuedShares = batch.Shares
	}
	if res.Settlement, _, err = q.k.settlementState(ctx); err != nil {
		return nil, err
	}
	if res.Pause, err = q.k.pauseState(ctx); err != nil {
		return nil, err
	}
	if res.Accounting, err = q.k.accounting(ctx); err != nil {
		return nil, err
	}
	return res, nil
}

func (q queryServer) Epoch(goCtx context.Context, _ *types.QueryEpochRequest) (*types.QueryEpochResponse, error) {
	ctx := sdk.UnwrapSDKContext(goCtx)
	epoch, err := q.k.Epoch.Get(ctx)
	if err != nil {
		return nil, status.Error(codes.NotFound, "liquid staking has not been initialized")
	}
	length, err := q.k.EpochLength(ctx)
	if err != nil {
		return nil, err
	}
	res := &types.QueryEpochResponse{Epoch: epoch, LengthSeconds: int64(length.Seconds())}
	if report, err := q.k.Reports.Get(ctx, epoch.Number); err == nil {
		res.LastReport = report
	}
	return res, nil
}

func (q queryServer) Policy(goCtx context.Context, _ *types.QueryPolicyRequest) (*types.QueryPolicyResponse, error) {
	ctx := sdk.UnwrapSDKContext(goCtx)
	epoch, err := q.k.Epoch.Get(ctx)
	if err != nil {
		return nil, status.Error(codes.NotFound, "liquid staking has not been initialized")
	}
	res := &types.QueryPolicyResponse{}
	err = q.k.Revisions.Walk(ctx, nil, func(version uint64, r types.PolicyRevision) (bool, error) {
		switch {
		case version == epoch.ActiveRevision:
			active := r
			res.Active = &active
		case version > epoch.ActiveRevision:
			res.Scheduled = append(res.Scheduled, r)
		}
		return false, nil
	})
	return res, err
}

func (q queryServer) Targets(goCtx context.Context, _ *types.QueryTargetsRequest) (*types.QueryTargetsResponse, error) {
	ctx := sdk.UnwrapSDKContext(goCtx)
	epoch, err := q.k.Epoch.Get(ctx)
	if err != nil {
		return nil, status.Error(codes.NotFound, "liquid staking has not been initialized")
	}
	b, err := q.k.readBacking(ctx)
	if err != nil {
		return nil, err
	}
	routing, err := q.k.readPlan(ctx, epoch, b)
	if err != nil {
		return nil, err
	}
	g := routing.gates
	slots, unassigned := routing.slots(b.floor, b)
	headroom := routing.limits.headroom(b.floor, true)
	res := &types.QueryTargetsResponse{Unassigned: unassigned}
	for _, s := range slots {
		operator := s.addr.String()
		row := types.ValidatorTarget{
			Validator: operator, Weight: s.weight, Eligible: s.eligible, Delegated: s.current, Target: s.target,
			OutsideStake: math.ZeroInt(), OutsideRank: uint32(g.rank[operator]),
			UncappedTarget: s.uncapped, Headroom: headroom(s),
		}
		if stake, ok := g.outside[operator]; ok {
			row.OutsideStake = stake
		}
		// A position at a validator that would not be in the set on outside
		// stake alone is pinned there by the module's own delegation.
		row.Pinned = s.current.IsPositive() && (row.OutsideRank == 0 || int(row.OutsideRank) > g.size)
		if !s.eligible {
			if v, err := q.k.staking.GetValidator(ctx, s.addr); err != nil {
				row.Reason = "unknown validator"
			} else if row.Reason = g.refuse(v, g.size); row.Reason == "" {
				row.Reason = "no target in this epoch"
			}
		}
		res.Targets = append(res.Targets, row)
	}
	return res, nil
}

func (q queryServer) Arrivals(goCtx context.Context, req *types.QueryArrivalsRequest) (*types.QueryArrivalsResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "empty request")
	}
	if _, err := sdk.ValAddressFromBech32(req.Validator); err != nil {
		return nil, status.Error(codes.InvalidArgument, "validator must be an operator address")
	}
	base, _, err := q.k.arrivalBase(goCtx, req.Validator)
	if err != nil {
		return nil, err
	}
	entries, page, err := query.CollectionPaginate(goCtx, q.k.Arrivals, req.Pagination,
		func(_ collections.Pair[string, int64], e types.ArrivalEntry) (types.ArrivalEntry, error) {
			return e, nil
		},
		query.WithCollectionPaginationPairPrefix[string, int64](req.Validator))
	if err != nil {
		return nil, err
	}
	return &types.QueryArrivalsResponse{Base: base, Entries: entries, Pagination: page}, nil
}

func (q queryServer) Allocation(goCtx context.Context, _ *types.QueryAllocationRequest) (*types.QueryAllocationResponse, error) {
	a, pending, err := q.k.pendingAllocation(sdk.UnwrapSDKContext(goCtx))
	if err != nil {
		return nil, err
	}
	return &types.QueryAllocationResponse{Pending: pending, Allocation: a}, nil
}

func (q queryServer) Movement(goCtx context.Context, _ *types.QueryMovementRequest) (*types.QueryMovementResponse, error) {
	ctx := sdk.UnwrapSDKContext(goCtx)
	res := &types.QueryMovementResponse{}
	var err error
	if res.Movement, err = q.k.movementState(ctx); err != nil {
		return nil, err
	}
	if res.Flows, res.Departed, res.Locks, res.Charged, err = q.k.movementRecords(ctx); err != nil {
		return nil, err
	}
	if res.ReserveFraction, err = q.k.reserveFraction(ctx); err != nil {
		return nil, err
	}
	if res.ReserveRequired, res.DepartedStake, err = q.k.reserveRequired(ctx); err != nil {
		return nil, err
	}
	return res, nil
}

func (q queryServer) Batch(goCtx context.Context, req *types.QueryBatchRequest) (*types.QueryBatchResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "empty request")
	}
	ctx := sdk.UnwrapSDKContext(goCtx)
	batch, err := q.k.Batches.Get(ctx, req.Id)
	if errors.Is(err, collections.ErrNotFound) {
		return nil, status.Errorf(codes.NotFound, "batch %d", req.Id)
	}
	if err != nil {
		return nil, err
	}
	res := &types.QueryBatchResponse{Batch: batch}
	iter, err := q.k.BatchEntries.Iterate(ctx, collections.NewPrefixedPairRange[uint64, uint64](req.Id))
	if err != nil {
		return nil, err
	}
	keys, err := iter.Keys()
	if err != nil {
		return nil, err
	}
	for _, key := range keys {
		if entry, err := q.k.Entries.Get(ctx, key.K2()); err == nil {
			res.Entries = append(res.Entries, entry)
		}
		if receipt, err := q.k.Receipts.Get(ctx, key.K2()); err == nil {
			res.Receipts = append(res.Receipts, receipt)
		}
	}
	return res, nil
}

func (q queryServer) Batches(goCtx context.Context, req *types.QueryBatchesRequest) (*types.QueryBatchesResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "empty request")
	}
	ctx := sdk.UnwrapSDKContext(goCtx)
	batches, page, err := query.CollectionPaginate(ctx, q.k.Batches, req.Pagination,
		func(_ uint64, b types.Batch) (types.Batch, error) { return b, nil })
	if err != nil {
		return nil, err
	}
	open, err := q.k.OpenBatchID.Get(ctx)
	if err != nil {
		return nil, status.Error(codes.NotFound, "liquid staking has not been initialized")
	}
	return &types.QueryBatchesResponse{Batches: batches, OpenBatchId: open, Pagination: page}, nil
}

func (q queryServer) Redemptions(goCtx context.Context, req *types.QueryRedemptionsRequest) (*types.QueryRedemptionsResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "empty request")
	}
	recipient, err := sdk.AccAddressFromBech32(req.Recipient)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	ctx := sdk.UnwrapSDKContext(goCtx)
	records, page, err := query.CollectionPaginate(ctx, q.k.Recipients, req.Pagination,
		func(key collections.Pair[[]byte, uint64], _ collections.NoValue) (types.RedemptionRecord, error) {
			return q.k.Records.Get(ctx, collections.Join(key.K2(), key.K1()))
		},
		query.WithCollectionPaginationPairPrefix[[]byte, uint64]([]byte(recipient)))
	if err != nil {
		return nil, err
	}
	return &types.QueryRedemptionsResponse{Records: records, Pagination: page}, nil
}

func (q queryServer) Checkpoints(goCtx context.Context, req *types.QueryCheckpointsRequest) (*types.QueryCheckpointsResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "empty request")
	}
	checkpoints, page, err := query.CollectionPaginate(goCtx, q.k.Checkpoints, req.Pagination,
		func(_ uint64, c types.Checkpoint) (types.Checkpoint, error) { return c, nil })
	if err != nil {
		return nil, err
	}
	return &types.QueryCheckpointsResponse{Checkpoints: checkpoints, Pagination: page}, nil
}
