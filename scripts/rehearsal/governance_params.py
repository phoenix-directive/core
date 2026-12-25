#!/usr/bin/env python3
"""Build or verify a single complete governance proposal. No signing or broadcast."""

import argparse
import json
import re
from decimal import Decimal
from pathlib import Path

AUTHORITY = "terra10d07y265gmmuvt4z0w9aw880jnsr700juxf95n"
FIELDS = {
    "auth": "max_memo_characters tx_sig_limit tx_size_cost_per_byte sig_verify_cost_ed25519 sig_verify_cost_secp256k1 sig_verify_cost_mldsa65",
    "staking": "unbonding_time max_validators max_entries historical_entries bond_denom min_commission_rate key_rotation_fee",
    "mint": "mint_denom inflation_rate_change inflation_max inflation_min goal_bonded blocks_per_year max_supply",
}


def update(module, current, changes):
    """Require the live schema before editing. Never invent missing values."""
    fields = set(FIELDS[module].split())
    if set(current) != fields or not changes or set(changes) - fields:
        raise ValueError(f"expected complete {module} parameters and known edits: {sorted(fields)}")
    params = dict(current, **changes)
    if module == "auth" and int(params["sig_verify_cost_mldsa65"]) <= 0:
        raise ValueError("sig_verify_cost_mldsa65 must be positive")
    if module == "staking":
        fee = params["key_rotation_fee"]
        if fee["denom"] != params["bond_denom"] or int(fee["amount"]) <= 0:
            raise ValueError("key_rotation_fee must be positive and in the bond denom")
    if module == "mint" and int(params["max_supply"]) < 0:
        raise ValueError("max_supply cannot be negative")
    return {"@type": f"/cosmos.{module}.v1beta1.MsgUpdateParams",
            "authority": AUTHORITY, "params": params}


def canonical(message):
    # Staking query output uses Go durations. Tx JSON uses protobuf seconds.
    if message.get("@type") != "/cosmos.staking.v1beta1.MsgUpdateParams":
        return message
    fields = message["params"].copy()
    value = fields["unbonding_time"]
    units = {"h": 3600, "m": 60, "s": 1}
    parts = re.fullmatch(r"(?:(\d+)h)?(?:(\d+)m)?(?:(\d+(?:\.\d{1,9})?)s)?", value)
    if not value or not parts:
        raise ValueError(f"invalid duration {value!r}")
    fields["unbonding_time"] = sum(Decimal(v or 0) * scale for v, scale in zip(parts.groups(), units.values()))
    return dict(message, params=fields)


def verify(proposal, decoded):
    """Compare a decoded SDK Tx or proposal to the intended proposal."""
    if "body" in decoded:
        messages = decoded["body"]["messages"]
        if len(messages) != 1 or messages[0]["@type"] != "/cosmos.gov.v1.MsgSubmitProposal":
            raise ValueError("expected exactly one MsgSubmitProposal")
        decoded = messages[0]
    if list(map(canonical, decoded["messages"])) != list(map(canonical, proposal["messages"])):
        raise ValueError("parameter message changed during round trip")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("module", choices=FIELDS)
    parser.add_argument("query", type=Path, help="fresh query MODULE params -o json response")
    parser.add_argument("changes", type=json.loads, help="JSON object of deliberate edits")
    parser.add_argument("--title", required=True)
    parser.add_argument("--summary", required=True)
    parser.add_argument("--deposit", required=True)
    parser.add_argument("--verify", type=Path, help="compare decoded Tx JSON or proposal")
    args = parser.parse_args()
    source = json.loads(args.query.read_text())
    message = update(args.module, source.get("params", source), args.changes)
    proposal = dict(messages=[message], title=args.title, summary=args.summary,
                    deposit=args.deposit, metadata="", expedited=False)
    if args.verify:
        verify(proposal, json.loads(args.verify.read_text()))
    print(json.dumps(proposal, indent=2))


if __name__ == "__main__":
    main()
