package keeper_test

import (
	"fmt"
	"testing"
	"time"

	"cosmossdk.io/collections"
	"cosmossdk.io/math"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
	"github.com/stretchr/testify/require"

	"github.com/terra-money/core/v2/x/liquidstaking/types"
)

// metered runs fn under a fresh gas meter and returns the gas it used and
// how long it took.
func (f *fixture) metered(fn func(ctx sdk.Context)) (uint64, time.Duration) {
	meter := storetypes.NewInfiniteGasMeter()
	ctx := f.ctx.WithGasMeter(meter)
	start := time.Now()
	fn(ctx)
	return meter.GasConsumed(), time.Since(start)
}

// The module does three kinds of work in a block that no transaction pays
// for: a page of redelegations, a page of a closed batch's records, and the
// settlement of a slash. Each is bounded by governed limits, not by what
// users or an attacker queued. This measures each at its limit, for a
// roster of 32 and of 100 validators, against the 100,000,000 block gas
// limit. A slash runs in begin block, outside any gas meter, so its figure
// is a measure of work and not a cap.
func TestWorkInsideABlockIsBounded(t *testing.T) {
	const blockGas = 100_000_000
	for _, n := range []int{32, 100} {
		t.Run(fmt.Sprint(n, " validators"), func(t *testing.T) {
			f := newFixture(t, n, 10*luna, moving(func(p *types.Params) {
				p.MaxTrackedValidators, p.MovementPageSize, p.ModuleRedelegationCooldown = uint32(n), 8, 0
				p.MaxEpochMintBps, p.MaxEpochMintFloor = 0, math.NewInt(1_000_000*luna)
				p.MaxDepartedEntries, p.AllocationPageSize = 1_024, 256
			}))
			user := f.users[0]
			require.NoError(t, f.s.FundAcc(user, sdk.NewCoins(sdk.NewInt64Coin(bond, 100_000*luna))))
			equal := make([]uint64, n)
			for i := range equal {
				equal[i] = 2
			}
			f.activate(equal...)
			for i := 0; i < n; i++ {
				f.mustDeposit(user, 10*luna)
			}
			f.endBlock(time.Minute)
			infraction := f.ctx.BlockHeight() // every validator holds 10
			f.endBlock(time.Minute)

			// A page of eight redelegations: the first validator takes
			// stake from the others.
			a := f.vals[0]
			tilted := append([]uint64(nil), equal...)
			tilted[0] = uint64(n)
			f.schedule(tilted...)
			f.boundary()
			require.GreaterOrEqual(t, len(f.movement().Movement.Moves), 8)
			f.ctx = f.ctx.WithBlockHeight(f.ctx.BlockHeight() + 1).WithBlockTime(f.ctx.BlockTime().Add(time.Minute))
			pageGas, pageTime := f.metered(func(ctx sdk.Context) { require.NoError(t, f.k.MovementPage(ctx)) })
			require.EqualValues(t, 8, f.movement().Movement.Cursor)
			f.pages()
			arrived := f.held(a) - 10*luna
			require.Positive(t, arrived)

			// The per-block invariant check.
			checkGas, checkTime := f.metered(func(ctx sdk.Context) {
				cache, _ := ctx.CacheContext()
				require.NoError(t, f.k.CheckInvariants(cache))
			})

			// Two slashes at the limits. Both validators carry the limit
			// of departed entries. At the first the entries are tiny and
			// its arrived stake is moved away, to max_deposit_targets
			// validators and no more although every other one is below its
			// target. At the second the entries are large and their charge
			// is burned at every other validator.
			seed := func(v validator, each int64) {
				total := math.ZeroInt()
				for i := int64(0); i < 1_024; i++ {
					height, amount := infraction+1+i%3, math.NewInt(each)
					require.NoError(t, f.k.Departed.Set(f.ctx, collections.Join(v.addr.String(), collections.Join(height, uint64(1_000+i))), types.DepartedEntry{
						Validator: v.addr.String(), CreationHeight: height, Sequence: uint64(1_000 + i), CreationTime: f.ctx.BlockTime(),
						InitialBalance: amount, RemainingBalance: amount, ExpiryTime: f.ctx.BlockTime().Add(unbonding),
					}))
					total = total.Add(amount)
				}
				acc, err := f.k.Accounting.Get(f.ctx)
				require.NoError(t, err)
				acc.DepartedStake = acc.DepartedStake.Add(total)
				require.NoError(t, f.k.Accounting.Set(f.ctx, acc))
			}
			// slash returns the settlement record and how many other
			// validators' positions the slash changed.
			slash := func(v validator) (types.ChargedInfraction, int, uint64, time.Duration) {
				before := make([]int64, n)
				for i, o := range f.vals {
					before[i] = f.held(o)
				}
				var slashErr error
				gas, took := f.metered(func(ctx sdk.Context) {
					_, slashErr = f.app.StakingKeeper.SlashWithInfractionReason(
						ctx, v.cons, infraction, 20, math.LegacyMustNewDecFromStr("0.05"), stakingtypes.Infraction_INFRACTION_DOUBLE_SIGN)
				})
				require.NoError(t, slashErr)
				require.False(t, f.paused().Paused, f.paused().Reason)
				var record types.ChargedInfraction
				for _, c := range f.movement().Charged {
					if c.Validator == v.addr.String() {
						record = c
					}
				}
				touched := 0
				for i, o := range f.vals {
					if o.addr.String() != v.addr.String() && f.held(o) != before[i] {
						touched++
					}
				}
				return record, touched, gas, took
			}
			f.schedule(equal...)
			f.boundary() // every other validator is below its target again
			seed(a, 1)
			sheltered, moves, shelterGas, shelterTime := slash(a)
			require.True(t, sheltered.Sheltered.IsPositive(), "%+v", sheltered)
			require.Equal(t, 4, moves, "the arrived stake went to max_deposit_targets validators")
			require.InDelta(t, sheltered.Arrived.Int64()-1_024, sheltered.Sheltered.Int64(), 8, "all of it, less what the entries cancel")
			require.True(t, sheltered.Unsheltered.IsZero())

			b := f.vals[1]
			seed(b, int64(n)*10*luna*20/1_024)
			burned, burns, burnGas, burnTime := slash(b)
			require.True(t, burned.Burned.IsPositive(), "%+v", burned)
			require.GreaterOrEqual(t, burns, n*9/10, "the charge was burned at nearly every other validator")

			t.Logf("%d validators: movement page of 8: %d gas (%s); invariant check: %d gas (%s); "+
				"slash with 1,024 entries and %d shelter moves: %d gas (%s); slash with 1,024 entries and %d burns: %d gas (%s)",
				n, pageGas, pageTime, checkGas, checkTime, moves, shelterGas, shelterTime, burns, burnGas, burnTime)
			require.Less(t, pageGas, uint64(blockGas/10))
			require.Less(t, checkGas, uint64(blockGas/10))
			require.Less(t, shelterGas, uint64(blockGas))
			require.Less(t, burnGas, uint64(blockGas))
			f.endBlock(time.Minute)
			f.stakingSound()
		})
	}
}

// A page of 256 records of a partial close, every one of which is rewritten
// and carried, stays far inside the step's gas, and the close itself costs
// the same whether the batch has ten records or ten thousand.
func TestAllocationPageCost(t *testing.T) {
	closeGas := map[int]uint64{}
	for _, records := range []int{10, 3_000} {
		f := newFixture(t, 2, 1_000_000*luna, func(p *types.Params) {
			p.MaxEpochMintBps, p.MaxEpochMintFloor = 0, math.NewInt(1_000_000*luna)
		})
		alice := f.users[0]
		require.NoError(t, f.s.FundAcc(alice, sdk.NewCoins(sdk.NewInt64Coin(bond, 100_000*luna))))
		f.activate(1, 4)
		f.mustDeposit(alice, 8_010*luna)
		f.mustDeposit(alice, 2_000*luna)
		f.redeem(alice, 10*luna)
		f.boundary()
		sp, err := f.app.StakingKeeper.GetParams(f.ctx)
		require.NoError(t, err)
		sp.MaxEntries = 1 // the next close is partial
		require.NoError(t, f.app.StakingKeeper.SetParams(f.ctx, sp))
		for i := 0; i < records; i++ {
			recipient := sdk.AccAddress(fmt.Sprintf("r%019d", i))
			_, err := f.k.Redeem(f.ctx, alice, recipient, math.NewInt(luna+int64(i)))
			require.NoError(t, err)
		}
		report := f.boundary()
		require.True(t, stepOK(t, report, types.StepClose), stepReason(report, types.StepClose))
		for _, s := range report.Steps {
			if s.Step == types.StepClose {
				closeGas[records] = s.GasUsed
			}
		}
		progress, pending := f.allocation()
		if records <= 256 {
			require.False(t, pending)
			continue
		}
		require.True(t, pending)
		require.EqualValues(t, 256, progress.Records)
		pageGas, pageTime := f.metered(func(ctx sdk.Context) { require.NoError(t, f.k.AllocatePage(ctx, 256)) })
		t.Logf("allocation page of 256 records: %d gas (%s); close step with %d records: %d gas, with 10: %d gas",
			pageGas, pageTime, records, closeGas[records], closeGas[10])
		require.Less(t, pageGas, uint64(10_000_000))
		blocks := 0
		for ; pending; _, pending = f.allocation() {
			f.endBlock(time.Second)
			blocks++
		}
		require.Equal(t, (records-512+255)/256, blocks)
	}
	require.InDelta(t, closeGas[10], closeGas[3_000], 20_000, "the close does not depend on the number of records")
}
