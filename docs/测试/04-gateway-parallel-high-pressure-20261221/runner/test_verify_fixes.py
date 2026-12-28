#!/usr/bin/env python3
"""Offline unit tests for verify_fixes.py.

No network, SSH, gateway, database or Go toolchain access is performed; the
external command wrappers are replaced with fakes.
"""
from __future__ import annotations

import argparse
import contextlib
import io
import json
import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock

RUNNER_DIR = Path(__file__).resolve().parent
if str(RUNNER_DIR) not in sys.path:
    sys.path.insert(0, str(RUNNER_DIR))

import verify_fixes as vf  # noqa: E402


def _completed(cmd, rc=0, stdout="", stderr=""):
    return subprocess.CompletedProcess(cmd, rc, stdout=stdout, stderr=stderr)


def _which_fake(name, path=None):
    return "/fake/go" if name == "go" else "/fake/gofmt"


def _live_args(**overrides):
    base = {
        "skip_preflight": False,
        "keep_env": False,
        "expect_window_seconds": 1080.0,
        "expect_sha": None,
        "sample_seconds": 1,
    }
    base.update(overrides)
    return argparse.Namespace(**base)


class PrometheusParsingTests(unittest.TestCase):
    def test_parse_metric_lines_with_labels_and_comments(self):
        lines = [
            "# HELP telemetry_request_log_retry_total retries",
            "# TYPE telemetry_request_log_retry_total counter",
            'telemetry_request_log_retry_total{outcome="success"} 12',
            'telemetry_request_log_retry_total{outcome="dropped"} 0',
            "request_journey_observation_outbox_claim_total 1024",
            "",
        ]
        parsed = vf.parse_prometheus_lines(lines)
        self.assertEqual(parsed[vf.retry_metric_key("success")], 12.0)
        self.assertEqual(parsed[vf.retry_metric_key("dropped")], 0.0)
        self.assertEqual(parsed["request_journey_observation_outbox_claim_total"], 1024.0)

    def test_parse_ignores_garbage_and_non_numeric(self):
        lines = ["not a metric", "metric_no_value", 'metric{label="x"} abc', "ok 2.5"]
        parsed = vf.parse_prometheus_lines(lines)
        self.assertEqual(parsed, {"ok": 2.5})

    def test_retry_metric_key_shape(self):
        self.assertEqual(
            vf.retry_metric_key("exhausted"),
            'telemetry_request_log_retry_total{outcome="exhausted"}',
        )

    def test_metric_value_missing_is_zero(self):
        self.assertEqual(vf.metric_value({"a": 2.0}, "a"), 2.0)
        self.assertEqual(vf.metric_value({}, "a"), 0.0)


class VersionTests(unittest.TestCase):
    INFO = {
        "_port": 8781,
        "_url": "http://192.168.31.211:8781",
        "version": "2.6.22-e66f580a-dirty-20261228-3575",
        "build_seq": 3575,
        "git_sha": "e66f580a19",
    }

    def test_info_without_expected_sha_is_info(self):
        status, detail = vf.evaluate_version(self.INFO)
        self.assertEqual(status, "INFO")
        self.assertIn("build_seq=3575", detail)
        self.assertIn("port=8781", detail)

    def test_prefix_match_both_directions(self):
        for want in ("e66f580a", "e66f580a19", "e66f580a19abcdef"):
            status, _ = vf.evaluate_version(self.INFO, want)
            self.assertEqual(status, "PASS", want)

    def test_mismatch_and_empty_sha_fail(self):
        status, detail = vf.evaluate_version(self.INFO, "deadbeef")
        self.assertEqual(status, "FAIL")
        self.assertIn("expected_sha=deadbeef", detail)
        status, _ = vf.evaluate_version(dict(self.INFO, git_sha=""), "e66f580a")
        self.assertEqual(status, "FAIL")


class OutboxDrainTests(unittest.TestCase):
    @staticmethod
    def _sample(rows, claim=0, ack=0, fail=0):
        return {
            "rows": rows,
            "claim_total": claim,
            "ack_total": ack,
            "claim_failure_total": fail,
        }

    def test_empty_outbox_passes(self):
        status, detail = vf.evaluate_outbox_drain(
            self._sample(0, 5, 5), self._sample(0, 5, 5), 15.0
        )
        self.assertEqual(status, "PASS")
        self.assertIn("outbox empty", detail)

    def test_ack_progress_passes_with_net_and_rate(self):
        first = self._sample(1000, 10, 10)
        second = self._sample(900, 40, 40)
        status, detail = vf.evaluate_outbox_drain(first, second, 30.0)
        self.assertEqual(status, "PASS")
        self.assertIn("net -100", detail)
        self.assertIn("ack_delta=30", detail)
        self.assertIn("~1.0/s", detail)

    def test_backlog_without_progress_fails(self):
        first = self._sample(1000, 10, 10)
        second = self._sample(1000, 10, 10)
        status, detail = vf.evaluate_outbox_drain(first, second, 15.0)
        self.assertEqual(status, "FAIL")
        self.assertIn("no drain progress", detail)

    def test_backlog_growth_without_acks_fails_with_plus_net(self):
        first = self._sample(1000, 10, 10)
        second = self._sample(1100, 10, 10)
        status, detail = vf.evaluate_outbox_drain(first, second, 15.0)
        self.assertEqual(status, "FAIL")
        self.assertIn("net +100", detail)

    def test_ack_progress_with_growing_backlog_still_passes(self):
        # The check judges drainer progress (ack>0), not net drain, so
        # background traffic growth alone does not fail the preflight.
        first = self._sample(1000, 10, 10)
        second = self._sample(1100, 40, 40)
        status, detail = vf.evaluate_outbox_drain(first, second, 15.0)
        self.assertEqual(status, "PASS")
        self.assertIn("net +100", detail)
        self.assertIn("ack_delta=30", detail)

    def test_claim_failure_delta_fails_even_when_acking(self):
        first = self._sample(1000, 10, 10, fail=0)
        second = self._sample(900, 40, 40, fail=1)
        status, detail = vf.evaluate_outbox_drain(first, second, 15.0)
        self.assertEqual(status, "FAIL")
        self.assertIn("claim failures increasing", detail)

    def test_zero_interval_does_not_divide_by_zero(self):
        first = self._sample(100, 0, 0)
        second = self._sample(90, 10, 10)
        status, detail = vf.evaluate_outbox_drain(first, second, 0.0)
        self.assertEqual(status, "PASS")
        self.assertIn("~0.0/s", detail)


class ListKeysLatencyTests(unittest.TestCase):
    EXPLAIN = "\n".join(
        [
            "PREPARE",
            "Limit  (cost=0.43..8.45 rows=1 width=8) (actual time=7.500..7.510 rows=1 loops=1)",
            "Planning Time: 0.200 ms",
            "Execution Time: 7.610 ms",
        ]
    )

    def test_parse_execution_time_from_explain(self):
        self.assertEqual(vf.parse_list_keys_latency_ms(self.EXPLAIN), 7.61)

    def test_parse_multiple_execution_times(self):
        combined = "\n".join(
            [
                self.EXPLAIN,
                "Limit  (actual time=0.500..0.510 rows=1 loops=1)",
                "Execution Time: 0.610 ms",
                "Limit  (actual time=9.100..9.110 rows=1 loops=1)",
                "Execution Time: 9.210 ms",
            ]
        )
        self.assertEqual(vf.parse_list_keys_latencies_ms(combined), [7.61, 0.61, 9.21])
        self.assertEqual(vf.parse_list_keys_latencies_ms(""), [])

    def test_parse_missing_returns_none(self):
        self.assertIsNone(vf.parse_list_keys_latency_ms(""))
        self.assertIsNone(vf.parse_list_keys_latency_ms("Execution Time: n/a"))
        self.assertIsNone(vf.parse_list_keys_latency_ms(None))


class ParsePipeRowsTests(unittest.TestCase):
    def test_parse_pipe_rows_skips_blank_and_short_lines(self):
        output = "a|b|c\n\nx|y\n1|2|3|4\n"
        rows = vf.parse_pipe_rows(output, 3)
        self.assertEqual(rows, [["a", "b", "c"], ["1", "2", "3", "4"]])

    def test_parse_pipe_rows_empty_output(self):
        self.assertEqual(vf.parse_pipe_rows("", 3), [])
        self.assertEqual(vf.parse_pipe_rows(None, 3), [])


class PgPreflightTests(unittest.TestCase):
    @staticmethod
    def _snapshot(**overrides):
        snapshot = {
            "idle_blockers": [],
            "stuck_autovacuum": [],
            "api_keys_bytes": 1_000_000,
            "api_keys_live": 442,
            "api_keys_latency_ms": 120.0,
            "outbox_bytes": 100_000_000,
            "outbox_live": 800_000,
            "outbox_dead": 10,
            "query_errors": [],
        }
        snapshot.update(overrides)
        return snapshot

    def _by_name(self, snapshot):
        findings = vf.evaluate_pg_preflight(snapshot)
        grouped = {}
        for status, name, detail in findings:
            grouped.setdefault(name, []).append((status, detail))
        return grouped

    def test_clean_snapshot_has_no_warn_blocked_or_fail(self):
        grouped = self._by_name(self._snapshot())
        self.assertEqual(grouped["api_keys_latency"][0][0], "PASS")
        self.assertEqual(grouped["api_keys_bloat"][0][0], "INFO")
        statuses = {status for entries in grouped.values() for status, _ in entries}
        self.assertTrue(statuses <= {"PASS", "INFO"})
        self.assertNotIn("outbox_bloat", grouped)

    def test_slow_listkeys_blocks_live_run(self):
        grouped = self._by_name(self._snapshot(api_keys_latency_ms=7600.0))
        self.assertEqual(grouped["api_keys_latency"][0][0], "BLOCKED")
        self.assertIn("7600ms > 5000ms", grouped["api_keys_latency"][0][1])
        self.assertIn("503", grouped["api_keys_latency"][0][1])

    def test_unmeasurable_listkeys_fails(self):
        grouped = self._by_name(self._snapshot(api_keys_latency_ms=None))
        self.assertEqual(grouped["api_keys_latency"][0][0], "FAIL")
        statuses = [s for s, _ in grouped["api_keys_latency"]]
        self.assertEqual(statuses, ["FAIL"])

    def test_listkeys_detail_includes_all_samples(self):
        grouped = self._by_name(
            self._snapshot(
                api_keys_latency_ms=7600.0,
                api_keys_latency_samples=[566.0, 7600.0, 900.0],
            )
        )
        detail = grouped["api_keys_latency"][0][1]
        self.assertIn("[samples: 566ms, 7600ms, 900ms]", detail)
        grouped = self._by_name(
            self._snapshot(
                api_keys_latency_ms=566.0,
                api_keys_latency_samples=[566.0, 400.0, 510.0],
            )
        )
        self.assertEqual(grouped["api_keys_latency"][0][0], "PASS")
        self.assertIn("[samples: 566ms, 400ms, 510ms]", grouped["api_keys_latency"][0][1])

    def test_idle_in_transaction_warns_with_sample_and_does_not_block(self):
        grouped = self._by_name(
            self._snapshot(idle_blockers=[["1017879", "salesdecorate", "499000"]])
        )
        self.assertEqual(grouped["vacuum_blocker"][0][0], "WARN")
        detail = grouped["vacuum_blocker"][0][1]
        self.assertIn("pid=1017879", detail)
        self.assertIn("user=salesdecorate", detail)
        self.assertIn("does not block R-LIVE", detail)

    def test_stuck_autovacuum_warns_with_sample_and_does_not_block(self):
        grouped = self._by_name(
            self._snapshot(
                stuck_autovacuum=[["4076814", "300000", "Lock", "BufferPin"]]
            )
        )
        self.assertEqual(grouped["stuck_autovacuum"][0][0], "WARN")
        detail = grouped["stuck_autovacuum"][0][1]
        self.assertIn("pid=4076814", detail)
        self.assertIn("wait=Lock/BufferPin", detail)

    def test_only_listkeys_latency_and_query_errors_are_blocking_or_failing(self):
        snapshot = self._snapshot(
            idle_blockers=[["1017879", "salesdecorate", "499000"]],
            stuck_autovacuum=[["4076814", "300000", "Lock", "BufferPin"]],
            api_keys_bytes=359 * 1024 * 1024,
            api_keys_live=442,
            outbox_dead=5_415_626,
        )
        statuses = [status for status, _, _ in vf.evaluate_pg_preflight(snapshot)]
        self.assertEqual(set(statuses), {"PASS", "WARN"})

    def test_api_keys_bloat_warns(self):
        grouped = self._by_name(
            self._snapshot(
                api_keys_bytes=359 * 1024 * 1024,
                api_keys_live=442,
            )
        )
        status, detail = grouped["api_keys_bloat"][0]
        self.assertEqual(status, "WARN")
        self.assertIn("359MiB", detail)
        self.assertIn("space reusable", detail)

    def test_api_keys_bloat_distinguishes_pending_vacuum_from_reusable_space(self):
        grouped = self._by_name(
            self._snapshot(
                api_keys_bytes=359 * 1024 * 1024,
                api_keys_live=442,
                api_keys_dead=781_855,
            )
        )
        detail = grouped["api_keys_bloat"][0][1]
        self.assertIn("dead_tup=781855 awaiting vacuum", detail)
        self.assertNotIn("space reusable", detail)

    def test_api_keys_below_bloat_threshold_is_info(self):
        grouped = self._by_name(
            self._snapshot(api_keys_bytes=10 * 1024 * 1024, api_keys_live=442)
        )
        self.assertEqual(grouped["api_keys_bloat"][0][0], "INFO")

    def test_outbox_dead_tuples_warns(self):
        grouped = self._by_name(
            self._snapshot(
                outbox_bytes=int(4.86 * 1024 * 1024 * 1024),
                outbox_live=800_000,
                outbox_dead=5_415_626,
            )
        )
        status, detail = grouped["outbox_bloat"][0]
        self.assertEqual(status, "WARN")
        self.assertIn("dead_est=5415626", detail)

    def test_query_errors_fail_not_silent_pass(self):
        grouped = self._by_name(
            self._snapshot(query_errors=["idle_blockers: connection refused"])
        )
        self.assertEqual(grouped["pg_query_error"][0][0], "FAIL")
        self.assertIn("connection refused", grouped["pg_query_error"][0][1])


class R08SummaryTests(unittest.TestCase):
    def test_pass_within_window(self):
        result = {
            "status": "PASS",
            "checks": [
                {"name": "load", "status": "PASS"},
                {"name": "recovery_detect", "status": "PASS"},
            ],
            "evidence": {"recovery": {"elapsed_seconds": 812.5, "detected": True}},
        }
        summary = vf.summarize_r08_result(result, 1080.0)
        self.assertEqual(summary["status"], "PASS")
        self.assertEqual(summary["elapsed_seconds"], 812.5)
        self.assertTrue(summary["detected"])
        self.assertEqual(summary["failed_checks"], [])
        self.assertFalse(summary["window_exceeded"])

    def test_window_exceeded_is_strict_greater_than(self):
        exact = {
            "status": "PASS",
            "checks": [],
            "evidence": {"recovery": {"elapsed_seconds": 1080.0, "detected": True}},
        }
        self.assertFalse(vf.summarize_r08_result(exact, 1080.0)["window_exceeded"])
        over = {
            "status": "PASS",
            "checks": [],
            "evidence": {"recovery": {"elapsed_seconds": 1080.1, "detected": True}},
        }
        self.assertTrue(vf.summarize_r08_result(over, 1080.0)["window_exceeded"])

    def test_no_expected_window_never_exceeds(self):
        result = {
            "status": "PASS",
            "checks": [],
            "evidence": {"recovery": {"elapsed_seconds": 5000.0, "detected": True}},
        }
        self.assertFalse(vf.summarize_r08_result(result, None)["window_exceeded"])

    def test_failed_checks_are_listed(self):
        result = {
            "status": "FAIL",
            "checks": [
                {"name": "load", "status": "PASS"},
                {"name": "recovery_detect", "status": "FAIL"},
                {"name": "cooldown", "status": "FAIL"},
            ],
            "evidence": {},
        }
        summary = vf.summarize_r08_result(result, 1080.0)
        self.assertEqual(summary["status"], "FAIL")
        self.assertEqual(summary["failed_checks"], ["recovery_detect", "cooldown"])
        self.assertIsNone(summary["elapsed_seconds"])
        self.assertFalse(summary["window_exceeded"])


class DiscoveryTests(unittest.TestCase):
    def _fetch(self, table):
        def fetch(url):
            for token, response in table.items():
                if token in url:
                    return response
            return 0, ""
        return fetch

    def test_discover_gateway_picks_highest_build_seq(self):
        table = {
            ":8781/": (200, json.dumps({"build_seq": 3574, "git_sha": "old", "version": "v3574"})),
            ":8783/": (200, json.dumps({"build_seq": 3575, "git_sha": "new", "version": "v3575"})),
            ":8784/": (404, ""),
        }
        info = vf.discover_gateway(self._fetch(table))
        self.assertIsNotNone(info)
        self.assertEqual(info["_port"], 8783)
        self.assertEqual(info["build_seq"], 3575)
        self.assertEqual(info["_url"], f"http://{vf.HOST_GATEWAY}:8783")

    def test_discover_gateway_none_when_no_gateway(self):
        self.assertIsNone(vf.discover_gateway(lambda url: (0, "")))

    def test_discover_gateway_ignores_bad_json_and_non_dict(self):
        table = {
            ":8781/": (200, "{not json"),
            ":8783/": (200, json.dumps(["a", "list"])),
            ":8784/": (200, json.dumps({"build_seq": 9, "git_sha": "ok"})),
        }
        info = vf.discover_gateway(self._fetch(table))
        self.assertIsNotNone(info)
        self.assertEqual(info["_port"], 8784)

    @staticmethod
    def _runner(out, rc=0):
        def run(command, input_text=None, timeout=40):
            return rc, out, ""
        return run

    def test_container_for_port_matches_gateway_containers_only(self):
        out = "\n".join(
            [
                "llm-gateway-211-a|0.0.0.0:8781->8781/tcp, :::8781->8781/tcp",
                "some-other-service|0.0.0.0:8781->8781/tcp",
                "llm-gateway-211-b|0.0.0.0:8783->8783/tcp",
            ]
        )
        runner = self._runner(out)
        self.assertEqual(vf.container_for_port(8781, runner), "llm-gateway-211-a")
        self.assertEqual(vf.container_for_port(8783, runner), "llm-gateway-211-b")
        self.assertIsNone(vf.container_for_port(8784, runner))

    def test_container_for_port_runner_failure_returns_none(self):
        self.assertIsNone(vf.container_for_port(8781, self._runner("", rc=255)))

    def test_fetch_metrics_parses_metrics_on_http_200(self):
        out = "\n".join(
            [
                'telemetry_request_log_retry_total{outcome="success"} 3',
                "request_journey_observation_outbox_claim_total 1024",
                "__HTTP__=200",
            ]
        )
        metrics = vf.fetch_metrics("llm-gateway-211-a", 8781, self._runner(out))
        self.assertIsNotNone(metrics)
        self.assertEqual(metrics[vf.retry_metric_key("success")], 3.0)
        self.assertEqual(metrics["request_journey_observation_outbox_claim_total"], 1024.0)
        self.assertNotIn("__HTTP__", metrics)

    def test_fetch_metrics_http_200_without_series_is_empty_dict(self):
        metrics = vf.fetch_metrics("c", 8781, self._runner("__HTTP__=200\n"))
        self.assertEqual(metrics, {})
        self.assertIsNotNone(metrics)

    def test_fetch_metrics_non_200_or_transport_failure_is_none(self):
        none_cases = [
            self._runner("__HTTP__=401\n"),
            self._runner("__HTTP__=000\n"),
            self._runner("", rc=1),
            self._runner("garbage\n", rc=0),
        ]
        for runner in none_cases:
            self.assertIsNone(vf.fetch_metrics("c", 8781, runner))

    def test_fetch_metrics_command_never_echoes_token(self):
        seen = []

        def run(command, input_text=None, timeout=40):
            seen.append(command)
            return 0, "__HTTP__=200\n", ""

        vf.fetch_metrics("c", 8781, run)
        self.assertEqual(len(seen), 1)
        self.assertIn("/metrics", seen[0])
        self.assertIn("__HTTP__=", seen[0])
        self.assertIn("grep -E", seen[0])


class LiveFlowTests(unittest.TestCase):
    def _run_live(self, args, fake_run, preflight_rc=0):
        stdout = io.StringIO()
        with mock.patch.object(vf, "cmd_preflight", return_value=preflight_rc), \
                mock.patch.object(vf.subprocess, "run", side_effect=fake_run):
            with contextlib.redirect_stdout(stdout):
                rc = vf.cmd_live(args)
        return rc, stdout.getvalue()

    def test_live_aborts_before_runner_when_preflight_blocked(self):
        calls = []

        def fake_run(cmd, **kwargs):
            calls.append(cmd)
            return _completed(cmd, 0)

        rc, out = self._run_live(_live_args(), fake_run, preflight_rc=vf.EXIT_BLOCKED)
        self.assertEqual(rc, vf.EXIT_BLOCKED)
        self.assertEqual(calls, [])
        self.assertIn("LIVE_ABORTED: preflight=BLOCKED", out)

    def test_live_aborts_before_runner_when_preflight_fails(self):
        calls = []

        def fake_run(cmd, **kwargs):
            calls.append(cmd)
            return _completed(cmd, 0)

        rc, out = self._run_live(_live_args(), fake_run, preflight_rc=vf.EXIT_FAIL)
        self.assertEqual(rc, vf.EXIT_FAIL)
        self.assertEqual(calls, [])
        self.assertIn("LIVE_ABORTED: preflight=FAIL", out)

    def test_live_always_runs_env_down_when_runner_fails(self):
        calls = []
        recorded_env = []

        def fake_run(cmd, **kwargs):
            calls.append(list(cmd))
            recorded_env.append(kwargs.get("env") or {})
            if any("routing_reliability.py" in str(part) for part in cmd):
                return _completed(cmd, 1)
            return _completed(cmd, 0)

        with tempfile.TemporaryDirectory() as tmp:
            with mock.patch.object(vf, "ROUTING_REPORTS", Path(tmp)):
                rc, out = self._run_live(_live_args(), fake_run)

        self.assertEqual(rc, vf.EXIT_FAIL)
        self.assertTrue(
            any("env-down" in c and any("campaign_ctl.py" in p for p in c) for c in calls),
            calls,
        )
        self.assertTrue(
            any(kwargs_env.get("GWLOAD_TARGET") == "existing211" for kwargs_env in recorded_env),
            recorded_env,
        )
        self.assertIn("LIVE_RESULT=FAIL", out)
        self.assertIn("no new run directory", out)

    def test_live_success_parses_result_and_passes(self):
        holder = {}

        def fake_run(cmd, **kwargs):
            if any("routing_reliability.py" in str(part) for part in cmd):
                run_dir = Path(holder["tmp"]) / "20261228T000000-1"
                target = run_dir / "R-08-auth-401"
                target.mkdir(parents=True, exist_ok=True)
                (target / "result.json").write_text(
                    json.dumps(
                        {
                            "id": "R-08-auth-401",
                            "status": "PASS",
                            "checks": [{"name": "recovery_detect", "status": "PASS"}],
                            "evidence": {
                                "recovery": {"elapsed_seconds": 100.0, "detected": True}
                            },
                        }
                    ),
                    encoding="utf-8",
                )
                return _completed(cmd, 0)
            return _completed(cmd, 0)

        with tempfile.TemporaryDirectory() as tmp:
            holder["tmp"] = tmp
            with mock.patch.object(vf, "ROUTING_REPORTS", Path(tmp)):
                rc, out = self._run_live(_live_args(), fake_run)
        self.assertEqual(rc, vf.EXIT_PASS)
        self.assertIn("LIVE_RESULT=PASS", out)
        self.assertIn("recovery_elapsed_s=100.0", out)

    def _run_live_with_result(self, result, runner_rc=0):
        holder = {}

        def fake_run(cmd, **kwargs):
            if any("routing_reliability.py" in str(part) for part in cmd):
                target = Path(holder["tmp"]) / "run1" / "R-08-auth-401"
                target.mkdir(parents=True, exist_ok=True)
                (target / "result.json").write_text(
                    json.dumps(result), encoding="utf-8"
                )
                return _completed(cmd, runner_rc)
            return _completed(cmd, 0)

        with tempfile.TemporaryDirectory() as tmp:
            holder["tmp"] = tmp
            with mock.patch.object(vf, "ROUTING_REPORTS", Path(tmp)):
                return self._run_live(_live_args(), fake_run)

    def test_live_window_exceeded_fails(self):
        rc, out = self._run_live_with_result(
            {
                "id": "R-08-auth-401",
                "status": "PASS",
                "checks": [],
                "evidence": {"recovery": {"elapsed_seconds": 2000.0, "detected": True}},
            }
        )
        self.assertEqual(rc, vf.EXIT_FAIL)
        self.assertIn("LIVE_RESULT=FAIL", out)
        self.assertIn("r08_window", out)

    def test_live_failed_checks_fail_run(self):
        rc, out = self._run_live_with_result(
            {
                "id": "R-08-auth-401",
                "status": "FAIL",
                "checks": [{"name": "recovery_detect", "status": "FAIL"}],
                "evidence": {"recovery": {"elapsed_seconds": 10.0, "detected": False}},
            },
            runner_rc=1,
        )
        self.assertEqual(rc, vf.EXIT_FAIL)
        self.assertIn("failed: ['recovery_detect']", out)

    def test_live_keep_env_skips_env_down(self):
        calls = []

        def fake_run(cmd, **kwargs):
            calls.append(list(cmd))
            return _completed(cmd, 1)

        with tempfile.TemporaryDirectory() as tmp:
            with mock.patch.object(vf, "ROUTING_REPORTS", Path(tmp)):
                rc, out = self._run_live(_live_args(keep_env=True), fake_run)
        self.assertEqual(rc, vf.EXIT_FAIL)
        self.assertFalse(any("env-down" in c for c in calls), calls)
        self.assertIn("skipped by --keep-env", out)
        self.assertIn("LIVE_RESULT=FAIL", out)


class DeployTests(unittest.TestCase):
    def _run_deploy(self, responses, allow_dirty=False):
        calls = []
        responses = list(responses)

        def fake_run(cmd, **kwargs):
            calls.append(list(cmd))
            if responses:
                return responses.pop(0)
            return _completed(cmd, 0)

        out = io.StringIO()
        with mock.patch.object(vf.subprocess, "run", side_effect=fake_run):
            with contextlib.redirect_stdout(out):
                rc = vf.cmd_deploy(argparse.Namespace(allow_dirty=allow_dirty))
        return rc, calls, out.getvalue()

    def test_deploy_refuses_dirty_worktree(self):
        rc, calls, out = self._run_deploy(
            [_completed(["git"], 0, stdout=" M domains/credential/breaker.go\n")]
        )
        self.assertEqual(rc, vf.EXIT_FAIL)
        self.assertEqual(len(calls), 1)
        self.assertEqual(calls[0][0], "git")
        self.assertIn("worktree dirty", out)

    def test_deploy_runs_standard_script_when_clean(self):
        rc, calls, out = self._run_deploy(
            [_completed(["git"], 0, stdout=""), _completed(["bash"], 0)]
        )
        self.assertEqual(rc, vf.EXIT_PASS)
        self.assertEqual(len(calls), 2)
        self.assertTrue(any("deploy-211.sh" in " ".join(c) for c in calls))
        self.assertIn("DD_SSH_TARGET=211", out)

    def test_deploy_allow_dirty_runs_script(self):
        rc, calls, _ = self._run_deploy(
            [_completed(["git"], 0, stdout="?? scratch.txt\n"), _completed(["bash"], 0)],
            allow_dirty=True,
        )
        self.assertEqual(rc, vf.EXIT_PASS)
        self.assertTrue(any("deploy-211.sh" in " ".join(c) for c in calls))

    def test_deploy_propagates_script_failure(self):
        rc, _, out = self._run_deploy(
            [_completed(["git"], 0, stdout=""), _completed(["bash"], 7)]
        )
        self.assertEqual(rc, vf.EXIT_FAIL)
        self.assertIn("rc=7", out)


class UnitTests(unittest.TestCase):
    def _run_unit(self, fake_run, which=None):
        out = io.StringIO()
        with mock.patch.object(vf.shutil, "which", side_effect=which or _which_fake), \
                mock.patch.object(vf.subprocess, "run", side_effect=fake_run):
            with contextlib.redirect_stdout(out):
                rc = vf.cmd_unit(argparse.Namespace())
        return rc, out.getvalue()

    def test_gofmt_targets_exist_and_cover_retry_file(self):
        self.assertIn(
            "domains/hooks/observability/telemetry/request_log_retry.go",
            vf.GO_FILES_OUT_OF_FMT,
        )
        missing = [f for f in vf.GO_FILES_OUT_OF_FMT if not (vf.REPO_ROOT / f).is_file()]
        self.assertEqual(missing, [])

    def test_unit_fails_without_go_binary(self):
        calls = []

        def fake_run(cmd, **kwargs):
            calls.append(cmd)
            return _completed(cmd, 0)

        rc, out = self._run_unit(fake_run, which=lambda name, path=None: None)
        self.assertEqual(rc, vf.EXIT_FAIL)
        self.assertEqual(calls, [])
        self.assertIn("UNIT_RESULT=FAIL", out)

    def test_unit_runs_all_steps_and_passes(self):
        calls = []

        def fake_run(cmd, **kwargs):
            calls.append(list(cmd))
            return _completed(cmd, 0)

        rc, out = self._run_unit(fake_run)
        self.assertEqual(rc, vf.EXIT_PASS)
        self.assertIn("UNIT_RESULT=PASS", out)
        # 4 go test runs + 1 go build + 1 gofmt -l
        self.assertEqual(len(calls), 6)
        self.assertEqual(calls[0][:2], ["/fake/go", "test"])
        self.assertTrue(any(c[0] == "/fake/go" and c[1] == "build" for c in calls))
        self.assertTrue(any(c[0] == "/fake/gofmt" and "-l" in c for c in calls))
        self.assertEqual(sum(1 for c in calls if "-race" in c), 2)

    def test_unit_fails_when_go_test_fails(self):
        def fake_run(cmd, **kwargs):
            if cmd[0] == "/fake/go" and cmd[1] == "test":
                return _completed(cmd, 1, stdout="--- FAIL: TestX\nFAIL\n")
            return _completed(cmd, 0)

        rc, out = self._run_unit(fake_run)
        self.assertEqual(rc, vf.EXIT_FAIL)
        self.assertIn("UNIT_RESULT=FAIL", out)
        self.assertIn("--- FAIL: TestX", out)

    def test_unit_fails_when_gofmt_reports_dirty(self):
        def fake_run(cmd, **kwargs):
            if cmd[0] == "/fake/gofmt":
                return _completed(cmd, 0, stdout="domains/credential/breaker.go\n")
            return _completed(cmd, 0)

        rc, out = self._run_unit(fake_run)
        self.assertEqual(rc, vf.EXIT_FAIL)
        self.assertIn("UNIT_RESULT=FAIL", out)
        self.assertIn("needs formatting", out)


class ParserTests(unittest.TestCase):
    def _parse(self, argv):
        env = {k: v for k, v in os.environ.items() if k != "VERIFY_EXPECT_SHA"}
        with mock.patch.dict(os.environ, env, clear=True):
            return vf.build_parser().parse_args(argv)

    def test_preflight_defaults(self):
        args = self._parse(["preflight"])
        self.assertEqual(args.command, "preflight")
        self.assertIsNone(args.expect_sha)
        self.assertEqual(args.sample_seconds, 15)
        self.assertIs(args.func, vf.cmd_preflight)

    def test_preflight_expect_sha_and_sample_seconds(self):
        args = self._parse(["preflight", "--expect-sha", "abc123", "--sample-seconds", "3"])
        self.assertEqual(args.expect_sha, "abc123")
        self.assertEqual(args.sample_seconds, 3)

    def test_live_defaults(self):
        args = self._parse(["live"])
        self.assertIs(args.func, vf.cmd_live)
        self.assertEqual(args.expect_window_seconds, 1080.0)
        self.assertFalse(args.skip_preflight)
        self.assertFalse(args.keep_env)

    def test_all_parser_does_not_expose_skip_preflight(self):
        args = self._parse(["all"])
        self.assertIs(args.func, vf.cmd_all)
        with self.assertRaises(SystemExit) as ctx, contextlib.redirect_stderr(io.StringIO()):
            self._parse(["all", "--skip-preflight"])
        self.assertEqual(ctx.exception.code, 2)

    def test_deploy_defaults(self):
        args = self._parse(["deploy"])
        self.assertIs(args.func, vf.cmd_deploy)
        self.assertFalse(args.allow_dirty)

    def test_unit_parser_defaults(self):
        args = self._parse(["unit"])
        self.assertIs(args.func, vf.cmd_unit)

    def test_no_subcommand_has_no_func(self):
        args = self._parse([])
        self.assertEqual(args.command, None)
        self.assertIsNone(getattr(args, "func", None))

    def test_main_defaults_to_unit_without_subcommand(self):
        with mock.patch.object(vf, "cmd_unit", return_value=0) as m_unit:
            rc = vf.main([])
        self.assertEqual(rc, 0)
        m_unit.assert_called_once()

    def test_main_dispatches_preflight(self):
        with mock.patch.object(vf, "cmd_preflight", return_value=0) as m_pre:
            rc = vf.main(["preflight", "--sample-seconds", "3"])
        self.assertEqual(rc, 0)
        self.assertEqual(m_pre.call_args[0][0].sample_seconds, 3)


class GoEnvTests(unittest.TestCase):
    def test_go_env_keeps_existing_path_and_prepends_extras(self):
        env = vf._go_env()
        original = os.environ.get("PATH", "")
        if original:
            self.assertIn(original, env["PATH"])
        if Path("/opt/homebrew/bin").is_dir():
            self.assertTrue(env["PATH"].startswith("/opt/homebrew/bin"))

    def test_go_env_does_not_mutate_os_environ(self):
        before = os.environ.get("PATH")
        vf._go_env()
        self.assertEqual(os.environ.get("PATH"), before)


if __name__ == "__main__":
    unittest.main()
