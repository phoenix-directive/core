# Consensus key rotation rehearsal

Run on a local candidate before enabling operator workflows. The test creates a
fresh one-validator chain and two disposable Ed25519 keys in a temporary
directory. No existing validator home or network endpoint is accepted. A
single-validator chain pauses during handoff because the replacement must sign
the activation block.

```sh
scripts/rehearsal/check-validator-rotation build/terrad --evidence ./rotation-rpc
for file in ./rotation-rpc/*.json
do
  node scripts/rehearsal/check-block-events.cjs "$file" "$COSMJS_RPC"
done
```

Set `COSMJS_RPC` to an installed `@cosmjs/tendermint-rpc` directory. Use a fresh
evidence directory each run. Each JSON-RPC response contains one public block
result, including transaction and finalization events.

## Handoff and monitoring checks

1. Record the operator, old consensus address, voting power, signing info and
   outstanding rewards. Read the live staking fee and confirm the new key has
   never signed. Keep the operator as the persistent identity.
2. The successful rotation transaction emits `rotate_cons_pubkey`. Store the
   old and new addresses with the reported `apply_height`. A scheduled
   rotation alone does not change vote attribution. The fixture checks that
   the operator paid the configured fee exactly once.
3. The fixture stops the old process after it has signed the last block before
   activation. It starts the replacement with its own fresh signing state.
   Check raw Comet validator sets and commit signatures at each boundary.
   The first new vote should match the reported height. Confirm matching
   `apply_cons_pubkey_rotation` in that block's finalization events.
4. For alerts and history, count one expected vote per operator per height.
   Attribute heights before activation to the old address, then use the new
   address through its next rotation. Resolve a commit by the height it signs.
   Deduplicate the same finalization event returned through modern and
   legacy RPC fields. Alert on missing signatures or a mismatched validator
   set. Retain historical mapping even after the on-chain cooldown expires.
5. Verify the old signing-info query no longer resolves. Confirm that the new
   signing info preserves the start height and missed count while the offset
   advances. Query rewards with the same operator. An immediate second
   rotation must fail without another fee.
6. Restart and verify another commit. Before import, ensure the signer is
   behind the export's initial height. Stopping between precommit and
   application commit can leave the signer one height ahead of the snapshot.
   Resume the original database and consensus WAL to finish that block.
   Never rewind or clear signing state. The fixture refuses import if this
   check keeps failing. It verifies the old-address history in exported
   staking state and checks new-key votes and cooldown after import.

The test observes the node, CLI and RPC decoders. Separately compare production
indexer rows, explorer reward displays and alert delivery against these heights
before scheduling a live rotation.

## Local evidence, 23 December 2026

The combined candidate scheduled rotation at height 6 and activated at 8.
Power remained 100 and the fee was 1000000uluna. The old key signed heights
6 and 7, the replacement signed heights 8 through 10, and the missed count
stayed zero. Outstanding operator rewards rose from 23.52 to 70.56uluna.
The new identity signed again after restart and export/import, and the
cooldown rejected a second rotation in both states. CosmJS 0.39.0's
Tendermint 0.37 and Comet 0.38 decoders agreed on the ordered event arrays
for all three heights, with 13, 13 and 14 block events respectively.
