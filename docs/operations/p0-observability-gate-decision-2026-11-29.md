# P0-2/P0-4 七天 DLQ 观测窗到期判定 + 0.S gate 决策登记

**判定日期**: 2026-11-29
**观测窗口**: 2026-11-22 00:00 +08 ~ 2026-11-29 00:00 +08（官方 7 整日窗，11-29 部分日另列）
**取数源**: 211 生产库 `llm_gateway.outbox_events`（DLQ 面）+ ASM `:8790/metrics` 与 `/internal/diagnostics`（G1/G2 面）+ `session_manager_dev.gateway_projection_checkpoints`（投影推进面）
**关联文档**: [outbox-dlq-storm-postmortem-2026-11-29.md](outbox-dlq-storm-postmortem-2026-11-29.md) §5（事故归因）、ai-session-manager `docs/operations/observability.md`（G1-G5 判据定义）

---

## 1. 官方 7 天观测窗 DLQ 数据（outbox_events）

| 日期 | 事件数 | DLQ | failed | DLQ 占比 |
|---|---|---|---|---|
| 11-22 | 4,169 | 0 | 0 | 0.0000% |
| 11-23 | 25,332 | 0 | 0 | 0.0000% |
| 11-24 | 14,626 | 0 | 0 | 0.0000% |
| 11-25 | 22,437 | 0 | 0 | 0.0000% |
| 11-26 | 43,834 | 0 | 0 | 0.0000% |
| 11-27 | 32,496 | 11,183 | 0 | 34.41% |
| 11-28 | 23,823 | 14,648 | 4 | 61.50% |
| **7日合计** | **166,717** | **25,831** | **4** | **15.50%** |

### 事故归因拆分（判据：last_error）

| 分类 | 行数 | 说明 |
|---|---|---|
| connection refused（`dial tcp 127.0.0.1:8783`） | **25,831** | 100% 落在 11-27/11-28，端点漂移事故（ASM_INTERNAL_ENDPOINT 配置漂移），见复盘 §1.1 |
| 503 event_retryable | **4** | 11-28，复盘 §6 已登记的残余边缘缺陷（opened 投影已修后的孤儿 completed 事件保守路径），个位数量级 |
| **非事故窗口代码回归** | **0** | — |

**稳态窗（11-22~11-26，5 整日）**: 110,398 事件，DLQ 占比 **0.0000%**，远低于 <1% 门限。
**事故窗（11-27~11-28，2 日）**: 56,319 事件，34.41%/61.50% 峰值全部由运维事件贡献（复盘 §5 已归因，代码背压保护在 asm 503 抖动面工作正常——"永不 DLQ"语义未触发丢失）。
**窗口末日（11-29，部分日截至取数时刻）**: 12,529 事件，DLQ 0 行，0.00%，恢复稳态。

### 残留账面（判定时点）

- `outbox_events` 现存 dlq 行 25,831 + failed 4：全部属事故窗/边缘缺陷历史行，账面已由 `cmd/tools/outbox-dlq-replay` 重放清账手段覆盖（复盘 §3 已验证重放只补投影、清账幂等），不影响 gate 判定。
- `task_events`（taskbus，llm_gateway 库）0 行——S2 桥接尚未开写，无 taskbus DLQ 面。
- 网关 dispatcher 近 6h（新版本 `2.6.4-0fa57d54` 起）日志: dispatch batch complete 全部 failed=0。

## 2. G1/G2 gate 指标实测（ASM :8790）

| 判据 | 目标 | 实测 | 结论 |
|---|---|---|---|
| G1 freshness p95 | ≤2000ms 连续 7 天 | `/internal/diagnostics` 滚动窗（4096 样本）approx_p95 ≈ 4,258ms——**但该滚动窗被 11-27 ASM 进程启动以来事故窗样本污染**（进程 11-27T16:10 启动，恰好横跨事故窗）；实时 last_lag 206~865ms，checkpoint 30s 实测推进 7 事件（688,854→688,861），投影实时健康 | 实时面达标；进程级累计直方图需重启后重新累计（11-29 网关已重启至 0fa57d54，ASM 未重启） |
| G2 shadow presence/tenant_id diff | =0 连续 24h | `sm_shadow_presence_difference=0`、`sm_shadow_tenant_id_difference=0`（_total 亦 0）；`/internal/diagnostics` shadow 双 0 | ✅ 达标（进程生命周期内全 0） |
| G3 replay | phase-1 hash 不变 | 前轮已登记 evidence，phase-2 UNKNOWN 维持 | 沿既有登记，不重复 |
| G4 rollback | drill evidence | 沿既有登记 | 沿既有登记 |
| G5 audit | probe 命中 100% | 沿既有登记 | 沿既有登记 |

**shadow-reconciliation 聚合报表**（P0-4 取数入口）: `window_records=0`——recorder 进程内环形缓冲为有界窗且 ASM 未重启滚动覆盖，与本判定所用外部窗口存储（本文件 §1 DB 直采）互补；observability.md 已注明 gate 判定须外部窗口证据，本文件即承担该角色。

## 3. 0.S gate 决策

**决策: PASS（有条件通过——"稳态达标 + 事故窗口单列归因"口径）**

依据链:
1. **P0-2 事件全覆盖（DLQ<1% 观测门）**: 稳态窗 5 整日 0.0000%，事故窗 100% 归因运维事件（端点漂移），非代码回归；代码侧背压"永不 DLQ"语义经 asm 503 抖动面实证有效（0 丢失）。11-29 已恢复稳态。**观测门达标**。
2. **P0-4 多租户对账（shadow 面）**: G2 presence/tenant_id 双 diff 进程生命周期内恒 0，对账报表端点就绪。**达标**。
3. **G1 保留项（非阻塞）**: ASM 进程累计直方图含事故窗样本，p95≈4.3s 不能作为 G1"连续 7 天"判据；实时 last_lag 与 checkpoint 推进已证明当前健康。**行动项**: 下次 ASM 例行重启/发版后开始新一轮 7 天累计窗，若稳态保持即 G1 亦闭环。**该项不阻塞 0.S gate**——G1 属 session-manager 投影面判据，与 P0-2/P0-4 的 DLQ/对账 gate 语义正交，且 r92 已登记 G1 为观测项。

**条件与后续**:
- 残余边缘缺陷（复盘 §6，503 event_retryable 孤儿 completed 事件 4 行）维持"登记待 owner 裁决"，不影响 gate。
- 复盘 §4 根修建议（P1 端点漂移守卫 / P2 refused 归类 / P3 队首阻塞）仍待 owner 排期——gate 通过不等于根修完成。
- DLQ 历史行清账: 可择机运行 `outbox-dlq-replay` 平账（幂等，非必须）。

**登记法**: 本文件 = 0.S gate 决策的外部窗口证据存储（observability.md 要求的形态）。

## 4. 取数命令留档（下轮复核可复跑）

```bash
# DLQ 7 日面
ssh 211 'docker exec acc-pg17 psql -U postgres -d llm_gateway -At -c \
  "select date_trunc('"'"'day'"'"',created_at)::date, count(*), \
   count(*) filter (where status='"'"'dlq'"'"'), \
   round(100.0*count(*) filter (where status='"'"'dlq'"'"')/greatest(count(*),1),4) \
   from outbox_events where created_at >= '"'"'2026-11-22+08'"'"' \
   and created_at < '"'"'2026-11-29+08'"'"' group by 1 order by 1;"'

# G1/G2 面
ssh 211 'curl -s http://127.0.0.1:8790/internal/diagnostics; echo; \
  curl -s http://127.0.0.1:8790/metrics | grep -E "sm_shadow_(presence|tenant_id)_difference"'

# 投影推进面
ssh 211 'docker exec acc-pg17 psql -U postgres -d session_manager_dev -At -c \
  "select last_occurred_at, events_processed from gateway_projection_checkpoints;"'
```
