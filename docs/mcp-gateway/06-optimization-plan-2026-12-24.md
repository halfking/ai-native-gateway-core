# MCP 网关优化方案（新版 · 待拍板）

> 日期：2026-12-24
> 代码位置：`mcp/`（后端）、`web/src/views/McpGatewayView.vue`（管理页）、`web/src/config/appNav.ts`（菜单真源）
> 关联：[01-design.md](./01-design.md) · [02-capability-matrix.md](./02-capability-matrix.md) · [04-operations.md](./04-operations.md)
> ★ **本文只出方案，不改代码**；所有条目待 owner 拍板后才进实现。
> ★ 基线口径：主线 `87d4c1845e`（origin/main 同步）；245 在役 `2.6.21-4e1d0975-20261223-3545`。

---

## 0. 摘要（给拍板的人看这一段）

网关的 MCP 能力今天**已经能跑通「一个外部 MCP → 内部智能体」的单条链路**，但它是「一组管理接口 + 一个三页签页面」，不是「一个 MCP 能力中心」。本方案要把它升级成后者，核心是四件事：

1. **MCP 单列一个主菜单组**（不再塞在「运营管理」组末尾），组下按「供给侧 / 需求侧 / 治理侧」重新编排全部 MCP 入口。
2. **常见服务默认接入数据**：内置一份可维护的「常用 MCP 服务清单」（端点、鉴权方式、管理台链接、API Key 申请链接），系统首次启动时可一键落地为标准接入条目。
3. **服务方管理台 / API Key 申请快捷链接**：每个已接入服务在页面上直接给出「去服务方控制台」「去申请 API Key」的跳转，不需要记住厂商网址。
4. **把「统一供给内部智能体」这条主线做实**：外部 MCP → 聚合目录 → 授权给内部智能体 → 单一端点 `/mcp` 供所有内部智能体复用。

同时必须诚实登记三个**已经存在、且会卡住主线**的缺口（详见 §3）：业务 key 直连 `/mcp` 当前恒 401、智能体未进入授权裁决、共享 key 无工具级收口。这三项不解决，「统一供给」只是页面上的说法。

**建议分期**：P0 菜单重构（低风险、立即可见）→ P1 默认接入数据 + 快捷链接（本方案核心）→ P2 下游授权打通（依赖 M-01 裁决）→ P3 协议与稳定性加固。

---

## 1. 现状基线（事实核对，均可复核）

### 1.1 已具备的能力（不要重复造）

| 能力 | 落点 | 说明 |
|---|---|---|
| 数据面统一端点 | `POST /mcp` | 无状态 JSON-RPC over HTTP，网关聚合多个上游 |
| 控制面 | `/mcp/control/*` | 适配器 / 工具 / 智能体 / 技能 / 凭证 / 审批 / 审计 / 分析 |
| 管理后台入口 | `/admin/mcp` | 单入口，三页签（接入 / 上游 / 管理 / 审计分析，实为四页签） |
| 会话代理 | `admin/mcp_proxy.go` | 浏览器 super_admin 会话 → 服务端注入管理令牌；浏览器永不持有令牌 |
| 三层受管资源 | `mcp/managed.go` `mcp/managed_control.go` | 供应商 providers / 连接 connections / 凭据 credentials，租户内引用完整性 + 文件加密静态令牌 |
| 上游只读视图 | `mcp/upstreams.go` | 从既有 Adapter 派生供应商/连接/凭据视图，按可见性与 key 允许表过滤 |
| 联邦同步 | `mcp/registrysync.go` | 拉取 memora registry → 映射 Adapter，失败退避重试 |
| 本地工具 | `mcp/local_tools.go` | 网关自有记忆能力以 MCP 工具形式暴露 |
| 熔断 / 限流 / 脱敏 / 审计 | `mcp/circuit.go` `mcp/ratelimit.go` `mcp/redact.go` `mcp/audit.go` | 按适配器熔断、令牌桶限流、出参 PII/凭据掩码、环形缓冲+JSONL |

### 1.2 当前菜单与页面形态

- 菜单：`appNav.ts` 的 `operations`（运营管理）组**末尾**一条 `/admin/mcp`，标记 `super: true` / `hideForTenant: true` / `management: true`。
- 页面：`McpGatewayView.vue`（约 1760 行），页签为 `access` / `upstream` / `manage` / `analytics`。
- 目标 IA 树 `appNav.next.ts`：`/admin/mcp` 落在 `system` 组。
- 导航计数真源 `navCounts.lock.json`：items 74 / paths 74 / groups 8 / folded 60 / groupItems 71。

### 1.3 缺口（★ 阻塞「统一供给」主线 ★）

| 编号 | 缺口 | 事实落点 | 影响 |
|---|---|---|---|
| **G-1** | **业务 key 直连 `/mcp` 恒 401** | `cmd/gateway/mcp_shared_auth.go` 的 `mcpScopesFromCapabilities` 只认 `mcp.*` 七个 scope；而 `api_keys.capabilities` 的写入路径一律先过 `capability.NewRegistry().ValidateSet`（`admin/keys.go`），只能写 `internal/capability` 的六个会话能力 ID ⇒ 两套词表**设计上不相交** ⇒ `Scopes` 恒空 ⇒ `mcp/auth.go` 的 `identityFromSharedCredential` 走空 scope 拒绝 | **内部智能体按既定方案「复用网关业务 API key 直连 `/mcp`」今天走不通**；同时本地 MCP key 管理被 409 禁用（`mcp/control.go` 的 `localKeyManagementAllowed`）⇒ 没有第二条拿凭证的路 |
| **G-2** | **智能体未进入授权裁决** | `mcp/server.go` 的 `keyOf` 只投影 key 字段；`Agent.AllowedTools` 只在存储面存在，数据面不读 | 「按智能体授权工具」无法落地；租户内智能体之间的工具边界不可表达 |
| **G-3** | **共享 key 无工具级收口、无配额** | 共享投影只做「身份 + scope」，工具允许表恒空 ⇒ allow-all（比本地 MCP key 更松）；RPM/并发/预算在 MCP 面全失效 | 与「统一供给内部智能体」的企业管控诉求直接冲突 |
| **G-4** | **多上游聚合薄** | `tools/list` 逐适配器**串行**拉取上游、失败静默丢工具、无并发与去重（`mcp/server.go`）；工具名含 `__` 时不加命名空间 ⇒ 跨上游撞名风险；`MaxConcurrent` 字段已建模但未执行；上游只做无状态 POST，无 `initialize`/会话/SSE 流式协商 | 上游数量一多，目录延迟线性增长且工具静默缺失；协议不完整 |
| **G-5** | **安全审计两处漏** | 本地工具返回值不过 Redactor（`mcp/local_tools.go`）；未登记上游工具的回退分支合成「最宽松」Tool 投影 ⇒ 绕过工具级可见性/审批/参数校验三闸；自动登记工具写死 public+read ⇒ 审批闸永不触发、敏感度分析失真 | 审计与分析结论不可信；「统一供给」下的越权面 |

> ★ 上述缺口与仓内既有审计登记一致（`docs/12小时内修订审计-20261223-0701.md` 的 M-01/M-02/M-03/M-04/M-05/M-06），本方案不重复论证，只补「它们如何被本方案收敛」。

---

## 2. 目标架构

```
                        ┌─────────────────────────────────────┐
   内部智能体 ────────▶ │  /mcp  统一数据面（无状态）           │
   （业务 key 直连）     │  身份 → 可见性 → key×工具 → 适配器   │
                        │  → 审批 → 参数 → 限流 → 熔断 → 脱敏 │
                        └───────────────┬─────────────────────┘
                                        │  聚合
        ┌───────────────────────────────┼───────────────────────────────┐
        ▼                               ▼                               ▼
   外部 MCP 服务 A                外部 MCP 服务 B                外部 MCP 服务 C
   （GitHub / Notion / …）        （内部自建 CRM 等）            （memora 等）
```

**三条边界不变**（本方案不改）：

- MCP 协议翻译与治理归 `mcp/` 包；模型调用与计量归 relay/dispatch 链路。
- 工具定义的权威仍是 `registry` 包的 `tool_registry` 表；MCP 侧只做**引用**与**网关侧策略**。
- 浏览器永不持有 `MCP_GATEWAY_ADMIN_TOKEN`；管理面一律经 super_admin 会话 + 服务端注入。

---

## 3. 方案主体

### 3.1 P0：MCP 单列主菜单组，重组全部 MCP 入口

**菜单形态**（新增顶级组 `mcp`，替代散落在 operations/system 里的 MCP 入口）：

| 菜单项 | 路径 | 定位 | 可见性 |
|---|---|---|---|
| MCP 总览 | `/mcp` | 供给侧/需求侧/治理侧三段仪表盘 + 端点与客户端配置 | super_admin |
| 上游接入 | `/mcp/upstreams` | 供应商 / 连接 / 凭据（受管三层）+ **常用服务一键接入** | super_admin |
| 工具目录 | `/mcp/tools` | 聚合工具目录、命名空间、分组、敏感度与审批策略 | super_admin |
| 智能体接入 | `/mcp/agents` | 内部智能体、其可见工具集、绑定凭证 | super_admin |
| 治理与审计 | `/mcp/governance` | 凭证签发/轮换/吊销、审批队列、审计事件与多维分析 | super_admin |
| MCP 运营看板 | `/mcp/dashboard` | 复用既有 `/mcp/admin` 自包含看板（可另开路由保留原入口） | super_admin |

**为什么这样切**

- 现状 `/admin/mcp` 是**单页四页签**：功能都在，但「供给侧（上游）」与「需求侧（智能体）」混在同一页面，无法回答「我们对外接了哪些 MCP、给哪些智能体用了、用了多少」。
- 新形态按**三段主线**切：上游接入 → 工具目录 → 智能体接入 → 治理审计。这是「接外部 MCP 统一供给内部智能体」的真实操作顺序。

**落地要点**

1. `appNav.ts` 新增组 `id: 'mcp'`，`labelKey: 'nav.group.mcp'`；把 `/admin/mcp` 从 `operations` 组**移除**（不保留双入口，避免旧路径继续被宣传）。
2. `appNav.next.ts`（目标 IA）同步：新增 `mcp` 组，不再把 `/admin/mcp` 放进 `system` 组。
3. `router.ts` 新增 6 条路由；`/admin/mcp` **保留路由但取消菜单入口**（老书签直达可用），避免破已有链接。
4. `navCounts.lock.json` 按实际增删重算（items / paths / groups / folded / groupItems 五个数一起改），并追加 `_history` 说明。
5. `web/public/menu-config.json` 用仓内生成器重新导出（**不手改**）。
6. 八语种 locale 补 `nav.group.mcp` 与 6 个新 `nav.item.*`；新增页面各自的 i18n 模块。
7. `scripts/audit/asset/admin-routes.txt` 与 `post-surface-ledger.tsv` 用仓内脚本刷新。
8. 三份 simple-mode HTML 设计稿的计数与台账行同步（`navCounts.lock.json` 的 `docs` 段列的就是这三份）。

**风险与规避**

- ★ 菜单真源是 `appNav.ts`，`appNav.next.ts` 是**目标 IA 预览树**，两者必须一致，否则 `appNav.next.test.ts` 会红。
- ★ 导航计数锁文件是**硬编码期望值**，改菜单必须同时改锁文件，否则 `navCounts.test.ts` 红。
- ★ i18n 严格门要求 8 语种齐全、非 en-US 值不得与 en-US 逐字相同、非 zh-CN 不得与 zh-CN 相同。

### 3.2 P1：常用 MCP 服务默认接入数据

#### 3.2.1 数据模型（新增内置清单，非用户数据）

新增一份**版本化的内置清单**（建议 `mcp/builtin_services.json`，随二进制/仓内发布），每条描述一个常用服务：

```json
{
  "key": "github",
  "name": "GitHub",
  "category": "dev",
  "endpoint": "https://api.githubcopilot.com/mcp/",
  "auth_mode": "bearer",
  "auth_hint": "pat",
  "docs_url": "https://docs.github.com/en/copilot/…",
  "console_url": "https://github.com/settings/tokens",
  "key_apply_url": "https://github.com/settings/tokens/new",
  "notes": "支持 OAuth 或 PAT；Gateway 只接 Streamable HTTP。"
}
```

字段语义：

- `endpoint`：MCP 端点（Streamable HTTP）。
- `auth_mode`：`bearer` / `apikey` / `oauth` / `none`（`oauth` 本期只登记，不做实现）。
- `console_url`：服务方控制台入口 ⇒ **管理后台跳转目标**。
- `key_apply_url`：API Key 申请页 ⇒ **管理后台跳转目标**。
- `docs_url`：官方文档。

#### 3.2.2 清单内容（★ 逐条以厂商官方文档核对 ★）

★ 端点与鉴权方式来自各厂商官方文档与官方 MCP Registry（检索日期 2026-12-24）；**上架前必须再逐条复核一次**，端点会变。

| 类别 | 服务 | 端点 | 鉴权 | 控制台 | API Key 申请 |
|---|---|---|---|---|---|
| 代码 | GitHub | `https://api.githubcopilot.com/mcp/` | OAuth / PAT | github.com/settings | github.com/settings/tokens/new |
| 代码 | GitLab | `https://gitlab.com/api/v4/mcp` | OAuth / PAT | gitlab.com/-/profile/personal_access_tokens | 同左 |
| 代码 | CircleCI | `https://mcp.circleci.com/mcp` | OAuth | circleci.com/settings | circleci.com/settings/tokens |
| 文档 | Context7 | `https://mcp.context7.com/mcp` | 可选 API Key | context7.com/dashboard | context7.com/dashboard |
| 知识库 | Notion | `https://mcp.notion.com/mcp` | OAuth | notion.so/my-integrations | 同左 |
| 知识库 | DeepWiki | `https://mcp.deepwiki.com/mcp` | 无 | deepwiki.com | 无 |
| 项目 | Linear | `https://mcp.linear.app/mcp` | OAuth | linear.app/settings/api | 同左 |
| 项目 | Asana | `https://mcp.asana.com/v2/mcp` | OAuth | app.asana.com/0/my-apps | 同左 |
| 项目 | Atlassian Rovo | `https://mcp.atlassian.com/v2/mcp` | OAuth | id.atlassian.com/manage-profile | 同左 |
| 协作 | Slack | `https://slack.com/mcp` | OAuth | api.slack.com/apps | 同左 |
| 观测 | Sentry | `https://mcp.sentry.dev/mcp` | OAuth | sentry.io/settings/organizations | 同左 |
| 数据 | Supabase | `https://mcp.supabase.com/mcp` | OAuth / access token | supabase.com/dashboard/account/tokens | 同左 |
| 数据 | MongoDB Atlas | `https://mcp.mongodb.com/mcp` | OAuth | cloud.mongodb.com | 同左 |
| 云 | Cloudflare | `https://mcp.cloudflare.com/mcp` | OAuth | dash.cloudflare.com/profile/api-tokens | 同左 |
| 设计 | Figma | `https://mcp.figma.com/mcp` | OAuth | figma.com/developers | 同左 |
| 支付 | Stripe | `https://mcp.stripe.com/mcp` | OAuth / agent API key | dashboard.stripe.com/apikeys | 同左 |
| 营销 | HubSpot | `https://mcp.hubspot.com/mcp` | OAuth | app.hubspot.com | 同左 |
| 搜索 | Exa | `https://mcp.exa.ai/mcp` | 可选 API Key | dashboard.exa.ai | 同左 |
| 搜索 | Firecrawl | `https://mcp.firecrawl.dev/mcp` | 可选 API Key | firecrawl.dev | 同左 |
| 自动化 | Zapier | `https://mcp.zapier.com/mcp` | OAuth / connection token | zapier.com/apps | 同左 |

**取舍说明**

- ★ 只收**厂商官方**的远程端点（官方优先＝随产品 API 同步维护、权限范围可控），不收社区封装。
- ★ 端点统一用 **Streamable HTTP 的 `/mcp` 形态**（`/sse` 老形态已在退役）。
- ★ 保留 **stdio 类**（Filesystem / Git / Memory / Serena）**不收**：本轮已定「外部 MCP 以 Streamable HTTP 为主」，stdio 需要网关拉起子进程，属另一种部署形态，另立轮次。
- ★ 数量控制在 20 条上下：每多一条就多一份上游可用性面，而 §3.1 的工具目录膨胀问题正由此而来。

#### 3.2.3 落地机制

1. **只做「模板」，不自动开通**：内置清单在控制面暴露为只读目录（`GET /mcp/control/builtin-services`），页面上点「接入」⇒ 弹窗确认 ⇒ 走**既有** `POST /mcp/control/connections` 创建受管连接（复用 `mcp/managed.go` 的校验、引用完整性、文件加密）。
2. ★ **绝不内置任何密钥**：模板只带端点与鉴权方式；凭据由管理员在页面里填入并落到受管凭据（静态令牌走文件加密，`llm_gateway` 模式零落盘）。
3. 默认落地形态：一条 `providers`（厂商）+ 一条 `connections`（连接，端点=清单端点）+ 一条 `credentials`（凭据，鉴权模式按清单）。
4. ★ **默认 `enabled=false`**：模板落地不自动开流量，避免「一键接入 = 一键打生产」。启用是独立的显式动作。
5. 清单版本号写入记录（`builtin_services.json` 的 `version`），便于回滚与审计。

### 3.3 P1：服务方管理台 / API Key 申请快捷链接

#### 3.3.1 链接落点

| 来源 | 链接类型 | 数据来源 |
|---|---|---|
| 内置清单条目 | `console_url` / `key_apply_url` | `mcp/builtin_services.json` |
| 用户自建连接 | 同类链接 | ★ **连接级可编辑字段**（`managedItem` 增 `console_url` / `key_apply_url`），自建时手填；也可「从内置清单选择厂商」自动带出 |
| 联邦同步条目（memora registry） | `console_url` / `key_apply_url` | registry 条目字段（若上游提供） |

#### 3.3.2 呈现方式

- 上游接入页：每行末尾两枚 **ghost 按钮**（`↗ 控制台`、`🔑 申请 Key`），`target="_blank" rel="noopener noreferrer"`。
- ★ **服务端不做代理跳转**（避免成为开放重定向面）：只输出 URL，由浏览器直接开。
- ★ **URL 必须过白名单校验**：只允许 `https:`、不允许 `user:pass@`、不允许 `javascript:`/`data:`；非法值在写入时 400 拒绝（与 `managed.go` 既有 endpoint 校验同口径）。
- ★ 列表里**不**默认展开 URL 全文（信息噪音），hover/详情页展示。

### 3.4 P2：下游授权打通（依赖 M-01 裁决）

**目标**：内部智能体用**网关业务 API key 直连 `/mcp`**（owner 已定方向）。

**三条候选路径（请 owner 选一条）**：

| 方案 | 做法 | 优点 | 代价 |
|---|---|---|---|
| **A. 新增 `api_keys.mcp_scopes` 列** | 迁移新增一列（独立于 `capabilities`），控制面/管理页读写，MCP 面从该列取 scope | 语义清晰、不污染会话能力词表；M-01 审计里已列为候选① | 需一次迁移；两处写入路径要同步 |
| **B. 配置化映射源** | 配置「application/role → mcp scopes」映射，网关按 key 的 application/role 推导 scope | 零 schema 变更 | 映射表需运维维护；映射缺失时的默认语义要拍板（fail-closed 还是 fail-open） |
| **C. 复用 `internal/capability` 并扩词表** | 把 `mcp.*` 注册进会话能力词表 | 改动最小 | ★ **与 `internal/capability` 包头「两词表不相交是设计」的声明直接冲突** ⇒ 不推荐 |

★ **建议 A**：独立列 ⇒ 语义边界清晰、可审计、后续可加「按 key 限工具/限适配器/限配额」的落点；迁移成本一次性可控。

**配套（同批做掉 G-2 / G-3）**：

- **智能体进入裁决**：`Agent.AllowedTools` / `AllowedAdapters` 在数据面 `keyOf` 之后追加一层「智能体允许表」裁决（deny-wins，与 key 表同口径）；`AgentID` 绑定关系落到 key 或显式声明。
- **共享 key 的工具级收口与配额**：共享投影补上「工具允许表 / 适配器白名单 / RPM」三件（当前全丢 ⇒ allow-all）。
- **共享 verifier 摘除语义**：`SetSharedCredentialVerifier(nil)` 要真正清空（含 `cfg.SharedVerifier` 别名），并给字段读写加锁（消除既有 M-09）。

### 3.5 P3：协议完整性与聚合稳定性

| 项 | 内容 | 验收口径 |
|---|---|---|
| 目录并发化 | `tools/list` 改并发扇出（带并发上限与超时），单上游失败**不静默丢工具**，而是返回该上游的失败原因并在目录里标注 | 目录延迟不再随上游数线性增长；失败可见 |
| 命名空间唯一 | 工具名规范化不再因含 `__` 而跳过加前缀（改为幂等前缀 + 冲突检测） | 跨上游同名工具不互相覆盖 |
| 并发上限执行 | `Adapter.MaxConcurrent` 真正生效（与令牌桶同层） | 高并发下上游不被压垮 |
| 会话与流式 | 支持上游 `initialize` 协商、`Mcp-Session-Id` 透传、SSE 响应流式回送（当前只做一次性 POST + 取最后一段 `data:`） | 长任务类工具可流式返回进度 |
| `resources` / `prompts` 路由 | `resources/read`、`prompts/get` 按路由目标聚合，而不是广播给所有上游 | 语义正确 |
| 本地工具脱敏 | 本地工具返回值过 Redactor（补既有 M-05） | 记忆原文不外泄 |
| 回退分支收紧 | 未登记工具的 `<adapter>__<tool>` 回退分支不再合成「最宽松」Tool（补既有 M-06） | 工具级三闸不被绕过 |
| 自动登记元数据 | 自动登记工具的敏感度/类别**可由上游注解推导**，写死 public+read 只作兜底（补既有 M-04） | 审批闸可触发；分析维度不失真 |

---

## 4. 实施分期与工作面估算

| 阶段 | 内容 | 主要改动面 | 前置依赖 | 风险 |
|---|---|---|---|---|
| **P0** 菜单重构 | 新增 `mcp` 组 + 6 条路由 + 旧入口降级 | `appNav.ts` / `appNav.next.ts` / `router.ts` / `navCounts.lock.json` / `menu-config.json` / 8 语种 locale / 3 份设计稿 / 2 份审计台账 | 无 | 低（纯前端 + 台账） |
| **P1** 默认接入数据 + 快捷链接 | 内置清单 JSON + 只读目录端点 + 一键接入 + 连接级链接字段 + 链接白名单校验 + 页面入口 | `mcp/builtin_services.json` / `mcp/control.go` / `mcp/managed.go` / `mcp/types.go` / `web/src/api/mcp.ts` / `McpGatewayView.vue`（或拆新页）/ 8 语种 | P0 | 中（新增端点 + 数据模型字段） |
| **P2** 下游授权打通 | M-01 方案落地 + 智能体裁决 + 共享 key 收口 + 摘除语义 | `admin/keys.go` / 迁移 / `cmd/gateway/mcp_shared_auth.go` / `mcp/auth.go` / `mcp/server.go` / `mcp/policy.go` | ★ **owner 裁决 M-01 方案** | 高（触及鉴权与 schema） |
| **P3** 协议与稳定性 | 目录并发化 + 命名空间 + 并发上限 + 会话/流式 + 脱敏/回退/自动登记收紧 | `mcp/server.go` / `mcp/proxy.go` / `mcp/local_tools.go` / `mcp/types.go` | P1（目录需要新数据源） | 高（协议面回归面大） |

★ **建议顺序**：P0 与 P1 可并行推进（P1 依赖 P0 的页面骨架，但后端可先落）；P2 待 M-01 裁决后单独走一轮；P3 建议在 P1 完成后单独一轮，先仿真后接线。

---

## 5. 验收口径（拍板后进实现时逐条对）

1. **菜单**：侧栏出现独立「MCP」组；`operations` 组不再有 MCP 项；`/admin/mcp` 直链仍可达（无菜单入口）；`navCounts.lock.json` 五数与实际一致；三份设计稿计数同步；`menu-config.json` 由生成器产出。
2. **默认接入数据**：内置清单 ≥ 20 条官方服务；控制面只读目录可查；点「接入」落地 provider+connection+credential 三条且 `enabled=false`；★ **全库扫描确认零内置密钥**。
3. **快捷链接**：每条连接可打开服务方控制台与 API Key 申请页；URL 校验拒绝 `http:`/`javascript:`/含凭据的 URL；链接在服务端不做代理跳转。
4. **下游打通**（P2 后）：内部智能体用业务 key 直连 `/mcp` 成功；未授权工具被拒且审计可见；共享 key 的 RPM 与工具白名单生效。
5. **协议与稳定性**（P3 后）：目录扇出并发且失败可见；跨上游同名工具不覆盖；`MaxConcurrent` 生效；本地工具返回值已脱敏；自动登记工具的审批闸可触发。
6. **零副作用**：每阶段都跑既有 MCP 包测试、网关接线测试、web 构建（含 vue-tsc 与 ui-audit --strict）、i18n 严格门、菜单/导航测试、路由台账门；★ **不代改既有红项**。

---

## 6. 需要 owner 拍板的点（★ 只有这些才阻塞实现 ★）

| # | 决策项 | 选项 | 我的建议 |
|---|---|---|---|
| 1 | **M-01 方案**（阻塞 P2 与「智能体直连」主线） | A 新增 `api_keys.mcp_scopes` 列 / B 配置化映射源 / C 扩 `internal/capability` 词表 | **A**（语义清晰、不污染既有词表） |
| 2 | **菜单组粒度** | 6 条独立菜单 / 1 个 MCP 组内 3-4 条 | **6 条**（供给/需求/治理三段各自可直达） |
| 3 | **旧入口 `/admin/mcp`** | 保留为无菜单入口 / 删除路由 / 保留并重定向到 `/mcp` | **保留无菜单入口**（老书签不破） |
| 4 | **内置清单范围** | 只收厂商官方远程端点 / 含社区服务器 / 含 stdio | **只收官方远程端点**（stdio 另立轮次） |
| 5 | **模板落地后是否自动启用** | 默认 `enabled=false` / 默认启用 | **默认关闭**（避免「一键接入=打生产」） |
| 6 | **快捷链接的归属** | 仅内置清单 / 连接级可编辑 | **连接级可编辑**（自建服务也要有跳转） |

---

## 7. 边界与已知风险（如实登记）

1. ★ **本轮零代码改动、零生产写、零 schema 变更、零凭据轮换、零部署** —— 本文只是方案。
2. ★ **245 在役版本落后主线**：`3545-4e1d0975`（git_sha `4e1d0975`），而主线已到 `87d4c1845e`（其后 58 笔，含 MCP 三层受管资源与上游管理页签三轮提交）⇒ **P1 落地前需要先决定是否把主线部署到 245**，否则新功能会以「本地有、线上没有」的形态出现。
3. ★ **内置清单的端点会漂移**：第三方厂商会改 URL 与鉴权方式 ⇒ 清单必须版本化，并约定**定期复核**；清单只登记官方文档可核对的条目。
4. ★ **跳转链接是外部依赖**：服务方改控制台路径 ⇒ 链接失效；因此链接只做「快捷方式」，不能成为流程的必经环节。
5. ★ **M-01 裁决不落地 ⇒ 「统一供给内部智能体」只能是页面叙事**：内部智能体拿不到可用凭证，数据面恒 401。
6. ★ **菜单改动触及导航计数真源与三份设计稿**：任何一处漏改都会让导航门/台账门变红；本方案 §3.1 已逐项列出联动面。
7. ★ **既有红项不代改**：`web-gates` 的 color/copy-quality/design-* 与 i18n 既有项（ja requestDetail、tenants.detail.wallet.limitBalanceLabel、useApiKeyInfo 等）属仓内既有债，本方案不触碰、不代改。

---

## 8. 参考来源

- 端点与鉴权方式核对来源（检索日期 2026-12-24）：
  - Glama「20 Best GitHub MCP Servers」（2026-12-21 更新）
  - MCP.so「2026 最佳 MCP 服务器：按类别精选 25 个，官方优先」（复核 2026-12-17）
  - PopMCP「The Best MCP Servers in 2026」（核对 2026-10-05）
  - HookMCP「Remote & hosted MCP servers」（厂商端点表）
  - Tray.ai「Find an app's official MCP server」（读取 2026-12-11）
  - AgentAtlas「Official MCP servers, nothing else」（复核 2026-10-21）
  - 各厂商官方文档（GitHub / Notion / Linear / Atlassian / Sentry / Supabase / Cloudflare / Figma / Stripe / Context7 等）
- 仓内既有基线：`docs/mcp-gateway/01-design.md`、`02-capability-matrix.md`、`04-operations.md`、`docs/12小时内修订审计-20261223-0701.md`、`docs/superpowers/plans/2026-12-23-mcp-upstreams.md`、`2026-12-24-mcp-managed.md`、`2026-12-24-mcp-ui.md`。
