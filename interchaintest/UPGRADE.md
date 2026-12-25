# Two-chain transfer upgrade rehearsal

From this directory, set `PLEDGE_IBC_UPGRADE_TAG` to a local
`terramoneycore` tag containing the direct v2.23 handler. Use a disposable
Docker environment. The harness creates two single-validator chains, a
network, volumes, wallets and a relayer. Its Docker cleanup uses the test
name, so run only one instance of TestIBCUpgrade per Docker daemon.

```sh
docker build --platform linux/amd64 -t pledge-phoenix-ibc-fixture:local phoenix-fixture
PLEDGE_IBC_UPGRADE_TAG='<candidate-tag>' go test -mod=readonly -count=1 -timeout 12m -v -run '^TestIBCUpgrade$' .
```

Replace `<candidate-tag>` before running. Record the image IDs, source
revisions, platform, Docker API version and sanitized test output with the
rehearsal. The chain factory starts both chains using the local Phoenix fixture.
It retains the stock v2.22.2 daemon, uses UID 1000 on the shared test
volume and initializes the missing client.toml before interchaintest
creates its faucet account. The factory can pull Docker helper images.
Set DOCKER_HOST to the socket of your disposable Docker environment. Preload `ghcr.io/cosmos/relayer:v2.5.2` and
the candidate locally. Treat raw debug logs as sensitive because relayer setup can include temporary key material. A run against RC7 is diagnostic only.

The test uses interchaintest v8.8.1 and the v8 transfer client helpers.
It submits and votes on the v2.23 plan on one side, holds the relayer
offline and checks 120,000 uluna escrowed both before and after the halt.
Only the upgrading chain changes images. The old peer keeps advancing.
The relayer must deliver 100,000 uluna and prove timeout of 20,000 uluna.
After restarting the relayer, another 30,000 uluna must arrive. The peer
then returns the full 130,000 vouchers through the original channel.
Every successful transfer must receive a success acknowledgement and the
final sender balance, escrow and voucher supply held by the recipient
must reconcile. The fixture uses zero gas prices for balance comparisons.

This covers ordinary unordered ICS-20 on synthetic chains. Retain separate
checks for deployed client heights and updates, active channel upgrades,
fee and payee state, packet forwarding, hooks, ICA, Wasm and any other
relayer versions in service. Record a failed or skipped run explicitly.

## Local run on 23 December 2026

The two-chain test passed in 303.34 seconds. Docker 29.8.2, API 1.56,
ran the amd64 Phoenix image and arm64 development daemon and relayer.
Source 7c5176b was built with GIT_VERSION=v2.23.3-local-rehearsal.
The relayer was Cosmos rly v2.5.2. Local image IDs are recorded below.
They identify the test environment and are not deployment digests.

| Image | Local SHA-256 |
| --- | --- |
| Phoenix v2.22.2 | e7ad217ee1fe686dcc53f856eda55d0706fc9cb7ff9d95e9ff3b7fbf71c4bb81 |
| Phoenix with test home wrapper | cda7493c8d14d19d763bf3896d855b05e99a9e61c76d11cb0eecb4a48312ea3c |
| Development image | 008375881d9c4d7a7e2feded4393940d8466dc9448576f8bd409d82d47540b57 |
| Cosmos rly | 6d8332d7c87170ffed3a2d3e779b5a2d96503da6f391cf46ea8a217ca695faa2 |

The original transfer/channel-0 on both sides survived the height 108
upgrade. Packets 1 and 2 were pending at the halt. The 100,000 uluna
transfer was acknowledged, the 20,000 uluna timeout was refunded, and
a 30,000 uluna transfer succeeded over the restarted relay. Returning
all 130,000 vouchers restored the sender balance and cleared escrow.

The run used a locally tagged wrapper with HOME and TMPDIR set for
commands carrying --home. The final fixture also sets fallback paths for
version probes and uses interchaintest's local tag to skip registry pulls.
Those packaging changes were build-checked separately.
