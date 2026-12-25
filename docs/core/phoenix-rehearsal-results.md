# Phoenix v2.22.2 upgrade rehearsal results

Local observations on 23 December 2026. Upstream #39 at b759d14 is the development base. The source baseline for the old daemon is Phoenix f139910. This is a pre-release record. Keep the public RC8 build on hold until the unresolved checks in [tracker #70](https://github.com/PFC-Validator/pledge/issues/70) have evidence.

See the [PR #72 rerun](evidence/pr72-8912273/README.md) for the later build, simulator checks, wallet results and replay files. The earlier measurements below describe separate runs.

## Local verification

The integrated application sweep passed all ten packages containing tests
under `go test -p 3 -mod=readonly -count=1 ./app/...`. The separate
liquid staking suite also passed. The four-chain TestPMF run on the
same development image passed all nine subtests in 379.53 seconds.
This covered multi-hop receipt, governance changes, both quota directions,
destination error rollback, terminal timeout rollback and successful
delivery after removal of limits. It ran on four development nodes.
Only the two-chain test crossed the version boundary.

| Issue | Observation | Remaining coverage |
| --- | --- | --- |
| #54 | Two migrations produced identical auth exports. Old numbers and sequences survived. Fresh IDs were 14, 15 and 16 in the combined fixture with a vesting donor. The deleted high-water mark survived export/import. Creation and indexing increased from 10,713 to 13,740 SDK gas. | Repeat against the final Phoenix snapshot. |
| #55 | Fresh wallets signed three committed transactions each. See the matrix below. | Additional wallet, device, multisig, offline and custody combinations. |
| #56 | A 3,000 uluna account carried 1,000 locked through upgrade, sent 500 and donated its locked amount. The remaining 1,500 was spendable. | External wallet and historical transaction rendering. |
| #57 | Both contract query formats passed. At 32 delegations a live rate read cost 90,774 SDK gas, a committed read 1,075 and a refresh 94,524. | Check production contract gas budgets and acceptable age. |
| #58, #68 | Keeper and gateway checks cover old and current paths, ordered hops, factory denoms, pagination, escrow, fixed and omitted init messages and malformed input. | Cold Station and Ping.pub clients, real route selection and deployment pipelines. |
| #59, #62 | Both decoders matched transaction events and 13 block events at each of heights 67 and 70 in the first combined run. A recorded Pledge-2 block at 24327011 recovered 25 of 25 finalization events in the projected response. Single and duplicate proposal type URLs matched submitted order before and after upgrade. | Production dashboards, replay and backfill assessment. |
| #60 | At Phoenix height 24332313 none of the four active or deposit proposals contained affected payloads. Legacy auth and staking updates failed execution, mint succeeded with omitted cap. Current full templates passed. | Refresh the pending queue and use the [updated templates](governance-params.md). |
| #61 | The disposable validator scheduled rotation at 6 and switched at 8. Votes continued, misses stayed at zero, fee and cooldown applied, restart and guarded export/import passed. | Verify actual monitoring, explorer history and alerts. See [rotation](validator-rotation.md). |
| #63–65 | Migrated sponsorship survived and expired. Authorization cleanup covered 401 simultaneous expirations. Signed height equality changed from success to code 30 at CheckTx and ReCheckTx. Timestamp equality gave code 42. | Live mempool and replacement clients. See [grant and timeout checks](../../scripts/rehearsal/grants-and-timeouts.md). |
| #66 | All three Comet broadcast methods reject before mempool admission during sync. Local admission tests covered lag, stall and identity mismatch. | Rolling restart, state sync, backend failover and ambiguous submission reconciliation through actual clients. |
| #67 | Pinned inventory and [two-chain upgrade](../../interchaintest/UPGRADE.md) passed. Delivery, refund, relayer restart, reverse transfer and escrow reconciled at the height 108 upgrade. | Hooks, ICA, Wasm channels, live fee/payee data, counterparties and relay matrix. |
| #69 | Candidate and reopened candidate matched all 62 hashes with 3,308 transactions each. Under concurrent development load the saturated candidate p95 was 418 ms, versus 389 ms for the control with refresh disabled. | These are in-process timings. Require matched network testing, production settings, IBC, disk restart and inclusion latency. See [benchmark](../../app/capacity/README.md). |

## Signing matrix

On a disposable chain upgraded at height 46, each fresh account signed a bank send, a Wasm execution and a second bank send. The daemon independently verified account number and final sequence 3. The patch validating malformed BuildAddress requests was added after this first signing run.

| Client | Account | Mode | Result |
| --- | --- | --- | --- |
| terrad | Legacy ID 9 | CLI default | Passed before and after upgrade |
| terrad | Fresh ID 14 | CLI default | Passed including restart |
| CosmJS 0.38.1 | Fresh ID 17 | Direct | Passed |
| CosmJS 0.38.1 | Fresh ID 18 | Amino | Passed |
| CosmJS 0.39.0 | Fresh ID 19 | Direct | Passed |
| CosmJS 0.39.0 | Fresh | Amino | Untested, Wasm Amino package absent from this installation |
| Feather.js 1.0.0-beta.4 | Fresh IDs 13 and 14 on a separate development fixture | Direct and Amino | Passed with a local broadcaster |
| Pledge Wallet signing code 6ffb01c | Fresh ID 15 on that fixture | Direct secp256k1 | Passed with a local broadcaster |
| Station and Pledge Wallet UIs, Terra.js, Keplr, Leap, hardware and custody | Legacy and fresh | Supported modes | Untested |

See the [compatibility guide](phoenix-compatibility.md) for reproduction, routing, writer readiness and replay. Use decimal strings or bigint for full uint64 values. The small IDs in the table do not prove lossless high-ID signing. Offline Direct and Amino round trips with 0.39.0 preserved 0, 2^53−1, 2^53+1 and 2^64−1. With 0.38.1 the last two values lost precision as JavaScript numbers. Reject unsafe conversions before invoking a signer.

## Restart admission

In a combined run with fee sponsorship the validator returned the correct account number and sequence through auth queries immediately after restart. A subsequent bank send failed signature verification with account number 0. SDK BaseApp initializes CheckTx with an empty header and the signature decorator uses account number zero at height zero. Commit installs the new header. Require the node to leave sync and advance a block before admitting writes. This operational guard belongs in backend selection. A direct RPC client can still encounter this window.

A second run using the merged changes at 7c5176b and this readiness check upgraded at height 60. The existing ID remained 9, new CLI accounts received 15–17 and the three signing combinations in the matrix received 18–20. All nine CosmJS transactions committed. The migrated grant succeeded before expiry and the expired grant was denied without consuming sequence. The second sponsor succeeded. Both decoders returned 13 events each at heights 80 and 82.

In the first fee sponsorship run, both CosmJS versions decoded 13 finalization events on Phoenix at heights 13 and 15 using the modern decoder. At heights 81 and 84 on the upgraded daemon, the modern and legacy decoders both returned 13 events and identical transaction event arrays.

## Pre-build review of #71

The earlier development binary was reused. The new Go status handler has
only been patch-checked and formatted. No binary with this handler has been
built. Its behavior still needs verification after review. The source for
the earlier rehearsals was carried over onto Pledge v2.23 while preserving
the release workflows, CI tools and container packaging from Pledge.

Both Station lockfiles inspected pin Feather.js 1.0.0-beta.4. On a fresh
loopback chain each of the three added signing paths above signed two
1 uluna sends around a Wasm enqueue of 7. After three fees of 1 uluna the
starting 10,000 uluna was 9,995 and the sequence was 3. The contract sum
advanced from 0 to 7, 14 and 21. A separate Stargate broadcaster using an
explicit Comet38Client handled the signed bytes. This test does not exercise
Station's account fetch, browser prompts or wallet receipt logic.

CosmJS 0.36.2 and 0.37.0 reproduced the base64 receipt error on native
0.39.0. Explicit Comet38Client and a local status-only proxy each passed
two sends and a Wasm execution using 0.36.2. The proxy smoke test passed
GET, JSON-RPC, batch, WebSocket status and NewBlock, plus receipt, search
and block result checks with 0.36.2, 0.37.0, 0.38.0 and 0.39.0.
Run [the smoke test](phoenix-compatibility.md) against the compiled
handler and each failover backend before enabling it for users.

Hermes 1.13.2+5e78a4249 warned that native 0.39.0 was unrecognized and
defaulted to 0.37. It accepted an explicit chain setting
`compat_mode = '0.38'`. The keyless bank transaction event lookup and
client inventory returned empty lists as expected on a fresh fixture.
These checks establish connectivity only. The packet rehearsal used rly,
so Hermes packet delivery and production alerts remain open.

Ping.pub's block page currently falls back to finalization events when
begin events are empty, then reads end events separately. Check end-only
blocks for double display before rollout. Count finalization events once
when present, otherwise use the two legacy arrays. The deployed dashboard
and historical backfill have not been verified.

## Follow-up to the security handoff

The reviewed PR head was `8227a472a63fd18d9eed6d1bf995edc3a0c37b24`.
The writer fix and tests below are at `5894a18faa4356471285cd7cd71db63af0c2ed7e`.
These were isolated checks on 23 December 2026. The existing Go 1.27.5
development daemon reported VCS revision
`bc580168fb37af64309029689279ae31e4cea898` with a clean source tree.
Its SHA-256 was `309e30817698ca9a4c6e20370754109d809c23ab594aca70ed0f7498ee909fec`.
It predates the wallet RPC override. No candidate was built here.

### Writer selection and payment recovery

The reviewed check-writer lines 17–26 accepted two independent loopback
histories with chain ID writer-check-1. Each had its own validator and
genesis. The tips both reached 7, although their block 2 hashes differed.
The probe returned success. This is a routing correctness defect of moderate
operational impact when a stale environment with a reused network ID is
still available. A writer could submit to the wrong history. No production
misrouting or consensus defect was observed.

The corrected probe rejected the same setup at height 7. It compares the
block hash at the lower observed tip with an independent trusted reference.
If multiple environments share IDs, operators must still identify the
correct reference out of band. The probe cannot protect against two
misconfigured endpoints following the same wrong history.

Run from the repository root with an existing test daemon and the installed
0.36.2 tendermint-rpc package directory. The fixture signs one transfer
using disposable keys. It binds only loopback ports.

```sh
python3 scripts/rehearsal/test_writer.py
scripts/rehearsal/check-payment-recovery "$DAEMON" --legacy-rpc "$RPC_036"
```

All five admission tests passed. On the two-node fixture the writer and
reference agreed at 15. One 13 uluna transfer passed CheckTx and committed
at 17. The relay closed the connection without returning the response.
The stopped writer was excluded. A direct query of the validator found
the original hash
`DD01F9C5EA97CC8B80F4AF5558BF3AD0D741AA86B8F15C0F28E097D549A7A0A5`.
CosmJS 0.36.2 automatic selection reproduced the receipt decoding error
for that committed transaction. After restart both nodes agreed at 30.
The sender's sequence had advanced once, the recipient held 13 uluna,
and the restarted writer returned the same successful hash. No replacement
was signed. This exercises a reference recovery flow. The wallet and
backend routing owners still need to demonstrate the same behavior in
their actual clients and load balancers.

### End-only events

The recorded rotation block 8 had 14 events, including one end-block
apply_cons_pubkey_rotation. A synthetic case kept only that event in
both end_block_events and finalize_block_events and omitted begin_block_events.
The check-block-events.cjs decoder comparison passed the original and
synthetic cases with CosmJS 0.36.2, 0.37.0, 0.38.0 and 0.39.0.
The original fixture SHA-256 was
`6898e7d77755f6e750cae8a40df3867fe1cd35daafaee6f1c88a6e97ffed2679`.

The separate Ping.pub source at `e0af7a805b68557ee3ef248fbe55c00cf3042186`,
`src/modules/[chain]/block/[height].vue` lines 124–126 and 315–321,
falls back to the finalization array when the begin array is empty and
also renders the end array. Replaying those selection expressions on
the synthetic case produced two entries for one event. This is a low
impact display risk. It does not establish duplicate payments, duplicate
alerts or a deployed UI failure. The explorer owner should select either
the combined view or the two phase views, including end-only blocks.
Production replay must still verify ordered identity and suppression of
historical notifications.

### Outstanding release checks

- Run TestCommittedRateRecoversOnFollowingBlock after build approval. It
  injects a failed refresh and checks both preservation of the previous
  observation and resumption on the next block. Consumers must specify
  their accepted age in blocks, reject absent or future observations and
  reject quotes beyond that age. Verify actual alert delivery. No common
  maximum age is assumed for unrelated consumers.
- Record the final commit, toolchain, lockfile and patch hashes and native
  artifact digest. Use an isolated checkout with freshly prepared overlays.
  Run the Go suites, Comet status tests and transport checks on both native
  and compatibility endpoints. Include rollback, reconnection and failover.
- At cutover, refresh governance and IBC inventories and compare old and
  new accounts, parameters, balances, escrow and signer heights on a fresh
  Phoenix snapshot. Require operator agreement on load and latency limits.
  Current dependency advisory reachability remains unassessed.
