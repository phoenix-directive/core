from pathlib import Path
import subprocess
import sys
from unittest import TestCase, main
from unittest.mock import Mock

from rehearsal_tx import check_transaction


class TransactionChecks(TestCase):
    def test_optimization_is_refused_before_startup(self):
        for script in ("check-core-upgrade", "check-params-upgrade",
                       "check-validator-rotation", "check-payment-recovery"):
            with self.subTest(script=script):
                result = subprocess.run([sys.executable, "-B", "-O", str(Path(__file__).with_name(script)),
                                         "--help"], capture_output=True, text=True)
                self.assertNotEqual(result.returncode, 0)
                self.assertIn("requires Python assertions", result.stderr)

    def test_empty_logs_cannot_hide_failure(self):
        for log in ("", None):
            request = Mock(return_value={"tx_result": {"code": 7, "log": log}})
            with self.assertRaisesRegex(ValueError, "CheckTx failed with code 5"):
                check_transaction({"code": 5, "raw_log": log}, lambda f: f(), request)
            request.assert_not_called()
            with self.assertRaisesRegex(ValueError, "execution failed with code 7"):
                check_transaction({"code": 0, "txhash": "AA"}, lambda f: f(), request)

    def test_expected_failure_requires_matching_code_and_log(self):
        response = {"code": 0, "txhash": "AA"}
        tx = {"tx_result": {"code": 0, "log": "denied"}}
        request = Mock(return_value=tx)
        self.assertIs(check_transaction(response, lambda f: f(), request), tx)
        request.assert_called_once_with("tx?hash=0xAA")
        with self.assertRaises(AssertionError):
            check_transaction(response, lambda f: f(), request, "denied")
        tx["tx_result"]["code"] = 1
        with self.assertRaises(ValueError):
            check_transaction(response, lambda f: f(), request, "different")
        self.assertIsNone(check_transaction(response, lambda f: f(), request, "denied"))
        self.assertIsNone(check_transaction({"code": 1, "raw_log": "denied"}, None, None, "denied"))


if __name__ == "__main__":
    main()
