# Casdoor 统一：体系选择与两套实现合并（决策 ＋ 落地）

**日期**: 2026-12-17
**状态**: 已决策并落地于 main（本轮）
**承接**: L436 轮登记的两项架构债 —— 「两套 Casdoor 客户端并存」与「Casdoor 模式下本地目录不全 ⇒ 管理台/统计缺人」

---

## 1. 问题：两种体系

| | 体系一：全面依托 Casdoor | 体系二：全面自建（native） |
|---|---|---|
| 认证（登录、token、MFA） | Casdoor 是权威源（`pkg/authplugin/casdoor` AuthProvider） | 本地 JWT + 本地口令 |
| 权限（角色） | Casdoor RBAC `Roles` 数组映射到网关闭集 `{super_admin, tenant_admin, user}` | 本地 `users.role` / `users.roles` |
| 用户/租户目录 | Casdoor 组织=租户、Casdoor 用户=用户 | 本地 `tenants` / `users` |
| 统计分析（用量、钱包、计费、审计） | **仍在本地 PG**（`usage_facts` JOIN `api_keys` / `users`） | 本地 PG |

**本轮需要回答的问题**：两套 Casdoor 实现（`pkg/casdoor` 薄客户端 + `admin/casdoor_integration.go` 请求期直连双路由 ↔ `pkg/authplugin/casdoor` provider 族）往哪边并，且体系一的前提下「Casdoor 数据同步到本地用于统计分析」要如何做到**及时、不丢**。

---

## 2. 决策

**选体系一：Casdoor 是认证与权限的权威源；本地保留「只读镜像 + 业务数据」。**

理由（按证据权重）：

1. 组织的身份底座已经统一在 Casdoor（`auth.itestu.cn`），跨应用 SSO；仓内 `pkg/authplugin/casdoor` 已是一整族 provider（认证 / 用户管理 / 租户管理 / 审批 / ID 映射 / 组织映射 / 审批 / MFA / 会话 / 限流），继续在本地自建等于把这一族作废。
2. 统计分析天然在本地：`usage_facts` 经 `api_keys` JOIN `users`（`username` + `tenant_id`）是**内连接** ⇒ 没有本地 `users` 行就统计不到；`tenant_credit_wallets` / `user_credit_wallets` / `request_logs` 也全部以本地行/租户码为键。⇒ 体系一**必须**配套本地目录镜像。
3. 体系二（全面自建）会让正在推进的 Casdoor 集成工作（分支 4 笔提交 + 迁移工具）整体作废，且失去跨应用统一身份。

**选择带来的硬约束（本轮落地的核心）**：

> 体系一下，本地必须**及时、不丢**地持有 Casdoor 的目录镜像（组织→租户、用户→用户），否则管理台列表与统计分析都会缺人。

---

## 3. 合并：两套 Casdoor 实现收口到 provider 族

**唯一的 Casdoor 集成面 = `pkg/authplugin/casdoor` provider 族**（登录走 SDK 的 OAuth/口令流；目录同步在本包内）。

| 原实现 | 处置 | 原因 |
|---|---|---|
| `pkg/casdoor/`（薄 HTTP 客户端 + mapper + 单测） | **删除** | 与 provider 族是两套 HTTP 栈、两套角色口径（`IsAdmin` vs RBAC `Roles`）；它唯一的消费者是下面那条请求期双路由 |
| `admin/casdoor_integration.go`（请求期直连 Casdoor 的列表双路由：`listTenantsFromCasdoor` / `listUsersFromCasdoor` / `listAllUsersFromCasdoor` / `augment*Stats`） | **删除** | 在本地镜像下变成冗余且有害：请求期逐组织拉用户（N+1）、Casdoor 用户本地无行 ⇒ 统计空白、`?status=` 取值域被收窄为 `active` 单值、角色显示与登录不一致 |
| `admin/tenants.go` / `admin/users.go` 的 `isCasdoorMode()` 分支 | **删除** | 管理台统一读本地表（镜像行与原生行同表）⇒ 两种 provider **同一条查询路径**：过滤、分页、钱包 JOIN、角色口径全部一致 |
| 角色映射 | **收口为 `mapCasdoorRoleNames`** | 登录路径 `auth_provider.go#mapRole` 与目录同步共用同一判据（`admin`/`super_admin` ⇒ `super_admin`；`tenant_admin`/`org_admin` ⇒ `tenant_admin`；其余 `user`），杜绝「列表一种、登录另一种」的漂移 |

---

## 4. 同步：Casdoor 目录 → 本地镜像（及时 ＋ 不丢）

新增 `pkg/authplugin/casdoor/directory_sync.go`（同步器 + 只读 HTTP 拉取）与 `cmd/gateway/casdoor_directory_sync.go`（后台 worker）。

### 4.1 写什么、不写什么

| 目标表 | 写 | 明确不写 |
|---|---|---|
| `tenants` | `name`（displayName，空则回落 name）、`description`（Casdoor `tags[0]`，空则保留本地值）、首插时 `created_at` | **`status`**（Casdoor Organization 无 status 字段；本地 `status` 是治理态 `active/trial/suspended/expired/disabled`，被同步刷回 `active` 会解除本地冻结） |
| `users` | 既有行：`display_name` / `email` / `enabled`（`isForbidden` 取反）/ `role` / `roles`（= `[role]`，满足「主角色恒在数组内」）；新建行：同上 + 随机 bcrypt 占位口令 + 租户码=组织名 + `created_at` 取 Casdoor `createdTime` | **`org_id`**（组织映射是另一条链，同步不碰）、钱包、用量、审计、`created_at`（既有行） |
| `auth_id_mapping` | `provider='casdoor'` 行与 `metadata.users_id` 链接（与登录物化同一套 helper：`MapOrCreate` / `lookupProvisionedUserID` / `writeProvisionedUserID`） | — |
| 删除 | **只软停用**（`enabled=false`），永不物理删除 | — |

### 4.2 「不丢」的三道判据

1. **拉取完整可证**：组织全量拉取；用户按 `p` / `pageSize` 分页，优先用信封 `data2`（Casdoor 返回的总数）核对 `已收条数 == total`；无 `data2` 时以「末页短页」判定；若服务端不按页切分（某页零新增 / 重复页）⇒ 判 `complete=false`。
2. **只有整轮完整才做缺席停用**：组织列表拿不到 ⇒ 整轮作废（零写入、返回错误）；单组织/单条失败或多页不完整 ⇒ `Complete=false` ⇒ **跳过「缺席即停用」**（不在残缺数据上做破坏性结论）。缺席判定只认 `auth_id_mapping(provider='casdoor')` 且有 `metadata.users_id` 的本地行 ⇒ 本地原生用户绝不被误伤。
3. **全量幂等、无游标**：每轮都是全量拉取 + upsert（`ON CONFLICT` / 差异才写），没有可丢的游标；上一轮失败 ⇒ 下一拍重来即自愈。

### 4.3 「及时」的调度

- worker 在 `initializePluginRegistry` 成功后启动：**启动即跑一轮**，之后每 **60s** 重跑（`CASDOOR_DIRECTORY_SYNC_INTERVAL` 可调，Go duration 字面量，下限 10s；非法值回落默认并留告警日志）。
- 每个周期**重读 `registry.Config()`**：plugin-config PUT 热切换 provider 或更换 Casdoor 凭据后，下一拍自动跟上，无需重启。
- 未处于 Casdoor 模式（`AuthProvider` / `UserManager` / `TenantManager` 三个都非 `casdoor`）或连接参数不全 ⇒ 静默跳过（native 部署零副作用）。
- 单轮超时 2 分钟（超时按失败处理，下一拍重来）；登录路径的即时物化（`ensureLocalUser`）保留不变 ⇒ 「刚登录的用户立刻有行」不依赖同步节拍。
- 凭据：只读 HTTP 拉取走 **HTTP Basic**（`SetBasicAuth`）—— secret 不进 URL，不进 nginx/代理访问日志。

### 4.4 已知边界（如实登记）

| 项 | 说明 |
|---|---|
| **管理台写路径仍写本地表** | 建/改/删用户与租户（`admin/users.go` / `admin/tenants.go`）本轮**未**改接到 `authplugin.UserManager` / `TenantManager` ⇒ 在全面 Casdoor 模式下，管理台新建的用户不会出现在 Casdoor 侧（因而无法用 Casdoor 登录）。这是体系一落地的**下一段**（接 provider 族写接口 + 账号/角色同步）。 |
| **Casdoor 组织删除不自动停用本地租户** | 本地 `tenants` 无「来源」列且 `status` 是本地治理态；自动停用有误伤本地租户的风险 ⇒ 本轮只记录不处理（日志可见 `orgs` 计数变化）。 |
| **`users.username` 全局唯一** | Casdoor 用户名按组织唯一；跨组织同名时第二个用户无法物化 ⇒ 记 `conflicts` 计数并留日志，不静默改名（统计口径要求 username 与 Casdoor 一致）。 |
| **多副本并发同步** | 各副本各自跑 worker，写入幂等；并发建同一 `auth_id_mapping` 行时可能一方报唯一键错 ⇒ 记 `failures`、下一拍自愈。 |
| **真机端到端未验** | 未在 211 切到 Casdoor provider 跑过真机；本轮验证为单测 + 编译 + 门禁。 |

---

## 5. 本轮判据（单测，`pkg/authplugin/casdoor/directory_sync_test.go`）

1. `TestMapCasdoorRoleNames_ClosedSet`：角色映射闭集与顺序（`admin`⇒`super_admin`；`tenant_admin`/`org_admin`⇒`tenant_admin`；未知⇒`user`）。
2. `TestAuthProviderMapRole_UsesSharedMapping`：登录路径仍走同一判据。
3. `TestDirectorySync_CreatesMirrorUser`：未物化用户 ⇒ 建 `users` 行（角色来自 RBAC）+ 切 `auth_id_mapping` 链。
4. `TestDirectorySync_UpdatesMaterializedUser`：已物化用户 ⇒ 只更 Casdoor 拥有列（角色随 RBAC 变）。
5. `TestDirectorySync_ForbiddenUserDisabled`：`isForbidden` ⇒ `enabled=false`。
6. `TestDirectorySync_FetchFailureSkipsAbsencePass` / `TestDirectorySync_IncompleteUserListSkipsAbsencePass`：拉取失败 / 不可证完整 ⇒ 跳过缺席停用。
7. `TestDirectorySync_OrgFetchErrorAborts`：组织列表拿不到 ⇒ 整轮作废、零写入。
8. `TestDirectorySync_UsernameConflictRecorded`：撞全局唯一键 ⇒ 记 `conflicts`。
9. `TestDirectoryHTTPSource_*`：Basic 头且 secret 不进 URL；`data2` 分页核对；短页判完；重复页判不完整；非 ok 信封报错。

---

## 6. 后续（不在本轮）

1. 管理台写路径接 provider 族（`authplugin.UserManager` / `authplugin.TenantManager`），让「建/改/删」与 Casdoor 权威一致。
2. Casdoor 模式真机端到端验收（切 provider → 同步 → 列表/过滤/统计富化）。
3. `cmd/casdoor-migrate`（本地 → Casdoor 一次性迁移，并行车道在途）：改走 Basic 头（L436 轮已登记其 query 传凭据缺陷）。
4. 凭据轮换：见 `docs/CASDOOR-CLIENT-SECRET-ROTATION-2026-12-17.md`（待 owner 拍板）。
