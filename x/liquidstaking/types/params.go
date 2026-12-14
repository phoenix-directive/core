package types

import (
	"time"

	errorsmod "cosmossdk.io/errors"
	"cosmossdk.io/math"
)

// DefaultParams returns rehearsal starting values. The specification leaves
// the production values open: the pool-size cap, MaxEpochMint and the minimum
// sizes are chosen from rehearsal measurements before activation.
func DefaultParams() Params {
	return Params{
		MinInitialDeposit:        math.NewInt(1_000_000),
		MinLockedShares:          math.NewInt(1_000),
		MaxDepositTargets:        4,
		MaxEpochMintBps:          1_000,
		MaxEpochMintFloor:        math.NewInt(1_000_000_000_000),
		MaxPoolShareBps:          2_500,
		MaxTrackedValidators:     32,
		BoundaryStepGas:          50_000_000,
		CompletionRetryThreshold: 10,
		CompletionRetryInterval:  100,
		MaxClaimsPerTx:           50,
		EntryMargin:              2,
		// No per-validator ceiling until the launch policy sets one.
		MaxValidatorPoolShareBps:    BasisPoints,
		MaxValidatorNetworkShareBps: BasisPoints,
		ModuleRedelegationCooldown:  72 * time.Hour,
		MovementDeadbandBps:         100,
		MaxValidatorMovementBps:     BasisPoints,
		MaxEpochMovementBps:         BasisPoints,
		MovementPageSize:            8,
		MaxDepartedEntries:          1_024,
		LiabilityReserveBps:         1_000,
		AllocationPageSize:          256,
		// About a week of six-second blocks past a deposit's deadline.
		OperationRetentionBlocks: 100_800,
	}
}

// Validate checks every limit for a usable range.
func (p Params) Validate() error {
	switch {
	case p.MinInitialDeposit.IsNil() || !p.MinInitialDeposit.IsPositive():
		return errorsmod.Wrap(ErrInvalidParams, "min_initial_deposit must be positive")
	case p.MinLockedShares.IsNil() || !p.MinLockedShares.IsPositive():
		return errorsmod.Wrap(ErrInvalidParams, "min_locked_shares must be positive")
	case p.MinLockedShares.GTE(p.MinInitialDeposit):
		return errorsmod.Wrap(ErrInvalidParams, "min_locked_shares must be below min_initial_deposit")
	case p.MaxDepositTargets == 0:
		return errorsmod.Wrap(ErrInvalidParams, "max_deposit_targets must be positive")
	case p.MaxEpochMintBps > BasisPoints:
		return errorsmod.Wrap(ErrInvalidParams, "max_epoch_mint_bps exceeds 10000")
	case p.MaxEpochMintFloor.IsNil() || p.MaxEpochMintFloor.IsNegative():
		return errorsmod.Wrap(ErrInvalidParams, "max_epoch_mint_floor must not be negative")
	case p.MaxPoolShareBps == 0 || p.MaxPoolShareBps > BasisPoints:
		return errorsmod.Wrap(ErrInvalidParams, "max_pool_share_bps must be between 1 and 10000")
	case p.MaxTrackedValidators == 0:
		return errorsmod.Wrap(ErrInvalidParams, "max_tracked_validators must be positive")
	case p.BoundaryStepGas == 0:
		return errorsmod.Wrap(ErrInvalidParams, "boundary_step_gas must be positive")
	case p.CompletionRetryInterval == 0:
		return errorsmod.Wrap(ErrInvalidParams, "completion_retry_interval must be positive")
	case p.MaxValidatorPoolShareBps == 0 || p.MaxValidatorPoolShareBps > BasisPoints:
		return errorsmod.Wrap(ErrInvalidParams, "max_validator_pool_share_bps must be between 1 and 10000")
	case p.MaxValidatorNetworkShareBps == 0 || p.MaxValidatorNetworkShareBps > BasisPoints:
		return errorsmod.Wrap(ErrInvalidParams, "max_validator_network_share_bps must be between 1 and 10000")
	case p.ModuleRedelegationCooldown < 0:
		return errorsmod.Wrap(ErrInvalidParams, "module_redelegation_cooldown must not be negative")
	case p.MovementDeadbandBps > BasisPoints || p.LiabilityReserveBps > BasisPoints:
		return errorsmod.Wrap(ErrInvalidParams, "movement_deadband_bps and liability_reserve_bps must not exceed 10000")
	case p.MaxValidatorMovementBps > BasisPoints || p.MaxEpochMovementBps > BasisPoints:
		return errorsmod.Wrap(ErrInvalidParams, "movement budgets must not exceed 10000")
	case p.MovementPageSize > 0 && p.MaxDepartedEntries == 0:
		return errorsmod.Wrap(ErrInvalidParams, "max_departed_entries must be positive while movement is enabled")
	case p.AllocationPageSize == 0:
		return errorsmod.Wrap(ErrInvalidParams, "allocation_page_size must be positive")
	case p.OperationRetentionBlocks == 0 || p.OperationRetentionBlocks > 1<<62:
		return errorsmod.Wrap(ErrInvalidParams, "operation_retention_blocks must be positive")
	case p.MaxClaimsPerTx == 0:
		return errorsmod.Wrap(ErrInvalidParams, "max_claims_per_tx must be positive")
	}
	return nil
}
