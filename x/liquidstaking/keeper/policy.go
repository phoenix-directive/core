package keeper

import (
	"fmt"

	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/terra-money/core/v2/x/liquidstaking/types"
)

// SchedulePolicyRevision stores a weight table that takes effect at the
// boundary opening its first epoch. A revision is never retroactive and its
// version must be newer than every stored one. It replaces every scheduled
// revision that names the same epoch or a later one: once the new revision
// is active an older version can never take effect, so it is not kept.
func (k *Keeper) SchedulePolicyRevision(ctx sdk.Context, revision types.PolicyRevision) error {
	if err := revision.Validate(); err != nil {
		return err
	}
	params, err := k.Params.Get(ctx)
	if err != nil {
		return err
	}
	if uint32(len(revision.Weights)) > params.MaxTrackedValidators {
		return types.ErrInvalidRevision.Wrapf("%d validators exceed the limit of %d", len(revision.Weights), params.MaxTrackedValidators)
	}
	epoch, err := k.Epoch.Get(ctx)
	if err != nil {
		return err
	}
	if revision.FirstEpoch <= epoch.Number {
		return types.ErrInvalidRevision.Wrapf("first epoch %d is not after the current epoch %d", revision.FirstEpoch, epoch.Number)
	}
	latest := epoch.ActiveRevision
	var replaced []uint64
	if err := k.Revisions.Walk(ctx, nil, func(version uint64, r types.PolicyRevision) (bool, error) {
		if version > latest {
			latest = version
		}
		if version != epoch.ActiveRevision && r.FirstEpoch >= revision.FirstEpoch {
			replaced = append(replaced, version)
		}
		return false, nil
	}); err != nil {
		return err
	}
	if revision.Version <= latest {
		return types.ErrInvalidRevision.Wrapf("version %d is not newer than %d", revision.Version, latest)
	}
	// Nothing is stored or removed unless the revision is accepted.
	cache, commit := ctx.CacheContext()
	for _, version := range replaced {
		if err := k.Revisions.Remove(cache, version); err != nil {
			return err
		}
	}
	// The limit is on every validator the module has to follow, not only
	// on those one table names. A revision that names no new validator is
	// accepted even over the limit, so a roster can always shrink.
	tracked, err := k.trackedValidators(cache, epoch)
	if err != nil {
		return err
	}
	added := 0
	for _, w := range revision.Weights {
		if !tracked[w.Validator] {
			added++
		}
	}
	if added > 0 && uint32(len(tracked)+added) > params.MaxTrackedValidators {
		return types.ErrInvalidRevision.Wrapf(
			"the module follows %d validators and the revision adds %d; the limit is %d",
			len(tracked), added, params.MaxTrackedValidators)
	}
	if err := k.Revisions.Set(cache, revision.Version, revision.Canonical()); err != nil {
		return err
	}
	commit()
	ctx.EventManager().EmitEvent(sdk.NewEvent("liquidstaking_policy_scheduled",
		sdk.NewAttribute("version", fmt.Sprint(revision.Version)),
		sdk.NewAttribute("first_epoch", fmt.Sprint(revision.FirstEpoch)),
		sdk.NewAttribute("replaced", fmt.Sprint(len(replaced)))))
	return nil
}

// newestRevision is the stored revision with the highest version: the last
// roster governance decided on, whether it is active yet or not. The second
// result is false while the module has no roster.
func (k *Keeper) newestRevision(ctx sdk.Context) (types.PolicyRevision, bool, error) {
	var newest types.PolicyRevision
	found := false
	err := k.Revisions.Walk(ctx, nil, func(version uint64, r types.PolicyRevision) (bool, error) {
		if !found || version > newest.Version {
			newest, found = r, true
		}
		return false, nil
	})
	return newest, found, err
}

// scheduleRoster schedules weights as the revision that follows base. It
// takes effect at the next epoch, or at base's first epoch if that is later,
// so an edit never takes effect before the roster it edits. The commission
// ceiling carries over.
func (k *Keeper) scheduleRoster(ctx sdk.Context, base types.PolicyRevision, weights []types.ValidatorWeight) (types.PolicyRevision, error) {
	epoch, err := k.Epoch.Get(ctx)
	if err != nil {
		return types.PolicyRevision{}, err
	}
	revision := types.PolicyRevision{
		Version: max(base.Version, epoch.ActiveRevision) + 1, FirstEpoch: max(epoch.Number+1, base.FirstEpoch),
		Weights: weights, MaxCommissionRate: base.MaxCommissionRate,
	}
	if err := k.SchedulePolicyRevision(ctx, revision); err != nil {
		return types.PolicyRevision{}, err
	}
	return revision.Canonical(), nil
}

// AddValidators schedules the newest roster with validators added to it.
// Each must be a validator x/staking knows and must not be on that roster.
// With no roster yet, the validators are the first one.
func (k *Keeper) AddValidators(ctx sdk.Context, validators []types.ValidatorWeight) (types.PolicyRevision, error) {
	if len(validators) == 0 {
		return types.PolicyRevision{}, types.ErrInvalidRevision.Wrap("no validator to add")
	}
	base, _, err := k.newestRevision(ctx)
	if err != nil {
		return types.PolicyRevision{}, err
	}
	on := make(map[string]bool, len(base.Weights)+len(validators))
	weights := append([]types.ValidatorWeight(nil), base.Weights...)
	for _, w := range base.Weights {
		on[w.Validator] = true
	}
	for _, w := range validators {
		addr, err := sdk.ValAddressFromBech32(w.Validator)
		if err != nil {
			return types.PolicyRevision{}, types.ErrInvalidRevision.Wrapf("validator %q: %s", w.Validator, err)
		}
		if on[w.Validator] {
			return types.PolicyRevision{}, types.ErrInvalidRevision.Wrapf(
				"validator %s is already on the roster; remove it and add it again to change its weight", w.Validator)
		}
		if _, err := k.staking.GetValidator(ctx, addr); err != nil {
			return types.PolicyRevision{}, types.ErrInvalidRevision.Wrapf("validator %s: %s", w.Validator, err)
		}
		on[w.Validator] = true
		weights = append(weights, w)
	}
	return k.scheduleRoster(ctx, base, weights)
}

// RemoveValidators schedules the newest roster without the validators named.
// Each must be on it, and one validator at least must remain: with an empty
// roster no deposit could be placed.
func (k *Keeper) RemoveValidators(ctx sdk.Context, validators []string) (types.PolicyRevision, error) {
	if len(validators) == 0 {
		return types.PolicyRevision{}, types.ErrInvalidRevision.Wrap("no validator to remove")
	}
	base, _, err := k.newestRevision(ctx)
	if err != nil {
		return types.PolicyRevision{}, err
	}
	leaving := make(map[string]bool, len(validators))
	for _, validator := range validators {
		listed := false
		for _, w := range base.Weights {
			listed = listed || w.Validator == validator
		}
		if !listed || leaving[validator] {
			return types.PolicyRevision{}, types.ErrInvalidRevision.Wrapf("validator %s is not on the roster", validator)
		}
		leaving[validator] = true
	}
	var weights []types.ValidatorWeight
	for _, w := range base.Weights {
		if !leaving[w.Validator] {
			weights = append(weights, w)
		}
	}
	if len(weights) == 0 {
		return types.PolicyRevision{}, types.ErrInvalidRevision.Wrap("the last validator cannot be removed; add another first")
	}
	return k.scheduleRoster(ctx, base, weights)
}

// SetIssuance is governance's switch for deposits. It also configures the
// roster while the module has none. Once there is a roster, targets must be
// empty or repeat it: a roster is changed by adding and removing validators.
func (k *Keeper) SetIssuance(ctx sdk.Context, issuance types.IssuanceParams) error {
	if len(issuance.Targets) > 0 {
		base, found, err := k.newestRevision(ctx)
		if err != nil {
			return err
		}
		if !found {
			if _, err := k.AddValidators(ctx, issuance.Targets); err != nil {
				return err
			}
		} else {
			same := len(base.Weights) == len(issuance.Targets)
			given := types.PolicyRevision{Weights: issuance.Targets}.Canonical().Weights
			for i := 0; same && i < len(given); i++ {
				same = given[i] == base.Weights[i]
			}
			if !same {
				return types.ErrInvalidRevision.Wrap("the roster is already configured; change it with MsgAddValidator or MsgRemoveValidator")
			}
		}
	}
	params, err := k.Params.Get(ctx)
	if err != nil {
		return err
	}
	params.DepositsDisabled = !issuance.Enabled
	if err := k.Params.Set(ctx, params); err != nil {
		return err
	}
	ctx.EventManager().EmitEvent(sdk.NewEvent("liquidstaking_deposits_switched",
		sdk.NewAttribute("enabled", fmt.Sprint(issuance.Enabled))))
	return nil
}

// trackedValidators is every validator the module has to follow: one with a
// target now or in a stored revision, a delegation, an unbonding entry of a
// batch, or a departed-stake entry that has not expired. The per-block
// check, a boundary and a slash each do work for some of them.
func (k *Keeper) trackedValidators(ctx sdk.Context, epoch types.EpochState) (map[string]bool, error) {
	tracked := make(map[string]bool)
	for _, w := range epoch.Eligible {
		tracked[w.Validator] = true
	}
	if err := k.Revisions.Walk(ctx, nil, func(_ uint64, r types.PolicyRevision) (bool, error) {
		for _, w := range r.Weights {
			tracked[w.Validator] = true
		}
		return false, nil
	}); err != nil {
		return nil, err
	}
	if err := k.Positions.Walk(ctx, nil, func(validator string, _ types.Position) (bool, error) {
		tracked[validator] = true
		return false, nil
	}); err != nil {
		return nil, err
	}
	if err := k.Entries.Walk(ctx, nil, func(_ uint64, e types.UnbondingEntry) (bool, error) {
		tracked[e.Validator] = true
		return false, nil
	}); err != nil {
		return nil, err
	}
	now := ctx.BlockTime()
	if err := k.Departed.Walk(ctx, nil, func(_ departedKey, e types.DepartedEntry) (bool, error) {
		if e.ExpiryTime.After(now) {
			tracked[e.Validator] = true
		}
		return false, nil
	}); err != nil {
		return nil, err
	}
	return tracked, nil
}

// retarget is the cutoff of the epoch being opened. It activates the newest
// revision whose first epoch has arrived, drops the revisions it supersedes
// and fixes the table of validators that are eligible for a target.
func (k *Keeper) retarget(ctx sdk.Context, number uint64) error {
	epoch, err := k.Epoch.Get(ctx)
	if err != nil {
		return err
	}
	var superseded []uint64
	if err := k.Revisions.Walk(ctx, nil, func(version uint64, r types.PolicyRevision) (bool, error) {
		if r.FirstEpoch <= number && version > epoch.ActiveRevision {
			epoch.ActiveRevision = version
		}
		return false, nil
	}); err != nil {
		return err
	}
	// Whatever is stored under a lower version than the active revision
	// can never take effect: the revisions it follows, and any that was
	// scheduled for a later epoch before it.
	if err := k.Revisions.Walk(ctx, nil, func(version uint64, _ types.PolicyRevision) (bool, error) {
		if version < epoch.ActiveRevision {
			superseded = append(superseded, version)
		}
		return false, nil
	}); err != nil {
		return err
	}
	for _, version := range superseded {
		if err := k.Revisions.Remove(ctx, version); err != nil {
			return err
		}
	}
	hadTarget := make(map[string]bool, len(epoch.Eligible))
	for _, w := range epoch.Eligible {
		hadTarget[w.Validator] = true
	}
	epoch.Eligible = nil
	if epoch.ActiveRevision != 0 {
		active, err := k.Revisions.Get(ctx, epoch.ActiveRevision)
		if err != nil {
			return err
		}
		b, err := k.readBacking(ctx)
		if err != nil {
			return err
		}
		g, err := k.readGates(ctx, active, b)
		if err != nil {
			return err
		}
		params, err := k.Params.Get(ctx)
		if err != nil {
			return err
		}
		// A validator without a target must rank inside the entry margin.
		// One that has a target keeps it while it ranks within the set size.
		entry := g.size - int(params.EntryMargin)
		for _, w := range active.Weights {
			addr, err := sdk.ValAddressFromBech32(w.Validator)
			if err != nil {
				return err
			}
			v, err := k.staking.GetValidator(ctx, addr)
			if err != nil {
				continue
			}
			limit := entry
			if hadTarget[w.Validator] {
				limit = g.size
			}
			if g.refuse(v, limit) == "" {
				epoch.Eligible = append(epoch.Eligible, w)
			}
		}
	}
	return k.Epoch.Set(ctx, epoch)
}
