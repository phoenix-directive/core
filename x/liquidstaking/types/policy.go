package types

import (
	"bytes"
	"cosmossdk.io/math"
	"sort"

	errorsmod "cosmossdk.io/errors"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

// Validate checks a revision's own terms. The keeper checks it against the
// current epoch, the latest version and the roster limit.
func (r PolicyRevision) Validate() error {
	if r.Version == 0 {
		return errorsmod.Wrap(ErrInvalidRevision, "version must be positive")
	}
	if len(r.Weights) == 0 {
		return errorsmod.Wrap(ErrInvalidRevision, "weight table is empty")
	}
	seen := make(map[string]bool, len(r.Weights))
	for _, w := range r.Weights {
		addr, err := sdk.ValAddressFromBech32(w.Validator)
		if err != nil {
			return errorsmod.Wrapf(ErrInvalidRevision, "validator %q: %s", w.Validator, err)
		}
		if addr.String() != w.Validator {
			return errorsmod.Wrapf(ErrInvalidRevision, "validator %q is not canonical", w.Validator)
		}
		if w.Weight == 0 {
			return errorsmod.Wrapf(ErrInvalidRevision, "validator %s has zero weight", w.Validator)
		}
		if seen[string(addr)] {
			return errorsmod.Wrapf(ErrInvalidRevision, "validator %s is listed twice", w.Validator)
		}
		seen[string(addr)] = true
	}
	if c := r.MaxCommissionRate; !c.IsNil() && (c.IsNegative() || c.GT(math.LegacyOneDec())) {
		return errorsmod.Wrapf(ErrInvalidRevision, "commission ceiling %s is not between 0 and 1", c)
	}
	return nil
}

// CommissionCeiling is the revision's commission gate. The second result is
// false when the revision sets none: an empty or zero rate means no ceiling.
func (r PolicyRevision) CommissionCeiling() (math.LegacyDec, bool) {
	if r.MaxCommissionRate.IsNil() || r.MaxCommissionRate.IsZero() {
		return math.LegacyZeroDec(), false
	}
	return r.MaxCommissionRate, true
}

// Canonical returns the revision with its table in validator-address byte
// order, so stored state does not depend on the order governance wrote.
func (r PolicyRevision) Canonical() PolicyRevision {
	out := PolicyRevision{Version: r.Version, FirstEpoch: r.FirstEpoch, Weights: append([]ValidatorWeight(nil), r.Weights...)}
	out.MaxCommissionRate, _ = r.CommissionCeiling()
	sort.SliceStable(out.Weights, func(i, j int) bool {
		a, _ := sdk.ValAddressFromBech32(out.Weights[i].Validator)
		b, _ := sdk.ValAddressFromBech32(out.Weights[j].Validator)
		return bytes.Compare(a, b) < 0
	})
	return out
}
