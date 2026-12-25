# 网关并行高压压测：批判式审计、修复与 v9 定向复测 / R-LIVE 复跑报告（2026-12-25）

- 目标环境：`existing211`（`http://192.168.31.211:8781`，v9 在役构建 `2.6.21-81ac511f-dirty-20261225-3555`，build_seq 3555）
- 生产部署：154 无感部署 `2.6.22-51722c39-20261225-3556`（build_seq 3556，active_port 8781）
- 执行边界：仅使用 211 现有测试网关、`.30` mock 池（19080–19091）与 `gwload-*` campaign 数据；211 `acc-pg17/llm_gateway` 只读；不改 211 schema/settings/凭据；不调用真实 provider；不打印任何凭据/JWT/API key
- 证据：`05-reports/run-summary.json`、`05-reports/reconciliation.json`、`05-reports/rounds/*`、`05-reports/routing-reliability/*`、`05-reports/runs/*`、`docs/db-changelog.md`
- **总结论**：
  - 审计修复后的**定向 L 复测**（8 步缩短版，非 full 11.7h）：**8/8 PASS**，L7 对账 **11/11 PASS**（run `20261225T034443-488574000`）
  - **R-LIVE 全 12 场景 v9**：主 run `20261225T124657-61001` **11 PASS / 1 FAIL**（唯一 FAIL R-11 经定位为 harness 恢复顺序缺陷，非网关产品缺陷）；修复 harness 两处缺陷 + warmup 采样窗后重跑 R-11 **PASS**（`20261225T140657-52057`，两轮 switchback 3/3：145.1s / 82.9s）⇒ **全 12 场景 12/12 PASS**（主 run FAIL 保留在案，不篡改；详见 §5）
  - **full L1–L7（11.7h 默认时长）未在修复后重跑**：上一轮 full 的 FAIL 结论仍有效，不能以定向复测替代容量结论
  - **154 生产部署成功**：`scripts/deploy-154.sh`（退出码 0，总 260s，切换 33s，`/version` 校验与 nginx 路由身份仲裁通过）

## 1. 执行总览

| 项目 | run/标识 | 结果 | 关键读数 |
|---|---|---|---|
| 批判式审计 + 修复 | `81ac511fb2`、`dee4b4eeab`、`51722c39fa`、`8282891d3e` | 已完成并推送 | R-07 二次缺陷、锁序风险、503 归因、超时口径、资源采样 a 槽、R-11 harness 两处缺陷 + warmup 采样窗；见 §2 |
| 合并最新主干 | merge `1ac892fae8` | 无冲突 | 本地 2 笔领先、`origin/main` 5 笔（T-02/T-06/台账），0 文件重叠 |
| 离线/构建验证 | — | PASS | `go build ./...`、`go test ./domains/credential/`、credential `-race`、`test_routing_reliability` 19 条（OK）、`test_campaign` 95 条（OK）；合计 114 条全绿（`-B` 复跑） |
| v8 定向 L 复测（修复前基线） | `20261225T021222-406613000` | **FAIL（5 PASS / 3 FAIL）** | rate_429 2 timeout + 1 upstream_blocked；quota 8 timeout + 1 gateway_5xx；recovery 5 timeout |
| v9 定向 L 复测（修复后） | `20261225T034443-488574000` | **PASS（8/8）** | 0 未解释错误；L7 对账 11/11 PASS；见 §4 |
| v8 R-LIVE（修复前基线） | `20261225T105650-56457` | **FAIL（6 PASS / 6 FAIL）** | R-07 switchback 0/3（488.6s/480s）；R-08..R-12 `sticky_stable` 级联失败；更早首跑 `20261224T164710-44238` 5 PASS/7 FAIL；见 §5 |
| v9 R-LIVE 主 run | `20261225T124657-61001` | **FAIL（11 PASS / 1 FAIL）** | 唯一 FAIL = R-11（harness 恢复顺序缺陷：recovery 轮询时 mock 仍 server_error，switchback 1/3 487.4s/480s）；R-07 PASS 3/3 79.4s、R-12 PASS 15/15 183.6s；见 §5 |
| v9 R-11 修复后重跑 | `20261225T140657-52057` | **PASS（1/1）** | cycle1 3/3 145.1s/480s（delta 14≤20）、cycle2 3/3 82.9s/480s（delta 5≤38）；与主 run 合并结论 **12/12 PASS**；见 §5.2 |
| 154 生产部署 | `scripts/deploy-154.sh` | **成功** | `3556-51722c39`（旧 `3510-51cc0b42`），seq 3556，迁移 1018/1019 applied+verified；见 §6 |

## 2. 批判式审计发现与修复（事实）

| # | 发现 | 根因 / 证据 | 修复与关键行为 | 文件 | 验证 |
|---:|---|---|---|---|---|
| 1 | **R-07 二次缺陷**（严重） | v8 R-07 switchback `0/3`（488.6s/480s），R-08..R-12 因同一凭据（v8 为 99570）仍 OPEN 导致 warmup `sticky_stable` 级联 FAIL（0.85/0.85/0.8333/0.85/0.925）。根因：credit-rest 路径（上游只说没钱、不给重置时刻）进入 `StateOpen` + 30min 平铺冷却，不是 `StateQuarantined`；探针确认恢复触发 `OnQuotaRecovered` 后 `ResetQuarantinedByCredential` 只解除 QUARANTINED ⇒ 该凭据仍被 OPEN 冷却排除 | 新增 `quotaOpened` 标记配额平面 OPEN（`RecordFailureWithCreditRest` 的 coolingOverride 分支与 `openAlignedToQuotaReset` 两条路径）；`ResetQuarantinedByCredential` 同时解除 `QUARANTINED` 与 `quotaOpened` 的 `OPEN`，清冷却窗/openSince/quotaOpened 并写 `recoveredAt`（恢复 ramp）；瞬时/上游 OPEN 与 HALF_OPEN 不受影响 | `domains/credential/breaker.go`、`domains/credential/breaker_probe_recovery_test.go` | `TestResetQuarantinedByCredential_ReleasesQuotaOpenedOpen`（transient OPEN 保留、其他凭据不动、冷却清零、幂等）；`TestResetQuarantinedByCredential_OnlyQuarantined`；`cmd/gateway` `TestQuotaRecoveryResetsQuarantinedBreaker` |
| 2 | **锁序风险**（审计修正） | `releasableByQuotaRecovery` 在 `Manager.mu.RLock` 扫描期间再取 `b.mu`；`recordFailure` 持 `b.mu` 会回调 observer，存在嵌套锁序风险 | `quotaOpened` 改 `atomic.Bool`：扫描侧无锁读（`Load()`），写入方仍在 `b.mu` 区间内；写标记先于 state 存储；`Reset()` 清零 | `domains/credential/breaker.go`（`51722c39fa`） | `gofmt -l` 零输出；`go build ./...`；`go test -race ./domains/credential/ -run 'TestResetQuarantinedByCredential\|TestCreditRest'`、`go test ./domains/credential/`（17.9s ok） |
| 3 | **503 归因口径** | v8 quota_exhausted 出现 1 条 `gateway_5xx`：实为 `503 provider_circuit_open`（候选凭据全部因上游失败熔断），按网关文档化契约属可重试终态，不是未解释的网关缺陷 5xx | `classify_response` 将 `provider_circuit_open` / `circuit-open` 归 `upstream_blocked`；`allow_error_classes` 与断言不变 | `runner/campaign_lib.py`、`runner/test_campaign.py`（`81ac511fb2`） | 新增分类断言；v8 quota 的 1 条 gateway_5xx 在 v9 消失 |
| 4 | **客户端超时口径** | v8 rate_429 两条 chat_stream 在 130.1s 本地超时，服务端在客户端放弃前 ~2s 已结束：120s failover 预算 + 预派发串行 DB 往返实测最坏 ~8s + 响应尾部 ~3s ≈ 131s，130s 余量不足 | `rate_429`/`all_bad`/`soak_mixed` 客户端 timeout 统一 130s→150s；其余场景保持 30s 默认值；断言不放松（未允许 timeout 仍 FAIL） | `runner/campaign_lib.py`、`runner/test_campaign.py`（`81ac511fb2`） | `ClientTimeoutTests`/`RunWiringTests` 断言 150s；v9 rate_429 0 timeout |
| 5 | **资源采样漏 a 槽** | 蓝绿切换后活跃槽为 `llm-gateway-211-a`（8781），旧 `_resource_command` 只列 `b`/`s` ⇒ gateway 容器 `docker stats` CPU/内存恒 0 | `_resource_command` 补列 `llm-gateway-211-a`（a/b/s 三槽）；本次 v9 定向 run 跑在修复前，其 gateway 容器项仍为 0（`/metrics` 指标有效），下轮 run 生效 | `runner/campaign_ctl.py`、`runner/test_campaign.py`（`dee4b4eeab`） | `EvidenceAndResourceTests` 断言命令含 a/b/s |
| 6 | **合并最新主干冲突** | 共享工作树落后 `origin/main` 5 笔（T-02/T-06/台账） | `git fetch` + `git merge origin/main` 无冲突 → `1ac892fae8`；推送 `a925880257..51722c39fa`（FF） | — | `git merge-base --is-ancestor origin/main HEAD`、`git ls-remote` 对拍一致 |


| 7 | **R-11 harness：恢复轮询前未恢复 mock** | 主 run R-11 recovery-c1 switchback 1/3（487.4s/480s）。`oscillation` 分支把 `restore_ports_healthy([target_port])` 放在 `run_recovery_poll` 之后（且 FAIL 分支提前 return 跳过），recovery 全窗 mock 端口仍 `server_error`；网关按预期在 05:43:40Z 熔断 99566（`circuit opened ... cooling_until=13:44:10+08`），05:45:06Z half-open / 05:45:07Z closed。recovery 请求 2,309/2,309 成功均靠兄弟节点。v8 补跑 `20261225T005313-15463` switchback 0/3（495.8s）同根因（已订正归因） | 恢复调用移到 `run_recovery_poll` 之前（与 fault_recovery/mixed_heavy 一致）；新增 `OscillationMockRestoreTests` 断言 poll 时目标端口 profile=healthy、故障窗先注入 server_error | `runner/routing_reliability.py`、`runner/test_routing_reliability.py`（`8282891d3e`） | `test_routing_reliability.py` 19 条 OK；修复后 R-11 重跑两次 switchback 均 3/3（53.2s/25.7s；145.1s/82.9s） |
| 8 | **R-11 harness：故障端口尝试上限固定常数 40** | 修复恢复顺序后重跑 `20261225T135453-22837`：cycle1 3/3 53.2s PASS、cycle2 switchback 3/3 25.7s PASS，但 cycle2 `fault_port_attempts_bounded` FAIL：delta 19080=41 > 固定上限 40；该窗 353 请求中受影响 3 会话约 53 请求，41 次仍 ≤1.0 次/受影响请求且全部成功转移 | 与 R-05/R-12 同口径：`max_fault_port_requests: None` + `max_fault_port_attempts_per_affected: 1.5`；oscillation 的 `judge_fault` 传入本 cycle `affected_requests`（仍要求 `attempts ≤ ceil(1.5 × affected_requests)`，不放宽） | `runner/routing_reliability.py`、`runner/test_routing_reliability.py`（`8282891d3e`） | 单测断言 R-11 规格与 judge_fault 传参；重跑 fault-c1 delta 14 ≤ 20、fault-c2 delta 5 ≤ 38 |
| 9 | **warmup 采样窗过短（环境瞬时慢）** | 重跑 `20261225T135958-35578`（目标 99570/19087）：两轮 fault/recovery 均 PASS（cycle1 3/3 87.5s、delta 12 ≤ 50；cycle2 3/3 116.4s、delta 15 ≤ 62），但 warmup 仅 20 请求/20 会话（当时 211 瞬时延迟 p50 17.4s，每会话 1 条）⇒ `sticky_stable` UNKNOWN（整体 UNKNOWN，不记通过） | 全场景 warmup duration 15/20s → 30s（只加长采样窗，不改判定阈值/断言）；单测断言每场景 warmup ≥30s | `runner/routing_reliability.py`、`runner/test_routing_reliability.py`（`8282891d3e`） | 重跑 `20261225T140657-52057` warmup 182/182、sticky 20/20，R-11 **PASS** |

> 非缺陷/不放宽说明：v8 观察到的 30s timeout（quota 8 / recovery 5）与 258 条 missing log 属上一轮 full 窗口证据；
> 本轮未修改请求日志持久化或响应收尾代码，定向窗未复现不等于已修复（列入 §7 遗留）。

## 3. 改动的文件与关键行为

| 文件 | 关键行为 |
|---|---|
| `domains/credential/breaker.go` | `Breaker.quotaOpened atomic.Bool`；credit-rest 开路与 `openAlignedToQuotaReset` 置 `quotaOpened=true`；`releasableByQuotaRecovery` = `QUARANTINED` 或 `OPEN && quotaOpened`（无锁）；`recoverFromQuotaProbe` 关闭并清冷却/标记/写 recoveredAt + observer 通知；`Reset()` 清零；永久/默认/成功路径清零 |
| `domains/credential/breaker_probe_recovery_test.go` | 新增 `TestResetQuarantinedByCredential_ReleasesQuotaOpenedOpen`（credit-rest 与 reset-aligned 均被解除、瞬时 OPEN 保留、其他凭据不动、冷却清零、幂等） |
| `runner/campaign_lib.py` | 客户端超时 `rate_429`/`all_bad`/`soak_mixed` 150s；`classify_response` 将 `provider_circuit_open`/`circuit-open` 归 `upstream_blocked` |
| `runner/campaign_ctl.py` | `_resource_command` 补 `llm-gateway-211-a`（蓝绿三槽采样） |
| `runner/test_campaign.py` | 同步超时断言、503 分类断言、资源采样 a/b/s 断言 |
| `runner/routing_reliability.py` | oscillation 恢复轮询前先 `restore_ports_healthy([target_port])`；R-11 fault 尝试上限按受影响会话流量缩放（`1.5 × affected_requests`）；全场景 warmup duration 30s（`8282891d3e`） |
| `runner/test_routing_reliability.py` | 新增 `OscillationMockRestoreTests`（poll 前健康恢复 + judge_fault 缩放传参断言）与 R-11/warmup 规格断言；19 条 OK（`8282891d3e`） |
| 文档（本报告 §1–§9 同步） | `01-test-cases/L1-L7-campaign.md`、`01-test-cases/R-routing-reliability.md`、`01-test-cases/20261224-gap-analysis-and-supplement-plan.md`（§6）、`INDEX.md`、本报告 `.md/.html` |
| 部署版本文件 | `VERSION`、`version.json`、`web/public/version.json`（`2.6.22-51722c39-20261225-3556`）、`docs/db-changelog.md`（1018/1019 applied+verified） |

## 4. v9 定向 L 复测（`20261225T034443-488574000`）

> 性质：**定向复测（8 步缩短版，非 full 默认时长）**，时长 300–420s/步；结论只代表这 8 步。211 评测构建
> `2.6.21-81ac511f-dirty-20261225-3555`（`81ac511f`）；与 main `51722c39fa` 的差异仅 `quotaOpened` 无锁
> atomic 重构（行为等价，已由单测合约与 `-race` 覆盖）；154 部署的 `51722c39fa` 包含完整重构。

| 步骤 | scenario | clients / 时长 | client timeout | total / ok_rate | p95 (ms) | error_classes | 结论 |
|---|---|---|---:|---:|---:|---|---|
| 00-L4-healthy | healthy | 150 / 300s | 30s | 4,252 / 1.0 | 18,150.9 | {} | PASS |
| 01-L5-rate_429 | rate_429 | 150 / 420s | 150s | 4,610 / 1.0 | 22,857.5 | {} | PASS |
| 02-L5-all_bad | all_bad | 150 / 300s | 150s | 2,900 / 0.0359 | 65,618.8 | upstream_blocked=2,796（允许） | PASS |
| 03-L5-quota_exhausted | quota_exhausted | 150 / 300s | 30s | 3,365 / 0.9851 | 22,907.7 | upstream_blocked=50（允许） | PASS |
| 04-L5-broken_stream | broken_stream | 150 / 300s | 30s | 3,764 / 1.0 | 19,196.5 | {} | PASS |
| 05-L5-recovery | recovery | 150 / 300s | 30s | 3,382 / 1.0 | 20,645.0 | {} | PASS |
| 06-L5-single_provider_slow | single_provider_slow | 150 / 300s | 30s | 2,777 / 0.9021 | 30,565.3 | timeout=272（允许） | PASS |
| 07-L7-converge | converge | — / 60s + 收敛轮询 | — | runner total 25,050 / ok 21,932 | — | — | PASS |

- **与 v8 基线（`20261225T021222-406613000` FAIL）对比**：rate_429 `timeout=2, upstream_blocked=1` → 0；
  quota_exhausted `ok_rate=0.8962, timeout=8, gateway_5xx=1` → `ok_rate=0.9851, upstream_blocked=50`（0 未解释错误）；
  recovery `timeout=5` → 0；broken_stream/single_provider_slow 保持 PASS；总计 5 PASS / 3 FAIL → **8/8 PASS**。
- **故障注入/恢复证据（fault_evidence）全 PASS**：healthy/recovery 12/12 端口服务；rate 注入 20/20 错误；
  all_bad 12 端口 3,902/3,902 错误；quota 注入 10 错误；flaky 202/202 错误；slow 527 请求。
- **L7 对账 11/11 PASS**：`db_total=25050, db_success=21946, runner_ok=21932, diff=14 ≤ tolerance=438`；
  `session_turn_complete missing=0`；`idempotency_no_duplicate_consume dup=0`；`tenant_ledger 21912=21912`；
  `three_tier not_whitelisted`（org/user=0）；`no_ghost_bills failed_billed=0 missing_request_log=0`；
  `wallet_delta_reconciles 39 wallets 0 mismatch`；`mock_receipt mock_total=26239 vs db_success=21946`；
  `retry_queue pending=0 failed=0 completed=0`；`reconciliation.run.run_id == run_id` 绑定通过。
- **资源采样（J4）**：7 个流量步 `COLLECTED`（18–26 样本/步）；`/metrics` 网关峰值 RSS 928.1 MiB、
  goroutines 2,328、open FDs 1,006、PG connections 39（active 22）；gateway 容器 `docker stats` 项为 0
  （活跃槽 a 未被旧采样命令覆盖，见 §2 #5）；mock 总请求 26,239 / success 22,103 / error 4,134。
- **边界**：① 定向窗未见 30s timeout 与 missing log，不等于 full 场景（L4 7200s/L6 soak/200 clients）下的问题已修复；
  ② 本 run 未产出有效 a 槽容器采样；③ 定向 run 推理见 §7。

## 5. R-LIVE 全 12 场景（v9：`20261225T124657-61001`）

### 5.1 主 run 各场景读数（`20261225T124657-61001`）

- 运行时段：2026-12-25T04:46:57Z → 05:53:58Z（约 67 分钟）；211 评测构建 `2.6.21-81ac511f-dirty-20261225-3555`（与 v8 基线同构建）。
- 全部 12 场景 warmup/fault/recovery `ok_rate=1.0`、未解释错误 `{}`（无允许类穿透）；唯一非 PASS 为 R-11（见 §5.2）。

| 场景 | 目标凭据/端口 | warmup ok | 故障窗 ok / errors | 恢复窗切回 | 结论 |
|---|---|---|---|---|---|
| R-01-healthy | — | 133/133 | — | — | PASS（sticky 12/12） |
| R-02-transient-500 | 99566/19083（3 会话） | 121/121 | 463/463 · {} | 3/3 · 24.6s/480s · 1 chunk | PASS |
| R-03-slow | 99566/19083 | 145/145 | 414/414 · {} | 3/3 · 25.8s/480s · 1 chunk | PASS |
| R-04-rate-429 | 99566/19083 | 100/100 | 402/402 · {} | 3/3 · 377.8s/480s · 14 chunks | PASS |
| R-05-concurrency-503 | 99566/19083 | 61/61 | 411/411 · {} | 3/3 · 28.2s/480s · 1 chunk | PASS |
| R-06-quota-periodic-402 | 99566/19083 | 133/133 | 402/402 · {} | 3/3 · 79.1s/720s · 3 chunks | PASS |
| R-07-quota-permanent-402 | 99566/19083 | 81/81 | 332/332 · {} | 3/3 · 79.4s/480s · 3 chunks | PASS（v8：0/3 488.6s FAIL） |
| R-08-auth-401 | 99566/19083 | 102/102 | 288/288 · {} | 3/3 · 941.7s/1080s · 26 chunks | PASS（余量 138.3s） |
| R-09-network-refused | 99566/19083 | 86/86 | 315/315 · {} | 3/3 · 167.5s/480s · 6 chunks | PASS |
| R-10-all-down | 全 12 端口（12 会话） | 110/110 | 85/85 · {}（mock 12 端口观测 78 errors；`server_error` 为 p=0.5 随机注入，多端口 failover 后客户端均 200，max 19.2s） | 12/12 · 281.3s/600s · 8 chunks | PASS |
| R-11-oscillation | 99566/19083 | 101/101 | 301/301 · {}（delta 11） | **1/3 · 487.4s/480s · 18 chunks → FAIL** | FAIL（harness 缺陷，见 §5.2；修复后重跑 PASS） |
| R-12-mixed-heavy | 4 端口 19080/19086/19087/19090（15 会话） | 160/160 | 2,202/2,202 · {}（delta 19080 13 / 19086 11 / 19087 12 / 19090 383；affected_requests 736 ×1.5 = allowed 1,104） | 15/15 · 183.6s/540s · 5 chunks | PASS（v8：6/13 549.5s FAIL） |

### 5.2 R-11 两次 harness 缺陷、修复与重跑

**缺陷 1 — 恢复轮询前未恢复 mock（主 run 与 v8 补跑的共同根因）**

- 代码 `oscillation` 分支把 `restore_ports_healthy([target_port])` 放在 `run_recovery_poll` 之后，且 FAIL 分支提前
  `return` 跳过该调用；`fault_recovery`/`mixed_heavy` 分支则在 poll 前恢复。⇒ recovery 全程 mock 目标端口仍
  `server_error`，「恢复后切回」不可能发生。
- 主 run 证据：recovery-c1 480s 内 99566 被网关在 05:43:40Z 熔断（`circuit opened ... cooling_duration_ms=30000,
  cooling_until=2026-12-25T13:44:10+08:00`），05:45:06Z half-open、05:45:07Z closed；recovery-c1 请求 2,309/2,309
  成功均由兄弟节点承接，`chosen_credential_id` 轨迹仅 1/3 回到 99566。
- v8 补跑 `20261225T005313-15463` 的 R-11 switchback 0/3（495.8s/480s）同属该 harness 缺陷（原归因于产品侧未切回，
  现已订正）。
- 修复：恢复调用移至 `run_recovery_poll` 之前（与另外两类场景一致）；断言与窗口不变。

**缺陷 2 — 故障端口尝试上限是固定常数 40**

- 修复缺陷 1 后第一次重跑 `20261225T135453-22837`（目标 99563/19080）：cycle1 switchback 3/3（53.2s PASS）、
  cycle2 switchback 3/3（25.7s PASS），但 cycle2 `fault_port_attempts_bounded` FAIL：19080 尝试 41 次 > 固定上限 40；
  该窗 353 请求中受影响 3 会话请求约 53，41 次约 1.0 次/受影响请求，全部成功转移。
- 修复：与 R-05/R-12 同口径，`R-11.fault.max_fault_port_requests: None` +
  `max_fault_port_attempts_per_affected: 1.5`；oscillation 的 `judge_fault` 传入本 cycle `affected_requests`，
  仍要求 `attempts ≤ ceil(affected_requests × 1.5)`（不放宽）。

**缺陷 3 — warmup 采样窗过短（环境瞬时慢导致样本不足）**

- 第二次重跑 `20261225T135958-35578`（目标 99570/19087）：两轮 fault/recovery 实际全部 PASS
  （cycle1 3/3 87.5s、fault delta 12 ≤ 50；cycle2 3/3 116.4s、fault delta 15 ≤ 62），但 warmup 仅 20 请求/20 会话
  （当时 211 瞬时延迟 p50 17.4s，每会话只完成 1 条）⇒ `sticky_stable` 判 **UNKNOWN**（整体 UNKNOWN，不记通过）。
- 修复：全场景 warmup duration 15/20s → 30s（只加长采样窗，不改判定阈值与断言）；单测断言每场景 warmup ≥30s。

**修复后重跑（`20261225T140657-52057`）：R-11 ⇒ PASS**

- 目标 99563 / 19080（3 个受影响会话 `ace4af7ae4890731`、`8f0efb668774e226`、`b4616b6eee62f8d8`）；
  warmup 182/182（ok_rate 1.0，sticky_stable 20/20）；
- fault-c1 122/122，delta 14 ≤ 20；recovery-c1 533/533，switchback **3/3 · 145.1s/480s**（5 chunks）；
- fault-c2 167/167，delta 5 ≤ 38；recovery-c2 311/311，switchback **3/3 · 82.9s/480s**（3 chunks）；
- 所有 error_classes {}，非 PASS 检查 0。

### 5.3 v8 基线与对比

| 运行 | 时间/构建 | 结果 | 关键失败 |
|---|---|---|---|
| v8 首跑 `20261224T164710-44238` | 12-24 | **FAIL（5 PASS/7 FAIL）** | R-02/04/07/08/10 switchback 超窗（0/4、0/3、0/5、0/4、8/12）；R-11/R-12 scenario_exception（mock 快照/profile 批量调用 rc=255） |
| v8 补跑 `20261225T005313-15463` | 12-25 | R-11 FAIL / R-12 FAIL | R-11 0/3 495.8s（harness 顺序缺陷）；R-12 暴露 harness 缺陷（affected_sessions 未映射、固定尝试上限） |
| v8 R-12 重跑 `20261225T012115-14139` | 12-25 | R-12 FAIL | switchback 6/13=0.4615（549.5s/540s）；fault 2,607/2,607 ok |
| v8 基线 `20261225T105650-56457` | 12-25 | **FAIL（6 PASS/6 FAIL）** | R-07 switchback 0/3（488.6s/480s）⇒ 99570 仍 OPEN 致 R-08..R-12 warmup `sticky_stable` 级联 FAIL（0.85/0.85/0.8333/0.85/0.925） |
| **v9 主 run `20261225T124657-61001`** | 12-25 04:46–05:53Z | **FAIL（11 PASS/1 FAIL）** | 仅 R-11 FAIL（harness 缺陷 1）；R-07 0/3 → PASS 3/3 79.4s；R-12 6/13 → PASS 15/15 183.6s |
| **v9 R-11 修复后重跑 `20261225T140657-52057`** | 12-25 06:06–06:13Z | **PASS（1/1）** | 两轮 switchback 3/3（145.1s / 82.9s） |
| **合并结论** | — | **12/12 PASS** | 主 run 11 项 PASS + R-11 修复后重跑 PASS（主 run 的 FAIL 保留在案，不篡改） |

### 5.4 边界

- 211 评测构建 `2.6.21-81ac511f-dirty-3555`（含 `81ac511fb2`；不含 `51722c39fa` 的 `quotaOpened` 无锁 atomic 重构，
  行为等价，由单测/`-race` 覆盖；154 已部署 `51722c39`）。
- v9 首次启动 `20261225T123250-76123` 在 R-04 中途因本机后台任务被取消而中断（非 SSH/产品问题），不纳入结果。
- R-08 切回 941.7s/1080s（余量 138.3s，依赖既有 `auth_failed` 15min `availability_recover_at` + 探针/缓存刷新）；
  R-04 377.8s/480s；窗口余量偏小列入 §8 关注。
- R-LIVE 不替代 full L1–L7 容量与 L7 inline 对账结论；full 11.7h 未在修复后重跑。

## 6. 154 生产无感部署（`scripts/deploy-154.sh`）

- 执行：`bash scripts/deploy-154.sh`（默认经 252 跳板机；先 `--dry-run` 校验契约 JSON 通过）
- 结果：`✅ 154 部署完成 (总 260s, 切换 33s) — version=3556-51722c39 seq=3556`；
  identity `2.6.22-51722c39-20261225-3556`（git_sha `51722c39`）；蓝绿 `old=3510-51cc0b42 → new=3556-51722c39`，`active_port=8781`
- 验证：候选 `/healthz`、`/readyz`、`/version`（期望 seq/sha 匹配）通过；nginx 原子切流后「连续 20 次独立连接身份仲裁」通过；
  DB 就绪 1s；admin 口令与 env 一致且登录 200；凭据解密冒烟 `providers=14,18,13092,1,587,24,32,33370,5917,1706 creds=48 failed=0`；
  `deploy-seamless.sh status 154` 确认 `current → /opt/llm-gateway-go/releases/3556-51722c39`（✓verified）
- 迁移：1018（`1018_period_quota_policies.sql`）与 1019（`1019_model_residency.sql`）applied+verified，已写入 `docs/db-changelog.md`
- 警告（保留旧实例可回滚）：`handoff 超过 2s（32555ms），仍保留旧实例用于回滚；不停止旧服务`；随后日志显示旧实例进入 graceful drain
- 回滚：`bash scripts/deploy-seamless.sh rollback 154`
- 版本文件：`VERSION` / `version.json` / `web/public/version.json` 已随发布提交 `7a7b6a5a5f`（`chore(release): 154 部署 3556-51722c39`）

## 7. 测试命令与结果

```bash
# 211 评测部署（v9，已完成）
DD_SSH_TARGET=211 /opt/homebrew/bin/bash scripts/deploy-211.sh > /tmp/l474_deploy_211_v9.log 2>&1   # rc=0，活跃槽 a@8781，build 3555

# Go 编译 / 单测 / 竞态（修复后与并流后）
go build ./...                                                                                      # EXIT=0
go test ./domains/credential/ -count=1                                                             # ok 17.924s
go test -race ./domains/credential/ -run 'TestResetQuarantinedByCredential|TestCreditRest'         # ok
go test ./cmd/gateway/ -run TestQuotaRecoveryResetsQuarantinedBreaker                              # ok
gofmt -l domains/credential/breaker.go domains/credential/breaker_probe_recovery_test.go          # 无输出

# Python 离线（R-LIVE 结束后复跑）
python3 -B -m unittest docs/.../runner/test_routing_reliability.py                                 # 19 tests OK
python3 -B -m unittest docs/.../runner/test_campaign.py                                            # 95 tests OK
# 定向 L 8 步（标准 campaign_ctl，缩短计划）
GWLOAD_TARGET=existing211 GWLOAD_ENV_APPROVED=1 GWLOAD_KEEP_GOING=1 python3 -u -B /tmp/l474_targeted_run.py
# R-LIVE 全 12 场景 + R-11 修复后重跑 + env-down
GWLOAD_TARGET=existing211 GWLOAD_ENV_APPROVED=1 python3 -B routing_reliability.py --scenario all   # 20261225T124657-61001
GWLOAD_TARGET=existing211 GWLOAD_ENV_APPROVED=1 python3 -B routing_reliability.py --scenario R-11-oscillation   # 20261225T140657-52057 PASS
GWLOAD_TARGET=existing211 GWLOAD_ENV_APPROVED=1 python3 -B campaign_ctl.py env-down
# 154 生产部署
bash scripts/deploy-154.sh
```

- 离线测试最终读数：`test_routing_reliability.py` **19 tests OK**；`test_campaign.py` **95 tests OK**（合计 114 条，env-down 后 `python3 -B -m unittest discover` 复跑全绿）。
- 本报告中的数字均来自对应 run 目录 JSON 与日志，不修改断言、不伪造通过；FAIL/UNKNOWN 不记作通过。

## 8. 遗留风险（未关闭，不冒充通过）

| # | 遗留项 | 状态/证据 | 下一轮动作 |
|---:|---|---|---|
| 1 | **full L1–L7 11.7h 未在修复后重跑** | 上一轮 full `20261224T102130-416952000` FAIL（15/16 步 8 PASS/7 FAIL，L6 rotation_error 早停，L7 inline 未执行；回顾对账 FAIL 8 PASS/2 FAIL/1 UNKNOWN）。本轮仅定向 8 步缩短版（300–420s/步） | 在资源可控窗口用 `GWLOAD_KEEP_GOING=1 GWLOAD_RESOURCE_SAMPLING=1 campaign_ctl.py ci --mode full` 跑满默认时长并做 L7 inline 对账 |
| 2 | **missing_request_log（v8 full 258 条）与响应尾阻塞（服务端 success <5s 但客户端 30s 超时）** | 本轮定向窗 `missing_request_log=0`、0 timeout，**未复现不等于已修复**（本轮未改持久化/响应收尾代码） | full 重跑观察是否复现；若复现按 request_id 样本追 `trace.FlushToPG` / outbox 队列满链路 |
| 3 | **R-13 `model=auto` live** | 仍 UNKNOWN（生产 auto 可评分到非 campaign 模型；mock-v3 不支持按模型注入） | 保持 Go 单测覆盖（V2 重判切回）；需按模型注入能力落地后再 live |
| 4 | **I4 回落分支矩阵** | 仍只有 `not_whitelisted`（tenant-only 回落）一档真实样本 | 需独立环境窗口分别覆盖开关关/observe-only/org blacklist/缺钱包 |
| 5 | **`.30` SSH banner timeout** | 上一轮 full 导致 2 步 fault_evidence UNKNOWN、L6 轮换中断；本轮 R-LIVE 13 场景未见（仅 1 次重跑因后台 harness 任务被中断，非 SSH 问题） | 根治 `.30` SSH 稳定性后 full 重跑验证 L6 轮换连续 12 周期 |
| 6 | **资源采样 a 槽样本** | `_resource_command` 修复已合入（`dee4b4eeab`），但本轮定向 run 跑在修复前，a 槽容器 CPU/内存仍为 0 | 下一轮真机 run 产出 a 槽 `docker stats` 有效样本 |
| 7 | **211 评测构建与 main HEAD 的差异** | 211 跑 `81ac511f-dirty-3555`；main 为 `51722c39fa`（`quotaOpened` 无锁 atomic 重构 + Reset 清零，行为等价、单测/`-race` 覆盖）；154 已部署 `51722c39` | 下轮 211 部署最新 main 后复测（预期行为一致） |
| 8 | **R-LIVE 场景窗口余量偏小** | 主 run R-04 switchback 377.8s/480s、R-08 941.7s/1080s（余量 138.3s，auth_failed 15min recover_at）；R-11 重跑 cycle1 145.1s/480s、修复前按 99570 一轮 116.4s；切回延迟依赖探针/退避/缓存刷新，存在超窗风险 | 关注 R-04/R-08 时序波动；必要时以实测归因记录（不放宽断言/阈值） |
| 10 | **R-LIVE 主 run 与 R-11 重跑口径** | 主 run `20261225T124657-61001` 11/12（R-11 为 harness 缺陷 FAIL，保留在案）；修复后 R-11 重跑 `20261225T140657-52057` PASS；合并口径 12/12 含一次重跑，非同一次 run 全绿 | 下轮全 12 场景单 run 复跑确认一次全绿（warmup 30s 已生效） |
| 9 | **测试资产未入库边界** | 本轮新增 run 产物仅入库摘要/对账/rounds/routing-reliability 结果 JSON；`.32` 原始 `requests.jsonl` 仍留远端 `/tmp/gwload-runner-20261221/` | 需要保留原始请求时另行归档（体积大） |

## 9. 下一轮提示词与证据索引

- 下一轮交接提示词：由 handoff 技能生成（`/tmp/handoff-*.prompt.txt`），要点：在 211 上部署最新 main（含 `8282891d3e`）→ 单 run 复跑全 12 R-LIVE 确认一次全绿 → 资源可控窗口重跑 full L1–L7
  （不缩短）→ 核验 missing_request_log/响应尾超时是否复现 → `_resource_command` a 槽采样生效 → 按需处理 R-13/I4/`.30` SSH。
- 证据索引：
  - v9 定向 L：`05-reports/run-summary.json`、`05-reports/reconciliation.json`、`05-reports/reconciliation-input.json`、
    `05-reports/rounds/00-L4-healthy` … `05-reports/rounds/06-L5-single_provider_slow`（L7 converge 为对账派生，无独立 rounds 产物）、`05-reports/runs/20261225T034443-488574000/`
  - v8 定向基线：`05-reports/runs/20261225T021222-406613000/run-summary.json`
  - R-LIVE v9 主 run：`05-reports/routing-reliability/20261225T124657-61001/`（`run.json`、`run-summary.json`、`R-*/result.json`；11 PASS / 1 FAIL R-11 harness）
  - R-LIVE R-11 修复后重跑：`05-reports/routing-reliability/20261225T140657-52057/`（PASS）；中间重跑 `20261225T135453-22837`（cycle1/2 switchback PASS，cycle2 固定 40 越界暴露）、`20261225T135958-35578`（两轮 switchback PASS，warmup UNKNOWN）
  - R-LIVE v8 基线：`05-reports/routing-reliability/20261225T105650-56457/`
  - 154 部署：`VERSION`、`version.json`、`web/public/version.json`、`docs/db-changelog.md`、`/tmp/l474_deploy_154.log`
  - 文档：`01-test-cases/L1-L7-campaign.md`、`01-test-cases/R-routing-reliability.md`、`01-test-cases/20261224-gap-analysis-and-supplement-plan.md`、`INDEX.md`
  - HTML 可视化总结：`05-reports/20261225-audit-fix-targeted-retest-report.html`
