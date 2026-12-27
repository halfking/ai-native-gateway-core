import contextlib
import importlib.util
import io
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
        with contextlib.redirect_stdout(io.StringIO()):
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


class Integration(unittest.TestCase):
    def test_make_and_ci_require_isolation(self):
        import subprocess
        root = entry.parents[1]
        result = subprocess.run(["make", "-n", "guards-ursmcheck-isolated"],
                                cwd=root, capture_output=True, text=True, check=True)
        self.assertIn("scripts/run-ursm-isolated.py", result.stdout)
        for carrier in (".workflow/main-verify.yml", ".github/workflows/audit-guards-ci.yml"):
            lines = (root / carrier).read_text().splitlines()
            self.assertIn("make guards-ursmcheck-isolated", [line.strip() for line in lines])

    def test_bad_explicit_pg_path_never_falls_back(self):
        from unittest.mock import patch
        with patch.dict("os.environ", PG17_BIN="/nonexistent/pg17"):
            with self.assertRaisesRegex(RuntimeError, "PG17_BIN"):
                runner.pg_bin()

    def test_remote_docker_rejected(self):
        for value in ("tcp://localhost:2375", "ssh://example.invalid", "unix://relative"):
            with self.assertRaisesRegex(RuntimeError, "Docker"):
                runner.local_docker(value)
