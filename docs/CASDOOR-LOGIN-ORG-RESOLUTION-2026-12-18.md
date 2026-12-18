# Casdoor 多组织密码登录：问题、证据与方案（待 owner 决策）

**日期**：2026-12-18
**状态**：待拍板（未改代码）；阻塞 `auth_provider=casdoor` 真机验收
**关联**：`docs/CASDOOR-UNIFICATION-DECISION-2026-12-17.md` §7 已知边界「Casdoor 密码模式按应用所属组织找用户」

---

## 1. 问题

体系一里 Casdoor 组织 = 租户：目录同步把每个 Casdoor 组织镜像为本地 `tenants.code`，
用户 `owner` = 组织名（本地 `users.tenant_id` = 该组织名）。

但 Casdoor 的 **OAuth password grant 按「应用所属组织」查找用户**：

- 211 现网应用 `llm-gateway-bff` 属 `built-in` 组织（`get-application` 实测）。
- 本地隔离栈（`localtest/casdoor-e2e`，Casdoor 实例真实调用）实测：
  - 应用 `llm-gateway-e2e` 属 `built-in` 时，组织 `e2e-wp-*` 的用户做 password grant：
    `username=probe-login-user` ⇒ `400 invalid_grant: the user does not exist`；
    `username=probe-login/probe-login-user`（`组织/用户名` 前缀）⇒ 同样 `the user does not exist`。
  - 把该组织自己的默认应用（`<org>-app`，`enablePassword=true`、`grantTypes` 含 `password`）
    取回其 `clientId/clientSecret` 作 OAuth client 后，同一用户 password grant 成功。
- 代码侧：`pkg/authplugin/casdoor/auth_provider.go#Authenticate` 调
  `GetOAuthTokenByPassword(req.Username, req.Password)`，SDK 使用配置里的单一应用
  （`CASDOOR_APPLICATION`） ⇒ 只认该应用所属组织的用户。
- 211 现网当前 `auth_provider=native`（管理台/网关登录仍走本地 users 口令哈希），
  所以**此问题不影响现网**；一旦切 `auth_provider=casdoor`，非 `built-in` 组织用户
  用密码登录会全部失败。

## 2. 已实测的能力前提

1. 属 `built-in` 组织的应用凭据 = 全局管理员：本地实测可建/改/删组织、建应用、建用户、
   建/改角色；且 `GET /api/get-application?id=admin/<org>-app` 返回新组织默认应用的
   **明文 `clientSecret`**（48 字符）。
2. 本地实测：用新组织默认应用凭据做 password grant 成功（`TestCasdoorManagerE2E_WritePathAgainstRealCasdoor`）。
3. 管理台建租户路径（2026-12-18）已为新建组织自动建默认应用 `<code>-app`
   （`enablePassword=true`、`grantTypes=["password","refresh_token"]`）。
4. 本地 `auth_id_mapping` 与 `users` 中，Casdoor 用户名全局唯一（边界已登记：
   `users.username` 唯一，跨组织同名只记 conflicts）⇒ 按用户名反查组织无歧义。

## 3. 方案选项

### 方案 A（推荐）：登录时按用户组织解析 OAuth 应用

在 `CasdoorAuthProvider.Authenticate` 做「租户级应用」解析：

1. 先按现有路径用配置应用做 password grant（`built-in`/默认组织用户零变化）。
2. 若失败且属「用户不存在」类（非口令错误），经本地 DB 用用户名查
   `auth_id_mapping(provider='casdoor')` 或 `users` 拿 `tenant_id`（= Casdoor 组织名）。
3. 用管理客户端（配置应用，属 built-in = 全局管理员）`GetApplication("<org>-app")`
   取应用凭据；若不存在则列出该组织应用（`get-organization-applications`）挑可用者；
   仍没有则写 WARN 日志并返回 `ErrInvalidCredentials`（不静默）。
4. 用该组织应用凭据构造 OAuth client 调 password grant；成功后的 JWT 解析/用户查询/
   映射/物化逻辑复用现有路径（`GetUser(owner/name)` 已有）。
5. 应用凭据按组织短 TTL 缓存（避免每次登录多次管理 API；secret 轮换后自然过期）。

**优点**：不改组织/用户权威模型（Casdoor 组织仍是租户），与写路径已建的 `<org>-app` 对齐，
本地已证可行。
**待定**：存量 103 个组织可能没有 `<org>-app` → 需要一次性补建脚本或「懒建」（登录路径写
Casdoor 有副作用，建议一次性脚本/迁移工具完成，不在登录热路径建应用）。

### 方案 B：把网关用户集中到单一 Casdoor 组织

把所有租户用户都建在 `built-in` 或专用「网关」组织下，靠本地组织映射区分业务租户。

**否决理由**：与「Casdoor 组织 = 租户」的体系一口径冲突；Casdoor 侧失去租户边界
（RBAC/角色/审批都按组织隔离），目录同步现有实现（orgs→tenants）要重写，风险远大于 A。

### 方案 C：只走 Casdoor Web SSO（授权码流）

不走 password grant，改为浏览器跳转 Casdoor 登录页。

**否决理由**：Casdoor 登录页同样按应用所属组织定位用户（同一根因），且本地实测
OAuth token endpoint 用 `组织/用户名` 也不行；除非为每个租户配置独立应用/登录入口，
复杂度不低于 A，且改变现有 `/api/auth/token` 契约。

## 4. 推荐与待 owner 决策

- **推荐方案 A**，并配套「存量组织应用补齐」一次性脚本（复用 `cmd/casdoor-migrate` 或独立子命令）：
  为每个 Casdoor 组织检查是否存在启用 password grant 的应用，没有则建 `<org>-app`。
- 需 owner 拍板：
  1. 是否采用方案 A 并修改 `auth_provider.go` 登录路径；
  2. 存量组织是否允许由迁移工具批量建 `<org>-app`（属 Casdoor 写，需单独授权窗口）；
  3. 之后再做 211 切 `auth_provider=casdoor` 的真机端到端验收。

## 5. 参考

- 关键实测：`pkg/authplugin/casdoor/manager_e2e_test.go`（`CASDOOR_E2E_TEST=1` 门控）
- 写路径与边界：`docs/CASDOOR-UNIFICATION-DECISION-2026-12-17.md` §7
- 本文件不含行号引用，无需登记 docs 快照台账。
