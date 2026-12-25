# RC8 application capacity rehearsal

Run from the repository root with the pinned overlays in place.

```sh
PLEDGE_CAPACITY=1 GOMAXPROCS=3 GOPROXY=off go test -ldflags="-s -w" -mod=readonly -p 3 -count=1 -v -run '^TestBlockCapacity$' ./app/capacity
```

The local control runs the same binary with just the module manager's end
blockers. This isolates the app's additional rate refresh. The two candidate
runs use the full end blocker. All three initialize the same synthetic
genesis, fresh in-memory application DB and temporary Wasm home. The last
candidate reopens the committed DB at height 32 with a copied Wasm home.
The test checks both candidates' hashes at all 62 heights.

* Go 1.27.5 on darwin/arm64, SDK 0.55.2 and wasmd 0.70.6 with repository
  overlays, wasmvm 3.0.10 and CometBFT 0.40.1 ABCI types.
* The app enables optimistic execution. The default serial transaction
  runner and disabled block gas meter apply. The SDK NoOpMempool proposal
  selector uses declared gas. The fixture sets 100,000,000 gas and 200,000
  bytes and offers the full byte limit to PrepareProposal.
* Heights 1 and 2 install a reflect contract and send eight signed deposits
  of 1 LUNA each. Genesis gives eight equal-weight validators 1 LUNA each
  and enables the full pool cap. The test verifies eight actual delegations.
  Height 47 hits the first epoch boundary during saturation.
* Heights 3–32 offer 10 transactions per block. Heights 33–62 offer 110.
  The test requires exactly 100 selected in saturation. Each signed direct
  transaction requests one million gas. Four of every five transactions are
  native sends, including one new recipient, and one invokes Wasm to relay
  funds. Unselected work is discarded. One post-commit Wasm live rate query
  per block is measured separately.
* Timing spans PrepareProposal, ProcessProposal, FinalizeBlock and Commit.
  Signing and the time to reopen are excluded. End time includes all end
  blockers. Byte counts sum selected raw transaction lengths. Reported
  percentiles use nearest rank, so p99 is the slowest of 30 samples.

## Release checks

Require zero execution failures, no skipped refreshes, the expected
selection count, a successful epoch advance and identical candidate app
hashes through the restart. The benchmark stops on any of these failures.
For a network trial, proposed performance targets are p99 application
processing below half the intended block interval and no more than 10%
p95 regression on matched hardware. Confirm these thresholds before signoff.

Keep #69 open pending a matching Phoenix v2.22.2 and integrated candidate
network trial with deployed app.toml, real consensus settings, disk-backed
restart, peer hash checks, production-like account and validator data, IBC
packets, CheckTx and submission-to-inclusion measurement. Local execution
rates exclude consensus, persistence latency and network traffic.

## Local observation on 5eafea2 plus this harness

One run on a shared development host yielded the following timings in ms.
All 3,308 included transactions per run succeeded. The candidate applications
agreed at all heights through the reopen. Their final hash was
`CBB2293C95917BB4616911F1D7F88BCEBF7E6ADCC40D1D65D4BE1D67667DC44C`.

| Run | Phase | p50 | p95 | p99 | Mean end | App tx/s |
|---|---|---:|---:|---:|---:|---:|
| Control | Steady | 7.10 | 19.50 | 27.19 | 0.57 | 1060 |
| Candidate | Steady | 8.05 | 20.09 | 22.75 | 0.70 | 1047 |
| Reopen run | Steady | 6.73 | 21.60 | 24.05 | 1.23 | 1095 |
| Control | Saturated | 97.12 | 222.22 | 253.67 | 3.39 | 951 |
| Candidate | Saturated | 56.44 | 95.60 | 156.61 | 0.87 | 1563 |
| Reopen run | Saturated | 58.50 | 90.12 | 104.07 | 2.13 | 1607 |

All runs averaged 3,466 bytes and 974,947 gas used per steady block
with 10,000,000 wanted. Saturated blocks averaged 34,700 bytes and
9,754,212 gas used with the full 100,000,000 wanted. Proposal selection
excluded 10 of 110 supplied transactions per saturated block despite the
large gap between gas used and gas wanted.

Height 47 took 52.59 ms including 2.07 ms in end blockers for the
uninterrupted candidate. Its post-commit live rate reads averaged 1.54 ms.
Run order, shared host load and cache warmth confound timing comparisons.
The faster saturated candidate sample does not establish a speedup.
The [separate keeper measurements](../../x/liquidstaking/EXCHANGE_RATES.md)
isolate the rate refresh at 27,618 SDK gas for eight populated validators
in that fixture.
