# x/alliance

This is the Alliance module, kept in this repository. `custom/bank` is the bank wrapper that Alliance needs and came from the same source.

## Origin

- Source: `github.com/phoenix-directive/alliance` at tag `v0.5.2`, commit `4a887a1`.
- Licence: Apache 2.0, copyright Terraform Labs Pte. The upstream `LICENSE` file is in this directory and in `custom/bank`.
- Go packages moved from `github.com/terra-money/alliance/...` to `github.com/terra-money/core/v2/...`. Protobuf package names, message names, store keys and amino names are unchanged.

## Changes from upstream

- Ported to Cosmos SDK 0.55: store and log import paths, `TotalBondedTokens` renamed to `TotalValidatorPower`, a no-op `AfterValidatorConsKeyUpdated` hook, and a bank module without a params subspace.
- The v5-to-v6 migration reconstructs source-aware redelegation records from the legacy completion queue instead of deleting in-flight records, preserving slash exposure and transitive redelegation locks across the upgrade. A redelegation that the v5 genesis import queued twice is carried over once. A primary record the migration cannot reconcile with its queue fails the upgrade.
- Transaction handlers reject malformed zero-value coins before using their integer amounts, and the take-rate claim interval must be strictly positive so governance cannot schedule a division by zero in end block.
- The slash of a redelegation is taken at its destination, first from what the delegator has since started unbonding there and then from what is still delegated, which is the order `x/staking` uses. It removes the destination validator's shares in the asset along with the delegator's shares, so the tokens go to every holder of the asset as they do in `SlashValidator`. A queued undelegation records which redelegations its tokens came from, and those records decide what a slash of the source may take from it. It does not complete before those redelegations do, even if the unbonding time has been shortened since. A redelegation that cannot be slashed is logged and skipped. Upstream differs in three ways:
  - It returned an error when the delegator had undelegated at the destination or the destination validator had gone. `x/staking` only logs that error, and the Alliance slash of the source validator as a whole was discarded with it.
  - It left tokens unbonding at the destination alone, so redelegating and then undelegating avoided the slash.
  - It removed delegator shares only. That hands the tokens to the destination validator's other delegators, and back to the delegator when there are none.
- When `x/staking` removes a validator, everything still delegated to it here is undelegated, at most 100 delegations a block: outstanding rewards are paid, the tokens come back after the unbonding time, and what remains of the validator's share of each asset is taken out of the asset's total. Until that is done, a validator created again at the same address takes no new delegations. Upstream deleted its record of the validator and kept the delegations, which then had no way out, because undelegating, redelegating and claiming all need the staking validator. A validator upstream removed before consensus version 7 has no record left to value its shares: its delegations stay in place, the release clears any queue marker for it instead of retrying every block, and if the address is created again in `x/staking` it accepts no Alliance delegation, undelegation, redelegation or reward claim.
- The module is at consensus version 7. The migration from 6 builds the index of delegations by validator that the release above reads, queues any validator missing from `x/staking` whose Alliance record is still present and logs any whose record is gone, attributes queued undelegations to the pending redelegations they came from, and lowers a pending redelegation to what its destination and those undelegations still hold. Alliance up to v0.5.1 left a redelegation's balance as it was when it slashed it, so the last step corrects what any earlier slash left behind; when several sources point at one destination that still holds tokens, the migration leaves those records as they are and logs the discrepancy rather than guessing or stopping the upgrade. Genesis import restores the same records, and queues for release any validator with an Alliance record that `x/staking` no longer has.
- The staking bond denom cannot be an Alliance asset. `MsgCreateAlliance` and genesis refuse it, and the burn of the module's bond-denom balance at the end of each block is skipped if state holds such an asset anyway. Upstream accepted the asset and burned its deposits with the module's own tokens.
- Conversions between shares and tokens multiply before they divide, and a delegation is valued in whole tokens with a tolerance of 1e-9 (`ValuationTolerance`). Upstream divided first, which was out by up to 1e-18 of the pool, and covered that by adding 0.01 before cutting to whole tokens. A delegation worth 9.995 could therefore take out 10, at the expense of the other delegators.
- `go_package` in `proto/alliance/alliance/*.proto` names the package here, and the generated code was regenerated with `scripts/protocgen-alliance.sh`.
- The tests run against the Pledge application through `x/alliance/testutil`, which replaces upstream's standalone test application.

Not brought over: upstream's standalone application and `allianced` binary, its gomock keeper mocks, and the `tests/e2e` and `tests/benchmark` suites, which need that application.

## Taking a later upstream change

Paths under `x/alliance`, `custom/bank` and `proto/alliance` match upstream's layout, so an upstream diff applies from the repository root once its import paths are rewritten.
