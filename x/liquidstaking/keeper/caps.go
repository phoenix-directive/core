package keeper

import (
	"bytes"
	"context"
	"math/big"
	"sort"

	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/terra-money/core/v2/x/liquidstaking/types"
)

// limits are the two per-validator ceilings at one moment: a share of the
// module's delegations and a share of bonded consensus power, the second
// counting every delegator.
type limits struct {
	poolBps, networkBps uint32
	// bonded is the bonded total and tokens each validator's total stake,
	// keyed by operator address, both before the operation.
	bonded    math.Int
	tokens    map[string]math.Int
	reduction math.Int
	// flowCap is the most the module may add to one validator in an epoch,
	// nil when there is no cap, and incoming what it has added so far.
	flowCap  *math.Int
	incoming map[string]math.Int
}

func (l limits) active() bool {
	return l.poolBps < types.BasisPoints || l.networkBps < types.BasisPoints || l.flowCap != nil
}

// shift moves amount between two validators in the projection, after a
// redelegation executed in the same page.
func (l limits) shift(source, destination string, amount math.Int) {
	if stake, ok := l.tokens[source]; ok {
		l.tokens[source] = stake.Sub(amount)
	}
	if stake, ok := l.tokens[destination]; ok {
		l.tokens[destination] = stake.Add(amount)
	}
	if l.incoming != nil {
		if in, ok := l.incoming[destination]; ok {
			l.incoming[destination] = in.Add(amount)
		} else {
			l.incoming[destination] = amount
		}
	}
}

// readLimits takes validator stake from the gates already read, so the
// ceilings cost no further validator reads.
func (k *Keeper) readLimits(ctx context.Context, g gates, b backing) (limits, error) {
	params, err := k.Params.Get(ctx)
	if err != nil {
		return limits{}, err
	}
	l := limits{
		poolBps: params.MaxValidatorPoolShareBps, networkBps: params.MaxValidatorNetworkShareBps,
		tokens: make(map[string]math.Int, len(g.outside)), reduction: k.staking.PowerReduction(ctx),
	}
	if params.MaxValidatorMovementBps < types.BasisPoints {
		state, err := k.movementState(ctx)
		if err != nil {
			return l, err
		}
		allowance := state.CutoffBonded.MulRaw(int64(params.MaxValidatorMovementBps)).QuoRaw(int64(types.BasisPoints))
		l.flowCap, l.incoming = &allowance, make(map[string]math.Int)
		if err := k.Flows.Walk(ctx, nil, func(operator string, f types.ValidatorFlow) (bool, error) {
			l.incoming[operator] = f.Incoming
			return false, nil
		}); err != nil {
			return l, err
		}
	}
	if !l.active() {
		return l, nil
	}
	if l.bonded, err = k.staking.TotalValidatorPower(ctx); err != nil {
		return l, err
	}
	for operator, outside := range g.outside {
		l.tokens[operator] = outside
	}
	for _, p := range b.positions {
		operator := p.addr.String()
		if outside, ok := l.tokens[operator]; ok {
			l.tokens[operator] = outside.Add(p.tokens)
		}
	}
	return l, nil
}

// networkRoom is the most that may be added to a validator before its share
// of bonded consensus power passes the ceiling. A fresh delegation raises
// the validator and the total together; a redelegation from another bonded
// validator leaves the total unchanged. Both are projected with the chain's
// power conversion. nil means no ceiling.
func (l limits) networkRoom(addr sdk.ValAddress, fresh bool) *math.Int {
	if l.networkBps >= types.BasisPoints {
		return nil
	}
	zero := math.ZeroInt()
	stake, ok := l.tokens[addr.String()]
	if !ok {
		return &zero
	}
	within := func(x math.Int) bool {
		validator := sdk.TokensToConsensusPower(stake.Add(x), l.reduction)
		grown := l.bonded
		if fresh {
			grown = grown.Add(x)
		}
		total := sdk.TokensToConsensusPower(grown, l.reduction)
		return new(big.Int).Mul(big.NewInt(validator), big.NewInt(int64(types.BasisPoints))).
			Cmp(new(big.Int).Mul(big.NewInt(total), big.NewInt(int64(l.networkBps)))) <= 0
	}
	// In base units: (stake + x) / (bonded + x) <= bps / 10000 for a fresh
	// delegation, and (stake + x) / bonded <= bps / 10000 for a redelegation.
	numerator := l.bonded.MulRaw(int64(l.networkBps)).Sub(stake.MulRaw(int64(types.BasisPoints)))
	if !numerator.IsPositive() {
		return &zero
	}
	room := numerator.QuoRaw(int64(types.BasisPoints))
	if fresh {
		room = numerator.QuoRaw(int64(types.BasisPoints - l.networkBps))
	}
	// Rounding to whole power units can put the base-unit bound slightly
	// over. Step back by one power unit until the projection is within.
	for i := 0; i < 8 && room.IsPositive() && !within(room); i++ {
		room = math.MaxInt(room.Sub(l.reduction), zero)
	}
	if !within(room) {
		return &zero
	}
	return &room
}

// ceiling is the largest module delegation the validator may hold when the
// module's stake budget is budget.
func (l limits) ceiling(s slot, budget math.Int, fresh bool) math.Int {
	c := budget
	if l.poolBps < types.BasisPoints {
		c = budget.MulRaw(int64(l.poolBps)).QuoRaw(int64(types.BasisPoints))
	}
	if room := l.networkRoom(s.addr, fresh); room != nil {
		c = math.MinInt(c, s.current.Add(*room))
	}
	return c
}

// headroom is how much more the validator may receive, by fresh delegation
// or by redelegation: what the ceilings leave and, where the per-validator
// movement budget is set, what remains of it. nil means no limit.
func (l limits) headroom(budget math.Int, fresh bool) func(slot) *math.Int {
	if !l.active() {
		return unlimitedHeadroom
	}
	return func(s slot) *math.Int {
		room := l.ceiling(s, budget, fresh).Sub(s.current)
		if l.flowCap != nil {
			left := *l.flowCap
			if in, ok := l.incoming[s.addr.String()]; ok {
				left = left.Sub(in)
			}
			room = math.MinInt(room, left)
		}
		room = math.MaxInt(room, math.ZeroInt())
		return &room
	}
}

// capSlots applies the ceilings to the targets. An amount clipped from one
// validator is shared by weight among the eligible validators that still
// have room, and so on until nothing is clipped or nobody has room. What is
// left is returned as unassigned: that stake stays where it is.
func capSlots(slots []slot, budget math.Int, l limits) math.Int {
	unassigned := math.ZeroInt()
	for i := range slots {
		slots[i].uncapped = slots[i].target
	}
	if !l.active() {
		return unassigned
	}
	ceilings := make([]math.Int, len(slots))
	capped := make([]bool, len(slots))
	for i, s := range slots {
		ceilings[i] = l.ceiling(s, budget, true)
	}
	for {
		excess := math.ZeroInt()
		for i := range slots {
			if slots[i].eligible && !capped[i] && slots[i].target.GT(ceilings[i]) {
				excess = excess.Add(slots[i].target.Sub(ceilings[i]))
				slots[i].target, capped[i] = ceilings[i], true
			}
		}
		if !excess.IsPositive() {
			return unassigned
		}
		var open []int
		for i := range slots {
			if slots[i].eligible && !capped[i] {
				open = append(open, i)
			}
		}
		if len(open) == 0 {
			return excess
		}
		for n, share := range splitByWeight(excess, slots, open) {
			slots[open[n]].target = slots[open[n]].target.Add(share)
		}
	}
}

// splitByWeight divides total among the chosen slots by weight. Whole base
// units left by rounding go to the largest fractional remainder, then to
// the lower validator address.
func splitByWeight(total math.Int, slots []slot, chosen []int) []math.Int {
	out := make([]math.Int, len(chosen))
	sum := new(big.Int)
	for _, i := range chosen {
		sum.Add(sum, new(big.Int).SetUint64(slots[i].weight))
	}
	rems := make([]*big.Int, len(chosen))
	order := make([]int, len(chosen))
	assigned := math.ZeroInt()
	for n, i := range chosen {
		q, r := new(big.Int).QuoRem(new(big.Int).Mul(total.BigInt(), new(big.Int).SetUint64(slots[i].weight)), sum, new(big.Int))
		out[n], rems[n], order[n] = math.NewIntFromBigInt(q), r, n
		assigned = assigned.Add(out[n])
	}
	sort.SliceStable(order, func(a, c int) bool {
		if cmp := rems[order[a]].Cmp(rems[order[c]]); cmp != 0 {
			return cmp > 0
		}
		return bytes.Compare(slots[chosen[order[a]]].addr, slots[chosen[order[c]]].addr) < 0
	})
	for n, left := 0, total.Sub(assigned).Int64(); int64(n) < left; n++ {
		out[order[n%len(order)]] = out[order[n%len(order)]].AddRaw(1)
	}
	return out
}

// plan is the eligible table, the gates and the ceilings read together for
// one operation.
type plan struct {
	eligible []weighted
	gates    gates
	limits   limits
}

// readPlan rechecks eligibility and reads the ceilings from current state.
func (k *Keeper) readPlan(ctx context.Context, epoch types.EpochState, b backing) (plan, error) {
	var p plan
	var err error
	if p.gates, err = k.activeGates(ctx, epoch, b); err != nil {
		return p, err
	}
	if p.eligible, err = k.eligibleWith(ctx, epoch, p.gates); err != nil {
		return p, err
	}
	p.limits, err = k.readLimits(ctx, p.gates, b)
	return p, err
}

// slots are the capped targets for a stake budget, with what the ceilings
// left unassigned.
func (p plan) slots(budget math.Int, b backing) ([]slot, math.Int) {
	slots := buildSlots(budget, p.eligible, b)
	return slots, capSlots(slots, budget, p.limits)
}
