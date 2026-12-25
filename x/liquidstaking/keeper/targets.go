package keeper

import (
	"bytes"
	"context"
	"fmt"
	"math/big"
	"sort"

	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"

	"github.com/terra-money/core/v2/x/liquidstaking/types"
)

// weighted is one eligible validator and its weight under the active policy.
type weighted struct {
	addr   sdk.ValAddress
	weight uint64
}

// slot is one validator's position against its target.
type slot struct {
	addr     sdk.ValAddress
	eligible bool
	weight   uint64
	current  math.Int
	target   math.Int
	// uncapped is the target by weight alone, before the ceilings.
	uncapped math.Int
}

func (s slot) deficit() math.Int { return s.target.Sub(s.current) }
func (s slot) surplus() math.Int { return s.current.Sub(s.target) }

// gates is what a validator must pass, besides holding weight, to receive
// stake: its status, the revision's commission ceiling and its rank among
// the candidates native staking would order by outside stake.
type gates struct {
	ceiling    math.LegacyDec
	hasCeiling bool
	// size is the active-set size, x/staking's max_validators.
	size int
	// rank is each candidate's place from 1; a validator that is jailed or
	// has no consensus power outside the module is absent. outside is every
	// validator's tokens less the module's delegation. Both are keyed by
	// operator address.
	rank    map[string]int
	outside map[string]math.Int
}

// readGates ranks every validator by outside stake: its tokens minus the
// value of this module's delegation. Candidates and ties follow x/staking:
// unjailed validators with nonzero consensus power, ordered by power and
// then by operator address bytes.
func (k *Keeper) readGates(ctx context.Context, revision types.PolicyRevision, b backing) (gates, error) {
	g := gates{rank: make(map[string]int), outside: make(map[string]math.Int)}
	g.ceiling, g.hasCeiling = revision.CommissionCeiling()
	size, err := k.staking.MaxValidators(ctx)
	if err != nil {
		return g, err
	}
	g.size = int(size)
	held := make(map[string]math.Int, len(b.positions))
	for _, p := range b.positions {
		held[p.addr.String()] = p.tokens
	}
	validators, err := k.staking.GetAllValidators(ctx)
	if err != nil {
		return g, err
	}
	reduction := k.staking.PowerReduction(ctx)
	type candidate struct {
		operator string
		addr     sdk.ValAddress
		power    int64
	}
	candidates := make([]candidate, 0, len(validators))
	for _, v := range validators {
		stake := v.Tokens
		if own, ok := held[v.OperatorAddress]; ok {
			stake = math.MaxInt(stake.Sub(own), math.ZeroInt())
		}
		g.outside[v.OperatorAddress] = stake
		power := sdk.TokensToConsensusPower(stake, reduction)
		if v.Jailed || power == 0 {
			continue
		}
		addr, err := sdk.ValAddressFromBech32(v.OperatorAddress)
		if err != nil {
			return g, err
		}
		candidates = append(candidates, candidate{operator: v.OperatorAddress, addr: addr, power: power})
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].power != candidates[j].power {
			return candidates[i].power > candidates[j].power
		}
		return bytes.Compare(candidates[i].addr, candidates[j].addr) < 0
	})
	for i, c := range candidates {
		g.rank[c.operator] = i + 1
	}
	return g, nil
}

// refuse says why a validator may not receive stake, or returns "" when it
// may. limit is the lowest outside-stake rank accepted.
func (g gates) refuse(v stakingtypes.Validator, limit int) string {
	switch rank, ranked := g.rank[v.OperatorAddress]; {
	case v.IsJailed():
		return "jailed"
	case !v.IsBonded():
		return "not bonded"
	case v.InvalidExRate():
		return "invalid exchange rate"
	case g.hasCeiling && v.Commission.Rate.GT(g.ceiling):
		return fmt.Sprintf("commission %s is above the ceiling %s", v.Commission.Rate, g.ceiling)
	case !ranked:
		return "no consensus power outside the module"
	case rank > limit:
		return fmt.Sprintf("ranks %d by outside stake; the limit is %d", rank, limit)
	}
	return ""
}

// activeGates reads the gates of the revision in force.
func (k *Keeper) activeGates(ctx context.Context, epoch types.EpochState, b backing) (gates, error) {
	var revision types.PolicyRevision
	if epoch.ActiveRevision != 0 {
		var err error
		if revision, err = k.Revisions.Get(ctx, epoch.ActiveRevision); err != nil {
			return gates{}, err
		}
	}
	return k.readGates(ctx, revision, b)
}

// eligibleWith rechecks the table fixed at the epoch cutoff against current
// validator status, commission and outside-stake rank. A validator with a
// target stays eligible while it ranks within the active-set size. The
// check precedes every incoming delegation.
func (k *Keeper) eligibleWith(ctx context.Context, epoch types.EpochState, g gates) ([]weighted, error) {
	out := make([]weighted, 0, len(epoch.Eligible))
	for _, w := range epoch.Eligible {
		addr, err := sdk.ValAddressFromBech32(w.Validator)
		if err != nil {
			return nil, err
		}
		v, err := k.staking.GetValidator(ctx, addr)
		if err != nil || w.Weight == 0 || g.refuse(v, g.size) != "" {
			continue
		}
		out = append(out, weighted{addr: addr, weight: w.Weight})
	}
	sort.Slice(out, func(i, j int) bool { return bytes.Compare(out[i].addr, out[j].addr) < 0 })
	return out, nil
}

// buildSlots computes each eligible validator's target as its share of total
// by weight. Whole base units left by rounding go to the largest fractional
// remainder, then to the lower validator address. A position without a
// target appears with a zero target.
func buildSlots(total math.Int, eligible []weighted, b backing) []slot {
	slots := make([]slot, 0, len(eligible)+len(b.positions))
	index := make(map[string]int, len(eligible))
	sum := new(big.Int)
	for _, e := range eligible {
		sum.Add(sum, new(big.Int).SetUint64(e.weight))
	}
	type remainder struct {
		i   int
		rem *big.Int
	}
	rems := make([]remainder, 0, len(eligible))
	assigned := math.ZeroInt()
	for _, e := range eligible {
		target := math.ZeroInt()
		rem := new(big.Int)
		if sum.Sign() > 0 && total.IsPositive() {
			n := new(big.Int).Mul(total.BigInt(), new(big.Int).SetUint64(e.weight))
			q, r := new(big.Int).QuoRem(n, sum, new(big.Int))
			target, rem = math.NewIntFromBigInt(q), r
		}
		index[string(e.addr)] = len(slots)
		rems = append(rems, remainder{i: len(slots), rem: rem})
		slots = append(slots, slot{addr: e.addr, eligible: true, weight: e.weight, current: math.ZeroInt(), target: target})
		assigned = assigned.Add(target)
	}
	if total.IsPositive() && len(rems) > 0 {
		sort.SliceStable(rems, func(a, c int) bool {
			if cmp := rems[a].rem.Cmp(rems[c].rem); cmp != 0 {
				return cmp > 0
			}
			return bytes.Compare(slots[rems[a].i].addr, slots[rems[c].i].addr) < 0
		})
		left := total.Sub(assigned).Int64()
		for n := int64(0); n < left; n++ {
			i := rems[int(n)%len(rems)].i
			slots[i].target = slots[i].target.AddRaw(1)
		}
	}
	for _, p := range b.positions {
		if i, ok := index[string(p.addr)]; ok {
			slots[i].current = p.tokens
			continue
		}
		slots = append(slots, slot{addr: p.addr, current: p.tokens, target: math.ZeroInt()})
	}
	return slots
}

// allocation is an amount destined for one validator.
type allocation struct {
	addr   sdk.ValAddress
	amount math.Int
}

// byDeficit orders eligible slots by deficit, largest first, then address.
func byDeficit(slots []slot) []slot {
	out := make([]slot, 0, len(slots))
	for _, s := range slots {
		if s.eligible {
			out = append(out, s)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if cmp := out[i].deficit().BigInt().Cmp(out[j].deficit().BigInt()); cmp != 0 {
			return cmp > 0
		}
		return bytes.Compare(out[i].addr, out[j].addr) < 0
	})
	return out
}

// planDeposit sends the whole amount to the eligible validator with the
// largest deficit. When that validator's headroom is smaller it continues
// in deficit order across at most maxTargets validators, and it refuses the
// deposit when their combined headroom is insufficient.
//
// Headroom comes from the per-validator caps of the allocation policy. This
// revision of the module has no caps yet, so headroom is unlimited and one
// validator always takes the deposit.
func planDeposit(amount math.Int, slots []slot, maxTargets uint32, headroom func(slot) *math.Int) ([]allocation, error) {
	ordered := byDeficit(slots)
	if len(ordered) == 0 {
		return nil, types.ErrNoEligible
	}
	var plan []allocation
	left := amount
	for i, s := range ordered {
		if uint32(i) >= maxTargets || !left.IsPositive() {
			break
		}
		take := left
		if room := headroom(s); room != nil {
			take = math.MinInt(take, *room)
		}
		if !take.IsPositive() {
			continue
		}
		plan = append(plan, allocation{addr: s.addr, amount: take})
		left = left.Sub(take)
	}
	if left.IsPositive() {
		return nil, types.ErrHeadroom.Wrapf("%s of the amount has no validator within %d targets", left, maxTargets)
	}
	return plan, nil
}

// planCompound spreads a settlement's rewards over the largest deficits,
// giving each validator no more than its deficit and its headroom. Anything
// left by rounding goes to validators that still have headroom, in the same
// order. What no eligible validator can accept is returned and stays in the
// rewards account for a later settlement. With no eligible validator at all
// there is no plan and ErrNoEligible is returned, which fails the boundary's
// settlement. The next deposit runs it again before it prices, once a
// validator is eligible again.
func planCompound(amount math.Int, slots []slot, headroom func(slot) *math.Int) ([]allocation, math.Int, error) {
	ordered := byDeficit(slots)
	if len(ordered) == 0 {
		return nil, amount, types.ErrNoEligible
	}
	taken := make([]math.Int, len(ordered))
	left := amount
	give := func(i int, limit math.Int) {
		take := math.MinInt(left, limit)
		if room := headroom(ordered[i]); room != nil {
			take = math.MinInt(take, room.Sub(taken[i]))
		}
		if take.IsPositive() {
			taken[i], left = taken[i].Add(take), left.Sub(take)
		}
	}
	for i := range ordered {
		taken[i] = math.ZeroInt()
		give(i, ordered[i].deficit())
	}
	for i := range ordered {
		give(i, left)
	}
	var plan []allocation
	for i, s := range ordered {
		if taken[i].IsPositive() {
			plan = append(plan, allocation{addr: s.addr, amount: taken[i]})
		}
	}
	return plan, left, nil
}

func unlimitedHeadroom(slot) *math.Int { return nil }
