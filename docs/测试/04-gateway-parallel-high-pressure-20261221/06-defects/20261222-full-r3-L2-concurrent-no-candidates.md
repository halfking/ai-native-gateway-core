# 2026-12-22 full 第 3 轮 —— L2 150 clients 单条 503 `concurrent`（dispatch 零候选）

本文件记录 full 第 3 轮（`run_id=20261222T012619-920596000`）在 `03-L2-healthy`（150 clients / 600s）
出现的唯一失败。所有 211 查询均为只读；未删除任何历史测试数据。本轮 full 重试预算（初始 + 2 次重跑）
已用尽，该问题**未实施代码修复、未做端到端验证**，留待 owner 决策。

## 基础事实

- run_id：`20261222T012619-920596000`（full，target=existing211，2026-12-22 09:26 CST 启动）。
- 步骤结果：
  - `00-L1-healthy` PASS（7803/7803，p95 2106.5ms）
  - `01-L2-healthy` PASS（7752/7752，p95 2198.6ms）
  - `02-L2-healthy` PASS（13125/13125，p95 3937.9ms）
  - `03-L2-healthy`（150 clients / 600s，gateway_url `http://192.168.31.211:8783`，run_seed
    `1900334902`）**FAIL**：total=14386，ok=14385，fail=1，ok_rate=0.9999，p95=9028.2ms，
    p99=10374.5ms，`error_classes={"upstream_blocked": 1}`，`stopped_reason=null`，runner_rc=1。
  - full 随即 FAIL 退出，L3–L7 未执行，`reconciliation_status=null`，`reconciliation.json` 不存在。
- 失败请求（32 主机 `/tmp/gwload-runner-20261221/results/20261222T012619-920596000/03-L2-healthy/requests.jsonl`
  第 295 行）：
  - `ts_utc=2026-12-22T01:58:19Z`、client_id=54、`client_request_id=gwload-req-1900334902-54-3-0`、
    `server_request_id=d59477251e04b706e394930534fa349d`、tenant=`gwload-tenant-03`、
    model=`__gwload_20261221__tool-gamma`、chat/short/json-tool/turn3、status=503、
    error_class=`upstream_blocked`、latency=2620.0ms、credential_id=`unknown`、retry_count=0。
- 211 只读查询：
  - `request_logs_with_current_month`：`ts=2026-12-22 09:58:22.419927+08`、`credential_id=99563`、
    `provider_id=115070`、`success=f`、`error_kind=concurrent`、`failure_stage=upstream`、
    `failure_detail_code=concurrent`、`latency_ms=2207`；同窗 tenant `gwload-tenant-03` 仅此 1 条失败。
  - `routing_decision_log_with_current_month`：`ts=10:00:30.560342+08`、`request_id=d5947725-1e04-b706-e394-930534fa349d`、
    `api_key_id=505`、`model=gwload_20261221-tool-gamma`、`candidates_tried=0`、`latency_ms=2207`、
    `success=f`、`error_class=model_not_found`、`resolution_path=canonical`、
    `decision_trace={"planned_model":"__gwload_20261221__tool-gamma","failure_reason":"concurrent","execution_source":"dispatch"}`。
  - `route_incident_events`：id=3268601、incident_id=`9aa6edc4-0a6d-4ce9-9641-a5235af19024`、
    failure_kind=`concurrent`、failure_stage=`upstream`、failure_streak=1。
  - 该步 mock 侧合计 `requests_total=14384 / requests_success=14384 / requests_error=0`，比 runner 成功数少 1，
    且失败请求未计入 mock，证实它**没有到达任何 upstream**。
- 凭据/候选基线（只读核对）：campaign 凭据 99563–99574（`gwload-cred-19080..19091`）共 12 条，
  对模型 `__gwload_20261221__tool-gamma` 有 12 条绑定；12 条凭据全部
  `availability_state=ready / quota_state=ok / health_status=healthy / circuit_state=closed / manual_disabled=f /
  concurrency_limit=200`，`max_queue_depth/max_queue_wait_ms` 为空。

## 根因链（证据 + 代码）

1. **没有走到上游**：mock 零错误、`candidates_tried=0`、`dispatch_forwarded_total` 成功的 12 个凭据计数
   与该轮总量吻合（容器 b 生命周期内合计约 44.6k 次转发成功），失败请求未触发任何 Forward。
2. **不是队列溢出**：活动槽 b（版本 `2.6.21-ca8f885d-dirty-20261222-3530`）
   的指标 `dispatch_overflow_total` **无任何样本（=0）**，`dispatch_queue_backend_*` 无拒绝计数，
   12 个 campaign 凭据 `dispatch_cred_queue_depth=0`。故不是 `ErrOverflow` 族。
3. **dispatch 拿到了零候选**：
   - 初始候选解析非空：`request_logs.credential_id=99563/provider_id=115070` 来自
     `failureAttribution(execErr, candidates)`（返回 `candidates[0]`），且 `tool-gamma` 在 211 有 12 条可用绑定。
   - `routing_decision_log.decision_trace` 来自 `executor_dispatch.go#dispatchCtx.decisionTrace`：
     `planned_model` 有值但 **`planned_candidates` 缺失（空切片被 omitempty）**，说明
     `dispatchRoute` 执行了 `recordRouteOrder(model, refs)` 且 `refs` 为空。
   - `dispatchRoute` 的 `len(refs)==0` 路径（`executor_dispatch.go:160`）只会在
     `Router.PlanCandidatesPinned` 返回空且 fpTail 也未补到候选时发生。
4. **Router 为何返回空候选**：活动槽 b 的指标显示
   `routing_state_source_total{source="authoritative"}=89179`、`{source="fallback"}=2`、
   `{source="outage_mirror"}=0`；同时无 `llmgw_routing_candidate_diagnostics_total{event="db_unavailable"}`、
   `db_outage_stale`、`stale_cache_empty`、`db_query_retry` 样本（均 0）。
   结合 `router.go` 的权威（URSM v2 authoritative）分支，`PlanCandidatesPinned` 在此路径下会：
   - 先取 URSM v2 `Ready` 快照并调用 `FilterAndScoreReadyWithSource`（各 50ms 预算）；
   - 若 `Ready` 读取失败/返回 false，或 `FilterAndScoreReadyWithSource` 返回错误（Redis PING/pipeline 超时等），
     再尝试 `tryURSMOutageFallback`；
   - `outage_mirror=0` 说明 outage 兜底未生效（仅在 Redis 被证明不可达时才启用），于是
     `recordOuterSource(StateSourceFallback)` 并 `return nil`，整条链返回零候选。
   `fallback=2` 说明在本容器生命周期内确有 2 次权威读取落到 fail-closed 分支（其中至少 1 次对应该失败请求；
   另 1 次可能来自该请求的 `fpTailRefs` 二次规划或同步探测重试路径，无法再精确拆分）。
5. **零候选后的终态映射**：`dispatch.dispatch` → `selectAndEnqueue` 得到 `hasCredentials=false` →
   `tryModelChange(qr, ErrNoRoute)`；该模型未开启模型切换/无替代模型 → `complete(ErrNoRoute)` →
   `dispatchErrToExecuteError` 把 `dispatch.ErrNoRoute` 映射为
   `&ExecuteError{Exhausted:true, LastKind:errorsx.KindConcurrent}`（`executor_dispatch.go:905`）→
   handler 预热流分支渲染 503 `code=model_not_found`、`realKind=concurrent`
   （`handler.go:6298` 附近，并计数
   `llmgw_prewarmed_exhaustion_frames_total{code="model_not_found",real_kind="concurrent"}=1`）→
   runner `classify_response` 匹配 "no available provider" 归为 `upstream_blocked` → 步骤 FAIL。
6. **时间点旁证**：故障时刻（01:58:19–01:58:22Z）另一槽 s 的日志在 01:58:03Z 出现多条
   `platform probe attempt persistence failed: context deadline exceeded` / `provider attempt evidence
   could not be journaled: context deadline exceeded`，显示 150 clients 压力下 PG/Redis 侧存在约 2s 级
   超时抖动；这与权威读取 50ms 预算在高负载下偶发超时一致。

## 证据边界（诚实说明）

- 211 网关容器 `llm-gateway-211-b` 的 json-file 日志（10MB×3）在故障发生后已被轮转：当前最早日志为
  `2026-12-22T02:07:29Z`，故障时刻 01:58:19–22Z 的原始日志（包含 `router: URSM v2 ...` / Redis 错误文本）
  **已不可得**；因此根因是「指标 + 决策 trace + 请求日志 + 代码路径」四方面证据链的推断，
  不能给出当时的精确 Redis/PG 错误字符串。
- 同一时段 s 槽的日志只保留了后台任务与监控探针日志（未出现该 request_id，主流量在 b 槽）。


## 后续修复（owner 授权后，full #4 前完成）

- owner 授权后已修复并部署：提交 `2a1ff40106`（`fix(routing): URSM v2 authoritative 读取瞬时失败有界重试 + 闸关/读失败区分`）。
  - 新增 `domains/streaming/executors/router_ursm_read.go`：`ReadyWithError` 与
    `FilterAndScoreReadyWithSource` 瞬时读失败有界重试（3 次，单次预算 50/100/150ms，退避 20/40ms）；
    闸门显式关闭（`ready=false, err=nil`）不重试；新增指标
    `llmgw_ursm_v2_authoritative_read_total{phase,event}`。
  - `domains/streaming/executors/router.go` 接入 helper；新增 `router_ursm_read_retry_test.go` 6 条测试。
  - 验证：`go build ./...`、`go vet ./domains/streaming/executors/`、
    `go test ./domains/streaming/executors/ -count=1`（ok 30.6s）、runner 56 单测、preflight --live 均通过；
    负控撤掉重试后 2 条测试当场红、恢复即绿。
  - 部署：标准脚本部署 build 3531（`2a1ff401`），部署后 smoke 回归 PASS
    （`20261222T042220-614208000`，1503/1503/0）。
- 上述修复针对**瞬时读失败**；full #4 暴露的**并行部署启动无条件关共享闸**属于另一缺陷，
  见 `20261222-full-r4-L1-startup-gate-close.md`（已由提交 `5834557083` 修复）。

## 处置与建议（full #4 前已完成修复）

- **本轮未修改任何代码**：该失败落在 URSM v2 authoritative 的 fail-closed 设计路径上，修复涉及路由可用性
  语义（放宽/重试/降级），且 full 重试预算（初始 + 2 次重跑）已用尽，改动无法在本轮再做端到端验证，
  按「不伪造通过、不放宽断言」原则如实停在失败点。
- 可选修复方向（供 owner 选择，未实施）：
  1. 在 `Router.planCandidates` / `dispatchRoute` 对 URSM v2 权威读取的**瞬时错误**（区别于
     ready 闸显式关闭）做有界重试（如 1–2 次、几十毫秒退避），并补充可区分「闸关」与「读失败」的指标标签；
  2. 保持 fail-closed，但把「零候选/未触达上游」的 503 在 runner 侧列为允许的瞬态错误类（需 owner 明确
     修改验收口径；当前任务约束禁止自行放宽）；
  3. 仅观察：若后续 full 轮次不再复现，按 1/14386 的瞬态抖动登记为已知风险。
- 需要 owner 决策：是否授权修复该根因，以及是否追加第 4 轮 full（任务约定「最多 2 轮 full 重试」已用完）。

## 证据路径

- 仓库报告：`05-reports/run-summary.json`、`05-reports/campaign-summary.md`、
  `05-reports/rounds/03-L2-healthy/summary.json`、`05-reports/rounds/03-L2-healthy/mock-snapshot.json`、
  `05-reports/env-up.json`、`05-reports/env-down.json`、`05-reports/seed.json`。
- 32 主机原始请求记录：`/tmp/gwload-runner-20261221/results/20261222T012619-920596000/03-L2-healthy/requests.jsonl`。
- 运行日志：`/tmp/gwload-ci-full3.log`（full 第 3 轮）、`/tmp/gwload-deploy-fix.log`（build 3530 部署）、
  `/tmp/gwload-smoke-postdeploy.log`（部署后 smoke 回归）。
- 211 只读查询对象：`request_logs_with_current_month`、`routing_decision_log_with_current_month`、
  `route_incident_events`（request_id `d59477251e04b706e394930534fa349d`）。
