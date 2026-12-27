import importlib.util
import json
import unittest
from pathlib import Path

entry = Path(__file__).resolve().parents[1] / "scripts/run-ursm-isolated.py"
spec = importlib.util.spec_from_file_location("isolated", entry)
runner = importlib.util.module_from_spec(spec)
spec.loader.exec_module(runner)


class Verdict(unittest.TestCase):
    def check(self, tests, extra=(), complete=True):
        events = [{"Action": "pass", "Test": t} for t in tests] + list(extra)
        if complete:
            events.append({"Action": "pass"})
        return runner.verdict(map(json.dumps, events))

    def test_all_required(self):
        self.assertEqual(self.check(runner.REQUIRED), 10)
        with self.assertRaises(RuntimeError):
            self.check(sorted(runner.REQUIRED)[1:])

    def test_incomplete_or_nested_skip_or_failure(self):
        with self.assertRaises(RuntimeError):
            self.check(runner.REQUIRED, complete=False)
        for action in ("skip", "fail"):
            with self.assertRaises(RuntimeError):
                self.check(runner.REQUIRED, [{"Action": action, "Test": "Extra/child"}])
