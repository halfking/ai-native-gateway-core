# Task Plan: Gateway Parallel High-Pressure Campaign

## Goal
Produce an approval-ready Markdown and HTML plan for a long-duration, high-pressure gateway campaign that uses mock clients and mock providers, isolates all state from 211 production, and proves routing, sessions, and three-tier billing attribution before any execution.

## Next Step
2026-12-25/26 复核轮（L478／第 347 轮）已收口：**探测队列远期行修复落地并经 211 部署自愈验证**
（`0eae27b0ea`→`8ec93e7389`，build 3558→3559）；R-LIVE 单 run **8 PASS / 4 FAIL**（R-05/R-08/R-09/R-10）；
full L1–L7（16 步 42060s 不缩短）**4 PASS / 12 FAIL**，L7 对账 **9 PASS / 2 FAIL** ⇒ **总体 FAIL**
（未放宽任何断言、未调大阈值、未复跑拼通过）。
与 v8 对比：`missing_request_log` **258 → 4**（未归零）；**响应尾超时未复现**（L6 soak p95 20.79s < ct 150s）。
full FAIL 主因已只读取证为 **211 共享 PG `request_journey_observation_outbox` 积压 1,379,083 行**：
claim 查询退化为 Seq Scan（860MB 外排、单事务 6.69s）而 drainer 认领上限 ≈4.8 行/s vs 到达峰值 55.3 行/s
⇒ 积压自我维持；**积压自 12-24 18:00Z 起从未排空，非本轮引入**。
**下一轮建议**（按优先级）：① claim 补可用索引路径（现 `idx_..._due` 与 `ORDER BY created_at FOR UPDATE SKIP LOCKED`
不匹配）＋ drainer 按 backlog 自适应批量/轮询 ＋ 补 claim 失败可观测；② 1.38M 行/5.5GB 独立清积压窗口；
③ 补 `request_log` 超时写入补偿（`missing_request_log=4` 归因见报告 §5.4）；④ 211 存量 `credential_probe_queue`
僵尸行批量对齐（修复只解 `dedup_key` 占用，存量行未清）；⑤ 上述落地后再在资源可控窗口重跑 full（完整 11.7h，不缩短）
＋复跑 R-LIVE 全 12 场景，重跑前确认 `.30` SSH 稳定与 mock 快照可用。
最终报告：`docs/测试/04-gateway-parallel-high-pressure-20261221/05-reports/20261225-l476-probe-queue-fix-rlive-full-report.md`（＋同名 `.html`）。

## Current Phase
Phase 12

## Phases

### Phase 1: Requirements & Discovery
- [x] Understand user intent
- [x] Identify constraints
- [x] Document in findings.md
- **Status:** complete

### Phase 2: Planning & Structure
- [x] Define approach
- [x] Create project structure
- **Status:** complete

### Phase 3: Implementation
- [ ] Execute the campaign
- [x] Write the plan before any execution
- **Status:** skipped by approval gate

### Phase 4: Testing & Verification
- [x] Verify plan structure and render output
- [x] Document that no load test or deployment ran
- **Status:** complete

### Phase 5: Delivery
- [x] Review outputs
- [x] Deliver Markdown and HTML paths
- **Status:** complete

### Phase 6: L0 Execution and Topology Correction
- [x] Correct the three-host topology and egress path
- [x] Enforce a unique campaign-only model marker
- [x] Run read-only host, port, runtime and model namespace checks
- [x] Validate the isolated compose file offline without starting services
- [x] Save inventory, command log, gate result and L0 report
- [x] Apply and re-verify client and gateway firewall/egress allowlists
- **Status:** complete for L0; environment startup remains approval-gated


### Phase 7: Repeatable harness and CI mode
- [x] Add campaign library, load runner, mock pool controller, seed helper and orchestrator
- [x] Add offline unit tests and preflight/plan evidence
- [x] Document SMOKE/CI/FULL modes and approval gates
- [x] Fix seed model-offer route and add 409 key recovery
- [x] Wire L5 fault injections, L6 soak rotation and L7 read-only reconciliation
- [x] Add live preflight prerequisites and env-up prechecks
- [x] Make unapproved `ci` return 10 without writing any files
- [ ] Execute environment layer (requires owner approval)
- **Status:** harness complete offline (38 tests); execution approval-gated

### Phase 8: existing211 target (no env isolation)
- [x] Add `GWLOAD_TARGET=existing211` guards, mock base URL and target-aware helpers
- [x] Adapt preflight/live checks, env-up, seed, run, reconcile, env-down and report
- [x] Add 11 existing211 offline unit tests (49 total, all pass)
- [x] Validate read-only against live 211 (port 8783, schema 16/16, admin login, 30/32 tools)
- [x] Update docs and 06:00 cron prompt to existing211 path
- [x] Execute smoke→full on 2026-12-22 06:00 CST via scheduled task
- **Status:** executed — smoke PASS（第 3 轮 + 部署后回归）；full FAIL（3 轮均失败，重试预算用尽，
  停在 L2 150 clients）；缺陷 1/2 已修复部署，缺陷 3 未修复待 owner 决策；campaign 数据按要求保留在 211

### Phase 10: 2026-12-22 harness audit and automation hardening
- [x] Audit harness against actual full #1-#9 evidence and defects
- [x] Harden mock_pool control (import check, batch HTTP retry, down verification)
- [x] Add pipeline smoke->full automation with infra-only bounded retries and lock
- [x] Add run progress/partial summary, per-run archive, slot-switch detection, SSH recovery
- [x] Extend schema preflight to 20 objects; enhance report phase matrix and L7 counts
- [x] Add 16 regression tests (77 total pass) and update docs (harness-audit-20261222.md)
- **Status:** offline-verified; new pipeline/live end-to-end not yet executed (full #9 started before changes)

### Phase 11: 2026-12-24/25 设计对照补强与 full L1–L7 + R-LIVE 全矩阵执行
- [x] 对照方案 F2/F3/H1/H2/I3/I4/J1/J4 逐项列出遗漏路径（`01-test-cases/20261224-gap-analysis-and-supplement-plan.md`）
- [x] harness 补强 10 项：keep-going、资源采样、fault_evidence、配额注入修正、seed 自愈、白名单对账、ghost 拆分、跨轮对账防串签等
- [x] 离线门禁：`py_compile` ＋ `unittest` **105 条全绿**
- [x] 只读预检 `preflight --live` 11/11 PASS
- [x] smoke 门禁 PASS（`20261224T084244-011058000`）
- [x] R-LIVE 全 12 场景首跑（`20261224T164710-44238`）——R-08..R-12 首次覆盖
- [x] R-11/R-12 补跑（`20261225T005313-15463`）——消除 `.30` SSH banner timeout 未执行缺口
- [x] 修复 R-12 两处 harness 缺陷（`affected_sessions` 映射方向错误 ＋ 故障端口固定尝试上限）＋ 补回归用例
- [x] 修复后重跑 R-12（`20261225T012115-14139`）——两缺陷不再出现，FAIL 仅由真实 switchback 触发
- [x] full L1–L7（`20261224T102130-416952000`）执行 15/16 步 ＋ L7 只读回顾对账
- [x] 报告与 HTML 总结落盘；env-down 完成（12 mock 端口全停、`.32` keys 文件删除）
- **Status:** executed — 总体 **FAIL**（8 PASS / 7 FAIL 步；L7 8 PASS / 2 FAIL / 1 UNKNOWN）；L5/L6/L7 首次取得真机取证

### Phase 12: 2026-12-25/26 探测队列远期行修复 ＋ R-LIVE/full 复核（L478／第 347 轮）
- [x] 211 只读取证：定位 `credential_probe_queue` 远期 `ready` 行占住 `dedup_key` ⇒ 周期入队 `inserted:false`、泵每 60s 顺延 `node_probe_state.next_retry_at` ⇒ 探测永不执行
- [x] 产品修复 `0eae27b0ea`（`bg/probe_queue.go` 拉回远期 ready 行，配额用尽 `NOT EXISTS` 守卫 ＋ `bg/probe_queue_pull_forward_test.go`）
- [x] 首版修法过宽（6h 协议停泊行被每分钟拉回重探）⇒ 收紧 `8ec93e7389`（`probeQueuePullForwardHorizon = 24h` ＋ 负例测试）
- [x] 211 标准脚本部署 3558→3559（`deploy-211.sh`，`DEPLOY_RC=0`）⇒ **上线即自愈**（`queue_id=8796705` 拉回 → `direct round healthy` → 行转 `success`，无人工 DB 写）
- [x] R-LIVE 单 run 复跑（`20261225T203928-40631` @3559）＝ **8 PASS / 4 FAIL**（R-05 边界方差、R-08 auth 熔断 20min vs `max_wait=1080s`、R-09/R-10 级联）
- [x] full L1–L7 重跑（`20261225T134051-790513000`，16 步 42060s 不缩短）＝ **4 PASS / 12 FAIL**；L7 对账 **9 PASS / 2 FAIL**
- [x] `missing_request_log` **258 → 4**（未归零）；**响应尾超时未复现**
- [x] 共享 PG 积压机制只读取证（报告 §5.5.1）：Seq Scan ＋ 860,848kB 磁盘外排、claim 单事务 6.69s、认领上限 4.8 行/s vs 到达 55.3 行/s ⇒ 积压自我维持，自 12-24 起从未排空
- [x] 报告与 HTML 落盘；`env-down` 完成（12 mock 端口全停、`.32` keys 文件删除）
- **Status:** executed — 总体 **FAIL**（R-LIVE 8/12；full 4/16 步；L7 9/11）；**修复未做**（outbox claim 索引/批量策略、清积压窗口、`request_log` 超时写入补偿、211 存量僵尸行批量对齐）


## Decisions Made
| Decision | Rationale |
|----------|-----------|
| Plan only until approval | The campaign is high pressure and must not touch 211 production before isolation and go/no-go approval. |
| Mock providers and synthetic clients only | Prevents vendor spend and keeps traffic deterministic. |
| Billing correctness is a reconciliation gate | Existing code proves completed-side deductions, while request-preflight blocking is not implemented. |
| Fixed topology | 192.168.31.32 is the request client, 192.168.31.30 is the mock host, and 192.168.31.211 carries only the isolated Docker gateway and test data services. |
| Campaign-only model namespace | All six test models use `__gwload_20261221__`; the guard rejects normal or unlisted model names before any send. |
| Proxy-only mock egress | The gateway uses `gw-loadtest-egress-proxy`; direct gateway-to-192.168.31.30 access is forbidden. |

## Errors Encountered
| Error | Resolution |
|-------|------------|
| `scripts/run-gateway-loadtest.sh` contains TODO run paths | Define an executable runner contract, evidence schema, and stop conditions in the plan instead of invoking the wrapper. |
| Compose PG/Redis referenced undefined `gw-loadtest-net-20261221` | Point both services to the defined `gw-loadtest-core-20261221` network and verify with `docker compose config`. |
| Compose build context resolved to `docs` | Change context to `../../../..` so the isolated gateway builds from the repository root. |
| 211 active gateway slot was on 8783 rather than stale 8781 | Add 8783 to the forbidden production-port inventory and reserve 8781/8783/8784 together. |
| L0 found direct paths on 32 and 211 | Apply only campaign-owned, reversible egress rules, rerun probes, and keep service startup approval-gated. |
