# 三级配额制度实现缺口分析与任务清单

**生成时间**: 2026-12-06 19:30 CST  
**分析基础**: 代码库当前状态 + handoff-three-tier-quota-final-20261206.md + AGENTS.md L389  
**目标**: 识别三级配额制度（租户→组织→用户）实现中的所有缺口，生成可执行任务清单

---

## 📊 总体状态概览

### ✅ 已完成 (60%)
- 后端三个聚合端点实现 (`admin/billing_three_tier.go`)
- 前端三个核心视图骨架 (OrganizationUsersView, TenantDetailView扩展, UsersView扩展)
- 路由与菜单基础集成
- i18n 8语种基础键值
- 211环境初步部署（带临时nginx配置）

### ⚠️ 部分完成/有缺陷 (25%)
- 前端API调用URL与后端路由**全部错配** (AGENTS.md L389发现)
- UsersView配额列硬编码占位符，未真实加载数据
- Vite配置缺少base路径，导致资产路径问题
- 用量分析组件仅有骨架，无实际实现

### ❌ 未开始 (15%)
- 多角色视图切换
- 跨层级用量交叉分析
- 度量指标仪表盘（模型数/请求数/缓存率等）
- Maestro自动化验证流程
- 生产环境真实数据验证

---

## 🔴 P0 级缺陷（阻塞功能）

### 缺陷 #1: 前端API URL与后端路由完全错配

**根因**: AGENTS.md L389 审计发现，三条接口URL与后端注册路由全部对不上

**影响**: 
- 点击「组织与用户配额」标签 → 404
- OrganizationUsersView页面 onMounted 即调 → 加载失败
- 界面静默为空，不报错

**错误映射表**:

| 前端调用 (web/src/api/windowQuota.ts) | 后端真实路由 | 状态 |
|---------------------------------------|-------------|------|
| `GET /api/admin/billing/quotas/{tenant}?tier=all` | `GET /api/admin/billing/quotas/{tenant}/summary` | ❌ 404 |
| `GET /api/admin/billing/orgs/{id}/quotas` | `GET /api/admin/orgs/{id}/quotas` | ❌ 404 |
| `GET /api/admin/billing/orgs/{id}/users/quotas` | `GET /api/admin/orgs/{id}/users/quotas` | ❌ 404 |

**修复方案**:
```typescript
// web/src/api/windowQuota.ts 需要修改三处

// ① getThreeTierQuotaSummary
export async function getThreeTierQuotaSummary(tenantId: string) {
  return req<ThreeTierQuotaSummary>(
    'GET',
    `/api/admin/billing/quotas/${tenantId}/summary` // 移除 ?tier=all
  )
}

// ② getOrgQuotas (形参也要改：tenantId → orgId: number)
export async function getOrgQuotas(orgId: number) {
  return req<OrgQuotaInfo[]>(
    'GET',
    `/api/admin/orgs/${orgId}/quotas` // 移除 billing 前缀
  )
}

// ③ getUserQuotasByOrg
export async function getUserQuotasByOrg(orgId: number) {
  return req<UserQuotaInfo[]>(
    'GET',
    `/api/admin/orgs/${orgId}/users/quotas` // 移除 billing 前缀
  )
}
```

**验证**: 添加契约测试门 `admin/billing_three_tier_url_contract_test.go`

**预计工时**: 1小时（修复 + 测试 + 验证）

---

### 缺陷 #2: UsersView配额列硬编码占位符

**根因**: `web/src/views/UsersView.vue:564` 直接写死 `<td>—</td>`

**影响**: 用户列表永远显示「—」，无法看到真实配额余额

**修复方案**:
```typescript
// UsersView.vue 需要添加:
// 1. loadQuotaBalances() 函数：按可见租户分组拉取配额
// 2. quotaOf(user) 辅助函数：从 Map<[tenant_id, username], balance> 读取
// 3. 权限闸门：非超管不发起请求（该端点需superAdmin权限）
// 4. 失败降级：单租户失败不影响其它租户
```

**边界条件**:
- 未挂到任何组织的用户 → 显示「—」（不是0）
- 非超管用户 → 不发起请求，显示「—」
- API失败 → 不显示假的0，回落「—」

**预计工时**: 2小时

---

### 缺陷 #3: Vite base路径配置缺失

**根因**: `web/vite.config.ts` 未设置 `base: '/admin/'`

**影响**: 
- 资产路径为绝对路径 `/assets/...`，部署到子路径时404
- 需要nginx临时location块workaround
- 不符合SPA子路径部署最佳实践

**修复方案**:
```typescript
// web/vite.config.ts
export default defineConfig({
  base: '/admin/', // 添加此行
  // ... 其余配置保持不变
})
```

**修复后流程**:
1. `cd web && npm run build`
2. 重新部署到211
3. 移除nginx临时配置 `/etc/nginx/conf.d/ns-gateway-211.conf` 中的 `location ^~ /assets/` 块
4. `nginx -t && nginx -s reload`
5. 浏览器验证所有资产加载正常

**预计工时**: 30分钟

---

## 🟡 P1 级缺失功能（用户可见）

### 功能 #1: 组织用户管理页独立入口

**当前状态**: 路由存在但无导航入口

**缺失**:
- 侧边栏菜单无「组织管理」入口
- 需要从租户详情页点击才能到达
- 无法直接访问 `/orgs/:orgId/users`

**实现方案**:
```typescript
// web/src/components/layout/AdminSidebar.vue
// 在「租户管理」下方添加：
{
  path: '/orgs',
  label: t('menu.organizations'),
  icon: 'Building',
  requiresSuper: true,
  children: [
    // 动态加载组织列表（或跳转到组织选择页）
  ]
}
```

**预计工时**: 2小时（含i18n 8语种）

---

### 功能 #2: 租户/组织/用户三级用量趋势分析

**当前状态**: 组件骨架存在，但数据流未打通

**缺失组件清单**:

| 组件名 | 位置 | 状态 | 缺失功能 |
|--------|------|------|---------|
| UsageTrendExplorer | (待创建) | ❌ | 三级钻取、时间范围、维度切换 |
| MetricsDashboard | (待创建) | ❌ | 模型数、请求数、token统计、缓存率 |
| TenantUsageView | `/tenant/usage` | ❌ | 多角色切换、数据聚合 |

**所需后端API**:
```
GET /api/admin/usage/v2/trend
  ?level={tenant|org|user}
  &id={entity_id}
  &start={timestamp}
  &end={timestamp}
  &group_by={model|api_key|hour|day}

响应:
{
  "metrics": {
    "total_requests": 123456,
    "total_tokens": 9876543,
    "input_tokens": 5432100,
    "output_tokens": 4444443,
    "cached_tokens": 1234567,
    "total_cost_credits": 54321,
    "unique_models": 8,
    "cache_hit_rate": 0.42,
    "success_rate": 0.987
  },
  "trend": [
    { "timestamp": "...", "requests": 123, "cost": 456, ... }
  ]
}
```

**预计工时**: 8-10小时
- 后端聚合API实现: 4小时
- 前端MetricsDashboard组件: 3小时
- UsageTrendExplorer组件: 2小时
- i18n 8语种: 1小时

---

### 功能 #3: 多角色视图切换

**需求**: 用户若有多个角色（如既是租户管理员又是组织成员），应能切换查看不同角色的用量

**实现设计**:
```typescript
// 1. 获取用户所有角色上下文
GET /api/v1/me/roles
{
  "contexts": [
    { "role": "tenant_admin", "tenant_id": "kevin", "scope": "tenant" },
    { "role": "org_member", "org_id": 42, "tenant_id": "kevin", "scope": "org" },
    { "role": "super_admin", "scope": "global" }
  ]
}

// 2. 顶部导航添加角色切换器
<RoleSwitcher v-model="activeContext" :contexts="userContexts" />

// 3. 根据activeContext动态调整API查询范围
if (activeContext.scope === 'tenant') {
  // 显示该租户下的所有数据
} else if (activeContext.scope === 'org') {
  // 只显示该组织的数据
}
```

**预计工时**: 6小时

---

## 🟢 P2 级优化（非阻塞）

### 优化 #1: 配额利用率百分比计算口径统一

**问题**: AGENTS.md L389 指出，后端返回的 `utilization` 已经是 0-100，前端三处又乘了100

**影响**: 界面显示 `10000.0%` 这类废数

**修复**:
```typescript
// TenantDetailView.vue + OrganizationUsersView.vue (三处)
// 改前: (utilization * 100).toFixed(1)
// 改后: utilization.toFixed(1)
```

**预计工时**: 15分钟

---

### 优化 #2: 徽标渲染条件优化

**当前**: 154环境徽标有4个条件，但缺少登录态时无法验证像素级渲染

**待验证项**:
- 浏览器手动登录验证
- 徽章文案格式: `request_metrics · 2026-11-30 ~ 2026-12-06`
- 四条件全部为真时的渲染表现

**预计工时**: 1小时（需owner提供登录态）

---

## 📋 完整任务清单（按优先级排序）

### 阶段 A: P0缺陷修复（阻塞部署）

| ID | 任务 | 预计工时 | 依赖 | 验收标准 |
|----|------|---------|------|---------|
| A1 | 修复三条API URL错配 | 1h | 无 | 契约测试全绿，页面加载无404 |
| A2 | 实现UsersView真实配额加载 | 2h | A1 | 配额列显示真实数据或「—」 |
| A3 | 修复Vite base配置 | 0.5h | 无 | 资产路径正确，nginx无需workaround |
| A4 | 移除nginx临时配置 | 0.5h | A3 | nginx配置恢复标准形态 |
| **小计** | **4小时** |

### 阶段 B: P1功能实现（用户可见）

| ID | 任务 | 预计工时 | 依赖 | 验收标准 |
|----|------|---------|------|---------|
| B1 | 添加组织管理菜单入口 | 2h | A1 | 侧边栏可直接进入组织列表 |
| B2 | 实现三级用量趋势API | 4h | 无 | API返回正确聚合数据 |
| B3 | 实现MetricsDashboard组件 | 3h | B2 | 显示8项关键指标 |
| B4 | 实现UsageTrendExplorer | 2h | B2 | 支持三级钻取与时间选择 |
| B5 | 多角色视图切换 | 6h | 无 | 用户可切换角色查看不同数据 |
| **小计** | **17小时** |

### 阶段 C: P2优化与验证（非阻塞）

| ID | 任务 | 预计工时 | 依赖 | 验收标准 |
|----|------|---------|------|---------|
| C1 | 修复utilization百分比口径 | 0.25h | 无 | 显示正确百分比（0-100） |
| C2 | 徽标渲染像素级验证 | 1h | owner | 浏览器截图验证 |
| C3 | Maestro自动化流程编写 | 3h | A* | 两用户角色验证全通过 |
| C4 | 生产数据注入与验证 | 2h | owner | 真实租户/组织/用户数据验证 |
| **小计** | **6.25小时** |

### 阶段 D: 部署与验收

| ID | 任务 | 预计工时 | 依赖 | 验收标准 |
|----|------|---------|------|---------|
| D1 | Git提交（阶段A） | 0.5h | A* | 提交信息清晰，文件归类正确 |
| D2 | 推送到远端 | 0.25h | D1 | push成功，CI绿灯 |
| D3 | 执行deploy-211.sh | 0.5h | D2 | 部署成功，服务正常 |
| D4 | Maestro验证（admin） | 0.5h | D3 | admin角色三级配额可见 |
| D5 | Maestro验证（chenb） | 0.5h | D3 | chenb角色受限视图正常 |
| **小计** | **2.25小时** |

---

## 🎯 推荐执行计划

### 本轮立即执行（4-6小时内完成）

**目标**: 修复P0缺陷，使基础功能可用

```bash
# 1. 修复API URL错配 (1h)
vim web/src/api/windowQuota.ts
# - getThreeTierQuotaSummary: 改为 /summary
# - getOrgQuotas: 移除 billing 前缀
# - getUserQuotasByOrg: 移除 billing 前缀

# 2. 添加契约测试 (同步)
vim admin/billing_three_tier_url_contract_test.go
go test ./admin/ -run TestThreeTierURLContract

# 3. 实现UsersView配额加载 (2h)
vim web/src/views/UsersView.vue
# - 添加 loadQuotaBalances()
# - 添加 quotaOf(user)
# - 添加权限闸门

# 4. 修复Vite配置 (0.5h)
vim web/vite.config.ts
# base: '/admin/'

# 5. 重新构建与部署 (0.5h)
cd web && npm run build
bash scripts/deploy-211.sh

# 6. 移除nginx临时配置 (0.5h)
ssh root@192.168.31.211
vim /etc/nginx/conf.d/ns-gateway-211.conf
# 删除 location ^~ /assets/ 块
nginx -t && nginx -s reload

# 7. 手动验证 (1h)
# - 访问 https://llm.itestu.cn/admin
# - 登录admin账号
# - 验证租户详情页「组织与用户配额」标签
# - 验证用户列表配额列
# - 截图保存

# 8. Git提交推送 (0.5h)
git add web/src/api/windowQuota.ts \
        web/src/views/UsersView.vue \
        web/vite.config.ts \
        admin/billing_three_tier_url_contract_test.go

git commit -m "fix(quota): 修复三级配额前端URL错配与UsersView配额列

- 修复三条API URL与后端路由对齐
- 实现UsersView配额列真实数据加载
- 修复Vite base配置为/admin/
- 添加URL契约测试门

关联: AGENTS.md L389审计发现"

git push origin main
```

**预期产出**:
- ✅ 三级配额页面可正常加载（无404）
- ✅ UsersView配额列显示真实数据
- ✅ Nginx配置恢复标准形态
- ✅ 代码已提交推送

---

### 下一轮执行（需8-10小时）

**目标**: 实现P1功能，完善用量分析能力

**任务**:
1. 添加组织管理菜单入口 (B1)
2. 实现三级用量趋势API (B2)
3. 实现MetricsDashboard组件 (B3)
4. 实现UsageTrendExplorer (B4)

**阻塞条件**: 需要后端用量历史数据表设计确认

---

### 第三轮执行（需6小时）

**目标**: 多角色支持与自动化验证

**任务**:
1. 多角色视图切换 (B5)
2. Maestro自动化流程 (C3)
3. 生产数据验证 (C4)

**阻塞条件**: 需要owner提供测试数据与凭据

---

## 🔐 凭据需求

### 本轮需要

| 凭据 | 用途 | 提供方 |
|------|------|-------|
| admin/Veritrans&9527 | 211环境手动验证 | owner |
| chenb/Chenb123# | 受限视图验证 | owner |
| 211 SSH访问 | 部署与nginx配置 | 已有 |

### 下一轮需要

| 凭据 | 用途 | 提供方 |
|------|------|-------|
| 测试租户数据 | 生产验证 | owner |
| 测试组织/用户数据 | 三级关系验证 | owner |

---

## 📸 验收检查清单

### 阶段A验收（本轮）

- [ ] `GET /api/admin/billing/quotas/{tenant}/summary` 返回200
- [ ] `GET /api/admin/orgs/{id}/quotas` 返回200
- [ ] `GET /api/admin/orgs/{id}/users/quotas` 返回200
- [ ] TenantDetailView「组织与用户配额」标签可加载
- [ ] OrganizationUsersView页面可正常显示
- [ ] UsersView配额列显示真实数据（非「—」占位符）
- [ ] 211环境资产加载无404
- [ ] Nginx配置已移除临时location块
- [ ] 契约测试 `go test ./admin/ -run TestThreeTier` 全绿
- [ ] TypeScript编译 `npx tsc --noEmit` 零错误
- [ ] 代码已提交推送

### 阶段B验收（下一轮）

- [ ] 组织管理菜单可见可点击
- [ ] MetricsDashboard显示8项指标（模型数/请求数/token/缓存率等）
- [ ] UsageTrendExplorer支持租户/组织/用户三级钻取
- [ ] 时间范围选择器工作正常
- [ ] 趋势图数据与后端API一致

### 阶段C验收（第三轮）

- [ ] 用户可切换角色查看不同视图
- [ ] Maestro admin流程通过
- [ ] Maestro chenb流程通过
- [ ] 生产环境真实数据验证完成
- [ ] 利用率百分比显示正确（0-100，非10000）

---

## 🚨 风险与阻塞点

### 风险 #1: 后端用量历史表设计未确定

**影响**: B2-B4任务无法开始

**缓解**: 
1. 先用模拟数据实现前端UI
2. 与后端团队确认表结构与索引策略
3. 预留API版本迁移空间

### 风险 #2: 多角色权限模型不清晰

**影响**: B5任务可能需要重构

**缓解**:
1. 先实现单角色视图切换
2. 权限判断委托给后端
3. 前端只做展示层切换

### 风险 #3: Maestro流程依赖真实数据

**影响**: C3任务需要测试数据支撑

**缓解**:
1. 先手动验证功能完整性
2. 准备数据注入脚本
3. 自动化流程最后补充

---

## 📞 联系与协调

### 需要owner决策的事项

1. **用量历史表设计**: 分区策略、保留周期、聚合粒度
2. **多角色权限模型**: 角色继承、权限边界、切换策略
3. **测试数据准备**: 租户/组织/用户/余额数据集
4. **Vite base配置**: 确认 `/admin/` 是否为最终子路径

### 技术问题升级路径

1. 前端问题 → 本地调试 → 提issue
2. 后端API问题 → 查看 `admin/billing_three_tier.go` → 提PR
3. 部署问题 → 查看 `scripts/deploy-211.sh` → 联系运维

---

## 📚 参考文档

- **主交接文档**: `handoff-three-tier-quota-final-20261206.md`
- **审计发现**: `AGENTS.md` L389（前后端URL契约对拍轮）
- **后端实现**: `admin/billing_three_tier.go`
- **前端API**: `web/src/api/windowQuota.ts`
- **部署脚本**: `scripts/deploy-211.sh`

---

**生成时间**: 2026-12-06 19:30 CST  
**下次更新**: 阶段A完成后  
**状态**: 🟡 待执行
