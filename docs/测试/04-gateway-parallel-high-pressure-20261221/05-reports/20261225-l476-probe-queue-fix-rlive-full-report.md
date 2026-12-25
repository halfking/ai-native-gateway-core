# 网关并行高压压测：探测队列远期行修复、211 部署与 R-LIVE 单 run 复跑 / full L1–L7 重跑报告（2026-12-25，L476 轮）

> 状态：**R-LIVE 单 run 已出（8 PASS / 4 FAIL，未达一次全绿，FAIL 如实保留）；full L1–L7 已跑完（4 步 PASS / 12 步 FAIL，总体 FAIL，L7 对账 FAIL；`missing_request_log` 258→4 未归零，尾超时未复现）**。
> 口径：FAIL/UNKNOWN 不记通过；未放宽任何断言/阈值；211 `acc-pg17/llm_gateway` 只读取证（零手写 DB）；mock 池 `.30` 12 端口、压测客户端 `.32`，只用 `gwload-*` 数据。

## 0. 摘要（事实）

| 项 | 结果 |
|---|---|
| 起点基线 | `origin/main` `24034d538a`（含 T-04 正文闸补漏）；本车道未纳入并行会话改动 |
| 产品修复（已推 `origin/main`） | `0eae27b0ea`（probe queue dedup 远期 ready 行拉回）→ `8ec93e7389`（拉回加 24h 上界 + 配额守卫） |
| 211 部署（标准脚本 `deploy-211.sh`） | build 3558（`0eae27b0`，slot a@8781，首版过宽）→ build 3559（`8ec93e73`，slot b@8783，收紧版）`/version` 观测 `2.6.22-8ec93e73-dirty-20261225-3559`（`-dirty` 因本地未提交 `env-up.json`/`seed.json`；源码即 `8ec93e73`） |
| 211 自愈实测 | 部署 3558 后 20:20:53.986 日志 `pulled forward future-scheduled duplicate task queue_id=8796705`；20:21:01 探测成功（`direct round healthy`）；队列行 `8796705` → `success` attempt 2；**无人工 DB 写** |
| R-LIVE 首轮（`20261225T190334-23520` @3557 `3020acf3`） | 10 PASS / 2 FAIL（R-11、R-12 `sticky_stable` 0.8/0.9）⇒ 查出僵尸探测队列行（§2） |
| R-LIVE 单 run 复跑（`20261225T203928-40631` @3559） | **8 PASS / 4 FAIL**（FAIL：R-05、R-08、R-09、R-10，归因见 §4） |
| full L1–L7（默认时长 42060s，不缩短，`ci --mode full`） | **FAIL**：`run_id=20261225T134051-790513000`，`2026-12-25T13:40:51Z → 21:54:45Z`，16 步 **4 PASS / 12 FAIL**；runner 177173（ok 168636）· mock 178853（ok 170308）；`reconciliation.json` **9 PASS / 2 FAIL**（`missing_request_log=4`、`request_log_key_coverage` 缺 1 条 client_request_id） |
| full 对比 v8 | `missing_request_log` **258 → 4**（大幅减少但**未归零**）；L6 soak 全程 p95 20.79s < ct 150s、无 timeout（**响应尾超时未复现**）；健康路径 ct=30s 在 ≥150 clients 大量 timeout（与共享 PG 延迟放大 ~4× 相关，见 §5.5） |
| full FAIL 根因（机制，见 §5.5.1） | **211 `request_journey_observation_outbox` 积压 1,379,083 行且一行未被认领**（`attempts=0`/`claim_owner=NULL`）；claim 查询退化为 Seq Scan + 860 MB 外排（单事务 **6.69 s**）而 drainer 轮询 1 s/批 32 ⇒ 认领上限 ≈4.8 行/s vs 到达峰值 **55.3 行/s** ⇒ 积压自我维持；且**积压自 12-24 18:00Z 起从未排空**（v8 full 跑在空表上，本轮开跑前已积 912,003 行）⇒ 归因非本轮引入 |
| 结束环境 | `ci` finally `env-down` 21:54:50Z：mock 12 端口 stopped、`still_up_ports=[]`、`.32` `api_keys.json` 已删；211 在役 build 3559 `/version` 正常 |

## 1. 起点与上游对齐

- 上游 `origin/main` 本轮前进两次（`3020acf3 → 24034d53`，含 admin T-04 正文闸补漏）；本地 `main` 与 `origin/main` 对齐后落笔。
- 本车道两笔产品修复提交均已 FF 推送并 `git ls-remote origin refs/heads/main` 对拍：
  - `0eae27b0ea` `fix(bg): 探测队列 dedup 命中远期 ready 行时拉回`
  - `8ec93e7389` `fix(bg): 探测队列拉回加 24h 上界`
- 改动面：`bg/probe_queue.go`、`bg/probe_queue_pull_forward_test.go`（其余零生产写、零 schema 变更、零凭据轮换）。

## 2. 产品缺陷：`credential_probe_queue` 远期 ready 行占住 dedup_key（首轮 R-11/R-12 FAIL 根因）

### 2.1 首轮读数（`20261225T190334-23520`，build 3557 @ `3020acf3`）

- 12 场景 10 PASS / 2 FAIL：
  - R-11-oscillation：warmup `sticky_stable stable=16/20 rate=0.8`（阈值 ≥0.95）⇒ `warmup baseline failed; fault/recovery not executed`
  - R-12-mixed-heavy：warmup `sticky_stable stable=36/40 rate=0.9`
- 同期 R-05-concurrency-503 为 PASS（fault_ports=[19086] `delta=44`，上限 45）。

### 2.2 211 只读取证（`acc-pg17/llm_gateway`）

- `credential_probe_queue` 行 **id=8796705**：credential 99564（`gwload-cred-19081`）、model `__gwload_20261221__standard-beta`（dedup_key `node_probe:99564:gwload_20261221_standard-beta`）、`source=credential_recovery`、`reason=connection_error`、`status=ready`、`attempt=1/5`、`next_run_at`/`expires_at` = **2027-01-01 08:00:59.999+08**（2026-12-23 遗留，quota reset pin 机制产生）。
- 全表 `next_run_at > now()+3 天` 的 `ready` 行**仅此 1 条**。
- 机制链：
  1. 该行占住 dedup_key ⇒ 周期探测每次入队 `inserted:false`（`pgx.ErrNoRows`）；
  2. 泵每 60s 把 `node_probe_state.next_retry_at` 顺延（`next_retry_seconds=300`；`updated_at` 20:00:02→20:01:03→20:02:02 滚动，`consecutive_failures` 恒 1、`last_direct_ok=f`），探测永不执行；
  3. `rearmCredentialFailuresSQL` 只改 `node_probe_state` 不碰队列行；`clampRecoverableProbeSchedulesSQL` 只夹 `node_probe_state`；`ReviveExpiredReady` 用 `GREATEST(next_run_at, now())+TTL` 让远期行自我延续。
- 影响：凭据 99564（19081）在 R-11 warmup 中有 4 个会话钉在其上（`24383f51f114faa1`、`7030f0a82bb852fb`、`9a177d6ee6099738`、`cec2e9977adb3e99` 不稳固），R-11/R-12 warmup 的 `sticky_stable` 被拉低；非该凭据的 183/183 请求随机分担正常。

### 2.3 为什么用产品代码修而不是写 211 DB

- 约束为「211 `acc-pg17/llm_gateway` 只读取证、零 DB 写」；且该类僵尸行可由 quota reset pin 机制再次产生 ⇒ 修 `bg/probe_queue.go`，让队列自愈（实测上线 1 个泵周期内自愈，无需人工操作）。

## 3. 修复内容与两次 211 部署

### 3.1 第一版 `0eae27b0ea`（TTL 界）

- `bg/probe_queue.go`：新增 `pullForwardFutureReadyTaskSQL()`；`Enqueue` 在 `pgx.ErrNoRows`（dedup 冲突）分支调用：把 `status='ready'` 且 `next_run_at > now()+TTL` 的行 `next_run_at = LEAST(q.next_run_at,$2)`、`expires_at = GREATEST($2,now())+TTL`；带 `NOT EXISTS` 配额用尽窗口守卫（`quota_state IN ('periodic_exhausted','balance_exhausted','permanently_exhausted') AND quota_recover_at > now()`，与 `rearmCredentialFailuresSQL` 同款）；拉回失败只 WARN，不改 duplicate 结果；日志 `probe queue: pulled forward future-scheduled duplicate task`。
- 新增 `bg/probe_queue_pull_forward_test.go`：SQL 形状守卫 + `TEST_PG_URL` 一次性库契约测试（夹具建 `providers` + `credentials`，对齐 `automaticProbeEligibilityExistsSQL` 的 JOIN 要求）。
- 测试：本地一次性库 `llmgw_probe_forward_test` 跑 `TEST_PG_URL=... go test ./bg/ -run 'TestPullForwardFutureReadyTask' -count=1 -v` PASS；`go test ./bg/ -count=1` ok 35.3s；`go build ./...` OK。
- 部署 build 3558（`deploy-211.sh`，slot a@8781）后实测：
  - 20:20:53.986 `probe queue: pulled forward future-scheduled duplicate task queue_id=8796705`；
  - 20:21:01 探测成功（`direct round healthy`）；行 8796705 → `success` attempt 2，`node_probe_state.last_direct_ok=t`，绑定 `available=t`；
  - **发现修法过宽**：同循环把凭据 62 的 6h 协议停泊行（`glm-4-9b-chat`/`glm-asr`，http_400 模型不存在 / http_429 余额不足，cf 893/1240，`next_retry_seconds=21600`）每分钟拉回重探（12:20–12:26Z 共 8 次）。

### 3.2 收紧版 `8ec93e7389`（24h 上界）

- 新增常量 `probeQueuePullForwardHorizon = 24 * time.Hour`，SQL 谓词改为 `q.next_run_at > now() + $4::interval`（`$4=86400s`），保留配额守卫；测试补「6h 停泊不被拉」用例（cred 99601）。
- 测试：`go test ./bg/ -count=1` ok 35.6s；契约测试 PASS。
- 部署 build 3559（slot b@8783）后实测：
  - 切流后 `docker logs llm-gateway-211-b --since 12:32Z` 无 `pulled forward` 日志（6h 停泊不再被拉）；
  - 211 上 `ready` 行 `next_run_at > now()+24h` 仅 3 条（均凭据 22 的 http_429 行：8774453/8774460/8796533，next_run 2026-12-26 22:38），均非配额钉住；
  - 211 `acc-pg17/llm_gateway` 全程只读（唯一写入来自网关自身的探测队列状态机）。

## 4. R-LIVE 单 run 复跑（`20261225T203928-40631`，build 3559）

命令：

```bash
cd docs/测试/04-gateway-parallel-high-pressure-20261221/runner
GWLOAD_TARGET=existing211 GWLOAD_ENV_APPROVED=1 PYTHONDONTWRITEBYTECODE=1 \
  python3 -u -B routing_reliability.py --scenario all
```

- 运行窗：`2026-12-25T12:39:28Z → 13:39:28Z`（CST 20:39–21:39），`gateway_build=2.6.22-8ec93e73-dirty-20261225-3559`。
- 结论：**overall_status=FAIL，8 PASS / 4 FAIL**（FAIL：R-05、R-08、R-09、R-10；R-11、R-12 PASS）。

| 场景 | 结果 | 关键读数 |
|---|---|---|
| R-01-healthy | PASS | warmup ok 193/193 · sticky 12/12 |
| R-02-transient-500 | PASS | 全 PASS · 切回 61.0s/480s（2 chunks） |
| R-03-slow | PASS | 全 PASS · 切回 24.2s/480s（1 chunk） |
| R-04-rate-429 | PASS | 全 PASS · 切回 242.1s/480s（9 chunks） |
| R-05-concurrency-503 | **FAIL** | `fault_port_attempts_bounded`: delta 19086=**49**，affected_requests=30，max_allowed=**45**（ceil(30×1.5)）；其余检查全 PASS（ok 242/242；切回 51.2s/480s） |
| R-06-quota-periodic-402 | PASS | 全 PASS · 切回 65.6s/720s（2 chunks） |
| R-07-quota-permanent-402 | PASS | 全 PASS · 切回 136.5s/480s（4 chunks） |
| R-08-auth-401 | **FAIL** | `switchback returned=0/4 rate=0.0 min=0.8`；`switchback_detected detected=False elapsed_seconds=1086.1 max_wait=1080 chunks=30 ratio=0.0`；ok 4815/4815 |
| R-09-network-refused | **FAIL** | warmup `sticky_stable stable=16/20 rate=0.8`（阈值 ≥0.95）；`note: warmup baseline failed; fault/recovery not executed` |
| R-10-all-down | **FAIL** | warmup `sticky_stable stable=10/12 rate=0.8333`；同上未进入 fault/recovery |
| R-11-oscillation | PASS | fault-c1 191/191、fault-c2 265/265；切回 c1 24.7s/480s（1 chunk）、c2 **332.8s/480s**（12 chunks）；目标 cred 99569/19086 |
| R-12-mixed-heavy | PASS | fault 1743/1743（max_ms 97093.3/130000）；切回 186.3s/540s（5 chunks）ratio 10/12=0.8333；attempts delta {19080:41,19086:10,19087:10,19090:149} / max 710 |

### 4.1 R-05-concurrency-503 FAIL（边界方差，既往行为，未引入）

- 读数：fault 窗（12:52:11–12:53:15Z）目标 cred 99569/port 19086，`fault_ports=[19086] delta=49`，`affected_requests=30`，上限 `max_allowed=ceil(30×1.5)=45`。
- 211 只读取证：窗内 `candidate_failure_logs_hot` cred 99569 共 32 行失败（20 条请求 attempt_index=1，12 条 attempt_index=2；`kind=concurrent`，status 503）；窗口内 `node_probe_runs` cred 99569=0（与本次 `bg` 修复无关）。
- 机制：`domains/streaming/attempt_outcome.go` `KindConcurrent → TaskActionRetryNow`（"refresh candidates and retry immediately"），sticky 会话立即重选仍命中原节点（两次尝试间隔约 6s，例：request `0a345d7f3d704b31a3c6dc05889c3a8d` 20:52:24.205→20:52:30.265）；`domains/credential/writer.go coolingDuration` `KindConcurrent=5min`。
- 对比：上一 run `20261225T190334-23520` 同形（目标 99568/19085，affected=30，delta=44≤45 PASS）；v9 run `20261225T124657-61001` 同形亦 PASS。⇒ 差别仅在 503 碰撞次数方差（20 vs 14 条请求失败），非本轮改动引入。
- 处置：按约束**不放宽阈值**，记 FAIL 在案；可关注 `KindConcurrent` 的即时重试在 sticky 下会立刻打回同节点（候选是否应短暂避开并发 503 凭据，留作产品评估项，本轮不改）。

### 4.2 R-08-auth-401 FAIL（auth 熔断冷却周期累积 20min vs `max_wait=1080s`）

- 目标 cred 99569/port 19086；fault 13:01:39Z（CST 21:01:39）注入 401（cfl 4 条 auth 401）后 cred 99569：
  - `availability_state=auth_failed`，`availability_recover_at` +15min；`circuit_state=open`，`cooling_until` +20min；`state_reason_code=auth`；
  - 网关日志 `circuit half-open ... error_kind auth cooling_duration_ms 1200000 cooling_cycle 3`，直到 **13:21:41.778Z** 半开、13:21:42.843Z closed；凭据级探针 13:17:05Z 已翻 ready，但绑定级 auth 熔断仍 open。
- recovery 起点约 13:02:45Z + `max_wait_seconds=1080` ⇒ 13:20:45Z 超时；比熔断半开早约 **55 秒**，故 `returned=0/4`、`elapsed=1086.1s/1080s`。
- 产品策略：`domains/credential/breaker.go` `KindAuth: {InitialCooling 5m, MaxCooling 24h, RecoveryExponential, ShrinkFactor 0.5}` ⇒ 第 3 档 20min；前两轮 R-08 PASS（`190334`: 568.3s/1080s，目标 99568；`124657`: 941.7s/1080s，目标 99566）因冷却周期较低才落在窗内。
- 既往记录：`20261224-full-gap-test-report.md:51` 已记载「auth 5→10→20min 级退避超过 480–1080s 轮询窗，属产品/场景参数匹配问题」；本轮同样**不把 `max_wait_seconds` 从 1080 调大**（会放宽判据），记 FAIL。

### 4.3 R-09 / R-10 FAIL（R-08 时间线级联）

- R-09 warmup 窗 13:20:47–13:21:21Z：cred 99569 仍处于 auth 熔断 open（13:21:41.778Z 才半开）；原钉在 99569 的 4 个会话（`4aa4e076ce450f28`、`b4816ae880240d74`、`eeab6d96195ff8dd`、`2ed14164d71e69b9`）被改派到 99572/99564/99565/99567 ⇒ `sticky_stable 16/20 rate=0.8`；warmup `mock_delta 19086=0` 佐证。
- R-10 warmup 窗 13:21:23–13:21:56Z：横跨 13:21:41.778Z 半开/13:21:42.843Z closed 临界点；99569 恢复后部分会话回钉、部分仍在别处 ⇒ `sticky_stable 10/12 rate=0.8333`（ok 105/105）。
- 13:21:42Z 之后 99569 已 `closed`/`ready`、`node_probe_state` `standard-beta` `last_direct_ok=t`（13:21:53Z），后续 R-11（21:22 起）warmup 20/20 稳定并通过。
- 结论：R-09/R-10 的 FAIL 是 R-08 auth 冷却 20min 未在 1080s 内恢复的时间线级联，不是新缺陷；同样按实际 FAIL 记录，不以重跑覆盖。

### 4.4 R-11 PASS 备注（含窗口余量观察）

- R-11 目标同样为 cred 99569/19086（承接 R-08 后恢复的凭据）：fault-c1 后 24.7s 切回；fault-c2 后 **332.8s/480s**（12 chunks，余量 147.2s），与 `probeRecoveryMaxBackoff=300s` 量级一致。cycle2 窗口余量偏小属风险登记项。

### 4.5 单 run 结论

- **未达「单 run 12/12 全绿」**。8/12 PASS；4 FAIL 均已归因并在案（R-05 边界方差；R-08 auth 冷却 20min vs 1080s 窗；R-09/R-10 级联）。不以拆分重跑拼成「12/12」的口径。

## 5. full L1–L7 重跑（已完成：总体 FAIL；4 PASS / 12 FAIL；L7 对账 9 PASS / 2 FAIL）

### 5.1 启动与结束

- 启动序列（全部标准入口）：
  1. R-LIVE 结束后 `env-down`（13:39:44Z，mock 12 端口停止、`still_up_ports=[]`、`.32` `api_keys.json` 删除、`05-reports/env-down.json` 更新）；
  2. `ci --mode full`（`GWLOAD_KEEP_GOING=1 GWLOAD_RESOURCE_SAMPLING=1`）：
     - 13:39:53Z preflight/env-up：`gateway_url=http://192.168.31.211:8783`、`mock_healthy_ports=12`、`db schema objects 20/20`；
     - 13:40:50Z seed：`providers=12, credentials=12, model_offers=72, api_keys=60, keys_recovered=60`；URSM warmup `views_written=216 / http_calls=36 / tenant_restored=true`；
     - 13:40:51Z `action_run` 启动：**`run_id=20261225T134051-790513000`**，16 步，计划 42060s（11.68h，默认时长不缩短）。
- 结束：**2026-12-25T21:54:45Z（CST 2026-12-26 05:54:45）**，实际约 8.2h（多步因 `error_rate_window` 提前停止）。
- `run-summary.json`：`status=FAIL`、`reconciliation_status=FAIL`、`runner_totals={total:177173, ok:168636, fail:8537}`、`mock_totals={requests_total:178853, requests_success:170308, requests_error:8545}`。
- `ci` finally 已执行 `env-down`（21:54:50Z）：`mock.status=down`、`stopped_ports` 12 个、`still_up_ports=[]`、`keys_file_removed=true`；收尾核对 `.30` 12 端口全部不可连、`.32` `/tmp/gwload-runner-20261221/api_keys.json` 不存在、211 `/version` 仍为 `2.6.22-8ec93e73-dirty-20261225-3559`。

### 5.2 各步结果（`run-summary.json` / `rounds/*/summary.json`）

| 步骤 | clients | ct | 计划s | 起–止（UTC） | total | ok | fail | ok_rate | p95 ms | p99 ms | error_classes | 提前停因 | 结论 |
|---|---:|---:|---:|---|---:|---:|---:|---:|---:|---:|---|---|---|
| 00-L1-healthy | 20 | 30 | 600 | 13:40:53–13:50:59 | 3233 | 3233 | 0 | 1.0 | 9402.6 | 13406.4 | {} | - | PASS |
| 01-L2-healthy | 20 | 30 | 600 | 13:50:59–14:01:14 | 3511 | 3511 | 0 | 1.0 | 8922.6 | 13690.9 | {} | - | PASS |
| 02-L2-healthy | 60 | 30 | 600 | 14:01:14–14:11:21 | 4478 | 4478 | 0 | 1.0 | 15925.7 | 25070.2 | {} | - | PASS |
| 03-L2-healthy | 150 | 30 | 600 | 14:11:21–14:12:26 | 327 | 289 | 38 | 0.8838 | 30702.1 | 30958.3 | timeout 38 | `error_rate_window:0.0506` | FAIL |
| 04-L2-healthy | 200 | 30 | 600 | 14:12:26–14:13:16 | 219 | 19 | 200 | 0.0868 | 30968.3 | 30970.4 | timeout 200 | `error_rate_window:1.0000` | FAIL |
| 05-L3-healthy | 60 | 30 | 1800 | 14:13:16–14:32:47 | 7323 | 7267 | 56 | 0.9924 | 18530.4 | 28670.4 | timeout 56 | `error_rate_window:0.0514` | FAIL |
| 06-L4-healthy | 150 | 30 | 7200 | 14:32:47–14:34:04 | 397 | 325 | 72 | 0.8186 | 30640.5 | 30790.9 | timeout 72 | `error_rate_window:0.0524` | FAIL |
| 07-L5-single_provider_500 | 150 | 30 | 1200 | 14:34:04–14:35:06 | 286 | 246 | 40 | 0.8601 | 30922.0 | 30927.9 | timeout 40 | `error_rate_window:0.0511` | FAIL |
| 08-L5-single_provider_slow | 150 | 30 | 1200 | 14:35:06–14:55:44 | 8397 | 6363 | 2034 | 0.7578 | 30999.2 | 31005.5 | timeout 2029, http_499 5 | 跑满 | FAIL |
| 09-L5-rate_429 | 150 | 150 | 1200 | 14:55:44–15:16:07 | 9493 | 9489 | 4 | 0.9996 | 31825.8 | 40561.8 | upstream_blocked 4 | 跑满 | PASS |
| 10-L5-quota_exhausted | 150 | 30 | 1200 | 15:16:07–15:18:13 | 804 | 769 | 35 | 0.9565 | 29898.6 | 30806.7 | timeout 35 | `error_rate_window:0.0507` | FAIL |
| 11-L5-all_bad | 150 | 150 | 1200 | 15:18:13–15:35:00 | 5424 | 263 | 5161 | 0.0485 | 79362.2 | 114446.4 | upstream_blocked 5146, gateway_5xx 2, timeout 13 | `error_rate_window:0.0537` | FAIL |
| 12-L5-broken_stream | 150 | 30 | 1200 | 15:35:00–15:37:08 | 1025 | 290 | 735 | 0.2829 | 30417.1 | 30854.9 | upstream_blocked 675, timeout 60 | `error_rate_window:0.0517` | FAIL |
| 13-L5-recovery | 150 | 30 | 1200 | 15:37:08–15:37:34 | 169 | 9 | 160 | 0.0533 | 13526.9 | 14065.4 | upstream_blocked 160 | `error_rate_window:1.0000` | FAIL |
| 14-L6-soak_mixed | 60 | 150 | 21600 | 15:37:34–21:38:05 | 132087 | 132085 | 2 | 1.0 | 20785.4 | 32666.5 | gateway_5xx 2 | 跑满 | PASS |
| 15-L7-converge | 0 | - | 60 | 21:38:05–21:54:45 | - | - | - | - | - | - | - | 对账未收敛 | FAIL |

- 阶段判定：L1 PASS；L2 FAIL；L3 FAIL；L4 FAIL；L5 FAIL（仅 09-L5-rate_429 PASS）；**L6 PASS**（满 21600s）；L7 FAIL。
- L5 fault_evidence：
  - 00–11 步的 `recovery_all_ports_serving` / `injection_*` 均 PASS（11-L5-all_bad `injection_all` PASS：6019 请求 6019 错误，12 端口全触达）；
  - **12-L5-broken_stream `fault_evidence=FAIL`**：`injection_flaky` `role=flaky mode=broken_stream ports=[19088,19089] requests=0 errors=0 issues=['19088:no_requests','19088:no_error_responses','19089:no_requests','19089:no_error_responses']`；
  - **13-L5-recovery `fault_evidence=FAIL`**：`recovery_all_ports_serving` `ports_serving=4/12 missing=19080,19081,19083,19085,19086,19088,19089,19091`（missing 项 `total=0 mode=healthy`）。
  - 备注：12/13 步在上一步 11-L5-all_bad 提前停止（~1007s/1200s）后仅运行 128s/26s 即因 `error_rate_window` 提前停止；missing 端口多为 `total=0`（请求未被路由到该端口），与 all_bad 后凭据仍在冷却/不可用态一致，登记为提前停级联的待复核项（未做逐凭据状态取证）。

### 5.3 L7 对账（`reconciliation.json`，绑定 `run_id=20261225T134051-790513000`，`generated_at_utc=2026-12-25T21:54:45Z`，`query_errors={}`）

- 窗口：`2026-12-25T13:40:51Z → 21:54:19Z`；断言 **9 PASS / 2 FAIL / 0 UNKNOWN**。
- 收敛（`reconcile_convergence`）：`converged=false`、27 次轮询、`elapsed_seconds=913.178` > `timeout_seconds=900`、`last_error=null`；读数：21:39:06Z `missing=504 / db_total=176658` → 21:39:43Z `missing=130 / 177038` → 21:40:20Z `missing=4 / 177166` → 之后恒 `missing=4 / 177166`（至 21:54:14Z）；`outbox_pending=0` 全程。

| 断言 | 状态 | 读数 |
|---|---|---|
| request_log_presence | PASS | db_total=177166 db_success=169187 runner_total=177173 runner_ok=168636 |
| request_log_key_coverage | **FAIL** | total=177166 client_request_id_present=**177165** campaign_prefixed=177165（缺 1 条 client_request_id） |
| request_log_runner_accounting | PASS | db_success=169187 runner_ok=168636 diff=551 ≤ tolerance=3372 |
| session_turn_complete | PASS | success=169187 success_with_session=169187 missing=0 multi_session=0 duplicate_rows=0 |
| idempotency_no_duplicate_consume | PASS | consume_rows=168671 consume_requests=168671 duplicate_groups=0 |
| tenant_ledger_matches_credits | PASS | billable_success=168667 tenant_charge_ok=168667 |
| three_tier_ledger_consistency | PASS | tenant-only fallback verified（not_whitelisted）：billable=168667 org_present=0 user_present=0 |
| no_ghost_bills | **FAIL** | failed_billed=0 **missing_request_log=4**；samples：`1b965acd3bb49162ca64899137a28a26`、`5b4249406b25060b638851d1b2b3c262`、`9dc9e97f7b157c857666f666b1b6c94e`、`ccea528421e6d068ed5a8a64d8c82fab` |
| retry_queue_converged | PASS | pending=0 failed=0 completed=37 |
| wallet_delta_reconciles | PASS | checked_wallets=39 mismatches=0 hot_rows=168671 parent_rows=0 |
| mock_receipt_aggregate | PASS | mock_total=178853 mock_success=170308 db_success=169187（聚合计数，无逐请求回执） |

### 5.4 `missing_request_log=4` 归因取证（211 `acc-pg17/llm_gateway` 只读）

- 4 条 request_id 在 `credit_ledger_hot` 均有 `consume` 行（`tenant_id=gwload-tenant-01/02/03`、`pool=granted`、`amount=-1`），`created_at`（UTC）分别为：

| request_id | 租户 | 账本 consume 时间（UTC / CST） | 是否在 L6 soak 窗（15:37:34–21:38:05Z） | `billing_retry_queue` |
|---|---|---|---|---|
| `9dc9e97f7b157c857666f666b1b6c94e` | gwload-tenant-01 | 16:24:33Z / 00:24:33 | 是 | 无行 |
| `5b4249406b25060b638851d1b2b3c262` | gwload-tenant-01 | 18:41:57Z / 02:41:57 | 是 | 无行 |
| `1b965acd3bb49162ca64899137a28a26` | gwload-tenant-02 | 18:56:34Z / 02:56:34 | 是 | id=30：`retry_type=deduct_credits`、attempts=1/10、last_error=`context deadline exceeded`、created 02:52:13、completed 02:56:34、status=completed |
| `ccea528421e6d068ed5a8a64d8c82fab` | gwload-tenant-03 | 20:06:39Z / 04:06:39 | 是 | id=33：同型（created 04:02:13、completed 04:06:39、status=completed） |

- 4 条在 `request_logs_with_current_month` 均 0 行、在 `session_turns_with_current_month` 均 0 行；`billing_retry_queue` 2 行均 `completed`（账务扣费重试成功），但 **request_log 行始终未出现**。
- 归因（事实）：4 条全部发生在 L6 soak 长窗内，runner 侧计入成功（ok），账本 consume 已完成 ⇒ 产品侧 **request_log 落库在 DB 超时（`context deadline exceeded`）后走成「账本有、日志无」**；账务有 `billing_retry_queue` 重试路径，request_log 无对应补写/重试路径（本轮未改产品码，登记为后续项）。
- 对比 v8 full：`missing_request_log` **258 → 4**（减少 98.4%），但**未归零** ⇒ `no_ghost_bills` 仍 FAIL。

### 5.5 运行期根因取证（只读，211）：延迟整体放大 ~4×，早于本车道部署；共享 PG 积压与后台 worker 重查询

- 同口径健康路径延迟（R-01 warmup p95）随 build 变化：build **3548**（`a706a974`，12-24 16:47 CST）**1.88s** → build **3554**（`0cfbe197`，12-25 10:56 CST）**9.07s** → 3555 6.54s → 3557 7.59/11.0s → 3559 9.31s ⇒ 劣化早于本车道 3558/3559 部署。
- v8 full 时 L2 150/200 clients PASS（p95 11.4/14.9s、12074/11874 请求）；本轮 03/04 步 p95 30.7/31.0s、仅 327/219 请求即早停。
- 211 共享 PG 积压（只读快照）：`request_metrics_refresh_pending=219,867`；`request_metrics_pending=94,113`（最早 14:55:20Z＝L5 slow 开始）；`request_journey_observation_outbox=1,259,895` 行（最早 12-24 17:36Z）；journey metrics：`enqueue_failure_total=910,499`、`queue_full=910,079`、claim 56,768、ack 44,386、retry{projection}=12,353、recorder queue depth 4,094、seq_gap 308,506；`gateway_request_metrics_projection_wait_seconds` count 161,247 / sum 1.366e6（avg 8.47s）。
- PG 活跃重查询：`promote_session_turn_details_hot_to_partition` >1m49s；`internal/routeeconomics/history_sql.go` 查询 38s；`bg/project_backfill_worker.go` 18s；metricsstore projection 5–25s；网关日志 `request metrics projection batch failed: timeout context deadline exceeded` 6 次。
- 网关日志：`provider attempt outcome/dispatch persistence failed`、`provider transport send evidence could not be journaled`（context deadline exceeded）；`request journey observation degraded` 8,929；`telemetry context_attrs: queue full` 792；`trace.FlushToPG: request log row not found` 890；`billing engine gate: config load failed, allowing (fail-open)` 1,109（gwload 租户无 billing config，每请求 DB 查询失败）。
- 单请求日志分解（总 9.67s）：request start 18:27:04.969 → candidates_resolved 18:27:11.606（elapsed 741ms；此前约 5.9s 在中间件/认证/配额等 DB 往返）→ session_compressor_prepare_done 12.410（516ms）→ upstream_call_starting 12.886 → upstream_http_attempt 13.347 → audit completed 14.610（latency_ms 549）→ http_request 14.641（duration_ms 9672）。
- 既有/并行改动核对：`f78070989f`（并入 build 3554）把 `middleware/quota_check_mw.go` 4 条串行 DB 往返合 1 条 LEFT JOIN（其注释实测 handler 入口到派发入队 20.9s）；`eefc6f7d45`（Casdoor）不改 middleware/API key 链路；`6ed7e6219f`（S-W0/S-W4/T-05）egress gate 为纯函数；本车道 `bg/probe_queue.go` 改动仅在探测入队支路（step 07 fault 窗内 cred 99569 `node_probe_runs=0` 佐证无关）。
- 结论：本轮 full 流量 FAIL 主因归为 **211 共享 PG 积压（journey outbox 126 万行、metrics pending/refresh 31 万条、projection 批 30s 超时）+ 既有后台 worker 重查询**放大了请求预处理延迟；本轮未改这些路径、未清 211 DB（只读边界）。

### 5.5.1 补充取证（只读，211）：journey outbox 积压的**机制**——claim 查询退化为 Seq Scan，drainer 从未认领过这些行

> §5.5 已定位「211 共享 PG 积压」这一现象。本小节给出积压**为什么自我维持**的机制证据：
> outbox 不是「写得慢」，而是 **drainer 认领不动**，且该表在 12-24 18:00Z 之后**从未被清空过**。

**(a) 幸存行从未被认领（attempts=0 / claim_owner=NULL / last_error=''）**

```sql
SELECT status, count(*), count(*) FILTER (WHERE attempts>0) AS claimed,
       count(*) FILTER (WHERE claim_owner IS NOT NULL) AS has_owner,
       count(*) FILTER (WHERE last_error<>'') AS has_err
FROM request_journey_observation_outbox GROUP BY 1;
-- => pending | 1379083 | 0 | 0 | 0   （failed=0, processing=0）
```

- 1,379,083 行幸存记录**全部** `attempts=0`、`claim_owner IS NULL`、`last_error=''` ⇒ **一行都没被 claim 过**（不是「claim 了但 delivery 失败」）。
- 与 §5.5 的 Prometheus 计数不矛盾：`claim`/`ack` 计数器在**事务提交后**自增，而 ack 成功会 `DELETE` 该行（`domains/requestjourney/observation_outbox.go:334`）⇒ 被成功处理的行根本不在表里。
- 反推：到达总量 ≈ 1,379,083（幸存）＋ 44,386（已 ack 删除）≈ **1,423,469**；drainer 只认领 **56,768** ⇒ **认领率 3.99%，即 96% 的持久化观测从未被认领**。

**(b) claim 查询退化为 Seq Scan（EXPLAIN ANALYZE，只读事务内）**

```sql
BEGIN;
SELECT set_config('app.bypass_rls','true',true);
EXPLAIN (ANALYZE, COSTS OFF, TIMING OFF)
SELECT id, payload, payload_hash, attempts, claim_fencing_token
FROM request_journey_observation_outbox
WHERE ((status IN ('pending','failed') AND next_retry_at <= now())
    OR (status='processing' AND (claim_until IS NULL OR claim_until < now())))
ORDER BY created_at FOR UPDATE SKIP LOCKED LIMIT 32;
ROLLBACK;
```

```
Limit (actual rows=32 loops=1)
  ->  LockRows (actual rows=32 loops=1)
        ->  Sort (actual rows=64 loops=1)
              Sort Method: external merge  Disk: 860848kB     ← 860 MB 磁盘外排
              ->  Seq Scan on request_journey_observation_outbox (actual rows=1380512 loops=1)
Planning Time: 26.358 ms
Execution Time: 7753.809 ms
```

- 表体 3,882 MB + 索引 1,614 MB（合计 5,496 MB），`n_dead_tup=3,547,503`、**自 12-24 18:28 起未再 autovacuum**（`last_autovacuum=2026-12-24 18:28:56`）。
- 现有部分索引 `idx_request_journey_observation_outbox_due ON (next_retry_at, created_at) WHERE status IN ('pending','failed')` **用不上**：查询带 `ORDER BY created_at … FOR UPDATE SKIP LOCKED`，规划器选了 Seq Scan + 外排。

**(c) 单次 claim 事务耗时 6.69 s，而 drainer 轮询间隔 1 s ⇒ 结构性亏损**

```sql
\timing on
BEGIN; SELECT set_config('app.bypass_rls','true',true);
SELECT count(*) FROM (SELECT id FROM request_journey_observation_outbox
 WHERE ((status IN ('pending','failed') AND next_retry_at <= now()) OR (status='processing' AND (claim_until IS NULL OR claim_until < now())))
 ORDER BY created_at FOR UPDATE SKIP LOCKED LIMIT 32) x;
ROLLBACK;
-- count=32, Time: 6690.997 ms
```

| 项 | 值 | 来源 |
|---|---:|---|
| drainer 轮询间隔 | 1 s | `domains/requestjourney/observation_outbox.go:18#defaultObservationOutboxPollInterval` |
| 单批上限 | 32 行 | `domains/requestjourney/observation_outbox.go:19#defaultObservationOutboxBatch` |
| 单次 claim 事务实测 | **6.69 s** | 上文只读复现（表小/热时 4.3 s，冷时 6.7–7.8 s） |
| ⇒ 实际认领吞吐上限 | ≈ **4.8 行/s** | 32 ÷ 6.69 |
| 到达峰值 | **55.3 行/s** | `12-25 05` 小时 199,112 行 |
| ⇒ 结构性亏损 | **≈ 50 行/s** | 积压必然单调增长 |

- 即使 claim 查询是瞬时的，名义上限 32 行/s 也**低于** 55.3 行/s 的到达峰值 ⇒ **批量大小/轮询间隔本身就不足以排空**，Seq Scan 只是把它从 32/s 压到 4.8/s。
- 现场佐证：`pg_stat_activity` 连续采样恒有 **2 条** claim 查询在跑、age 3–8 s；`outbox dispatch paused: destination backpressure` 每分钟一条；`session_aggregate_outbox: tick error — claim row: timeout: context deadline exceeded` 每约 2 分钟一条。

**(d) 对请求面的传导（为何 CT=30 s 在 ≥150 clients 时全量 timeout）**

- claim 事务在 6.69 s 内持有行锁与连接，**同一 PG 实例**上 `session_aggregate_outbox`（1,163,640 行 / 3,151 MB，pending 221,365，最早 2026-11-06 起累积）与 `sessionv2mirror` 的 per-request `pool.Begin(ctx)`（500 ms 预算，`internal/sessionv2mirror/outbox.go:93`）同步抢同一连接池 ⇒ 网关日志 `sessionv2mirror: outbox registration begin failed, degrading to in-process backlog` / `session_aggregate_outbox: tick error`。
- 服务端 `request_logs` 侧读数印证：00-L1（20 clients）窗内服务端 p95 **825 ms**，客户端 p95 **9,402.6 ms**（差 ≈**11.4×**）⇒ 客户端看到的 30 s timeout 多数是**服务端已算完、响应尾被 DB 往返拖住**，与 §5.5 单请求分解（5.9 s 花在中间件/认证/配额 DB 往返）一致。（02-L2 60 clients 窗服务端 p95 1,015 ms，同向。）
- 网关日志 `request journey observation degraded — request journey durable outbox enqueue: request journey recorder queue is full` 3 小时内 **9,927** 条、`trace.FlushToPG: request log row not found` **1,942** 条 ⇒ recorder 有界队列（cap 4096，`domains/requestjourney/recorder.go:14`）被 durable outbox 泵（单写者、每写 5 s 超时）持续压满。

**(e) 积压的时间线（为何 12-24 v8 基线 PASS、本轮 FAIL）**

| 时点（UTC） | 事件 | outbox 行数 |
|---|---|---:|
| 12-24 10:21:30–16:47:11 | v8 full 压测（AGENTS.md L472 记的 full run） | **0**（表为空） |
| 12-24 17:36–18:00 | durable observation outbox 首次出现写入 | 0 → 12,428（18 时） |
| 12-25 02:00–13:40 | 非压测期持续累积（夜间批次 + 12-25 05 峰值 199,112） | 912,003（开跑前） |
| 12-25 13:40:51–21:54:45 | 本轮 full（`run_id=20261225T134051-790513000`） | 1,379,083（收尾） |

- v8 full 跑在**空表**上（12-24 10:21Z 时表内 0 行）⇒ L2 150/200 clients 可 PASS；本轮开跑前已积 **912,003** 行 ⇒ 03/04 步在 327/219 请求即早停。
- 结论：**积压是 12-24 压测自身留下的、且此后从未被排空**，不是本轮引入；本轮把它放大成 ≥150 clients 的全面 timeout。

**(f) 本轮未做（只读边界）与建议处置**

- 本轮**零 DB 写**（未 DELETE/TRUNCATE、未改索引、未 VACUUM）、**零 schema 变更**、**零部署**；上述全部为只读取证（`SELECT` / `EXPLAIN ANALYZE` 在显式 `BEGIN…ROLLBACK` 内执行，不落写）。
- 建议处置（待 owner 拍板，本轮未执行）：
  1. **给 claim 查询补可用的索引路径**：现有 `idx_..._due(next_retry_at, created_at) WHERE status IN ('pending','failed')` 与 `ORDER BY created_at FOR UPDATE SKIP LOCKED` 不匹配；按 `(created_at)` 或 `(status, created_at)` 侧补索引/改排序键，让 planner 走 Index Scan 而非 Seq Scan + 860 MB 外排；
  2. **修「积压自我维持」**：drainer 需按 backlog 自适应批量与轮询间隔（当前 32 行/1 s 恒定），且到达峰值 55.3/s 高于名义 32/s；
  3. **补 drainer 失败可观测**：`RunOnce` 对 claim 错误**静默 return**（`domains/requestjourney/observation_outbox.go:186-188`，无 `slog`）⇒ 积压期间无任何告警，只能靠 DB 侧计数反推；
  4. **清历史积压**：1.38M 行 / 5.5 GB（含 3.5M dead tuple、12-24 起未 autovacuum）需独立处置窗口（DELETE + VACUUM 或分区裁剪），不宜与压测同窗；
  5. **复跑 full 的前置**：①②③落地并清掉积压后重跑；在此之前不重跑拼通过、不放宽任何阈值/断言（同 §5.7 第 4 条）。

### 5.6 资源采样（J4，`campaign-summary.md`：15 步、1643 次采样，`COLLECTED`）

- 活跃槽 b@8783 采样已生效（a/s 恒 0）：`llm-gateway-211-b` CPU max **2495.33%**（03-L2）/ avg 峰值 793.49%（04-L2）；mem max **964.0 MiB**（14-L6）；goroutines max 2234（04-L2）；open fds max 902（08 slow）；`pg.active` max 33（14-L6）/ 32（12）；`pg.lock_wait` max 11（01-L2）；redis mem max 2900.99 MiB（14-L6）；各步 `request_wal_event_max` 全 0（无 fallback/overflow/replay）。

### 5.7 full 结论（与 v8 对比）

1. **`missing_request_log`**：v8 258 → 本轮 **4**（未归零；4 条全在 L6 soak、账本 consume 已成、其中 2 条 `billing_retry_queue` `deduct_credits` 超时重试 completed；request_log 无补写路径，§5.4）。
2. **响应尾超时**：v8 的响应尾阻塞**未复现**——L6 soak 跑满 21600s、PASS，p95 20,785.4ms、p99 32,666.5ms（ct=150s），error_classes 仅 `gateway_5xx:2`、无 timeout。
3. **但健康路径在 ct=30s 下 ≥150 clients 大量 timeout**（03/04 步 timeout 38/200，p95 ~30.8s）⇒ full 总体 FAIL、L2–L5 多步 `error_rate_window` 提前停止；与共享 PG 积压（§5.5）一致，非本轮改动引入。
4. **积压的机制已定位（§5.5.1）**：journey outbox 的 claim 查询退化为 Seq Scan（1,380,512 行 / 860 MB 磁盘外排 / 单事务 6.69 s），而 drainer 轮询 1 s、批 32 ⇒ 认领上限 ≈4.8 行/s，到达峰值 55.3 行/s ⇒ **积压自我维持**；1,379,083 行幸存记录 `attempts=0`、`claim_owner=NULL` ⇒ **一行都没被认领**。且积压**自 12-24 18:00Z 起从未排空**（v8 full 跑在空表上）⇒ 12-24 基线 PASS、本轮 FAIL 的差异由「DB 是否空」解释，而非本轮代码改动。
5. **复跑 full 通过的前置**：先处置 211 共享 PG 积压（request_journey_observation_outbox / request_metrics 积压与 projection 超时、重后台查询）并补 request_log 超时写入补偿；在此之前 full 不重跑拼通过、不放宽任何阈值/断言。
6. **本轮新增待处置项（§5.5.1(f)，本轮未执行）**：① claim 查询补可用索引路径（现 `idx_..._due(next_retry_at, created_at) WHERE status IN ('pending','failed')` 与 `ORDER BY created_at FOR UPDATE SKIP LOCKED` 不匹配 ⇒ planner 走 Seq Scan）；② drainer 按 backlog 自适应批量/轮询（名义 32 行/s 本就 < 到达峰值 55.3 行/s）；③ 补 drainer 失败可观测（`RunOnce` 对 claim 错误**静默 return**，积压期间零告警）；④ 1.38M 行 / 5.5 GB 历史积压独立处置窗口（DELETE + VACUUM 或分区裁剪）；⑤ `request_log` 写入超时后无补写路径（§5.4 的 4 条 ghost bill 同源）。

## 6. 测试命令与结果（本轮）

```bash
# 一次性本地 PG 契约测试（probe queue pull-forward）
TEST_PG_URL='postgres://xutaohuang@127.0.0.1:5432/llmgw_probe_forward_test?sslmode=disable' \
  go test ./bg/ -run 'TestPullForwardFutureReadyTask' -count=1 -v        # PASS
go test ./bg/ -count=1                                                   # ok（首版 35.3s / 收紧版 35.6s）
go build ./...                                                           # OK

# 211 部署（标准脚本）
DD_SSH_TARGET=211 /opt/homebrew/bin/bash scripts/deploy-211.sh           # build 3558 → 3559，DEPLOY_RC=0
curl -sS http://192.168.31.211:8783/version                              # 2.6.22-8ec93e73-dirty-20261225-3559

# full L1–L7（标准入口；跑前确保 mock 池空闲）
GWLOAD_TARGET=existing211 GWLOAD_ENV_APPROVED=1 GWLOAD_KEEP_GOING=1 GWLOAD_RESOURCE_SAMPLING=1 \
  PYTHONDONTWRITEBYTECODE=1 python3 -u -B \
  docs/测试/04-gateway-parallel-high-pressure-20261221/runner/campaign_ctl.py ci --mode full
# 结果：FULL_RC=1；run_id=20261225T134051-790513000；status=FAIL；reconciliation_status=FAIL
```

## 7. 遗留与边界

1. R-05 `fault_port_attempts_bounded` 在 1.5×affected 边界上（44/45 与 49/45 两态）；`KindConcurrent→RetryNow` 在 sticky 下立即重打同节点，是否应短暂避让该凭据留作产品评估（本轮不改、不放宽阈值）。
2. auth 熔断 5→10→20min 冷却升级与 R-08 `max_wait_seconds=1080` 的参数匹配问题（既有记载，本轮复现）；如产品侧要收敛，应评估 `KindAuth` 退避上限或凭据级恢复联动绑定级熔断的时序。
3. 探针队列诊断结论新增：仅靠 `rearmCredentialFailuresSQL`/`clampRecoverableProbeSchedulesSQL` 无法修复队列远期 ready 行；本轮已以 `Enqueue` dedup 冲突分支拉回（24h 上界 + 配额守卫）修复。
4. 凭据 62 的 6h 协议停泊行（`glm-4-9b-chat`/`glm-asr` http_400/http_429）为合法停泊；24h 上界下不被拉回。
5. `.30` SSH banner 偶发超时：`env-up` 曾超时一次，重试成功；`mock_pool` 已内置 4 次重试（含 L6 轮换路径）。
6. 未部署 154（本轮无 154 改动）；无 schema 变更/迁移；无凭据轮换。
7. 版本号 `-dirty` 仅因工作区未提交 `env-up.json`/`seed.json`（构建上下文取自本地工作树）；构建源码 = `8ec93e7389`。
8. **full FAIL 归因（本轮未修，后续项）**：① 211 共享 PG 积压（`request_journey_observation_outbox` 1,259,895 行、`request_metrics_pending` 94,113、`request_metrics_refresh_pending` 219,867、projection 30s 超时批、`promote_session_turn_details_hot_to_partition` >1m49s、`routeeconomics/history_sql.go` 38s）致请求预处理延迟整体放大 ~4×；早于本车道 3558/3559 部署，未清 211 DB。② 4 条 `missing_request_log`（全在 L6 soak；账本 consume 已成、其中 2 条 `billing_retry_queue` `deduct_credits` 超时重试 completed；request_log 无补写/重试路径）。③ `request_log_key_coverage` 缺 1 条 client_request_id。④ `billing engine gate: config load failed, allowing (fail-open)` 在 gwload 租户高频出现（每请求 DB 查询失败，1109 次）。
9. **full 复跑前置**：先处理 211 共享 PG 积压/投影与 journey drainer 性能并补 request_log 超时补偿；本轮不重跑拼通过、不放宽断言。
10. **12/13 步 fault_evidence FAIL**：12 步 `injection_flaky` 端口 19088/19089 请求 0（no_requests/no_error_responses）、13 步 `recovery_all_ports_serving` 4/12（missing 端口 total=0）；发生在 11-L5-all_bad 提前停止后的级联，登记为待复核（未逐凭据取证）。

## 8. 证据索引

- R-LIVE 单 run 复跑：`05-reports/routing-reliability/20261225T203928-40631/`（`run.json`、`run-summary.json`、各 `R-xx/result.json`）
- R-LIVE 首轮（发现僵尸行）：`05-reports/routing-reliability/20261225T190334-23520/`
- 修复提交：`0eae27b0ea`、`8ec93e7389`（`bg/probe_queue.go`、`bg/probe_queue_pull_forward_test.go`）
- 部署日志：`/tmp/l476_deploy_211_v3.log`（本机临时）
- full L1–L7：`05-reports/run-progress.json`、`05-reports/run-summary.json`、`05-reports/rounds/`（16 步 summary/mock-snapshot/resources）、`05-reports/reconciliation.json`、`05-reports/reconciliation-input.json`、`05-reports/campaign-summary.md`、`05-reports/env-up.json`/`seed.json`/`preflight.json`/`env-down.json`
- 本报告 HTML 版：`05-reports/20261225-l476-probe-queue-fix-rlive-full-report.html`
