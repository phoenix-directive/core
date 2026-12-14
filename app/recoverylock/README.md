# Terra recovery lock on Pledge v2.23

This port of [Phoenix Directive Core PR #38](https://github.com/phoenix-directive/core/pull/38) uses the [upstream manifests at 2a30009](https://github.com/phoenix-directive/core/tree/2a30009962c5d9edb12f788d8193cbd45d19a8aa/app/recoverylock). Only `phoenix-1` and `pisco-1` load a manifest. Pledge chain IDs leave the lock inactive.

While the lock is active, listed wallets cannot sign native xLUNA deposits, donations, redemptions, cancellations or claims. They can transfer existing xLUNA to the recovery address under the bank send rules.

A pending redemption whose recipient is a listed account stays recoverable. Once its batch is claimable, any unlisted account may send `MsgClaim` naming the listed account in `recipients`. The module pays the listed account, which then sends the LUNA to the recovery address with a co-signed bank send.

The recovery lock applies on `phoenix-1` from the configured activation height until the first block whose time reaches the configured expiry. It adds no store and uses the app's account codec for messages and the Terra account prefix for the compiled manifest.

A listed account can send coins to the recovery address, unbond, claim supported staking rewards, set its distribution withdrawal address to itself or the recovery address, and revoke its own authorization grants. Each action requires a direct transaction with a configured co-signer as the fee payer, a positive fee in `uluna`, and an empty fee granter. Set a distribution withdrawal address in its own transaction before requesting a withdrawal or undelegation.

A listed account may execute a contract only when the contract's current code checksum is in `exit_codes` of `params.json` and the message is one of the exit messages of that checksum's kind, with no funds attached. The contract code is checked before execution and again when the execute runs, so a contract migrated to other code is refused. Every exit pays the listed account itself, or moves a token or position to the recovery address. Proceeds paid to the account then go to the recovery address with a separate co-signed bank send, CW20 transfer or CW721 transfer.

## Contract exit catalog

| Kind | Code ids on phoenix-1 | Exit messages and receiver |
| --- | --- | --- |
| `cw20` | 4, 12, 25, 27, 69, 73, 88, 148, 163, 241, 319, 353, 370, 376, 464, 488, 706, 726, 859, 1220, 1317 | `transfer` to the recovery address; `decrease_allowance` without `expires` |
| `cw721` | 128, 133, 268, 1016, 1589, 1834, 2564, 2629, 2981, 3815 | `transfer_nft` to the recovery address; `revoke`; `revoke_all` |
| `ve3-asset-staking` (Eris ve3) | 4092 | `unstake` of a CW20 asset, `claim_rewards`; pays the account |
| `ve3-asset-gauge` (Eris ve3) | 4091 | `claim_rebase`; pays the account |
| `ve3-voting-escrow` (Eris ve3, CW721 locks) | 4095 | `transfer_nft` of a lock to the recovery address; `withdraw` of an expired lock pays the account; `revoke`; `revoke_all` |
| `eris-voting-escrow` (ampROAR) | 2686 | `withdraw` of an expired lock; pays the account |
| `astroport-generator` | 1715 | `withdraw` of staked LP tokens with their rewards, `claim_rewards`; pays the account |
| `astroport-incentives` | 4054 | `withdraw` of staked LP tokens with their rewards, `claim_rewards`; pays the account |
| `astroport-yastro` | 4055 | `transfer` to the recovery address; `decrease_allowance` without `expires`; `unstake`, `withdraw` of matured unbondings and `claim` pay the account |
| `dao-rewards-distributor` (DAO DAO) | 3191 | `claim`; pays the account |
| `dao-voting-cw721-staked` (DAO DAO) | 3193 | `unstake`, `claim_nfts`; return the tokens to the account |
| `white-whale-incentive` | 3550 | `take_global_weight_snapshot`, `claim`, `close_position`, `withdraw`; pay the account |
| `white-whale-fee-distributor` | 2815 | `claim`; pays the account |
| `white-whale-lair` | 2827 | `unbond` of a native asset, `withdraw` of matured unbondings; pays the account |
| `enterprise-funds-distributor` (Terra Enterprise) | 2692, 3091 | `claim_rewards` with the account as `user`; pays the account |
| `enterprise-token-staking` (Terra Enterprise) | 2693, 3092 | `unstake`, `claim`; pays the account |
| `capa-overseer` (CAPA) | 1431 | `unlock_collateral` of the account's own collateral; moves nothing |
| `capa-custody` (CAPA) | 1231 | `withdraw_collateral`; pays the account |
| `capa-crystal-rewards` (CAPA) | 3841 | `claim`; pays the account |

A field that names a receiver may only be absent, null or the account itself, except the `recipient` of `transfer` and `transfer_nft`, which must be the recovery address. Other messages and fields are refused. JSON is parsed strictly: duplicate keys and trailing data are refused. The exact fields of each message are in `exits.go` (`exitKinds`) and the CW20 rule in `core/contract.go`.

The signer blacklist applies to listed accounts, including transactions with configured sponsorship.

## Manifest

`listed.txt` contains one canonical Terra address per line. `params.json` records the chain ID, recovery address, fee payers, timing, list SHA-256, list count and position exit codes. Set the activation height and Unix expiry to the values approved for the governance software upgrade.

A Phoenix-1 node validates the embedded manifest during app construction. It refuses to start if either timing value is `SET_BEFORE_TAG`, `test_values` is true, or any manifest field is invalid. The manifest is unused on other chain IDs.

On `pisco-1`, the same lock rules use `params-pisco-1.json` and `listed-pisco-1.txt`, with timing set before tagging and an empty contract exit catalog.
