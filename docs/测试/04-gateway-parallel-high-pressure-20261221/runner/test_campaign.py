#!/usr/bin/env python3
"""Offline unit tests for the campaign harness (no network, no services)."""
from __future__ import annotations

import json
import os
import subprocess
import sys
import unittest
from pathlib import Path

RUNNER_DIR = Path(__file__).resolve().parent
sys.path.insert(0, str(RUNNER_DIR))

import campaign_lib as lib  # noqa: E402
import seed_campaign  # noqa: E402

MODEL_REGISTRY = RUNNER_DIR.parent / "02-test-data" / "seeds" / "model-registry.json"
IDENTITY_MATRIX = RUNNER_DIR.parent / "02-test-data" / "seeds" / "identity-matrix.json"


class GuardTests(unittest.TestCase):
    def test_model_registry_and_guard(self) -> None:
        models = lib.load_model_registry(MODEL_REGISTRY)
        self.assertEqual(len(models), 6)
        allowed = lib.allowed_models(MODEL_REGISTRY)
        lib.guard_model(lib.MODEL_ALIASES["mini"], allowed)
        with self.assertRaises(lib.CampaignGuardError):
            lib.guard_model("gpt-4o", allowed)
        with self.assertRaises(lib.CampaignGuardError):
            lib.guard_model("__gwload_20261221__not-in-manifest", allowed)

    def test_gateway_url_guard(self) -> None:
        self.assertEqual(lib.validate_gateway_url(lib.GATEWAY_URL), lib.GATEWAY_URL)
        for bad in (
            "https://192.168.31.211:18881",
            "http://192.168.31.211:8781",
            "http://192.168.31.211:443",
            "http://example.com:18881",
            "http://192.168.31.211:18881/v1",
            "http://user:pass@192.168.31.211:18881",
        ):
            with self.assertRaises(lib.CampaignGuardError, msg=bad):
                lib.validate_gateway_url(bad)

    def test_dsn_guard(self) -> None:
        good = f"postgres://u:p@127.0.0.1:15434/{lib.TEST_DB_NAME}?sslmode=disable"
        fingerprint = lib.validate_test_dsn(good)
        self.assertEqual(len(fingerprint), 16)
        self.assertNotIn(lib.TEST_DB_NAME, fingerprint)
        for bad in (
            "postgres://u:p@127.0.0.1:5432/llm_gateway",
            "postgres://u:p@127.0.0.1:5432/other_test",
            "mysql://u:p@127.0.0.1/llm_gateway_loadtest_20261221_test",
            "",
        ):
            with self.assertRaises(lib.CampaignGuardError, msg=bad):
                lib.validate_test_dsn(bad)

    def test_mock_port_guard(self) -> None:
        for port in lib.MOCK_PORTS:
            self.assertEqual(lib.validate_mock_port(port), port)
        for bad in (8086, 8090, 8899, 18080, 19092):
            with self.assertRaises(lib.CampaignGuardError, msg=str(bad)):
                lib.validate_mock_port(bad)

    def test_identity_guard(self) -> None:
        good = [{"key": "sk-local", "tenant": "gwload-tenant-01",
                 "org": "gwload-org-01-a", "user": "gwload-u-01-a-1",
                 "device_seed": "gwload-fp-x"}]
        lib.validate_identities(good)
        self.assertEqual(len(lib.identity_seed("sk-local")), len("gwload-fp-") + 16)
        for bad in (
            [],
            [{"key": "", "tenant": "gwload-t", "org": "gwload-o", "user": "gwload-u", "device_seed": "d"}],
            [{"key": "k", "tenant": "real", "org": "gwload-o", "user": "gwload-u", "device_seed": "d"}],
        ):
            with self.assertRaises(lib.CampaignGuardError):
                lib.validate_identities(bad)


class SessionPlanTests(unittest.TestCase):
    def test_session_sequences(self) -> None:
        allowed = lib.allowed_models(MODEL_REGISTRY)
        short = lib.build_session_turns("short", allowed, 1, 0)
        medium = lib.build_session_turns("medium", allowed, 1, 0)
        long_plan = lib.build_session_turns("long", allowed, 5, 3)
        self.assertEqual(len(short), 3)
        self.assertEqual(len(medium), 6)
        self.assertTrue(11 <= len(long_plan) <= 20)
        self.assertGreaterEqual(sum(1 for t in long_plan if t["stream"]), 2)
        endpoints = {t["endpoint"] for t in short + medium + long_plan}
        self.assertEqual(endpoints, {"chat", "chat_stream", "messages", "responses"})
        for turn in short + medium + long_plan:
            lib.guard_model(turn["model"], allowed)
            self.assertIn(turn["shape"], lib.SHAPES)

    def test_payload_and_content(self) -> None:
        model = lib.MODEL_ALIASES["pro"]
        for shape in lib.SHAPES:
            content = lib.build_content(shape, 2, 9)
            self.assertIsInstance(content, str)
            self.assertGreater(len(content), 10)
        for endpoint in lib.ENDPOINTS:
            payload = lib.build_payload(endpoint, model, "synthetic")
            self.assertEqual(payload["model"], model)
        with self.assertRaises(lib.CampaignGuardError):
            lib.build_payload("chat", "gpt-4o", "synthetic")

    def test_headers(self) -> None:
        identity = {"key": "sk-local", "tenant": "gwload-tenant-01",
                    "org": "gwload-org-01-a", "user": "gwload-u-01-a-1",
                    "device_seed": "gwload-fp-x"}
        headers = lib.build_headers(identity, "req-1", "sess-1", "messages")
        self.assertEqual(headers["X-Gw-Client-Request-Id"], "req-1")
        self.assertEqual(headers["X-Gw-Session-Id"], "sess-1")
        self.assertEqual(headers["X-Device-Seed"], "gwload-fp-x")
        self.assertEqual(headers["anthropic-version"], "2023-06-01")
        self.assertTrue(headers["Authorization"].startswith("Bearer "))


class SummaryTests(unittest.TestCase):
    def test_classify(self) -> None:
        self.assertEqual(lib.classify_response(200), "ok")
        self.assertEqual(lib.classify_response(401), "auth_error")
        self.assertEqual(lib.classify_response(403), "auth_error")
        self.assertEqual(lib.classify_response(429), "rate_limited_upstream")
        self.assertEqual(lib.classify_response(402), "quota_exhausted")
        self.assertEqual(lib.classify_response(503, "No available provider"), "upstream_blocked")
        self.assertEqual(lib.classify_response(503, "ingress_capacity_exceeded"), "ingress_capacity")
        self.assertEqual(lib.classify_response(500), "gateway_5xx")
        self.assertEqual(lib.classify_response(400), "invalid_request")

    def test_summary_and_exit_codes(self) -> None:
        base = {
            "ok": True, "error_class": "ok", "latency_ms": 12.0,
            "model_requested": lib.MODEL_ALIASES["mini"], "endpoint": "chat",
            "shape": "plain", "tenant": "gwload-tenant-01", "tier": "short",
            "scenario": "healthy", "server_request_id": "srv-1",
            "credential_id": "1",
        }
        records = [dict(base), dict(base, latency_ms=20.0)]
        summary = lib.summarize_records(records, {"scenario": "healthy"})
        self.assertEqual(summary["total"], 2)
        self.assertEqual(summary["ok"], 2)
        self.assertEqual(summary["fail"], 0)
        self.assertEqual(lib.summary_exit_code(summary, []), 0)
        self.assertEqual(summary["by_model"][lib.MODEL_ALIASES["mini"]]["ok"], 2)

        auth = dict(base, ok=False, error_class="auth_error")
        auth_summary = lib.summarize_records([auth])
        self.assertEqual(lib.summary_exit_code(auth_summary, []), 2)

        injected = dict(base, ok=False, error_class="gateway_5xx")
        inj_summary = lib.summarize_records([injected])
        self.assertEqual(lib.summary_exit_code(inj_summary, ["gateway_5xx"]), 0)
        self.assertEqual(lib.summary_exit_code(inj_summary, []), 1)

    def test_modes(self) -> None:
        smoke = lib.load_phase_plan("smoke")
        self.assertEqual(len(smoke), 3)
        self.assertEqual(sum(s["duration_seconds"] for s in smoke), 120)
        full = lib.load_phase_plan("full")
        self.assertIn("L1", {s["phase"] for s in full})
        self.assertIn("L7", {s["phase"] for s in full})
        self.assertEqual(lib.load_phase_plan("ci")[0]["scenario"], "healthy")


class SeedTests(unittest.TestCase):
    def test_plan_counts_and_sql(self) -> None:
        result = seed_campaign.plan(IDENTITY_MATRIX)
        self.assertEqual((result["tenants"], result["organizations"], result["users"]), (3, 6, 30))
        self.assertEqual(result["api_keys"], 60)
        self.assertEqual(result["model_offers"], 72)
        matrix = seed_campaign.load_identity_matrix(IDENTITY_MATRIX)
        sql = seed_campaign.identity_sql(matrix)
        self.assertIn("INSERT INTO tenants", sql)
        self.assertIn("INSERT INTO organizations", sql)
        self.assertIn("INSERT INTO users", sql)
        self.assertIn("INSERT INTO tenant_credit_wallets", sql)
        self.assertIn("INSERT INTO org_credit_wallets", sql)
        self.assertIn("INSERT INTO user_credit_wallets", sql)
        self.assertIn("gwload-tenant-01", sql)
        self.assertNotIn("sk-", sql)
        self.assertEqual(sql.count("ON CONFLICT"), 60 + 9 + 9)


class CliOfflineTests(unittest.TestCase):
    def run_cli(self, *args: str, env_extra: dict[str, str] | None = None) -> subprocess.CompletedProcess:
        env = os.environ.copy()
        env.pop(lib.APPROVAL_ENV, None)
        if env_extra:
            env.update(env_extra)
        return subprocess.run(
            [sys.executable, *args],
            text=True, stdout=subprocess.PIPE, stderr=subprocess.PIPE, env=env, timeout=60,
        )

    def test_mock_pool_plan_offline(self) -> None:
        proc = self.run_cli(str(RUNNER_DIR / "mock_pool.py"), "plan")
        self.assertEqual(proc.returncode, 0, proc.stderr)
        data = json.loads(proc.stdout)
        self.assertEqual(len(data["instances"]), 12)
        self.assertEqual(data["ports"], list(range(19080, 19092)))
        self.assertTrue(data["plan_only"])

    def test_mock_pool_up_requires_approval(self) -> None:
        proc = self.run_cli(str(RUNNER_DIR / "mock_pool.py"), "up")
        self.assertEqual(proc.returncode, 3)
        self.assertIn("APPROVAL_REQUIRED", proc.stderr)

    def test_load_runner_plan_only_no_aiohttp(self) -> None:
        proc = self.run_cli(str(RUNNER_DIR / "load_runner.py"), "--plan-only", "--clients", "5")
        self.assertEqual(proc.returncode, 0, proc.stderr)
        data = json.loads(proc.stdout)
        self.assertTrue(data["plan_only"])
        self.assertEqual(data["clients"], 5)
        self.assertEqual(data["gateway_url"], lib.GATEWAY_URL)

    def test_campaign_ctl_preflight_and_plan(self) -> None:
        proc = self.run_cli(str(RUNNER_DIR / "campaign_ctl.py"), "preflight")
        self.assertEqual(proc.returncode, 0, proc.stderr)
        data = json.loads(proc.stdout)
        self.assertEqual(data["status"], "PASS")
        plan_proc = self.run_cli(str(RUNNER_DIR / "campaign_ctl.py"), "plan", "--mode", "smoke")
        self.assertEqual(plan_proc.returncode, 0, plan_proc.stderr)
        plan_data = json.loads(plan_proc.stdout)
        self.assertEqual(plan_data["estimated_total_seconds"], 120)
        self.assertEqual(len(plan_data["steps"]), 3)

    def test_campaign_ctl_approval_gate(self) -> None:
        proc = self.run_cli(str(RUNNER_DIR / "campaign_ctl.py"), "env-up", "--env-file", "/nonexistent")
        self.assertEqual(proc.returncode, 10)
        self.assertIn("APPROVAL_REQUIRED", proc.stderr)
        proc2 = self.run_cli(str(RUNNER_DIR / "campaign_ctl.py"), "seed", "--env-file", "/nonexistent")
        self.assertEqual(proc2.returncode, 10)


if __name__ == "__main__":
    unittest.main(verbosity=2)
