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
| **管理台写路径仍写本地表** | 建/改/删用户与租户（`admin/users.go` / `admin/tenants.go`）在 L437 本轮**未**改接到 `authplugin.UserManager` / `TenantManager`。**2026-12-18 已补齐双写**：见 §7。 |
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

1. ~~管理台写路径接 provider 族~~ —— 2026-12-18 已落地，见 §7。
2. Casdoor 模式真机端到端验收（切 provider → 同步 → 列表/过滤/统计富化）。
3. `cmd/casdoor-migrate`（本地 → Casdoor 一次性迁移，并行车道在途）：改走 Basic 头（L436 轮已登记其 query 传凭据缺陷）。
4. 凭据轮换：见 `docs/CASDOOR-CLIENT-SECRET-ROTATION-2026-12-17.md`（待 owner 拍板）。


---

## 7. 2026-12-18 落地：管理台写路径接 provider 族（双写）

> §4.4 首行与 §6 第 1 项至此完成。口径说明的代码内真源：`admin/provider_write.go` 文件头注释。

**启用条件**：仅当 registry 选中的 manager 名为 `casdoor`。registry 为 nil 或选中的是 native 时，管理台写路径与之前逐字一致（零外呼、零行为变化）。

**用户写路径**（`admin/users.go` + `pkg/authplugin/casdoor/user_manager.go`）：

- **建用户**：本地 INSERT 先落库（拿 `users.id`）→ Casdoor `add-user`（owner = `req.TenantID`，不再硬编码配置组织；角色写成组织内 RBAC 角色 `admin` / `tenant_admin` 成员，不再用 `type=admin-user`）→ `LinkLocalUser` 把 `auth_id_mapping.metadata.users_id` 指向该 `users.id`。Casdoor 建号失败 ⇒ 删刚落的本地行并回 502（冲突映射 409）；链失败（3 次重试后）⇒ 同样回滚 + 502。映射未指向任何行时，下一轮目录同步按 Casdoor 重新物化（自愈）。
- **改用户**：先写 Casdoor（`get-user` 取当前对象；`password` 掩码 `"***"` 清空后仅在显式传新口令时写回；角色变化经 RBAC 角色成员增删）→ 再写本地镜像。Casdoor 失败 ⇒ 502 且不写本地；`ErrNotFound`（无映射 = native/本地遗留用户）⇒ 跳过外部仅写本地。
- **删用户**：先摘受管角色成员 → Casdoor `delete-user` → 删 `auth_id_mapping` 行 → 删本地行；Casdoor 已无该用户时幂等清理映射。Casdoor 失败 ⇒ 502 且不删本地。
- **重置口令**：先 Casdoor `/api/set-password`（管理员调用，`oldPassword` 为空；本地实测旧口令立即失效、新口令可登录）→ 再改本地口令哈希。Casdoor 失败 ⇒ 502 且本地不改；`ErrNotFound` ⇒ 仅本地。
- **ID 空间**：`UserManager` 的 `userID` 参数统一按本地 `users.id` 解释（经 `metadata.users_id` 反查映射）；映射在而 Casdoor 侧用户缺失归类为普通 error（不是 `ErrNotFound`，管理台 fail-closed）。

**租户写路径**（`admin/tenants.go` + `pkg/authplugin/casdoor/tenant_manager.go`）：

- **建租户**：本地 `tenants.code` 预检（已存在 ⇒ 409，不得到 Casdoor 建孤儿组织）→ Casdoor `add-organization` + 默认应用 `<code>-app`（Casdoor 要求组织至少有一个应用才能 AddUser；应用失败补偿删组织）→ 本地事务（租户 + 默认组织 + 默认管理员）→ Casdoor 建默认管理员（`tenant_admin` 角色成员）→ 链。任何一步失败：删 Casdoor 组织 + 回滚本地半成品租户行（`users` → `org_credit_wallets` → `organizations` → `tenants`；独立超时上下文，不复用可能已过期的 handler ctx）。
- **改名**：`tenants.name` 同步 Casdoor `org.DisplayName`（先写 Casdoor，失败 502 且本地不写；Casdoor 组织不存在 = `ErrNotFound` ⇒ 仅本地写）。`status` / `description` / `contact_email` 仍是本地治理状态（Casdoor 组织没有 status 字段）。

**已知边界（如实登记，本轮不改）**：

| 项 | 说明 |
|---|---|
| Casdoor 多角色数组 ↔ 网关单角色 | 写路径把主角色写成单一受管 RBAC 角色（`admin` / `tenant_admin`）；同一组织内一个用户多重角色在 `users.role` 单列模型下不可表达，下一轮目录同步按既有 `mapCasdoorRoleNames` 顺序收敛为单角色。 |
| Casdoor 删组织遗留孤儿 | 本地实测 `delete-organization` 只删组织行，该组织下 application/user/role 可能留孤儿；补偿删除按 best-effort 记录日志。 |
| 历史本地租户在 Casdoor 无同名组织 | 给这类租户建用户时 Casdoor `add-user` 会报组织不存在 ⇒ 502（不写本地）；需先为它建 Casdoor 组织。 |
| `auth_provider=native` + `user_manager/tenant_manager=casdoor` | 211 现网即该组合：部署本版后管理台写会启用双写（认证仍走 native）；数据库里无 Casdoor 映射的本地用户按 `ErrNotFound` 只写本地。 |
| **Casdoor 密码模式按「应用所属组织」找用户** | 2026-12-18 本地实测：应用 `llm-gateway-e2e` 属 `built-in` 时，给新建组织 `e2e-wp-*` 的用户做 password grant，纯 `username` 与 `org/username` 均报 `invalid_grant: the user does not exist`；改用该组织默认应用 `<org>-app` 作 OAuth client 才成功。**211 现网 `llm-gateway-bff` 属 `built-in`** ⇒ 非 built-in 组织用户无法用配置应用直接密码登录。**2026-12-18 方案 A 已实现**：登录路径按本地目录镜像解析用户所属组织并改用该组织 OAuth 应用（含证书公钥）重试，`get-user` 改 `owner/name` 限定；详见 `docs/CASDOOR-LOGIN-ORG-RESOLUTION-2026-12-18.md`（含真 Casdoor 集成实测与边界）。当前 211 登录仍是 `auth_provider=native`，不影响现网；切换前仍需存量组织应用补齐与真机验收。 |
| 真机端到端未验 | 本轮未在 211 切 provider 跑真机；验证为本地隔离 Casdoor 栈：curl 写语义实测 + 真 SDK 集成测试 `TestCasdoorManagerE2E_WritePathAgainstRealCasdoor`（`manager_e2e_test.go`，`CASDOOR_E2E_TEST=1` 门控；建组织/默认应用/改名 → 建用户/RBAC 角色/链映射 → 改字段与角色 → 重置口令并验证旧口令失效新口令可登录 → 删用户与映射）全绿；另有单测 `manager_write_test.go` 16 项、`admin/provider_write_test.go` 17 项，以及编译/vet/门禁。 |

**集成实测修出的缺陷（2026-12-18）**：`resolveLocalUserMapping` 原用 `metadata->>'users_id' = $1::text` 且传入 Go `int` ⇒ 真 pgx 文本协议报 `unable to encode ... into text format for text (OID 25)`（pgxmock 不校验参数编码，单测全绿也发现不了）。已改为按 string 传参（SQL 不再写 `::text`），并在 `manager_e2e_test.go` 用真 Casdoor + 真 pgx 钉住（建号/读回/改/重置/删除全链路）。
