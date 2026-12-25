"""Check x/liquidstaking from outside, block by block, against x/staking and x/bank.

The module has its own invariant check, which cannot be the judge of the
module. This reads only what any node serves: the module's delegations,
unbonding entries and account balances, the validators, the block's events
and evidence. From those it decides, for every block:

  conservation  The module's LUNA (delegated, unbonding and in its three
                accounts) changed by exactly what was sent in and paid out.
                Anything else is a loss, and a loss needs a slash.
  slashes       A block's loss equals, for each validator slashed in it,
                the slash fraction of what the module had delegated there
                when the slashed voting power was fixed: the end of the
                block before the infraction height.
  third parties The value of a share of a slashed validator fell by no more
                than the slash fraction, so its other delegators paid no
                more than they would have without the module.
  accounting    The backing the module reports is its delegations, the
                supply it reports is the bank's, the claims account covers
                the unpaid proceeds, and a share's value fell only in a
                block with a slash.
  liveness      The module is not paused, every epoch boundary ran on time,
                and every closed batch became claimable.

The node must keep the state of every height checked. Run audit-xluna for a
range of heights or to follow a live chain.
"""
import base64
import hashlib
import json
import re
import subprocess
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timedelta, timezone
from fractions import Fraction
from urllib.request import urlopen

LUNA = 1_000_000


def parse_time(text):
    """RFC 3339 with up to nanoseconds, as CometBFT and the SDK print it."""
    match = re.fullmatch(r"(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d)(?:\.(\d+))?(?:Z|\+00:00)", text)
    if not match:
        raise ValueError(f"unexpected time {text!r}")
    base = datetime.strptime(match[1], "%Y-%m-%dT%H:%M:%S").replace(tzinfo=timezone.utc)
    return base + timedelta(microseconds=int((match[2] or "0")[:6].ljust(6, "0")))


def parse_duration(text):
    """A duration as the SDK prints it: 1814400s or 504h0m0s."""
    units = {"h": 3600, "m": 60, "s": 1, "ms": 0.001}
    parts = re.findall(r"([\d.]+)(ms|h|m|s)", text)
    if not parts or "".join(a + b for a, b in parts) != text:
        raise ValueError(f"unexpected duration {text!r}")
    return timedelta(seconds=sum(float(amount) * units[unit] for amount, unit in parts))


def attributes(event):
    return {a["key"]: a.get("value", "") for a in event.get("attributes", [])}


class Auditor:
    def __init__(self, binary, node, workers=8):
        self.binary, self.node, self.workers = str(binary), node, workers
        self.http = node.replace("tcp://", "http://")
        self.cache = {}
        self.cons = {}  # consensus address, bech32 or hex, to operator
        self.last_slash = {}  # operator to the height of its latest slash seen
        self.was_paused = False
        self.violations, self.warnings, self.slashes = [], [], []
        self.max_step_gas = 0
        first = self.q("liquidstaking", "pool")
        self.bond, self.receipt = first["bond_denom"], first["receipt_denom"]
        self.delegator = first["delegator_address"]
        self.accounts = [first["delegator_address"], first["rewards_address"], first["claims_address"]]
        self.internal = set(self.accounts) | {self.module_address("bonded_tokens_pool"),
                                              self.module_address("not_bonded_tokens_pool")}

    # Reading the node.

    def cli(self, *cmd):
        result = subprocess.run([self.binary, *cmd], capture_output=True, text=True)
        if result.returncode:
            raise RuntimeError(f"{' '.join(cmd[:4])}: {result.stderr[-600:]}")
        return result.stdout

    def q(self, *cmd, height=None):
        extra = ["--height", str(height)] if height else []
        return json.loads(self.cli("q", *cmd, "--node", self.node, "-o", "json", *extra))

    def rpc(self, path):
        with urlopen(f"{self.http}/{path}", timeout=20) as response:
            return json.load(response)["result"]

    def module_address(self, name):
        def find(node):
            if isinstance(node, dict):
                if isinstance(node.get("address"), str):
                    return node["address"]
                for value in node.values():
                    if found := find(value):
                        return found
            return None
        return find(self.q("auth", "module-account", name))

    def latest(self):
        return int(self.rpc("status")["sync_info"]["latest_block_height"])

    def delegations(self, height):
        key = ("delegations", height)
        if key not in self.cache:
            rows = self.q("staking", "delegations", self.delegator, "--page-limit", "1000",
                          height=height).get("delegation_responses") or []
            self.cache[key] = {r["delegation"]["validator_address"]: int(r["balance"]["amount"]) for r in rows}
        return self.cache[key]

    def state(self, height):
        """Everything the checks read at one height."""
        key = ("state", height)
        if key in self.cache:
            return self.cache[key]

        def balance(address):
            rows = self.q("bank", "balances", address, height=height).get("balances") or []
            return sum(int(c["amount"]) for c in rows if c["denom"] == self.bond)

        def unbonding():
            rows = self.q("staking", "unbonding-delegations", self.delegator, "--page-limit", "1000",
                          height=height).get("unbonding_responses") or []
            return sum(int(e["balance"]) for r in rows for e in r["entries"]), sum(len(r["entries"]) for r in rows)

        def validators():
            rows = self.q("staking", "validators", "--page-limit", "1000", height=height).get("validators") or []
            return {v["operator_address"]: v for v in rows}

        jobs = {
            "pool": lambda: self.q("liquidstaking", "pool", height=height),
            "epoch": lambda: self.q("liquidstaking", "epoch", height=height),
            "delegations": lambda: self.delegations(height),
            "unbonding": unbonding,
            "validators": validators,
            "supply": lambda: int(self.q("bank", "total-supply-of", self.receipt, height=height)["amount"]["amount"]),
            "cash": lambda: [balance(a) for a in self.accounts],
            "header": lambda: self.rpc(f"block?height={height}")["block"],
        }
        with ThreadPoolExecutor(self.workers) as pool:
            futures = {name: pool.submit(job) for name, job in jobs.items()}
            s = {name: future.result() for name, future in futures.items()}
        s["time"] = parse_time(s["header"]["header"]["time"])
        s["staked"] = sum(s["delegations"].values())
        s["assets"] = s["staked"] + s["unbonding"][0] + sum(s["cash"])
        self.cache[key] = s
        self.cache.pop(("state", height - 3), None)
        return s

    def operator(self, consensus, validators):
        """The operator behind a consensus address, given in bech32 or hex."""
        if consensus not in self.cons:
            for operator, v in validators.items():
                key = v["consensus_pubkey"]
                raw = hashlib.sha256(base64.b64decode(key.get("key") or key["value"])).digest()[:20].hex()
                if raw.upper() in self.cons:
                    continue
                out = self.cli("debug", "addr", raw)
                self.cons[raw.upper()] = operator
                self.cons[re.search(r"Bech32 Con: (\S+)", out)[1]] = operator
        return self.cons.get(consensus)

    # The checks.

    def flag(self, height, text):
        self.violations.append({"height": height, "violation": text})

    def check(self, height):
        """Check one block against the one before it."""
        before, now = self.state(height - 1), self.state(height)
        results = self.rpc(f"block_results?height={height}")
        events = list(results.get("finalize_block_events") or [])
        for tx in results.get("txs_results") or []:
            if tx.get("code", 0) == 0:
                events += tx.get("events") or []

        # What was sent to the module's accounts and what they paid out.
        inflow = outflow = 0
        for e in events:
            if e["type"] != "transfer":
                continue
            a = attributes(e)
            amount = sum(int(m[1]) for m in re.finditer(r"(\d+)([^,]+)", a.get("amount", "")) if m[2] == self.bond)
            inside = (a.get("sender") in self.internal, a.get("recipient") in self.internal)
            if a.get("recipient") in self.accounts and not inside[0]:
                inflow += amount
            if a.get("sender") in self.accounts and not inside[1]:
                outflow += amount
        loss = before["assets"] + inflow - outflow - now["assets"]
        # A delegation's value is rounded down to a whole unit.
        dust = len(before["delegations"]) + len(now["delegations"]) + before["unbonding"][1] + 16

        slashed = [attributes(e) for e in events if e["type"] == "slash" and "power" in attributes(e)]
        if slashed:
            self.check_slashes(height, before, now, slashed, loss, dust)
        elif abs(loss) > dust:
            self.flag(height, f"the module's LUNA changed by {-loss} with no slash and no transfer to explain it")

        pool = now["pool"]
        accounting = pool.get("accounting", {})
        if int(pool["backing"]) != now["staked"]:
            self.flag(height, f"backing is reported as {pool['backing']}; the delegations are worth {now['staked']}")
        if int(pool["supply"]) != now["supply"] or now["supply"] > int(accounting.get("supply", pool["supply"])):
            self.flag(height, f"supply is reported as {pool['supply']}, issued {accounting.get('supply')}; the bank has {now['supply']}")
        if now["cash"][2] < int(accounting.get("unpaid_proceeds", 0)):
            self.flag(height, f"the claims account holds {now['cash'][2]}; {accounting.get('unpaid_proceeds')} of proceeds are unpaid")
        if not slashed and before["supply"] and now["supply"]:
            # A move of stake can round a unit away at each end.
            if now["staked"] * before["supply"] < (before["staked"] - 64) * now["supply"]:
                self.flag(height, f"a share lost value without a slash: {before['staked']}/{before['supply']} "
                                  f"to {now['staked']}/{now['supply']}")
        paused = pool.get("pause", {}).get("paused", False)
        if paused and not self.was_paused:
            self.flag(height, f"the module paused: {pool['pause'].get('reason')}")
        self.was_paused = paused

        epoch = now["epoch"]["epoch"]
        if parse_time(epoch["next_boundary"]) <= now["time"]:
            self.flag(height, f"the boundary due at {epoch['next_boundary']} had not run by {now['header']['header']['time']}")
        # A boundary that ran in this block left its report: what each step
        # used of its gas limit, and why a step failed.
        last = now["epoch"].get("last_report") or {}
        if int(last.get("height", 0)) == height:
            for step in last.get("steps") or []:
                self.max_step_gas = max(self.max_step_gas, int(step.get("gas_used", 0)))
                if not step.get("ok"):
                    self.warnings.append({"height": height, "warning": f"boundary step {step.get('step')} failed: {step.get('reason')}"})
        for e in events:
            if e["type"] in ("liquidstaking_completion_failed", "liquidstaking_allocation_failed",
                             "liquidstaking_movement_page_refused"):
                self.warnings.append({"height": height, "warning": f"{e['type']}: {attributes(e)}"})

    def check_slashes(self, height, before, now, slashed, loss, dust):
        params = self.q("slashing", "params", height=height)["params"]
        evidence = {}
        for item in (now["header"].get("evidence") or {}).get("evidence") or []:
            vote = (item.get("value") or item.get("duplicate_vote_evidence") or {}).get("vote_a") or {}
            if vote:
                evidence[vote["validator_address"].upper()] = int(vote["height"])
        movement = self.q("liquidstaking", "movement", height=height)
        charged = movement.get("charged") or []

        owed, low_slack, high_slack = 0, dust, dust
        shares_left = {}  # operator to what the block's slashes left of a share
        for a in slashed:
            operator = self.operator(a["address"], before["validators"])
            if operator is None:
                self.flag(height, f"slash of an unknown validator {a['address']}")
                continue
            if a.get("reason") == "double_sign":
                fraction = Fraction(params["slash_fraction_double_sign"])
                raw = next((k for k, v in self.cons.items() if v == operator and not k.startswith(a["address"][:5])), "")
                if raw not in evidence:
                    self.flag(height, f"double-sign slash of {operator} without evidence in the block")
                    continue
                # x/evidence slashes for the height before the evidence height.
                infraction = evidence[raw] - 1
            else:
                fraction = Fraction(params["slash_fraction_downtime"])
                # x/slashing slashes for the height two before the block.
                infraction = height - 2
            held = self.delegations(infraction - 1).get(operator, 0)
            due = int(fraction * held)
            owed += due
            # A slash is sized from whole LUNA of power.
            low_slack += int(fraction * LUNA) + 16
            record = next((c for c in charged if c["validator"] == operator
                           and int(c["infraction_height"]) == infraction), {})
            unsheltered = int(record.get("unsheltered", 0))
            short = int(record.get("charged", 0)) - int(record.get("burned", 0))
            high_slack += int(fraction * unsheltered)
            low_slack += max(short, 0)
            repeated = self.last_slash.get(operator, 0) >= infraction
            if repeated:
                # x/staking sizes this slash from the power before the
                # earlier one. Who pays the difference depends on who has
                # left since, as it does among native delegators.
                second = int(fraction * int(before["validators"][operator]["tokens"]) / 10)
                low_slack, high_slack = low_slack + second, high_slack + second
            shares_left[operator] = shares_left.get(operator, Fraction(1)) * (1 - fraction * (Fraction(11, 10) if repeated else 1))
            self.last_slash[operator] = height
            self.slashes.append({"height": height, "validator": operator, "reason": a.get("reason"),
                                 "infraction_height": infraction, "module_stake_then": held, "owed": due,
                                 "unsheltered": unsheltered, "charge_not_burned": max(short, 0), "repeated": repeated})
        if not owed - low_slack <= loss <= owed + high_slack:
            self.flag(height, f"the slashes of this block should cost the pool {owed} "
                              f"(between {owed - low_slack} and {owed + high_slack}); it lost {loss}")
        self.slashes[-1]["block_loss"] = loss

        def rate(v):
            shares = Fraction(v["delegator_shares"])
            return Fraction(int(v["tokens"])) / shares if shares else Fraction(1)
        for operator, left in shares_left.items():
            v0, v1 = before["validators"][operator], now["validators"][operator]
            was, is_ = rate(v0), rate(v1)
            # The charge for each departed entry is rounded down to a whole
            # unit, as x/staking rounds a native redelegation's, and the
            # validator's delegators share the units that leaves.
            units = 8 + sum(1 for e in movement.get("departed") or [] if e["validator"] == operator)
            if is_ * Fraction(v1["delegator_shares"]) < was * left * Fraction(v1["delegator_shares"]) - units:
                self.flag(height, f"a share of {operator} fell from {float(was):.12f} to {float(is_):.12f}, "
                                  f"more than the slash fraction: its delegators paid more than their share "
                                  f"(tokens {v0['tokens']} to {v1['tokens']}, shares {v0['delegator_shares']} to {v1['delegator_shares']})")

    def check_batches(self, height):
        """Every closed batch is claimable once its unbonding time has passed."""
        now = self.state(height)
        unbonding = parse_duration(self.q("staking", "params", height=height)["params"]["unbonding_time"])
        epoch = unbonding / 7
        for b in self.q("liquidstaking", "batches", "--reverse", "--limit", "200", height=height).get("batches") or []:
            status = b.get("status", "")
            principal, proceeds, paid = (int(b.get(k, 0)) for k in ("principal", "proceeds", "paid"))
            if status == "BATCH_STATUS_UNBONDING":
                if parse_time(b["closed_time"]) + unbonding + 2 * epoch < now["time"]:
                    self.flag(height, f"batch {b['id']} closed at {b['closed_time']} and is still not claimable")
            elif status == "BATCH_STATUS_CLAIMABLE" and not paid <= proceeds <= principal:
                self.flag(height, f"batch {b['id']}: principal {principal}, proceeds {proceeds}, paid {paid}")

    def audit(self, first, last):
        """Check the blocks first..last. The state of first-1 must exist."""
        for height in range(first, last + 1):
            self.check(height)
        self.check_batches(last)
        return self.report(first, last)

    def report(self, first, last):
        return {"first": first, "last": last, "blocks": last - first + 1, "slashes": self.slashes,
                "max_boundary_step_gas": self.max_step_gas, "warnings": self.warnings, "violations": self.violations}
