# 三级额度与流量核验 Implementation Plan

> **For agentic workers:** Use subagent-driven-development to implement these steps in order. Track evidence for each criterion.

**Goal** 管理员从租户下钻到组织和用户，能设置权限、核对真实用量与余额，并导出同一范围的数据。

**Architecture** 保留已有钱包和周期规则的职责。请求聚合取终态用量，资金变化取积分流水。MCP 使用按调用记录的独立事实，管理接口按身份收窄范围。各级页面与会话分析复用查询和报表。

**Tech Stack** Go、PostgreSQL、Redis、Vue 3、TypeScript、Vitest、Maestro Web、browser-use。

## 验收口径

- 管理员能从租户展开组织、成员，查看或维护用户归属。每级顶部显示可点击的路径，返回后保留上层上下文。兼容既有深链。组织管理员只能在本组织权限内操作。
- 租户、组织和用户均能查看相应策略。通过授权账号管理模型和 MCP 访问，更窄的范围不能绕开上级禁止。普通模型密钥不会自动获得 MCP 能力。
- 同次成功请求在每一级至多扣一次。租户订阅、赠送与购买池单独核算。组织和用户是同一请求的分层归属，不能相加为总费用。充值或调整后有流水，下一笔请求可见真实余额。周期额度按 UTC 自然日、周、月计算。阻断后应可通过合法调整或跨周期恢复。
- 各级新增会话分析、费用对账。租户、组织和原会话分析增加用户 × 模型、用户 × MCP。按用量深浅着色，同时保留数字、图例与空态。点击可核对人或明细。Excel 保留日期、范围、列头和数值，不能静默丢弃行。
- 本机实测使用独立测试库、专用 Redis、mock 客户端和供应商。拒绝请求、跨范围访问、空数据和迟到终态均检查。报告区分已验证、待验证和原有门禁失败，避免推断为生产结果。

## 分工与依赖

### 1. 资金和准入

- [ ] 在 admin/tenant_wallet.go、admin/wallet_ledger.go、admin/orgs.go、admin/users.go 对应测试中复现首次开户、改余额后再次消费，修正余额池和流水事务。
- [ ] 在 maas/period_quota.go 和预检入口验证临界值、连续请求、无归属及协议一致性，补去重和恢复测试。保留配置开关与明确豁免。
- [ ] 在隔离库验证真实重放、跨池拆分和回滚。运行 go test ./maas ./admin，核对实际 PostgreSQL 断言。

### 2. 访问控制

- [ ] 测试 admin/org_model_policies.go、internal/modelpolicy 和 web/src/api/subject-model-policy.ts 的策略路径、混合规则及生效逻辑。修正用户详情和各级可写范围。
- [ ] 核对 cmd/gateway/mcp_shared_auth.go 与 mcp/ 的发现、授权和服务调用，按租户和用户取得真实组织。补充受控管理、调用事件与对应迁移。对拒绝、恢复、上游命中及跨租户做负控。

### 3. 查询与报表

- [ ] 在 admin/billing_handlers.go 注册受权限限制的报表接口，复用 usage_facts 终态、credit_ledger 与 MCP 调用事实，校验范围、期间、历史归属和时间边界。
- [ ] 核对 admin/ledger_report.go 的订阅池、钱包期初与期末。验证对账可发现差额，解释未匹配的请求和组织变更。
- [ ] 复用 domains/reportrollup 的 Open XML 写入能力，验证工作簿 ZIP、转义、数值、过滤后合计与浏览器下载。

### 4. 交互和端到端验收

- [ ] 在 web/src/views/ 的 TenantDetailView、OrgDetailView、UserDetailView 及 admin/session-analytics 中复用层级导航和报表。合并额度入口，保留原有管理能力与多语言。
- [ ] 使用 web 下 pnpm test、pnpm typecheck、pnpm i18n:check、pnpm build 和受影响 Go 包的测试、静态检查。核对迁移与安装器一致。
- [ ] 扩充 scripts/e2e/ 的真实网关模拟及 maestro/ 下的浏览器流程。用 browser-use 检查页面、下载和回退。对比界面、API、上游计数、SQL 流水和 Excel。
- [ ] 双轴审查与改后复测，核对完整 git 变更及审计门禁。只在验证通过后合并、推送。保留复跑命令、测试读数和回滚办法。

## 必测交互与负控

- Maestro 实际操作租户、组织、用户设置，保存后重新打开检查。由流程触发本机客户端请求，逐层核对成功、拒绝时上游零命中与零扣款、充值后恢复。跨期用可控时钟或隔离库将上一笔移至上一窗口，独立于提高上限的用例。
- 两个旧额度页签合为一个。组织与用户在同一树内逐层展开，既有管理操作保留。三级均有独立会话分析页签。逐一核对各级新增表、原会话分析两张交叉表的下载内容。
- 检查窄屏与深色主题、长名和宽表，加载、空态与失败可区分。表格可横向滚动，颜色外保留可读数字。

## 发布边界

本次只在本地运行。无生产部署、生产数据回填或凭据轮换。新数据结构须提供向下迁移。回退代码按合并提交逆序 git revert -m 1，先验证旧服务兼容，再处理新增表的数据保留。
