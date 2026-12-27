#!/usr/bin/env python3
"""Negative controls for R-L485-2 (e2e sandbox startup-migration derivation).

Each control MUTATES the derivation, proves the drift gate goes RED, then
RESTORES the file byte-for-byte and proves the gate goes GREEN again.

A negative control that does not turn red is not evidence. So every control
below asserts BOTH directions:

    red   = the gate fails while the mutation is in place
    green = the gate passes again after the restore (byte-identical)

Usage:  python3 tasks/nc_round_l4852.py [--only NC-N]
Exit 0 only when every control both went red and went green again.
"""

import argparse
import hashlib
import os
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, os.path.join(ROOT, "scripts", "lib"))
import gocache
DERIVE = ROOT / "scripts/e2e/scope-usage/startup_migrations.py"
SANDBOX = ROOT / "scripts/e2e/scope-usage/sandbox.py"

GATE_CMD = [
    "go", "test", "./sql/schema/", "-run", "TestE2ESandbox", "-count=1",
]


def sha256(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def run_gate():
    """Run the drift gate. Returns (passed: bool, output: str)."""
    proc = subprocess.run(
        GATE_CMD, cwd=ROOT, env=gocache.env("mutate", ROOT), capture_output=True, text=True, timeout=600,
    )
    out = proc.stdout + proc.stderr
    return proc.returncode == 0, out


def gate_red_reason(output):
    """Extract the failing test names from a red gate run."""
    names = []
    for line in output.splitlines():
        line = line.strip()
        if line.startswith("--- FAIL:"):
            names.append(line.replace("--- FAIL:", "").strip())
    return names


class Mutation:
    """A reversible edit to one file."""

    def __init__(self, name, path, old, new, expect):
        self.name = name
        self.path = path
        self.old = old
        self.new = new
        self.expect = expect

    def apply(self):
        text = self.path.read_text(encoding="utf-8")
        if self.old not in text:
            raise SystemExit(
                "NC anchor not found in %s: the control cannot be applied.\n"
                "  anchor: %r" % (self.path, self.old[:120]))
        if text.count(self.old) != 1:
            raise SystemExit(
                "NC anchor is ambiguous in %s (count=%d): refusing to patch.\n"
                "  anchor: %r"
                % (self.path, text.count(self.old), self.old[:120]))
        self.path.write_text(text.replace(self.old, self.new), encoding="utf-8")

    def restore(self, backup_path):
        shutil.copyfile(backup_path, self.path)


def backup(path):
    fd, tmp = tempfile.mkstemp(dir=str(path.parent), prefix="nc_backup_")
    os.close(fd)
    shutil.copyfile(path, tmp)
    return Path(tmp)


def run_control(mutation):
    """Apply the mutation, prove the gate goes red, restore, prove green."""
    bk = backup(mutation.path)
    original_sha = sha256(mutation.path)
    try:
        mutation.apply()
        passed, output = run_gate()
        if passed:
            return {
                "name": mutation.name,
                "expect": mutation.expect,
                "status": "FAIL-NO-RED",
                "detail": "the gate stayed GREEN while the mutation was in place"
                          " => the control cannot discriminate => vacuous gate",
                "output": output[-3000:],
            }
        red_names = gate_red_reason(output)
        if mutation.expect and not any(
                mutation.expect in n for n in red_names):
            return {
                "name": mutation.name,
                "expect": mutation.expect,
                "status": "FAIL-WRONG-TEST",
                "detail": "the gate went red but not in the expected test: %r"
                          % (red_names,),
                "output": output[-3000:],
            }
        mutation.restore(bk)
        passed2, output2 = run_gate()
        restored_sha = sha256(mutation.path)
        if not passed2:
            return {
                "name": mutation.name,
                "expect": mutation.expect,
                "status": "FAIL-NO-GREEN-AFTER-RESTORE",
                "detail": "the gate stayed RED after the restore"
                          " => the restore did not reproduce the original file",
                "output": output2[-3000:],
            }
        if restored_sha != original_sha:
            return {
                "name": mutation.name,
                "expect": mutation.expect,
                "status": "FAIL-RESTORE-NOT-BYTE-IDENTICAL",
                "detail": "the restored file sha256 differs from the original",
                "output": "",
            }
        return {
            "name": mutation.name,
            "expect": mutation.expect,
            "status": "PASS",
            "detail": "red while mutated (%s) => green after restore"
                      " (byte-identical)"
                      % (", ".join(red_names) or "gate failed",),
            "output": "",
        }
    finally:
        mutation.restore(bk)
        bk.unlink(missing_ok=True)


def nc1_handwritten_list():
    """Put the hand-written migration list back into sandbox.py."""
    return Mutation(
        "NC-1", SANDBOX,
        "        replay = startup_migrations.replay_list(source_ledger(src))",
        "        replay = startup_migrations.replay_list(source_ledger(src))\n"
        "        load(\"-f\", ROOT / \"sql/migrations/startup/1018_period_quota_policies.sql\",\n"
        "             \"-f\", ROOT / \"sql/migrations/startup/1019_model_residency.sql\",\n"
        "             \"-f\", ROOT / \"sql/migrations/startup/1021_scoped_mcp.sql\",\n"
        "             \"-f\", ROOT / \"sql/migrations/startup/1022_period_quota_reservations.sql\")",
        "TestE2ESandboxHasNoHandWrittenMigrationList",
    )


def nc2_version_only_match():
    """Make the derivation match on the VERSION alone.

    This is the body of the collision bug: the source database's ledger
    carries '1019' with Scoped MCP's description while the repository's 1019
    is model-residency, so a version-only match would treat model-residency
    as applied => the sandbox would boot without models_canonical.residency.
    """
    return Mutation(
        "NC-2", DERIVE,
        "        if (version.strip(), description.strip()) in pairs:",
        "        if version.strip() in {v for v, _ in pairs}:",
        "TestE2ESandboxReplaySurvivesVersionCollision",
    )


def nc3_watermark_too_far():
    """Move the suffix start PAST the watermark (one entry too few)."""
    return Mutation(
        "NC-3", DERIVE,
        "        if index >= mark and (pathlib.Path(startup_dir) / name).exists()",
        "        if index > mark and (pathlib.Path(startup_dir) / name).exists()",
        "TestE2ESandboxReplayCoversManifestTail",
    )


def nc4_disable_destructive_guard():
    """Turn off the destructive-migration detection."""
    return Mutation(
        "NC-4", DERIVE,
        "        if unsafe:",
        "        if False and unsafe:",
        "TestE2ESandboxReplayRefusesDestructiveMigrations",
    )


def nc5_drop_1019_from_replay():
    """Drop 1019_model_residency.sql from the replay set.

    This reproduces the ORIGINAL defect: the sandbox boots without
    models_canonical.residency => the real gateway answers HTTP 500
    routing_database_error with
        ERROR: column mc.residency does not exist (SQLSTATE 42703)
    """
    return Mutation(
        "NC-5", DERIVE,
        "        if index >= mark and (pathlib.Path(startup_dir) / name).exists()\n",
        "        if index >= mark and (pathlib.Path(startup_dir) / name).exists() \\\n"
        "                and name != \"1019_model_residency.sql\"\n",
        "TestE2ESandboxReplayCoversManifestTail",
    )


def nc6_ignore_dead_branch():
    """Simulate a scanner that treats IF FALSE as reachable."""
    return Mutation(
        "NC-6", DERIVE,
        'active = possible and condition != "FALSE"',
        'active = possible',
        "TestE2ESandboxDestructiveBranchReachability",
    )


def nc7_routine_body_unscanned():
    """Stop recursing into CREATE FUNCTION/PROCEDURE bodies.

    A routine body written as a string or dollar-quoted literal is a single
    token to the outer scan, so a DROP/RENAME inside it is invisible unless
    the body is parsed recursively.
    """
    return Mutation(
        "NC-7", DERIVE,
        "            if _unsafe_sql(following[0], procedural=True):",
        "            if False and _unsafe_sql(following[0], procedural=True):",
        "TestE2ESandboxDestructiveBranchReachability",
    )


CONTROLS = [
    ("NC-1", nc1_handwritten_list),
    ("NC-2", nc2_version_only_match),
    ("NC-3", nc3_watermark_too_far),
    ("NC-4", nc4_disable_destructive_guard),
    ("NC-5", nc5_drop_1019_from_replay),
    ("NC-6", nc6_ignore_dead_branch),
    ("NC-7", nc7_routine_body_unscanned),
]


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--only", default=None,
                        help="run a single control, e.g. NC-2")
    args = parser.parse_args()

    selected = CONTROLS
    if args.only:
        selected = [c for c in CONTROLS if c[0] == args.only]
        if not selected:
            raise SystemExit("unknown control %r" % args.only)

    print("baseline sha256:")
    print("  %s  %s" % (sha256(DERIVE), DERIVE.name))
    print("  %s  %s" % (sha256(SANDBOX), SANDBOX.name))
    passed, output = run_gate()
    print("baseline gate: %s" % ("GREEN" if passed else "RED"))
    if not passed:
        print(output[-3000:])
        raise SystemExit(
            "the gate is RED at baseline => the controls would be meaningless")
    print("")

    results = []
    for name, builder in selected:
        print("=== %s ===" % name)
        result = run_control(builder())
        results.append(result)
        print("  status: %s" % result["status"])
        print("  expect: %s" % (result["expect"] or "(any test)"))
        print("  detail: %s" % result["detail"])
        if result["output"]:
            for line in result["output"].splitlines()[-12:]:
                print("  | %s" % line)
        print("")

    print("=== summary ===")
    bad = [r for r in results if r["status"] != "PASS"]
    for r in results:
        print("  %-6s %s" % (r["name"], r["status"]))
    print("")
    print("final sha256:")
    print("  %s  %s" % (sha256(DERIVE), DERIVE.name))
    print("  %s  %s" % (sha256(SANDBOX), SANDBOX.name))
    if bad:
        print("")
        print("FAILED controls: %s" % ", ".join(r["name"] for r in bad))
        return 1
    print("")
    print("ALL CONTROLS: red while mutated => green after restore => PASS")
    return 0


if __name__ == "__main__":
    sys.exit(main())
