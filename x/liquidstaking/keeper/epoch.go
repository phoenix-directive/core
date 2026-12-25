package keeper

import (
	"errors"
	"fmt"

	"cosmossdk.io/collections"
	"cosmossdk.io/math"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/terra-money/core/v2/x/liquidstaking/types"
)

// EndBlocker runs before x/staking's end block, which computes the block's
// validator update: the stake moved here is then in that update, and a slash
// sized from it agrees with the heights on the module's entries. It
// completes the module's own matured entries, which x/staking leaves to it,
// and, when the epoch boundary has passed, runs the boundary. Nothing here can halt the chain: every part
// runs in a cache with panic recovery and a failure is recorded, not
// returned.
func (k *Keeper) EndBlocker(ctx sdk.Context) (err error) {
	defer func() {
		if r := recover(); r != nil {
			k.Logger(ctx).Error("liquid staking end block panicked", "panic", fmt.Sprint(r))
			err = nil
		}
	}()
	epoch, getErr := k.Epoch.Get(ctx)
	if errors.Is(getErr, collections.ErrNotFound) {
		return nil // the module has no state yet
	}
	if getErr != nil {
		k.Logger(ctx).Error("cannot read the epoch", "error", getErr)
		return nil
	}
	k.completeMatured(ctx)
	// The committed state is checked before any scheduled work touches it.
	k.runInvariantCheck(ctx)
	// Each block divides a closed batch over one page of its records. This
	// runs before a boundary so that a finished batch does not hold up the
	// next close.
	allocated := k.runAllocationPage(ctx)
	k.pruneOperations(ctx)
	if ctx.BlockTime().Before(epoch.NextBoundary) {
		// Between boundaries, each block executes one page of the plan.
		k.runMovementPage(ctx)
		return nil
	}
	cache, commit := ctx.CacheContext()
	if err := k.runBoundary(cache, epoch); err != nil {
		k.Logger(ctx).Error("epoch boundary failed", "epoch", epoch.Number+1, "error", err)
		return nil
	}
	commit()
	// A batch that closed in this block gets its first page here, which is
	// the whole of it unless it holds more records than a page.
	if !allocated {
		k.runAllocationPage(ctx)
	}
	return nil
}

// runStep runs one boundary step in its own cache under its own gas meter.
// A step that errors, panics or exhausts the meter commits nothing.
func (k *Keeper) runStep(ctx sdk.Context, name string, gasLimit uint64, fn func(sdk.Context) error) (res types.StepResult) {
	res.Step = name
	cache, commit := ctx.CacheContext()
	meter := storetypes.NewGasMeter(gasLimit)
	cache = cache.WithGasMeter(meter)
	defer func() {
		res.GasUsed = meter.GasConsumed()
		if r := recover(); r != nil {
			res.Ok = false
			switch r.(type) {
			case storetypes.ErrorOutOfGas:
				res.Reason = fmt.Sprintf("gas limit of %d exhausted", gasLimit)
			default:
				res.Reason = fmt.Sprintf("panic: %v", r)
			}
		}
	}()
	if err := k.faultAt("step:" + name); err != nil {
		res.Reason = err.Error()
		return res
	}
	if err := fn(cache); err != nil {
		res.Reason = err.Error()
		return res
	}
	commit()
	res.Ok = true
	return res
}

// runBoundary opens the next epoch. It attempts settlement and retargeting,
// then always attempts the exit close, on the fallback source order when
// either earlier step failed. One boundary is processed per block, and the
// next is scheduled one epoch from this block, also after a long halt.
func (k *Keeper) runBoundary(ctx sdk.Context, epoch types.EpochState) error {
	params, err := k.Params.Get(ctx)
	if err != nil {
		return err
	}
	length, err := k.EpochLength(ctx)
	if err != nil {
		return err
	}
	number := epoch.Number + 1
	report := types.BoundaryReport{Epoch: number, Height: ctx.BlockHeight(), Time: ctx.BlockTime()}

	// The old plan and the unused movement budget end here.
	if err := k.resetMovement(ctx, number); err != nil {
		return err
	}

	settle := k.runStep(ctx, types.StepSettle, params.BoundaryStepGas, func(c sdk.Context) error {
		settled, err := k.settle(c, types.TriggerBoundary)
		if err == nil && !settled {
			c.Logger().Debug("settlement skipped: supply is zero")
		}
		return err
	})
	retarget := k.runStep(ctx, types.StepRetarget, params.BoundaryStepGas, func(c sdk.Context) error {
		return k.retarget(c, number)
	})
	// Read the epoch again: a successful retarget stored the new table.
	if epoch, err = k.Epoch.Get(ctx); err != nil {
		return err
	}
	closeStep := k.runStep(ctx, types.StepClose, params.BoundaryStepGas, func(c sdk.Context) error {
		held, err := k.readBacking(c)
		if err != nil {
			return err
		}
		routing, err := k.readPlan(c, epoch, held)
		if err != nil {
			return err
		}
		outcome, err := k.closeBatch(c, number, routing, !settle.Ok || !retarget.Ok)
		if err == nil && outcome.carried.IsPositive() {
			c.Logger().Info("exit shares carried forward", "epoch", number, "shares", outcome.carried.String())
		}
		return err
	})
	// Plan the epoch's redelegations from what the close left.
	planStep := k.runStep(ctx, types.StepPlan, params.BoundaryStepGas, func(c sdk.Context) error {
		return k.planMovement(c, epoch)
	})
	report.Steps = []types.StepResult{settle, retarget, closeStep, planStep}

	epoch.Number = number
	epoch.NextBoundary = ctx.BlockTime().Add(length)
	epoch.SupplyAtBoundary = k.Supply(ctx).Amount
	epoch.Minted = math.ZeroInt()
	if err := k.Epoch.Set(ctx, epoch); err != nil {
		return err
	}
	if err := k.Reports.Set(ctx, number, report); err != nil {
		return err
	}
	for _, step := range report.Steps {
		ctx.EventManager().EmitEvent(sdk.NewEvent("liquidstaking_boundary_step",
			sdk.NewAttribute("epoch", fmt.Sprint(number)),
			sdk.NewAttribute("step", step.Step),
			sdk.NewAttribute("ok", fmt.Sprint(step.Ok)),
			sdk.NewAttribute("reason", step.Reason)))
	}
	return nil
}
