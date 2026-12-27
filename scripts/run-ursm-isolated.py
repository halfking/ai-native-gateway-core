#!/usr/bin/env python3
"""Run the full ursmcheck suite against disposable PostgreSQL 17 instances.

Run from a full clone with origin/main. Tests cover HEAD plus staged changes.
Requires Python 3.9+, Go, local Docker with postgres:17, PostgreSQL 17 server
tools (PG17_BIN if outside PATH) and pg_stat_statements. No external DSN used.
"""
import json
import os
import shutil
import signal
import subprocess
import sys
import tempfile
import time
from collections import deque
from contextlib import ExitStack
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
REQUIRED = set("""
TestCensusSendsExecutableSQL
TestW4OpRegistry_Regenerate
TestLiveDbHasReconciliationWriteShape
TestLivePgSlowQueryObservabilityIsActuallyUsable
TestSection14360ToastChunkIsFull
TestSection14397TodayLegPredicateIsEquivalentOnRealDB
TestSection14397PatrolVerdictUnchangedAfterPushdown
TestSection14397TodayLegScansOnlyTodaysPartition
TestSection14398LastActiveAtIsNotAProxyForLastRequestAt
TestSection14398SessionTaskIDSourceIsNotInterchangeable
""".split())


def verdict(lines, expected=REQUIRED):
    passed, bad, complete = set(), set(), False
    recent = deque(maxlen=12)
    for line in lines:
        event = json.loads(line)
        action, test = event["Action"], event.get("Test", "")
        if action == "output":
            recent.append(event["Output"])
        if action in ("skip", "fail"):
            print("".join(recent), file=sys.stderr)
            bad.add(test or "package")
        if action == "pass":
            if not test:
                complete = True
            elif "/" not in test:
                passed.add(test)
                if test in REQUIRED or len(passed) % 100 == 0:
                    print(f"PASS {len(passed)} {test}", flush=True)
    missing = expected - passed
    if bad or passed != expected or not complete:
        raise RuntimeError(f"skip/fail={sorted(bad)} missing={sorted(missing)[:15]} extra={sorted(passed - expected)[:15]} package_pass={complete}")
    return len(passed)
