# 菜单权限审计与整理方案（2026-12-02）

## 一、当前角色权限模型

### 1. 代码中的角色定义

| 角色代码 | 中文名称 | 权限范围 | 标记 |
|---------|---------|---------|------|
| `super_admin` | 系统管理员 | 全平台所有功能 | `super: true` |
| `tenant_admin` (default租户) | 平台运维 | 平台级运维功能 | `platformOps: true` |
| `tenant_admin` (非default租户) | 租户管理员 | 租户内管理功能 | 租户门户视角 |
| `user` | 普通用户 | 个人数据与公共查询 | 无特殊标记 |

### 2. 新引入的视角标记（2026-11-27 重构）

| 标记 | 含义 | 可见性 |
|-----|------|-------|
| `management` | 管理面菜单 | 仅 super_admin + default租户 |
| `userFacing` | 用户面菜单 | 所有已登录用户，数据由后端按角色收窄 |

## 二、当前菜单结构分析

### 顶层菜单（NAV_PRIMARY_ITEMS）

| 路径 | 名称 | 权限标记 | 问题 |
|-----|------|---------|------|
| `/dashboard` | 总览 | `platformOps` + `userFacing` | ✅ 合理 |
| `/live` | 实时拓扑 | `platformOps` + `userFacing` | ✅ 合理 |
| `/live2` | 阶段树 | `platformOps` | ⚠️ 应该也对用户开放 |

### 各组菜单项分析

#### 1. operations（运营管理）组

**租户门户项**（仅非default租户可见）：
- ✅ /tenant/models - 合理
- ⚠️ /tenant/pricing - 已在navHidden中隐藏，可考虑完全移除
- ✅ /tenant/usage - 合理
- ✅ /tenant/bills - 合理
- ✅ /tenant/account - 合理

**平台运营工具**（标记为management）：
- ✅ 全部合理，仅管理员可见

#### 2. models-routing（供应商与模型）组

| 路径 | 名称 | 权限标记 | 问题 |
|-----|------|---------|------|
| `/models` | 模型与目录 | `platformOps` + `userFacing` | ✅ 合理 |
| `/routing-v2` | 路由全景 | `super` + `userFacing` | ⚠️ 冲突：既要super又要userFacing？ |
| `/routing-v2/credentials` | 凭据监控 | `management` | ✅ 合理 |
| `/routing-v2/auto-ops` | AUTO路由闭环 | `management` | ✅ 合理 |
| `/providers` | 供应商 | `providerConsole` | ✅ 合理 |
| `/admin/usage-trends` | 用量趋势 | `super` + `userFacing` | ⚠️ 冲突：既要super又要userFacing？ |
| `https://freellm.itestu.cn` | FreeLLM | `super` + `userFacing` | ⚠️ 冲突：既要super又要userFacing？ |

#### 3. tenant-users（租户与用户）组

| 路径 | 名称 | 权限标记 | 问题 |
|-----|------|---------|------|
| `/tenants` | 租户 | `super` | ✅ 合理 |
| `/orgs` | 组织 | `super` | ✅ 合理 |
| `/users` | 用户 | 无限制 | ⚠️ 应加角色限制 |
| `/keys` | 密钥 | 无限制 | ✅ 合理（个人密钥管理） |
| `/key-applications` | 密钥应用 | `super` | ✅ 合理 |
| `/audit-logs` | 审计日志 | `super` | ✅ 合理 |

#### 4. requests-sessions（请求与会话）组

| 路径 | 名称 | 权限标记 | 问题 |
|-----|------|---------|------|
| `/my/sessions` | 我的会话 | `management` | ❌ **严重错误**：应为userFacing |
| `/my/usage` | 我的用量 | `management` | ❌ **严重错误**：应为userFacing |
| `/request-logs` | 请求日志 | 无限制 | ⚠️ 应明确权限 |
| `/dispatch/waterfall` | 调度瀑布 | `platformOps` + `management` | ✅ 合理 |
| `/admin/turns` | 轮次 | `super` + `management` | ✅ 合理 |
| `/admin/session-analytics/users` | 会话分析中心 | `management` | ⚠️ 与下一项重复 |
| `/admin/session-analytics/users/overview` | 我的会话 | 无限制 | ⚠️ 命名混乱，与 /my/sessions 重复 |
| `/admin/request-registry` | 请求注册表 | `super` + `management` | ✅ 合理 |
| `/admin/connection-registry` | 连接注册台 | `super` + `management` | ✅ 合理 |

#### 5. data-ops（系统设置）组

**对用户开放的五项**（userFacing）：
- ✅ /admin/sanitize-rules - 合理
- ✅ /admin/prompt-injection - 合理
- ✅ /format-anomalies - 合理
- ✅ /admin/pi-analysis - 合理
- ✅ /admin/error-playbook - 合理

**仅管理员**（management）：
- ✅ 其余项均合理

#### 6. opsplatform（运维中心）组
- ✅ 全部合理（仅super + management）

#### 7. guide（帮助）组
- ✅ 全部合理（公开访问）

#### 8. chat（聊天）组
- ✅ 合理（公开访问）

## 三、发现的主要问题

### 🔴 严重问题

1. **`/my/sessions` 和 `/my/usage` 被错误标记为 `management`**
   - 这两个是用户自己的数据，应该标记为 `userFacing`
   - 导致普通用户看不到自己的会话和用量

2. **路由权限标记冲突**
   - `/routing-v2`、`/admin/usage-trends`、`freellm` 同时标记 `super` 和 `userFacing`
   - `canShowNavItem` 函数中 `userFacing` 的判断会跳过 `super` 检查，导致逻辑混乱

3. **会话相关菜单项重复且命名混乱**
   - `/my/sessions`（我的会话）
   - `/admin/session-analytics/users`（会话分析中心）
   - `/admin/session-analytics/users/overview`（我的会话）
   - 三个入口功能重叠，命名容易混淆

### 🟡 次要问题

4. **`/users` 菜单无权限限制**
   - 普通用户不应该看到全平台用户列表

5. **`/request-logs` 权限不明确**
   - 应明确是查看个人请求还是全平台请求

6. **`/live2`（阶段树）仅限管理员**
   - 根据代码注释，这是实时拓扑的改进版本，应该与 `/live` 权限一致

## 四、整理建议

### 方案A：明确四级权限模型

```
1. 系统管理员（super_admin）
   - 所有功能全开

2. 租户管理员（tenant_admin）
   - default租户：平台运维功能（platformOps）
   - 非default租户：租户内管理功能

3. 团队主管（team owner/admin）
   - 团队内成员管理
   - 团队内资源查看
   （注：当前代码中未明确实现此角色）

4. 普通用户（user）
   - 个人数据（会话、用量、密钥）
   - 公共查询（模型目录、路由状态、实时拓扑）
   - 系统设置中的安全工具
```

### 方案B：菜单项修正清单

#### 立即修复（严重问题）

1. **修改 `/my/sessions` 和 `/my/usage`**
   ```typescript
   // 从
   { path: '/my/sessions', labelKey: 'nav.item.mySessions', icon: '🗂️', management: true }
   { path: '/my/usage', labelKey: 'nav.item.myUsage', icon: '📈', management: true }
   
   // 改为
   { path: '/my/sessions', labelKey: 'nav.item.mySessions', icon: '🗂️', userFacing: true }
   { path: '/my/usage', labelKey: 'nav.item.myUsage', icon: '📈', userFacing: true }
   ```

2. **解决权限标记冲突**
   ```typescript
   // userFacing 条目不应同时标记 super
   // 移除以下项的 super 标记：
   - /routing-v2
   - /admin/usage-trends
   - https://freellm.itestu.cn
   ```

3. **整合会话菜单项**
   ```typescript
   // 保留：
   - /my/sessions（我的会话）- userFacing
   - /admin/session-analytics/users（会话分析中心）- management
   
   // 移除或隐藏：
   - /admin/session-analytics/users/overview（功能并入上面两项）
   ```

#### 建议优化（次要问题）

4. **添加 `/users` 权限限制**
   ```typescript
   { path: '/users', labelKey: 'nav.item.users', icon: '👤', management: true }
   ```

5. **明确 `/request-logs` 权限**
   - 如果是个人请求日志，标记为 `userFacing`
   - 如果是全平台请求，标记为 `management`

6. **统一实时拓扑权限**
   ```typescript
   { path: '/live2', labelKey: 'nav.item.liveStageTree', icon: '🌲', platformOps: true, userFacing: true, exact: true }
   ```

## 五、用户视角菜单树（修复后）

### 普通用户（role=user）应看到：

**顶部导航**
- 📊 总览
- 🛰 实时拓扑
- 🌲 阶段树（建议开放）

**供应商与模型**
- 🏷️ 模型与目录
- 🗺️ 路由全景（只读）
- 📈 用量趋势
- 🎁 FreeLLM

**租户与用户**
- 🔑 密钥（个人密钥管理）

**请求与会话**
- 🗂️ 我的会话
- 📈 我的用量
- 📋 请求日志（个人请求）

**系统设置**
- 🔒 敏感信息规则
- 🛡️ 提示词注入检测
- ⚠️ 格式异常监控
- 🔍 PI错误分析
- 📕 错误处理手册

**帮助**
- 📝 示例
- 🛠️ 自动配置
- 📖 帮助手册

**聊天**
- 💬 聊天

### 租户管理员（非default租户）额外看到：

**运营管理**（租户视角）
- 🤖 我的模型
- 📉 用量统计
- 🧾 账单
- 💰 账户

### 系统管理员（super_admin）额外看到：

**运营管理**（平台视角）
- 🧭 运营总览
- 📉 定价
- 💰 模型定价
- 🧾 结算对账
- 💼 报价工作台
- 🎯 营销管理
- 🌐 市场价格

**供应商与模型**
- 🔌 供应商
- 📊 凭据监控
- ♻️ AUTO路由闭环

**租户与用户**
- 🏢 租户
- 🏛️ 组织
- 👤 用户管理
- 📬 密钥应用
- 📋 审计日志

**请求与会话**
- 📊 会话分析中心
- 📊 调度瀑布
- 🔄 轮次
- 📑 请求注册表
- 🔗 连接注册台

**数据运维**
- ⚙️ 系统设置
- ⬆️ 自更新
- 🌐 代理
- 💾 数据生命周期
- 🛰️ 模型完整性
- 🔎 模型可信度
- 🧩 模块
- 📦 压缩
- 💬 微信机器人
- 🤖 代理
- 🔄 更新与激活
- 📡 遥测范围

**运维中心**
- 🧭 运维总览
- 🖥️ 运维中心
- 📦 下载
- 🔑 License管理
- ⚠️ 故障管理
- 🚀 自动更新
- 💻 Vibecoding

## 六、实施步骤

1. **立即修复严重问题**（第一优先级）
   - 修改 `/my/sessions` 和 `/my/usage` 的权限标记
   - 移除 userFacing 项的 super 标记冲突

2. **验证权限逻辑**（第二优先级）
   - 编写单元测试验证 `canShowNavItem` 函数
   - 测试各角色实际看到的菜单项

3. **整合重复菜单**（第三优先级）
   - 合并会话相关的重复入口
   - 更新 i18n 文案

4. **文档更新**（第四优先级）
   - 更新权限模型文档
   - 更新用户手册

## 七、待裁决问题

需要 owner 确认的设计决策：

1. **团队主管角色是否需要独立权限模型？**
   - 当前有 team 相关功能，但菜单权限未体现

2. **`/users` 菜单是否对普通用户可见？**
   - 如果是团队协作场景，可能需要看到团队成员
   - 如果是租户隔离场景，应该隐藏

3. **`/request-logs` 的数据范围？**
   - 个人请求 vs 团队请求 vs 全平台请求

4. **会话分析功能的目标用户？**
   - 个人用量分析（userFacing）
   - 团队/租户分析（management）
   - 两者是否需要分开
