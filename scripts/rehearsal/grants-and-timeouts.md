# Grant and transaction expiry checks

Run the fixture on a local machine with both daemons built. It creates disposable keys and binds loopback ports.

```sh
scripts/rehearsal/check-core-upgrade --grants /path/to/v2.22.2/terrad build/terrad
go test -count=1 -v ./app/upgrades/v2.23
```

The first command creates two fee allowances with a common deadline and a permanent allowance from a second sponsor on Phoenix. After the upgrade it checks module version 3, submits a sponsored send and verifies the restart and expiry path. The expired sponsor must fail without advancing the signer's sequence. The permanent sponsor must still work. The Go pagination test uses a fixed block with seven matching records per endpoint and unrelated records. It compares offset and continuation-key pages of 3, 3 and 1. Clients should pass through the returned key without adding their own offset.

## Authorization display

Use the grant expiration and chain block time when displaying or scheduling delegated actions. At exact equality dispatch still succeeds. Once chain time exceeds expiration, dispatch rejects the action even while the expired grant is visible in the granter, grantee and message-type queries. Allow for inclusion delay before submitting. BeginBlock removes up to 200 queue entries per block. Renewing during a backlog can leave an empty item in the old queue that still consumes a slot. The fixture creates 401 simultaneous expirations plus a control. It renews one entry after the first cleanup. The five successive visible counts are 402, 402, 202, 3 and 2.

## Ordered transactions

Run the identical standalone test against a separate v2.22.2 checkout with its Go 1.25 toolchain.

```sh
testfile="$PWD/app/upgrades/v2.23/timeout_test.go"
(cd /path/to/phoenix-v2.22.2 && go test -mod=readonly -count=1 -v "$testfile" -args -phoenix)
```

The test builds and verifies signed bank sends and invokes the SDK timeout decorator under controlled contexts. These measurements cover the timeout stage only. A zero code does not guarantee inclusion.

| Timeout relative to H | Phoenix check / recheck | Upgraded check / recheck | Execution at H |
| --- | --- | --- | --- |
| Disabled | 0 | 0 | 0 |
| H−1 | 30 | 30 | 30 |
| H | 0 | 30 | 0 |
| H+1 or H+30 | 0 | 0 | 0 |

The upgraded timestamp branch uses code 42 and the same equality rule. The first block has a special equality exception. Execution and simulation can pass at equality even when admission fails. A one-block window allows no missed blocks. Set validity from a recent committed header and leave enough blocks for signing, broadcast and queue delay plus a spare block. Check the original hash for inclusion and reread the signer sequence before signing a replacement. A mempool timeout alone does not establish whether the original transaction executed. IBC packet deadlines are independent.
