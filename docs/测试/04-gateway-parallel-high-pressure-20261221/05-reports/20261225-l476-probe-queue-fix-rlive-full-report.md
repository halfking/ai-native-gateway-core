# 网关并行高压压测：探测队列远期行修复、211 部署与 R-LIVE 单 run 复跑 / full L1–L7 重跑报告（2026-12-25，L476 轮）

> 状态：**R-LIVE 单 run 已出（8 PASS / 4 FAIL，未达一次全绿，FAIL 如实保留）；full L1–L7 进行中（§5 待回填）**。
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
| full L1–L7（默认时长 42060s，不缩短） | 进行中：`run_id=20261225T134051-790513000`，`started_at_utc=2026-12-25T13:40:51Z`，16 步，当前 `00-L1-healthy` |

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

## 5. full L1–L7 重跑（进行中，待回填）

- 启动序列（全部标准入口）：
  1. R-LIVE 结束后 `env-down`（13:39:44Z，mock 12 端口停止、`still_up_ports=[]`、`.32` `api_keys.json` 删除、`05-reports/env-down.json` 更新）；
  2. `ci --mode full`（`GWLOAD_KEEP_GOING=1 GWLOAD_RESOURCE_SAMPLING=1`）：
     - 13:39:53Z preflight/env-up：`gateway_url=http://192.168.31.211:8783`、`mock_healthy_ports=12`、`db schema objects 20/20`；
     - 13:40:50Z seed：`providers=12, credentials=12, model_offers=72, api_keys=60, keys_recovered=60`；URSM warmup `views_written=216 / http_calls=36 / tenant_restored=true`；
     - 13:40:51Z `action_run` 启动：**`run_id=20261225T134051-790513000`**，16 步，计划 42060s（11.68h，默认时长不缩短），第 1 步 `00-L1-healthy`（600s）。
- 预计结束：约 2026-12-26 01:20Z 左右（CST 09:20，另加每步起停开销）。
- 跑完必须核验（结果出来后回填本节）：
  - v8 full 遗留问题：`missing_request_log=258` 是否复现、响应尾超时；
  - a/b 槽资源采样（本轮活跃槽 b@8783，`_resource_command` 已列 a/b/s）；
  - `reconciliation.json` / `run-summary.json` 与 `run_id=20261225T134051-790513000` 绑定、L7 断言；
  - `env-down.json` 由 `ci` finally 清理写入（若因所有权未清 mock，则另跑 `env-down`）。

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
```

## 7. 遗留与边界

1. R-05 `fault_port_attempts_bounded` 在 1.5×affected 边界上（44/45 与 49/45 两态）；`KindConcurrent→RetryNow` 在 sticky 下立即重打同节点，是否应短暂避让该凭据留作产品评估（本轮不改、不放宽阈值）。
2. auth 熔断 5→10→20min 冷却升级与 R-08 `max_wait_seconds=1080` 的参数匹配问题（既有记载，本轮复现）；如产品侧要收敛，应评估 `KindAuth` 退避上限或凭据级恢复联动绑定级熔断的时序。
3. 探针队列诊断结论新增：仅靠 `rearmCredentialFailuresSQL`/`clampRecoverableProbeSchedulesSQL` 无法修复队列远期 ready 行；本轮已以 `Enqueue` dedup 冲突分支拉回（24h 上界 + 配额守卫）修复。
4. 凭据 62 的 6h 协议停泊行（`glm-4-9b-chat`/`glm-asr` http_400/http_429）为合法停泊；24h 上界下不被拉回。
5. `.30` SSH banner 偶发超时：`env-up` 曾超时一次，重试成功；`mock_pool` 已内置 4 次重试（含 L6 轮换路径）。
6. 未部署 154（本轮无 154 改动）；无 schema 变更/迁移；无凭据轮换。
7. 版本号 `-dirty` 仅因工作区未提交 `env-up.json`/`seed.json`（构建上下文取自本地工作树）；构建源码 = `8ec93e7389`。

## 8. 证据索引

- R-LIVE 单 run 复跑：`05-reports/routing-reliability/20261225T203928-40631/`（`run.json`、`run-summary.json`、各 `R-xx/result.json`）
- R-LIVE 首轮（发现僵尸行）：`05-reports/routing-reliability/20261225T190334-23520/`
- 修复提交：`0eae27b0ea`、`8ec93e7389`（`bg/probe_queue.go`、`bg/probe_queue_pull_forward_test.go`）
- 部署日志：`/tmp/l476_deploy_211_v3.log`（本机临时）
- full L1–L7：`05-reports/run-progress.json`、`05-reports/run-summary.json`、`05-reports/rounds/`、`05-reports/reconciliation.json`（跑完回填）
