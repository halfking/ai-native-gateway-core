# 代码对齐项目第二轮交接文档（2026-12-28 第二轮）

> 取代 `code-alignment-20261228-handoff.md`（旧稿有 831 测试函数 / 未跟踪 0 等失实读数，已加订正注）。
> 审计明细与证据见 `docs/audit/2026-12-28-代码对齐第二轮与批判式审计.md`。

## 一、已完成

1. **主仓同步**：合并 `origin/main`（含 `4a2c1f7825`）并解 `.gitignore` 冲突；本轮提交链：
   `ab5db05078`（ingress rebind 超时修复 cherry-pick）→ `9dd52a4707`（协议合规脚本假绿修复 +
   报告订正 + 忽略 scratch）→ `1229a060ee`（merge）→ 第二轮修复提交（IR 假绿测试重写、负控真执行、
   凭据回退健康面、复合调度默认 budget 拒流、RPM 上限被并发抬高、淘汰脚本/CI/文档失实订正）。
2. **分支**：有效分支 `fix/ingress-rebind-deadline-01a2b82e` 逐文件 cherry-pick 后删除；无效测试分支
   `test/balancenorm-integration-only` 与其子集 `test/security-desensitization-isolated-20261228`
   判无效删除（默认 go test 必红/依赖 /tmp/与现有单测重复）；5 个已合并分支删除；4 个带 82–88
   文件 staged WIP 的 worktree 分支**保留不动**。
3. **本地修改清理**：协议合规脚本从「命中 0 测试仍绿」修成真门（实跑 exit 0/22.1s/82.2%）；
   8 份测试脚本备份、伪测试脚本（`[模拟]` echo）、过期交接/诊断移入回收站；`.gitignore` 防复发；
   1,343 个 routing-reliability 代理报告（71MB）保留但不入库。
4. **审计修正**：详见同日审计报告 §2.1–§2.3。
5. **父仓**：`llm-gateway` main 已 ff 到 `55913fa`；子模块指针同步见父仓提交。

## 二、待办（按优先级）

1. **P1 复合调度策略发布毒化**：`domains/dispatch/pipeline.go` 中单条 `rpm_and_concurrent` 凭据在
   非 `redis_enforce` 后端导致 `ApplyPolicy` 整轮失败，后续凭据策略无法发布——需决定按凭据隔离失败
   还是阻断发布并加回归测试（先在仓库副本或临时测试中复现）。
2. **P1 复合闸等待/租约面**：RPM 饱和时持有并发槽最长 5s（与注释「立即释放」不一致）；Redis 租约
   TTL 默认 30s 而 `max_queue_wait_ms` 可配至 60s，需评估等待期间续租或在等待前释放并发槽。
3. **P1 PATCH 回归实跑**：在具备 V373 迁移的 PG17 库上设置 `TEST_DATABASE_URL`（或测试要求的变量）
   实跑 `admin/provider_credential_composite_patch_test.go`，此前默认环境为 SKIP。
4. **P1 CI 真库接线**：`full-test-suite.yml` 目前设 `DATABASE_URL`（真库测试读 `TEST_DATABASE_URL`/
   `TEST_PG_DSN`），且服务镜像是 `postgres:15`；需先验证迁移/种子后改镜像为 PG17 并接对变量。
5. **P1 前端实跑**：本轮新增 `@vitest/coverage-v8@5.0.2` 并改 Node 22，但未在本机/CI 实跑
   `pnpm install --frozen-lockfile && pnpm test -- --coverage`；需实跑确认覆盖率产物路径。
6. **P2 全量回归**：`go test ./... -count=1`（或项目标准全量门）、关键包 `-race`、部署脚本相关门；
   注意保留并行会话 worktree 不删。
7. **P2 遗留低危**：`admin/routing.go:3874` DB 错误一律 503；`CredsTab.vue` `rpm_limit || null`；
   `admin/provider_credential.go` 放行 `concurrency_mode=""`；`failure_burst` 是否纳入 429；
   `model_alternatives_iq_gate_test` 锁死缺陷；`large_ingress` 测试未走 `Wrap`。
8. **P2 未验证文档/报告**：`统一推理测试-验证报告-20261228.md` 的 25 条测试未在现 HEAD 重跑；
   `2026-12-28-供应商凭据统一测试验收缺口.md` 的「待查」矩阵未完成。
9. **并行会话**：`1dd887c319`、`cc20218c5c`、`3aed62cad7` 为并行会话在第二轮期间推送，未深审。

## 三、关键环境与命令

```bash
export PATH="/opt/homebrew/bin:/usr/local/go/bin:$PATH"   # go1.27.5
cd /Users/xutaohuang/workspace/ai-native-tools/llm-gateway/llm-gateway-go-codex
TEST_PG_DSN="postgres://xutaohuang@127.0.0.1:5432/postgres?sslmode=disable" \
  go test ./bg -run TestWriteHealthHardQuota -count=1 -v   # 本地 PG17.11，pg_temp 临时表，不写持久表
go test ./internal/ir/ ./domains/dispatch/ ./bg/ -count=1
"/Users/xutaohuang/.minimax/bin/mavis-trash" -- <paths>     # 可恢复删除
```

## 四、提交与推送纪律

- 只 `git add` 本会话文件；并行会话 WIP 与未跟踪报告绝不提交。
- 推送前 `git fetch origin` → `git merge-base --is-ancestor origin/main HEAD` 通过才推；
  推后 `git ls-remote origin refs/heads/main` 与 `git rev-parse HEAD` 对拍。
- 父仓 `llm-gateway`：`origin` 为 github halfking/ai-native-parent；子模块指针提交参考先例 `045a18a`
  （四个 llm-gateway 子模块指向代码仓 main 提交，installer 保持 `00ecab6`）。

## 五、续轮收口记录（2026-12-28 夜）

> 对应审计报告 §五。起点 `0f35f5b18a`；推送前仍须 `fetch` 核对并行会话新提交。

### 5.1 待办 1–6 状态

1. ~~P1 复合调度策略发布毒化~~ **已修**：`errGovernorSpecInvalid` 哨兵 + `ApplyPolicy` 单凭据
   隔离（`unavailableGovernor{}`），冷启动同口径；回归 `TestApplyPolicyIsolatesMisconfiguredCompositeCredential`。
2. ~~P1 复合闸等待/租约面~~ **已修**：`rpmTryAcquirer.TryAcquire` 一次性非阻塞，饱和立即释放并发槽；
   `redisSlidingWindowGovernor`/`rpmGovernor` 实现 `TryAcquire`；回归
   `TestCompositeGovernorSaturatedRPMDoesNotHoldConcurrencySlot`。
3. ~~P1 PATCH 回归实跑~~ **已修夹具并实跑**：provider 夹具补 `protocol/base_url`、DSN 变量改用
   `TEST_DATABASE_URL`/`TEST_PG_DSN`/`TEST_DB_URL`、错误详情 JSON 解码后断言；本地 V373 PG17 库
   7/7 PASS，无残留。
4. ~~P1 CI 真库接线~~ **已核实并部分修正**：`full-test-suite.yml` 镜像 `postgres:17-alpine` /
   `redis:7.4.11-alpine` + `TEST_REDIS_URL`；真库变量**不接**（stock PG17 缺 citus/pgcolumnar，
   权威新装链跑不起来；空库实测 apihub 6 条红），原因写入 workflow 注释；并修正该 workflow 前端
   覆盖率命令（pnpm 10 `--` 透传导致 `--coverage` 失效）→ `pnpm exec vitest run --coverage ...` +
   读 `coverage/coverage-summary.json`。
5. ~~P1 前端实跑~~ **已跑绿**：首跑暴露 29 键 × 6 语种缺失（`83c45d2ec1`/`a840b07be6` 只加
   zh-CN/en-US）→ 补 6 语种翻译（插 `creds` 块末尾保持 AGENTS.md 行锚）→ 465 文件通过 /
   6307 用例通过；覆盖率 Lines 66.39% / Statements 63.71% / Branches 52.06% / Functions 55.29%。
6. ~~P2 全量回归~~ **已跑**：`go test ./...` 455 包 ok / 8 包 FAIL；其中本轮引入的 5 项
   （lineanchorguard 台账、stdlibguard 旧测试产物、vitestfastguard 清单、datasource 变量名、
   AGENTS 行锚）已修并定向复跑绿；余下为环境性（插件 unix socket、域名解析）与既有登记簿债
   （docs_snapshot、W4OpRegistry、admin routes 快照、request surface、script family）。
   `-race`：dispatch ok 69.603s（0 race）；`./internal/ir/ ./bg/` ok 8.129s / ok 63.257s（0 race）。

### 5.2 新增待办（P1）

- **V373 迁移投递缺口**：`deploy/sql/migrations/V373__credentials_rpm_and_concurrent_mode.sql`
  在废弃目录、未进入 startup/installer 投递链 ⇒ 新装库/升级库都没有
  `chk_credentials_concurrency_mode` / `chk_credentials_rpm_and_concurrent_limits`。建议下轮按
  1022 先例新增 `sql/migrations/startup/1023_*`（+down+单测）、installer embeddata 同步、
  `runner.go StartupFiles`、重生成 `installed_startup_migrations.tsv`、
  `scripts/apply-db-revision-sequence.sh` 并跑迁移相关门。
- 既有并行/守卫台账债：`internal/lineanchorguard` 已重算；`docs_snapshot_ledger.tsv` 仍缺
  本日 4 份文档登记且 1 条归档行陈旧；`TestW4OpRegistry_MatchesCode` 94 处漂移；
  `TestAdminRoutesSnapshotMatchesGenerator`（main.go:8567→8590）；`TestRequestSurfaceDocEvidenceStillHolds`
  3 处区间漂移；`TestScriptFamily*` 计数；`TestShellFullwidthVarGateSeesNonASCIIFileNames` rc=139。
- 本机环境：插件进程族测试（cmd/gateway 4 + plugin-runtime/controller 6）unix socket 握手超时；
  `domains/health` `TestHTTPChecker_InvalidURL` 本机 DNS 可解析占位域名。

### 5.3 关键命令补充

```bash
# 官方生成器/旗标重算
go run ./cmd/tools/unjudged-ledger
go test ./internal/vitestfastguard/ -run TestVitestFastGateIncludeListMatchesRule -vitest-fast-gate-update -count=1
# 本地真库 V373 实跑（本地一次性 *_test 库）
TEST_DATABASE_URL="postgres://xutaohuang@127.0.0.1:5432/llmgw_stage1_quota_complete_20261228_181812_test?sslmode=disable" \
  go test ./admin -run TestUpdateCredentialCompositeModeValidation -count=1 -v
# 前端（本机 store 路径见审计 §5.5 备注）
cd web && pnpm exec vitest run --coverage --coverage.reporter=text-summary --coverage.reporter=json-summary --coverage.reporter=html
```
