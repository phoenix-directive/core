"""Shared checks for disposable upgrade fixtures."""

if not __debug__:
    raise SystemExit("This rehearsal requires Python assertions.")


def check_transaction(response, wait, request, expected_error=None):
    """Return the committed transaction, or None for an expected rejection."""
    code = int(response["code"])
    if code:
        phase, log = "CheckTx", response.get("raw_log")
    else:
        tx = wait(lambda: request("tx?hash=0x" + response["txhash"]))
        result = tx["tx_result"]
        code = int(result["code"])
        if not code:
            if expected_error is not None:
                raise AssertionError(f"expected {expected_error!r}, transaction succeeded")
            return tx
        phase, log = "execution", result.get("log")
    if expected_error is not None and log and expected_error in log:
        return None
    raise ValueError(f"{phase} failed with code {code}: {log or 'no error log'}")
