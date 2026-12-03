# Handoff — 2026-12-04 批判式审计收口 + 三机部署（L 段补记）

## 一、本轮做了什么

**起点**：用户指令「对 2026-12-02 用户综合信息轮（`5c497e46f`）+ 并行车道续建
（`5ffdcd81e` 会话分析弹窗选择器）做批判式审计 → 修问题 → 更新文档 → 提交
合并推送 → 211 蓝绿部署 → 154/245 跟进 → handoff → HTML 总结」。

### 审计发现（逐条实证）

| # | 发现 | 严重度 | 处置 |
|---|------|--------|------|
| 1 | **授予链漏了对偶面**：`ValidateRoleGrant` 只判「新角色 vs actor」；tenant_admin（default 租户）可把同租户 super_admin **降级成 user**（新角色 user < tenant_admin ⇒ 放行），同族越权面：禁用/重置密码/删除上级账号 | P1 | 新闸 `ValidateActorOverTarget`：操作对象角色 ≥ 自己 ⇒ 403；updateUser/deleteUser/resetUserPassword 三条写路径接线 |
| 2 | **维度面板漏 org 收窄**：多级看板「组织」层下 clients/tasks 维度仍是租户全量（`SessionDimensionQuery` 无 Org 字段） | P2 | `SessionDimensionQuery.Org`（$9）+ SQL 谓词 `($9='' OR m.org_id=$9)`；list 形态 LIMIT/OFFSET 占位符 $9/$10→$10/$11 顺延（占位符冲突=本轮自己引入又被自己当场抓住的真缺陷） |
| 3 | **500 回显**（上游 `0d63042fd` 带入，双树对照非本轮）：`system_settings.go` 两处 `err.Error()` 直拼 500 响应体 | P3 | 改 `writeInternalErr` 契约（路径进结构化日志、响应只给操作名） |
| 4 | **canonical 读点登记簿腐烂**（上游 `e9fb85106` 带入，非本轮）：`internal/routeeconomics/history_sql.go` 未登记 | P3 | 按权威投影实测 19 列形态登记（quality_flags/provider_id 两列 details 腿 ⇒ classNeedsDetailsLeg）+ 进 time-windowed 簿 |

### 已确认无问题（审计也查过、事实为绿）

- org 收窄在 rankings/people/overview 三查询族完整（既有钉测 + 变异自证存活）
- 统计面板 org/owner 口径：并行车道 2026-12-03 收口轮已做显式披露（不假装收窄）
- `/api/my/profile` 只读语义、抽屉 isSelf 判据（id 相等）正确
- navHidden 后路由保留、navCounts/navLabelCollision/navCoverage 全绿（102 条）

## 二、改动文件（166a3ee72）

- `admin/users.go`：ValidateActorOverTarget + 三写路径接线
- `admin/users_actor_over_target_test.go`（新）：矩阵 7 条 + 写路径回归 4 条 + 正路 1 条
- `admin/session_dimensions_v2.go`：Org 贯通
- `admin/session_org_narrowing_test.go`：钉测扩到维度 SQL + handler
- `domains/metrics/request_session_dimensions.go`：Org 字段 + SQL 谓词 + 占位符顺延
- `domains/metrics/request_session_dimensions_owner_test.go`：arity 钉测 $9/$11
- `admin/canonical_read_points_registry_test.go`：补登 history_sql.go（两簿）
- `admin/system_settings.go`：两处回显改 writeInternalErr

## 三、测试读数（树 = 166a3ee72 基线 + 本轮）

- `go test ./admin/ ./domains/metrics/ -count=1` ⇒ ok（80.5s / 1.0s）
- 变异自证：摘除操作对象闸 ⇒ 回归判据当场红 ⇒ 还原复绿
- `go vet` / `go build ./...` / gofmt（本轮文件）⇒ 净
- web 门族（navCounts/navLabelCollision/navCoverage/navHidden/menuConfigSync）⇒ 102 绿

## 四、部署读数（已执行完毕，部署轮实测回填）

1. 211 蓝绿：active b(8783) be45cc64@3388 → 候选 a(8781) 上 166a3ee72+
   ⇒ **在役 `2.6.20-0a58d7c3-20261204-211`，build_seq 3389**，槽 a
   healthy，槽 b Exited(0) 平稳让位（docker ps 实测）。
2. 154：无缝换防 ⇒ **在役 `2.6.20-0a58d7c3-20261203-3214`**（port 8781，
   healthz ready=true；凭据冒烟 48/0 failed）。
3. 245：无缝换防 ⇒ **在役 `2.6.20-0a58d7c3-20261203-3215`**（port 8782
   healthz ok，总耗时 297s）。

**三机同版 `0a58d7c3`（含审计收口笔 166a3ee72 ＋ 上游构建闸修复笔
0a58d7c3b），全部 healthz ready=true。** 复核取证（2026-12-04，三机 SSH 实测）：
211 `curl 127.0.0.1:8781/healthz` ⇒ `{"status":"ok",…,"git_sha":"0a58d7c3",
"build_seq":3389}`；154 port 8781 同口径 seq 3214；245 port 8782 同口径
seq 3215。245/154 候选槽 systemd unit 内置
`LLM_GATEWAY_RUNTIME_ROLE=traffic-only` 为 2026-08-31 起既定合同（候选只接
流量不抢后台任务），非异常。

### ★ 部署树纪律（本轮实测新坑）

共享 checkout 当前被并行车道切到 `fix/three-tier-wallet-idempotency` 分支
（HEAD `8c3317949`，不含 origin/main tip 与本轮修复）。而 deploy 引擎的
`DD_BUILD_SHA` 与 `dd_build_web_dist` 都取 **本地 checkout** ⇒ 直接在共享树
跑 deploy = 部署错树（还会带 -dirty 戳）。
**正确形态**：从 origin/main 建干净 worktree（`/tmp/llmgw-deploy-1204`），
在其内跑 `scripts/deploy-211.sh`。第一次误启动在 web 构建早期被主动中止
（远端零状态变化：容器未动、无锁残留——`docker ps` + 远端 /tmp 实证）。

## 五、下一轮入口

- ~~211/154/245 部署读数回填~~（本节已由部署轮回填，见 §四）
- ~~审计遗留 P3：`system_settings.go` 结构体区 gofmt 不净~~（**已被上游收口**：
  `414a75c94` Windows 修复轮顺手重排该文件，tip 实测 gofmt 净——e71811530a
  引入时 238 行 diff、166a3ee72 时 247 行、tip 0 行，三树对照可复算）
- ~~普通用户档打开 /users 列表~~（**复核为事实绿**：tip `admin/users.go:430`
  handleUsers 入口即 `requireUserManager` 闸，:515 实现 403 语义正确；
  该项无需任何后续动作）
- 211 副节点 `-s` Exited(0)：**复核读数**＝挂 b 槽旧版 `2.6.4-6522a120`
  （2026-12-02T01:46Z 优雅退出，约 63h），非本次 `0a58d7c3` 部署面成员；
  是否 `--start-secondary` 仍待 owner 决策
- 组织主管层无独立角色档（owner 口径）；dashboard v2 session-overview 只支持
  tenant 收窄（org/user 已显式披露）；看板内嵌配置编辑面板未做（三入口跳转）
