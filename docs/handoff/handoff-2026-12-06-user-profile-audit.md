# Handoff — 用户综合信息轮完成度审计（2026-12-06）+ 下一轮提示词

## 〇、审计口径与基线

- 审计对象：owner 四点需求（用户综合信息 / 角色授予层级 / my/sessions 菜单收敛 / my/usage 菜单收敛）
- 审计基线：`origin/main` 尖端 `42cd4508f`（2026-12-06）
- 本车道四笔提交**全部在 origin/main 链上**（实测 `merge-base --is-ancestor`）：
  `5c497e46f`（功能轮）→ `166a3ee72`（审计收口）→ `0a58d7c3b`（上游构建闸收口）→ `2af64aafb`（文档）
- 验证读数（**全部在 origin/main 尖端实跑**）：
  - `go test ./admin/ -run 'TestValidateRoleGrant|TestValidateActorOverTarget|TestGrantableRoles|TestMyProfile|TestSessionOrgNarrowing|TestSessionDimensionHandlerCarries|TestUpdateUser_TenantAdmin|TestCreateUser_TenantAdminCannot|TestDeleteUser_TenantAdmin|TestResetUserPassword_TenantAdmin' -count=1` ⇒ **ok 0.818s**
  - `go test ./domains/metrics/ -count=1` ⇒ **ok 0.398s**
  - web nav 五门（navHidden/navCounts/navLabelCollision/navCoverage/menuConfigSync）⇒ **105 绿**
- 三机在役（2026-12-04 部署，审计时未重跑部署）：211 seq 3389 / 154 seq 3214 / 245 seq 3215，同版 `0a58d7c3`

## 一、四点需求完成度矩阵（逐项实测）

| 需求 | 状态 | 证据（origin/main） | 缺口 |
|---|---|---|---|
| ① 用户综合信息一页（模型管控+额度+用量+会话分析） | **部分完成** | `admin/my_profile.go`（自查端点）+ `handler.go:1231` 注册；`UsersView.vue` 有 `user-full-profile-btn`；`UserDetailDrawer.vue` 有 policiesTab（22 处 `udd-self-profile` 命中）+ `SubjectModelPolicyPanel`；overview 页有 owner 操作条（9 处）+ scope 选择器/弹窗（5 处） | **见 §二 A/B/C** |
| ② 角色授予层级链 | **完成** | `ValidateRoleGrant`（users.go:150）+ `ValidateActorOverTarget`（users.go:556，对偶面）+ `actorGrantRole`（users.go:530）；判据两份文件都在；变异自证曾当场红 | **见 §二 D**（组织主管档不存在） |
| ③ my/sessions 退出菜单 | **完成** | `navHidden.ts` 含 `'/my/sessions'`；`router.ts:264` 路由保留；`menu-config.json` 命中 **0**（下游不再宣传）；appNav 真源仍含（隐藏≠删除） | 无 |
| ④ my/usage 退出菜单 | **完成** | `navHidden.ts` 含 `'/my/usage'`；`router.ts:265` 路由保留；`menu-config.json` 命中 **0** | 无 |

## 二、方案与实现的落差（本轮审计实锤，按优先级）

### A. 【P1·功能缺口】用户额度（钱包）前端**零接线** —— 需求①「给予用户使用额度」在 UI 上没有任何可改入口

**事实**（实测）：
- 后端 `PATCH /api/users/{id}/wallet`（`admin/users.go#updateUserWallet`，2026-11-27 三级配额制轮）已存在且完整（balance_credits / credit_limit_credits 三态 / credit_policy warn|block）
- 前端全仓 `git grep 'users/.*wallet|updateUserWallet' origin/main -- web/src` ⇒ **0 命中**
- `UsersView.vue` 的 `wallet` 命中 **0**；`UserDetailDrawer.vue` 的 wallet 命中 2（都是只读文案）
- 对照：模型策略有 `policiesTab`（可改），**钱包没有对应页签**

**后果**：需求①原文「给予用户使用额度」目前只能靠 curl 改；管理员在界面上**改不了**用户额度。这是四项需求里唯一「写了但没交付完整」的一条。

**为什么之前没发现**：上一轮审计的判据是「后端闸在 + 判据绿」，没有逐项核「**每个需求动词是否都有 UI 可达入口**」。本轮补了这个口径才发现。

### B. 【P1·可达性缺口】普通用户（role=user）**没有任何入口**看到自己的综合信息

**事实**（实测）：
- `GET /api/my/profile` 端点存在且语义正确（只读、本人一行、零写路径）
- 但 `/users` 路由**无** `requiresSuper`（router.ts:323 只有 component），而**后端 `requireUserManager` 拦 user 档**（users.go:518 起）⇒ user 档打不开 `/users` ⇒ 抽屉的综合信息区（`isSelf` 时显示）**对 user 档不可达**
- 菜单零入口（`appNav.ts` grep `my/profile|selfProfile` ⇒ **0**）

**后果**：需求①原文「**用户自己也可以查看**」这条**未闭合** —— 端点做出来了，但用户点不到。

### C. 【P2·形态偏离】需求①说「在一个页面中完成」，当前是「抽屉多页签 + 跳看板」

**事实**：管理员视角下，模型策略在 `/users` 抽屉的 policiesTab、用量在 statsTab、**会话分析要跳** overview 页（跨页）、**额度无处可改**（见 A）。
**这是有意的分步**（上一轮台账已登记为遗留项 ⑤），但对照需求原文「在一个页面中完成」，形态仍不达标。

### D. 【P2·产品口径】需求②举例的「组织主管」档在平台角色闭集里不存在

**事实**：`assignableRoles` 只有 `super_admin` / `tenant_admin` / `user` 三档（users.go 实测）。
需求②原文的链条「系统管理员→租户管理→**组织主管**→用户」里的组织主管，目前由 `org_admin`（另一套 org 维度身份，不在人账号角色闭集）承担 ⇒ 授予链覆盖的是「系统管理员→租户管理→用户」三级，**组织主管这一级缺席**。
**这是产品口径**（要不要把 org 主管做成正式人账号角色档），不是实现缺陷。

## 三、下一轮执行的提示词（可直接粘贴）

```
【任务】用户综合信息轮收口 —— 补齐需求①的三处落差（A 额度 UI 接线 / B 用户自查入口 / C 聚合到一页）

【起点与事实（已实测，勿重查）】
- 基线 origin/main（先 git fetch origin main）
- 需求①现状：模型策略有 UI（抽屉 policiesTab + SubjectModelPolicyPanel）；会话分析有看板
  （/admin/session-analytics/users/overview，scope 选择器 + owner 操作条）；用户自查端点
  GET /api/my/profile 已在（admin/my_profile.go，零写路径、判据 3 条）
- 三处落差（详见 docs/handoff/handoff-2026-12-06-user-profile-audit.md §二）：
  A【P1】后端 PATCH /api/users/{id}/wallet 已存在但前端零接线 ⇒ 管理员改不了用户额度
  B【P1】user 档无入口看自己的综合信息（/users 被 requireUserManager 拦、菜单零入口）
  C【P2】需求①要求「一个页面完成」，当前散在抽屉多页签 + 跳看板

【要做什么】
1. A：给用户额度做 UI 接线 —— 在 UserDetailDrawer 加「额度」页签（balance/limit 三态/policy
   warn|block），调 PATCH /api/users/{id}/wallet；写权限按后端口径（super_admin 改、
   其余只读）；读面复用既有 userInfo.wallet 或 /api/my/profile。
   判据：前端 API 单测 + 组件契约钉测（页签存在/写按钮按角色显隐/三态提交体形状）。
2. B：给 user 档一个可达的自查入口 —— 新增路由 /my/profile（requiresAuth）+ 视图展示
   /api/my/profile 的三段（钱包/策略/用量摘要）；菜单**不要**加（需求③④已把「我的」类页
   移出菜单 ⇒ 走「个人资料」既有入口或顶栏头像下拉，不要复活 my/* 菜单项）；
   判据：user 档直链 200 且只看到本人数据；admin 看自己那一行也 200。
3. C（可选，取决于 owner 是否要严格「一页」）：把额度页签与「查看会话分析」整合进同一页
   的分段，或在看板用户级视图内嵌策略/额度面板（复用 SubjectModelPolicyPanel + 钱包表单）。
   ★ 先问 owner：C 是「跨页跳转可接受」还是「必须同页」——不要自行裁决。

【红线】
- 不复活 /my/sessions、/my/usage 菜单项（需求③④已完成，navHidden 已锁）
- 不放宽角色授予链（ValidateRoleGrant + ValidateActorOverTarget 两道闸已有 16 条判据）
- 共享工作树纪律：先 git fetch；改动面与对侧零交集才动；提交用精确文件列表

【验收】
- go test ./admin/ ./domains/metrics/ -count=1 全绿；web 门族（navCounts/navHidden/
  navCoverage/menuConfigSync/element-import-audit/ui-audit/vue-tsc/vite build）全绿
- 真机：211 上用 user 档凭据验自查页 200；用 super_admin 验额度改写生效（DB 层对拍）
- 完成后按仓内纪律落台账块（先 fetch + 四查取号）

【已知不必做】
- 需求②③④已完成（判据在 origin/main 上实测绿）；D（组织主管角色档）是产品口径、待 owner
```

## 四、本轮未做 / 不做（如实登记）

- **未改任何代码**（本轮是审计 + handoff，不含实现）
- 未跑真机部署（三机仍在 2026-12-04 的 `0a58d7c3`；本轮无代码变更故不重部署）
- 未替 owner 裁决 D（组织主管档）与 C（是否必须同页）
- 未核 211/154/245 当前在役版本是否仍为 `0a58d7c3`（审计时未连真机，避免把「审计」变成「部署巡检」；下一轮实测时顺带核）
