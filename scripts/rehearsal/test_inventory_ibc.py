import base64
import io
import json
import runpy
import sys
from contextlib import redirect_stdout
from pathlib import Path
from tempfile import TemporaryDirectory
from unittest import TestCase, main
from unittest.mock import patch


def block(byte):
    return dict(sdk_block=dict(header=dict(chain_id="fixture", height="42")),
                block_id=dict(hash=base64.b64encode(byte * 32).decode()))


def page(field, records, key=None):
    return {field: records, "height": {"revision_height": "42"}, "pagination": {"next_key": key}}


class Inventory(TestCase):
    def setUp(self):
        self.directory = TemporaryDirectory()
        self.addCleanup(self.directory.cleanup)

    def scan(self, identity, pages, endpoint="https://one.invalid"):
        path = Path(__file__).with_name("inventory-ibc")
        argv = [str(path), endpoint, "42", self.directory.name]

        def fetch(req, timeout):
            if isinstance(req, str):
                self.assertEqual(req, endpoint + "/cosmos/base/tendermint/v1beta1/blocks/42")
                data = identity() if callable(identity) else identity
            else:
                self.assertEqual(req.get_header("X-cosmos-block-height"), "42")
                data = pages.pop(0)
            return io.BytesIO(json.dumps(data).encode())

        with patch.object(sys, "argv", argv), patch("urllib.request.urlopen", fetch), \
                patch("time.sleep"), redirect_stdout(io.StringIO()) as out:
            runpy.run_path(str(path))
        self.assertFalse(pages)
        return [json.loads(line) for line in out.getvalue().splitlines()]

    def test_fork_and_endpoint_isolation(self):
        def pages(**fields):
            channel = dict(channel_id="channel-1", state="STATE_OPEN", port_id="transfer", **fields)
            return [page("channels", [channel]), page("client_states", []),
                    page("connections", []), page("commitments", [{}])]

        original = self.scan(block(b"a"), pages(upgrade_sequence="1"))
        self.assertEqual(original[0]["upgraded"], ["channel-1"])
        self.assertEqual(original[1]["total"], 1)
        self.assertEqual(self.scan(block(b"a"), []), original)
        self.assertIsNone(self.scan(block(b"b"), pages())[0]["upgraded"])
        other = self.scan(block(b"a"), pages(upgrade_sequence="0"), "https://two.invalid")
        self.assertEqual(other[0]["upgraded"], [])

    def test_changed_history_is_not_cached(self):
        blocks = iter([block(b"a"), block(b"b")])
        with self.assertRaisesRegex(RuntimeError, "history changed"):
            self.scan(lambda: next(blocks), [page("channels", []), page("client_states", []),
                                           page("connections", [])])
        self.assertFalse(list(Path(self.directory.name).rglob("*.json")))

    def test_pagination_loop(self):
        with self.assertRaisesRegex(RuntimeError, "repeated pagination"):
            self.scan(block(b"a"), [page("channels", [], "same")] * 2)


if __name__ == "__main__":
    main()
