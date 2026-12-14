package types

import (
	"fmt"
	"time"

	"cosmossdk.io/math"

	"golang.org/x/exp/slices"

	paramtypes "github.com/cosmos/cosmos-sdk/x/params/types"
)

var (
	// Rounder is how far, in shares, a request may be from a whole delegation
	// and still be taken to mean all of it.
	Rounder = math.LegacyNewDecWithPrec(1, 2)
	// ValuationTolerance is what a delegation's value may fall short of a
	// whole token by and still count as that token. The arithmetic behind a
	// value is short by a few times 1e-18 tokens for each token a share stands
	// for. 1e-9 covers that with room to spare, and is too little to be worth
	// collecting: a billion withdrawals would round up one base unit.
	ValuationTolerance    = math.LegacyNewDecWithPrec(1, 9)
	RewardDelayTime       = []byte("RewardDelayTime")
	TakeRateClaimInterval = []byte("TakeRateClaimInterval")
	LastTakeRateClaimTime = []byte("LastTakeRateClaimTime")
	// ParamKeyTable deprecated - only used for migration
)

var _ paramtypes.ParamSet = (*Params)(nil)

// Deprecated: ParamKeyTable for auth module
func ParamKeyTable() paramtypes.KeyTable {
	return paramtypes.NewKeyTable().RegisterParamSet(&Params{})
}

func (p *Params) ParamSetPairs() paramtypes.ParamSetPairs {
	return paramtypes.ParamSetPairs{
		paramtypes.NewParamSetPair(RewardDelayTime, &p.RewardDelayTime, validateNonNegativeDuration),
		paramtypes.NewParamSetPair(TakeRateClaimInterval, &p.TakeRateClaimInterval, validatePositiveDuration),
		paramtypes.NewParamSetPair(LastTakeRateClaimTime, &p.LastTakeRateClaimTime, validateTime),
	}
}

func validatePositiveDuration(i interface{}) error {
	v, ok := i.(time.Duration)
	if !ok {
		return fmt.Errorf("invalid parameter type: %T", i)
	}
	if v <= 0 {
		return fmt.Errorf("duration must be positive: %d", v)
	}
	return nil
}

func validateNonNegativeDuration(i interface{}) error {
	v, ok := i.(time.Duration)
	if !ok {
		return fmt.Errorf("invalid parameter type: %T", i)
	}
	return ValidateNonNegativeDuration(v)
}

func validateTime(i interface{}) error {
	_, ok := i.(time.Time)
	if !ok {
		return fmt.Errorf("invalid parameter type: %T", i)
	}
	return nil
}

// NewParams creates a new Params instance
func NewParams() Params {
	return Params{
		RewardDelayTime:       time.Hour * 24 * 7,
		TakeRateClaimInterval: time.Minute * 5,
		LastTakeRateClaimTime: time.Time{},
	}
}

// DefaultParams returns a default set of parameters
func DefaultParams() Params {
	return NewParams()
}

type RewardHistories []RewardHistory

func NewRewardHistories(r []RewardHistory) RewardHistories {
	return r
}

func (r RewardHistories) GetIndexByAlliance(alliance string) (ris RewardHistories) {
	for _, rh := range r {
		// If alliance is empty, it means it was the legacy reward history that does not have a specific alliance
		// Used to handle the old implementation of reward history
		if rh.Alliance == alliance || rh.Alliance == "" {
			ris = append(ris, rh)
		}
	}
	return ris
}

func (r RewardHistories) GetIndexByDenom(denom string, alliance string) (ri *RewardHistory, found bool) {
	idx := slices.IndexFunc(r, func(e RewardHistory) bool {
		return e.Denom == denom && e.Alliance == alliance
	})
	if idx < 0 {
		return &RewardHistory{}, false
	}
	return &r[idx], true
}

func ValidatePositiveDuration(t time.Duration) error {
	if t <= 0 {
		return fmt.Errorf("duration must be positive: %d", t)
	}
	return nil
}

func ValidateNonNegativeDuration(t time.Duration) error {
	if t < 0 {
		return fmt.Errorf("duration must not be negative: %d", t)
	}
	return nil
}
