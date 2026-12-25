# Pledge

Pledge is a Phoenix-derived Cosmos chain. This repository contains the application, its upgrade handlers, and the source changes used to build its dependencies. Each development line has its own branch.

| Branch | What it builds |
| --- | --- |
| [upstream/v2.22.1](https://github.com/PFC-Validator/pledge/tree/upstream/v2.22.1) | Unmodified Phoenix Directive Core v2.22.1, commit `acec79e3c2c3f0695dd98d8e4b9f5cf3424b2429`. |
| [v2.22.1-pledgeway](https://github.com/PFC-Validator/pledge/tree/v2.22.1-pledgeway) | The original genesis baseline for `pledgeway-rehearsal-1`. Its application reports `v2.22.1-pledgeway-genesis1`. |
| [v2.23](https://github.com/PFC-Validator/pledge/tree/v2.23) | Core upgrade candidate using SDK 0.55.2, CometBFT 0.40.1, IBC-Go 11.2.0 and wasmvm 3.0.10. Includes governance-controlled native xLUNA deposits. |
| [v3](https://github.com/PFC-Validator/pledge/tree/v3) | Development build of the v2.23 application with hybrid Ed25519 and ML-DSA-65 consensus. |

[Container images and Docker commands](containers/pledge/README.md)

## Build and install v2.23

RC8 includes [upstream v2.22.2](https://github.com/phoenix-directive/core/commit/f139910ef3d960be2cc18130f941a04625572623), including the released Phoenix and Pisco recovery manifests.

Upgrade directly from v2.22.2. Rebuild disposable RC7 networks from the baseline before upgrading. See the [compatibility notes](docs/core/phoenix-compatibility.md) and [local rehearsal results](docs/core/phoenix-rehearsal-results.md).

This is the development candidate for the scheduled `v2.23` upgrade. It runs the existing v2.22.2 feature set on Cosmos SDK 0.55.2, CometBFT 0.40.1, IBC-Go 11.2.0, wasmd 0.70.6 and wasmvm 3.0.10. It retains ICS-29 fee middleware, async ICQ and capabilities, adds governance-controlled IBC transfer rate limiting, and uses Ed25519 consensus.

The [Terra recovery lock](app/recoverylock/README.md) applies only to `phoenix-1` and `pisco-1`. Each requires approved activation and expiry values in its embedded manifest before the daemon can start. Pledge networks run with the lock disabled.

Use macOS or glibc Linux on amd64 or arm64, with Git, Bash, Make, Python 3, a C compiler and Go with toolchain download support. Install Xcode Command Line Tools on macOS, or your distribution’s C development headers on Linux. Go downloads the pinned toolchain and public modules. The build verifies dependency checksums, prepares the patched sources, and installs the matching native Wasm library under your chosen prefix.

```sh
git clone --branch v2.23 https://github.com/PFC-Validator/pledge.git pledge-core
cd pledge-core
make install PREFIX="$HOME/.local/pledge-v223"
"$HOME/.local/pledge-v223/bin/pledged" version
```

Expected version: `v2.23.3-rc8`. For a local build, run `make build` and use `build/pledged`. The branded CLI defaults to `~/.pledged`. For an existing `terrad` service, `make network-daemon` builds `build/terrad` with the original CLI and home layout. Use a separate clone, installation prefix and node home per network.

## Exercise the core upgrade

The scheduled upgrade fixture starts a disposable v2.22.2 chain, executes a Wasm contract, submits and votes a `v2.23` software-upgrade proposal, restarts the application at the upgrade height and calls the same contract again. It also checks the retained IBC settings. Build the baseline in a second clone:

```sh
git clone --branch v2.22.2 https://github.com/phoenix-directive/core.git ../pledge-baseline
GOTOOLCHAIN=go1.25.14 make -C ../pledge-baseline build
make network-daemon
scripts/rehearsal/check-core-upgrade ../pledge-baseline/build/terrad build/terrad
```

The Alliance fixture covers the redelegation records that the same upgrade moves. A v2.22.2 chain creates an Alliance and a redelegation and is exported. A second v2.22.2 chain starts from that export, as Pledge-1 starts from an export of Phoenix-1, makes a redelegation of its own and votes the upgrade. The candidate has to carry both records across, keep the redelegation lock, and complete them when they mature.

```sh
scripts/rehearsal/check-alliance-upgrade ../pledge-baseline/build/terrad build/terrad
```

Chains already running `v2.23` use the `v2.23.3` upgrade to switch binaries at the same height. The new binary lets contracts [read the xLUNA pool](#read-the-rate-from-a-contract) and accepts code built for CosmWasm 2.0, 2.1 and 2.2. A chain moving from `v2.22.2` directly to this binary uses the `v2.23` upgrade alone.

The `v2.23.3` handler runs no migrations. Before scheduling it, check that every module registered by the binary has a matching on-chain version entry, including `07-tendermint` at version 0. A missing or mismatched entry stops the upgrade. The SDK can retain entries for retired modules, which the handler preserves.

## Exercise xLUNA

`x/liquidstaking` implements the module core of the native xLUNA specification (draft 0.13): synchronous deposits, settlement of rewards into the price, epoch exit batches, per-entry completion and claims. Its public Protobuf package is `phoenix.liquidstaking.v1`. Governance chooses, with one parameter, whether the stake the module delegates counts in a governance tally with the validator it is delegated to, which is how the module starts, or is not counted at all; see [Governance tally](#governance-tally). The module also redelegates its stake toward the policy targets, without the native redelegation wait, and stays liable for stake it moved away from a validator that is later slashed. Use test funds.

The module starts empty: no supply, no roster and so no eligible validator. Governance gives it a roster and changes it with three messages, each signed by the governance module account as `authority`; see [Roster and deposit switch](#roster-and-deposit-switch). The roster is stored as a policy revision: a `version`, the `first_epoch` it takes effect in and a `weights` table of validator operator addresses and positive integer weights. A revision is never retroactive, so it takes effect at an epoch boundary after the proposal passes. The epoch is `ceil(unbonding_time / max_entries)`, three days with the default staking parameters.

```sh
pledged q liquidstaking pool --node "$RPC"      # backing, supply, rate and the three module accounts
pledged q liquidstaking epoch --node "$RPC"     # epoch number, next boundary and the last boundary report
pledged q liquidstaking policy --node "$RPC"    # active and scheduled revisions
pledged q liquidstaking targets --node "$RPC"   # each validator's delegation against its target
pledged q liquidstaking movement --node "$RPC"  # the redelegation plan, this epoch's flows, departed stake and the reserve
pledged q liquidstaking arrivals "$VALOPER" --node "$RPC"  # stake the module added to one validator, by height
```

### Read the rate from a contract

Send an empty `QueryPoolRequest` to `/phoenix.liquidstaking.v1.Query/Pool` through the Stargate or gRPC query plugin. Both return `backing` and `supply` in base units. The rate is `backing / supply` when supply is positive and zero when the pool is empty. Backing sums each delegation's value rounded down and excludes pending rewards. Deposits settle rewards before pricing, so the next deposit can use a different rate.

`QueryRequest::Stargate` returns Protobuf JSON with a decimal string such as `"1.100000000000000000"`. `QueryRequest::Grpc` (CosmWasm 2.0) returns binary Protobuf with the same rate scaled by 10^18 and encoded as the string `"1100000000000000000"`. If the open redemption batch cannot be read, both queries fail.

### Preview a deposit from a contract

Both plugins also accept these [protobuf queries](proto/phoenix/liquidstaking/v1/query.proto).

* `/phoenix.liquidstaking.v1.Query/WasmSnapshot` takes an empty request. It reports the pool, deposit controls, rewards held and epoch allowance at the current block. `b_safe` is the smaller of reported backing and the floor of the exact sum. An empty `pool_cap` means the pool share limit is 100%.
* `/phoenix.liquidstaking.v1.Query/DepositPreview` takes the depositor address and a decimal amount in bond units. It returns the initial snapshot and simulates a funded deposit in a discarded cache. On success, `requested` counts all shares minted, including any locked at bootstrap. `b_hat` and `s_hat` give the resulting safe backing and supply. `rate_ceil_bps` rounds the exact post-compounding price up in basis points. The initial 1:1 price is 10000.

A refusal returns `ok=false`, the liquid staking error code and empty post-deposit fields. Epoch refusal 8 includes the requested mint. A quote spends query gas and reserves no capacity. Set a minimum share count on the actual transaction.

### Validator eligibility and deposits

A weight alone does not make a validator eligible. At each epoch cutoff, and again before every delegation, the module ranks all validators by outside stake: a validator's tokens less the module's own delegation to it, ordered as native staking orders consensus power. A validator receives a target only while it is bonded and unjailed, within the commission ceiling, and ranked inside the active-set size. One that has no target yet must rank `entry_margin` places further in. `q liquidstaking targets` shows each validator's outside stake and rank, the reason it receives nothing, and whether the module's own stake is what keeps it bonded.

Two ceilings apply per validator. `max_validator_pool_share_bps` caps a validator's share of the module's delegations, and `max_validator_network_share_bps` stops additions to a validator whose share of bonded consensus power, counting every delegator, has reached the limit. Both default to 10000, which sets no ceiling. A target above a ceiling is clipped and the difference is shared by weight among validators that still have room. A deposit that the largest-deficit validator cannot take whole continues in deficit order across at most `max_deposit_targets` validators and is refused if they cannot take it. Rewards that no validator can accept stay in the rewards account until one can. `q liquidstaking targets` shows each target before and after the ceilings, the remaining headroom and any unassigned amount.

Once a revision is active, deposit, exit and claim. Set `CHAIN_ID`, `RPC` and `WALLET` for the test network:

```sh
pledged tx liquidstaking deposit 2000000uluna 1900000 --deadline-height "$DEADLINE_HEIGHT" \
    --from "$WALLET" --chain-id "$CHAIN_ID" --node "$RPC" --gas auto
pledged tx liquidstaking redeem 500000 --from "$WALLET" --chain-id "$CHAIN_ID" --node "$RPC" --gas auto
pledged q liquidstaking redemptions "$(pledged keys show "$WALLET" -a)" --node "$RPC"
pledged tx liquidstaking claim "$BATCH_ID" --from "$WALLET" --chain-id "$CHAIN_ID" --node "$RPC" --gas auto
```

The deposit above delegates two LUNA and requires at least 1,900,000 receipt base units. It delegates the whole amount, mints native `uxluna` and sends it to the signer in the same transaction; a deposit that misses its deadline, mints too few shares or exceeds a limit changes no balance. The first deposit uses a one-to-one rate and leaves `min_locked_shares` in the module. Every later deposit first settles: it withdraws the module's rewards from every validator it holds stake with and delegates them, then prices on the value of the module's delegations. New shares therefore take none of the rewards earned before them, whenever the deposit is made, and each deposit pays for a withdrawal per validator. If some of those rewards cannot be delegated because no validator has room, the deposit is refused: there is no room for it either. Every epoch boundary settles as well. `--operation-id` makes a retry safe: the same terms return the stored result and different terms under the same ID fail. The record of a deposit that named a deadline is removed `operation_retention_blocks` after that deadline, 100,800 blocks by default, about a week of six-second blocks, and at most 128 records a block. Until then a repeat returns the stored result; afterwards it fails because the deadline has passed, so the deposit cannot run twice, and the sender reads the outcome from the chain. The record of a deposit without a deadline is kept, because nothing else would stop its repeat. Give a deposit a deadline unless it needs to stay valid indefinitely.

`redeem` escrows shares in the open exit batch, and `cancel-redeem` takes them back before the batch closes. At the next epoch boundary the module burns the shares it can close and undelegates their value, with at most one undelegation per validator. When every entry of the batch has matured, anyone can send `claim` and the recorded recipient is paid from the batch's actual proceeds.

The close itself does not visit the batch's redemption records, because their number is set by whoever queued and not by the roster. Starting in the block of the close, each block divides the closed batch over `allocation_page_size` records, so a batch with no more records than a page is finished in that block. Until the last page is written the batch pays no claim and the next batch does not close; `q liquidstaking allocation` shows the progress. A recipient whose page has not been written yet cannot cancel carried shares until it has.

The module keeps its own record of the shares it delegated, the receipts it issued, the shares in escrow and the proceeds it owes. In every block it compares those records with the bank and staking state. A deposit or donation makes the same comparison before it changes anything. If the state does not match, or the check itself fails, the module pauses deposits and donations and stores the reason, which `q liquidstaking pool` shows. Redemptions, closes and claims stay open. A slash of a validator the module delegates to is recorded through the staking hook and does not pause it. Only governance can lift the pause, with `/phoenix.liquidstaking.v1.MsgClearPause`, and the message fails until the state matches again.

After each close the module plans redelegations from validators above their target to eligible validators below it, and executes `movement_page_size` moves in each later block until the next boundary, when the unfinished plan is discarded. A page size of zero switches redelegation off. A deviation smaller than `movement_deadband_bps` of backing is left alone, with one exception: a validator with no target is a source whatever it holds, and its stake may fill a deficit below the deadband, so a removal finishes. Each move is cut to what the destination's ceilings allow and to the two budgets, `max_validator_movement_bps` per validator and `max_epoch_movement_bps` in total, both shares of bonded stake at the cutoff and both off at 10000. The per-validator budget also bounds what deposits and compounding add to one validator in an epoch. Moved stake cannot be redelegated again until `module_redelegation_cooldown` has passed since the plan's cutoff; exits may still draw on it. A page is refused while the module is paused.

x/staking gives the module's delegator account a redelegation with no redelegation record, so the module keeps the records that decide who pays a later slash. The rule is that the liability for an infraction belongs to the stake that was at the validator at the infraction height. The module's stake there at that height is its stake now, less what it has added since, plus what has left since.

- Every page's moves leave a departed-stake entry at the source, which lasts one unbonding period.
- Every stake the module adds to a validator, by deposit, compounding or move, is recorded as an arrival: a running total per validator and height, also kept for one unbonding period. `q liquidstaking arrivals [validator]` lists them.

When x/staking slashes a validator for an earlier height it asks the module first, before any stake is burned:

1. Stake that left since the infraction is charged the slash fraction, less the stake that arrived since. Stake that came and went again was never liable. The module burns the charge from its delegations to other validators, and x/staking deducts it from what the validator's remaining delegators pay, as it does for a native redelegation.
2. Arrived stake that is still at the validator was not there to commit the infraction. The module moves it to other eligible validators before the validator's tokens are burned, so it neither pays the slash nor reduces what the validator's own delegators pay. Like a deposit, it goes to at most `max_deposit_targets` validators, those furthest below their targets, so one slash never causes a move for every validator on the roster. What they cannot take stays and shares the slash as any delegator's would.
3. Arrived stake that has since been undelegated sits in the module's unbonding entries. x/staking leaves that amount out when it slashes those entries.

Each validator, infraction height and reason is settled once, and `q liquidstaking movement` shows the record: what had arrived and departed, what was charged, burned, sheltered and exempted. If the settlement cannot be completed the slash proceeds without it and the module pauses with the reason. A slash shrinks the stake that earlier arrivals brought, so each slash of a validator scales the record of what arrived there before it by the fraction of the validator's tokens the slash left. When evidence for an older infraction arrives after a later slash, the stake that arrived in between still counts, at what it is worth now. Each departed entry records what left in the same units as the arrival record, the amount divided by the scale then in force, and a settlement cancels arrived against departed stake in those units. Stake that arrived and left again before the first slash therefore still cancels in full at a second one, and is charged nothing.

After a slash a share at that validator is worth less than one token, and an amount of a unit or two can convert to shares worth nothing, which x/staking refuses to redelegate. The module treats that as nothing moved, not as a failure, so a settlement or a movement page that meets such an amount carries on. An undelegation or a move that takes all a position is worth takes all its shares, and a movement plan that empties a validator sends the last few units with its final move, so that no position worth a unit or two is left to follow.

The per-block check that a share of each position has not lost value tolerates a fall worth less than one unit, which is the rounding of share conversions and not a slash.

`max_tracked_validators` limits every validator the module follows: the eligible roster, the validators in stored revisions, and those where it still has a position, an unbonding entry or an unexpired departed-stake entry. A revision that adds a validator past the limit is refused; one that adds none is always accepted, so a roster can shrink while old positions drain.

The work a slash causes is bounded by parameters: it reads at most `max_departed_entries` entries, makes at most `max_deposit_targets` moves and burns at no more validators than the roster holds. `go test ./x/liquidstaking/keeper -run 'TestWorkInsideABlock|TestAllocationPageCost' -v` measures a slash, a movement page, an allocation page and the per-block check at those limits for 32 and 100 validators.

Backing must cover a reserve for that liability: the departed stake times the larger of `liability_reserve_bps` and twice the larger slashing fraction. A move that would breach the reserve is reduced or skipped, and a close is reduced to what keeps it, with the rest of the queue carried forward. `max_departed_entries` bounds the entries; at the limit, moves wait for old entries to expire. `q liquidstaking movement` lists the plan and its cursor, the last reason a move was skipped, the entries, the charges, the locks and the reserve.

The staking changes are `scripts/deps/sdk-v0.55.2-module-stake.patch`, which `scripts/prepare-deps` applies to the SDK. `SetModuleStaker` names the one account that may call `InstantRedelegate` and `BurnDelegation`; every other caller is refused. The patch also calls the module from `Slash` and applies the exemption to the module's unbonding entries. Without a module staker set, x/staking behaves as upstream.

The scheduled upgrade fixture above shortens the unbonding time to 70 seconds, which gives a 10 second epoch. After the upgrade it schedules a revision by governance, deposits, repeats the deposit under the same operation ID, redeems, restarts the daemon, waits for the entry to mature and claims.

To measure deposits with a position at every validator on a disposable node, build the daemon and run the rehearsal below. It uses equal weights, one consensus signer with quorum, and real wallet-signed transactions. It makes one deposit per validator, then measures a deposit that withdraws and compounds several blocks of rewards across the whole roster, and one more in the next block. The output includes committed gas for each, in base units.

```sh
make build
scripts/rehearsal/check-xluna-full-set build/pledged 32
```

The module's end block runs before x/staking's. x/staking fixes a block's voting power in its own end block, and a slash is sized from the power fixed at the end of the block before the infraction height. Stake the module moves or undelegates in a block is therefore in that block's power, as a transaction's would be. Were the order reversed, a slash for the next height would be sized from stake whose entries say it had already left, and the delegators who stayed would pay for it. `TestLiquidStakingEndsTheBlockBeforeStaking` pins the order.

To watch a slash land while stake is moving, run the movement rehearsal. Its node signs alone while 40 other validators never sign. One deposit goes to an idle validator, a second policy revision spreads it across all of them one move a block, and the idle validators are slashed 1% for downtime while the moves are still running. The rehearsal reads the module's stake at each idle validator from the block before the infraction and checks that the pool lost 1% of that, that each idle validator's own delegator paid 1% of its stake, that the stake which left the source after the infraction was charged and the charge burned, that stake which had just arrived elsewhere was moved on before the burn, that the receipt supply did not change and that the module did not pause. The downtime window is set so that a move falls in the block that fixed the slashed power; a run where none did is repeated.

Delayed double-sign evidence goes through CometBFT and x/evidence in a second rehearsal. Its fixture keeps the consensus keys of four idle validators, and `scripts/rehearsal/equivocate` signs two conflicting precommits with one of them for a past height and broadcasts the evidence. It can only accuse a key it is given. The rehearsal accuses one validator for the height whose power was fixed in the block its stake arrived, another for the height before, the source for a height when it held the whole deposit, a fourth for a height after the moves, and a tombstoned one again. Each time it reads the module's stake from the block that fixed the power and checks that the pool lost 5% of that and the validator's own delegator 5% of its stake.

```sh
go build -o build/equivocate ./scripts/rehearsal/equivocate
scripts/rehearsal/check-xluna-double-sign build/terrad build/equivocate
```

### Roster and deposit switch

| Message | What it does |
| --- | --- |
| `MsgAddValidator` | Adds one or more validators, each with a weight, to the roster. |
| `MsgRemoveValidator` | Takes one or more validators off the roster. |
| `MsgSetParams` | Switches deposits on or off, and gives the module its first roster. |
| `MsgSchedulePolicyRevision` | Replaces the whole weight table for a chosen future epoch and sets the commission ceiling. |

`MsgAddValidator` and `MsgRemoveValidator` are how a roster changes. Each takes a list, so one message adds or removes several validators:

```json
{"@type": "/phoenix.liquidstaking.v1.MsgAddValidator", "authority": "<gov module account>",
 "validators": [{"validator": "terravaloper1...", "weight": "1"}, {"validator": "terravaloper1...", "weight": "2"}]}
{"@type": "/phoenix.liquidstaking.v1.MsgRemoveValidator", "authority": "<gov module account>",
 "validators": ["terravaloper1...", "terravaloper1..."]}
```

Each message takes the newest roster governance has decided on, whether it is active yet or not, applies the change and schedules the result as the next policy revision. The revision takes effect at the next epoch boundary, or with the roster it edits if that one is scheduled for later, and the response names its version and epoch. Nothing is redelegated in the transaction itself: from that boundary the module moves its stake toward the new targets a page a block, by the same redelegation and under the same limits as any other rebalance, and a removed validator's stake goes to the others or leaves through exits. A validator without a target is emptied whatever it holds: `movement_deadband_bps` does not apply to it or to the deficits its stake goes to, so a drain that a movement budget spreads over several epochs still finishes. `q liquidstaking policy` shows the scheduled revision and `q liquidstaking movement` the plan.

An addition is refused if a validator is already on the roster, is named twice, has zero weight or is not a validator x/staking knows; it does not have to be bonded, because eligibility is decided at each cutoff. A removal is refused if a validator is not on the roster or if none would remain. Both are refused if the result would exceed `max_tracked_validators`. To change a validator's weight, remove it and add it again in one proposal: both revisions name the same epoch, only the second takes effect, and the stake moves once.

`MsgSetParams` carries `enabled` and `targets`. `enabled: false` switches deposits off and `enabled: true` switches them on; the setting is the parameter `deposits_disabled`. While deposits are off a new deposit fails with `deposits are switched off by governance`. Redemptions, claims, donations, settlement, rebalancing and the invariant check go on, and a retry of a deposit already made still returns its stored result. This switch is governance's decision. It is separate from the automatic pause, which the module sets itself when its records stop matching the chain and which `MsgClearPause` lifts. `targets` gives the module its first roster, as `MsgAddValidator` would. Once there is a roster, `targets` must be empty or repeat it, and a message that tries to change it fails and leaves the switch alone.

`MsgSchedulePolicyRevision` remains for what the other messages do not do: replacing the whole table at once, choosing a later epoch, and setting `max_commission_rate`, above which a validator receives no target and no stake. Additions and removals carry the ceiling of the roster they edit.

A revision replaces every scheduled revision that names the same epoch or a later one, whichever message scheduled it: those have a lower version and could never take effect once the new one is active. A scheduled revision for an earlier epoch is kept and takes effect first.

To watch these work on a running node, run the rehearsal. The module starts with no roster and four validators are bonded. Six proposals pass through real voting periods: `MsgSetParams` configures two validators, `MsgAddValidator` adds two more with weights 1 and 2, `MsgRemoveValidator` removes the first two, `MsgSetParams` switches deposits off and then on, and a last `MsgSetParams` that names a different roster fails. After each roster change the fixture waits for the delegations x/staking reports to match the weights, and the outside checker follows every block.

```sh
scripts/rehearsal/check-xluna-roster build/terrad
```

### Governance tally

An xLUNA holder cannot vote with the LUNA behind the receipt: the delegation belongs to the module, and the module does not vote. The parameter `exclude_stake_from_governance` decides what that stake counts for instead.

| `exclude_stake_from_governance` | A validator that votes | Bonded total that quorum is measured against |
| --- | --- | --- |
| `false`, the setting the module starts with | carries the module's delegation to it, as it carries any delegator's who did not vote | includes the module's stake |
| `true` | carries nothing of the module's | leaves the module's stake out |

With `false` the tally is the SDK's own, unchanged. Quorum works as on a chain without the module, and the policy weights that place the pool's stake also place its voting power: a validator's vote grows with what the module delegates to it. A native delegator who disagrees with a validator can vote and take their stake out of its vote; an xLUNA holder cannot.

With `true` nobody votes with the pool's stake, and quorum, threshold and veto are measured over stake that can vote. A proposal then passes on a smaller share of all bonded stake: `quorum × threshold × (1 − p)` of it voting Yes when the pool holds fraction p.

A tally reads the parameter when the proposal's voting period ends, so a change applies to every proposal still open, and the proposal that changes it is itself tallied under the old setting. Change it with `/phoenix.liquidstaking.v1.MsgUpdateParams` from the governance module account. The message replaces all the module's parameters, the deposit switch among them, so start from the current ones:

```sh
pledged q liquidstaking params --node "$RPC" -o json   # every governed limit, this switch among them
```

To watch the switch work on a running node, run its rehearsal. One validator holds 1,000 LUNA of its own, 3,000 from a native delegator and 2,000 from the module, and governance needs 60% of bonded stake to vote. Four proposals pass through real voting periods. The first turns the switch on and is tallied with the module's stake in the validator's vote, 6,000 Yes. A text proposal opened beside it, on which only the delegator votes, ends after the switch is on and passes with 3,000 of the 4,000 that can vote. The third turns the switch off and is tallied without the module's stake, 4,000 Yes. The same text proposal then fails quorum with 3,000 of 6,000.

```sh
scripts/rehearsal/check-xluna-governance-switch build/terrad
```

### Adversarial testing

Three things judge the module from outside its own records.

`TestAdversarialSequences` drives random sequences against the real application: deposits, exits, cancellations, claims, transfers, policy revisions, parameter changes, donations, halts of several epochs, downtime slashes, delayed double-sign evidence and unjailing. It keeps its own history of the stake at every validator, read from x/staking, so what a slash should cost does not come from the module. After every block the module must agree with x/staking and x/bank and a share must not have lost value. Every slash must cost the pool the slash fraction of what it held when the slashed power was fixed, and the validator's own delegators no more than their share. At the end every holder leaves and the LUNA must add up. It runs 24 seeds by default:

```sh
LIQUIDSTAKING_FUZZ_SEEDS=2000 LIQUIDSTAKING_FUZZ_STEPS=300 \
  go test ./x/liquidstaking/keeper -run TestAdversarialSequences -timeout 60m
```

`scripts/rehearsal/audit-xluna` checks a running chain block by block from what any node serves: the module's delegations, unbonding entries and account balances, the validators, and each block's events and evidence. The module's LUNA must change by exactly what was sent in and paid out; a loss must be the slash fraction of what the module held at each slashed validator when its power was fixed; a share of a slashed validator must fall by no more than the fraction; reported backing and supply must be x/staking's and x/bank's; the module must not be paused; boundaries must run on time and closed batches become claimable. The node has to keep the state of the heights checked. The movement and double-sign rehearsals run it over every block they make.

```sh
scripts/rehearsal/audit-xluna build/terrad --node tcp://host:26657 --from 1200 --to 1500
scripts/rehearsal/audit-xluna build/terrad --node tcp://host:26657 --follow
```

`scripts/rehearsal/soak-xluna` is a holder that behaves badly on purpose, for a live network: exits of any size and to other recipients, many one-unit redemption records for fresh addresses, cancellations, claims, donations, a deposit and an exit placed just before a boundary, and sends to the module's accounts that the chain must refuse. It needs funded keys in a test keyring and judges nothing but those refusals, so run the checker beside it.

```sh
scripts/rehearsal/soak-xluna build/terrad --node tcp://host:26657 --chain-id <id> \
  --home ~/.soak --keys soak-1,soak-2,soak-3 --hours 24 --fees 5000uluna
```

`scripts/rehearsal/check-xluna-network` puts the three together on a local network of five validator processes. The holder trades while one validator is killed until it is slashed for downtime and then revived, a second is accused of a double-sign with its own key, a third is killed and revived, and the first is accused of a double-sign from before its downtime slash. The checker follows every block. At the end the holder leaves, waits out the unbonding time and claims. The run passes if the checker found nothing, every record was paid, only the locked shares remain and every node reports the same app hash. It takes about seven minutes.

```sh
scripts/rehearsal/check-xluna-network build/terrad build/equivocate
```

```sh
make build
scripts/rehearsal/check-xluna-movement build/pledged
```

Run the keeper checks separately with:

```sh
GOTOOLCHAIN="go$(cat .go-version)" GOWORK=off go test -mod=readonly ./x/liquidstaking/... -count=1
```

Regenerate the module's Protobuf code with `scripts/protocgen-liquidstaking.sh`, which needs `buf` and `protoc-gen-gocosmos` on the path.
