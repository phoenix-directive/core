# PR #72 local verification, 23 December 2026

The [8912273 build](https://github.com/PFC-Validator/pledge/commit/8912273194ff98dff1973a8d970c7113e10cd4e0) upgraded a disposable v2.22.2 chain at height 60 and resumed at 61. The source still reported `v2.23.3-rc7`. Identify this build by commit. The test host ran Go 1.27.5 on macOS arm64 and Node 26.15.1.

| Artifact | SHA-256 |
| --- | --- |
| v2.22.2 baseline, embedded commit unavailable | `be2dbaac7e7466de4f92037ea30b2fcc4090fb1ead9d34f74813b875f3fdd488` |
| terrad | `b64e751c99a15f25b9d595fbfaeb8de125bd7b55f6c65c2804728ec54db68ec9` |
| pledged | `c1b6065b442f2cbc1e96fdd97c0260334c0a3f291ab158c339b8f652e47a5c86` |
| libwasmvm 3.0.10 | `0a6961fd1a902d624b14c8af27142bdf2c3ce0d508336607574a91bc03c62a36` |

## What passed

- [Upgrade and restart](upgrade.json) preserved the legacy account ID, allocated sequential new IDs, checked fee grant expiry and executed Wasm. The xLUNA exit paid 500,000 uluna. Five signing combinations committed three transactions each. See also [account encoding](encoding.txt), [focused regressions](regression.txt) and [Python checks](python.txt).
- [Governance](params.txt) rejected incomplete legacy auth and staking changes as expected. The complete replacement proposal passed. [Validator rotation](rotation.txt) activated at height 9. [Payment recovery](payment.txt) advanced the sender sequence once after a dropped response.
- [Wallet RPC](wallet.txt) replayed one receipt after restarting the same node. Native 0.39.0 reproduced the decoder error on CosmJS 0.36.2 and 0.37.0. All four versions passed on the compatibility endpoint. [Event replay](events.txt) compared five blocks from the upgrade and rotation fixtures across all four clients.
- [Synthetic capacity](capacity.txt) selected 100 transactions per saturated block. Both candidate runs matched through height 62, including a restart at 32. The first run in the file is a control without the committed rate refresh.

The [simulator adjustment](https://github.com/PFC-Validator/pledge/commit/3c32babd43aa6504ad4dd234ffeace990d75a545) adapts ibc-go's SDK 0.54 test application to SDK 0.55 and adds the key rotation fee pool. Previously the upstream harness failed to compile and then failed during initialization. The [IBC query tests](ibc.txt), [other dependency tests](deps.txt) and [root suite](unit.txt) were rerun with the adjustment and read-only modules. The wallet fixture used the original 8912273 daemon. The simulator change requires no on-chain migration.

These local runs leave the fresh Phoenix snapshot upgrade, two-chain relayer trial on this revision, device testing and production load checks open.

## Repeat the checks

Use a fresh checkout with the pinned Go toolchain. An existing `.deps` prepared before the simulator change must be moved aside first. Run from the repository root.

```sh
export GOWORK=off
scripts/prepare-deps
make network-daemon
make build
go test -mod=readonly -p 4 -count=1 -tags='ledger test_ledger_mock' ./...
go test -mod=readonly -count=1 -p 3 -v \
  -run '^TestKeeperTestSuite$/^Test(QueryDenom.*|TotalEscrowForDenom)$' \
  github.com/cosmos/ibc-go/v11/modules/apps/transfer/keeper
go test -mod=readonly -count=1 -p 3 -v \
  -run '^(TestWalletStatus|TestVestingTestSuite|TestQueryBuildAddress|TestKeeperTestSuite)$' \
  github.com/cometbft/cometbft/rpc/core github.com/cosmos/cosmos-sdk/x/auth/vesting \
  github.com/CosmWasm/wasmd/x/wasm/keeper github.com/cosmos/cosmos-sdk/x/auth/keeper
python3 -B -m unittest discover -s scripts/rehearsal -p 'test_*.py'
PLEDGE_CAPACITY=1 GOMAXPROCS=3 go test -ldflags="-s -w" -mod=readonly -p 3 -count=1 -v -run '^TestBlockCapacity$' ./app/capacity
```

Set BASELINE to the v2.22.2 executable. Set RPC36 through RPC39 to installed @cosmjs/tendermint-rpc package directories in version order 0.36.2, 0.37.0, 0.38.0 and 0.39.0. Set JS36, JS38 and JS39 to node_modules directories for CosmJS 0.36.2, 0.38.1 and 0.39.0. The first two included @cosmjs/cosmwasm-stargate for Amino signing. These fixtures generate fresh accounts, so transaction hashes vary.

```sh
scripts/rehearsal/check-wallet-fixture build/terrad "$RPC36" "$RPC37" "$RPC38" "$RPC39"
scripts/rehearsal/check-payment-recovery build/terrad --legacy-rpc "$RPC36"
scripts/rehearsal/check-validator-rotation build/terrad --evidence build/rotation
scripts/rehearsal/check-params-upgrade "$BASELINE" build/terrad
PLEDGE_WALLET_RPC_CHAIN_ID=pledgeway-m1-scheduled-fixture \
  scripts/rehearsal/check-core-upgrade "$BASELINE" build/terrad --grants --events build/events \
  --cosmjs "$JS36" --cosmjs "$JS38" --cosmjs "$JS39"
node scripts/rehearsal/check-account-encoding.cjs "$JS38" "$JS39"
for height in 77 79 7 8 9; do
  node scripts/rehearsal/check-block-events.cjs "docs/core/evidence/pr72-8912273/blocks/$height.json" \
    "$RPC36" "$RPC37" "$RPC38" "$RPC39"
done
```
