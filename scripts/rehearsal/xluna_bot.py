"""A holder that behaves badly on purpose, for soak tests of x/liquidstaking.

It signs with keys from a test keyring and sends a random mix of what a
holder can do: deposits, exits of any size, exits to other recipients,
many one-unit redemption records for fresh addresses, cancellations,
claims, receipt transfers, donations, plain sends to the rewards account,
a deposit and an exit placed just before an epoch boundary, and sends to
the module's delegator and claims accounts, which the chain must refuse.

It judges nothing except those refusals. Run the checker beside it.
"""
import json
import os
import random
import re
import subprocess
import time
from datetime import datetime, timezone
from urllib.request import urlopen

import xluna_audit

LUNA = 1_000_000


class Bot:
    def __init__(self, binary, node, chain_id, home, keys, seed=1, max_luna=50, gas="3000000", fees="0uluna", log=None):
        self.binary, self.node, self.chain, self.home = str(binary), node, chain_id, str(home)
        self.http = node.replace("tcp://", "http://")
        self.keys, self.r, self.max_luna, self.gas, self.fees = list(keys), random.Random(seed), max_luna, gas, fees
        self.log = log or (lambda row: print(json.dumps(row), flush=True))
        self.address = {k: self.cli("keys", "show", k, "-a", "--keyring-backend", "test", "--home", self.home).strip()
                        for k in self.keys}
        pool = self.q("liquidstaking", "pool")
        self.bond, self.receipt = pool["bond_denom"], pool["receipt_denom"]
        self.module_accounts = {name: pool[name + "_address"] for name in ("delegator", "rewards", "claims")}
        self.dust = []  # fresh recipients of one-unit redemption records
        self.stats = {}
        self.unexpected = []

    def cli(self, *cmd):
        result = subprocess.run([self.binary, *cmd], capture_output=True, text=True)
        if result.returncode:
            raise RuntimeError(f"{' '.join(cmd[:4])}: {result.stderr[-600:]}")
        return result.stdout

    def q(self, *cmd):
        return json.loads(self.cli("q", *cmd, "--node", self.node, "-o", "json"))

    def rpc(self, path):
        with urlopen(f"{self.http}/{path}", timeout=20) as response:
            return json.load(response).get("result")

    def tx(self, name, key, *cmd):
        """Sign and send, wait for the block, and count the outcome. True if it was applied."""
        result = subprocess.run(
            [self.binary, "tx", *cmd, "--from", key, "--keyring-backend", "test", "--home", self.home,
             "--node", self.node, "--chain-id", self.chain, "--gas", self.gas, "--fees", self.fees, "-y", "-o", "json"],
            capture_output=True, text=True)
        ok, reason = False, ""
        if result.returncode:
            reason = result.stderr.strip()[-200:]
        else:
            sent = json.loads(result.stdout)
            reason = sent.get("raw_log", "")
            if sent.get("code", 0) == 0:
                until = time.monotonic() + 60
                while time.monotonic() < until:
                    try:
                        included = self.rpc("tx?hash=0x" + sent["txhash"])
                    except OSError:
                        included = None
                    if included:
                        ok = included["tx_result"].get("code", 0) == 0
                        reason = included["tx_result"].get("log", "")
                        break
                    time.sleep(0.4)
                else:
                    reason = "not included within a minute"
        counts = self.stats.setdefault(name, {"applied": 0, "refused": 0})
        counts["applied" if ok else "refused"] += 1
        self.log({"op": name, "key": key, "args": list(cmd[2:]), "applied": ok, **({} if ok else {"reason": reason[:160]})})
        return ok

    def balance(self, key, denom):
        rows = self.q("bank", "balances", self.address[key]).get("balances") or []
        return next((int(c["amount"]) for c in rows if c["denom"] == denom), 0)

    def records(self, address):
        return self.q("liquidstaking", "redemptions", address).get("records") or []

    def batches(self):
        rows = self.q("liquidstaking", "batches", "--reverse", "--limit", "200").get("batches") or []
        return {int(b["id"]): b for b in rows}

    def fresh_address(self):
        out = self.cli("debug", "addr", os.urandom(20).hex())
        return re.search(r"Bech32 Acc: (\S+)", out)[1]

    def step(self):
        r = self.r
        key = r.choice(self.keys)
        other = r.choice(self.keys)
        p = r.randrange(100)
        if p < 30:
            amount = r.randrange(LUNA // 10, self.max_luna * LUNA)
            self.tx("deposit", key, "liquidstaking", "deposit", f"{amount}{self.bond}", "1")
        elif p < 46:
            if held := self.balance(key, self.receipt):
                extra = ["--recipient", self.address[other]] if r.random() < 0.3 else []
                self.tx("redeem", key, "liquidstaking", "redeem", str(r.randrange(1, held + 1)), *extra)
        elif p < 54:
            # One-unit records for addresses nobody holds: the cheapest way
            # to make a batch long.
            if self.balance(key, self.receipt) >= 3:
                for _ in range(3):
                    recipient = self.fresh_address()
                    if self.tx("dust_redeem", key, "liquidstaking", "redeem", "1", "--recipient", recipient):
                        self.dust.append(recipient)
        elif p < 60:
            open_ids = [i for i, b in self.batches().items() if b.get("status") == "BATCH_STATUS_OPEN"]
            mine = [rec for rec in self.records(self.address[key]) if int(rec["batch_id"]) in open_ids]
            if mine and int(mine[0]["shares"]) > 0:
                self.tx("cancel", key, "liquidstaking", "cancel-redeem", str(r.randrange(1, int(mine[0]["shares"]) + 1)))
        elif p < 72:
            self.claim(key)
        elif p < 78:
            if held := self.balance(key, self.receipt):
                self.tx("transfer", key, "bank", "send", key, self.address[other], f"{r.randrange(1, held + 1)}{self.receipt}")
        elif p < 82:
            self.tx("donate", key, "liquidstaking", "donate", f"{r.randrange(1, 2 * LUNA)}{self.bond}")
        elif p < 85:
            self.tx("send_to_rewards", key, "bank", "send", key, self.module_accounts["rewards"], f"{r.randrange(1, 2 * LUNA)}{self.bond}")
        elif p < 90:
            # The delegator and claims accounts take no deposits by hand.
            target = r.choice(["delegator", "claims"])
            if self.tx("send_to_" + target, key, "bank", "send", key, self.module_accounts[target], f"1000{self.bond}"):
                self.unexpected.append(f"a send to the {target} account was accepted")
        else:
            self.around_boundary(key, other)

    def around_boundary(self, key, other):
        """A deposit and an exit in the last moments of the epoch."""
        epoch = self.q("liquidstaking", "epoch")["epoch"]
        wait = (xluna_audit.parse_time(epoch["next_boundary"]) - datetime.now(timezone.utc)).total_seconds()
        if not 0 < wait < 20:
            return
        time.sleep(max(0, wait - 1.5))
        self.tx("deposit_at_boundary", key, "liquidstaking", "deposit", f"{self.r.randrange(LUNA, 20 * LUNA)}{self.bond}", "1")
        if held := self.balance(other, self.receipt):
            self.tx("redeem_at_boundary", other, "liquidstaking", "redeem", str(self.r.randrange(1, held + 1)))

    def claim(self, key, recipients=None):
        """Claim one matured batch for the key, or for the recipients named."""
        batches = self.batches()
        owners = recipients or [self.address[key]]
        for owner in owners:
            for rec in self.records(owner):
                batch = batches.get(int(rec["batch_id"]), {})
                if not rec.get("paid") and batch.get("status") == "BATCH_STATUS_CLAIMABLE":
                    extra = [owner] if recipients else []
                    return self.tx("claim", key, "liquidstaking", "claim", str(rec["batch_id"]), *extra)
        return False

    def run(self, seconds, stop=None):
        until = time.monotonic() + seconds
        while time.monotonic() < until and not (stop and stop.is_set()):
            self.step()

    def leave(self):
        """Every key exits with all it holds."""
        for key in self.keys:
            if held := self.balance(key, self.receipt):
                self.tx("redeem_all", key, "liquidstaking", "redeem", str(held))

    def unpaid(self):
        """Records of the keys and the dust recipients that have not been paid."""
        owners = list(self.address.values()) + self.dust
        return [(owner, rec) for owner in owners for rec in self.records(owner) if not rec.get("paid")]

    def claim_all(self):
        """Claim everything that has matured, also for the dust recipients."""
        while True:
            claimed = False
            for key in self.keys:
                claimed |= self.claim(key)
            for recipient in self.dust:
                claimed |= self.claim(self.keys[0], [recipient])
            if not claimed:
                return
