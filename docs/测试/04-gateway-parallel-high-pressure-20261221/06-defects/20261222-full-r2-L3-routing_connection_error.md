# 2026-12-22 full 压测缺陷记录（既有 211 目标）

本文件记录 2026-12-22 06:00 CST 定时任务在现有 211 网关 / `llm_gateway` 库上执行 smoke→full 过程中
发现的前两处问题（均已修复并部署）。第三处问题（full 第 3 轮 `concurrent`）见同目录
`20261222-full-r3-L2-concurrent-no-candidates.md`。所有数据查询均为只读；未删除任何历史测试数据。

## 缺陷 1：full 第 1 轮 —— L2 60 clients 突发触发入口并发槽 429（已通过部署 sizing 修复）

- 发生步骤：full 第 1 轮 `02-L2-healthy`（60 clients / 600s）。
- 现象：79 total / 47 fail（`ingress_capacity:47`），`stopped_reason=error_rate_window:1.0000`，整轮 FAIL。
- 根因：网关 `LargeIngress` 预处理并发槽（`domains/streaming/large_ingress.go`，
  `ingress_capacity_exceeded` 429）。211 在役槽未显式设置
  `LLM_GATEWAY_INGRESS_MAX_CONCURRENT`，使用网关内置默认值（4），无法承载 60→200 clients 突发。
- 处置（环境 sizing，非代码缺陷）：
  - 使用标准脚本 `scripts/deploy-211.sh`（`DD_LOCAL_IMAGE_BUILD=0`：本机 docker 为 arm64），
    以 `LLM_GATEWAY_INGRESS_MAX_CONCURRENT=256` 部署 211 蓝绿双槽；部署脚本把该变量持久化到
    `gateway.env` / `secondary.env`，两容器 env 均为 256。
  - full 第 2 轮起 L2 20/60/150/200 clients 四步全部 PASS（200 clients 步：16118/16118，p95 11076.5ms）。
- 证据：full 第 2 轮 `05-reports/rounds/02-L2-healthy/summary.json` 等。

## 缺陷 2：full 第 2 轮 —— L3 单条 503 `routing_connection_error`（候选解析 DB 瞬时连接错误无重试）

### 基础事实

- run_id：`20261221T232514-096579000`（full，target=existing211，2026-12-22 07:25 CST 启动）。
- 失败步骤：`05-L3-healthy`（60 clients / 1800s）：
  - total=37534，ok=37533，fail=1（ok_rate=0.999973；error_classes=`{"gateway_5xx": 1}`），
    p95=4165.1ms，p99=5479.1ms，stopped_reason=null，runner_rc=1；随后 full 立即 FAIL 退出，
    L4/L5/L6/L7 未执行，`reconciliation_status=null`。
- 失败请求：
  - 客户端记录（32 主机 `requests.jsonl`）：`ts_utc=2026-12-22T00:31:02Z`、client_id=24、
    `client_request_id=gwload-req-1046798034-24-9-32`、
    `server_request_id=1df0c2f29f597aa3cd4ccf46c8e8a062`、tenant=`gwload-tenant-02`、
    model=`__gwload_20261221__pro-gamma`、endpoint=chat、tier=long、shape=code、turn=9、
    status=503、error_class=`gateway_5xx`、latency_ms=2703.95、credential_id=unknown。
  - 211 只读查询 `request_logs_with_current_month`：`ts=2026-12-22 08:31:05.081637+08`、
    `error_kind=routing_connection_error`、`failure_stage=upstream`、
    `failure_detail_code=routing_connection_error`、`latency_ms=1152`、
    credential_id/provider_id 为空、`routing_attempts` 为空、`success=f`。
  - `routing_decision_log_with_current_month`：`ts=08:31:05.071739+08`、`candidates_tried=0`、
    `latency_ms=1072`、`success=f`、`error_class=routing_connection_error`、`decision_trace={}`；
    全 `routing_decision_log_with_current_month` 中 `routing_connection_error` 仅此 1 条。
  - `request_stage_events`：seq6 `route_resolve success`（candidate_count=0，08:31:04.989226+08）；
    seq7 `request_complete failed`（error_kind=`routing_connection_error`、client_status=503）。
  - `route_incident_events`：id=3267573，incident_id=`1cc33959-487b-46a9-8b1f-59ca45d139ae`，
    event_type=opened，failure_kind=`routing_connection_error`，failure_stage=upstream，failure_streak=1。

### 根因分析（证据 + 代码）

1. `domains/streaming/routing_errors.go#classifyRoutingError` 把 `GetCandidates` 返回的任意含
   `connection` / `timeout` / `deadline exceeded` 文本错误（或 `errors.Is(context.DeadlineExceeded)`）
   归为 `routing_connection_error`（HTTP 503）。
2. `provider/client.go#isRetryableDBError` 原先只认手挑子串（`connection refused` / `connection reset` /
   `connection closed` / `timeout` / `i/o timeout` / `broken pipe` / `no such host`）+
   `errors.Is(context.DeadlineExceeded)`，**窄于** `classifyRoutingError` 的连接族。pgx/网络生产中实际
   形态如 `use of closed network connection`、`terminating connection due to administrator command`
   （57P01）、`server closed the connection unexpectedly`、`failed to acquire connection` 等会被归因为
   `routing_connection_error` 却不被 `isRetryableDBError` 接受。
3. `isRetryableDBError` 同时是两处兜底的闸：
   - `loadCandidatesByModalityDB` 的 3 次重试（只对 retryable 错误重试）；
   - `getCandidates` 的陈旧/中断缓存兜底 `canServeStaleCandidateCache` /
     `canServeCandidateCacheDuringOutage`（同样要求 `isRetryableDBError(err)` 为真）。
4. `fetchCandidatesDB` 先调 `resolveModelDB`（内含 `aliasRawNamesDB` 的多条 `QueryRow`/`Query`），
   该段**没有任何重试**；只有后续 `loadCandidatesByModalityDB` 有重试。一次失效的池连接落在
   `resolveModelDB` 上会直接返回错误 → 503。
5. 运行期指标佐证（211-a 容器自 07:00 CST 启动至诊断时，覆盖 full 第 2 轮）：
   `llmgw_routing_candidate_diagnostics_total` 仅 `cache_empty=228`、`db_empty=1043`，
   `db_query_retry` / `db_unavailable` / `db_outage_stale` / `stale_cache_empty` 均为 0；
   candidates 熔断未打开。⇒ 该次错误未进入重试，也未触发陈旧缓存兜底，与「判据窄于归因」一致。
6. 平台侧（诊断时只读核查）：`statement_timeout=0`、`idle_session_timeout=0`、
   `max_connections=500`；PG 启动时间 2026-12-17 03:23:15+08（未重启）；网关 DSN 为
   `@acc-pg17:5432/llm_gateway?sslmode=disable`（无额外 timeout 参数）；
   `LLM_GATEWAY_REPLICA_COUNT=2`（每槽连接池上限 16）。
7. **日志诚实边界**：故障发生在 00:31 UTC；211 网关容器日志（json-file 10m×3，期间大量日志）只保留
   00:48:23–00:58:53 UTC；PG 容器日志（100m×3，约 96MB/5min）只保留 08:44–08:59 CST。故**确切错误文本已
   被轮转，无法从日志直接取证**；上述根因由错误码/路由决策/阶段事件/指标/代码五方面证据链推导。

### 修复（提交 `ca8f885d36168ddfa29a36d154520f21747a87e1`）

- `provider/client.go`：
  - `isRetryableDBError` 对齐 `classifyRoutingError` 的连接族：新增 `connection`、
    `deadline exceeded` 文本判据（保留 `errors.Is(context.DeadlineExceeded)`、`timeout`、
    `broken pipe`、`no such host` 等）。
  - 新增 `candidateResolveMaxAttempts=3` 与 `retryResolveRead(ctx, fn)`：瞬时 DB 错误重试
    （50ms/100ms 退避），记录既有事件 `recordCandidateDiagnostic("db_query_retry")` 与
    `[candidate_diag] resolve model db retry` 告警日志；`fetchCandidatesDB` 改为通过它调用
    `resolveModelDB`（覆盖 `aliasRawNamesDB`）。
- `provider/client_failsafe_test.go`：
  - `TestIsRetryableDBError` 新增 7 个用例（5 个连接/超时族 → true，2 个 schema 族 → false）。
  - 新增 4 个 `retryResolveRead` 测试：瞬时错误重试成功、非重试错误只试 1 次、最多 3 次、
    ctx 取消立即返回 `context.Canceled`。
- 验证：
  - 负控：把 `isRetryableDBError` 回退为旧列表 ⇒ `TestIsRetryableDBError` 5 个新用例 +
    `TestRetryResolveReadRetriesTransientError` 当场红；恢复后绿。
  - `gofmt -l` 两文件零输出；`go build ./...` EXIT=0；`go vet ./provider/` 零输出；
    `go test ./provider/ -count=1` ok；`go test ./domains/streaming/ -run 'Routing|Candidate' -count=1` ok。
  - `python3 -m py_compile`（runner + mock）+ runner 单测 56 tests OK；
    `preflight --live` PASS（11/11）。
  - 部署：标准脚本 `scripts/deploy-211.sh`（`DD_LOCAL_IMAGE_BUILD=0
    LLM_GATEWAY_INGRESS_MAX_CONCURRENT=256`），test-gate 选中 `./provider` 全绿。

### 遗留（未验证 / 待观察）

- 该修复行为需在 211 部署后由 full 第 3 轮（本文件后续补记）与生产指标
  `llmgw_routing_candidate_diagnostics_total{event="db_query_retry"}` 验证是否被触发。
- 因日志轮转，**无法确证**当时出错的具体 DB 查询是 `resolveModelDB`/`aliasRawNamesDB` 还是
  `loadCandidatesByModalityDB` 第 3 次失败后的连接类错误；本次修复同时覆盖这两条路径。
- 网关两槽副本共用同一 PG；若后续出现 PG 侧连接中断（如人工 terminate/网络抖动），本次改动把单请求
  503 变为有界重试/陈旧缓存兜底，但不解决底层连接中断本身。
- **full 第 3 轮复核（`20261222T012619-920596000`，2026-12-22 09:26 CST）**：运行至
  `03-L2-healthy`（150 clients）前累计 43066 请求未再出现 `routing_connection_error`（该轮唯一失败为
  另一起 `concurrent` 问题，见同目录第三处缺陷文档）；活动槽指标
  `llmgw_routing_candidate_diagnostics_total{event="db_query_retry"}=0`，即修复后的重试路径本轮未被触发，
  行为正确性由单测与负控覆盖。
