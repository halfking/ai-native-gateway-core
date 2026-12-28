# 二轮规划余项复核与 failure_burst 属主决策包（L577／第 445 轮，2026-12-29）

> 范围：交接文档 `docs/handoff/code-alignment-20261228-round2-handoff.md` §二-7 余项与 §5.2-3 本机环境项复核。
> 基线：`9a83dabffc`（origin/main）。本轮只增 1 条测试、写本文档；零产品代码改动、零 schema、零凭据、零部署 211／245、无新开关。

## 一、§二-7 余项逐条状态

### 1.1 `large_ingress` 测试未走 `Wrap` 接线 —— 本轮闭合

- 问题：`domains/streaming/large_ingress_truthful_errors_test.go` 原仅直调私有 `rebindArchive`（`TestIngressRebindDeadlineKeepsCapturedSize`），未覆盖 `LargeIngress.Wrap` 经 `resolveArchiveSession → rebindArchive` 的真实接线与 503 响应面。
- 改动：同文件新增 `TestIngressRebindFailureThroughWrapSpeaksTheFacts`（+67 行）：
  - 真 `largebody.NewStore(t.TempDir())`；在 `<root>/tenant-1/gw/gw_rebindfail` 放普通文件占位，使 `store.Rebind` 在 `Capture` 之后返回非超时错误；
  - 经 `NewLargeIngress(h, store, LargeIngressConfig{}).Wrap(inner).ServeHTTP` 走完整 `Wrap` 路径（`X-Gw-Session-Id: gw_rebindfail` + 租户校验 key `tenant-1`）；
  - 断言：内层 handler 未被调用；`503`；`code=session_archive_unavailable`、`type=server_error`；`debug.retryable=true`；无 `preprocess_budget_seconds`（非超时分支不得报成超时）；`X-Gw-Archive-Id` 保留（拒绝时仍给出恢复引用）。
- 实跑：`go test ./domains/streaming/ -run 'TestIngressRebindFailureThroughWrapSpeaksTheFacts|TestIngressRebindDeadlineKeepsCapturedSize' -count=1 -v` ⇒ 两条均 PASS（ok 1.135s，新测约 0.21s）；`gofmt -l` 该文件零输出。
- 变异负控：把 `large_ingress.go` 的 `rebindArchive` 末尾 `return largebody.Ref{}, false` 改为 `return src.Ref, true` ⇒ 新测 FAIL（`rebind failure must not forward to the inner handler`）；恢复后还原文件 sha256 逐字一致（`335a8b7240647d99…`）。

### 1.2 `model_alternatives_iq_gate_test` 锁死缺陷 —— 已由并行提交闭合

- 并行提交 `24de6d2506`（fix(autoroute): IQ表闸改为fail-open）已将 `autoroute/model_alternatives.go` 的表外模型分支从 `ErrNoCandidates` 改为 `initialIQ = 0`（fail-open）；同提交重写 `autoroute/model_alternatives_iq_gate_test.go` 钉住「表内模型走 IQ 过滤、表外模型 fail-open 返回表内备选」两种形态。当前 HEAD 复核该行为仍在。本轮无需改动。

### 1.3 `failure_burst` 是否纳入 429 —— 只读事实与属主决策包（不改代码）

现状事实（基线 `9a83dabffc`）：

- 告警实现：`domains/hooks/observability/telemetry/failure_burst.go` 的 `failureBursts.observe` 仅当 `Success=false`、`ErrorKind` 非空、`RequestID` 合法（≤128）且 `RequestStatus=RequestStatusFailure` 时进入；**kind 白名单硬编码 13 个**：
  `empty_response`、`stream_error`、`stream_timeout`、`stream_read_error`、`eof_without_done`、`output_policy_blocked`、`context_budget_exceeded`、`request_processing_timeout`、`no_candidate`、`provider_circuit_open`、`transient`、`upstream_quota_permanent`、`conversion_error`。
- 白名单**不含** `rate_limit`，也不含 `rate_limit_observed`（errorsx 的「不惩罚节点」独立 kind）。
- 触发语义：同一 kind 在 5 分钟窗内出现第 5 个**不同** `RequestID` 且距上次告警 ≥5 分钟 ⇒ 返回 true。
- 消费点：`domains/hooks/observability/telemetry/client.go` 的 `EmitRequestLog` ⇒ 仅 `slog.Warn("gateway request failure burst", "error_kind", …, "window_seconds", 300, "min_requests", 5)`，无钉钉/Webhook 外发、无状态机副作用。
- 429 现有治理不在该白名单面：`domains/dispatch/rate_limit_queue.go` 只对 `errorsx.KindRateLimit` 排队；`domains/dispatch/forwarder.go` 对 `rate_limit` 走节点惩罚/故障切换；`domains/credential/*` 有断路器。即上游 429 风暴当前**不会**产生 `failure_burst` 告警日志。

属主决策选项（本轮不拍板、不改代码）：

| 选项 | 动作 | 收益 | 代价/风险 |
|---|---|---|---|
| A（维持现状） | 不加 `rate_limit` | 429 由排队/惩罚/断路器治理，告警面只留「非限流类」硬故障，噪声低 | 多供应商同时 429 风暴（所有候选耗尽）时无 burst 告警信号，只能靠指标/日志检索 |
| B（纳入 `rate_limit`） | 白名单加 `rate_limit` | 上游限流风暴与硬故障一样被 `slog.Warn` 报出 | 429 属预期限流，突发阈值 5 分钟内 5 条易常态触发，可能淹没真故障告警 |
| C（纳入但合并/调阈） | 增加 `rate_limit` 与 `rate_limit_observed` 单独计数或更高阈值/更长窗口 | 既可见风暴又不与硬故障混淆 | 需改 `failureWindow` 结构或白名单分支，新增配置面与测试面 |

建议（仅建议、待属主确认）：若 429 已有独立指标与断路器视图，倾向 A；若值班需要「所有候选全灭 429」的即时告警，倾向 C 而非 B（不要把限流当硬故障同阈值）。

## 二、§5.2-3 本机环境项复核（只读）

| 项 | 上轮登记 | 本轮实跑（基线 `9a83dabffc`） | 结论 |
|---|---|---|---|
| 插件进程族测试（`cmd/gateway` 4 项：`TestPluginControllerProductionReadiness`／`TestPluginLifecycleE2EIsolated`／`TestPluginLifecycleLegacyStartAllDeactivateIsolated`／`TestPluginLifecycleControllerStartIsolated`） | unix socket 握手超时 | `go test ./cmd/gateway/ -run '…4 项…' -count=1 -timeout 180s` ⇒ **ok 31.746s** | 环境项闭合（本轮不再超时） |
| `plugin-runtime/controller`（含真实进程 reload/upgrade/crash 等） | 同上（handoff 记 6 项） | 整包 `go test ./plugin-runtime/controller/ -count=1 -timeout 300s` ⇒ **ok 13.347s** | 环境项闭合 |
| `domains/health` `TestHTTPChecker_InvalidURL` | 本机 DNS 可解析占位域名 | `go test ./domains/health/ -run '^TestHTTPChecker_InvalidURL$' -count=1 -v` ⇒ **FAIL**（`http://invalid-host-does-not-exist-12345.com` 解析成功返回 nil；`not-a-url`、`://missing-scheme` 仍报错） | 沿用环境项（本机 DNS 行为依赖，非代码回归） |

注：上项 `domains/health` 失败属测试对占位域名不可解析的假设在本机 DNS 下不成立；修复方向是换稳定不可解析域名或改注入 resolver，属测试环境裁定，本轮未改。

## 三、边界与遗留

- 零产品代码改动（仅测试 1 文件 + 本审计文档）；零 schema、零凭据、零部署 211／245、无新开关。
- 遗留待属主拍板：`failure_burst` 是否纳入 429（选项 A/B/C 见 §1.3）。
- 既有基线红沿用（并行车道，不代修不代登记）：`TestGofmt`（`admin/supplier_credential_mask_test.go`）、`TestDocsSnapshotLedgerMatchesReality`（4 份并行未登记文档）。
- handoff §二 1–9 至此全部收口；后续仅剩既有 owner 待决项与并行车道 WIP。
