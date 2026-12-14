package keeper_test

import (
	"fmt"
	"math/rand"
	"os"
	"sort"
	"strconv"
	"testing"
	"time"

	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
	"github.com/stretchr/testify/require"

	"github.com/terra-money/core/v2/x/liquidstaking/types"
)

// world drives random operations against the module and judges the outcome
// from x/staking and x/bank alone. It keeps its own history of the stake at
// every validator, so what a slash should cost does not come from the
// module's records.
type world struct {
	t *testing.T
	f *fixture
	r *rand.Rand

	// History by height, taken after everything that happened at it.
	pool   map[int64][]int64 // the module's stake at each validator
	others map[int64][]int64 // the operator's stake at each validator
	power  map[int64][]int64 // whole LUNA a slash is sized from; 0 while jailed
	when   map[int64]time.Time

	jailed, tombstoned []bool
	lastSlash          []int64 // height of each validator's latest slash
	peak               []int64 // the most the module ever held at each validator

	start   int64 // LUNA the users began with
	burned  int64 // LUNA slashes took from the pool and its exits
	donated int64 // LUNA users sent to the rewards account
	refused map[string]int
	slashes struct{ total, exact, unsheltered, short, repeated int }
}

func envInt(name string, fallback int) int {
	if v, err := strconv.Atoi(os.Getenv(name)); err == nil && v > 0 {
		return v
	}
	return fallback
}

// staked reads the module's delegation at v from x/staking.
func (w *world) staked(v validator) int64 {
	d, err := w.f.app.StakingKeeper.GetDelegation(w.f.ctx, w.f.k.DelegatorAddress(), v.addr)
	if err != nil {
		return 0
	}
	val, err := w.f.app.StakingKeeper.GetValidator(w.f.ctx, v.addr)
	require.NoError(w.t, err)
	return val.TokensFromShares(d.Shares).TruncateInt64()
}

func (w *world) stakedTotal() (total int64) {
	for _, v := range w.f.vals {
		total += w.staked(v)
	}
	return total
}

// exiting is the balance of every unbonding entry the module holds.
func (w *world) exiting() (total int64) {
	for _, v := range w.f.vals {
		total += w.f.unbonding(v)
	}
	return total
}

func (w *world) receipts() int64 {
	return w.f.app.BankKeeper.GetSupply(w.f.ctx, receipt).Amount.Int64()
}

// record stores the state of the current height. It runs after the height's
// last operation and before the next block.
func (w *world) record() {
	h := w.f.ctx.BlockHeight()
	n := len(w.f.vals)
	pool, others, power := make([]int64, n), make([]int64, n), make([]int64, n)
	for i, v := range w.f.vals {
		pool[i], others[i] = w.staked(v), w.f.outside(v)
		val, err := w.f.app.StakingKeeper.GetValidator(w.f.ctx, v.addr)
		require.NoError(w.t, err)
		if !val.Jailed {
			power[i] = val.Tokens.Int64() / luna
		}
		if pool[i] > w.peak[i] {
			w.peak[i] = pool[i]
		}
	}
	w.pool[h], w.others[h], w.power[h], w.when[h] = pool, others, power, w.f.ctx.BlockTime()
}

// tx runs an operation as a transaction would: a failure changes nothing.
func (w *world) tx(name string, fn func() error) bool {
	outer := w.f.ctx
	cache, commit := outer.CacheContext()
	w.f.ctx = cache
	err := fn()
	w.f.ctx = outer
	if err != nil {
		w.refused[name]++
		return false
	}
	commit()
	return true
}

// block ends the height and checks what must hold after every block.
func (w *world) block(elapsed time.Duration) {
	w.record()
	backing, supply := w.stakedTotal(), w.receipts()
	w.f.endBlock(elapsed)
	w.check(backing, supply)
}

// check compares the module with x/staking and x/bank. Between slashes a
// share never loses value, beyond the unit a move of stake can round away.
func (w *world) check(backingBefore, supplyBefore int64) {
	f := w.f
	require.False(w.t, f.paused().Paused, f.paused().Reason)
	require.NoError(w.t, f.k.CheckInvariants(f.ctx))
	backing, supply := w.stakedTotal(), w.receipts()
	require.Equal(w.t, backing, f.backing(), "the module's backing is its stake")
	require.Equal(w.t, supply, f.supply(), "the module's supply is the bank's")
	if supplyBefore > 0 && supply > 0 {
		const moved = 64 // uluna the block's moves may round away
		before := math.NewInt(backingBefore - moved).Mul(math.NewInt(supply))
		after := math.NewInt(backing).Mul(math.NewInt(supplyBefore))
		require.True(w.t, after.GTE(before), "a share lost value without a slash: %d/%d to %d/%d",
			backingBefore, supplyBefore, backing, supply)
	}
}

// slash delivers evidence of an infraction by validator i at height, and
// checks what each side paid against the stake the history shows there when
// the slashed power was fixed, at the end of the height before.
func (w *world) slash(i int, height int64, reason stakingtypes.Infraction) {
	f, v := w.f, w.f.vals[i]
	fraction := math.LegacyNewDecWithPrec(1, 2)
	if reason == stakingtypes.Infraction_INFRACTION_DOUBLE_SIGN {
		fraction = math.LegacyNewDecWithPrec(5, 2)
	}
	pool, others, power := w.pool[height-1][i], w.others[height-1][i], w.power[height-1][i]
	owed := fraction.MulInt64(pool).TruncateInt64()
	backing, supply := w.stakedTotal(), w.receipts()
	assets, outside := backing+w.exiting(), f.outside(v)

	_, err := f.app.StakingKeeper.SlashWithInfractionReason(f.ctx, v.cons, height, power, fraction, reason)
	require.NoError(w.t, err)
	if !w.jailed[i] {
		require.NoError(w.t, f.app.StakingKeeper.Jail(f.ctx, v.cons))
		w.jailed[i] = true
	}
	lost, othersLost := assets-(w.stakedTotal()+w.exiting()), outside-f.outside(v)
	w.burned += lost

	var rec types.ChargedInfraction
	for _, c := range f.movement().Charged {
		if c.Validator == v.addr.String() && c.InfractionHeight == height && c.Reason == int32(reason) {
			rec = c
		}
	}
	amount := func(x math.Int) int64 {
		if x.IsNil() {
			return 0
		}
		return x.Int64()
	}
	// A slash is sized from whole LUNA of power, so it can fall short of
	// the fraction by that fraction of one LUNA.
	rounding := fraction.MulInt64(luna).TruncateInt64() + 16
	low, high := owed-rounding, owed+16
	othersHigh := fraction.MulInt64(others).TruncateInt64() + 3
	w.slashes.total++
	exact := true
	if u := amount(rec.Unsheltered); u > 0 {
		// Arrived stake that no other validator could take shares the slash.
		high += fraction.MulInt64(u).TruncateInt64() + 16
		w.slashes.unsheltered++
		exact = false
	}
	if short := amount(rec.Charged) - amount(rec.Burned); short > 0 {
		// The module had too little elsewhere to burn the whole charge.
		low -= short
		w.slashes.short++
		exact = false
	}
	if w.lastSlash[i] >= height {
		// An earlier slash landed after this infraction. x/staking sizes
		// this one from the power before that slash and takes it from
		// what the slash left, so who pays the difference depends on who
		// has since left, as it does for native delegators. Each side
		// can be off by the product of the two fractions, and no more.
		second := fraction.MulInt64(w.peak[i] + others).QuoInt64(20).TruncateInt64()
		high, low, othersHigh = high+second, low-second, othersHigh+second
		w.slashes.repeated++
		exact = false
	}
	if exact {
		w.slashes.exact++
	}
	detail := fmt.Sprintf("validator %d, infraction %d at height %d, %s: pool had %d, owed %d, lost %d; others had %d, lost %d; record %+v; history %v",
		i, height, f.ctx.BlockHeight(), reason, pool, owed, lost, others, othersLost, rec, w.trail(i, height-2))
	require.GreaterOrEqual(w.t, lost, low, detail)
	require.LessOrEqual(w.t, lost, high, detail)
	require.LessOrEqual(w.t, othersLost, othersHigh, "the validator's own delegators paid more than their share: "+detail)
	require.False(w.t, f.paused().Paused, f.paused().Reason+": "+detail)
	require.Equal(w.t, supply, w.receipts(), "a slash changed the receipt supply")
	w.lastSlash[i] = f.ctx.BlockHeight()
	if reason == stakingtypes.Infraction_INFRACTION_DOUBLE_SIGN {
		w.tombstoned[i] = true
	}
}

// trail is validator i's history from a height on: the module's stake, the
// operator's and the power at each height.
func (w *world) trail(i int, from int64) (out []string) {
	for h := from; h <= w.f.ctx.BlockHeight(); h++ {
		if w.pool[h] != nil {
			out = append(out, fmt.Sprintf("%d:%d/%d/%d", h, w.pool[h][i], w.others[h][i], w.power[h][i]))
		}
	}
	return append(out, fmt.Sprintf("now:%d/%d", w.staked(w.f.vals[i]), w.f.outside(w.f.vals[i])))
}

// infractions lists the heights at which validator i could have committed
// an infraction that evidence can still reach. Evidence names a height
// before the block that carries it, and x/evidence slashes for the height
// before that one.
func (w *world) infractions(i int) []int64 {
	now := w.f.ctx.BlockHeight()
	var out []int64
	for h := range w.pool {
		if h+1 < now && w.power[h][i] > 0 && w.f.ctx.BlockTime().Sub(w.when[h]) < 20*24*time.Hour {
			out = append(out, h+1)
		}
	}
	sort.Slice(out, func(a, b int) bool { return out[a] < out[b] })
	return out
}

func (w *world) free() (n int) {
	for i := range w.jailed {
		if !w.jailed[i] {
			n++
		}
	}
	return n
}

func (w *world) step() {
	f, r := w.f, w.r
	user := f.users[r.Intn(len(f.users))]
	switch p := r.Intn(100); {
	case p < 26:
		// Some deposits name a deadline, so their operation records
		// expire.
		amount, deadline := int64(1+r.Intn(40))*luna+int64(r.Intn(luna)), int64(0)
		if r.Intn(3) == 0 {
			deadline = f.ctx.BlockHeight() + int64(r.Intn(4))
		}
		w.tx("deposit", func() error {
			f.ops++
			minted, _, err := f.k.Deposit(f.ctx, user, user, sdk.NewInt64Coin(bond, amount), math.ZeroInt(), deadline, fmt.Sprintf("op-%d", f.ops))
			if err != nil {
				return err
			}
			// A deposit prices with every earlier reward in the price:
			// none waits in the rewards account, and what was minted is
			// worth no more than what was paid.
			require.Zero(f.t, f.bal(f.k.RewardsAddress(), bond), "a deposit priced while rewards waited")
			require.True(f.t, minted.Mul(f.k.Backing(f.ctx)).LTE(math.NewInt(amount).Mul(f.k.Supply(f.ctx).Amount)),
				"a deposit of %d minted %s shares, worth more than it paid", amount, minted)
			return nil
		})
	case p < 40:
		if held := f.bal(user, receipt); held > 0 {
			shares := 1 + r.Int63n(held)
			recipient := f.users[r.Intn(len(f.users))]
			w.tx("redeem", func() error {
				_, err := f.k.Redeem(f.ctx, user, recipient, math.NewInt(shares))
				return err
			})
		}
	case p < 45:
		if rec, ok := f.records(f.openBatch().Id)[user.String()]; ok && rec.Shares.IsPositive() {
			shares := 1 + r.Int63n(rec.Shares.Int64())
			w.tx("cancel", func() error { return f.k.CancelRedeem(f.ctx, user, math.NewInt(shares)) })
		}
	case p < 54:
		if open := f.openBatch().Id; open > 1 {
			batch := 1 + uint64(r.Int63n(int64(open-1)))
			w.tx("claim", func() error {
				_, err := f.k.Claim(f.ctx, batch, []sdk.AccAddress{user})
				return err
			})
		}
	case p < 61:
		weights := make([]uint64, len(f.vals))
		for i := range weights {
			weights[i] = uint64(r.Intn(4))
		}
		weights[r.Intn(len(weights))]++
		w.tx("revision", func() error {
			e := f.epoch()
			latest := e.ActiveRevision
			if err := f.k.Revisions.Walk(f.ctx, nil, func(v uint64, _ types.PolicyRevision) (bool, error) {
				if v > latest {
					latest = v
				}
				return false, nil
			}); err != nil {
				return err
			}
			rev := types.PolicyRevision{Version: latest + 1, FirstEpoch: e.Number + 1}
			for i, weight := range weights {
				if weight > 0 {
					rev.Weights = append(rev.Weights, types.ValidatorWeight{Validator: f.vals[i].addr.String(), Weight: weight})
				}
			}
			return f.k.SchedulePolicyRevision(f.ctx, rev)
		})
	case p < 68:
		// Downtime: x/slashing slashes for the height two before the
		// block it acts in. Here that block is the one about to begin.
		i := r.Intn(len(f.vals))
		height := f.ctx.BlockHeight() - 1
		if !w.jailed[i] && w.free() > 1 && w.power[height-1] != nil && w.power[height-1][i] > 0 {
			w.slash(i, height, stakingtypes.Infraction_INFRACTION_DOWNTIME)
		}
	case p < 73:
		// A double-sign whose evidence arrives at any time afterwards,
		// also once the validator is jailed for something else.
		i := r.Intn(len(f.vals))
		heights := w.infractions(i)
		tombstones := 0
		for _, dead := range w.tombstoned {
			if dead {
				tombstones++
			}
		}
		if !w.tombstoned[i] && len(heights) > 0 && tombstones < 2 && (w.jailed[i] || w.free() > 1) {
			w.slash(i, heights[r.Intn(len(heights))], stakingtypes.Infraction_INFRACTION_DOUBLE_SIGN)
		}
	case p < 78:
		i := r.Intn(len(f.vals))
		if w.jailed[i] && !w.tombstoned[i] {
			require.NoError(w.t, f.app.StakingKeeper.Unjail(f.ctx, f.vals[i].cons))
			w.jailed[i] = false
		}
	case p < 82:
		gift := int64(1 + r.Intn(5*luna))
		f.sendToRewards(user, gift)
		w.donated += gift
	case p < 85:
		if held := f.bal(user, receipt); held > 0 {
			to := f.users[r.Intn(len(f.users))]
			amount := sdk.NewCoins(sdk.NewInt64Coin(receipt, 1+r.Int63n(held)))
			w.tx("transfer", func() error { return f.app.BankKeeper.SendCoins(f.ctx, user, to, amount) })
		}
	case p < 89:
		f.setParams(func(p *types.Params) {
			switch r.Intn(6) {
			case 5:
				p.OperationRetentionBlocks = []uint64{1, 20, 100_800}[r.Intn(3)]
			case 0:
				p.MovementPageSize = []uint32{0, 1, 2, 8}[r.Intn(4)]
			case 1:
				p.MaxDepositTargets = []uint32{1, 2, 4}[r.Intn(3)]
			case 2:
				p.MovementDeadbandBps = []uint32{0, 50, 500}[r.Intn(3)]
			case 3:
				p.ModuleRedelegationCooldown = []time.Duration{0, time.Hour, 3 * 24 * time.Hour}[r.Intn(3)]
			case 4:
				p.AllocationPageSize = []uint32{1, 2, 256}[r.Intn(3)]
			}
		})
	case p < 93:
		// Governance adds or removes one or two validators. The message
		// is refused when a validator is already on the roster, is not on
		// it, or is the last one.
		picked := []int{r.Intn(len(f.vals))}
		if other := r.Intn(len(f.vals)); other != picked[0] && r.Intn(2) == 0 {
			picked = append(picked, other)
		}
		if r.Intn(2) == 0 {
			var added []types.ValidatorWeight
			for _, i := range picked {
				added = append(added, types.ValidatorWeight{Validator: f.vals[i].addr.String(), Weight: uint64(1 + r.Intn(3))})
			}
			w.tx("add", func() error { _, err := f.k.AddValidators(f.ctx, added); return err })
		} else {
			var removed []string
			for _, i := range picked {
				removed = append(removed, f.vals[i].addr.String())
			}
			w.tx("remove", func() error { _, err := f.k.RemoveValidators(f.ctx, removed); return err })
		}
	case p < 96:
		// Governance switches deposits off or on.
		enabled := r.Intn(3) > 0
		w.tx("switch", func() error { return f.k.SetIssuance(f.ctx, types.IssuanceParams{Enabled: enabled}) })
	}
	// Most blocks follow closely. Some come hours later, and a few after a
	// halt that spans more than one epoch.
	var elapsed time.Duration
	switch p := r.Intn(100); {
	case p < 70:
		elapsed = time.Duration(5+r.Intn(600)) * time.Second
	case p < 95:
		elapsed = time.Duration(1+r.Intn(8)) * time.Hour
	default:
		elapsed = time.Duration(1+r.Intn(4)) * 24 * time.Hour
	}
	w.block(elapsed)
}

// unwind has every holder leave. Every batch must become claimable and pay
// what it recorded, and all the LUNA the users brought must be back with
// them, less what the slashes burned.
func (w *world) unwind() {
	f := w.f
	for i := range f.vals {
		if w.jailed[i] && !w.tombstoned[i] {
			require.NoError(w.t, f.app.StakingKeeper.Unjail(f.ctx, f.vals[i].cons))
			w.jailed[i] = false
		}
	}
	f.setParams(func(p *types.Params) { p.AllocationPageSize = 256 })
	w.block(time.Minute)
	for _, user := range f.users {
		if held := f.bal(user, receipt); held > 0 {
			_, err := f.k.Redeem(f.ctx, user, user, math.NewInt(held))
			require.NoError(w.t, err)
		}
	}
	settled := func() bool {
		if _, pending := f.allocation(); pending {
			return false
		}
		open := f.openBatch()
		if open.Shares.IsPositive() {
			return false
		}
		for id := uint64(1); id < open.Id; id++ {
			if f.batch(id).Status != types.BATCH_STATUS_CLAIMABLE {
				return false
			}
		}
		return true
	}
	for epochs := 0; !settled(); epochs++ {
		require.Less(w.t, epochs, 60, "the exits did not finish: open batch %+v", f.openBatch())
		before := f.epoch()
		w.block(before.NextBoundary.Sub(f.ctx.BlockTime()))
		require.Equal(w.t, before.Number+1, f.epoch().Number, "the boundary did not run")
		w.block(time.Minute)
	}

	open := f.openBatch().Id
	for id := uint64(1); id < open; id++ {
		records := f.records(id)
		recipients := make([]sdk.AccAddress, 0, len(records))
		for _, rec := range records {
			if !rec.Paid {
				recipients = append(recipients, sdk.MustAccAddressFromBech32(rec.Recipient))
			}
		}
		if len(recipients) > 0 {
			sort.Slice(recipients, func(a, b int) bool { return string(recipients[a]) < string(recipients[b]) })
			_, err := f.k.Claim(f.ctx, id, recipients)
			require.NoError(w.t, err, "batch %d", id)
		}
		b := f.batch(id)
		require.True(w.t, b.Proceeds.LTE(b.Principal), "batch %d was paid more than it unbonded", id)
		unpaid := b.Proceeds.Sub(b.Paid).Int64()
		require.GreaterOrEqual(w.t, unpaid, int64(0), "batch %d paid more than its proceeds", id)
		require.LessOrEqual(w.t, unpaid, int64(len(records)), "batch %d kept more than rounding", id)
	}
	w.block(time.Minute)

	params, err := f.k.Params.Get(f.ctx)
	require.NoError(w.t, err)
	require.Equal(w.t, params.MinLockedShares.Int64(), w.receipts(), "only the locked shares remain")
	require.Zero(w.t, w.exiting())
	users := int64(0)
	for _, user := range f.users {
		require.Zero(w.t, f.bal(user, receipt))
		users += f.bal(user, bond)
	}
	left := w.stakedTotal() + f.bal(f.k.DelegatorAddress(), bond) + f.bal(f.k.RewardsAddress(), bond) + f.bal(f.k.ClaimsAddress(), bond)
	// Each delegation's value is rounded down to a whole unit, so the sum
	// can drift by a unit per position and operation.
	require.InDelta(w.t, w.start-w.burned, users+left, 2_000, "LUNA was created or lost: users %d, left in the module %d, burned %d", users, left, w.burned)
	// What stays behind backs the locked shares: their first value,
	// rounding, and whatever was donated while few other shares existed.
	// Holders as a whole lost nothing but the slashes and their own gifts.
	require.LessOrEqual(w.t, left, w.donated+luna/10, "LUNA stayed in the module after every holder left: staked %d, rewards %d, claims %d, donated %d",
		w.stakedTotal(), f.bal(f.k.RewardsAddress(), bond), f.bal(f.k.ClaimsAddress(), bond), w.donated)
}

// Random sequences of deposits, exits, cancellations, claims, transfers,
// policy revisions, roster additions and removals, the deposit switch,
// parameter changes, donations, halts, downtime slashes,
// delayed double-sign evidence and unjailing. After every block the module
// must agree with x/staking and x/bank and a share must not have lost
// value. Every slash must cost the pool the slash fraction of what it held
// when the slashed power was fixed, and the validator's own delegators no
// more than their share. At the end every holder leaves and the LUNA must
// add up.
//
// LIQUIDSTAKING_FUZZ_SEEDS and LIQUIDSTAKING_FUZZ_STEPS widen the run.
func TestAdversarialSequences(t *testing.T) {
	seeds, steps := envInt("LIQUIDSTAKING_FUZZ_SEEDS", 24), envInt("LIQUIDSTAKING_FUZZ_STEPS", 160)
	first := int64(envInt("LIQUIDSTAKING_FUZZ_FIRST_SEED", 1))
	for seed := first; seed < first+int64(seeds); seed++ {
		t.Run(fmt.Sprint("seed ", seed), func(t *testing.T) {
			r := rand.New(rand.NewSource(seed))
			f := newFixture(t, 5, 10*luna, moving(func(p *types.Params) {
				p.MovementPageSize, p.MaxEpochMintBps = 2, 0
				p.ModuleRedelegationCooldown = []time.Duration{0, time.Hour}[r.Intn(2)]
			}))
			n := len(f.vals)
			w := &world{
				t: t, f: f, r: r,
				pool: map[int64][]int64{}, others: map[int64][]int64{}, power: map[int64][]int64{}, when: map[int64]time.Time{},
				jailed: make([]bool, n), tombstoned: make([]bool, n), lastSlash: make([]int64, n), peak: make([]int64, n),
				refused: map[string]int{},
			}
			for _, user := range f.users {
				require.NoError(t, f.s.FundAcc(user, sdk.NewCoins(sdk.NewInt64Coin(bond, 10_000*luna))))
				w.start += f.bal(user, bond)
			}
			w.record()
			f.activate(1, 1, 1, 1, 1)
			f.mustDeposit(f.users[0], 50*luna)
			for step := 0; step < steps; step++ {
				w.step()
				if step%16 == 0 {
					f.stakingSound()
				}
			}
			f.stakingSound()
			w.unwind()
			f.stakingSound()
			t.Logf("%d blocks, %d batches; slashes %+v; burned %d; refused %v",
				f.ctx.BlockHeight(), f.openBatch().Id-1, w.slashes, w.burned, w.refused)
		})
	}
}
