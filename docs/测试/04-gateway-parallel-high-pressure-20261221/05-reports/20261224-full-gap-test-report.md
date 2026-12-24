# 网关并行高压压测：设计对照补强与 full L1–L7 执行报告（2026-12-24 / 2026-12-25）

- 目标环境：`existing211`（`http://192.168.31.211:8783`，在役构建 `2.6.21-a706a974-20261224-3548`，build_seq 3548）
- 执行边界：不重建隔离栈、不改 211 schema/settings/凭据、不调用真实 provider、仅使用 mock 池（`.30` 19080–19091）与 campaign 前缀数据（`gwload-*`）；所有只读取证在 211 `acc-pg17/llm_gateway` 完成
- 证据与口径：`05-reports/run-summary.json`、`05-reports/runs/20261224T102130-416952000/run-summary.json`、`05-reports/reconciliation.json`、`05-reports/rounds/*`、`05-reports/routing-reliability/*`
- **总结论：未通过（FAIL）**。full 执行到第 15/16 步（L6 soak）以 FAIL 结束，L7 由编排器因基础设施错误（rotation_error）跳过；随后对 full 窗口执行只读回顾对账（L7），结果 **8 PASS / 2 FAIL / 1 UNKNOWN**，总体仍为 **FAIL**。未将任何 FAIL/UNKNOWN 记作通过；full 与 R-LIVE 首跑的断言口径未放宽（R-12 首跑暴露的 2 处 harness 缺陷属脚本错误修正：`affected_sessions` 映射与故障端口尝试上限改按受影响流量 1.5× 缩放；首跑原始读数 19090=357 / 固定上限 160 仍保留在 §3.2，修复后重跑结果仍为 FAIL）。

## 1. 执行总览

| 项目 | run_id | 结果 | 关键读数 |
|---|---|---|---|
| 离线门禁 | — | PASS | `py_compile` 通过；`unittest` 105 条（`test_campaign.py` + `test_routing_reliability.py`，含 R-12 修复回归）全绿 |
| 只读预检 | — | PASS | `preflight --live` 11/11：活跃槽 8783 healthz 200、schema 20/20、`.30/.32` Python 与 curl 就绪 |
| smoke | `20261224T084244-011058000` | **PASS** | 3 步共 2,222/2,222/0；healthy 773、500 注入 347、recovery 1,102；p95 1,932/6,952/2,114 ms |
| R-LIVE 全 12 场景（首跑） | `20261224T164710-44238` | **FAIL（5 PASS / 7 FAIL）** | 5 个 PASS；5 个仅 switchback 断言 FAIL（warmup/fault 全 PASS）；R-11/R-12 因 `.30` SSH banner timeout `scenario_exception` 未真正执行 |
| R-LIVE 补跑（R-11、R-12） | `20261225T005313-15463` | **FAIL（0 PASS / 2 FAIL）** | 两场景均真正执行完毕（首跑的 `.30` SSH banner timeout 未再出现）；R-11 仅 switchback FAIL（0/3），R-12 暴露 2 处 harness 缺陷（见 §3.2），修复后重跑见下 |
| R-LIVE 补跑 R-12（harness 修复后） | `20261225T012115-14139` | **FAIL** | warmup 95/95、sticky 40/40；fault 2,607/2,607 ok（max 95.7s ≤ 135s；attempts PASS：732×1.5=1,098 上限，19090=293）；recovery 4,185/4,185 ok，switchback 6/13（0.4615 < 0.8，549.5s / 540s）：99563/99573 各 3/3 回归，99569/99570 共 7 个未回归 |
| full L1–L7 | `20261224T102130-416952000` | **FAIL** | 18:21:30 → 00:46:11 CST（6h24m41s）；执行 15/16 步：8 PASS / 7 FAIL；runner total=299,032 ok=295,079 fail=3,953（98.68%）；mock total=280,660 success=279,096 error=1,564；L7 inline 跳过，回顾对账 FAIL（8 PASS / 2 FAIL / 1 UNKNOWN） |

> **相对 12-22 的覆盖进展**：此前 full 从未执行到 L3 之后（full #9 停在 L4），L5/L6/L7 全部无真机证据。本轮 **L5 全部 7 个场景、L6 soak、L7 对账均首次获得真机执行/取证结果**（部分为 FAIL/UNKNOWN，不是通过）。

## 2. 方案对照与 harness 补强（已落盘）

详见 `01-test-cases/20261224-gap-analysis-and-supplement-plan.md`。本轮落地的补强与文档：

| # | 设计缺口 | 补强内容 | 落点 |
|---:|---|---|---|
| 1 | 失败即中断，L5–L7 永远漏跑 | `GWLOAD_KEEP_GOING=1`：流量/证据/对账失败继续；infra/guard/auth/exit 2 立即停；总体仍 FAIL | `runner/campaign_ctl.py` |
| 2 | J4 资源曲线缺失 | existing211 每步后台 15s 采样（docker stats、`/metrics`、PG/Redis、WAL 事件）；报告聚合峰值为「COLLECTED」（15 步 / 1,289 次采样） | `runner/campaign_ctl.py`、`campaign-summary.md` |
| 3 | L5 注入未被证据校验 | `fault_evidence`：注入端口 profile/计数/错误校验；healthy/recovery 要求 12 端口均 `healthy` 且被真实请求；snap 不可用记 UNKNOWN | `campaign_ctl.py`、`test_campaign.py` |
| 4 | quota 注入被 errorsx 归为 rate_limit | 改为 token-window periodic（402 + 周期重置；300s 窗口） | `campaign_lib.py` |
| 5 | smoke recovery 30s 短于冷却 | smoke recovery 30s→90s；full 保持 1200s | `campaign_lib.py` |
| 6 | 三层断言未感知白名单 | 感知 `billing.three_tier_tenant_whitelist`：不在白名单要求 org/user=0（not_whitelisted），在白名单要求严格对齐，部分覆盖 UNKNOWN | `reconcile.py` |
| 7 | ghost 笼统 | 拆分 `failed_billed` 与 `missing_request_log`，任一 >0 仍 FAIL | `reconcile.py` |
| 8 | 旧运行态阻断 seed | seed 前对 `gwload-cred-*` 调 `reset-state`（仅 campaign 凭据） | `seed_campaign.py` |
| 9 | 跨轮对账串签 | report 仅在 `reconciliation.run.run_id == 当前 run_id` 时采纳对账 | `campaign_ctl.py` |
| 10 | R-08..R-12 未跑 | 完整 R-LIVE 12 场景补跑 | `routing_reliability.py` |

## 3. R-LIVE 路由可靠性套件

### 3.1 首跑（`20261224T164710-44238`，16:47–18:02 CST）

- PASS（5）：R-01-healthy、R-03-slow、R-05-concurrency-503、R-06-quota-periodic-402、R-09-network-refused
- FAIL（5，均为断言失败，warmup/fault 成功率和注入检查全部 PASS，仅 recovery 无法在原轮询窗内切回原凭据）：
  - R-02-transient-500：switchback `0/4`（0.0 < 0.8），elapsed 487.3s / max_wait 480s
  - R-04-rate-429：switchback `0/3`，elapsed 487.8s / 480s
  - R-07-quota-permanent-402：switchback `0/5`，elapsed 483.9s / 480s
  - R-08-auth-401：switchback `0/4`，elapsed 1,083.0s / 1,080s
  - R-10-all-down：switchback `8/12`（0.6667 < 0.8），elapsed 601.0s / 600s
- FAIL（2，基础设施）：R-11-oscillation、R-12-mixed-heavy 均为 `scenario_exception`：`mock http batch failed rc=255 expected=12 got=0: Connection timed out during banner exchange`（`.30` SSH banner timeout，场景未真正执行）
- 取证归因：R-02/04/07/08/10 的原凭据恢复时间（5min node_probe 抑制、429 绑定退避升级、quota_permanent 30min 级恢复、auth 5→10→20min 级退避）超过 480–1080s 轮询窗；且粘性 `TTFBTracker` 5min 无样本会打破粘性，会话在被备份凭据接管后不会自动回钉（与 12-24 首轮取证一致）。属产品/场景参数匹配问题，不修改断言伪造通过。

### 3.2 R-11 / R-12 补跑

> 补跑 run：`20261225T005313-15463`（R-11 + R-12，00:53–01:17 CST）。R-12 首跑暴露 2 处 harness 缺陷（见下），修复后单独重跑 R-12：`20261225T012115-14139`。

**R-11-oscillation**（`20261225T005313-15463`，00:53–01:02 CST）：**FAIL**
- warmup：20/20 ok（1.0）；`sticky_stable` UNKNOWN（「no session had ≥2 matched ok requests」，单会话样本不足）。
- fault-c1：219/219 ok；故障端口 19081 delta=11（≤ 40），sibling 215 次 —— PASS（注入生效且未被反复打故障口）。
- recovery-c1：1,884/1,884 ok（1.0），但 **`switchback` FAIL 0/3（rate 0.0 < 0.8）**；`switchback_detected` FAIL：`detected=False elapsed_seconds=495.8 max_wait=480 chunks=18 ratio=0.0`。3 个 pinned 会话（原凭据 99564）均未回到 99564，latest 分别为 99566 / 99571 / 99567。
- cycle 1 失败后停止（`stopped after cycle 1 failure`），cycle 2 未执行。
- 归因：与首跑 R-02/04/07/08/10 同形态 —— warmup/fault 全 PASS，仅恢复期 switchback 超过 480s 轮询窗；属产品恢复时序与场景窗参数失配，不是 SSH 异常。

**R-12-mixed-heavy 首跑**（`20261225T005313-15463`，01:03–01:17 CST）：**FAIL（含 2 处 harness 缺陷）**
- warmup：181/181 ok；40/40 粘性稳定；`db_coverage` UNKNOWN（144/181 匹配）。
- fault（40 客户端 × 300s；19080 server_error / 19086 rate_limited / 19087 periodic quota / 19090 concurrency reject）：2,466/2,466 ok，max 37.1s ≤ 135s，siblings 2,216 —— 业务全被吸收。
- **缺陷 1**：`execute_scenario` mixed_heavy 分支把 `port_by_cred`（cred→port）当 port→cred 查询，`affected_sessions=[]` ⇒ `affected_requests=0`，`switchback` 变 UNKNOWN（no affected sessions tracked），`switchback_detected` 以 ratio 0.0 误报 FAIL。
- **缺陷 2**：fault 沿用固定上限 `max_fault_port_requests=heavy_clients*4=160`，而代码自身注释已说明上限应随受影响流量缩放（R-05 用 `max_fault_port_attempts_per_affected=1.5`）。实测 14 个 pinned 会话在故障期发 764 条受影响请求；4 个故障端口合计 496 次尝试（19080=71、19086=58、19087=10、19090=357），19090 的 357 次 = 受影响请求的 0.47 倍，按缩放口径（allowed=1,146）未越界。
- 修复（`runner/routing_reliability.py` + `runner/test_routing_reliability.py`，离线 105 测全绿）：
  1. 新增纯函数 `affected_sessions_for_ports`（按 cred→port 反查故障端口会话）并用于 mixed_heavy 分支；
  2. R-12 fault 改为 `max_fault_port_requests=null` + `max_fault_port_attempts_per_affected=1.5`（与 R-05 同口径）；
  3. 新增回归用例 `test_affected_sessions_for_ports_maps_cred_to_port` 与 R-12 规格断言（`max_fault_port_attempts_per_affected == 1.5`、`max_fault_port_requests is None`）。
- 修复后重跑 R-12（`20261225T012115-14139`，01:21:15–01:36:14 CST，run_seed 32810）：**FAIL**
  - warmup：95/95 ok（1.0），`db_coverage` 1.0（PASS），`sticky_stable` 40/40 PASS。
  - fault：2,607/2,607 ok（1.0）；`bounded_latency` max 95.7s ≤ 135s；`fault_port_attempts_bounded` PASS：delta {19080:105, 19086:11, 19087:21, 19090:293}，`affected_requests=732 × 1.5 ⇒ max_allowed=1,098`；sibling 2,372；注入错误 19080=58 / 19086=11 / 19087=20 / 19090=76。
  - recovery：4,185/4,185 ok（1.0）；**`switchback` FAIL 6/13（rate 0.4615 < 0.8）**、`switchback_detected` FAIL（`detected=False elapsed_seconds=549.5 max_wait=540 chunks=15 ratio=0.4615`）。
  - 明细：13 个受影响会话 = 99563(19080) 3 + 99569(19086) 3 + 99570(19087) 4 + 99573(19090) 3。回到原凭据的 6 个会话全部来自 99563（server_error）与 99573（concurrency reject）各 3/3；**99569（rate_limited）3 个 → latest 99573/99565/99567，99570（periodic quota）4 个 → latest 99565/99572/99564/99566，540s 窗内均未回归**（与 R-04/R-07 首跑一致：rate 限流与周期配额路径的 switchback 超窗）。
  - 本次修复后两处 harness 缺陷不再出现（`affected_sessions` 13 个、attempts 检查按缩放口径 PASS），R-12 的 FAIL 只由真实 switchback 未达 80% 触发。
  - 清理：env-down 已停 12 个 mock（`still_up_ports=[]`）、`.32` keys 文件删除（`keys_file_removed=true`，17:36:20Z）；211 healthz 200，在役构建仍为 `2.6.21-a706a974-20261224-3548`（未部署、未改 211）。

## 4. full L1–L7 结果（`20261224T102130-416952000`）

### 4.1 各步骤

| 步骤 | scenario | clients | 计划/实际 | total | ok_rate | p95 / p99 (ms) | error_classes | 结论 |
|---|---|---:|---|---:|---:|---|---|---|
| 00-L1-healthy | healthy | 20 | 600s（实耗 605s） | 7,136 | 1.0 | 2,132 / 2,554 | {} | PASS |
| 01-L2-healthy | healthy | 20 | 600s（实耗 607s） | 7,129 | 1.0 | 2,200 / 2,591 | {} | PASS |
| 02-L2-healthy | healthy | 60 | 600s（实耗 606s） | 10,827 | 1.0 | 5,002 / 7,458 | {} | PASS |
| 03-L2-healthy | healthy | 150 | 600s（实耗 608s） | 12,074 | 1.0 | 11,385 / 13,415 | {} | PASS |
| 04-L2-healthy | healthy | 200 | 600s（实耗 610s） | 11,874 | 1.0 | 14,886 / 17,190 | {} | PASS |
| 05-L3-healthy | healthy | 60 | 1800s（实耗 1812s） | 30,523 | 1.0 | 5,198 / 7,219 | {} | PASS |
| 06-L4-healthy | healthy | 150 | 7200s（221s 早停） | 3,414 | 0.9786 | 19,827 / 30,606 | timeout=73 | **FAIL** |
| 07-L5-single_provider_500 | single_provider_500 | 150 | 1200s（实耗 1213s） | 18,424 | 1.0 | 15,026 / 18,417 | {} | PASS |
| 08-L5-single_provider_slow | single_provider_slow | 150 | 1200s（实耗 1247s） | 18,207 | 0.9573 | 29,536 / 30,790 | timeout=777（场景允许） | PASS |
| 09-L5-rate_429 | rate_429 | 150 | 1200s（实耗 1218s） | 17,714 | 0.9934 | 14,549 / 23,730 | timeout=117 | **FAIL** |
| 10-L5-quota_exhausted | quota_exhausted | 150 | 1200s（实耗 1271s） | 18,107 | 0.9997 | 15,880 / 20,550 | timeout=6 | **FAIL** |
| 11-L5-all_bad | all_bad | 150 | 1200s（135s 早停） | 169 | 0.0 | 30,852 / 30,892 | timeout=150, upstream_blocked=19 | **FAIL** |
| 12-L5-broken_stream | broken_stream | 150 | 1200s（实耗 1263s） | 15,813 | 0.8358 | 19,405 / 23,462 | upstream_blocked=2,594, timeout=3 | **FAIL** |
| 13-L5-recovery | recovery | 150 | 1200s（867s 早停） | 9,581 | 0.9842 | 19,744 / 30,339 | timeout=151 | **FAIL** |
| 14-L6-soak_mixed | soak_mixed | 60 | 21600s（10797s 早停） | 118,040 | 0.9995 | 9,402 / 12,932 | timeout=63 | **FAIL** |
| 15-L7-converge | converge | 0 | 60s / 未执行 | — | — | — | — | **NOT_EXECUTED（回顾对账 FAIL）** |

### 4.2 失败全景与分步取证

失败总数 3,953 = **timeout 1,340** + **upstream_blocked 2,613**；客户端侧没有观察到 `rate_limited_upstream` / `quota_exhausted` / `gateway_5xx` 类错误（故障被网关路由/排队/兜底吸收或表现为超时）。其中 `single_provider_slow` 的 777 条 timeout 属该场景 `allow_error_classes` 允许项；其余 563 条 timeout 在对应步骤均为未允许错误。

1. **L4 healthy（73 timeout，全部集中在 11:45 UTC）**
   - runner 在 221s 时因 `error_rate_window:0.0508` 停止（计划 7200s 未跑满）。mock 端该步 3,435 请求全部成功（errors=0），fault_evidence 12/12 healthy PASS。
   - 73 条 timeout 中 44 条带 `X-Request-Id`；42 条能匹配 `request_logs`：其中 **30 条服务端记录 success**（p50 1.09s、30/42 延迟 <5s、12 条 5–29s、0 条 ≥30s），2 条在 request_logs 缺失。客户端却在 30s 超时。
   - 同分钟（11:45）出现 19 条「已 consume 但 request_logs 缺失」的账本差。
2. **L5-rate_429（117 timeout：12:27 12 条、12:32 1 条、12:45 104 条）**
   - 117 条中 12 条带服务端 request_id；匹配后的 12 条中 9 条 success，**8/12 服务端延迟 ≥30s（max 98.6s，p50 35.0s）**。与 L465 新上线的**限流排队**（最长 120s 预算、thinking 回送）一致：客户端 30s `ClientTimeout` 短于队列预算，且该步 `allow_error_classes` 未包含 `timeout` ⇒ 全部计为未解释失败，`error_rate_window:0.0510` 早停。
   - `.30` SSH banner timeout 导致该步 `mock_pool snapshot` 失败 ⇒ `fault_evidence=UNKNOWN`（`mock_snapshot_error` 记录）。
3. **L5-quota_exhausted（6 timeout / 18,107，0.03%）**
   - 均为 `chat` 端点、无 `X-Request-Id`（30s 未拿到响应头）；fault_evidence PASS（quota 角色 93 次错误）。按计划「零未解释失败」语义判 FAIL；未发现系统性 402/配额错误。
4. **L5-all_bad（150 timeout + 19 upstream_blocked；2m15s 早停）**
   - 150 请求在 13:08 全部 30s 超时；19 请求在 13:09 返回 503 `upstream_blocked`。75 条带 request_id 的 timeout 在 `request_logs` 全部为失败（success=0），服务端延迟 **78.5–93.0s（p50 85.5s）**。
   - 即全挂场景下首批请求并非快速 503，而是经历约 85–93s 的失败重试路径；之后熔断/无候选才快速返回 503。`.30` SSH banner timeout 使该步 mock snapshot 缺失 ⇒ fault_evidence UNKNOWN。
5. **L5-broken_stream（15,813 请求，ok 13,216 = 83.58%）**
   - 2,594 条 503 `upstream_blocked` 集中 13:11–13:13（延迟约 3s，属注入后的熔断/无候选期，且在 `allow_error_classes` 内）；fault_evidence PASS（flaky 端口 510 请求 / 510 错误）。
   - 仅剩 **3 条 timeout**（chat 端点，13:13/13:17/13:22，无 request_id）未在允许类内 ⇒ 严格零容忍口径判 FAIL。
6. **L5-recovery（151 timeout：13:35 13 条、13:45 138 条；864s 早停）**
   - 注入已 reset_all，mock 端 9,538 请求 0 错误，fault_evidence 12/12 healthy PASS。
   - 19 条 timeout 带 request_id：16 条匹配，**15 条服务端 success、15/16 延迟 <5s（p50 0.93s）**；与 L4 同形态：服务端记录成功，客户端 30s 读不到完整响应。
7. **L6-soak_mixed（运行 3h，118,040 请求，ok 117,977 = 99.95%，63 timeout）**
   - 63 条 timeout 分布：14:01–14:05 仅 8 条（轮换期 rate_429 slot 附近）；**16:45 单分钟 56 条**，触发 `error_rate_window:0.0538` 早停。
   - 9 条带 request_id 的 timeout：8 条服务端 success，7 条 <5s、1 条 33s、1 条 63s。
   - 轮换线程 `rotation_slots=5 / rotation_cycles=1`：第一轮 5 个 slot 完成后，第二轮开始调用 mock profile 更新时 `.30` SSH banner timeout，线程异常退出并记录 `rotation_error`（后续约 2.5h mock 停留在 healthy 恢复态），最终该 `rotation_error` 触发 `must_stop_after_step_failure` ⇒ **直接跳过第 16 步 L7**。
   - 该步 mock 总计 118,522 / success 118,152 / error 370；结束时快照可用。
8. **网关侧并发/持久化告警（值守证据）**
   - full 结束时 211 宿主机 load≈36.8–42.7（50 天未重启，同时运行数十个其他项目容器与并行车道容器）；`.30` load≈31、`.32` load≈50.7，均为共享主机、非资源独占。
   - 容器日志（`llm-gateway-211-b`，当前 json-file 轮转保留至 16:43:17Z 起）在 16:44–16:46Z 两分钟内出现：`request journey observation degraded ... recorder queue is full` 4,912 次、`request trace ... flush attempt failed` 789 次、`trace.FlushToPG: request log row not found` 768 次、`provider attempt outcome persistence failed` 312 次、`billing engine gate: config load failed, allowing (fail-open)` 655 次；`http_request duration_ms` 常见 3–4s（mock 仅 20–120ms）。
   - 正常场景基线 p50 在 20 客户端 2.1s、150 客户端 7.1–9.8s，说明网关/宿主机侧本身存在数秒级排队成本；早期窗口日志已轮转，无法回看 11:45/13:08 的容器日志（仅用 DB 证据）。

### 4.3 资源采样（J4/H2）

- 15 步共 1,289 个样本（interval 15s；各步 `resources.jsonl`）。峰值：gateway `llm-gateway-211-b` CPU ≈2,516%（12-L5-broken_stream 步；200 clients 的 04-L2-healthy 步为 ≈2,181%、150 clients 的 03-L2-healthy 步为 ≈2,375%）、RSS 最高 1,164.9 MiB、goroutines 最高 2,398、open FDs 最高 948；PG connections 最高 58（active 最高 32）；Redis 内存从开跑 ~1,805 MiB 增至结束 ~3,236 MiB（窗内峰值 ~3,412 MiB，14-L6-soak_mixed 步）；`request_wal_events_total` 全 0（无 fallback/queue_overflow/replay 事件）。采样曲线与明细见 `campaign-summary.md` 及 `rounds/*/resources.jsonl`。

## 5. L7 回顾对账（只读，窗口 `10:21:30Z → 16:47:11Z`）

> 由于 full 因 `rotation_error` 提前终止，编排器未写 `reconciliation-input.json`；为补齐账务证据，用同 run_id 的最小上下文手工调用 `campaign_ctl.py reconcile --input`（只读），不伪造缺失的 `wallet_before`。

- 状态：**FAIL**（8 PASS / 2 FAIL / 1 UNKNOWN）
- 请求日志覆盖：DB total=298,733、success=295,307 vs runner total=299,032、ok=295,079（diff=228，容差 5,901）；全部 298,733 条 `client_request_id` 为 `gwload-req-*`；session 覆盖 295,307/295,307、无 multi-session/重复行；consume 幂等 295,522 组无重复；tenant 账本对齐 295,264/295,264；retry queue pending=0 failed=0 completed=5。
- **FAIL — `no_ghost_bills`**：`failed_billed=0`，**`missing_request_log=258`**（258 条 consume 行在 `request_logs_with_current_month` 查无记录；每条 1 credit，共 258 credits）。缺失分布在 76 个分钟桶，贯穿全窗口；峰值集中在 11:45（19）、12:45（20）、12:55（20）、13:35（17）等超时波峰分钟。样本见 `reconciliation.json`。这是连续两轮（12-22 的 33 条、本轮 258 条）复现的真实产品问题：**成功扣费但请求日志缺失**（网关日志中的 `trace.FlushToPG: request log row not found` 与其对应）。
- **FAIL — `mock_receipt_aggregate`**：mock 汇总 total=280,660 / success=279,096 < db_success=295,307。直接原因是步骤 09（rate_429）与 11（all_bad）的 mock 快照因 `.30` SSH banner timeout 失败、未计入 `mock_totals`（两步 runner 请求合计 17,714+169=17,883），且每步 reset 后计数重置；按此估算 mock 有效总量约 29.85 万，但证据缺口下断言仍如实保留 FAIL。
- **UNKNOWN — `wallet_delta_reconciles`**：`wallet_before` 快照未落盘（full 提前退出未写 `reconciliation-input.json`），无法验证「开跑前钱包 + 窗口内账本 delta = 当前钱包」。
- 其余 8 条断言 PASS，包括三层对齐按 `not_whitelisted` 回落 tenant-only：`org_present=0 user_present=0`（211 白名单仅 `quota-e2e-20261216`）。

## 6. 根因与归因（事实 vs 推断）

### 事实

1. full 共 3,953 条失败，全部为 timeout 1,340 与 upstream_blocked 2,613，无客户端 429/402/5xx。
2. L4 / L5-recovery / L6 中大量 timeout 请求在服务端 `request_logs` 记录为 success 且耗时 <5s，但客户端 30s 未读完响应；同时段网关出现持久化队列满/请求日志落库失败告警，并产生 258 条「扣费但无请求日志」。
3. L5-rate_429 的超时请求服务端耗时多为 30–98.6s，与限流排队（最长 120s）一致；测试客户端 timeout=30s 且该场景未允许 timeout。
4. L5-all_bad 首批请求服务端失败耗时 78.5–93.0s，未在客户端 30s 内快速返回 503。
5. `.30` 的 SSH banner timeout 至少导致：R-11/R-12 首跑 scenario_exception、full 步 09/11 mock 快照缺失（fault_evidence UNKNOWN）、L6 轮换线程在第二轮异常退出（L7 inline 未执行）。
6. 211/.30/.32 均为共享主机且非空载；full 结束时 load 分别约 42 / 31 / 51。
7. 服务端成功且快速但客户端超时、以及 258 条日志缺失，是本轮必须保留的 FAIL 证据；R 的 switchback 断言失败同样是真实观察。

### 推断（需要产品侧进一步定位）

- L4/recovery/L6 的「服务端已记录 success 但客户端读超时」高度疑似响应最终 chunk/连接收尾在请求处理完成后的持久化/审计环节被阻塞（与 recorder queue full / outbox 队列满同时出现），或高负载下响应写回路径出现背压；需网关侧针对 handler 返回前阻塞点、DB/审计队列与 HTTP flush 时序做代码级定位。
- 258 条 request log 缺失与 2,613/3,953 失败不是测试断言放宽与否的问题，而是**高并发 + 持久化背压下的账务-日志一致性缺陷**；12-22 已有 33 条，本轮扩大。
- 限流排队的 120s 预算与压测客户端 30s 默认超时不匹配属于测试方案口径问题（不是网关 429 行为错误）；后续应在 `rate_429` 场景将客户端 timeout 提升到 ≥130s 或单独把等待超时列为预期并测量 thinking 回送，而不是把 timeout 当成网关失败。
- 全挂场景 85–93s 才失败可能与 failover 尝试矩阵/重试退避预算有关；建议评估首轮无健康候选时的快速失败（例如在确定全部候选不可用后立即以 503 结束，而非耗尽多轮重试）。

## 7. 结论与后续建议

1. **本轮未达到通过标准**：full = FAIL（7/15 步 FAIL；L6 提前终止；L7 inline 未执行、回顾对账 FAIL）；R-LIVE 首跑 FAIL（5 PASS / 7 FAIL），R-11/R-12 补跑亦 FAIL（R-11 switchback 0/3；R-12 修复后重跑 switchback 6/13 = 0.4615）；仅 smoke PASS。任何「通过」表述均不成立。
2. **优先产品修复/验证项**：
   - ① 请求日志/账本一致性：`missing_request_log=258`（本轮窗口）与 `trace.FlushToPG` 失败、`request journey` 队列满；需按 request_id 样本追持久化链路并补写机制，目标 0 ghost/missing。
   - ② 响应收尾阻塞：服务端 success 但客户端 30s 超时（L4 30/42、recovery 15/16、L6 7/9）与 `duration_ms` 异常（mock 100ms vs 网关数秒）；需排查 handler 完成后阻塞与 flush 顺序。
   - ③ 全挂快速失败：`all_bad` 首批失败 78–93s。
   - ④ R 路由可靠性 switchback：首跑 5 个场景（R-02/04/07/08/10）+ 补跑 R-11（0/3，495.8s/480s）+ R-12 修复重跑（6/13 = 0.4615，549.5s/540s）在轮询窗内无法切回原凭据。R-12 明细：server_error(19080)/concurrency reject(19090) 的 6 个会话可回归，rate_limited(19086) 与 periodic quota(19087) 的 7 个会话 540s 内不回归——与 R-04/R-07 一致（与 node_probe 5min 抑制、绑定退避升级、quota 恢复时序、TTFBTracker 5min 破粘性相关）。
3. **测试方案/环境改进（需要 owner 决策）**：
   - 压测主机资源独占或把 211/.30/.32 上并行负载隔离到不干扰 campaign 的窗口；`.30` SSH banner timeout 需要根治（当前已影响 2 个场景未执行、2 步证据缺失、1 次轮换中止）。
   - `rate_429` 场景的客户端 timeout 与限流排队预算对齐（≥130s）或明确预期口径；`all_bad` 是否把 timeout 纳入预期取决于产品是否要求快速失败。
   - 压测客户端对 timeout 的服务端 request_id 证据补采（当前仅 44/73、19/151、9/63 捕获服务端 ID），建议将失败响应头/说明落盘以便逐请求归因。
   - 编排器：即使 `rotation_error` 等 infra 错误提前终止，也应落盘 `wallet_before` 与最小 `reconciliation-input`，便于回顾对账；或允许在失败后仍执行 L7 只读对账。
4. **下一轮建议**：产品缺陷修复（至少 ①②③）并重新部署后，在资源可控窗口重跑 full（完整 11.7h 默认时长，不缩短），同时复跑 R-LIVE 全 12 场景；重跑前确认 `.30` SSH 稳定与 mock 快照可用。

## 8. 证据索引

- 自动报告：`05-reports/campaign-summary.md`、`05-reports/runs/20261224T102130-416952000/`、`05-reports/run-summary.json`、`05-reports/run-progress.json`
- 对账：`05-reports/reconciliation.json`（run_id = `20261224T102130-416952000`）
- full 各步：`05-reports/rounds/<step>/{summary.json,mock-snapshot.json,resources.jsonl}`
- R 首跑：`05-reports/routing-reliability/20261224T164710-44238/run-summary.json`
- R 补跑（R-11 + R-12 首跑）：`05-reports/routing-reliability/20261225T005313-15463/`
- R 补跑（R-12 harness 修复后重跑）：`05-reports/routing-reliability/20261225T012115-14139/`
- 远端原始请求（.32，未入库）：`/tmp/gwload-runner-20261221/results/20261224T102130-416952000/<step>/requests.jsonl`（约 202MB）
- 方案与补强：`01-test-cases/20261224-gap-analysis-and-supplement-plan.md`、`01-test-cases/L1-L7-campaign.md`、`01-test-cases/CI-verification.md`、`01-test-cases/R-routing-reliability.md`
- HTML 总结：`05-reports/20261224-full-gap-test-report.html`
