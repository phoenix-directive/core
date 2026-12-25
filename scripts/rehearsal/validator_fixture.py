"""Disposable single-validator fixtures. Bind only to loopback and use a temporary home."""

from contextlib import contextmanager
import json
from pathlib import Path
import signal
import socket
import subprocess
import tempfile
import time
from urllib.request import urlopen

from rehearsal_tx import check_transaction


def local_address():
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        return f"tcp://127.0.0.1:{sock.getsockname()[1]}"


rpc, p2p = local_address(), local_address()
while rpc == p2p:
    p2p = local_address()


def cli(binary, *argv):
    call = subprocess.run(
        [binary, *argv, "--home", home], capture_output=True, text=True
    )
    if call.returncode:
        raise RuntimeError(call.stderr[-2000:])
    return call.stdout.strip()


def query(binary, *argv):
    return json.loads(cli(binary, "q", *argv, "--node", rpc, "-o", "json"))


def request(path):
    with urlopen(rpc.replace("tcp:", "http:") + "/" + path, timeout=2) as response:
        return json.load(response).get("result", {})


@contextmanager
def node(binary):
    log = home / (binary.name + str(time.monotonic_ns()) + ".log")
    with log.open("w") as file:
        proc = subprocess.Popen(
            [
                binary,
                "start",
                "--home",
                home,
                "--rpc.laddr",
                rpc,
                "--p2p.laddr",
                p2p,
                "--p2p.pex=false",
                "--grpc.enable=false",
                "--grpc-web.enable=false",
                "--api.enable=false",
                "--minimum-gas-prices",
                "0uluna",
            ],
            stdout=file,
            stderr=file,
        )
    try:

        def wait(check):
            for _ in range(240):
                try:
                    result = check()
                    if result:
                        return result
                except (OSError, KeyError):
                    pass
                if proc.poll() is not None:
                    break
                time.sleep(0.5)
            raise RuntimeError(log.read_text()[-1800:])

        yield wait
    finally:
        if proc.poll() is None:
            proc.send_signal(signal.SIGTERM)
            proc.wait(30)


def broadcast(binary, wait, module, *argv, expected_error=None):
    r = json.loads(
        cli(
            binary,
            "tx",
            module,
            *argv,
            "--from",
            "v",
            "--keyring-backend",
            "test",
            "--node",
            rpc,
            "--chain-id",
            chain,
            "--gas",
            "8000000",
            "-y",
            "-o",
            "json",
        )
    )
    check_transaction(r, wait, request, expected_error)
    return r["txhash"]


@contextmanager
def fixture(old, chain_id):
    global home, chain
    chain = chain_id
    with tempfile.TemporaryDirectory() as tmp:
        home = Path(tmp) / "fixture"
        account = init(old)
        yield home, account


def init(old):
    cli(old, "init", "fixture", "--chain-id", chain)
    cli(old, "keys", "add", "v", "--keyring-backend", "test", "--output", "json")
    account = cli(old, "keys", "show", "v", "-a", "--keyring-backend", "test")
    cli(old, "genesis", "add-genesis-account", account, "300000000uluna")
    cli(
        old,
        "genesis",
        "gentx",
        "v",
        "100000000uluna",
        "--keyring-backend",
        "test",
        "--chain-id",
        chain,
    )
    cli(old, "genesis", "collect-gentxs")
    path = home / "config/genesis.json"
    doc = json.loads(path.read_text())
    doc["app_state"]["gov"]["params"].update(
        voting_period="15s", expedited_voting_period="5s"
    )
    path.write_text(json.dumps(doc))
    path = home / "config/config.toml"
    path.write_text(
        path.read_text()
        .replace('timeout_commit = "5s"', 'timeout_commit = "500ms"')
        .replace('pprof_laddr = "localhost:6060"', 'pprof_laddr = ""')
    )
    return account
