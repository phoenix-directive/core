package keeper_test

import (
	"testing"
	"time"

	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"
	"github.com/stretchr/testify/require"

	"github.com/terra-money/core/v2/x/liquidstaking/keeper"
	"github.com/terra-money/core/v2/x/liquidstaking/types"
)

func weight(v validator, w uint64) types.ValidatorWeight {
	return types.ValidatorWeight{Validator: v.addr.String(), Weight: w}
}

// Governance changes the roster by adding and removing validators, several
// at a time. Each message schedules the newest roster with the change for
// the next epoch, and the module then moves the stake to the new targets.
func TestGovernanceAddsAndRemovesValidators(t *testing.T) {
	f := newFixture(t, 4, 10_000_000, moving(func(p *types.Params) { p.ModuleRedelegationCooldown = 0 }))
	a, b, c, d := f.vals[0], f.vals[1], f.vals[2], f.vals[3]
	msgs := keeper.NewMsgServerImpl(f.k)
	authority := f.k.Authority()
	settle := func() {
		f.boundary()
		f.pages()
		f.endBlock(time.Minute)
	}
	f.activate(1, 1, 0, 0)
	f.mustDeposit(f.users[0], 30*luna)
	settle()
	require.EqualValues(t, 15*luna, f.held(a))
	require.EqualValues(t, 15*luna, f.held(b))

	// Two validators join with different weights: 1, 1, 1 and 2 of 5.
	next := f.epoch().Number + 1
	added, err := msgs.AddValidator(f.ctx, &types.MsgAddValidator{
		Authority: authority, Validators: []types.ValidatorWeight{weight(c, 1), weight(d, 2)},
	})
	require.NoError(t, err)
	require.EqualValues(t, 2, added.Version)
	require.Equal(t, next, added.FirstEpoch)
	require.EqualValues(t, 15*luna, f.held(a), "nothing moves before the epoch the revision names")
	settle()
	require.EqualValues(t, 2, f.epoch().ActiveRevision)
	for v, want := range map[*validator]int64{&a: 6 * luna, &b: 6 * luna, &c: 6 * luna, &d: 12 * luna} {
		require.InDelta(t, want, f.held(*v), 2)
	}

	// Two validators leave. What they held goes to the two that stay, 1 to 2.
	removed, err := msgs.RemoveValidator(f.ctx, &types.MsgRemoveValidator{
		Authority: authority, Validators: []string{a.addr.String(), b.addr.String()},
	})
	require.NoError(t, err)
	require.EqualValues(t, 3, removed.Version)
	settle()
	require.Zero(t, f.held(a))
	require.Zero(t, f.held(b))
	require.InDelta(t, 10*luna, f.held(c), 2)
	require.InDelta(t, 20*luna, f.held(d), 2)

	// A weight changes by removing a validator and adding it again. Both
	// messages of one proposal name the same epoch, so only the roster
	// after the second takes effect and the stake moves once.
	_, err = msgs.RemoveValidator(f.ctx, &types.MsgRemoveValidator{Authority: authority, Validators: []string{d.addr.String()}})
	require.NoError(t, err)
	again, err := msgs.AddValidator(f.ctx, &types.MsgAddValidator{Authority: authority, Validators: []types.ValidatorWeight{weight(d, 1)}})
	require.NoError(t, err)
	require.EqualValues(t, 5, again.Version)
	settle()
	require.EqualValues(t, 5, f.epoch().ActiveRevision)
	require.InDelta(t, 15*luna, f.held(c), 2)
	require.InDelta(t, 15*luna, f.held(d), 2)
	require.EqualValues(t, 30*luna, f.backing())
	f.stakingSound()

	// An edit is made to the newest roster, and takes effect with it.
	later := f.epoch().Number + 5
	require.NoError(t, f.k.SchedulePolicyRevision(f.ctx, types.PolicyRevision{
		Version: 6, FirstEpoch: later, Weights: []types.ValidatorWeight{weight(c, 1), weight(d, 3)},
	}))
	onTop, err := msgs.AddValidator(f.ctx, &types.MsgAddValidator{Authority: authority, Validators: []types.ValidatorWeight{weight(a, 1)}})
	require.NoError(t, err)
	require.EqualValues(t, 7, onTop.Version)
	require.Equal(t, later, onTop.FirstEpoch)
	settle()
	require.EqualValues(t, 5, f.epoch().ActiveRevision, "neither is due yet")
}

// What the two messages refuse. A refused message schedules nothing.
func TestRosterMessagesRefuse(t *testing.T) {
	f := newFixture(t, 3, 10_000_000, nil)
	a, b, c := f.vals[0], f.vals[1], f.vals[2]
	msgs := keeper.NewMsgServerImpl(f.k)
	authority := f.k.Authority()
	f.activate(1, 1, 0)
	stranger := sdk.ValAddress(f.users[0]).String()

	add := func(from string, validators ...types.ValidatorWeight) error {
		_, err := msgs.AddValidator(f.ctx, &types.MsgAddValidator{Authority: from, Validators: validators})
		return err
	}
	remove := func(from string, validators ...string) error {
		_, err := msgs.RemoveValidator(f.ctx, &types.MsgRemoveValidator{Authority: from, Validators: validators})
		return err
	}
	require.ErrorIs(t, add(f.users[0].String(), weight(c, 1)), govtypes.ErrInvalidSigner)
	require.ErrorIs(t, remove(f.users[0].String(), a.addr.String()), govtypes.ErrInvalidSigner)
	require.ErrorContains(t, add(authority), "no validator to add")
	require.ErrorContains(t, add(authority, weight(a, 3)), "already on the roster")
	require.ErrorContains(t, add(authority, weight(c, 1), weight(c, 2)), "already on the roster")
	require.ErrorContains(t, add(authority, weight(c, 0)), "zero weight")
	require.ErrorContains(t, add(authority, types.ValidatorWeight{Validator: stranger, Weight: 1}), stranger)
	require.ErrorContains(t, add(authority, types.ValidatorWeight{Validator: "terravaloper1nope", Weight: 1}), "terravaloper1nope")
	require.ErrorContains(t, remove(authority), "no validator to remove")
	require.ErrorContains(t, remove(authority, c.addr.String()), "not on the roster")
	require.ErrorContains(t, remove(authority, a.addr.String(), a.addr.String()), "not on the roster")
	require.ErrorContains(t, remove(authority, a.addr.String(), b.addr.String()), "last validator")

	stored := 0
	require.NoError(t, f.k.Revisions.Walk(f.ctx, nil, func(uint64, types.PolicyRevision) (bool, error) {
		stored++
		return false, nil
	}))
	require.Equal(t, 1, stored, "only the active revision is stored")

	// The roster limit applies to an addition as it does to a revision.
	params, err := f.k.Params.Get(f.ctx)
	require.NoError(t, err)
	params.MaxTrackedValidators = 2
	require.NoError(t, f.k.Params.Set(f.ctx, params))
	require.ErrorContains(t, add(authority, weight(c, 1)), "limit")
	require.NoError(t, remove(authority, a.addr.String()))
}

// MsgSetParams is governance's switch for deposits and gives the module its
// first roster. Switching deposits off stops deposits and nothing else, and
// it is not the module's automatic pause.
func TestSetParamsSwitchesDepositsAndConfiguresTheFirstRoster(t *testing.T) {
	f := newFixture(t, 3, 10_000_000, nil)
	a, b, c := f.vals[0], f.vals[1], f.vals[2]
	msgs := keeper.NewMsgServerImpl(f.k)
	set := func(enabled bool, targets ...types.ValidatorWeight) error {
		_, err := msgs.SetParams(f.ctx, &types.MsgSetParams{
			Authority: f.k.Authority(), Params: types.IssuanceParams{Enabled: enabled, Targets: targets},
		})
		return err
	}
	disabled := func() bool {
		params, err := f.k.Params.Get(f.ctx)
		require.NoError(t, err)
		return params.DepositsDisabled
	}
	_, err := msgs.SetParams(f.ctx, &types.MsgSetParams{Authority: f.users[0].String(), Params: types.IssuanceParams{Enabled: true}})
	require.ErrorIs(t, err, govtypes.ErrInvalidSigner)
	require.False(t, disabled(), "deposits are open as the module starts")

	// The first roster.
	require.NoError(t, set(true, weight(a, 1), weight(b, 1)))
	f.boundary()
	require.EqualValues(t, 1, f.epoch().ActiveRevision)
	require.Len(t, f.epoch().Eligible, 2)
	first := f.mustDeposit(f.users[0], 10*luna)

	// Off: a new deposit is refused. A repeat of one already made is still
	// answered, an exit and a donation go through, and the boundary runs.
	require.NoError(t, set(false))
	require.True(t, disabled())
	_, err = f.deposit(f.users[0], luna, 0)
	require.ErrorIs(t, err, types.ErrDepositsDisabled)
	minted, _, err := f.k.Deposit(f.ctx, f.users[0], f.users[0], sdk.NewInt64Coin(bond, 10*luna), math.ZeroInt(), 0, "op-1")
	require.NoError(t, err)
	require.Equal(t, first, minted.Int64())
	require.NoError(t, f.k.Donate(f.ctx, f.users[1], sdk.NewInt64Coin(bond, luna)))
	f.redeem(f.users[0], luna)
	report := f.boundary()
	require.True(t, stepOK(t, report, types.StepClose), stepReason(report, types.StepClose))
	require.False(t, f.paused().Paused, "the switch is not the automatic pause")

	// Once there is a roster, SetParams may repeat it but not change it.
	require.NoError(t, set(false, weight(b, 1), weight(a, 1)))
	require.ErrorContains(t, set(true, weight(a, 1), weight(b, 2)), "MsgAddValidator")
	require.ErrorContains(t, set(true, weight(a, 1), weight(b, 1), weight(c, 1)), "MsgAddValidator")
	require.True(t, disabled(), "a refused message leaves the switch alone")

	// On again.
	require.NoError(t, set(true))
	require.False(t, disabled())
	f.mustDeposit(f.users[0], luna)
}

// A validator taken off the roster has no target and is emptied, also when
// a movement budget cuts the drain short and leaves it less than the
// deadband: neither what it still holds nor the deficit it goes to has to
// reach the deadband.
func TestRemovedValidatorIsDrainedBelowTheDeadband(t *testing.T) {
	f := newFixture(t, 4, 10*luna, moving(func(p *types.Params) { p.ModuleRedelegationCooldown = 0 }))
	a, b := f.vals[0], f.vals[1]
	epoch := func() int64 {
		f.boundary()
		f.pages()
		f.endBlock(time.Minute)
		return f.held(a)
	}
	f.activate(1, 1, 0, 0)
	f.mustDeposit(f.users[0], 30*luna)
	require.EqualValues(t, 15*luna, epoch())

	// A validator may lose a tenth of the 70 LUNA bonded in an epoch, and
	// the deadband is a tenth of the pool, 3 LUNA.
	f.setParams(func(p *types.Params) { p.MovementDeadbandBps, p.MaxValidatorMovementBps = 1_000, 1_000 })
	_, err := f.k.RemoveValidators(f.ctx, []string{a.addr.String()})
	require.NoError(t, err)
	require.EqualValues(t, 8*luna, epoch())
	require.EqualValues(t, 1*luna, epoch(), "the budget leaves less than the deadband")
	require.Zero(t, epoch(), "what is left is moved although it is below the deadband")
	require.EqualValues(t, 30*luna, f.held(b))
	require.EqualValues(t, 30*luna, f.backing())
	left, err := f.k.Positions.Has(f.ctx, a.addr.String())
	require.NoError(t, err)
	require.False(t, left, "no position is left at the removed validator")
	f.stakingSound()

	// The deadband still applies between validators that have targets.
	f.setParams(func(p *types.Params) { p.MaxValidatorMovementBps = types.BasisPoints })
	f.mustDeposit(f.users[0], luna)
	require.NoError(t, f.k.SchedulePolicyRevision(f.ctx, types.PolicyRevision{
		Version: 9, FirstEpoch: f.epoch().Number + 1, Weights: []types.ValidatorWeight{weight(b, 15), weight(f.vals[2], 1)},
	}))
	f.boundary()
	require.Empty(t, f.movement().Movement.Moves, "a deviation of a sixteenth is inside the deadband")
}

// A revision scheduled for an epoch replaces the scheduled revisions that
// name that epoch or a later one: with a lower version they could never
// take effect. A revision that is refused replaces nothing.
func TestNewerRevisionReplacesTheScheduledOnesItShadows(t *testing.T) {
	f := newFixture(t, 3, 10_000_000, nil)
	a, b, c := f.vals[0], f.vals[1], f.vals[2]
	f.activate(1, 1, 0)
	stored := func() (versions []uint64) {
		require.NoError(t, f.k.Revisions.Walk(f.ctx, nil, func(version uint64, _ types.PolicyRevision) (bool, error) {
			versions = append(versions, version)
			return false, nil
		}))
		return versions
	}
	now := f.epoch().Number
	table := func(version, first uint64, weights ...types.ValidatorWeight) types.PolicyRevision {
		return types.PolicyRevision{Version: version, FirstEpoch: first, Weights: weights}
	}
	require.NoError(t, f.k.SchedulePolicyRevision(f.ctx, table(2, now+1, weight(a, 1))))
	require.NoError(t, f.k.SchedulePolicyRevision(f.ctx, table(3, now+5, weight(b, 1))))
	require.Equal(t, []uint64{1, 2, 3}, stored(), "an earlier revision is kept beside a later one")

	// Refused: nothing is replaced.
	f.setParams(func(p *types.Params) { p.MaxTrackedValidators = 2 })
	require.ErrorContains(t, f.k.SchedulePolicyRevision(f.ctx, table(4, now+3, weight(c, 1))), "limit")
	require.Equal(t, []uint64{1, 2, 3}, stored())
	f.setParams(func(p *types.Params) { p.MaxTrackedValidators = 32 })

	// Revision 4 for epoch now+3 shadows revision 3, for now+5, and leaves
	// revision 2, which takes effect first.
	require.NoError(t, f.k.SchedulePolicyRevision(f.ctx, table(4, now+3, weight(c, 1))))
	require.Equal(t, []uint64{1, 2, 4}, stored())
	f.boundary()
	require.EqualValues(t, 2, f.epoch().ActiveRevision)
	require.Equal(t, []uint64{2, 4}, stored())

	// A lower version left in the store, as an earlier build could leave
	// it, is removed when a higher one becomes active.
	require.NoError(t, f.k.Revisions.Set(f.ctx, 3, table(3, now+9, weight(b, 1))))
	f.boundary()
	require.EqualValues(t, 2, f.epoch().ActiveRevision)
	require.Equal(t, []uint64{2, 3, 4}, stored())
	f.boundary()
	require.EqualValues(t, 4, f.epoch().ActiveRevision)
	require.Equal(t, []uint64{4}, stored())
}
