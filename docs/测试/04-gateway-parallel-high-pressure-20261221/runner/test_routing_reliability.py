#!/usr/bin/env python3
"""Offline unit tests for routing_reliability.py / routing_reliability_agent.py.

No network, SSH, mock, gateway or database access is performed.
"""
from __future__ import annotations

import contextlib
import io
import json
import os
import sys
import unittest
from pathlib import Path

RUNNER_DIR = Path(__file__).resolve().parent
if str(RUNNER_DIR) not in sys.path:
    sys.path.insert(0, str(RUNNER_DIR))

import campaign_ctl as ctl  # noqa: E402
import campaign_lib as lib  # noqa: E402
import routing_reliability as rr  # noqa: E402
import routing_reliability_agent as agent  # noqa: E402


def _record(session, seq, ok=True, err="", req=None, latency=10.0):
    return {
        "ok": ok,
        "error_class": "ok" if ok else err,
        "session_hash": session,
        "session_id": session,
        "seq": seq,
        "server_request_id": req or f"{seq:032x}",
        "latency_ms": latency,
    }


class PureHelperTests(unittest.TestCase):
    def test_normalize_request_id_uuid_and_hex(self):
        self.assertEqual(
            rr.normalize_request_id("60d71fa2-07c6-0787-aa36-4db1ca655e77"),
            "60d71fa207c60787aa364db1ca655e77",
        )
        self.assertEqual(
            rr.normalize_request_id("60D71FA207C60787AA364DB1CA655E77"),
            "60d71fa207c60787aa364db1ca655e77",
        )
        self.assertEqual(rr.normalize_request_id(""), "")

    def test_parse_db_rows(self):
        out = "\n".join(
            [
                "60d71fa2-07c6-0787-aa36-4db1ca655e77|99563|t|ok|",
                "381e0d5d6d051ac411d2920cea55a403|99564|f|transient|http_5xx",
                "garbage-line",
                "abc|not-int|t||",
            ]
        )
        rows = rr.parse_db_rows(out)
        self.assertEqual(len(rows), 2)
        row = rows["60d71fa207c60787aa364db1ca655e77"]
        self.assertEqual(row["chosen_credential_id"], 99563)
        self.assertTrue(row["success"])
        self.assertEqual(row["error_class"], "ok")
        row2 = rows["381e0d5d6d051ac411d2920cea55a403"]
        self.assertEqual(row2["chosen_credential_id"], 99564)
        self.assertFalse(row2["success"])
        self.assertEqual(row2["failure_detail_code"], "http_5xx")

    def test_summarize_records(self):
        recs = [
            _record("s1", 1, latency=10),
            _record("s1", 2, latency=20),
            _record("s2", 1, ok=False, err="timeout", latency=30),
            _record("s2", 2, ok=False, err="gateway_5xx", latency=40),
        ]
        s = rr.summarize_records(recs)
        self.assertEqual(s["total"], 4)
        self.assertEqual(s["ok"], 2)
        self.assertEqual(s["failed"], 2)
        self.assertEqual(s["ok_rate"], 0.5)
        self.assertEqual(s["error_classes"], {"timeout": 1, "gateway_5xx": 1})
        self.assertEqual(s["max_ms"], 40.0)

    def test_session_trajectories_and_warmup(self):
        recs = [
            _record("s1", 1, req="aa" * 16),
            _record("s1", 2, req="ab" * 16),
            _record("s1", 3, req="ac" * 16),
            _record("s2", 1, req="ba" * 16),
            _record("s2", 2, req="bb" * 16),
            _record("s3", 1, req="ca" * 16),
            _record("s4", 1, ok=False, err="timeout", req="da" * 16),
        ]
        decisions = {
            "aa" * 16: {"chosen_credential_id": 99563},
            "ab" * 16: {"chosen_credential_id": 99563},
            "ac" * 16: {"chosen_credential_id": 99563},
            "ba" * 16: {"chosen_credential_id": 99564},
            "bb" * 16: {"chosen_credential_id": 99565},  # drift -> unstable
            "ca" * 16: {"chosen_credential_id": 99564},
        }
        traj = rr.session_trajectories(recs, decisions)
        self.assertEqual([r["chosen_credential_id"] for r in traj["s1"]], [99563, 99563, 99563])
        self.assertEqual(len(traj["s2"]), 2)
        warm = rr.analyze_warmup(recs, decisions)
        self.assertEqual(warm["ok_total"], 6)
        self.assertEqual(warm["matched_ok"], 6)
        self.assertEqual(warm["db_coverage"], 1.0)
        self.assertEqual(warm["pinned"]["s1"], 99563)
        self.assertEqual(warm["pinned"]["s3"], 99564)
        self.assertEqual(warm["multi_sessions"], 2)  # s1 stable, s2 drift
        self.assertEqual(warm["stable_sessions"], 1)
        self.assertEqual(warm["sticky_stable_rate"], 0.5)
        self.assertEqual(sorted(warm["cred_sessions"][99563]), ["s1"])
        self.assertEqual(sorted(warm["cred_sessions"][99564]), ["s2", "s3"])

    def test_select_target_cred_tie_and_majority(self):
        self.assertIsNone(rr.select_target_cred({}))
        self.assertEqual(rr.select_target_cred({99564: ["a"], 99563: ["b"]}), 99563)
        self.assertEqual(rr.select_target_cred({99564: ["a"], 99563: ["b", "c"]}), 99563)

    def test_select_target_cred_rotates_with_exclude(self):
        creds = {99564: ["a"], 99563: ["b", "c"]}
        self.assertEqual(rr.select_target_cred(creds, exclude={99563}), 99564)
        # Every candidate used -> fall back to the full set (never None).
        self.assertEqual(rr.select_target_cred(creds, exclude={99563, 99564}), 99563)
        self.assertEqual(rr.select_target_cred(creds, exclude=set()), 99563)

    def test_session_prefix_for_scenario_isolated_and_sanitized(self):
        p2 = rr.session_prefix_for_scenario("R-02-transient-500")
        p3 = rr.session_prefix_for_scenario("R-03-slow")
        self.assertEqual(p2, "rr-R-02-transient-500")
        self.assertNotEqual(p2, p3)
        self.assertEqual(rr.session_prefix_for_scenario("a b/c"), "rr-a-b-c")
        self.assertEqual(rr.session_prefix_for_scenario(""), "rr-scenario")

    def test_count_failover_requests_only_affected_ok_non_fault_cred(self):
        port_by_cred = {99563: 19080, 99564: 19081}
        recs = [
            _record("s1", 1, req="aa" * 16),  # affected, served by sibling -> count
            _record("s1", 2, req="ab" * 16),  # affected, served by fault cred -> no
            _record("s2", 3, req="ac" * 16),  # unaffected session -> no
            _record("s1", 4, ok=False, err="gateway_5xx", req="ad" * 16),  # failed -> no
            _record("s1", 5, req="ae" * 16),  # no decision row -> no
        ]
        decisions = {
            "aa" * 16: {"chosen_credential_id": 99564},
            "ab" * 16: {"chosen_credential_id": 99563},
            "ac" * 16: {"chosen_credential_id": 99564},
        }
        n = rr.count_failover_requests(
            recs, decisions, ["s1"], {"s1": 99563}, port_by_cred, [19080]
        )
        self.assertEqual(n, 1)
        self.assertEqual(
            rr.count_failover_requests(recs, decisions, [], {"s1": 99563}, port_by_cred, [19080]),
            0,
        )

    def test_affected_sessions_for_ports_maps_cred_to_port(self):
        # port_by_cred is credential_id -> mock port; fault_ports are ports.
        port_by_cred = {99563: 19080, 99564: 19081, 99569: 19086, 99570: 19087, 99573: 19090}
        cred_sessions = {
            99563: ["a", "b"],
            99569: ["c"],
            99570: ["d", "e"],
            99573: ["f"],
            99564: ["healthy"],
        }
        affected = rr.affected_sessions_for_ports(
            cred_sessions, port_by_cred, [19080, 19086, 19087, 19090]
        )
        self.assertEqual(sorted(affected), ["a", "b", "c", "d", "e", "f"])
        self.assertNotIn("healthy", affected)
        # Regression: looking up by port returned None -> empty affected set.
        self.assertEqual(rr.affected_sessions_for_ports(cred_sessions, port_by_cred, []), [])
        self.assertEqual(
            rr.affected_sessions_for_ports(cred_sessions, port_by_cred, [19099]), []
        )

    def test_compute_mock_delta(self):
        before = {str(p): {"requests_total": 5} for p in lib.MOCK_PORTS}
        after = {str(p): {"requests_total": 5} for p in lib.MOCK_PORTS}
        after["19080"]["requests_total"] = 9
        delta = rr.compute_mock_delta(before, after)
        self.assertEqual(delta["19080"], 4)
        self.assertEqual(delta["19081"], 0)

    def test_compute_mock_error_delta(self):
        before = {str(p): {"requests_error": 2} for p in lib.MOCK_PORTS}
        after = {str(p): {"requests_error": 2} for p in lib.MOCK_PORTS}
        after["19080"]["requests_error"] = 17
        delta = rr.compute_mock_error_delta(before, after)
        self.assertEqual(delta["19080"], 15)
        self.assertEqual(delta["19081"], 0)

    def test_judge_fault_attempts_scale_with_affected_requests(self):
        stats = rr.summarize_records([_record("s", 1), _record("s", 2)])
        checks = rr.judge_fault(
            stats,
            {"19080": 100},
            [19080],
            min_ok_rate=0.99,
            allow_error_classes=[],
            max_fault_port_requests=None,
            max_latency_ms=None,
            check_siblings=True,
            affected_requests=94,
            max_attempts_per_affected=1.5,
            fault_port_errors=7,
            min_fault_port_errors=1,
        )
        by_name = {c["name"]: c for c in checks}
        self.assertEqual(by_name["fault_port_attempts_bounded"]["status"], "PASS")
        self.assertIn("max_allowed=141", by_name["fault_port_attempts_bounded"]["detail"])
        self.assertEqual(by_name["fault_injection_observed"]["status"], "PASS")
        # Over-bound and zero injected errors both fail.
        bad = rr.judge_fault(
            stats,
            {"19080": 200},
            [19080],
            min_ok_rate=0.99,
            allow_error_classes=[],
            max_fault_port_requests=None,
            max_latency_ms=None,
            check_siblings=True,
            affected_requests=94,
            max_attempts_per_affected=1.5,
            fault_port_errors=0,
            min_fault_port_errors=1,
        )
        bad_by_name = {c["name"]: c for c in bad}
        self.assertEqual(bad_by_name["fault_port_attempts_bounded"]["status"], "FAIL")
        self.assertEqual(bad_by_name["fault_injection_observed"]["status"], "FAIL")
        # Zero affected requests cannot pass the dynamic bound.
        zero = rr.judge_fault(
            stats,
            {"19080": 0},
            [19080],
            min_ok_rate=0.99,
            allow_error_classes=[],
            max_fault_port_requests=None,
            max_latency_ms=None,
            check_siblings=False,
            affected_requests=0,
            max_attempts_per_affected=1.5,
        )
        self.assertEqual(
            {c["name"]: c for c in zero}["fault_port_attempts_bounded"]["status"],
            "FAIL",
        )

    def test_switchback_ratio(self):
        traj = {
            "s1": [{"chosen_credential_id": 99564}],
            "s2": [{"chosen_credential_id": 99563}],
        }
        pinned = {"s1": 99563, "s2": 99563, "s3": 99563}
        ratio = rr.switchback_ratio(traj, pinned, ["s1", "s2", "s3"])
        self.assertEqual(ratio["matched"], 1)
        self.assertEqual(ratio["total"], 3)
        self.assertEqual(ratio["rate"], 0.3333)
        self.assertIsNone(ratio["detail"]["s3"]["latest"])

    def test_judge_common_and_fault(self):
        stats = rr.summarize_records([_record("s", 1), _record("s", 2, ok=False, err="timeout", latency=200.0)])
        checks = rr.judge_common(stats, min_ok_rate=0.9, allow_error_classes=[], max_latency_ms=100)
        by_name = {c["name"]: c for c in checks}
        self.assertEqual(by_name["ok_rate"]["status"], "FAIL")
        self.assertEqual(by_name["unexplained_errors"]["status"], "FAIL")
        self.assertEqual(by_name["bounded_latency"]["status"], "FAIL")
        checks2 = rr.judge_fault(
            stats,
            {"19080": 2, "19081": 10, "19082": 0},
            [19080],
            min_ok_rate=0.5,
            allow_error_classes=["timeout"],
            max_fault_port_requests=5,
            max_latency_ms=None,
            check_siblings=True,
        )
        m = {c["name"]: c for c in checks2}
        self.assertEqual(m["ok_rate"]["status"], "PASS")
        self.assertEqual(m["unexplained_errors"]["status"], "PASS")
        self.assertEqual(m["fault_port_attempts_bounded"]["status"], "PASS")
        self.assertEqual(m["sibling_nodes_serving"]["status"], "PASS")
        checks3 = rr.judge_fault(
            stats,
            {"19080": 50},
            [19080],
            min_ok_rate=0.5,
            allow_error_classes=["timeout"],
            max_fault_port_requests=5,
            max_latency_ms=None,
            check_siblings=True,
        )
        m3 = {c["name"]: c for c in checks3}
        self.assertEqual(m3["fault_port_attempts_bounded"]["status"], "FAIL")
        self.assertEqual(m3["sibling_nodes_serving"]["status"], "FAIL")

    def test_judge_common_max_ok_rate_ceiling(self):
        all_bad = rr.summarize_records(
            [_record("s", 1, ok=False, err="gateway_5xx"), _record("s", 2, ok=False, err="gateway_5xx")]
        )
        checks = rr.judge_common(
            all_bad,
            min_ok_rate=0.0,
            allow_error_classes=["gateway_5xx"],
            max_ok_rate=0.0,
        )
        m = {c["name"]: c for c in checks}
        self.assertEqual(m["ok_rate"]["status"], "PASS")
        self.assertEqual(m["ok_rate_ceiling"]["status"], "PASS")
        # Any success under an all-down fault proves the fault was not total.
        some_ok = rr.summarize_records([_record("s", 1), _record("s", 2)])
        checks2 = rr.judge_common(
            some_ok, min_ok_rate=0.0, allow_error_classes=[], max_ok_rate=0.0
        )
        self.assertEqual({c["name"]: c for c in checks2}["ok_rate_ceiling"]["status"], "FAIL")

    def test_judge_fault_observability_checks(self):
        stats = rr.summarize_records([_record("s", 1), _record("s", 2)])
        good = rr.judge_fault(
            stats,
            {"19080": 3, "19081": 10},
            [19080],
            min_ok_rate=0.99,
            allow_error_classes=[],
            max_fault_port_requests=None,
            max_latency_ms=None,
            check_siblings=True,
            min_fault_port_requests=1,
            min_each_fault_port_requests=1,
            fault_port_errors=2,
            min_fault_port_errors=1,
            fault_port_error_deltas={"19080": 2},
            min_each_fault_port_errors=1,
            failover_requests=4,
        )
        m = {c["name"]: c for c in good}
        for name in (
            "fault_port_requests_observed",
            "fault_ports_all_touched",
            "fault_injection_observed",
            "fault_port_errors_all_ports",
            "failover_observed",
        ):
            self.assertEqual(m[name]["status"], "PASS", name)
        # Zero injection / no real failover on affected sessions must FAIL.
        bad = rr.judge_fault(
            stats,
            {"19080": 0, "19081": 10},
            [19080],
            min_ok_rate=0.99,
            allow_error_classes=[],
            max_fault_port_requests=None,
            max_latency_ms=None,
            check_siblings=True,
            min_fault_port_requests=1,
            min_each_fault_port_requests=1,
            fault_port_errors=0,
            min_fault_port_errors=1,
            fault_port_error_deltas={"19080": 0},
            min_each_fault_port_errors=1,
            failover_requests=0,
        )
        mb = {c["name"]: c for c in bad}
        for name in (
            "fault_port_requests_observed",
            "fault_ports_all_touched",
            "fault_injection_observed",
            "fault_port_errors_all_ports",
            "failover_observed",
        ):
            self.assertEqual(mb[name]["status"], "FAIL", name)
        # failover_observed is skipped for all-down (check_siblings=False).
        all_down = rr.judge_fault(
            stats,
            {"19080": 3},
            [19080],
            min_ok_rate=0.99,
            allow_error_classes=[],
            max_fault_port_requests=None,
            max_latency_ms=None,
            check_siblings=False,
            failover_requests=0,
        )
        self.assertNotIn("failover_observed", {c["name"] for c in all_down})

    def test_judge_warmup_unknown_without_db(self):
        stats = rr.summarize_records([_record("s1", 1), _record("s1", 2)])
        warm = rr.analyze_warmup([_record("s1", 1), _record("s1", 2)], {})
        checks = rr.judge_warmup(stats, warm, min_ok_rate=0.99)
        names = {c["name"]: c for c in checks}
        self.assertEqual(names["sticky_baseline"]["status"], "UNKNOWN")
        self.assertEqual(rr.aggregate_status(checks), "UNKNOWN")
        self.assertEqual(rr.aggregate_status([{"status": "PASS"}]), "PASS")
        self.assertEqual(rr.aggregate_status([{"status": "UNKNOWN"}, {"status": "PASS"}]), "UNKNOWN")
        self.assertEqual(rr.aggregate_status([{"status": "UNKNOWN"}, {"status": "FAIL"}]), "FAIL")

    def test_judge_recovery(self):
        stats = rr.summarize_records([_record("s1", 1)])
        checks = rr.judge_recovery(
            stats,
            {"matched": 4, "total": 5, "rate": 0.8, "detail": {}},
            min_ok_rate=0.99,
            allow_error_classes=[],
            min_switchback_rate=0.8,
        )
        m = {c["name"]: c for c in checks}
        self.assertEqual(m["switchback"]["status"], "PASS")
        checks2 = rr.judge_recovery(
            stats,
            {"matched": 0, "total": 0, "rate": 0.0, "detail": {}},
            min_ok_rate=0.99,
            allow_error_classes=[],
            min_switchback_rate=0.8,
        )
        self.assertEqual({c["name"]: c for c in checks2}["switchback"]["status"], "UNKNOWN")
        # R-10 recovery transition (run 20261229T004338-13655): 1378 ok + 8
        # upstream_blocked in recovery-1 (ok_rate 0.9942). The allowed-class
        # fix lets it pass; without the allowed classes the same stats fail
        # unexplained_errors (the recorded R-10 FAIL), and a recovery whose
        # ok_rate is genuinely below 0.9 still fails ok_rate.
        transition = rr.summarize_records(
            [_record("s1", i) for i in range(1, 1379)]
            + [
                _record("s1", 2000 + i, ok=False, err="upstream_blocked")
                for i in range(8)
            ]
        )
        ratio = {"matched": 12, "total": 12, "rate": 1.0, "detail": {}}
        allowed = {
            c["name"]: c
            for c in rr.judge_recovery(
                transition,
                ratio,
                min_ok_rate=0.9,
                allow_error_classes=["gateway_5xx", "upstream_blocked"],
                min_switchback_rate=0.8,
            )
        }
        self.assertEqual(allowed["ok_rate"]["status"], "PASS")
        self.assertEqual(allowed["unexplained_errors"]["status"], "PASS")
        strict = {
            c["name"]: c
            for c in rr.judge_recovery(
                transition,
                ratio,
                min_ok_rate=0.9,
                allow_error_classes=[],
                min_switchback_rate=0.8,
            )
        }
        self.assertEqual(strict["unexplained_errors"]["status"], "FAIL")
        broken = rr.summarize_records(
            [_record("s1", i) for i in range(1, 90)]
            + [
                _record("s1", 2000 + i, ok=False, err="upstream_blocked")
                for i in range(11)
            ]
        )
        broken_checks = {
            c["name"]: c
            for c in rr.judge_recovery(
                broken,
                ratio,
                min_ok_rate=0.9,
                allow_error_classes=["gateway_5xx", "upstream_blocked"],
                min_switchback_rate=0.8,
            )
        }
        self.assertEqual(broken_checks["ok_rate"]["status"], "FAIL")


class ScenarioSpecTests(unittest.TestCase):
    def test_scenarios_complete(self):
        specs = rr.scenario_specs(heavy_clients=40, heavy_duration=300)
        expected = {
            "R-01-healthy",
            "R-02-transient-500",
            "R-03-slow",
            "R-04-rate-429",
            "R-05-concurrency-503",
            "R-06-quota-periodic-402",
            "R-07-quota-permanent-402",
            "R-08-auth-401",
            "R-09-network-refused",
            "R-10-all-down",
            "R-11-oscillation",
            "R-12-mixed-heavy",
        }
        self.assertEqual(set(specs), expected)
        self.assertEqual(specs["R-01-healthy"]["kind"], "healthy")
        self.assertEqual(specs["R-10-all-down"]["kind"], "all_down")
        self.assertEqual(specs["R-12-mixed-heavy"]["kind"], "mixed_heavy")
        self.assertEqual(specs["R-12-mixed-heavy"]["fault"]["clients"], 40)
        self.assertEqual(specs["R-12-mixed-heavy"]["fault"]["duration_seconds"], 300)
        self.assertEqual(
            sorted(specs["R-12-mixed-heavy"]["fault"]["port_profiles"]),
            ["19080", "19086", "19087", "19090"],
        )
        # R-12 fault attempts bound scales with affected traffic (R-05 convention),
        # not a fixed constant that ignores pinned sessions.
        self.assertIsNone(specs["R-12-mixed-heavy"]["fault"]["max_fault_port_requests"])
        self.assertEqual(
            specs["R-12-mixed-heavy"]["fault"]["max_fault_port_attempts_per_affected"],
            1.5,
        )
        # R-11 oscillation fault attempts bound also scales with affected traffic
        # (run 20261225T135453-22837 cycle 2: 41 attempts > fixed 40 though all
        # failovers succeeded).
        self.assertIsNone(specs["R-11-oscillation"]["fault"]["max_fault_port_requests"])
        self.assertEqual(
            specs["R-11-oscillation"]["fault"]["max_fault_port_attempts_per_affected"],
            1.5,
        )
        for sid, spec in specs.items():
            self.assertIn("warmup", spec, sid)
            self.assertIn("description", spec, sid)
            # 15s warmup only produced 1 request/session under an observed ~17s
            # gateway latency (run 20261225T135958-35578 -> sticky_stable
            # UNKNOWN). 30s gives >=2 rounds per session within timeout.
            self.assertGreaterEqual(spec["warmup"]["duration_seconds"], 30, sid)
            if spec["kind"] != "healthy":
                # Every fault scenario must prove the injection actually hit
                # the faulted mock port(s); v9 only asserted this for R-05.
                self.assertGreaterEqual(
                    spec["fault"].get("min_fault_port_requests", 0), 1, sid
                )
                if sid != "R-03-slow":
                    # slow mode returns 200 after sleeping (no requests_error)
                    self.assertGreaterEqual(
                        spec["fault"].get("min_fault_port_errors", 0), 1, sid
                    )
                self.assertGreaterEqual(
                    spec["recovery"]["max_wait_seconds"], 600, sid
                )

    def test_fault_injection_specs_tightened(self):
        specs = rr.scenario_specs()
        r10 = specs["R-10-all-down"]["fault"]
        self.assertEqual(r10["profile"]["mode"], "server_error")
        self.assertEqual(r10["profile"]["server_error_rate"], 1.0)
        self.assertEqual(r10["max_ok_rate"], 0.0)
        self.assertGreaterEqual(r10["min_fault_port_requests"], 1)
        self.assertGreaterEqual(r10["min_fault_port_errors"], 1)
        self.assertGreaterEqual(specs["R-10-all-down"]["recovery"]["max_wait_seconds"], 720)
        # Recovery of an all-down fault may still see transition errors until
        # opened breakers release (run 20261229T004338-13655); allowed classes
        # mirror the fault window and the ok-rate threshold is not relaxed.
        self.assertEqual(
            specs["R-10-all-down"]["recovery"]["allow_error_classes"],
            ["gateway_5xx", "upstream_blocked"],
        )
        self.assertEqual(specs["R-10-all-down"]["recovery"]["min_ok_rate"], 0.9)
        r3 = specs["R-03-slow"]["fault"]
        self.assertEqual(r3["profile"]["mode"], "slow")
        self.assertEqual(r3["profile"]["slow_latency_min_ms"], 5000)
        self.assertEqual(r3["profile"]["slow_latency_max_ms"], 30000)
        self.assertNotIn("latency_min_ms", r3["profile"])
        self.assertEqual(r3["max_fault_port_attempts_per_affected"], 1.5)
        r8 = specs["R-08-auth-401"]["recovery"]
        self.assertGreaterEqual(r8["max_wait_seconds"], 1500)
        r12 = specs["R-12-mixed-heavy"]["fault"]
        self.assertEqual(r12["min_each_fault_port_requests"], 1)
        self.assertEqual(r12["min_each_fault_port_errors"], 1)
        # Rotation state is isolated per scenario prefix.
        prefixes = {rr.session_prefix_for_scenario(sid) for sid in specs}
        self.assertEqual(len(prefixes), len(specs))

    def test_healthy_profile_resets_new_mock_fields(self):
        # set_profile is a partial update: healthy resets must explicitly write
        # the 2026-12-28 mock fields, or R-10's server_error_rate=1.0 leaks
        # into R-11/R-12 server_error faults (turning them from 50% to 100%).
        for profile in (rr.HEALTHY_PROFILE, ctl.HEALTHY_PROFILE):
            self.assertEqual(profile["server_error_rate"], 0.5)
            self.assertEqual(profile["slow_latency_min_ms"], 5000)
            self.assertEqual(profile["slow_latency_max_ms"], 30000)
        self.assertEqual(rr.HEALTHY_PROFILE["mode"], "healthy")
        specs = rr.scenario_specs()
        self.assertEqual(
            specs["R-10-all-down"]["fault"]["profile"]["server_error_rate"], 1.0
        )
        # R-11/R-12 omit server_error_rate and depend on the reset default.
        self.assertNotIn(
            "server_error_rate", specs["R-11-oscillation"]["fault"]["profile"]
        )
        for port_profile in specs["R-12-mixed-heavy"]["fault"]["port_profiles"].values():
            self.assertNotIn("server_error_rate", port_profile)

    def test_run_agent_phase_uses_scenario_scoped_session_prefix(self):
        import tempfile
        from unittest import mock

        cmds = []
        rec = _record("s1", 1)

        def fake_ssh(host, cmd, **kw):
            cmds.append(cmd)
            if "routing_reliability_agent.py" in cmd:
                return 0, json.dumps({"total": 1, "ok": 1}), ""
            if cmd.endswith("summary.json"):
                return 0, json.dumps({"total": 1, "ok": 1}), ""
            if cmd.endswith("requests.jsonl"):
                return 0, json.dumps(rec) + "\n", ""
            return 0, "", ""

        with tempfile.TemporaryDirectory() as td:
            runtime = {
                "run_id": "r1",
                "run_dir": Path(td),
                "gateway_url": "http://192.168.31.211:8781",
                "model": rr.DEFAULT_MODEL,
                "run_seed": 7,
                "keys_json": "[]",
            }
            with mock.patch.object(rr.ctl, "ssh_run", side_effect=fake_ssh), \
                    mock.patch.object(
                        rr,
                        "query_phase_decisions",
                        return_value={"rows": {}, "error": None},
                    ), \
                    mock.patch.object(rr.time, "sleep", lambda *_a: None):
                out = rr.run_agent_phase(
                    runtime,
                    "R-02-transient-500",
                    "fault",
                    clients=2,
                    duration_seconds=1,
                    timeout_seconds=5,
                )
        self.assertEqual(out["phase"], "fault")
        self.assertIn("--session-prefix rr-R-02-transient-500", cmds[0])

    def test_phase_effective_ports(self):
        specs = rr.scenario_specs()
        mixed = rr.phase_effective_ports(specs["R-12-mixed-heavy"]["fault"], [])
        self.assertEqual(sorted(mixed), [19080, 19086, 19087, 19090])
        self.assertEqual(mixed[19080]["mode"], "server_error")
        self.assertEqual(mixed[19090]["concurrency_overflow"], "reject")
        single = rr.phase_effective_ports(specs["R-02-transient-500"]["fault"], [19083])
        self.assertEqual(single, {19083: {"mode": "server_error"}})

    def test_list_and_plan_offline(self):
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            rc = rr.main(["--list"])
        self.assertEqual(rc, 0)
        self.assertIn("R-12-mixed-heavy", out.getvalue())
        out2 = io.StringIO()
        with contextlib.redirect_stdout(out2):
            rc2 = rr.main(["--plan"])
        self.assertEqual(rc2, 0)
        plan = json.loads(out2.getvalue())
        self.assertTrue(plan["plan_only"])
        self.assertEqual(len(plan["scenarios"]), 12)
        self.assertEqual(plan["model_default"], lib.MODEL_ALIASES["standard"])

    def test_live_guard_requires_existing211_and_rejects_auto(self):
        old_target = os.environ.get("GWLOAD_TARGET")
        old_approval = os.environ.get("GWLOAD_ENV_APPROVED")
        try:
            os.environ.pop("GWLOAD_TARGET", None)
            os.environ.pop("GWLOAD_ENV_APPROVED", None)
            with self.assertRaises(lib.CampaignGuardError):
                rr.require_live_guards(rr.DEFAULT_MODEL)
            os.environ["GWLOAD_TARGET"] = "existing211"
            os.environ["GWLOAD_ENV_APPROVED"] = "1"
            with self.assertRaises(lib.CampaignGuardError) as ctx:
                rr.require_live_guards("auto")
            self.assertIn("auto", str(ctx.exception))
            with self.assertRaises(lib.CampaignGuardError):
                rr.require_live_guards("gpt-4o")
            rr.require_live_guards(rr.DEFAULT_MODEL)
            out = io.StringIO()
            err = io.StringIO()
            with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
                rc = rr.main(["--scenario", "no-such-scenario"])
            self.assertEqual(rc, 2)
            self.assertIn("unknown scenario", err.getvalue())
        finally:
            for key, val in (("GWLOAD_TARGET", old_target), ("GWLOAD_ENV_APPROVED", old_approval)):
                if val is None:
                    os.environ.pop(key, None)
                else:
                    os.environ[key] = val


class OscillationMockRestoreTests(unittest.TestCase):
    """R-11 recovery must poll with the pinned mock port restored to healthy.

    Regression for run 20261225T124657-61001: restore_ports_healthy() was
    called *after* run_recovery_poll(), so recovery polled for up to 480s
    while the pinned port still returned server_error (switchback 1/3).
    """

    def test_oscillation_restores_pinned_port_before_recovery_poll(self):
        from unittest import mock

        spec = dict(rr.scenario_specs()["R-11-oscillation"])
        spec["cycles"] = 1
        profiles: dict[int, dict] = {}
        calls = []
        poll_profiles = []
        phase_res = {
            "stats": {
                "total": 2,
                "ok": 2,
                "failed": 0,
                "ok_rate": 1.0,
                "p95_ms": 10.0,
                "error_classes": {},
            },
            "records": [],
            "decisions": {},
            "db_error": None,
            "mock_delta": {},
            "mock_error_delta": {},
        }

        judge_calls = []

        def fake_execute_phase(runtime, scenario_id, phase_name, **kw):
            setup = kw.get("setup")
            if setup is not None:
                setup()
            out = dict(phase_res)
            if phase_name.startswith("fault"):
                out["records"] = [
                    {"session_hash": "sess-1"},
                    {"session_hash": "sess-1"},
                    {"session_hash": "other"},
                ]
            return out

        def fake_judge_fault(*args, **kwargs):
            judge_calls.append(kwargs)
            return []

        def fake_apply_port_profile(port, profile):
            profiles[port] = dict(profile)
            calls.append((port, profile.get("mode")))

        def fake_restore(ports):
            for port in ports:
                fake_apply_port_profile(port, rr.HEALTHY_PROFILE)

        def fake_recovery_poll(*args, **kwargs):
            poll_profiles.append(dict(profiles))
            return {
                "stats": dict(phase_res["stats"]),
                "ratio": {"matched": 1, "total": 1, "rate": 1.0, "detail": {}},
                "chunks": [],
                "elapsed_seconds": 1.0,
                "detected": True,
                "checks": [],
            }

        warm = {
            "pinned": {"sess-1": 42},
            "cred_sessions": {42: ["sess-1"]},
            "matched_ok": 1,
            "ok_total": 1,
            "db_coverage": 1.0,
            "sticky_stable_rate": 1.0,
        }
        with mock.patch.object(rr, "reset_all_mock_healthy", lambda: None), \
                mock.patch.object(rr, "execute_phase", side_effect=fake_execute_phase), \
                mock.patch.object(rr, "analyze_warmup", return_value=warm), \
                mock.patch.object(rr, "judge_warmup", return_value=[]), \
                mock.patch.object(rr, "judge_fault", side_effect=fake_judge_fault), \
                mock.patch.object(rr, "apply_port_profile", side_effect=fake_apply_port_profile), \
                mock.patch.object(rr, "restore_ports_healthy", side_effect=fake_restore), \
                mock.patch.object(rr, "run_recovery_poll", side_effect=fake_recovery_poll):
            res = rr.execute_scenario(spec, {}, {42: 19083})

        self.assertEqual(res["status"], "PASS")
        self.assertEqual(calls[0], (19083, "server_error"))
        self.assertEqual(len(poll_profiles), 1)
        self.assertEqual(poll_profiles[0][19083], rr.HEALTHY_PROFILE)
        # fault bound must be evaluated against the affected sessions' traffic
        self.assertEqual(judge_calls[0]["affected_requests"], 2)
        self.assertEqual(judge_calls[0]["max_attempts_per_affected"], 1.5)


class AgentTests(unittest.TestCase):
    def test_agent_parse_args_requires_campaign_model_later(self):
        args = agent.parse_args(
            [
                "--gateway-url",
                "http://192.168.31.211:8781",
                "--model",
                lib.MODEL_ALIASES["standard"],
                "--clients",
                "3",
                "--duration-seconds",
                "5",
                "--phase",
                "warmup",
                "--out-dir",
                "/tmp/rr-test",
                "--keys-stdin",
            ]
        )
        self.assertEqual(args.clients, 3)
        self.assertEqual(args.phase, "warmup")
        self.assertTrue(args.keys_stdin)
        # model guard surface used by the agent
        allowed = lib.allowed_models(str(RUNNER_DIR.parent / "02-test-data" / "seeds" / "model-registry.json"))
        lib.guard_model(args.model, allowed)
        with self.assertRaises(lib.CampaignGuardError):
            lib.guard_model("gpt-4o", allowed)


if __name__ == "__main__":
    unittest.main()
