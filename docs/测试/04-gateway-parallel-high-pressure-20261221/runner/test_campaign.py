#!/usr/bin/env python3
"""Offline unit tests for the campaign harness (no network, no services)."""
from __future__ import annotations

import argparse
import contextlib
import copy
import hashlib
import io
import json
import os
import stat
import subprocess
import sys
import tempfile
import time
import unittest
import urllib.parse
from pathlib import Path
from unittest import mock

RUNNER_DIR = Path(__file__).resolve().parent
sys.path.insert(0, str(RUNNER_DIR))

import campaign_ctl  # noqa: E402
import campaign_lib as lib  # noqa: E402
import mock_pool  # noqa: E402
import reconcile  # noqa: E402
import seed_campaign  # noqa: E402

MODEL_REGISTRY = RUNNER_DIR.parent / "02-test-data" / "seeds" / "model-registry.json"
IDENTITY_MATRIX = RUNNER_DIR.parent / "02-test-data" / "seeds" / "identity-matrix.json"


def make_stateful_mock(calls: list[tuple[str, ...]] | None = None,
                       total: int = 10, success: int = 8):
    """Fake mock_pool that tracks role profiles and reports all 12 ports."""
    modes = {port: "healthy" for port in lib.MOCK_PORTS}
    quota_ports: set[int] = set()

    def fake_mock(*args: str):
        if calls is not None:
            calls.append(args)
        if args and args[0] == "reset":
            for port in modes:
                modes[port] = "healthy"
            quota_ports.clear()
            return {"status": "ok"}
        if args and args[0] == "profile":
            role = args[args.index("--role") + 1] if "--role" in args else ""
            raw = args[args.index("--profile-json") + 1] if "--profile-json" in args else "{}"
            try:
                parsed = json.loads(raw)
                mode = parsed.get("mode", "healthy")
                quota_total = int(parsed.get("token_quota_total") or 0)
            except (json.JSONDecodeError, AttributeError, TypeError, ValueError):
                mode = "healthy"
                quota_total = 0
            ports = (list(lib.MOCK_PORTS) if role in ("all", "")
                     else campaign_ctl.MOCK_ROLE_PORTS.get(role, []))
            for port in ports:
                modes[port] = mode
                if quota_total > 0:
                    quota_ports.add(port)
                else:
                    quota_ports.discard(port)
            return {"status": "ok"}
        if args and args[0] == "snapshot":
            ports = {}
            for port in lib.MOCK_PORTS:
                error = 2 if (
                    modes[port] in campaign_ctl.INJECTION_ERROR_MODES or port in quota_ports
                ) else 0
                ports[str(port)] = {
                    "metrics": {"counters": {
                        "requests_total": total,
                        "requests_success": max(total - error, 0),
                        "requests_error": error,
                    }},
                    "profile": {"mode": modes[port]},
                }
            return {"ports": ports}
        if args and args[0] == "status":
            return {"up_count": len(lib.MOCK_PORTS)}
        return {}

    return fake_mock, modes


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


class ClientTimeoutTests(unittest.TestCase):
    def test_client_timeout_aligns_with_product_budget(self) -> None:
        self.assertEqual(lib.client_timeout_seconds("healthy"), 30)
        self.assertEqual(lib.client_timeout_seconds("quota_exhausted"), 30)
        self.assertEqual(lib.client_timeout_seconds("single_provider_slow"), 30)
        self.assertEqual(lib.client_timeout_seconds("rate_429"), 150)
        self.assertEqual(lib.client_timeout_seconds("all_bad"), 150)
        self.assertEqual(lib.client_timeout_seconds("soak_mixed"), 150)


class SummaryTests(unittest.TestCase):
    def test_classify(self) -> None:
        self.assertEqual(lib.classify_response(200), "ok")
        self.assertEqual(lib.classify_response(401), "auth_error")
        self.assertEqual(lib.classify_response(403), "auth_error")
        self.assertEqual(lib.classify_response(429), "rate_limited_upstream")
        self.assertEqual(lib.classify_response(402), "quota_exhausted")
        self.assertEqual(lib.classify_response(503, "No available provider"), "upstream_blocked")
        self.assertEqual(lib.classify_response(503, "ingress_capacity_exceeded"), "ingress_capacity")
        self.assertEqual(
            lib.classify_response(
                503,
                '{"error":{"code":"provider_circuit_open","kind":"circuit_open",'
                '"message":"All 1 candidate(s) for model x are temporarily circuit-open"}}',
            ),
            "upstream_blocked",
        )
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
        self.assertEqual(sum(s["duration_seconds"] for s in smoke), 180)
        full = lib.load_phase_plan("full")
        self.assertIn("L1", {s["phase"] for s in full})
        self.assertIn("L7", {s["phase"] for s in full})
        self.assertEqual(lib.load_phase_plan("ci")[0]["scenario"], "healthy")

    def test_full_plan_fault_injection_and_soak_rotation(self) -> None:
        smoke = lib.load_phase_plan("smoke")
        for step in smoke:
            self.assertIsInstance(step["inject"], list)
            self.assertTrue(step["inject"], step["scenario"])
        self.assertEqual(smoke[1]["inject"][0]["profile"]["mode"], "server_error")
        full = lib.load_phase_plan("full")
        l5 = [s for s in full if s["phase"] == "L5"]
        self.assertEqual(len(l5), 7)
        for step in l5:
            self.assertTrue(step["inject"], step["scenario"])
        by_scenario = {s["scenario"]: s for s in l5}
        roles = {item["role"] for s in l5 for item in s["inject"]}
        self.assertIn("all", roles)
        self.assertIn("reset_all", roles)
        self.assertEqual(by_scenario["all_bad"]["inject"][0]["profile"]["mode"], "connection_refused")
        self.assertIn("gateway_5xx", by_scenario["single_provider_500"]["allow_error_classes"])
        l6 = [s for s in full if s["phase"] == "L6"]
        self.assertEqual(len(l6), 1)
        rotation = l6[0]["rotation"]
        self.assertIsInstance(rotation, list)
        self.assertEqual(sum(slot["duration_seconds"] for slot in rotation), 1800)
        self.assertEqual(l6[0]["duration_seconds"] % 1800, 0)
        self.assertTrue(any("rate_limited_upstream" in slot["allow_error_classes"] for slot in rotation))
        self.assertIn("stream_truncated", l6[0]["allow_error_classes"])
        l7 = [s for s in full if s["phase"] == "L7"]
        self.assertEqual(len(l7), 1)
        self.assertEqual(l7[0]["clients"], 0)
        self.assertTrue(l7[0]["reconcile"])
        self.assertTrue(l7[0]["inject"])


class SeedTests(unittest.TestCase):
    def test_existing_provider_and_credential_must_match_campaign(self) -> None:
        port = lib.MOCK_PORTS[0]
        expected = {
            "id": 1,
            "code": "gwload-mock-00",
            "base_url": f"http://gw-loadtest-egress-proxy:{port}",
            "protocol": "openai-completions",
        }
        seed_campaign.validate_existing_provider(expected, port)
        with self.assertRaises(lib.CampaignGuardError):
            seed_campaign.validate_existing_provider({**expected, "base_url": "http://untrusted:9000"}, port)
        credential = {
            "id": 2,
            "provider_id": 1,
            "status": "active",
            "concurrency_limit": seed_campaign.CAMPAIGN_CREDENTIAL_CONCURRENCY,
            "fp_slot_limit": seed_campaign.CAMPAIGN_CREDENTIAL_FP_SLOTS,
        }
        seed_campaign.validate_existing_credential(credential, 1, port)
        with self.assertRaises(lib.CampaignGuardError):
            seed_campaign.validate_existing_credential({**credential, "status": "disabled"}, 1, port)

    def test_existing_credential_runtime_state_is_reset_before_validation(self) -> None:
        port = lib.MOCK_PORTS[1]
        stale = {
            "id": 99564,
            "provider_id": 1,
            "status": "active",
            "availability_state": "unreachable",
            "lifecycle_status": "active",
            "quota_state": "periodic_exhausted",
            "manual_disabled": False,
            "concurrency_limit": seed_campaign.CAMPAIGN_CREDENTIAL_CONCURRENCY,
            "fp_slot_limit": seed_campaign.CAMPAIGN_CREDENTIAL_FP_SLOTS,
        }
        issues = seed_campaign.credential_state_reset_issues(stale)
        self.assertEqual(issues, {
            "availability_state": "unreachable", "quota_state": "periodic_exhausted"})
        calls: list[tuple[str, str, dict | None]] = []

        def fake_http(method: str, url: str, token: str, body: dict | None = None):
            calls.append((method, url, body))
            if url.endswith("/reset-state"):
                return 200, {"message": "credential state reset",
                             "details": {"db_committed": True}}
            return 200, []

        info = seed_campaign.reset_campaign_credential_state("http://gw", "tok", stale, port,
                                                              http=fake_http)
        self.assertIsNotNone(info)
        self.assertEqual(len(calls), 1)
        self.assertEqual(calls[0][0], "POST")
        self.assertTrue(calls[0][1].endswith("/api/routing/credentials/99564/reset-state"))
        self.assertIn("periodic_exhausted", calls[0][2]["reason"])

        ready = dict(stale, availability_state="ready", quota_state="ok")
        self.assertIsNone(seed_campaign.reset_campaign_credential_state(
            "http://gw", "tok", ready, port, http=fake_http))
        self.assertEqual(len(calls), 1)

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
        # 2026-12-25: 钱包 seed 冲突更新必须重置全部余额桶。
        # 只重置 balance_credits 会留下上一轮的 granted/purchased 桶，
        # 产品首次扣费按桶重算 balance_credits 时把 seeded 1e9 覆盖掉
        # ⇒ wallet_delta_reconciles 假红（定向复测实测 3 个租户全 mismatch）。
        self.assertIn("ON CONFLICT (tenant_id) DO UPDATE SET balance_credits = EXCLUDED.balance_credits, "
                      "granted_balance = EXCLUDED.granted_balance, "
                      "purchased_balance = EXCLUDED.purchased_balance, "
                      "locked_credits = EXCLUDED.locked_credits;", sql)
        self.assertIn("ON CONFLICT (org_id) DO UPDATE SET balance_credits = EXCLUDED.balance_credits, "
                      "locked_credits = EXCLUDED.locked_credits;", sql)
        self.assertIn("ON CONFLICT (user_id) DO UPDATE SET balance_credits = EXCLUDED.balance_credits, "
                      "locked_credits = EXCLUDED.locked_credits;", sql)

    def test_admin_seed_uses_credential_model_route_and_recovers_keys(self) -> None:
        calls: list[tuple[str, str, dict | None]] = []
        key_rows: dict[int, dict] = {}
        next_key_id = [100]

        def fake_http(method: str, url: str, token: str, body: dict | None = None):
            calls.append((method, url, body))
            parsed = urllib.parse.urlparse(url)
            if method == "GET" and url.endswith("/api/providers"):
                return 200, []
            if method == "POST" and url.endswith("/api/providers"):
                return 200, {"id": int(body["code"].split("-")[-1]) + 1}
            if method == "GET" and url.endswith("/credentials"):
                return 200, []
            if method == "POST" and url.endswith("/credentials"):
                return 200, {"id": int(body["label"].split("-")[-1]) - 19079}
            if method == "GET" and "/credentials/" in url and parsed.path.endswith("/models"):
                # Simulate an auto-discovery polluted credential: one generic
                # production model was enrolled alongside the campaign catalog.
                return 200, [{"raw_model_name": "gpt-4o", "available": True}]
            if method == "DELETE" and "/credentials/" in url and parsed.path.endswith("/models"):
                return 200, {"message": "ok", "deleted": 1, "include_protected": True}
            if method == "POST" and "/credentials/" in url and url.endswith("/models"):
                return 201, {"id": 1}
            if method == "POST" and url.endswith("/api/keys"):
                key_id = next_key_id[0]
                next_key_id[0] += 1
                key_rows[key_id] = {
                    "id": key_id,
                    "tenant_id": body["tenant_id"],
                    "owner_user": body["owner_user"],
                    "key_alias": body["key_alias"],
                    "status": "active",
                    "enabled": True,
                    "rate_limit_rpm": None,
                    "rate_limit_concurrent": None,
                    "rate_limit_tpm": None,
                }
                return 409, {"error": "exists"}
            if method == "GET" and parsed.path == "/api/keys":
                query = urllib.parse.parse_qs(parsed.query)
                tenant = query["tenant"][0]
                owner = query.get("owner", [""])[0]
                rows = [
                    row for row in key_rows.values()
                    if row["tenant_id"] == tenant and (not owner or row["owner_user"] == owner)
                ]
                return 200, rows
            if method == "GET" and "/api/keys/detail/" in parsed.path:
                key_id = int(parsed.path.rsplit("/", 1)[-1])
                return 200, key_rows.get(key_id, {})
            if method == "PATCH" and parsed.path.endswith("/limits"):
                key_id = int(parsed.path.split("/")[-2])
                key_rows[key_id].update(body or {})
                return 200, {"status": "ok", "id": key_id}
            if method == "GET" and parsed.path.endswith("/reveal"):
                key_id = int(parsed.path.split("/")[-2])
                return 200, {"key_id": key_id, "api_key": f"sk-recovered-{key_id}"}
            raise AssertionError(f"unexpected http call {method} {url}")

        with tempfile.TemporaryDirectory(prefix="gwload-seed-test-") as tmp:
            keys_out = Path(tmp) / "api_keys.json"
            result = seed_campaign.admin_seed(
                lib.GATEWAY_URL, "test-token", IDENTITY_MATRIX, keys_out, False, http=fake_http
            )
            self.assertEqual(result["providers"], 12)
            self.assertEqual(result["credentials"], 12)
            self.assertEqual(result["model_offers"], 72)
            self.assertEqual(result["credential_models_cleared"], 12)
            self.assertEqual(result["extra_models_removed"], 12)
            self.assertEqual(result["api_keys"], 60)
            self.assertEqual(result["keys_recovered"], 60)
            self.assertEqual(stat.S_IMODE(keys_out.stat().st_mode), 0o600)
            stored = json.loads(keys_out.read_text(encoding="utf-8"))
            self.assertEqual(len(stored), 60)
            self.assertTrue(all(int(item.get("api_key_id", 0)) >= 100 for item in stored))
        clear_calls = [c for c in calls if c[0] == "DELETE" and "/models?" in c[1]]
        self.assertEqual(len(clear_calls), 12)
        self.assertTrue(all("include_protected=1" in c[1] for c in clear_calls))
        model_calls = [c for c in calls if c[0] == "POST" and c[1].endswith("/models")]
        self.assertEqual(len(model_calls), 72)
        key_posts = [c for c in calls if c[0] == "POST" and c[1].endswith("/api/keys")]
        self.assertEqual(len(key_posts), 60)
        self.assertTrue(all(c[2]["rate_limit_rpm"] == seed_campaign.CAMPAIGN_KEY_RPM for c in key_posts))
        for method, url, body in model_calls:
            self.assertRegex(url, r"/api/providers/\d+/credentials/\d+/models$")
            self.assertNotIn("/models/", url)
            self.assertEqual(set(body), {"raw_model_name", "outbound_model_name", "available"})
            self.assertTrue(body["available"])
        self.assertEqual(len([c for c in calls if c[0] == "PATCH" and c[1].endswith("/limits")]), 60)


class MockControlTests(unittest.TestCase):
    def test_apply_step_mock_profile_resets_then_injects(self) -> None:
        calls: list[tuple[str, ...]] = []

        def fake_mock(*args: str):
            calls.append(args)
            return {}

        step = {
            "scenario": "single_provider_500",
            "inject": [{"role": "flaky", "profile": {"mode": "server_error"}}],
        }
        with mock.patch.object(campaign_ctl, "mock_pool", side_effect=fake_mock):
            reset_done = campaign_ctl.apply_step_mock_profile(step)
        self.assertTrue(reset_done)
        self.assertEqual(calls[0], ("reset",))
        self.assertEqual(calls[1][0], "profile")
        self.assertEqual(calls[1][calls[1].index("--role") + 1], "all")
        self.assertEqual(calls[2][calls[2].index("--role") + 1], "flaky")
        self.assertIn("server_error", calls[2][-1])

    def test_apply_step_mock_profile_reset_only(self) -> None:
        calls: list[tuple[str, ...]] = []
        with mock.patch.object(campaign_ctl, "mock_pool",
                               side_effect=lambda *args: calls.append(args) or {}):
            campaign_ctl.apply_step_mock_profile(
                {"scenario": "recovery", "inject": [{"role": "reset_all", "profile": {}}]}
            )
        self.assertEqual([c[0] for c in calls], ["reset", "profile"])
        self.assertEqual(calls[1][calls[1].index("--role") + 1], "all")

    def test_rotation_slot_keeps_counters_and_switches_profile(self) -> None:
        calls: list[tuple[str, ...]] = []
        slot = {"slot": "rate_429", "inject": [{"role": "rate", "profile": {"mode": "rate_limited"}}]}
        with mock.patch.object(campaign_ctl, "mock_pool",
                               side_effect=lambda *args: calls.append(args) or {}):
            campaign_ctl._apply_rotation_slot(slot)
        self.assertNotIn("reset", [c[0] for c in calls])
        self.assertEqual(calls[0][calls[0].index("--role") + 1], "all")
        self.assertEqual(calls[1][calls[1].index("--role") + 1], "rate")
        self.assertIn("rate_limited", calls[1][-1])

    def test_rotation_runner_applies_slots_and_stops(self) -> None:
        seen: list[str] = []
        slots = [
            {"slot": "a", "duration_seconds": 0.01, "inject": []},
            {"slot": "b", "duration_seconds": 0.01, "inject": []},
        ]
        runner = campaign_ctl.RotationRunner(slots, applier=lambda slot: seen.append(slot["slot"]))
        runner.start()
        time.sleep(0.15)
        self.assertIsNone(runner.stop())
        self.assertGreaterEqual(runner.slot_changes, 2)
        self.assertGreaterEqual(runner.cycles, 1)
        self.assertIn("b", seen)

    def test_mock_totals_from_snapshot(self) -> None:
        snapshot = {
            "ports": {
                "19080": {"metrics": {"counters": {"requests_total": 3, "requests_success": 2,
                                                    "requests_error": 1}}},
                "19081": {"metrics": {"counters": {"requests_total": 4, "requests_success": 4,
                                                    "requests_error": 0}}},
                "19082": {"metrics": {"error": "rc"}},
            }
        }
        totals = campaign_ctl.mock_totals_from_snapshot(snapshot)
        self.assertEqual(totals, {"requests_total": 7, "requests_success": 6, "requests_error": 1})


class LivePreflightTests(unittest.TestCase):
    @staticmethod
    def _ok_runner(host: str, command: str):
        if host == lib.HOST_GATEWAY and "image inspect" in command:
            return 0, "sha256:abc", ""
        if host == lib.HOST_GATEWAY and "compose version" in command:
            return 0, "2.29.0", ""
        if host in (lib.HOST_MOCK, lib.HOST_CLIENT) and "python3" in command:
            return 0, "Python 3.12.0", ""
        if host == lib.HOST_CLIENT and "curl" in command:
            return 0, "curl 8.7.1", ""
        return 1, "", f"unexpected: {host} {command}"

    def test_collect_live_checks(self) -> None:
        checks = campaign_ctl.collect_live_checks(self._ok_runner)
        self.assertEqual(
            [c["id"] for c in checks],
            ["LIVE-211-IMAGE", "LIVE-211-COMPOSE", "LIVE-30-PYTHON", "LIVE-32-PYTHON", "LIVE-32-CURL"],
        )
        self.assertTrue(all(c["ok"] for c in checks), checks)

    def test_preflight_live_with_fake_runner(self) -> None:
        rc, result = campaign_ctl.preflight(write_evidence=False, live=True,
                                            live_runner=self._ok_runner)
        self.assertEqual(rc, 0, result)
        self.assertTrue(result["live"])
        ids = {c["id"] for c in result["checks"]}
        self.assertIn("LIVE-211-IMAGE", ids)
        self.assertIn("NO-SERVICE-TOUCHED", ids)
        self.assertIn("read-only", next(c["detail"] for c in result["checks"]
                                        if c["id"] == "NO-SERVICE-TOUCHED"))

    def test_collect_live_checks_reports_missing_image(self) -> None:
        def runner(host: str, command: str):
            if host == lib.HOST_GATEWAY and "image inspect" in command:
                return 1, "", "No such image"
            return self._ok_runner(host, command)

        checks = {c["id"]: c for c in campaign_ctl.collect_live_checks(runner)}
        self.assertFalse(checks["LIVE-211-IMAGE"]["ok"])

    def test_env_up_precheck_image_requirement(self) -> None:
        def runner(host: str, command: str):
            if "compose version" in command:
                return 0, "2.29.0", ""
            if "image inspect" in command:
                return 1, "", "No such image"
            if "python3" in command:
                return 0, "Python 3.12.0", ""
            if "curl" in command:
                return 0, "curl 8.7.1", ""
            return 1, "", "unexpected"

        ok, detail = campaign_ctl.env_up_precheck(False, runner)
        self.assertFalse(ok)
        self.assertIn("GWLOAD_SYNC_SOURCE=1", detail)
        ok_sync, _ = campaign_ctl.env_up_precheck(True, runner)
        self.assertTrue(ok_sync)

        def runner_no_python(host: str, command: str):
            if host == lib.HOST_MOCK and "python3" in command:
                return 1, "", "not found"
            if host == lib.HOST_GATEWAY and "compose version" in command:
                return 0, "2.29.0", ""
            if host == lib.HOST_CLIENT and "curl" in command:
                return 0, "curl 8.7.1", ""
            if "python3" in command:
                return 0, "Python 3.12.0", ""
            return 0, "", ""

        ok2, detail2 = campaign_ctl.env_up_precheck(True, runner_no_python)
        self.assertFalse(ok2)
        self.assertIn("mock host 30", detail2)


class RunWiringTests(unittest.TestCase):
    def test_action_run_full_wires_injection_rotation_and_reconciliation(self) -> None:
        with tempfile.TemporaryDirectory(prefix="gwload-run-test-") as tmp:
            reports = Path(tmp) / "reports"
            rounds = reports / "rounds"
            calls: list[tuple[str, ...]] = []

            fake_mock, _modes = make_stateful_mock(calls)
            ssh_commands: list[str] = []

            def fake_ssh(host: str, command: str, input_text: str | None = None, timeout: int = 60):
                ssh_commands.append(command)
                scenario = command.split("--scenario ")[1].split()[0]
                return 0, json.dumps({
                    "total": 10, "ok": 10, "fail": 0, "exit_code": 0, "scenario": scenario,
                }), ""

            def fake_reconcile(context: dict, write: bool = True):
                result = {
                    "status": "PASS",
                    "assertions": [],
                    "window": {
                        "since_utc": context["started_at_utc"],
                        "until_utc": context["until_utc"],
                    },
                }
                if write:
                    campaign_ctl.write_json(campaign_ctl.REPORTS_DIR / "reconciliation.json", result)
                return result

            args = argparse.Namespace(mode="full")
            patches = [
                mock.patch.object(campaign_ctl, "REPORTS_DIR", reports),
                mock.patch.object(campaign_ctl, "ROUNDS_DIR", rounds),
                mock.patch.object(campaign_ctl, "read_keys_from_client", return_value="[]"),
                mock.patch.object(campaign_ctl, "copy_runner_to_client", return_value=None),
                mock.patch.object(campaign_ctl, "mock_pool", side_effect=fake_mock),
                mock.patch.object(campaign_ctl, "ssh_run", side_effect=fake_ssh),
                mock.patch.object(campaign_ctl, "collect_wallet_snapshot",
                                  return_value={"tenants": {}, "orgs": {}, "users": {}}),
                mock.patch.object(campaign_ctl, "collect_convergence_snapshot",
                                  return_value={"outbox_pending": 0,
                                                "missing_request_log": 0,
                                                "db_total": 1000000}),
                mock.patch.object(campaign_ctl, "run_reconciliation", side_effect=fake_reconcile),
                mock.patch.object(campaign_ctl, "wait_reconcile_window", return_value=None),
                mock.patch.dict(os.environ, {
                    lib.APPROVAL_ENV: "1",
                    campaign_ctl.RESOURCE_SAMPLING_ENV: "0",
                }),
            ]
            with patches[0], patches[1], patches[2], patches[3], patches[4], \
                    patches[5], patches[6], patches[7], patches[8], patches[9], \
                    patches[10], contextlib.redirect_stdout(io.StringIO()):
                rc = campaign_ctl.action_run(args)
            self.assertEqual(rc, 0)
            summary = json.loads((reports / "run-summary.json").read_text(encoding="utf-8"))
            self.assertEqual(summary["status"], "PASS")
            self.assertEqual(len(summary["steps"]), 16)
            self.assertEqual(summary["steps"][-1]["scenario"], "converge")
            self.assertEqual(summary["steps"][-1]["status"], "PASS")
            self.assertTrue((reports / "reconciliation-input.json").exists())
            self.assertTrue((reports / "reconciliation.json").exists())
            l6 = [s for s in summary["steps"] if s["phase"] == "L6"][0]
            self.assertGreaterEqual(l6["rotation_slots"], 1)
            profile_calls = [c for c in calls if c and c[0] == "profile"]
            self.assertTrue(any("server_error" in c[-1] for c in profile_calls))
            self.assertTrue(any("connection_refused" in c[-1] for c in profile_calls))
            self.assertGreaterEqual(len([c for c in calls if c and c[0] == "reset"]), 16)
            self.assertGreaterEqual(summary["mock_totals"]["requests_total"], 100)
            seeds = [step["run_seed"] for step in summary["steps"]]
            self.assertEqual(len(seeds), len(set(seeds)))
            # 2026-12-25 客户端超时口径：rate_429 / all_bad / soak_mixed 对齐产品
            # 120s 失败预算 + 预派发/尾部实测最坏 ~11s -> 150s；其余场景保持 30s。
            by_scenario = {s["scenario"]: s for s in summary["steps"]}
            self.assertEqual(by_scenario["rate_429"].get("client_timeout_seconds"), 150)
            self.assertEqual(by_scenario["all_bad"].get("client_timeout_seconds"), 150)
            self.assertEqual(by_scenario["soak_mixed"].get("client_timeout_seconds"), 150)
            self.assertEqual(by_scenario["healthy"].get("client_timeout_seconds"), 30)
            rate_cmds = [c for c in ssh_commands if "--scenario rate_429 " in c]
            self.assertTrue(rate_cmds)
            self.assertIn("--timeout-seconds 150", rate_cmds[0])
            healthy_cmds = [c for c in ssh_commands if "--scenario healthy " in c]
            self.assertTrue(healthy_cmds)
            self.assertIn("--timeout-seconds 30", healthy_cmds[0])

    def test_action_run_writes_reconciliation_input_after_early_failure(self) -> None:
        with tempfile.TemporaryDirectory(prefix="gwload-run-earlyfail-") as tmp:
            reports = Path(tmp) / "reports"
            rounds = reports / "rounds"
            fake_mock, _modes = make_stateful_mock()
            reconcile_calls: list[dict] = []
            steps = [
                {
                    "phase": "L1", "scenario": "healthy", "clients": 1,
                    "duration_seconds": 1, "tiers": ["short"],
                    "allow_error_classes": [], "rotation": None, "reconcile": False,
                },
                {
                    "phase": "L7", "scenario": "converge", "clients": 0,
                    "duration_seconds": 0, "tiers": [],
                    "allow_error_classes": [], "rotation": None, "reconcile": True,
                },
            ]

            def fake_ssh(host: str, command: str, input_text: str | None = None, timeout: int = 60):
                return 2, json.dumps({
                    "total": 5, "ok": 0, "fail": 5, "exit_code": 2,
                    "scenario": "healthy", "error_classes": {"guard_violation": 5},
                }), ""

            def fake_reconcile(context: dict, write: bool = True):
                reconcile_calls.append(context)
                result = {
                    "status": "PASS",
                    "assertions": [],
                    "window": {
                        "since_utc": context["started_at_utc"],
                        "until_utc": context["until_utc"],
                    },
                }
                if write:
                    campaign_ctl.write_json(campaign_ctl.REPORTS_DIR / "reconciliation.json", result)
                return result

            patches = [
                mock.patch.object(campaign_ctl, "REPORTS_DIR", reports),
                mock.patch.object(campaign_ctl, "ROUNDS_DIR", rounds),
                mock.patch.object(campaign_ctl, "read_keys_from_client", return_value="[]"),
                mock.patch.object(campaign_ctl, "copy_runner_to_client", return_value=None),
                mock.patch.object(campaign_ctl, "mock_pool", side_effect=fake_mock),
                mock.patch.object(campaign_ctl, "ssh_run", side_effect=fake_ssh),
                mock.patch.object(campaign_ctl, "collect_wallet_snapshot",
                                  return_value={"tenants": {}, "orgs": {}, "users": {}}),
                mock.patch.object(campaign_ctl, "collect_convergence_snapshot",
                                  return_value={"outbox_pending": 0,
                                                "missing_request_log": 0,
                                                "db_total": 1000000}),
                mock.patch.object(campaign_ctl, "run_reconciliation", side_effect=fake_reconcile),
                mock.patch.object(campaign_ctl, "wait_reconcile_window", return_value=None),
                mock.patch.object(lib, "load_phase_plan", return_value=steps),
                mock.patch.dict(os.environ, {
                    lib.APPROVAL_ENV: "1",
                    campaign_ctl.RESOURCE_SAMPLING_ENV: "0",
                }),
            ]
            with contextlib.ExitStack() as stack:
                for patcher in patches:
                    stack.enter_context(patcher)
                with contextlib.redirect_stdout(io.StringIO()):
                    rc = campaign_ctl.action_run(argparse.Namespace(mode="full"))
            self.assertEqual(rc, 1)
            input_path = reports / "reconciliation-input.json"
            self.assertTrue(input_path.exists())
            context = json.loads(input_path.read_text(encoding="utf-8"))
            self.assertTrue(context.get("partial_run"))
            self.assertEqual(context["wallet_before"], {"tenants": {}, "orgs": {}, "users": {}})
            self.assertEqual(len(reconcile_calls), 1)
            summary = json.loads((reports / "run-summary.json").read_text(encoding="utf-8"))
            self.assertEqual(summary["status"], "FAIL")
            self.assertEqual(summary["reconciliation_status"], "PASS")
            self.assertEqual(len(summary["steps"]), 1)


class ReconcileConvergenceTests(unittest.TestCase):
    """2026-12-25: L7 对账前的收敛等待（outbox 重放 / 请求日志滞后）。"""

    def test_convergence_query_scopes_campaign_and_rejects_bad_ts(self) -> None:
        sql = reconcile.convergence_query("2026-12-21T00:00:00Z", "2026-12-21T01:00:00Z")
        self.assertIn("session_mirror_outbox", sql)
        self.assertIn("status IN ('pending', 'claimed')", sql)
        self.assertIn("tenant_id LIKE 'gwload-tenant-%'", sql)
        self.assertIn("missing_request_log", sql)
        self.assertIn("db_total", sql)
        with self.assertRaises(ValueError):
            reconcile.convergence_query("2026-12-21 00:00:00", "2026-12-21T01:00:00Z")

    def test_wait_for_reconcile_convergence_waits_until_drained(self) -> None:
        snapshots = [
            {"outbox_pending": 12, "missing_request_log": 4526, "db_total": 20940},
            {"outbox_pending": 3, "missing_request_log": 100, "db_total": 25800},
            {"outbox_pending": 0, "missing_request_log": 0, "db_total": 25862},
        ]
        calls: list[tuple[str, str]] = []
        sleeps: list[int] = []

        def runner(since: str, until: str) -> dict:
            calls.append((since, until))
            return snapshots[min(len(calls) - 1, len(snapshots) - 1)]

        result = campaign_ctl.wait_for_reconcile_convergence(
            {"started_at_utc": "2026-12-24T22:55:17Z",
             "runner_totals": {"total": 25862, "ok": 21202, "fail": 4660}},
            timeout_seconds=60,
            poll_seconds=30,
            query_runner=runner,
            sleep=sleeps.append,
        )
        self.assertTrue(result["converged"])
        self.assertEqual(result["polls"], 3)
        self.assertEqual(len(calls), 3)
        self.assertEqual(calls[0][0], "2026-12-24T22:55:17Z")
        self.assertEqual(sleeps, [30, 30])
        self.assertEqual(result["runner_total"], 25862)
        self.assertEqual(result["final"], {
            "outbox_pending": 0, "missing_request_log": 0, "db_total": 25862,
        })
        self.assertEqual(len(result["readings"]), 3)
        self.assertEqual(result["readings"][0]["outbox_pending"], 12)
        self.assertIsNone(result["last_error"])
        self.assertRegex(result["until_utc"], reconcile.TS_RE)

    def test_wait_for_reconcile_convergence_times_out_and_records_readings(self) -> None:
        sleeps: list[int] = []
        result = campaign_ctl.wait_for_reconcile_convergence(
            {"started_at_utc": "2026-12-24T22:55:17Z",
             "runner_totals": {"total": 100, "ok": 90, "fail": 10}},
            timeout_seconds=0,
            poll_seconds=30,
            query_runner=lambda since, until: {
                "outbox_pending": 4, "missing_request_log": 7, "db_total": 80,
            },
            sleep=sleeps.append,
        )
        self.assertFalse(result["converged"])
        self.assertEqual(result["polls"], 1)
        self.assertEqual(sleeps, [])
        self.assertEqual(result["final"], {
            "outbox_pending": 4, "missing_request_log": 7, "db_total": 80,
        })
        self.assertEqual(result["readings"][0]["missing_request_log"], 7)

    def test_wait_for_reconcile_convergence_tolerates_query_errors(self) -> None:
        state = {"n": 0}

        def runner(since: str, until: str) -> dict:
            state["n"] += 1
            if state["n"] == 1:
                raise RuntimeError("ssh blip")
            return {"outbox_pending": 0, "missing_request_log": 0, "db_total": 5}

        result = campaign_ctl.wait_for_reconcile_convergence(
            {"started_at_utc": "2026-12-24T22:55:17Z",
             "runner_totals": {"total": 5, "ok": 5, "fail": 0}},
            timeout_seconds=10,
            poll_seconds=1,
            query_runner=runner,
            sleep=lambda _s: None,
        )
        self.assertTrue(result["converged"])
        self.assertEqual(result["polls"], 2)
        self.assertEqual(result["readings"][0].get("error"), "RuntimeError: ssh blip")
        self.assertIsNone(result["last_error"])

    def test_wait_for_reconcile_convergence_needs_stable_total_when_short(self) -> None:
        # outbox/missing 已清零但落库行数仍低于 runner 计数：需连续稳定读数
        # （CONVERGE_STABLE_READINGS_REQUIRED）才判定收敛，避免把 still-flushing
        # 的中间态当终态。
        result = campaign_ctl.wait_for_reconcile_convergence(
            {"started_at_utc": "2026-12-24T22:55:17Z",
             "runner_totals": {"total": 100, "ok": 90, "fail": 10}},
            timeout_seconds=10,
            poll_seconds=1,
            query_runner=lambda since, until: {
                "outbox_pending": 0, "missing_request_log": 0, "db_total": 90,
            },
            sleep=lambda _s: None,
        )
        self.assertTrue(result["converged"])
        self.assertEqual(result["polls"], 3)


class ReconcileTests(unittest.TestCase):
    @staticmethod
    def _pass_snapshot() -> dict:
        return {
            "window": {"since_utc": "2026-12-21T00:00:00Z", "until_utc": "2026-12-21T01:00:00Z"},
            "errors": {},
            "data": {
                "settings": {
                    "platform": {
                        "billing.three_tier_deduction_enabled": "false",
                        "billing.three_tier_observe_only": "false",
                    },
                    "tenant": {},
                },
                "requests": {
                    "total": 10, "success": 8, "fail": 2, "success_with_session": 8,
                    "client_req_present": 10, "client_req_campaign": 10, "credits_sum": 80,
                },
                "sessions": {"success_missing": 0, "multi_session": 0, "duplicate_turn_rows": 0},
                "ledger_summary": {
                    "duplicate_keys": 0, "consume_rows": 24, "consume_requests": 8,
                    "hot_consume_rows": 20, "parent_consume_rows": 4,
                },
                "ledger_request_alignment": {
                    "billable_success": 8, "tenant_mismatch": 0, "tenant_charge_ok": 8,
                    "org_present": 0, "user_present": 0, "org_mismatch": 0, "user_mismatch": 0,
                },
                "ghost_bills": {"ghost_bills": 0, "ledger_requests": 8},
                "retry_queue": {
                    "pending": 0, "failed": 1, "failed_samples": ["req-1 error=boom"],
                    "completed": 2, "total": 3,
                },
                "wallet_now": {"tenants": {"gwload-tenant-01": "100"}, "orgs": {}, "users": {}},
                "ledger_wallet_deltas": {
                    "tenants_delta": {"gwload-tenant-01": "-80"},
                    "orgs_delta": {}, "users_delta": {},
                },
            },
        }

    def test_plan_lists_assertions_and_queries(self) -> None:
        data = reconcile.plan()
        self.assertEqual(data["assertion_ids"], list(reconcile.ASSERTION_IDS))
        self.assertEqual(len(data["assertion_ids"]), 11)
        self.assertIn("wallet_now", data["queries"])
        self.assertEqual(data["ledger_sources"], ["credit_ledger_hot", "credit_ledger"])

    def test_build_queries_and_timestamp_validation(self) -> None:
        queries = reconcile.build_queries("2026-12-21T00:00:00Z", "2026-12-21T01:00:00Z")
        self.assertEqual(len(queries), len(reconcile.plan()["queries"]))
        self.assertGreaterEqual(len(queries), 9)
        for name, sql in queries.items():
            self.assertIn("gwload-tenant-", sql, name)
            self.assertNotIn("{{", sql, name)
        with self.assertRaises(ValueError):
            reconcile.build_queries("2026-12-21", "2026-12-21T01:00:00Z")
        with self.assertRaises(ValueError):
            reconcile.build_queries("2026-12-21T00:00:00Z", "not-a-time")

    def test_collect_records_query_errors(self) -> None:
        def runner(sql: str):
            raise RuntimeError("db down")

        snapshot = reconcile.collect(runner, "2026-12-21T00:00:00Z", "2026-12-21T01:00:00Z")
        self.assertEqual(len(snapshot["errors"]), len(reconcile.plan()["queries"]))
        self.assertEqual(snapshot["data"], {})

    def test_wallet_delta_sql_keys_match_evaluate(self) -> None:
        sql = reconcile.build_queries(
            "2026-12-21T00:00:00Z", "2026-12-21T01:00:00Z"
        )["ledger_wallet_deltas"]
        for key in ("tenants_delta", "orgs_delta", "users_delta"):
            self.assertIn(f"'{key}'", sql)
        for stale in ("'tenant_delta'", "'org_delta'", "'user_delta'"):
            self.assertNotIn(stale, sql)

    def test_evaluate_pass_fail_unknown(self) -> None:
        wallet_before = {"tenants": {"gwload-tenant-01": "180"}, "orgs": {}, "users": {}}
        mock_totals = {"requests_total": 12, "requests_success": 9}
        runner_totals = {"total": 10, "ok": 8, "fail": 2}
        passed = reconcile.evaluate(self._pass_snapshot(), wallet_before, mock_totals, runner_totals)
        self.assertEqual(passed["status"], "PASS", passed["assertions"])
        self.assertEqual(len(passed["assertions"]), 11)
        self.assertTrue(all(a["status"] == "PASS" for a in passed["assertions"]))

        failed_snapshot = self._pass_snapshot()
        failed_snapshot["data"]["ledger_summary"]["duplicate_keys"] = 2
        failed = reconcile.evaluate(failed_snapshot, wallet_before, mock_totals, runner_totals)
        self.assertEqual(failed["status"], "FAIL")
        by_id = {a["id"]: a for a in failed["assertions"]}
        self.assertEqual(by_id["idempotency_no_duplicate_consume"]["status"], "FAIL")

        unknown_snapshot = self._pass_snapshot()
        del unknown_snapshot["data"]["requests"]
        unknown_snapshot["errors"] = {"requests": "timeout"}
        unknown = reconcile.evaluate(unknown_snapshot, wallet_before, mock_totals, runner_totals)
        self.assertEqual(unknown["status"], "UNKNOWN")
        by_id = {a["id"]: a for a in unknown["assertions"]}
        self.assertEqual(by_id["request_log_presence"]["status"], "UNKNOWN")
        self.assertEqual(by_id["no_ghost_bills"]["status"], "PASS")

        fail_wallet = self._pass_snapshot()
        fail_wallet["data"]["wallet_now"]["tenants"]["gwload-tenant-01"] = "99"
        wallet_fail = reconcile.evaluate(fail_wallet, wallet_before, mock_totals, runner_totals)
        self.assertEqual(wallet_fail["status"], "FAIL")
        by_id = {a["id"]: a for a in wallet_fail["assertions"]}
        self.assertEqual(by_id["wallet_delta_reconciles"]["status"], "FAIL")

    def test_three_tier_assertion_respects_tenant_whitelist(self) -> None:
        wallet_before = {"tenants": {"gwload-tenant-01": "180"}, "orgs": {}, "users": {}}
        mock_totals = {"requests_total": 12, "requests_success": 9}
        runner_totals = {"total": 10, "ok": 8, "fail": 2}

        not_wl = self._pass_snapshot()
        not_wl["data"]["settings"]["platform"].update({
            "billing.three_tier_deduction_enabled": "true",
            "billing.three_tier_tenant_whitelist": '"quota-e2e-20261216"',
        })
        align = not_wl["data"]["ledger_request_alignment"]
        align["tenant_ids"] = ["gwload-tenant-01"]
        result = reconcile.evaluate(not_wl, wallet_before, mock_totals, runner_totals)
        by_id = {a["id"]: a for a in result["assertions"]}
        self.assertEqual(by_id["three_tier_ledger_consistency"]["status"], "PASS")
        self.assertIn("not_whitelisted", by_id["three_tier_ledger_consistency"]["detail"])

        in_wl = self._pass_snapshot()
        in_wl["data"]["settings"]["platform"].update({
            "billing.three_tier_deduction_enabled": "true",
            "billing.three_tier_tenant_whitelist": '"gwload-tenant-01"',
        })
        in_wl["data"]["ledger_request_alignment"]["tenant_ids"] = ["gwload-tenant-01"]
        in_wl["data"]["ledger_request_alignment"]["org_present"] = 8
        in_wl["data"]["ledger_request_alignment"]["user_present"] = 8
        result = reconcile.evaluate(in_wl, wallet_before, mock_totals, runner_totals)
        by_id = {a["id"]: a for a in result["assertions"]}
        self.assertEqual(by_id["three_tier_ledger_consistency"]["status"], "PASS")

        missing_org = self._pass_snapshot()
        missing_org["data"]["settings"]["platform"].update({
            "billing.three_tier_deduction_enabled": "true",
            "billing.three_tier_tenant_whitelist": '"gwload-tenant-01"',
        })
        missing_org["data"]["ledger_request_alignment"]["tenant_ids"] = ["gwload-tenant-01"]
        result = reconcile.evaluate(missing_org, wallet_before, mock_totals, runner_totals)
        by_id = {a["id"]: a for a in result["assertions"]}
        self.assertEqual(by_id["three_tier_ledger_consistency"]["status"], "FAIL")

        partial = self._pass_snapshot()
        partial["data"]["settings"]["platform"].update({
            "billing.three_tier_deduction_enabled": "true",
            "billing.three_tier_tenant_whitelist": '"gwload-tenant-01"',
        })
        partial["data"]["ledger_request_alignment"]["tenant_ids"] = [
            "gwload-tenant-01", "gwload-tenant-02"]
        result = reconcile.evaluate(partial, wallet_before, mock_totals, runner_totals)
        by_id = {a["id"]: a for a in result["assertions"]}
        self.assertEqual(by_id["three_tier_ledger_consistency"]["status"], "UNKNOWN")

    def test_no_ghost_bills_splits_failed_vs_missing_log(self) -> None:
        wallet_before = {"tenants": {"gwload-tenant-01": "180"}, "orgs": {}, "users": {}}
        mock_totals = {"requests_total": 12, "requests_success": 9}
        runner_totals = {"total": 10, "ok": 8, "fail": 2}

        missing_log = self._pass_snapshot()
        missing_log["data"]["ledger_request_alignment"]["billable_success"] = 8
        missing_log["data"]["ghost_bills"] = {
            "ghost_bills": 3, "failed_billed": 0, "missing_request_log": 3,
            "ghost_samples": ["req-a"], "missing_request_log_samples": ["req-a"],
        }
        missing_log["data"]["requests"]["success"] = 8
        result = reconcile.evaluate(missing_log, wallet_before, mock_totals, runner_totals)
        by_id = {a["id"]: a for a in result["assertions"]}
        self.assertEqual(by_id["no_ghost_bills"]["status"], "FAIL")
        self.assertIn("missing_request_log=3", by_id["no_ghost_bills"]["detail"])
        self.assertIn("failed_billed=0", by_id["no_ghost_bills"]["detail"])

        failed_billed = self._pass_snapshot()
        failed_billed["data"]["ghost_bills"] = {
            "ghost_bills": 1, "failed_billed": 1, "missing_request_log": 0,
            "ghost_samples": ["req-b"], "failed_billed_samples": ["req-b"],
        }
        result = reconcile.evaluate(failed_billed, wallet_before, mock_totals, runner_totals)
        by_id = {a["id"]: a for a in result["assertions"]}
        self.assertEqual(by_id["no_ghost_bills"]["status"], "FAIL")
        self.assertIn("failed_billed=1", by_id["no_ghost_bills"]["detail"])

        legacy = self._pass_snapshot()
        legacy["data"]["ghost_bills"] = {"ghost_bills": 2, "ledger_requests": 8}
        result = reconcile.evaluate(legacy, wallet_before, mock_totals, runner_totals)
        by_id = {a["id"]: a for a in result["assertions"]}
        self.assertEqual(by_id["no_ghost_bills"]["status"], "FAIL")
        self.assertIn("failed_billed=2", by_id["no_ghost_bills"]["detail"])

    def test_as_tenant_list_parses_storage_shapes(self) -> None:
        self.assertEqual(reconcile._as_tenant_list('"quota-e2e-20261216"'), ["quota-e2e-20261216"])
        self.assertEqual(reconcile._as_tenant_list('["a", "b"]'), ["a", "b"])
        self.assertEqual(reconcile._as_tenant_list("a, b\nc"), ["a", "b", "c"])
        self.assertEqual(reconcile._as_tenant_list(""), [])
        self.assertEqual(reconcile._as_tenant_list(None), [])


class EvidenceAndResourceTests(unittest.TestCase):
    def test_evaluate_step_evidence_ignores_non_fault_steps(self) -> None:
        healthy = {"phase": "L1", "scenario": "healthy",
                   "inject": [{"role": "reset_all", "profile": {}}]}
        # healthy steps reset_all => treated as recovery evidence
        self.assertIsNotNone(campaign_ctl.evaluate_step_evidence(healthy, {"ports": {}}))
        soak = {"phase": "L6", "scenario": "soak_mixed", "inject": None}
        self.assertIsNone(campaign_ctl.evaluate_step_evidence(soak, {"ports": {}}))

    def test_evaluate_step_evidence_injection_and_recovery(self) -> None:
        snapshot = {"ports": {}}
        for port in lib.MOCK_PORTS:
            snapshot["ports"][str(port)] = {
                "metrics": {"counters": {
                    "requests_total": 5, "requests_error": 0,
                }},
                "profile": {"mode": "healthy"},
            }
        recovery = {"scenario": "recovery", "inject": [{"role": "reset_all", "profile": {}}]}
        ok = campaign_ctl.evaluate_step_evidence(recovery, snapshot)
        self.assertEqual(ok["status"], "PASS")
        missing = copy.deepcopy(snapshot)
        missing["ports"]["19091"]["metrics"]["counters"]["requests_total"] = 0
        self.assertEqual(
            campaign_ctl.evaluate_step_evidence(recovery, missing)["status"], "FAIL")

        fault = {"scenario": "single_provider_500",
                 "inject": [{"role": "flaky", "profile": {"mode": "server_error"}}]}
        fault_snapshot = copy.deepcopy(snapshot)
        for port in (19088, 19089):
            fault_snapshot["ports"][str(port)]["profile"]["mode"] = "server_error"
            fault_snapshot["ports"][str(port)]["metrics"]["counters"]["requests_error"] = 2
        self.assertEqual(
            campaign_ctl.evaluate_step_evidence(fault, fault_snapshot)["status"], "PASS")
        no_error = copy.deepcopy(fault_snapshot)
        no_error["ports"]["19088"]["metrics"]["counters"]["requests_error"] = 0
        self.assertEqual(
            campaign_ctl.evaluate_step_evidence(fault, no_error)["status"], "FAIL")
        wrong_mode = copy.deepcopy(fault_snapshot)
        wrong_mode["ports"]["19089"]["profile"]["mode"] = "healthy"
        self.assertEqual(
            campaign_ctl.evaluate_step_evidence(fault, wrong_mode)["status"], "FAIL")

        self.assertEqual(
            campaign_ctl.evaluate_step_evidence(fault, {"ports": {}})["status"], "UNKNOWN")

        # quota_exhausted injects a token-window profile (mode stays healthy);
        # the evidence must still require real error responses on the quota port.
        quota_step = {
            "scenario": "quota_exhausted",
            "inject": [{"role": "quota", "profile": {
                "mode": "healthy", "token_quota_total": 1,
                "token_quota_window_seconds": 300, "token_quota_exhausted_mode": "periodic",
            }}],
        }
        quota_snapshot = copy.deepcopy(snapshot)
        quota_snapshot["ports"]["19087"]["metrics"]["counters"]["requests_error"] = 1
        self.assertEqual(
            campaign_ctl.evaluate_step_evidence(quota_step, quota_snapshot)["status"], "PASS")
        quota_snapshot["ports"]["19087"]["metrics"]["counters"]["requests_error"] = 0
        self.assertEqual(
            campaign_ctl.evaluate_step_evidence(quota_step, quota_snapshot)["status"], "FAIL")
        self.assertEqual(
            lib.SCENARIO_INJECTIONS["quota_exhausted"]["inject"][0]["profile"]["mode"], "healthy")
        self.assertEqual(
            lib.SCENARIO_INJECTIONS["quota_exhausted"]["inject"][0]["profile"]["token_quota_total"], 1)

    def test_must_stop_after_step_failure(self) -> None:
        self.assertTrue(campaign_ctl.must_stop_after_step_failure(
            {"failure_class": "infra_slot_switch"}, {}, 1))
        self.assertTrue(campaign_ctl.must_stop_after_step_failure(
            {"infra_error": "ssh"}, {}, 1))
        self.assertTrue(campaign_ctl.must_stop_after_step_failure(
            {}, {"error_classes": {"auth_error": 1}}, 0))
        self.assertFalse(campaign_ctl.must_stop_after_step_failure(
            {}, {"error_classes": {"gateway_5xx": 5}}, 1))

    def test_resource_sample_parse_and_summary(self) -> None:
        text = "\n".join([
            "2026-12-24T08:00:00Z",
            "###docker",
            "llm-gateway-211-b|123.5%|1.5GiB / 4GiB|42",
            "acc-pg17|12.5%|512MiB / 2GiB|15",
            "salesdecorate-redis|2.0%|100MiB / 1GiB|5",
            "###metrics",
            "go_goroutines 321",
            "process_resident_memory_bytes 104857600",
            "process_open_fds 77",
            'request_wal_events_total{event="written"} 12',
            'request_wal_events_total{event="dropped"} 0',
            "###pg",
            "20|3|0",
            "GWEOF",
        ])
        record = campaign_ctl.parse_resource_sample(text, 8783)
        self.assertEqual(record["ts_utc"], "2026-12-24T08:00:00Z")
        self.assertEqual(record["docker"]["llm-gateway-211-b"]["cpu_percent"], 123.5)
        self.assertEqual(record["docker"]["llm-gateway-211-b"]["mem_mib"], 1536.0)
        self.assertEqual(record["gateway_metrics"]["go_goroutines"], 321)
        self.assertEqual(record["gateway_metrics"]["rss_mib"], 100.0)
        self.assertEqual(record["gateway_metrics"]["process_open_fds"], 77)
        self.assertEqual(record["request_wal_events"], {"written": 12, "dropped": 0})
        self.assertEqual(record["pg"], {"connections": 20, "active": 3, "lock_wait": 0})
        summary = campaign_ctl.summarize_resource_samples([record])
        self.assertEqual(summary["status"], "COLLECTED")
        self.assertEqual(summary["series"]["gateway.go_goroutines"]["max"], 321.0)
        self.assertEqual(summary["request_wal_event_max"]["written"], 12)
        unknown = campaign_ctl.summarize_resource_samples([{"error": "ssh timeout"}])
        self.assertEqual(unknown["status"], "UNKNOWN")
        self.assertEqual(campaign_ctl._parse_mem_mib("2GiB"), 2048.0)
        self.assertEqual(campaign_ctl._parse_mem_mib("512KiB"), 0.5)
        self.assertIsNone(campaign_ctl._parse_mem_mib("n/a"))
        # 蓝绿活跃槽可能是 a 或 b：资源采样命令必须覆盖两者（v9 复测实测槽位
        # 切到 a 后旧命令只列 b/s，活跃网关容器 CPU/内存采样恒为 0）。
        cmd = campaign_ctl._resource_command(8781)
        for slot_name in ("llm-gateway-211-a", "llm-gateway-211-b", "llm-gateway-211-s"):
            self.assertIn(slot_name, cmd)

    def test_resource_sampler_writes_jsonl_and_tolerates_errors(self) -> None:
        calls: list[int | None] = []
        state = {"n": 0}

        def sampler(port):
            calls.append(port)
            state["n"] += 1
            if state["n"] == 2:
                raise RuntimeError("ssh exploded")
            return {"ts_utc": "2026-12-24T08:00:00Z", "gateway_metrics": {"go_goroutines": 10}}

        with tempfile.TemporaryDirectory(prefix="gwload-res-") as tmp:
            out = Path(tmp) / "resources.jsonl"
            rs = campaign_ctl.ResourceSampler(
                "http://192.168.31.211:8783", out, interval=1.0, sampler_fn=sampler)
            rs.start()
            time.sleep(1.6)
            summary = rs.stop()
            lines = out.read_text(encoding="utf-8").strip().splitlines()
        self.assertGreaterEqual(len(calls), 2)
        self.assertEqual(summary["status"], "COLLECTED")
        self.assertEqual(summary["valid_samples"], len(lines) - 1)
        self.assertEqual(summary["errors"], 1)

    def test_keep_going_continues_after_traffic_failure(self) -> None:
        with tempfile.TemporaryDirectory(prefix="gwload-keepgoing-") as tmp:
            reports = Path(tmp) / "reports"
            rounds = reports / "rounds"
            fake_mock, _modes = make_stateful_mock(total=5, success=5)
            calls = {"n": 0}

            def fake_ssh(host: str, command: str, input_text: str | None = None,
                         timeout: int = 60):
                calls["n"] += 1
                scenario = command.split("--scenario ")[1].split()[0]
                if calls["n"] == 1:
                    return 1, json.dumps({
                        "total": 5, "ok": 0, "fail": 5, "exit_code": 1,
                        "scenario": scenario, "error_classes": {"gateway_5xx": 5},
                    }), ""
                return 0, json.dumps({
                    "total": 5, "ok": 5, "fail": 0, "exit_code": 0, "scenario": scenario,
                }), ""

            args = argparse.Namespace(mode="smoke")
            with mock.patch.dict(os.environ, {
                lib.APPROVAL_ENV: "1",
                campaign_ctl.KEEP_GOING_ENV: "1",
                campaign_ctl.RESOURCE_SAMPLING_ENV: "0",
            }), mock.patch.object(campaign_ctl, "REPORTS_DIR", reports), \
                    mock.patch.object(campaign_ctl, "ROUNDS_DIR", rounds), \
                    mock.patch.object(campaign_ctl, "read_keys_from_client", return_value="[]"), \
                    mock.patch.object(campaign_ctl, "copy_runner_to_client", return_value=None), \
                    mock.patch.object(campaign_ctl, "mock_pool", side_effect=fake_mock), \
                    mock.patch.object(campaign_ctl, "ssh_run", side_effect=fake_ssh), \
                    contextlib.redirect_stdout(io.StringIO()):
                rc = campaign_ctl.action_run(args)
            self.assertEqual(rc, 1)
            summary = json.loads((reports / "run-summary.json").read_text(encoding="utf-8"))
            self.assertTrue(summary["keep_going"])
            self.assertEqual(len(summary["steps"]), 3)
            self.assertEqual(summary["status"], "FAIL")
            self.assertEqual(summary["steps"][0]["status"], "FAIL")
            self.assertEqual(summary["steps"][0]["summary"]["error_classes"],
                             {"gateway_5xx": 5})


class Existing211Tests(unittest.TestCase):
    def test_target_guards_and_mock_base(self) -> None:
        self.assertEqual(lib.mock_base_url(19080), "http://gw-loadtest-egress-proxy:19080")
        with mock.patch.dict(os.environ, {lib.TARGET_ENV: lib.TARGET_EXISTING_211}):
            self.assertTrue(lib.is_existing_211())
            for port in (8781, 8783, 8784):
                url = f"http://{lib.HOST_GATEWAY}:{port}"
                self.assertEqual(lib.validate_gateway_url(url), url)
            for bad in (
                "http://192.168.31.211:18881",
                "http://192.168.31.211:443",
                "https://192.168.31.211:8783",
                "http://192.168.31.211:8783/v1",
                "http://example.com:8783",
            ):
                with self.assertRaises(lib.CampaignGuardError, msg=bad):
                    lib.validate_gateway_url(bad)
            self.assertEqual(lib.mock_base_url(19080), "http://192.168.31.30:19080")
            self.assertEqual(
                seed_campaign.expected_provider(19091)["base_url"],
                "http://192.168.31.30:19091",
            )
            expected = {
                "id": 1,
                "code": "gwload-mock-00",
                "base_url": "http://192.168.31.30:19080",
                "protocol": "openai-completions",
            }
            seed_campaign.validate_existing_provider(expected, 19080)
            with self.assertRaises(lib.CampaignGuardError):
                seed_campaign.validate_existing_provider(
                    {**expected, "base_url": "http://gw-loadtest-egress-proxy:19080"},
                    19080,
                )
        self.assertFalse(lib.is_existing_211())

    def test_existing_admin_env_reader(self) -> None:
        with tempfile.TemporaryDirectory(prefix="gwload-admin-env-") as tmp:
            path = Path(tmp) / ".llm-gateway-211.env"
            path.write_text("DD_ADMIN_PASSWORD=test-secret-value\n", encoding="utf-8")
            os.chmod(path, 0o600)
            self.assertEqual(campaign_ctl.read_existing_admin_password(path), "test-secret-value")
            os.chmod(path, 0o644)
            with self.assertRaises(lib.CampaignGuardError) as broad:
                campaign_ctl.read_existing_admin_password(path)
            self.assertNotIn("test-secret-value", str(broad.exception))
            os.chmod(path, 0o600)
            path.write_text("OTHER=1\n", encoding="utf-8")
            with self.assertRaises(lib.CampaignGuardError):
                campaign_ctl.read_existing_admin_password(path)
            link = Path(tmp) / "link.env"
            link.symlink_to(path)
            with self.assertRaises(lib.CampaignGuardError):
                campaign_ctl.read_existing_admin_password(link)

    def test_existing_discover_gateway_url_uses_nginx_upstream(self) -> None:
        def runner(host: str, command: str):
            if host == lib.HOST_GATEWAY and "upstream" in command:
                return 0, (
                    "upstream ns_llm_gateway_upstream {\n"
                    "    server 127.0.0.1:8784;\n"
                    "}\n"
                ), ""
            if host == lib.HOST_CLIENT and "8784/healthz" in command:
                return 0, "ok", ""
            return 1, "", "unexpected"

        with mock.patch.dict(os.environ, {lib.TARGET_ENV: lib.TARGET_EXISTING_211}):
            url = campaign_ctl.discover_existing_gateway_url(runner)
        self.assertEqual(url, "http://192.168.31.211:8784")

    def test_existing_discover_gateway_url_fallback_and_failure(self) -> None:
        seen: list[str] = []

        def runner(host: str, command: str):
            if host == lib.HOST_GATEWAY and "upstream" in command:
                return 1, "", "missing"
            if host == lib.HOST_CLIENT and "healthz" in command:
                seen.append(command)
                if "8781/healthz" in command:
                    return 0, "ok", ""
                return 7, "", "refused"
            return 1, "", "unexpected"

        with mock.patch.dict(os.environ, {lib.TARGET_ENV: lib.TARGET_EXISTING_211}):
            self.assertEqual(
                campaign_ctl.discover_existing_gateway_url(runner),
                "http://192.168.31.211:8781",
            )
            self.assertEqual(len(seen), 2)
            with self.assertRaises(lib.CampaignGuardError):
                campaign_ctl.discover_existing_gateway_url(lambda *_: (7, "", "down"))

    def test_existing_schema_check(self) -> None:
        expected = len(campaign_ctl.EXISTING_REQUIRED_OBJECTS)
        ok, detail = campaign_ctl.existing_schema_check(
            lambda *_: (0, f"{expected}\n", "")
        )
        self.assertTrue(ok, detail)
        self.assertIn(f"{expected}/{expected}", detail)
        bad, bad_detail = campaign_ctl.existing_schema_check(lambda *_: (0, "3\n", ""))
        self.assertFalse(bad)
        self.assertIn(f"3/{expected}", bad_detail)

    def test_psql_json_parses_pretty_printed_multiline_json(self) -> None:
        pretty = (
            '[{"id":99563,"provider_code":"gwload-mock-00"}, \n'
            ' {"id":99564,"provider_code":"gwload-mock-01"}]\n'
        )
        with mock.patch.dict(os.environ, {lib.TARGET_ENV: lib.TARGET_EXISTING_211}), \
                mock.patch.object(campaign_ctl, "ssh_run",
                                  return_value=(0, pretty, "")):
            rows = campaign_ctl.psql_json("SELECT json_agg(t) FROM t")
        self.assertEqual([row["id"] for row in rows], [99563, 99564])
        with mock.patch.dict(os.environ, {lib.TARGET_ENV: lib.TARGET_EXISTING_211}), \
                mock.patch.object(campaign_ctl, "ssh_run",
                                  return_value=(0, 'ignored\n{"ok": true}\n', "")):
            value = campaign_ctl.psql_json("SELECT '{\"ok\": true}'")
        self.assertEqual(value, {"ok": True})

    def test_psql_json_keeps_whole_multiline_value_not_last_line_fragment(self) -> None:
        """★ F4：修前兜底 json.loads(lines[-1]) 只取**最后一行**。

        多行 JSON 的最后一行往往只是残片（"}" / "  \\"b\\": 2"）⇒ 抛
        JSONDecodeError（报错形态误导：像「SQL 返回了坏 JSON」，实际是
        解析器把多行值切碎）。⇒ 整段扫描出唯一 JSON 值即返回它。
        """
        multiline = (
            "notice: something\n"
            "{\n"
            '  "a": 1,\n'
            '  "b": 2\n'
            "}\n"
        )
        with mock.patch.dict(os.environ, {lib.TARGET_ENV: lib.TARGET_EXISTING_211}), \
                mock.patch.object(campaign_ctl, "ssh_run",
                                  return_value=(0, multiline, "")):
            value = campaign_ctl.psql_json("SELECT json_build_object('a',1,'b',2)")
        self.assertEqual(value, {"a": 1, "b": 2})

    def test_psql_json_refuses_to_silently_truncate_multiple_values(self) -> None:
        """★ F4：多行结果时修前**静默只保留最后一行**（前面几行无声丢弃）。

        ⇒ 修后：多个 JSON 值 ⇒ **显式报错**，不再静默截断。
        """
        two_rows = '{"id":1,"provider_code":"gwload-mock-00"}\n{"id":2,"provider_code":"gwload-mock-01"}\n'
        with mock.patch.dict(os.environ, {lib.TARGET_ENV: lib.TARGET_EXISTING_211}), \
                mock.patch.object(campaign_ctl, "ssh_run",
                                  return_value=(0, two_rows, "")):
            with self.assertRaises(RuntimeError) as ctx:
                campaign_ctl.psql_json("SELECT t FROM t")
        self.assertIn("2 JSON values", str(ctx.exception))

    def test_ursm_warmup_restores_tenants_on_keyboard_interrupt(self) -> None:
        """★ F5：KeyboardInterrupt 继承自 BaseException ⇒ `except Exception`
        捕不到 ⇒ Ctrl-C 后 12 条 gwload-cred-* 的 tenant_id 永久停在
        gwload-tenant-0X。⇒ 改捕 BaseException 后**必须**先还原再抛。
        """
        creds = [
            {"id": 99560 + index,
             "provider_code": f"gwload-mock-{index:02d}",
             "tenant_id": "default"}
            for index in range(len(lib.MOCK_PORTS))
        ]
        executed: list[str] = []

        def fake_query(sql: str):
            return creds

        def fake_execute(sql: str):
            executed.append(sql)
            return 0, "", ""

        def fake_http(method: str, url: str, token: str, body: dict | None = None):
            raise KeyboardInterrupt

        with self.assertRaises(KeyboardInterrupt):
            campaign_ctl.warm_existing_ursm_views(
                f"http://{lib.HOST_GATEWAY}:{lib.GATEWAY_PORT}",
                "token",
                query=fake_query,
                execute=fake_execute,
                http=fake_http,
            )
        # 还原语句必须已执行（tenant 复位），而不是把凭据留在别人的租户下。
        restore_calls = [sql for sql in executed if "tenant_id = CASE id" in sql]
        self.assertTrue(restore_calls, "tenant restore must run on KeyboardInterrupt")

    def test_mock_start_command_applies_mock_models_when_already_running(self) -> None:
        """★ F6：「already」分支修前**不应用 MOCK_MODELS** ⇒ 上一轮已起的
        mock 仍按旧模型目录跑（仍暴露 gpt-4o / glm-4）。

        ⇒ 修后：already 分支核对运行中进程的 MOCK_MODELS，不一致则按本脚本
        自己的 pid 文件停掉并按当前环境重启；且**停之前先认领**（cmdline
        仍是 server-v3.py 才停，避免 PID 复用误杀他人进程）。
        """
        cmd = mock_pool.mock_start_command(
            18081, "tok", "/tmp/state.json", '{"role":"a"}', "model-a,model-b"
        )
        self.assertIn("MOCK_MODELS_EXPECT=", cmd)
        self.assertIn('if [ "$_cur_models" = "$MOCK_MODELS_EXPECT" ]', cmd)
        self.assertIn("/proc/", cmd)
        self.assertIn("environ", cmd)
        # ★ macOS mock 主机没有 /proc ⇒ 必须有 ps eww 兜底读取 MOCK_MODELS，
        #   且命令行认领用 ps -p（旧 /proc/<pid>/cmdline 在 macOS 恒空）。
        self.assertIn("ps eww", cmd)
        self.assertIn("ps -p \"$_pid\" -o command=", cmd)
        self.assertIn("server-v3.py", cmd)
        self.assertIn("restarted", cmd)
        self.assertIn("MOCK_MODELS=model-a,model-b", cmd)
        # ★ pid 文件名必须**按本实例插值**：写成普通字符串（非 f-string）⇒
        #   字面量 "pid-{port}" 落到远端 ⇒ 读不到 /proc/.../environ ⇒
        #   核对恒失效 ⇒ 已经分支永远不重启（修法本身成了空转）。
        self.assertIn("pid-18081", cmd)
        self.assertNotIn("pid-{port}", cmd)

    def test_existing_collect_live_checks(self) -> None:
        def runner(host: str, command: str):
            if host == lib.HOST_GATEWAY and "upstream" in command:
                return 0, "server 127.0.0.1:8783;", ""
            if host == lib.HOST_GATEWAY and "information_schema" in command:
                return 0, f"{len(campaign_ctl.EXISTING_REQUIRED_OBJECTS)}\n", ""
            if host == lib.HOST_CLIENT and "8783/healthz" in command:
                return 0, "ok", ""
            if host in (lib.HOST_MOCK, lib.HOST_CLIENT) and "python3" in command:
                return 0, "Python 3.12.0", ""
            if host == lib.HOST_CLIENT and "curl" in command:
                return 0, "curl 8.7.1", ""
            return 1, "", f"unexpected: {host} {command}"

        with mock.patch.dict(os.environ, {lib.TARGET_ENV: lib.TARGET_EXISTING_211}):
            checks = campaign_ctl.collect_live_checks(runner)
        self.assertEqual(
            [c["id"] for c in checks],
            [
                "EXISTING-211-GATEWAY",
                "EXISTING-211-DB",
                "LIVE-30-PYTHON",
                "LIVE-32-PYTHON",
                "LIVE-32-CURL",
            ],
        )
        self.assertTrue(all(c["ok"] for c in checks), checks)

    def test_existing_preflight_offline(self) -> None:
        with tempfile.TemporaryDirectory(prefix="gwload-admin-env-") as tmp:
            path = Path(tmp) / ".llm-gateway-211.env"
            path.write_text("DD_ADMIN_PASSWORD=fake-password\n", encoding="utf-8")
            os.chmod(path, 0o600)
            with mock.patch.dict(os.environ, {lib.TARGET_ENV: lib.TARGET_EXISTING_211}), \
                    mock.patch.object(campaign_ctl, "EXISTING_ADMIN_ENV", path):
                rc, result = campaign_ctl.preflight(write_evidence=False)
        self.assertEqual(rc, 0, result)
        ids = {c["id"] for c in result["checks"]}
        self.assertIn("TARGET-MODE", ids)
        self.assertIn("ADMIN-ENV", ids)
        self.assertNotIn("L0-GATE", ids)
        self.assertNotIn("COMPOSE-ISOLATION", ids)
        self.assertTrue(all(c["ok"] for c in result["checks"]), result["checks"])

    def test_existing_cleanup_skips_compose_and_keeps_data(self) -> None:
        ssh_calls: list[tuple[str, str]] = []

        def fake_ssh(host: str, command: str, input_text: str | None = None,
                     timeout: int = 60):
            ssh_calls.append((host, command))
            return 0, "", ""

        def fake_mock(*args: str):
            return {"status": "down", "stopped_ports": []}

        with mock.patch.dict(os.environ, {lib.TARGET_ENV: lib.TARGET_EXISTING_211}), \
                mock.patch.object(campaign_ctl, "ssh_run", side_effect=fake_ssh), \
                mock.patch.object(campaign_ctl, "mock_pool", side_effect=fake_mock):
            rc, result = campaign_ctl.cleanup_environment(argparse.Namespace(volumes=False))
        self.assertEqual(rc, 0, result)
        self.assertEqual(result["target"], lib.TARGET_EXISTING_211)
        self.assertEqual(result["compose_down"], {"skipped": True})
        self.assertEqual(result["remote_config_skipped"], True)
        self.assertEqual(result["remote_source_skipped"], True)
        self.assertTrue(all(host == lib.HOST_CLIENT for host, _ in ssh_calls), ssh_calls)
        self.assertTrue(any("api_keys.json" in cmd for _, cmd in ssh_calls))

    def test_existing_action_env_up_starts_only_mock(self) -> None:
        with tempfile.TemporaryDirectory(prefix="gwload-envup-test-") as tmp:
            reports = Path(tmp) / "reports"
            mock_calls: list[tuple[str, ...]] = []

            def fake_mock(*args: str):
                mock_calls.append(args)
                if args and args[0] == "status":
                    return {"up_count": 0}
                if args and args[0] == "up":
                    return {"status": "up", "healthy_ports": 12}
                return {"status": "reset"}

            def fake_ssh(host: str, command: str, input_text: str | None = None,
                         timeout: int = 60):
                if "python3" in command:
                    return 0, "Python 3.12.0", ""
                if "curl" in command:
                    return 0, "curl 8.7.1", ""
                return 1, "", f"unexpected: {host} {command}"

            args = argparse.Namespace(env_file="")
            with mock.patch.dict(os.environ, {
                lib.TARGET_ENV: lib.TARGET_EXISTING_211,
                lib.APPROVAL_ENV: "1",
            }), mock.patch.object(campaign_ctl, "REPORTS_DIR", reports), \
                    mock.patch.object(campaign_ctl, "mock_pool", side_effect=fake_mock), \
                    mock.patch.object(campaign_ctl, "ssh_run", side_effect=fake_ssh), \
                    mock.patch.object(campaign_ctl, "discover_existing_gateway_url",
                                      return_value="http://192.168.31.211:8783"), \
                    mock.patch.object(campaign_ctl, "read_existing_admin_password",
                                      return_value="fake-password"), \
                    mock.patch.object(campaign_ctl, "login_admin_token",
                                      return_value="fake-token"), \
                    mock.patch.object(campaign_ctl, "existing_schema_check",
                                      return_value=(True, "schema objects 16/16")), \
                    contextlib.redirect_stdout(io.StringIO()):
                rc = campaign_ctl.action_env_up(args)
            self.assertEqual(rc, 0)
            self.assertIn(("up",), mock_calls)
            self.assertEqual(args._env_up_ownership,
                             {"mock": True, "compose": False, "config": False, "source": False})
            evidence_text = (reports / "env-up.json").read_text(encoding="utf-8")
            evidence = json.loads(evidence_text)
            self.assertEqual(evidence["target"], lib.TARGET_EXISTING_211)
            self.assertEqual(evidence["gateway_url"], "http://192.168.31.211:8783")
            self.assertTrue(evidence["admin_login"])
            self.assertNotIn("fake-password", evidence_text)
            self.assertNotIn("fake-token", evidence_text)

    def test_existing_action_seed_uses_live_psql_and_32_admin_seed(self) -> None:
        with tempfile.TemporaryDirectory(prefix="gwload-seed-test-") as tmp:
            reports = Path(tmp) / "reports"
            ssh_calls: list[tuple[str, str, str | None]] = []
            http_calls: list[tuple[str, str, dict | None]] = []
            cred_rows = [
                {"id": 99563 + i, "provider_id": 115070 + i,
                 "provider_code": f"gwload-mock-{i:02d}", "tenant_id": "default"}
                for i in range(12)
            ]

            def fake_ssh(host: str, command: str, input_text: str | None = None,
                         timeout: int = 60):
                ssh_calls.append((host, command, input_text))
                if host == lib.HOST_GATEWAY and "acc-pg17" in command:
                    sql = input_text or ""
                    if "json_agg" in sql and "gwload-cred-%" in sql:
                        return 0, json.dumps(cred_rows, indent=2) + "\n", ""
                    return 0, "", ""
                if host == lib.HOST_CLIENT and "seed_campaign.py admin-seed" in command:
                    return 0, json.dumps({
                        "status": "seeded", "providers": 12, "credentials": 12,
                        "model_offers": 72, "credential_models_cleared": 0,
                        "extra_models_removed": 0, "api_keys": 60,
                    }) + "\n", ""
                return 1, "", f"unexpected: {host} {command}"

            def fake_http(method: str, url: str, token: str, body: dict | None = None):
                http_calls.append((method, url, body))
                return 200, {
                    "message": "credential state reset",
                    "details": {
                        "ursm_v2_admin_applied": True,
                        "ursm_v2_models_covered": len(lib.ALL_MODEL_IDS),
                    },
                }

            args = argparse.Namespace(env_file="")
            with mock.patch.dict(os.environ, {
                lib.TARGET_ENV: lib.TARGET_EXISTING_211,
                lib.APPROVAL_ENV: "1",
            }), mock.patch.object(campaign_ctl, "REPORTS_DIR", reports), \
                    mock.patch.object(campaign_ctl, "ssh_run", side_effect=fake_ssh), \
                    mock.patch.object(campaign_ctl, "_existing_http_json", side_effect=fake_http), \
                    mock.patch.object(campaign_ctl, "copy_runner_to_client", return_value=None), \
                    mock.patch.object(campaign_ctl, "discover_existing_gateway_url",
                                      return_value="http://192.168.31.211:8783"), \
                    mock.patch.object(campaign_ctl, "read_existing_admin_password",
                                      return_value="fake-password"), \
                    mock.patch.object(campaign_ctl, "login_admin_token",
                                      return_value="fake-token"), \
                    contextlib.redirect_stdout(io.StringIO()):
                rc = campaign_ctl.action_seed(args)
            self.assertEqual(rc, 0)
            psql_calls = [c for c in ssh_calls if c[0] == lib.HOST_GATEWAY]
            identity_call = [c for c in psql_calls if "INSERT INTO tenants" in (c[2] or "")][0]
            self.assertIn("docker exec -i acc-pg17 psql", identity_call[1])
            self.assertIn("-d llm_gateway", identity_call[1])
            self.assertIn("DELETE FROM credential_probe_queue", identity_call[2] or "")
            seed_call = [c for c in ssh_calls if "seed_campaign.py admin-seed" in c[1]][0]
            self.assertEqual(seed_call[0], lib.HOST_CLIENT)
            self.assertIn("GWLOAD_TARGET=existing211", seed_call[1])
            self.assertIn("--gateway-url http://192.168.31.211:8783", seed_call[1])
            self.assertIn("fake-token", seed_call[2] or "")
            psql_sql = [c[2] or "" for c in psql_calls]
            tenant_switches = [s for s in psql_sql if "UPDATE credentials SET tenant_id = 'gwload-tenant-" in s]
            restores = [s for s in psql_sql if "CASE id" in s and "tenant_id" in s]
            self.assertEqual(len(tenant_switches), 3)
            self.assertEqual(len(restores), 1)
            self.assertEqual(len(http_calls), 36)
            self.assertTrue(all(
                call[0] == "POST"
                and call[1].endswith("/api/routing/credentials/%d/reset-state" % int(
                    call[1].split("/credentials/")[1].split("/")[0]
                ))
                for call in http_calls
            ))
            self.assertEqual(len({call[1] for call in http_calls}), 12)
            evidence_text = (reports / "seed.json").read_text(encoding="utf-8")
            evidence = json.loads(evidence_text)
            self.assertEqual(evidence["identity_sql_sha256"],
                             hashlib.sha256(
                                 seed_campaign.identity_sql(
                                     seed_campaign.load_identity_matrix(IDENTITY_MATRIX)
                                 ).encode("utf-8")
                             ).hexdigest()[:16])
            self.assertEqual(evidence["ursm_warmup"]["views_written"], 216)
            self.assertEqual(evidence["ursm_warmup"]["tenants"], 3)
            self.assertEqual(evidence["ursm_warmup"]["credentials"], 12)
            self.assertTrue(evidence["ursm_warmup"]["tenant_restored"])
            self.assertNotIn("fake-token", evidence_text)
            self.assertNotIn("fake-password", evidence_text)

    def test_warm_existing_ursm_views_restores_tenant_on_failure(self) -> None:
        creds = [
            {"id": 99563 + i, "provider_id": 115070 + i,
             "provider_code": f"gwload-mock-{i:02d}", "tenant_id": "default"}
            for i in range(12)
        ]
        executed: list[str] = []

        def fake_query(sql: str):
            self.assertIn("json_agg", sql)
            return creds

        def fake_execute(sql: str):
            executed.append(sql)
            return 0, "", ""

        calls = {"n": 0}

        def failing_http(method: str, url: str, token: str, body: dict | None = None):
            calls["n"] += 1
            if calls["n"] == 2:
                return 500, {"error": "boom"}
            return 200, {"details": {"ursm_v2_admin_applied": True, "ursm_v2_models_covered": 6}}

        with mock.patch.dict(os.environ, {lib.TARGET_ENV: lib.TARGET_EXISTING_211}):
            with self.assertRaisesRegex(RuntimeError, "reset-state failed"):
                campaign_ctl.warm_existing_ursm_views(
                    "http://192.168.31.211:8783", "tok",
                    query=fake_query, execute=fake_execute, http=failing_http,
                )
        self.assertTrue(executed[-1].startswith("UPDATE credentials SET tenant_id = CASE id"))
        self.assertIn("'default'", executed[-1])

    def test_cleanup_probe_pollution_sql_scope(self) -> None:
        sql = seed_campaign.cleanup_probe_pollution_sql()
        for table in ("credential_probe_queue", "node_probe_state", "model_probe_state"):
            self.assertIn(f"DELETE FROM {table}", sql)
        self.assertIn("label LIKE 'gwload-cred-%'", sql)
        self.assertIn("NOT LIKE '__gwload_20261221__%'", sql)
        self.assertNotIn("DELETE FROM credentials", sql)
        self.assertNotIn("DELETE FROM providers", sql)

    def test_existing_action_run_remote_command_targets_active_port(self) -> None:
        with tempfile.TemporaryDirectory(prefix="gwload-run-test-") as tmp:
            reports = Path(tmp) / "reports"
            rounds = reports / "rounds"
            ssh_commands: list[str] = []

            fake_mock, _modes = make_stateful_mock(total=1, success=1)

            def fake_ssh(host: str, command: str, input_text: str | None = None,
                         timeout: int = 60):
                ssh_commands.append(command)
                scenario = command.split("--scenario ")[1].split()[0]
                return 0, json.dumps({
                    "total": 5, "ok": 5, "fail": 0, "exit_code": 0, "scenario": scenario,
                }), ""

            args = argparse.Namespace(mode="smoke")
            with mock.patch.dict(os.environ, {
                lib.TARGET_ENV: lib.TARGET_EXISTING_211,
                lib.APPROVAL_ENV: "1",
                campaign_ctl.RESOURCE_SAMPLING_ENV: "0",
            }), mock.patch.object(campaign_ctl, "REPORTS_DIR", reports), \
                    mock.patch.object(campaign_ctl, "ROUNDS_DIR", rounds), \
                    mock.patch.object(campaign_ctl, "read_keys_from_client", return_value="[]"), \
                    mock.patch.object(campaign_ctl, "copy_runner_to_client", return_value=None), \
                    mock.patch.object(campaign_ctl, "mock_pool", side_effect=fake_mock), \
                    mock.patch.object(campaign_ctl, "ssh_run", side_effect=fake_ssh), \
                    mock.patch.object(campaign_ctl, "discover_existing_gateway_url",
                                      return_value="http://192.168.31.211:8783"), \
                    contextlib.redirect_stdout(io.StringIO()):
                rc = campaign_ctl.action_run(args)
            self.assertEqual(rc, 0)
            self.assertEqual(len(ssh_commands), 3)
            for command in ssh_commands:
                self.assertIn("GWLOAD_TARGET=existing211", command)
                self.assertIn("GWLOAD_GATEWAY_URL=http://192.168.31.211:8783", command)
            summary = json.loads((reports / "run-summary.json").read_text(encoding="utf-8"))
            self.assertEqual(summary["target"], lib.TARGET_EXISTING_211)
            for step in summary["steps"]:
                self.assertEqual(step["gateway_url"], "http://192.168.31.211:8783")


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
        self.assertEqual(data["models"], list(lib.ALL_MODEL_IDS))
        self.assertTrue(data["plan_only"])

    def test_mock_pool_up_requires_approval(self) -> None:
        proc = self.run_cli(str(RUNNER_DIR / "mock_pool.py"), "up")
        self.assertEqual(proc.returncode, 3)
        self.assertIn("APPROVAL_REQUIRED", proc.stderr)

    def test_mock_pool_profile_batches_ports_in_one_ssh(self) -> None:
        ports = lib.MOCK_PORTS[:3]
        calls: list[str] = []

        def fake_ssh(host: str, command: str, timeout: int = 20) -> tuple[int, str]:
            calls.append(command)
            return 0, json.dumps([
                {"port": port, "path": "/admin/profile", "name": "", "rc": 0,
                 "response": '{"status":"ok"}'}
                for port in ports
            ])

        with mock.patch.object(mock_pool, "ssh", side_effect=fake_ssh):
            result = mock_pool._post_profile(ports, {"mode": "healthy"})
        self.assertEqual(len(calls), 1)
        self.assertEqual(set(result), {str(port) for port in ports})
        self.assertTrue(all(item["rc"] == 0 for item in result.values()))

    def test_mock_pool_http_batch_retries_transient_failure(self) -> None:
        port = lib.MOCK_PORTS[0]
        calls: list[str] = []

        def fake_ssh(host: str, command: str, timeout: int = 20) -> tuple[int, str]:
            calls.append(command)
            if len(calls) == 1:
                return 0, json.dumps([
                    {"port": port, "path": "/admin/profile", "name": "", "rc": 1,
                     "response": "connection reset"}
                ])
            return 0, json.dumps([
                {"port": port, "path": "/admin/profile", "name": "", "rc": 0,
                 "response": '{"status":"ok"}'}
            ])

        with mock.patch.object(mock_pool, "ssh", side_effect=fake_ssh), \
                mock.patch.object(mock_pool.time, "sleep"):
            result = mock_pool._post_profile([port], {"mode": "healthy"})
        self.assertEqual(result[str(port)]["rc"], 0)
        self.assertEqual(result[str(port)]["attempts"], 2)
        self.assertEqual(len(calls), 2)

    def test_mock_pool_post_profile_reports_detail_after_retries(self) -> None:
        port = lib.MOCK_PORTS[0]
        calls: list[str] = []

        def fake_ssh(host: str, command: str, timeout: int = 20) -> tuple[int, str]:
            calls.append(command)
            return 0, json.dumps([
                {"port": port, "path": "/admin/profile", "name": "", "rc": 22,
                 "response": "HTTP 500"}
            ])

        with mock.patch.object(mock_pool, "ssh", side_effect=fake_ssh), \
                mock.patch.object(mock_pool.time, "sleep"):
            with self.assertRaises(RuntimeError) as ctx:
                mock_pool._post_profile([port], {"mode": "healthy"})
        message = str(ctx.exception)
        self.assertIn(str(port), message)
        self.assertIn("rc=22", message)
        self.assertIn("HTTP 500", message)
        # 2026-12-25: default attempts raised 3 -> 5 to ride out .30 SSH banner stalls.
        self.assertEqual(len(calls), 5)

    def test_mock_pool_http_batch_retries_ssh_banner_failure(self) -> None:
        port = lib.MOCK_PORTS[0]
        calls: list[str] = []

        def fake_ssh(host: str, command: str, timeout: int = 20) -> tuple[int, str]:
            calls.append(command)
            if len(calls) <= 2:
                return 255, "Connection timed out during banner exchange"
            return 0, json.dumps([
                {"port": port, "path": "/admin/profile", "name": "", "rc": 0,
                 "response": '{"status":"ok"}'}
            ])

        with mock.patch.object(mock_pool, "ssh", side_effect=fake_ssh), \
                mock.patch.object(mock_pool.time, "sleep"):
            result = mock_pool._post_profile([port], {"mode": "healthy"})
        self.assertEqual(result[str(port)]["rc"], 0)
        self.assertEqual(result[str(port)]["attempts"], 3)
        self.assertEqual(len(calls), 3)

    def test_mock_pool_down_batches_ports_in_one_ssh(self) -> None:
        calls: list[str] = []

        def fake_ssh(host: str, command: str, timeout: int = 20) -> tuple[int, str]:
            calls.append(command)
            if "healthz" in command:
                return 0, json.dumps([
                    {"port": port, "path": "/healthz", "name": "", "rc": 1,
                     "response": "connection refused"}
                    for port in lib.MOCK_PORTS
                ])
            lines = []
            for index, port in enumerate(lib.MOCK_PORTS):
                lines.append(f"STOP:{port} {'killed' if index < 2 else 'skip'}")
            return 0, "\n".join(lines)

        with mock.patch.object(mock_pool, "ssh", side_effect=fake_ssh):
            result = mock_pool.action_down()
        self.assertEqual(len(calls), 2)
        self.assertIn("pid-19080", calls[0])
        self.assertIn("healthz", calls[1])
        self.assertEqual(result["status"], "down")
        self.assertEqual(result["stopped_ports"], list(lib.MOCK_PORTS[:2]))
        self.assertEqual(result["still_up_ports"], [])

    def test_mock_pool_down_reports_still_up_ports(self) -> None:
        def fake_ssh(host: str, command: str, timeout: int = 20) -> tuple[int, str]:
            if "healthz" in command:
                return 0, json.dumps([
                    {"port": port, "path": "/healthz", "name": "",
                     "rc": 0 if port == lib.MOCK_PORTS[0] else 1, "response": "{}"}
                    for port in lib.MOCK_PORTS
                ])
            return 0, f"STOP:{lib.MOCK_PORTS[0]} killed\n"

        with mock.patch.object(mock_pool, "ssh", side_effect=fake_ssh):
            result = mock_pool.action_down()
        self.assertEqual(result["status"], "degraded")
        self.assertEqual(result["still_up_ports"], [lib.MOCK_PORTS[0]])

    def test_mock_pool_http_batch_retries_ssh_exception(self) -> None:
        port = lib.MOCK_PORTS[0]
        calls: list[str] = []

        def fake_ssh(host: str, command: str, timeout: int = 20) -> tuple[int, str]:
            calls.append(command)
            if len(calls) == 1:
                raise RuntimeError("ssh connect timeout")
            return 0, json.dumps([
                {"port": port, "path": "/admin/profile", "name": "", "rc": 0,
                 "response": '{"status":"ok"}'}
            ])

        with mock.patch.object(mock_pool, "ssh", side_effect=fake_ssh), \
                mock.patch.object(mock_pool.time, "sleep"):
            result = mock_pool._post_profile([port], {"mode": "healthy"})
        self.assertEqual(result[str(port)]["rc"], 0)
        self.assertEqual(result[str(port)]["attempts"], 2)
        self.assertEqual(len(calls), 2)

    def test_mock_pool_up_batches_start_and_parses_status(self) -> None:
        ssh_calls: list[str] = []

        def fake_ssh(host: str, command: str, timeout: int = 20) -> tuple[int, str]:
            ssh_calls.append(command)
            if "mkdir -p" in command:
                return 0, ""
            if "import-ok" in command:
                return 0, "import-ok"
            lines = [
                f"PORT:{port} {'started' if port == lib.MOCK_PORTS[0] else 'already'}"
                for port in lib.MOCK_PORTS
            ]
            return 0, "\n".join(lines)

        with mock.patch.object(mock_pool, "ssh", side_effect=fake_ssh), \
                mock.patch.object(mock_pool, "scp_to", return_value=(0, "")), \
                mock.patch.object(mock_pool, "action_status",
                                  return_value={"up_count": len(lib.MOCK_PORTS)}):
            result = mock_pool.action_up()
        self.assertEqual(len(ssh_calls), 3)
        self.assertIn("importlib.util", ssh_calls[1])
        self.assertIn("PORT:19080", ssh_calls[2])
        self.assertIn("ps eww", ssh_calls[2])
        self.assertEqual(result["status"], "up")
        self.assertEqual(result["started_ports"], [lib.MOCK_PORTS[0]])
        self.assertEqual(result["healthy_ports"], len(lib.MOCK_PORTS))
        self.assertEqual(result["unhealthy_ports"], [])

    def test_mock_pool_up_fails_fast_when_import_check_fails(self) -> None:
        def fake_ssh(host: str, command: str, timeout: int = 20) -> tuple[int, str]:
            if "mkdir -p" in command:
                return 0, ""
            if "import-ok" in command:
                return 1, "TypeError: unsupported operand type(s) for |"
            raise AssertionError(f"start command must not run after failed import: {command}")

        with mock.patch.object(mock_pool, "ssh", side_effect=fake_ssh), \
                mock.patch.object(mock_pool, "scp_to", return_value=(0, "")):
            with self.assertRaisesRegex(RuntimeError, "import check failed"):
                mock_pool.action_up()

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
        self.assertEqual(plan_data["estimated_total_seconds"], 180)
        self.assertEqual(len(plan_data["steps"]), 3)

    def test_campaign_ctl_approval_gate(self) -> None:
        proc = self.run_cli(str(RUNNER_DIR / "campaign_ctl.py"), "env-up", "--env-file", "/nonexistent")
        self.assertEqual(proc.returncode, 10)
        self.assertIn("APPROVAL_REQUIRED", proc.stderr)
        proc2 = self.run_cli(str(RUNNER_DIR / "campaign_ctl.py"), "seed", "--env-file", "/nonexistent")
        self.assertEqual(proc2.returncode, 10)
        proc3 = self.run_cli(str(RUNNER_DIR / "campaign_ctl.py"), "reconcile")
        self.assertEqual(proc3.returncode, 10)
        self.assertIn("APPROVAL_REQUIRED", proc3.stderr)

    def test_unapproved_ci_returns_10_and_writes_nothing(self) -> None:
        reports = RUNNER_DIR.parent / "05-reports"

        def snapshot() -> dict[str, tuple[int, int]]:
            return {
                str(path.relative_to(reports)): (path.stat().st_size, path.stat().st_mtime_ns)
                for path in reports.rglob("*") if path.is_file()
            }

        before = snapshot()
        proc = self.run_cli(str(RUNNER_DIR / "campaign_ctl.py"), "ci", "--mode", "smoke")
        self.assertEqual(proc.returncode, 10, proc.stderr)
        data = json.loads(proc.stdout)
        self.assertEqual(data["status"], "PENDING_ENV_APPROVAL")
        self.assertFalse(data["evidence_written"])
        self.assertEqual(before, snapshot())

    def test_approved_ci_retries_owned_cleanup_after_env_up_error(self) -> None:
        cleanup_calls: list[dict[str, object]] = []

        def failing_env_up(args: argparse.Namespace) -> int:
            args._env_up_ownership = {
                "mock": True,
                "compose": True,
                "config": True,
                "source": True,
            }
            raise RuntimeError("health check failed after partial start")

        def fake_cleanup(_args: argparse.Namespace, **kwargs: object) -> tuple[int, dict[str, object]]:
            cleanup_calls.append(kwargs)
            return 0, {"retried": True}

        args = argparse.Namespace(mode="smoke")
        with mock.patch.dict(os.environ, {lib.APPROVAL_ENV: "1"}), \
                mock.patch.object(campaign_ctl, "preflight", return_value=(0, {"status": "PASS"})), \
                mock.patch.object(campaign_ctl, "action_env_up", side_effect=failing_env_up), \
                mock.patch.object(campaign_ctl, "cleanup_environment", side_effect=fake_cleanup), \
                mock.patch.object(campaign_ctl, "write_json"):
            with self.assertRaisesRegex(RuntimeError, "partial start"):
                campaign_ctl.action_ci(args)
        self.assertEqual(len(cleanup_calls), 1)
        self.assertEqual(
            cleanup_calls[0],
            {
                "stop_compose": True,
                "stop_mock": True,
                "remove_keys": False,
                "remove_config": True,
                "remove_source": True,
            },
        )

    def test_report_with_and_without_reconciliation(self) -> None:
        with tempfile.TemporaryDirectory(prefix="gwload-report-test-") as tmp:
            reports = Path(tmp)
            (reports / "run-summary.json").write_text(json.dumps({
                "campaign_id": lib.CAMPAIGN_ID,
                "mode": "smoke",
                "run_id": "test-run",
                "status": "PASS",
                "steps": [],
            }), encoding="utf-8")
            with mock.patch.object(campaign_ctl, "REPORTS_DIR", reports):
                rc = campaign_ctl.action_report(mock.Mock())
                self.assertEqual(rc, 0)
                text = (reports / "campaign-summary.md").read_text(encoding="utf-8")
                self.assertIn("`NOT_EXECUTED`", text)
                self.assertIn("保持 `UNKNOWN`", text)
            (reports / "reconciliation.json").write_text(json.dumps({
                "status": "PASS",
                "run": {"run_id": "test-run"},
                "window": {"since_utc": "2026-12-21T00:00:00Z", "until_utc": "2026-12-21T01:00:00Z"},
                "assertions": [{"id": "request_log_presence", "status": "PASS", "detail": "ok"}],
                "limitations": ["aggregate only"],
                "query_errors": {},
            }), encoding="utf-8")
            with mock.patch.object(campaign_ctl, "REPORTS_DIR", reports):
                rc = campaign_ctl.action_report(mock.Mock())
                self.assertEqual(rc, 0)
                text = (reports / "campaign-summary.md").read_text(encoding="utf-8")
                self.assertIn("`PASS`", text)
                self.assertIn("request_log_presence", text)
                self.assertIn("aggregate only", text)

            # A stale reconciliation (missing/foreign run_id) must not sign this run.
            (reports / "reconciliation.json").write_text(json.dumps({
                "status": "FAIL",
                "run": {"run_id": None},
                "window": {"since_utc": "2026-12-22T06:40:00Z", "until_utc": "2026-12-22T09:08:08Z"},
                "assertions": [],
            }), encoding="utf-8")
            with mock.patch.object(campaign_ctl, "REPORTS_DIR", reports):
                rc = campaign_ctl.action_report(mock.Mock())
                self.assertEqual(rc, 0)
                text = (reports / "campaign-summary.md").read_text(encoding="utf-8")
                self.assertIn("`NOT_EXECUTED`", text)


class AutomationTests(unittest.TestCase):
    def test_ssh_run_keepalive_options(self) -> None:
        with mock.patch.object(campaign_ctl, "run_cmd", return_value=(0, "ok", "")) as run:
            campaign_ctl.ssh_run("192.168.31.32", "echo ok")
        argv = run.call_args[0][0]
        self.assertIn("ServerAliveInterval=30", argv)
        self.assertIn("ServerAliveCountMax=6", argv)

    def test_campaign_ctl_mock_pool_retries_transient_and_not_guard(self) -> None:
        calls: list[list[str]] = []

        def fake_run(args, input_text=None, timeout=60, env=None):
            calls.append(args)
            if len(calls) == 1:
                raise subprocess.TimeoutExpired(args, timeout)
            return 0, '{"up_count": 0}', ""

        with mock.patch.object(campaign_ctl, "run_cmd", side_effect=fake_run), \
                mock.patch.object(campaign_ctl.time, "sleep"):
            result = campaign_ctl.mock_pool("status")
        self.assertEqual(result, {"up_count": 0})
        self.assertEqual(len(calls), 2)

        guard_calls: list[int] = []

        def fake_guard(args, input_text=None, timeout=60, env=None):
            guard_calls.append(1)
            return 2, "", "MOCK_POOL_GUARD_FAIL rejected"

        with mock.patch.object(campaign_ctl, "run_cmd", side_effect=fake_guard):
            with self.assertRaisesRegex(RuntimeError, "GUARD_FAIL"):
                campaign_ctl.mock_pool("up")
        self.assertEqual(len(guard_calls), 1)

    def test_existing_required_objects_cover_seed_tables(self) -> None:
        for table in ("credentials", "credential_probe_queue", "node_probe_state",
                      "model_probe_state"):
            self.assertIn(table, campaign_ctl.EXISTING_REQUIRED_OBJECTS)
        self.assertEqual(len(campaign_ctl.EXISTING_REQUIRED_OBJECTS), 20)

    def test_existing_env_up_reclaims_stale_campaign_mocks(self) -> None:
        with tempfile.TemporaryDirectory(prefix="gwload-envup-test-") as tmp:
            reports = Path(tmp) / "reports"
            mock_calls: list[tuple[str, ...]] = []
            status_calls = {"n": 0}

            def fake_mock(*args: str):
                mock_calls.append(args)
                if args and args[0] == "status":
                    status_calls["n"] += 1
                    return {"up_count": 12 if status_calls["n"] == 1 else 0}
                if args and args[0] == "down":
                    return {"status": "down", "stopped_ports": list(lib.MOCK_PORTS),
                            "still_up_ports": []}
                if args and args[0] == "up":
                    return {"status": "up", "healthy_ports": 12, "expected_ports": 12,
                            "unhealthy_ports": []}
                return {"status": "reset"}

            def fake_ssh(host: str, command: str, input_text: str | None = None,
                         timeout: int = 60):
                if "pgrep -f" in command:
                    return 0, "", ""
                if "python3" in command:
                    return 0, "Python 3.12.0", ""
                if "curl" in command:
                    return 0, "curl 8.7.1", ""
                return 1, "", f"unexpected: {host} {command}"

            args = argparse.Namespace(env_file="")
            with mock.patch.dict(os.environ, {
                lib.TARGET_ENV: lib.TARGET_EXISTING_211,
                lib.APPROVAL_ENV: "1",
            }), mock.patch.object(campaign_ctl, "REPORTS_DIR", reports), \
                    mock.patch.object(campaign_ctl, "mock_pool", side_effect=fake_mock), \
                    mock.patch.object(campaign_ctl, "ssh_run", side_effect=fake_ssh), \
                    mock.patch.object(campaign_ctl, "discover_existing_gateway_url",
                                      return_value="http://192.168.31.211:8781"), \
                    mock.patch.object(campaign_ctl, "read_existing_admin_password",
                                      return_value="fake-password"), \
                    mock.patch.object(campaign_ctl, "login_admin_token",
                                      return_value="fake-token"), \
                    mock.patch.object(campaign_ctl, "existing_schema_check",
                                      return_value=(True, "schema objects 20/20")), \
                    contextlib.redirect_stdout(io.StringIO()):
                rc = campaign_ctl.action_env_up(args)
            self.assertEqual(rc, 0)
            self.assertIn(("down",), mock_calls)
            self.assertEqual(mock_calls.count(("up",)), 1)
            evidence = json.loads((reports / "env-up.json").read_text(encoding="utf-8"))
            self.assertEqual(evidence["stale_mock_cleanup"]["initial_up_count"], 12)
            self.assertEqual(len(evidence["stale_mock_cleanup"]["stopped_ports"]), 12)

    def test_existing_env_up_refuses_reclaim_while_runner_active(self) -> None:
        with tempfile.TemporaryDirectory(prefix="gwload-envup-test-") as tmp:
            reports = Path(tmp) / "reports"
            mock_calls: list[tuple[str, ...]] = []

            def fake_mock(*args: str):
                mock_calls.append(args)
                return {"up_count": 12}

            def fake_ssh(host: str, command: str, input_text: str | None = None,
                         timeout: int = 60):
                if "pgrep -f" in command:
                    return 0, "32123 python3 load_runner.py --scenario healthy\n", ""
                if "python3" in command:
                    return 0, "Python 3.12.0", ""
                if "curl" in command:
                    return 0, "curl 8.7.1", ""
                return 1, "", f"unexpected: {host} {command}"

            args = argparse.Namespace(env_file="")
            with mock.patch.dict(os.environ, {
                lib.TARGET_ENV: lib.TARGET_EXISTING_211,
                lib.APPROVAL_ENV: "1",
            }), mock.patch.object(campaign_ctl, "REPORTS_DIR", reports), \
                    mock.patch.object(campaign_ctl, "mock_pool", side_effect=fake_mock), \
                    mock.patch.object(campaign_ctl, "ssh_run", side_effect=fake_ssh), \
                    mock.patch.object(campaign_ctl, "discover_existing_gateway_url",
                                      return_value="http://192.168.31.211:8781"), \
                    mock.patch.object(campaign_ctl, "read_existing_admin_password",
                                      return_value="fake-password"), \
                    mock.patch.object(campaign_ctl, "login_admin_token",
                                      return_value="fake-token"), \
                    mock.patch.object(campaign_ctl, "existing_schema_check",
                                      return_value=(True, "schema objects 20/20")):
                with self.assertRaisesRegex(lib.CampaignGuardError, "active load_runner"):
                    campaign_ctl.action_env_up(args)
            self.assertNotIn(("down",), mock_calls)
            self.assertNotIn(("up",), mock_calls)

    def test_existing_env_up_rejects_unowned_mock_occupancy(self) -> None:
        with tempfile.TemporaryDirectory(prefix="gwload-envup-test-") as tmp:
            reports = Path(tmp) / "reports"
            mock_calls: list[tuple[str, ...]] = []

            def fake_mock(*args: str):
                mock_calls.append(args)
                if args and args[0] == "status":
                    return {"up_count": 12}
                if args and args[0] == "down":
                    return {"status": "down", "stopped_ports": [], "still_up_ports": []}
                return {}

            def fake_ssh(host: str, command: str, input_text: str | None = None,
                         timeout: int = 60):
                if "pgrep -f" in command:
                    return 0, "", ""
                if "python3" in command:
                    return 0, "Python 3.12.0", ""
                if "curl" in command:
                    return 0, "curl 8.7.1", ""
                return 1, "", f"unexpected: {host} {command}"

            args = argparse.Namespace(env_file="")
            with mock.patch.dict(os.environ, {
                lib.TARGET_ENV: lib.TARGET_EXISTING_211,
                lib.APPROVAL_ENV: "1",
            }), mock.patch.object(campaign_ctl, "REPORTS_DIR", reports), \
                    mock.patch.object(campaign_ctl, "mock_pool", side_effect=fake_mock), \
                    mock.patch.object(campaign_ctl, "ssh_run", side_effect=fake_ssh), \
                    mock.patch.object(campaign_ctl, "discover_existing_gateway_url",
                                      return_value="http://192.168.31.211:8781"), \
                    mock.patch.object(campaign_ctl, "read_existing_admin_password",
                                      return_value="fake-password"), \
                    mock.patch.object(campaign_ctl, "login_admin_token",
                                      return_value="fake-token"), \
                    mock.patch.object(campaign_ctl, "existing_schema_check",
                                      return_value=(True, "schema objects 20/20")):
                with self.assertRaisesRegex(lib.CampaignGuardError, "non-campaign processes"):
                    campaign_ctl.action_env_up(args)
            self.assertNotIn(("up",), mock_calls)

    def test_cleanup_environment_mock_degraded_sets_rc(self) -> None:
        def fake_ssh(host: str, command: str, input_text: str | None = None,
                     timeout: int = 60):
            return 0, "", ""

        def fake_mock(*args: str):
            return {"status": "degraded", "stopped_ports": [],
                    "still_up_ports": [lib.MOCK_PORTS[0]]}

        with mock.patch.dict(os.environ, {lib.TARGET_ENV: lib.TARGET_EXISTING_211}), \
                mock.patch.object(campaign_ctl, "ssh_run", side_effect=fake_ssh), \
                mock.patch.object(campaign_ctl, "mock_pool", side_effect=fake_mock):
            rc, result = campaign_ctl.cleanup_environment(argparse.Namespace(volumes=False))
        self.assertEqual(rc, 1)
        self.assertEqual(result["mock"]["status"], "degraded")

    def test_run_archives_summary_and_flags_slot_switch(self) -> None:
        with tempfile.TemporaryDirectory(prefix="gwload-run-test-") as tmp:
            reports = Path(tmp) / "reports"
            rounds = reports / "rounds"

            def fake_mock(*args: str):
                if args and args[0] == "snapshot":
                    return {"ports": {"19080": {"metrics": {"counters": {
                        "requests_total": 1, "requests_success": 0, "requests_error": 1,
                    }}}}}
                return {}

            def fake_ssh(host: str, command: str, input_text: str | None = None,
                         timeout: int = 60):
                scenario = command.split("--scenario ")[1].split()[0]
                return 1, json.dumps({
                    "total": 3, "ok": 0, "fail": 3, "exit_code": 1, "scenario": scenario,
                    "error_classes": {"network_error": 3},
                }), ""

            discovered = iter([
                "http://192.168.31.211:8781",
                "http://192.168.31.211:8784",
            ])
            args = argparse.Namespace(mode="smoke")
            with mock.patch.dict(os.environ, {
                lib.TARGET_ENV: lib.TARGET_EXISTING_211,
                lib.APPROVAL_ENV: "1",
                campaign_ctl.RESOURCE_SAMPLING_ENV: "0",
            }), mock.patch.object(campaign_ctl, "REPORTS_DIR", reports), \
                    mock.patch.object(campaign_ctl, "ROUNDS_DIR", rounds), \
                    mock.patch.object(campaign_ctl, "read_keys_from_client", return_value="[]"), \
                    mock.patch.object(campaign_ctl, "copy_runner_to_client", return_value=None), \
                    mock.patch.object(campaign_ctl, "mock_pool", side_effect=fake_mock), \
                    mock.patch.object(campaign_ctl, "ssh_run", side_effect=fake_ssh), \
                    mock.patch.object(campaign_ctl, "discover_existing_gateway_url",
                                      side_effect=lambda: next(discovered)), \
                    contextlib.redirect_stdout(io.StringIO()):
                rc = campaign_ctl.action_run(args)
            self.assertEqual(rc, 1)
            summary = json.loads((reports / "run-summary.json").read_text(encoding="utf-8"))
            step = summary["steps"][0]
            self.assertTrue(step["slot_switched"])
            self.assertEqual(step["failure_class"], "infra_slot_switch")
            self.assertEqual(step["gateway_url"], "http://192.168.31.211:8781")
            self.assertEqual(step["gateway_url_after"], "http://192.168.31.211:8784")
            run_id = summary["run_id"]
            archive = reports / "runs" / run_id / "run-summary.json"
            self.assertTrue(archive.exists())
            self.assertEqual(json.loads(archive.read_text(encoding="utf-8"))["status"], "FAIL")
            progress = json.loads((reports / "run-progress.json").read_text(encoding="utf-8"))
            self.assertEqual(progress["status"], "FAIL")
            self.assertTrue(progress["finished"])
            self.assertFalse((reports / "run-summary.partial.json").exists())

    def test_run_recovers_remote_summary_after_ssh_exception(self) -> None:
        with tempfile.TemporaryDirectory(prefix="gwload-run-test-") as tmp:
            reports = Path(tmp) / "reports"
            rounds = reports / "rounds"

            fake_mock, _modes = make_stateful_mock(total=5, success=5)

            def fake_ssh(host: str, command: str, input_text: str | None = None,
                         timeout: int = 60):
                if command.startswith("cat "):
                    return 0, json.dumps({
                        "total": 5, "ok": 5, "fail": 0, "exit_code": 0,
                    }, indent=2), ""
                if "load_runner.py" in command:
                    raise RuntimeError("ssh channel closed mid-step")
                return 1, "", f"unexpected: {host} {command}"

            args = argparse.Namespace(mode="smoke")
            with mock.patch.dict(os.environ, {
                lib.TARGET_ENV: lib.TARGET_EXISTING_211,
                lib.APPROVAL_ENV: "1",
                campaign_ctl.RESOURCE_SAMPLING_ENV: "0",
            }), mock.patch.object(campaign_ctl, "REPORTS_DIR", reports), \
                    mock.patch.object(campaign_ctl, "ROUNDS_DIR", rounds), \
                    mock.patch.object(campaign_ctl, "read_keys_from_client", return_value="[]"), \
                    mock.patch.object(campaign_ctl, "copy_runner_to_client", return_value=None), \
                    mock.patch.object(campaign_ctl, "mock_pool", side_effect=fake_mock), \
                    mock.patch.object(campaign_ctl, "ssh_run", side_effect=fake_ssh), \
                    mock.patch.object(campaign_ctl, "discover_existing_gateway_url",
                                      return_value="http://192.168.31.211:8783"), \
                    contextlib.redirect_stdout(io.StringIO()):
                rc = campaign_ctl.action_run(args)
            self.assertEqual(rc, 0)
            summary = json.loads((reports / "run-summary.json").read_text(encoding="utf-8"))
            self.assertEqual(summary["status"], "PASS")
            self.assertEqual(len(summary["steps"]), 3)
            for step in summary["steps"]:
                self.assertIn("invocation_error", step)
                self.assertEqual(step["summary"]["total"], 5)
                self.assertEqual(step["status"], "PASS")

    def test_classify_pipeline_failure_matrix(self) -> None:
        self.assertEqual(campaign_ctl.classify_pipeline_failure(0, None, False),
                         ("PASS", False))
        self.assertEqual(
            campaign_ctl.classify_pipeline_failure(
                1, {"status": "FAIL", "steps": [{"infra_error": "mock timeout"}]}, True),
            ("INFRA_RETRYABLE", True),
        )
        self.assertEqual(
            campaign_ctl.classify_pipeline_failure(
                1, {"status": "FAIL", "steps": [{"failure_class": "infra_slot_switch"}]}, True),
            ("INFRA_RETRYABLE", True),
        )
        self.assertEqual(
            campaign_ctl.classify_pipeline_failure(
                1, {"status": "FAIL", "steps": [{"summary": {"error_classes": {"gateway_5xx": 1}}}]}, True),
            ("TRAFFIC_FAIL", False),
        )
        self.assertEqual(
            campaign_ctl.classify_pipeline_failure(1, {"status": "PASS", "steps": []}, True),
            ("CLEANUP_RETRYABLE", True),
        )
        self.assertEqual(campaign_ctl.classify_pipeline_failure(2, None, False),
                         ("GUARD_FAIL", False))
        self.assertEqual(campaign_ctl.classify_pipeline_failure(3, None, False),
                         ("UNKNOWN", False))
        self.assertEqual(campaign_ctl.classify_pipeline_failure(1, None, False),
                         ("INFRA_RETRYABLE", True))

    def test_pipeline_retries_infra_then_runs_full(self) -> None:
        with tempfile.TemporaryDirectory(prefix="gwload-pipeline-test-") as tmp:
            reports = Path(tmp)
            calls: list[str] = []

            def fake_ci(args: argparse.Namespace) -> int:
                calls.append(args.mode)
                index = len(calls)
                if args.mode == "smoke" and calls.count("smoke") == 1:
                    summary = {
                        "run_id": "r" * index,
                        "status": "FAIL",
                        "steps": [{"step_id": "00-L1-healthy", "infra_error": "mock timeout"}],
                    }
                    (reports / "run-summary.json").write_text(
                        json.dumps(summary), encoding="utf-8")
                    return 1
                summary = {"run_id": "r" * index, "status": "PASS", "steps": []}
                (reports / "run-summary.json").write_text(
                    json.dumps(summary), encoding="utf-8")
                return 0

            args = argparse.Namespace(
                env_file="", smoke_attempts=2, full_attempts=1,
                retry_backoff_seconds=0.0,
            )
            with mock.patch.dict(os.environ, {lib.APPROVAL_ENV: "1"}), \
                    mock.patch.object(campaign_ctl, "REPORTS_DIR", reports), \
                    mock.patch.object(campaign_ctl, "action_ci", side_effect=fake_ci), \
                    mock.patch.object(campaign_ctl.time, "sleep"), \
                    contextlib.redirect_stdout(io.StringIO()):
                rc = campaign_ctl.action_pipeline(args)
            self.assertEqual(rc, 0)
            self.assertEqual(calls, ["smoke", "smoke", "full"])
            result = json.loads((reports / "pipeline-summary.json").read_text(encoding="utf-8"))
            self.assertEqual(result["status"], "PASS")
            self.assertEqual(result["stages"]["smoke"]["attempts"], 2)
            self.assertEqual(result["stages"]["full"]["attempts"], 1)
            self.assertEqual(result["attempts"][0]["classification"], "INFRA_RETRYABLE")

    def test_pipeline_does_not_retry_traffic_failure(self) -> None:
        with tempfile.TemporaryDirectory(prefix="gwload-pipeline-test-") as tmp:
            reports = Path(tmp)
            calls: list[str] = []

            def fake_ci(args: argparse.Namespace) -> int:
                calls.append(args.mode)
                summary = {
                    "run_id": "traffic-fail-run",
                    "status": "FAIL",
                    "steps": [{"step_id": "00-L1-healthy",
                               "summary": {"error_classes": {"gateway_5xx": 1}}}],
                }
                (reports / "run-summary.json").write_text(
                    json.dumps(summary), encoding="utf-8")
                return 1

            args = argparse.Namespace(
                env_file="", smoke_attempts=3, full_attempts=3,
                retry_backoff_seconds=0.0,
            )
            with mock.patch.dict(os.environ, {lib.APPROVAL_ENV: "1"}), \
                    mock.patch.object(campaign_ctl, "REPORTS_DIR", reports), \
                    mock.patch.object(campaign_ctl, "action_ci", side_effect=fake_ci), \
                    mock.patch.object(campaign_ctl.time, "sleep"), \
                    contextlib.redirect_stdout(io.StringIO()):
                rc = campaign_ctl.action_pipeline(args)
            self.assertEqual(rc, 1)
            self.assertEqual(calls, ["smoke"])
            result = json.loads((reports / "pipeline-summary.json").read_text(encoding="utf-8"))
            self.assertEqual(result["status"], "FAIL")
            self.assertEqual(result["attempts"][0]["classification"], "TRAFFIC_FAIL")
            self.assertNotIn("full", result["stages"])

    def test_report_full_mode_phase_matrix_and_failure_details(self) -> None:
        with tempfile.TemporaryDirectory(prefix="gwload-report-test-") as tmp:
            reports = Path(tmp)
            (reports / "run-summary.json").write_text(json.dumps({
                "campaign_id": lib.CAMPAIGN_ID,
                "target": lib.TARGET_EXISTING_211,
                "mode": "full",
                "run_id": "full-fail-run",
                "status": "FAIL",
                "runner_totals": {"total": 3, "ok": 3, "fail": 0},
                "mock_totals": {"requests_total": 3, "requests_success": 3, "requests_error": 0},
                "steps": [
                    {"step_id": "00-L1-healthy", "phase": "L1", "scenario": "healthy",
                     "clients": 20, "duration_seconds": 600, "status": "PASS",
                     "summary": {"total": 3, "ok_rate": 1.0, "p95_ms": 1, "p99_ms": 2,
                                 "error_classes": {}}},
                    {"step_id": "01-L2-healthy", "phase": "L2", "scenario": "healthy",
                     "clients": 20, "duration_seconds": 600, "status": "FAIL",
                     "infra_error": "active 211 gateway slot changed during step",
                     "failure_class": "infra_slot_switch",
                     "summary": {"total": 0, "exit_code": 1, "error_classes": {}}},
                ],
            }), encoding="utf-8")
            with mock.patch.object(campaign_ctl, "REPORTS_DIR", reports):
                rc = campaign_ctl.action_report(mock.Mock())
            self.assertEqual(rc, 1)
            text = (reports / "campaign-summary.md").read_text(encoding="utf-8")
            self.assertIn("## L1–L7 阶段判定", text)
            self.assertIn("| L1 | PASS |", text)
            self.assertIn("| L2 | FAIL |", text)
            self.assertIn("| L3 | NOT_EXECUTED |", text)
            self.assertIn("| L7 | NOT_EXECUTED |", text)
            self.assertIn("## 步骤失败/中断详情", text)
            self.assertIn("slot changed", text)
            self.assertIn("UNKNOWN=11", text)
            self.assertTrue((reports / "runs" / "full-fail-run" / "campaign-summary.md").exists())


if __name__ == "__main__":
    unittest.main(verbosity=2)
