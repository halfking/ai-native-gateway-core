# 2026-12-22 full 第 4 轮 —— L1 4 条 503（并行部署新实例启动关闭全局 URSM ready 闸）

本文件记录 full 第 4 轮（`run_id=20261222T042805-350824000`）在 `00-L1-healthy`（20 clients / 600s）
出现的 4 条 503 失败。所有 211 查询均为只读；未删除任何历史测试数据。该缺陷已修复、负控验证并部署。

## 基础事实

- run_id：`20261222T042805-350824000`（full #4，target=existing211，2026-12-22 12:28 CST 启动）。
- 步骤结果：`00-L1-healthy` **FAIL**：total=7470，ok=7466，fail=4，ok_rate=0.9995，
  p95=2129.9ms，p99=3134.1ms，`error_classes={"upstream_blocked":4}`，
  mock_totals `7532/7532/0`（失败请求均未到达 mock）。full 随即 FAIL，L2–L7 未执行，
  `reconciliation_status=null`。
- 4 条失败请求（32 主机
  `/tmp/gwload-runner-20261221/results/20261222T042805-350824000/00-L1-healthy/requests.jsonl`）
  均 `ts_utc=2026-12-22T04:37:31Z` 发起、响应时间 `04:37:32.45–32.54Z`：

| client_request_id | server_request_id | model | 端点 | HTTP | latency | DB error_kind |
|---|---|---|---|---:|---:|---|
| `gwload-req-1833590054-5-5-41` | `74cd5282747b341e5ed786bc187a8305` | `__gwload_20261221__ultra-alpha` | messages | 503 | 1059ms | `model_not_found`（cred 99570/prov 115077） |
| `gwload-req-1833590054-9-4-43` | `2f32efd83f549919054702590b77adee` | `__gwload_20261221__tool-gamma` | responses | 503 | 483ms | `model_not_found`（cred 99573/prov 115080） |
| `gwload-req-1833590054-18-5-44` | `a2a4184e04b4eb9f5fae50f3e0231806` | `__gwload_20261221__vision-beta` | messages | 503 | 458ms | `model_not_found`（cred 99563/prov 115070） |
| `gwload-req-1833590054-0-3-42` | `c30e07cda17844c2857aaba253e7abb5` | `__gwload_20261221__tool-gamma` | chat | 503 | 1144ms | `no_candidates` |

`routing_decision_log` 中失败请求 `candidates_tried=0`、`error_class=model_not_found`、
`resolution_path=canonical`、`decision_trace` 含 `failure_reason=no_candidates_from_router` 且
`planned_candidates` 有 12 条候选 ⇒ 路由器已解析出候选，但在执行时读到 URSM v2 ready 闸关闭。

## 根因链（证据 + 代码）

1. **并行车道在 full #4 期间对 211 做蓝绿部署**：新实例启动日志（容器 `llm-gateway-211-a`，
   2026-12-22 04:37:32Z）：
   - `04:37:32.373Z` `ursm.v2: using dedicated redis db` `db=0 gateway_db=5`
   - `04:37:32.375Z` `ursm.v2 manager constructed` `mode=authoritative ready=false`
   - `04:37:32.504Z` `ursm.v2: authoritative gate opened after bootstrap and coverage validation`
     `node_count=2665 bootstrap_total=2665 bootstrap_written=2290 bootstrap_skipped=375`
   ⇒ 新实例启动把共享 Redis 的全局 `ursm:v2:meta:ready` 闸关闭约 **129ms** 后重新打开。
2. **失败时间点与该窗口逐毫秒吻合**：4 条请求全部落在 `04:37:31–32Z`，响应时刻
   `04:37:32.45–32.54Z` 正好在闸关闭窗口内；旧活动槽 b 在该时刻日志无 `router: URSM v2` warn，
   也无本轮缺陷 3 的 retry 日志（gate_closed 不重试，按预期 fail-closed）。
3. **代码路径**：
   - `cmd/gateway/main.go` authoritative 启动时无条件 `ursmV2Mgr.SetReady(ctx, false)`；
   - `domains/ursm/v2/recovery/manager.go#WarmupFromCoverage` 内部又无条件 `SetReady(ctx, false)`，
     随后 `ValidateCoverage` + `open_if_epoch` 才重新置 1；
   - 因此在役实例在共享闸关闭窗口内读到 `ReadyWithError → (false, nil)`，Router 走 fallback 返回零候选，
     请求以 503 `model_not_found`/`no_candidates` 结束（与缺陷 3 的「闸显式关闭不重试」语义一致）。
4. **性质**：这是滚动部署与共享权威闸的状态机冲突，不是缺陷 3 修复失效；任何容器（含 traffic-only
   副节点/候选槽）启动都会无条件关一次全局闸，导致在役槽流量零候选。

## 修复

- 提交：`5834557083 fix(ursm): 滚动部署不再关闭已验证的共享 ready 闸（gwload full#4 启动期 503 根修）`
  （原提交 `33a151d769`，rebase 到 origin/main `aad96728fa` 后为 `5834557083`）。
- 改动：
  1. `domains/ursm/v2/recovery/manager.go` 新增 `PrepareAuthoritativeStartup(ctx)`：
     - 闸门已开且 `ValidateCoverage` 通过 ⇒ 保持开启，不写 ready；
     - 闸门关闭/缺失/不可读或 coverage 不完整 ⇒ `SetReady(false)`（保留首切与陈旧 `ready=1` 的
       fail-closed 契约）。
  2. `WarmupFromCoverage`：先读当前 ready；已开闸时不先关闸，直接校验 coverage；
     校验失败才关闸（fail-closed）；关闭态沿用 `close → validate → open_if_epoch`。
  3. `domains/ursm/v2/manager.go` 暴露 `PrepareAuthoritativeStartup` 包装；
     `cmd/gateway/main.go` authoritative 启动改调 `PrepareAuthoritativeStartup`（30s 超时），
     保留开闸时记录日志。
- 测试：新增 `domains/ursm/v2/recovery/startup_gate_test.go` 7 条（覆盖开闸保持、coverage 不完整
  仍关闸、关闭态开闸、Prepare 各态、startup 全流程零关闸写）。
- 负控：撤掉 `PrepareAuthoritativeStartup` 的保持开闸分支 / 撤掉 `WarmupFromCoverage` 的已开闸判断 ⇒
  3 条测试当场红；恢复后绿。
- 验证：`gofmt -l` 零输出；`go build ./...`；`go vet ./cmd/gateway/ ./domains/ursm/v2/...`；
  `go test ./domains/ursm/v2/recovery/ ./domains/ursm/v2/`、`./cmd/gateway/ -run TestV2RecoveryGateAdapter`、
  `./domains/streaming/executors/ -count=1` 全绿。

## 部署与回归

- 并行车道使用标准脚本部署后，211 活跃槽 `b@8783`（build `2.6.21-bb2b72a6-20261222-3536`，含本修复 5834557083）
  启动日志实测：
  - `04:58:35.083Z` `ursm.v2: using dedicated redis db` `db=0 gateway_db=5`
  - `04:58:35.096Z` `ursm.v2: authoritative startup preserved open ready gate (coverage valid)`
  - `04:58:35.096Z` `ursm.v2 manager constructed` `mode=authoritative ready=true`
  - 不再出现旧版的 `ready=false` 窗口（旧版 04:37:32.375→32.504Z 关闭约 129ms）。
- 副节点 `s@8784`（traffic-only，build 3536）启动同样记录
  `05:01:37.529Z authoritative startup preserved open ready gate (coverage valid)`、
  `manager constructed ready=true`。
- 随后并行车道部署活跃槽 `a@8781`（build `2.6.21-f866e05e-20261222-3537`）也包含本修复。
- 部署后 smoke 回归（build 3536/3537）：run_id `20261222T050259-171729000`，`SMOKE_RC=0`，
  `00/01/02` 三步全部 PASS，最终统计 416/416/0（p95 1870.9ms）；日志 `/tmp/gwload-smoke-postdeploy5.log`。
- 备注：full #5（`20261222T050802-006012000`）在 `00-L1-healthy` 的 05:13:13Z 出现 45 条
  `network_error`，原因是并行车道在 05:11:08Z 起蓝绿切换活跃槽（a@8781 起，旧槽 b@8783 于
  05:13:41Z 退出），runner 直连旧槽端口被停，与本修复无关；full #6 在并行部署停止后重启。

## 证据路径

- 运行日志：`/tmp/gwload-ci-full4.log`（full #4）、`/tmp/gwload-deploy-fix5.log`（本轮部署）、
  `/tmp/gwload-smoke-postdeploy5.log`（部署后 smoke 回归）。
- 32 主机原始请求记录：
  `/tmp/gwload-runner-20261221/results/20261222T042805-350824000/00-L1-healthy/requests.jsonl`。
- 211 只读取证：容器 `llm-gateway-211-a` 启动日志（04:37:32Z）、旧槽 b 同时段日志、
  `request_logs_with_current_month`、`routing_decision_log_with_current_month`。
