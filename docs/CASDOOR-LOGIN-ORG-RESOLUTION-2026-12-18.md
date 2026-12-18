# Casdoor 多组织密码登录：问题、证据与方案

**日期**：2026-12-18
**状态**：方案 A 已实现（用户 2026-12-18 指示「按建议继续」⇒ 采用方案 A）；含单测 + 真 Casdoor 集成实测。**生产侧未动**（未部署、未切 `auth_provider`、未轮换凭据）。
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

## 2. 已实测的能力前提（本地隔离 Casdoor 栈）

1. 属 `built-in` 组织的应用凭据 = 全局管理员：本地实测可建/改/删组织、建应用、建用户、
   建/改角色；且 `GET /api/get-application?id=admin/<name>` 返回其它组织应用的
   **明文 `clientId/clientSecret`**（48/40 字符）与 `enablePassword/grantTypes/cert`。
   **非全局管理员视角**下行会被打码：`clientSecret="***"`、`cert="***"`、
   `enablePassword=false`、`grantTypes=[]`（本地实测）⇒ 登录路径必须把打码应用判为不可用。
2. `GET /api/get-organization-applications?owner=admin&organization=<org>` 可列出目标组织应用。
3. `GET /api/get-cert?id=admin/cert-built-in` 取到内置证书公钥；新建组织默认应用
   （`AddApplication` 未指定 `Cert`，DB `cert` 为空）签发的 token **只能用 `cert-built-in`
   验签**（用配置应用自己的证书会报 `crypto/rsa: verification error`）；证书 owner 恒为
   `admin`，`get-cert` 必须传 `admin/<name>` 全限定 id（SDK 裸名会按配置组织限定 ⇒ 查空）。
4. 本地实测：用新组织默认应用凭据做 password grant 成功；`get-user?id=<org>/<username>`
   与 `get-user?id=<user>` 在组织应用 / 全局管理员下均可取到用户（原登录路径用裸
   `claims.Name` 会被配置组织限定，跨组织必查空）。
5. 管理台建租户路径（2026-12-18）已为新建组织自动建默认应用 `<code>-app`
   （`enablePassword=true`、`grantTypes=["password","refresh_token"]`）。
6. 本地 `auth_id_mapping` 与 `users` 中，Casdoor 用户名全局唯一（边界已登记：
   `users.username` 唯一，跨组织同名只记 conflicts）⇒ 按用户名反查组织无歧义；
   目录同步 / 登录物化 / 管理台写路径都会写 `auth_id_mapping(provider='casdoor')`。

## 3. 方案选项

### 方案 A（已采用）：登录时按用户组织解析 OAuth 应用

在 `CasdoorAuthProvider.Authenticate` 做「租户级应用」解析（实现见 §4）：

1. 先按现有路径用配置应用做 password grant（`built-in`/默认组织用户零变化）。
2. 若失败且属「凭据类错误」，经本地 DB 用用户名查 `auth_id_mapping(provider='casdoor')`
   拿 `tenant_id`（= Casdoor 组织名；排除配置组织本身，去重排序限 5 个候选）。
3. 用管理客户端（配置应用，需属 built-in = 全局管理员）`GetApplication("<org>-app")`
   取应用凭据；不可用时列出该组织应用（`get-organization-applications`）挑一个可用的
   （`enablePassword=true`、`grantTypes` 含 `password`、未禁用登录、字段未打码、组织相符）；
   仍没有则写 WARN 日志并返回 `ErrInvalidCredentials`（不静默、不在登录热路径建应用）。
4. 取应用签名证书公钥（`cert` 为空 ⇒ `admin/cert-built-in`，否则 `admin/<cert>`），
   用该组织应用凭据构造 OAuth client 调 password grant；成功后的 JWT 解析（用该应用
   证书验签）/ 用户查询（`owner/name` 限定）/ 映射 / 物化逻辑复用现有路径。
5. 应用凭据按组织短期缓存（正缓存 5 分钟；负缓存 30 秒；`invalid_client` 时清缓存重取一次，
   覆盖 secret 轮换）。

**错误语义**（沿用既有口径）：仅凭据类错误（`invalid_grant`/`invalid_client`/
`unauthorized_client`）触发组织解析；无候选/无可用应用/组织应用口令错 ⇒
`ErrInvalidCredentials`；管理 API / 证书 API / DB / 网络故障 ⇒ 非凭据类错误 + WARN
（服务故障，不计入登录失败计数）。

### 方案 B（否决）：把网关用户集中到单一 Casdoor 组织

所有租户用户建在 `built-in` 或专用「网关」组织下，靠本地组织映射区分业务租户。

**否决理由**：与「Casdoor 组织 = 租户」的体系一口径冲突；Casdoor 侧失去租户边界
（RBAC/角色/审批都按组织隔离），目录同步（orgs→tenants）要重写，风险远大于 A。

### 方案 C（否决）：只走 Casdoor Web SSO（授权码流）

不走 password grant，改为浏览器跳转 Casdoor 登录页。

**否决理由**：Casdoor 登录页同样按应用所属组织定位用户（同一根因），且本地实测
OAuth token endpoint 用 `组织/用户名` 也不行；除非为每个租户配置独立应用/登录入口，
复杂度不低于 A，且改变现有 `/api/auth/token` 契约。

## 4. 实现（2026-12-18）

- 新增 `pkg/authplugin/casdoor/auth_org_resolution.go`：
  - `authenticateWithOrgFallback`：配置应用 password grant → 凭据错时查候选组织 →
    `tryOrgPasswordGrant` 逐候选重试；返回签发 token 的 client（供验签与 `get-user`）。
  - `lookupCasdoorOrgCandidates`：`SELECT DISTINCT tenant_id FROM auth_id_mapping
    WHERE provider='casdoor' AND username=$1 AND tenant_id<>$2 AND tenant_id<>''
    ORDER BY tenant_id LIMIT $3`。
  - `findUsableOrgOAuthApp` / `orgAppUsableForPasswordGrant`：默认应用优先；不可用时
    `get-organization-applications` 回落（确定性取名最小者）；拒绝打码 `"***"` /
    未启用 password / `grantTypes` 无 `password` / 禁用登录 / 组织不符。
  - `orgAppCertificate`：`admin/cert-built-in` 或 `admin/<app.Cert>`；证书查不到时回落
    配置证书并 WARN；API 故障算服务故障。
  - `orgOAuthResolver`：按组织缓存 `*casdoorsdk.Client`（正 5min / 负 30s；`invalid_client`
    清缓存重取一次）。
- 修改 `pkg/authplugin/casdoor/auth_provider.go`：
  - `CasdoorAuthProvider` 增 `orgAuth *orgOAuthResolver` 字段，构造时初始化。
  - `Authenticate` 改用 `authenticateWithOrgFallback` 返回的 `tokenClient` 做
    `ParseJwtToken` 与 `GetUser(casdoorUserRef(claims))`（`owner/name` 限定）。
  - `mapRole` 仍在 405 行锚（`TestAgentsMdLineRefsAreCompositeAnchored` 绿）。
- 测试：
  - 新增 `pkg/authplugin/casdoor/auth_org_resolution_test.go`（假 Casdoor HTTP 服务 +
    pgxmock + 测试 RSA 密钥）：配置组织用户不触发组织解析且 `get-user` 带 `owner/name`；
    跨组织用户经组织应用成功（含 `get-application(admin/<org>-app)`、`get-cert(admin/cert-built-in)`、
    组织应用凭据发 token、组织应用证书验签、`get-user(org/name)`）；默认应用不可用 →
    列组织应用确定性挑选（打码/禁用/缺 password/异组织被跳过）；无可用应用 →
    `ErrInvalidCredentials` + 负缓存；管理 API 5xx / 证书 API 失败 / DB 故障 → 服务故障
    且不写负缓存；组织应用口令错 → `ErrInvalidCredentials`；正缓存复用；
    缓存 client `invalid_client` → 清缓存重取一次；无候选/主路径 5xx 不查组织；
    `casdoorUserRef`、应用可用性表、resolver TTL、证书回落。
  - 新增 `pkg/authplugin/casdoor/auth_org_resolution_e2e_test.go`（`CASDOOR_E2E_TEST=1`
    门控，真 SDK + 真 Casdoor + 真 PG）：建组织（含默认应用）→ 建用户（`tenant_admin` 角色 +
    映射）→ `Authenticate` 跨组织登录成功（经组织应用密码 grant、`cert-built-in` 验签、
    `get-user(org/name)`、物化本地 `users` 行并回写 `metadata.users_id`）→ 错误口令仍归
    `ErrInvalidCredentials`。（运行前提同 `manager_e2e_test.go`：本地 e2e 应用的
    `organization` 临时置 `built-in`，测后恢复；本地 `gateway_e2e` 库运行前需有
    `users.org_id` 列，`migrate.sh` 的裁剪基线未含该列，本地测试时已 `ALTER TABLE` 补列。）

## 5. 验证读数

- `go test ./pkg/authplugin/casdoor/ -run 'TestAuthenticate_|TestCasdoorUserRef|TestOrgAppUsableForPasswordGrant|TestOrgOAuthResolverCacheTTL|TestOrgAppCertificate_' -count=1`
  ⇒ ok（新增 18 个顶层用例 / 含子用例全部 PASS）。
- 本地隔离 Casdoor 真栈 E2E
  `CASDOOR_E2E_TEST=1 go test ./pkg/authplugin/casdoor/ -run TestCasdoorAuthProviderE2E_CrossOrgPasswordLogin -count=1 -v`
  ⇒ PASS（0.46s；日志：`password grant succeeded via organization OAuth application`、
  `provisioned local user ... atomic_tx=true`）；测后清理已核对（本地 users/mapping/tenant
  与 Casdoor org/app/user 均 0 残留）。
- 门禁与全量测试读数见本轮提交说明。

## 6. 边界与剩余事项（如实登记）

1. **候选组织依赖本地镜像**：跨组织用户需已有 `auth_id_mapping(provider='casdoor')` 行；
   目录同步每 60s 一轮（启动即跑）。从未镜像过的新用户在新一轮同步前密码登录会失败
   （`ErrInvalidCredentials`）。
2. **存量组织应用补齐未做**：老组织若没有启用 `password` grant 的可用应用，登录会 WARN +
   凭据错；需一次性迁移工具/脚本为存量组织补齐 `<org>-app`（属 Casdoor 写，需单独授权窗口）。
3. **`ValidateToken` / `RefreshToken` 仍只用配置应用与配置证书**：组织应用签发的 token
   在这两个方法上验签/刷新不成立；当前网关登录流程不使用它们（登录后 admin 层会把
   provider token 换发成本地 JWT），登记为已知边界，后续需要时再扩展。
4. **生产侧未动**：未部署 211、未切 `auth_provider=casdoor`、未轮换 `llm-gateway-bff`
   client secret；211 现网仍是 `auth_provider=native`，本轮改动只进 main。
5. 本地 `gateway_e2e` 测试库的 `users.org_id` 缺列属 `localtest/casdoor-e2e/migrate.sh`
   裁剪基线的既有缺口（非本轮代码引入），本轮未改该脚本。

## 7. 参考

- 实现：`pkg/authplugin/casdoor/auth_org_resolution.go`
- 单测：`pkg/authplugin/casdoor/auth_org_resolution_test.go`
- 真栈集成：`pkg/authplugin/casdoor/auth_org_resolution_e2e_test.go`、`pkg/authplugin/casdoor/manager_e2e_test.go`
- 写路径与边界：`docs/CASDOOR-UNIFICATION-DECISION-2026-12-17.md` §7
- 本文件不含行号引用，无需登记 docs 快照台账。
