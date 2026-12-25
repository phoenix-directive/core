# Parameter proposals across the v2.23 migration

A full `MsgUpdateParams` replaces every parameter in its module. Refresh the
query immediately before preparing a proposal, compare against outstanding
changes and recheck before voting. Never replay a v2.22.2 parameter file across
this boundary.

## Proposal inventory

On 23 December 2026, the Phoenix REST endpoint
`https://terra-rest.publicnode.com/cosmos/gov/v1/proposals` returned these
complete pages at block 24332313. Both pagination keys were empty.

| proposal_status | Proposals | Auth, staking or mint updates |
| --- | --- | --- |
| 1 (deposit) | 4870, no messages | 0 |
| 2 (voting) | 4868 Wasm upload permission, 4869 Wasm migration, 4872 software upgrade | 0 |

Proposal 4872 targets v2.22.2 at 24418500. This sample cannot establish
the later v2.23 cutover queue. Repeat both GET requests on the target chain
before scheduling and again at the boundary. Pin a common height with the
`x-cosmos-block-height` header, check the returned block height and follow
`pagination.next_key` until empty. Inspect nested messages as well as direct
updates. Coordinate replacement with proposers if any older payload would
execute after the upgrade. A successful vote cannot repair an incomplete
message.

## Generate a complete template

Use the candidate CLI against upgraded state. For example, to prepare an
unsigned local staking draft with a deliberate edit to `max_entries`, choose
the desired value and deposit before running the following.

```sh
terrad query staking params --node "$RPC" -o json > staking.json
scripts/rehearsal/governance_params.py staking staking.json '{"max_entries":8}' \
  --deposit "$DEPOSIT" --title 'Update staking entry limit' \
  --summary 'Allow eight entries per pair' > proposal.json
```

The helper accepts `auth`, `staking` and `mint` plus their complete query responses.
For auth a sample edit is `{"max_memo_characters":"258"}`. For mint a sample
edit is `{"blocks_per_year":"6311521"}`. Preserve the JSON number and string
types from the original response. Changes to `max_supply` require particular
care because `"0"` removes a cap.

After a wallet, bot or multisig assembles the transaction, decode its exact
protobuf bytes with `terrad tx decode "$TX_BASE64" -o json > decoded.json`.
Run the same helper with the original query and edits plus
`--verify decoded.json`. A mismatched nested proposal message fails the
comparison. Only the duration spelling is normalized between Go query output
and protobuf seconds. Independently check proposer, chain, fee, deposit,
metadata, title, summary and signing details. This comparison covers the
parameter messages only.

## Isolated execution test

Run `scripts/rehearsal/check-params-upgrade /path/to/v2.22.2/terrad build/terrad`
before release. The fixture creates a temporary local validator, schedules
v2.23, submits and votes on three v2.22.2 proposals and checks they are in
voting before the upgrade. The upgraded chain then executes their persisted
protobuf messages.

| Module | Legacy result on the upgraded fixture | Complete template |
| --- | --- | --- |
| auth | Failed with zero ML-DSA-65 verification cost, original settings unchanged | Preserve `sig_verify_cost_mldsa65` (750 on migration) |
| staking | Failed with an invalid empty denomination, original settings unchanged | Preserve positive `key_rotation_fee` in the bond denomination (1000000uluna on this fixture) |
| mint | Passed, omitted `max_supply` became zero | Preserve the actual cap, including explicit `"0"` for uncapped |

The final proposal checks all three complete updates through CLI generation,
protobuf encode/decode, governance execution and exact parameter readback.
External wallet and multisig implementations require their own decoded
transaction samples.
