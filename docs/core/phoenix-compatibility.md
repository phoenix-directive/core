# Phoenix upgrade compatibility

Use a direct Phoenix v2.22.2 upgrade. A database with the former RC7 account allocator has a different history and is outside this rehearsal. Keep unsigned transaction account numbers in decimal strings or uint64 throughout. Never renumber existing accounts. Require a client that preserves the full value for high IDs. Test wallets with temporary accounts only.

## Reproduce the local checks

Run from the prepared source tree. Use one trusted node_modules directory per installed CosmJS version. The Wasm Amino leg requires @cosmjs/cosmwasm-stargate in that installation. An omitted leg has no result.

```sh
scripts/rehearsal/check-core-upgrade "$PHOENIX" build/terrad \
  --grants --events "$OUTPUT" --cosmjs "$MODULES_038" --cosmjs "$MODULES_039"
node scripts/rehearsal/check-account-encoding.cjs "$MODULES_038" "$MODULES_039"
for file in "$OUTPUT"/baseline-*.json; do
  node scripts/rehearsal/check-block-events.cjs --phoenix "$file" \
    "$MODULES_038/@cosmjs/tendermint-rpc" "$MODULES_039/@cosmjs/tendermint-rpc"
done
for file in "$OUTPUT"/candidate-*.json; do
  node scripts/rehearsal/check-block-events.cjs "$file" \
    "$MODULES_038/@cosmjs/tendermint-rpc" "$MODULES_039/@cosmjs/tendermint-rpc"
done
go test -count=1 ./app/keepers ./app/upgrades/v2.23 ./app/custom_queriers ./x/liquidstaking/...
python3 scripts/rehearsal/test_writer.py
```

### REST and protobuf

The transfer service accepts DenomTrace and DenomTraces alongside Denom and Denoms. Reconstruct the old path from ordered hops and keep every slash in the base denomination. Use the returned pagination key unchanged. Both escrow URLs route to the same query.

- Legacy `/ibc/apps/transfer/v1/denoms/{denom}/total_escrow`
- Current `/ibc/apps/transfer/v1/total_escrow/{denom}`

For deterministic Wasm deployment, both `/cosmwasm/wasm/v1/contract/build_address` and `/cosmwasm/wasm/v1/build_address` accept the same query string. Use a hex code hash, Terra creator address and hex salt. When fix_msg is true, include the exact base64 init bytes with URL escaping. Otherwise omit init_args.

```sh
curl -fsSG "$REST/cosmwasm/wasm/v1/contract/build_address" \
  --data-urlencode "code_hash=$HASH" --data-urlencode "creator_address=$CREATOR" \
  --data-urlencode 'salt=01' --data-urlencode 'init_args=e30='
```

### Replaying events

Use finalize_block_events when present. Otherwise concatenate begin_block_events and end_block_events. Reading all three doubles events. Read txs_results separately. The fallback maps unmarked pre-block events to the beginning of the block. Pin the endpoint, chain ID and block hash during replay. Key rows by chain, block hash, block or transaction scope, transaction index and event ordinal. Upsert by that key and checkpoint only after committing the entire block. Verify against raw types and ordered attributes before advancing. Reconcile any index built with the 0.37 decoder against raw finalization events from the first affected height.

Split proposal_messages on commas, discard empty strings and preserve both order and repeated URLs. The old and restored encodings start with a comma for nonempty proposals. Compare the result to the on-chain message list. Rebuild derived alerts without sending historical notifications.

### Writer admission and ambiguous submissions

Run `scripts/rehearsal/check-writer CHAIN_ID DIRECT_RPC REFERENCE_RPC` for each backend. The reference must be an independent trusted node. The default requires a stable node ID, a progressing height over 15 seconds, both nodes caught up and a difference of at most two blocks. The two endpoints must agree on the block hash at the lower observed tip. If their heights differ, the leading endpoint must serve that block. Reject missing or mismatched history even when the chain IDs match. Confirm the reference itself is on the intended network after a reset. Tune the interval and lag to the network. Remove failed backends from the writer pool. Require repeated successful checks after a restart. A status probe can race with a restart. Keep the Comet broadcast guard enabled.

Persist the signed bytes, their transaction hash, sender, sequence and timeout before sending. A catching-up rejection before admission permits retrying those same bytes through a ready endpoint. After a disconnect, timeout or ambiguous result, first query the original hash on a healthy indexing endpoint and check the committed sender sequence. CheckTx success alone does not prove execution. A missing index record alone does not prove absence. If the sequence changed, reconcile block history before taking any further action. Keep a single pending payment record until inclusion or conclusive expiry. Never automatically sign another payment on an uncertain result.

### IBC preflight

`scripts/rehearsal/inventory-ibc REST HEIGHT OUTPUT_DIRECTORY` pins every page. Use a direct REST endpoint that serves the requested block and historical state. The scan checks the block ID before caching each batch of completed queries and before reporting results. Resuming reuses only data from the same endpoint, chain ID, height and block hash. Older height-only caches are ignored. An `upgraded` value of `null` means the response lacks upgrade sequences, as on IBC v11. Check outstanding upgrades on the pre-upgrade chain. At Phoenix height 24332348 there were 395 open channels (176 transfer, 175 Wasm, 42 ICA host, 2 ICA controller), 20 closed, 39 init and 179 try-open. All upgrade sequences were zero. The 442 clients comprised 441 Tendermint and one localhost. There were 92 outstanding outgoing commitments across 35 channels. A commitment may await an acknowledgement or timeout. Check the counterparties as well. Refresh this snapshot immediately before scheduling.

Pause channel upgrades and coordinate with counterparties before crossing the boundary. The v11 service drops the old channel upgrade handshake, UpdateChannelParams and PruneAcknowledgements. Finish or cancel pending upgrades using supported tooling before switching. Verify ordinary packet relay, acknowledgements, timeout refunds, client updates, balances, payees and fees separately. A successful transfer alone says nothing about channel maintenance support.

### Existing wallets and CosmJS receipt decoding (#71)

CosmJS 0.36.2 and 0.37.0 pick Tendermint34Client when the node reports
0.39.0. That client tries to read plain text event attributes as base64.
A successful payment can then look like a failure. A decode error is an
unknown outcome. Look up the signed hash before considering a replacement.

Prefer an explicit Comet38Client when the app controls client creation.
For automatic detection, the proposed compatibility mode is **off by
default**. Only on a dedicated wallet-facing RPC process set
`PLEDGE_WALLET_RPC_CHAIN_ID` to the exact consensus chain ID, then restart
that process. The deployment's nickname may differ from its chain ID.
Keep the variable unset for operators, validators, indexers and relayers.
Use isolated endpoints even when separate test networks share a chain ID.

The Comet status route checks both the network and the native version.
For the selected network with native status 0.39.0 it returns
`0.38.0+pledge.rpc.comet.0.40.1` in the response copy. The prefix selects
a decoder. Do not infer the installed software version from this endpoint.
Internal status calls, P2P handshakes, consensus versions, transactions
and event bytes remain unchanged. The shared route covers GET, JSON-RPC,
batch and WebSocket status. Clear the variable and restart to roll back.
Reconnect clients after switching endpoints because detection occurs at
connection time. Check all backends before allowing failover.

After review, test both native and compatibility endpoints. Use a successful
indexed transaction with events and the installed tendermint-rpc package
directories. On the native endpoint, older clients should reproduce the
failure. Use the explicit decoder or a compatible endpoint to check its hash.

```sh
node scripts/rehearsal/check-wallet-rpc.mjs "$WALLET_RPC" "$CHAIN_ID" \
  0.38.0+pledge.rpc.comet.0.40.1 "$TX_HASH" "$RPC_036" "$RPC_037" "$RPC_038" "$RPC_039"
```

The smoke test uses Node 22.4+ and checks the status transports, transaction
hash, execution code, search and ordered event attributes. It sends no
transactions. Run the Comet TestWalletStatus regression against the prepared
dependency during the approved build phase. It also waits up to 30 seconds for a NewBlock subscription event.

### Recovery at the upgrade boundary

Before the halt, record the source chain, genesis identity, plan and height,
a trusted block hash and corresponding application hash, software digests
and each validator's last signed height, round and step. Preserve a verified
pre-upgrade snapshot and recovery source separately from the working store.
Never copy live signer material into rehearsal nodes.

If migration or post-upgrade validation fails, remove affected writers,
isolate the affected signer and preserve the store, WAL, logs and durable
signing state. Determine the last canonical commit with independent peers.
Do not run the old binary on a migrated database or rewind signing state.

* Before any candidate block has been finalized, operators must agree on
  the canonical boundary and the active on-chain plan. Reproduce recovery
  on an isolated, unsigned copy from the verified pre-upgrade state. A
  scheduled upgrade can halt the old binary again. A corrected upgrade
  binary or a coordinated chain decision may be required.
* Once candidate blocks are finalized, recover forward from a compatible
  snapshot or replay the canonical transition with the approved binaries.
  Never revert finalized history locally.

Before enabling a signer, verify the original signer is fenced and reconcile
its durable height, round and step with the restored node. If the signer
is ahead, keep signing disabled and investigate WAL recovery and canonical
catch-up. Restore writer admission only after peers agree on block history,
the node progresses and the transaction and balance checks pass. Reconcile
pending submissions by their original hashes before accepting replacements.
