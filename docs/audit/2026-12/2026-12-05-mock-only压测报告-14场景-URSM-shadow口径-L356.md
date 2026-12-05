# Mock-Only Gateway 压测报告（生产 cmd/gateway + 假想供应商）

**时间**: 2026-12-05T09:46:36.718859+00:00  
**网关**: `http://gateway:8781`  
**平台**: Linux aarch64 py3.12.16  

| 场景 | 结果 |
|------|------|
| S01_baseline | ❌ 失败 |
| S02_single_5xx_failover | ✅ 通过 |
| S03_consecutive_5xx_demotion | ✅ 通过 |
| S04_slow_vendor | ✅ 通过 |
| S05_rate_limit_429 | ✅ 通过 |
| S06_all_down_graceful | ✅ 通过 |
| S07_recovery | ✅ 通过 |
| S08_stream_integrity | ✅ 通过 |
| S09_broken_stream | ✅ 通过 |
| S10_flaky_vendor | ✅ 通过 |
| S11_chaos_mixed | ✅ 通过 |
| S12_burst_high_concurrency | ❌ 失败 |
| S13_long_session_multiturn | ✅ 通过 |
| S14_sustained_soak | ✅ 通过 |
| **合计** | **12/14 通过** |

## PG 初始化迁移失败台账（非致命，如实记录）

- **台账来源**: `/workspace/reports/migration-failures.txt`
- **来源口径**: `host-copy` —— 沿用落盘副本（★ PG 容器已重建、★ 本轮 init 未重跑 ★）
- **采集时刻**: `2026-12-05T09:40:58Z`　|　**卷标识**: `lgw_mock_only_pg@2026-12-05T07:11:14Z`
- **是否采集到**: 是
- **台账文件 mtime**: `2026-12-05T07:41:13.083359+00:00`
- **失败迁移条数**: 22

```text
=== 326_fix_routable_view_quota_check.sql ===
psql:<stdin>:93: ERROR:  cannot drop columns from view
=== 330_usage_ledger_partition.sql ===
psql:<stdin>:97: ERROR:  cannot change return type of existing function
HINT:  Use DROP FUNCTION ensure_usage_ledger_partition(timestamp with time zone) first.
=== 387_session_analysis_inference.sql ===
psql:<stdin>:13: ERROR:  relation "session_embeddings" does not exist
CONTEXT:  SQL statement "ALTER TABLE session_embeddings
            ADD COLUMN IF NOT EXISTS embedding_v2 vector(1024)"
PL/pgSQL function inline_code_block line 4 at SQL statement
=== 473_partition_precreate_2026_09_10.sql ===
psql:<stdin>:102: NOTICE:  partition done: dashboard_access_events (09=t, 10=t, default=f)
psql:<stdin>:102: NOTICE:  partition done: model_probe_runs (09=t, 10=t, default=f)
psql:<stdin>:102: ERROR:  relation "public.request_logs" does not exist
CONTEXT:  SQL statement "CREATE TABLE public.request_logs_2026_09 PARTITION OF public.request_logs FOR VALUES FROM ('2026-09-01 08:00:00+08') TO ('2026-10-01 08:00:00+08')"
PL/pgSQL function inline_code_block line 44 at EXECUTE
=== 523_credential_model_context_window_override.sql ===
psql:<stdin>:98: ERROR:  cannot drop columns from view
=== 529_repair_shared_pg_sticky_and_bodies_2026_07.sql ===
        FROM pg_inherits
        WHERE inhrelid = partition_oid
          AND inhparent = 'public.request_logs_bodies'::regclass
    )
CONTEXT:  PL/pgSQL function inline_code_block line 56 at IF
=== 562_fix_request_logs_bodies_partitions_heap.sql ===
psql:<stdin>:66: NOTICE:  562: ensure_request_logs_bodies_partition(timestamptz) not found — skipping replace
psql:<stdin>:209: NOTICE:  562: request_logs_bodies_2026_08 storage=heap, rows=0, attached=f
psql:<stdin>:209: NOTICE:  562: already heap — skip
psql:<stdin>:259: ERROR:  562: VERIFY FAIL — partition not attached to request_logs_bodies
CONTEXT:  PL/pgSQL function inline_code_block line 34 at RAISE
=== 568_credential_priority_flag.sql ===
psql:<stdin>:87: ERROR:  cannot change name of view column "raw_model_name" to "canonical_raw_name"
HINT:  Use ALTER VIEW ... RENAME COLUMN ... to change name of view column instead.
=== 696_request_logs_view_system_fingerprint.sql ===
      FROM public.request_logs p
      WHERE p.request_id = v.request_id AND p.ts = v.ts
      LIMIT 1
  ) source ON true
CONTEXT:  PL/pgSQL function inline_code_block line 17 at SQL statement
=== 700_request_logs_view_raw_model_name.sql ===
      FROM public.request_logs p
      WHERE p.request_id = v.request_id AND p.ts = v.ts
      LIMIT 1
  ) source ON true
CONTEXT:  PL/pgSQL function inline_code_block line 17 at SQL statement
=== 710_request_logs_view_session_family_v2.sql ===
    ) rl
    WHERE NOT EXISTS (SELECT 1 FROM public.session_turns_hot th WHERE th.request_id = rl.request_id)
      AND NOT EXISTS (SELECT 1 FROM public.session_turns tp WHERE tp.request_id = rl.request_id)
  
CONTEXT:  PL/pgSQL function inline_code_block line 247 at EXECUTE
=== 713_session_turns_cost_precision.sql ===
psql:<stdin>:31: NOTICE:  view "request_logs_with_current_month" does not exist, skipping
psql:<stdin>:32: NOTICE:  view "session_turns_with_current_month" does not exist, skipping
psql:<stdin>:35: ERROR:  cannot alter type of a column used by a view or rule
DETAIL:  rule _RETURN on view routing_analytics_source depends on column "cost_usd"
=== 716_unify_probe_health_views.sql ===
psql:<stdin>:26: NOTICE:  view "v_model_availability_timeline" does not exist, skipping
psql:<stdin>:28: NOTICE:  function get_model_state_summary(text) does not exist, skipping
psql:<stdin>:177: ERROR:  relation "request_logs_with_current_month" does not exist
LINE 9:     FROM request_logs_with_current_month rl
                 ^
=== 734_request_logs_view_details_join.sql ===
    ) rl
    WHERE NOT EXISTS (SELECT 1 FROM public.session_turns_hot th WHERE th.request_id = rl.request_id)
      AND NOT EXISTS (SELECT 1 FROM public.session_turns tp WHERE tp.request_id = rl.request_id)
  
CONTEXT:  PL/pgSQL function inline_code_block line 201 at EXECUTE
=== 738_view_chain_credits_rate_multiplier.sql ===
psql:<stdin>:178: NOTICE:  738: view chain incomplete (680-incident shape); skipping — db.ensure rebuilds at startup
psql:<stdin>:196: ERROR:  738: request_logs_with_current_month column count = 0 (expected 114); view chain rebuild did not converge — aborting migration (frozen view bodies 680/717/734, see 738 head comment)
CONTEXT:  PL/pgSQL function inline_code_block line 9 at RAISE
=== 740_view_chain_client_ip.sql ===
psql:<stdin>:371: NOTICE:  740: view chain incomplete (680-incident shape); skipping — db.ensure rebuilds at startup
psql:<stdin>:409: ERROR:  740: request_logs_with_current_month column count = 0 (expected 115); view chain rebuild did not converge — aborting migration
CONTEXT:  PL/pgSQL function inline_code_block line 25 at RAISE
=== 757_session_turns_origin_actor_projection.sql ===
psql:<stdin>:58: ERROR:  view public.session_turns_with_current_month not found — abort
CONTEXT:  PL/pgSQL function inline_code_block line 11 at RAISE
=== 762_session_project_backfill_chain.sql ===
psql:<stdin>:155: NOTICE:  trigger "trg_session_dim_project_attr_upd" for relation "public.session_dim" does not exist, skipping
psql:<stdin>:166: ERROR:  column new.project_id does not exist
LINE 7:             NEW.project_id IS DISTINCT FROM OLD.project_id
                    ^
=== 815_request_logs_view_stage_band_cff.sql ===
psql:<stdin>:347: NOTICE:  815: view chain incomplete (680-incident shape); skipping — db.ensure rebuilds at startup
psql:<stdin>:368: ERROR:  815: request_logs_with_current_month column count = 0 (expected 118); view rebuild did not converge — aborting migration
CONTEXT:  PL/pgSQL function inline_code_block line 9 at RAISE
=== 890_drop_request_logs_v1_family.sql ===
DETAIL:  policy sessions_owner_filter on table sessions depends on table _request_logs
policy session_bodies_owner_filter on table session_bodies depends on table _request_logs
HINT:  Use DROP ... CASCADE to drop the dependent objects too.
CONTEXT:  SQL statement "DROP TABLE IF EXISTS public._request_logs"
PL/pgSQL function inline_code_block line 18 at EXECUTE
=== 956_minimax_m31_flash_featured.sql ===
psql:<stdin>:83: ERROR:  migration 956 aborted: canonical_name=minimax-m3.1-flash does not exist or is not active
CONTEXT:  PL/pgSQL function inline_code_block line 10 at RAISE
=== 984_session_universe_cost_aware_probe_scope.sql ===
psql:<stdin>:259: NOTICE:  materialized view "model_usage_aggregates" does not exist, skipping
psql:<stdin>:289: ERROR:  relation "request_logs_with_current_month" does not exist
LINE 19: FROM request_logs_with_current_month rl
              ^
```

## S01_baseline

**判定标准**: 全 healthy：成功率≥99%，p95<5s，≥2 个 mock 供应商被命中，管理端恢复通道可用

```json
{
  "summary": {
    "label": "baseline",
    "total": 200,
    "success": 200,
    "failed": 0,
    "success_rate": 100.0,
    "latency_ms": {
      "p50": 4468.5,
      "p95": 5582.4,
      "p99": 6017.7,
      "max": 6684.3,
      "avg": 4376.4
    },
    "ttfb_p95_ms": null,
    "status_codes": {
      "200": 200
    },
    "vendors": {
      "mock-vendor-gamma": 51,
      "mock-vendor-beta": 37,
      "mock-vendor-alpha": 58,
      "mock-vendor-delta": 54
    },
    "error_classes": {}
  },
  "reset": {
    "providers_reset": 4,
    "availability_reset": 4,
    "force_recover_calls": 4,
    "force_recover_ok": 4,
    "batch_recover_calls": 4,
    "recovered_credentials": 0,
    "recovered_offers": 0,
    "noop_batches": 4,
    "errors": [],
    "e2e_recovered": true,
    "vendors_seen": [
      "mock-vendor-alpha",
      "mock-vendor-beta",
      "mock-vendor-delta",
      "mock-vendor-gamma"
    ],
    "recovery_first_ok_s": 0.8,
    "recovery_attribution": "admin_channel_restored(force_recover=4 次、★ 首次成功 0.8s ★)、★ 但故障供应商**没有**重新接流 ★"
  }
}
```

## S02_single_5xx_failover

**判定标准**: alpha 恒 500：成功率≥90% 且成功响应里 alpha 占比≤5%（failover 生效）

```json
{
  "summary": {
    "label": "alpha_500",
    "total": 120,
    "success": 120,
    "failed": 0,
    "success_rate": 100.0,
    "latency_ms": {
      "p50": 2172.2,
      "p95": 3622.0,
      "p99": 17150.3,
      "max": 19079.2,
      "avg": 2422.3
    },
    "ttfb_p95_ms": null,
    "status_codes": {
      "200": 120
    },
    "vendors": {
      "mock-vendor-delta": 43,
      "mock-vendor-gamma": 48,
      "mock-vendor-beta": 29
    },
    "error_classes": {}
  },
  "alpha_success_hits": 0
}
```

## S03_consecutive_5xx_demotion

**判定标准**: 连续 5xx 后第二窗口 alpha 上游请求数骤降（降级生效），整体成功率≥90%

```json
{
  "summary": {
    "label": "after_demotion",
    "total": 60,
    "success": 60,
    "failed": 0,
    "success_rate": 100.0,
    "latency_ms": {
      "p50": 2101.0,
      "p95": 2900.8,
      "p99": 3200.9,
      "max": 3388.5,
      "avg": 2100.5
    },
    "ttfb_p95_ms": null,
    "status_codes": {
      "200": 60
    },
    "vendors": {
      "mock-vendor-gamma": 26,
      "mock-vendor-beta": 15,
      "mock-vendor-delta": 19
    },
    "error_classes": {}
  },
  "alpha_requests_window1": 60,
  "alpha_requests_window2": -54
}
```

## S04_slow_vendor

**判定标准**: alpha 5-30s 慢响应：成功率≥95% 且成功流量中 alpha 占比<50%（慢节点被规避）

```json
{
  "summary": {
    "label": "alpha_slow",
    "total": 60,
    "success": 60,
    "failed": 0,
    "success_rate": 100.0,
    "latency_ms": {
      "p50": 1449.8,
      "p95": 24428.0,
      "p99": 30530.3,
      "max": 31479.9,
      "avg": 5293.9
    },
    "ttfb_p95_ms": null,
    "status_codes": {
      "200": 60
    },
    "vendors": {
      "mock-vendor-gamma": 15,
      "mock-vendor-beta": 14,
      "mock-vendor-delta": 17,
      "mock-vendor-alpha": 14
    },
    "error_classes": {}
  },
  "alpha_success_share": 0.233
}
```

## S05_rate_limit_429

**判定标准**: alpha 恒 429：上游确实吃到了 429（计数>0）且整体成功率≥90%（限流被网关吸收）

```json
{
  "summary": {
    "label": "alpha_429",
    "total": 120,
    "success": 120,
    "failed": 0,
    "success_rate": 100.0,
    "latency_ms": {
      "p50": 1992.2,
      "p95": 3518.9,
      "p99": 3990.7,
      "max": 4336.8,
      "avg": 2170.2
    },
    "ttfb_p95_ms": null,
    "status_codes": {
      "200": 120
    },
    "vendors": {
      "mock-vendor-gamma": 48,
      "mock-vendor-delta": 37,
      "mock-vendor-beta": 35
    },
    "error_classes": {}
  },
  "alpha_429_served": 5
}
```

## S06_all_down_graceful

**判定标准**: 全故障：0% 成功（不伪成功）、快速失败（<90s，无挂起）、状态全部为 5xx/超时族

```json
{
  "summary": {
    "label": "all_down",
    "total": 15,
    "success": 0,
    "failed": 15,
    "success_rate": 0.0,
    "latency_ms": {
      "p50": 409.3,
      "p95": 16753.6,
      "p99": 17165.5,
      "max": 17165.5,
      "avg": 5468.4
    },
    "ttfb_p95_ms": null,
    "status_codes": {
      "503": 15
    },
    "vendors": {},
    "error_classes": {
      "server_error_5xx": 15
    }
  },
  "wall_s": 18.0
}
```

## S07_recovery

**判定标准**: 故障解除后：轮询恢复（≥3 供应商）+ 后续成功率≥99% + alpha 重新接流（恢复被证实，不是被永久拉黑）

```json
{
  "summary": {
    "label": "post_recovery",
    "total": 100,
    "success": 100,
    "failed": 0,
    "success_rate": 100.0,
    "latency_ms": {
      "p50": 1550.2,
      "p95": 1856.4,
      "p99": 1986.8,
      "max": 1994.9,
      "avg": 1463.4
    },
    "ttfb_p95_ms": null,
    "status_codes": {
      "200": 100
    },
    "vendors": {
      "mock-vendor-gamma": 25,
      "mock-vendor-alpha": 26,
      "mock-vendor-delta": 27,
      "mock-vendor-beta": 22
    },
    "error_classes": {}
  },
  "recovery_poll": {
    "ok": true,
    "vendors": [
      "mock-vendor-alpha",
      "mock-vendor-beta",
      "mock-vendor-delta",
      "mock-vendor-gamma"
    ]
  },
  "admin_recover": {
    "providers_reset": 4,
    "availability_reset": 4,
    "force_recover_calls": 4,
    "force_recover_ok": 4,
    "batch_recover_calls": 4,
    "recovered_credentials": 0,
    "recovered_offers": 3,
    "noop_batches": 3,
    "errors": [],
    "recovery_first_ok_s": 0.4,
    "recovery_attribution": "admin_channel_restored(force_recover=4 次、★ 首次成功 0.4s ★)"
  },
  "routable_summary_before": {
    "provider_id": 95001,
    "routable_bindings": 0,
    "routable_ratio": 0,
    "total_bindings": 3,
    "unavailable_bindings": 3,
    "unavailable_breakdown": {
      "availability_cooling": 3
    }
  },
  "routable_summary_after": {
    "provider_id": 95001,
    "routable_bindings": 3,
    "routable_ratio": 1,
    "total_bindings": 3,
    "unavailable_bindings": 0,
    "unavailable_breakdown": {
      "routable": 3
    }
  }
}
```

## S08_stream_integrity

**判定标准**: SSE：成功率≥99% 且 [DONE] 完整率≥99%（无静默截断）

```json
{
  "summary": {
    "label": "stream",
    "total": 100,
    "success": 100,
    "failed": 0,
    "success_rate": 100.0,
    "latency_ms": {
      "p50": 2467.8,
      "p95": 3320.2,
      "p99": 3562.6,
      "max": 3659.3,
      "avg": 2506.2
    },
    "ttfb_p95_ms": 3320.2,
    "status_codes": {
      "200": 100
    },
    "vendors": {
      "mock-vendor-gamma": 27,
      "mock-vendor-beta": 23,
      "mock-vendor-delta": 22,
      "mock-vendor-alpha": 28
    },
    "error_classes": {}
  },
  "done_rate": 1.0
}
```

## S09_broken_stream

**判定标准**: 断流：每条响应都被终止（[DONE] 或 upstream_incomplete 信封），零静默截断；信封与 failover 两路至少一路出现

```json
{
  "summary": {
    "label": "broken_stream",
    "total": 40,
    "success": 40,
    "failed": 0,
    "success_rate": 100.0,
    "latency_ms": {
      "p50": 1124.5,
      "p95": 1372.9,
      "p99": 1660.9,
      "max": 1660.9,
      "avg": 1117.2
    },
    "ttfb_p95_ms": 1372.9,
    "status_codes": {
      "200": 40
    },
    "vendors": {
      "mock-vendor-alpha": 3,
      "mock-vendor-delta": 17,
      "mock-vendor-gamma": 16,
      "mock-vendor-beta": 4
    },
    "error_classes": {}
  },
  "terminated": 40,
  "envelopes": 7,
  "healthy_failovers": 33,
  "silent_truncations": 0
}
```

## S10_flaky_vendor

**判定标准**: alpha 50% 抖动失败：整体成功率≥85%（重试+failover 吸收）

```json
{
  "summary": {
    "label": "flaky",
    "total": 200,
    "success": 200,
    "failed": 0,
    "success_rate": 100.0,
    "latency_ms": {
      "p50": 2827.5,
      "p95": 4804.4,
      "p99": 10087.7,
      "max": 21314.0,
      "avg": 3044.7
    },
    "ttfb_p95_ms": null,
    "status_codes": {
      "200": 200
    },
    "vendors": {
      "mock-vendor-delta": 69,
      "mock-vendor-gamma": 68,
      "mock-vendor-beta": 58,
      "mock-vendor-alpha": 5
    },
    "error_classes": {}
  }
}
```

## S11_chaos_mixed

**判定标准**: 混合故障（500/慢/抖动/健康并存）：成功率≥80%，健康节点 delta 承接≥30% 成功流量

```json
{
  "summary": {
    "label": "chaos",
    "total": 150,
    "success": 150,
    "failed": 0,
    "success_rate": 100.0,
    "latency_ms": {
      "p50": 1763.3,
      "p95": 28829.4,
      "p99": 30584.8,
      "max": 31368.2,
      "avg": 8934.6
    },
    "ttfb_p95_ms": null,
    "status_codes": {
      "200": 150
    },
    "vendors": {
      "mock-vendor-delta": 79,
      "mock-vendor-beta": 65,
      "mock-vendor-gamma": 6
    },
    "error_classes": {}
  },
  "delta_success_share": 0.527
}
```

## S12_burst_high_concurrency

**判定标准**: 高压突发 2000@c100（25% 长上下文 ~5.6KB）：成功率≥99%，p95<5s，4 家 mock 全部命中

```json
{
  "summary": {
    "label": "burst",
    "total": 2000,
    "success": 1984,
    "failed": 16,
    "success_rate": 99.2,
    "latency_ms": {
      "p50": 11949.8,
      "p95": 16108.0,
      "p99": 18143.8,
      "max": 20842.0,
      "avg": 11885.1
    },
    "ttfb_p95_ms": null,
    "status_codes": {
      "200": 1984,
      "500": 16
    },
    "vendors": {
      "mock-vendor-alpha": 494,
      "mock-vendor-gamma": 505,
      "mock-vendor-delta": 520,
      "mock-vendor-beta": 465
    },
    "error_classes": {
      "server_error_5xx": 16
    }
  },
  "concurrency": 100,
  "wall_s": 239.1,
  "rps": 8.4
}
```

## S13_long_session_multiturn

**判定标准**: 10 会话 × 25 轮真实多轮（历史全量上送，会话头粘性）：整体成功率≥95%，全部会话跑满轮数，上下文回显率≥95%（历史确实到达上游），故障窗口内（第 8 轮注入 alpha 500）成功率≥60%，其余流量 failover 兜住

```json
{
  "summary": {
    "label": "long_session",
    "total": 250,
    "success": 250,
    "failed": 0,
    "success_rate": 100.0,
    "latency_ms": {
      "p50": 1541.4,
      "p95": 2239.2,
      "p99": 2649.9,
      "max": 15972.4,
      "avg": 1605.7
    },
    "ttfb_p95_ms": null,
    "status_codes": {
      "200": 250
    },
    "vendors": {
      "mock-vendor-beta": 64,
      "mock-vendor-delta": 82,
      "mock-vendor-alpha": 17,
      "mock-vendor-gamma": 87
    },
    "error_classes": {}
  },
  "echo_rate": 1.0,
  "sessions_completed": "10/10",
  "sessions_detail": {
    "mock-stress-sess-005-1796464941": {
      "ok": 25,
      "rounds": 25,
      "vendors": {
        "mock-vendor-beta": 8,
        "mock-vendor-delta": 9,
        "mock-vendor-alpha": 1,
        "mock-vendor-gamma": 7
      }
    },
    "mock-stress-sess-009-1796464941": {
      "ok": 25,
      "rounds": 25,
      "vendors": {
        "mock-vendor-delta": 3,
        "mock-vendor-gamma": 11,
        "mock-vendor-alpha": 2,
        "mock-vendor-beta": 9
      }
    },
    "mock-stress-sess-001-1796464941": {
      "ok": 25,
      "rounds": 25,
      "vendors": {
        "mock-vendor-gamma": 9,
        "mock-vendor-alpha": 3,
        "mock-vendor-beta": 6,
        "mock-vendor-delta": 7
      }
    },
    "mock-stress-sess-006-1796464941": {
      "ok": 25,
      "rounds": 25,
      "vendors": {
        "mock-vendor-delta": 13,
        "mock-vendor-beta": 5,
        "mock-vendor-alpha": 2,
        "mock-vendor-gamma": 5
      }
    },
    "mock-stress-sess-008-1796464941": {
      "ok": 25,
      "rounds": 25,
      "vendors": {
        "mock-vendor-alpha": 3,
        "mock-vendor-delta": 9,
        "mock-vendor-gamma": 9,
        "mock-vendor-beta": 4
      }
    },
    "mock-stress-sess-000-1796464941": {
      "ok": 25,
      "rounds": 25,
      "vendors": {
        "mock-vendor-beta": 7,
        "mock-vendor-gamma": 8,
        "mock-vendor-delta": 10
      }
    },
    "mock-stress-sess-002-1796464941": {
      "ok": 25,
      "rounds": 25,
      "vendors": {
        "mock-vendor-delta": 6,
        "mock-vendor-gamma": 12,
        "mock-vendor-alpha": 3,
        "mock-vendor-beta": 4
      }
    },
    "mock-stress-sess-004-1796464941": {
      "ok": 25,
      "rounds": 25,
      "vendors": {
        "mock-vendor-gamma": 12,
        "mock-vendor-beta": 6,
        "mock-vendor-alpha": 1,
        "mock-vendor-delta": 6
      }
    },
    "mock-stress-sess-007-1796464941": {
      "ok": 25,
      "rounds": 25,
      "vendors": {
        "mock-vendor-gamma": 9,
        "mock-vendor-alpha": 1,
        "mock-vendor-delta": 9,
        "mock-vendor-beta": 6
      }
    },
    "mock-stress-sess-003-1796464941": {
      "ok": 25,
      "rounds": 25,
      "vendors": {
        "mock-vendor-beta": 9,
        "mock-vendor-delta": 10,
        "mock-vendor-gamma": 5,
        "mock-vendor-alpha": 1
      }
    }
  },
  "during_fault_window": {
    "label": "during_fault",
    "total": 80,
    "success": 80,
    "failed": 0,
    "success_rate": 100.0,
    "latency_ms": {
      "p50": 1512.7,
      "p95": 2120.7,
      "p99": 2610.5,
      "max": 2649.9,
      "avg": 1520.1
    },
    "ttfb_p95_ms": null,
    "status_codes": {
      "200": 80
    },
    "error_classes": {}
  },
  "fault_round": 8,
  "heal_round": 16
}
```

## S14_sustained_soak

**判定标准**: 持续 120s @ c50 混合流式/非流式：成功率≥99%，结束后 /healthz 仍健康

```json
{
  "summary": {
    "label": "soak",
    "total": 1008,
    "success": 1003,
    "failed": 5,
    "success_rate": 99.5,
    "latency_ms": {
      "p50": 6063.6,
      "p95": 8333.7,
      "p99": 9394.8,
      "max": 11059.2,
      "avg": 6020.0
    },
    "ttfb_p95_ms": 6902.2,
    "status_codes": {
      "200": 1003,
      "500": 5
    },
    "vendors": {
      "mock-vendor-gamma": 262,
      "mock-vendor-beta": 210,
      "mock-vendor-alpha": 258,
      "mock-vendor-delta": 273
    },
    "error_classes": {
      "server_error_5xx": 5
    }
  },
  "duration_s": 122.3,
  "concurrency": 50,
  "rps": 8.2,
  "gateway_health_after": {
    "status": "ok",
    "version": "dev",
    "git_sha": "unknown",
    "build_date": "unknown",
    "ready": true
  }
}
```
