# Token Plan Window Quota 三周执行计划

**生成时间**: 2026-12-04  
**基线**: 8c2cc4bf84 (L331 轮)  
**目标**: 完成窗口配额可观测性恢复 + 前端管理台 + 遗留清理

---

## 现状审计（实测）

### ✓ 已交付（L310 轮）
1. **窗口配额数据面闸门** (`domains/streaming/billing_gate.go`)
   - `applyWindowQuotaGate` 实现 five_hour/weekly/monthly 三窗口判定
   - 超额策略：bill（计费）/ warn（警告）/ block（阻断）
   - 已知限制：monthly block 不生效（待 owner 裁决是否启用）

2. **Prometheus 指标定义** (`maas/billing/metrics.go`)
   - `billing_window_quota_usage_ratio{tenant_id,window,overage_policy}` - 使用率
   - `billing_window_quota_remaining_tokens{tenant_id,window,overage_policy}` - 剩余量
   - `ObserveWindowQuotaUsage()` 函数可用
   - `CollectWindowQuotaMetrics()` 采集器函数已实现（line 348-382）

3. **单元测试全绿**
   - `maas/billing/window_quota_metrics_test.go` - 3个测试 PASS
   - 验证：nil manager / 空配置 / 正常采集

### ✗ 缺口（本计划交付）

#### Gap 1: 定时采集器未装配 ⚠️ **P0 阻塞**
**现象**: `cron.go:277-311` 的 `collectMetrics()` 只调用月度配额和增值包采集，**不采集窗口配额**

**证据**:
```go
// cron.go line 277-311
func collectMetrics(lister TenantLister, quotaManager QuotaManager, packManager PackManager) {
    // 只有 CollectQuotaMetrics 和 CollectPackMetrics
    // 缺少 CollectWindowQuotaMetrics ❌
}
```

**影响**: Prometheus 中 `billing_window_quota_*` 两个指标**无数据** → Grafana 告警规则无法工作

**修复工作量**: 1 天（需实现配置查询接口 + 集成到 cron）

#### Gap 2: Grafana 告警规则缺失
**现状**: 仓内无 Grafana 配置文件

**需求**: 至少 3 条规则
1. 窗口配额使用率 >80% 警告
2. 窗口配额使用率 >95% 严重告警
3. 窗口配额指标缺失（absent）告警

**工作量**: 0.5 天（配置文件 + 文档）

#### Gap 3: 前端管理台缺失
**现状**: 
- `web/` 下搜索 `window_quota` / `WindowQuota` 无匹配
- 系统配置页面无窗口配额配置表单
- 无用量图表组件

**需求**:
1. 配置表单：三窗口的 limit_credits + overage_policy
2. 用量图表：实时显示使用率和剩余量
3. 8 语种 i18n（zh-CN/zh-TW/en/ja/ko/fr/de/es）

**工作量**: 7 天（API 2 天 + 前端 3 天 + i18n 2 天）

#### Gap 4: 遗留待裁决项
1. monthly block 是否启用（owner 决策）
2. 剩余 124 条共有死键删除（上游车道，见 L331 ⑤①）
3. 公网路径验证已完成（L331 ④ 收口）

---

## Week 1: 可观测性恢复（P1）

### 🎯 目标
让 Prometheus 指标有数据，Grafana 告警规则可工作

---

### Day 1: 装配定时采集器（P0）

#### 任务清单
1. **实现窗口配额配置查询接口**
   - 文件：`maas/billing/config_lister.go`（新增）
   - 接口定义：
     ```go
     type WindowQuotaConfigLister interface {
         ListTenantWindowConfigs(ctx context.Context) ([]TenantWindowSpec, error)
     }
     ```
   - 实现：查询 `billing_configs` 表，提取 `engine_config->window_quotas` 字段

2. **集成到 cron.go**
   - 修改 `collectMetrics()` 函数
   - 添加窗口配额采集逻辑：
     ```go
     // 采集窗口配额指标
     if lister != nil && windowReader != nil {
         if configLister, ok := lister.(WindowQuotaConfigLister); ok {
             tenantWindows, err := configLister.ListTenantWindowConfigs(ctx)
             if err != nil {
                 slog.Warn("billing metrics: failed to list window configs", "error", err)
             } else {
                 CollectWindowQuotaMetrics(ctx, windowReader, tenantWindows)
             }
         }
     }
     ```

3. **更新 SetupCronJobs 签名**
   - 添加 `windowReader WindowQuotaReader` 参数
   - 传递给 `run()` 和 `collectMetrics()`

#### 验证标准
```bash
# 1. 编译通过
go build ./maas/billing/

# 2. 单元测试通过
go test ./maas/billing/ -v -run Cron

# 3. 集成测试（本地或测试环境）
# 启动服务，观察日志每分钟输出采集信息
# 预期日志：
# [INFO] billing cron: collecting window quota metrics for 3 tenants
```

#### 输出产物
- `maas/billing/config_lister.go`（新增，~80 行）
- `maas/billing/cron.go` 修改（+40 行）
- 单元测试：`config_lister_test.go`（新增，~100 行）

#### 风险
- **低**：现有代码已有类似模式（`CollectQuotaMetrics`）
- **注意**：需处理 nil manager 的情况（fail-safe）
- **注意**：`engine_config` JSONB 字段解析需要正确的结构体 tag

---

### Day 2: 验证 Prometheus 指标有数据

#### 任务清单
1. **配置测试租户**
   - 在 211 或本地环境配置至少 1 个租户的窗口配额
   - SQL 示例：
     ```sql
     UPDATE billing_configs
     SET engine_config = jsonb_set(
         engine_config,
         '{window_quotas}',
         '[
           {"window": "five_hour", "limit_credits": 1000000, "overage_policy": "warn"},
           {"window": "weekly", "limit_credits": 5000000, "overage_policy": "block"}
         ]'::jsonb
     )
     WHERE tenant_id = 'test-tenant';
     ```

2. **触发请求消耗配额**
   - 使用 `test-tenant` 凭据发送至少 100 次请求
   - 预期消耗 ~350k credits（使用率 35%）

3. **验证指标暴露**
   - 访问 `/metrics` 端点
   - 预期输出：
     ```
     billing_window_quota_usage_ratio{tenant_id="test-tenant",window="five_hour",overage_policy="warn"} 0.35
     billing_window_quota_remaining_tokens{tenant_id="test-tenant",window="five_hour",overage_policy="warn"} 650000
     ```

#### 验证标准
```bash
# 1. 指标存在
curl -s http://localhost:8080/metrics | grep billing_window_quota
# 预期：至少 2 个指标 × 2 个窗口 = 4 行输出

# 2. 数值合理
# usage_ratio 应在 0.0-1.0 之间
# remaining_tokens 应 >= 0

# 3. 标签正确
# tenant_id 应匹配配置的租户
# window 应为 five_hour/weekly/monthly 之一
# overage_policy 应为 bill/warn/block 之一
```

#### 输出产物
- 验证报告：`docs/audit/window-quota-metrics-verification.md`
- 包含：测试时间、配置快照、指标截图、数值验证

#### 风险
- **中**：可能需要调整 `WindowPeriod()` 计算逻辑
  - five_hour 是固定栅格（0/5/10/15/20）还是滚动窗口？
  - 当前实现见 L310 交付，需复查
- **缓解**：先用固定栅格验证，滚动窗口留 P2

---

### Day 3: 配置 Grafana 告警规则

#### 任务清单
1. **创建 Grafana Dashboard JSON**
   - 文件：`docs/grafana/window_quota_dashboard.json`
   - 包含面板：
     - 使用率趋势图（折线图，按窗口类型分组）
     - 剩余量柱状图（按租户和窗口）
     - 当前状态表格（tenant_id, window, usage%, remaining, policy）

2. **创建 Prometheus Alert Rules**
   - 文件：`docs/prometheus/window_quota_alerts.yml`
   - 规则 1: **WindowQuotaUsageHigh**
     ```yaml
     - alert: WindowQuotaUsageHigh
       expr: billing_window_quota_usage_ratio > 0.8
       for: 5m
       labels:
         severity: warning
       annotations:
         summary: "租户 {{ $labels.tenant_id }} 窗口 {{ $labels.window }} 配额使用率超过 80%"
         description: "当前使用率: {{ $value | humanizePercentage }}"
     ```
   - 规则 2: **WindowQuotaUsageCritical**（>95%，severity: critical）
   - 规则 3: **WindowQuotaMetricsMissing**（absent for 5m）

3. **测试告警触发**
   - 人工消耗配额至 85% 验证 warning 告警
   - 停止采集器（kill cron goroutine）验证 absent 告警

#### 验证标准
- Grafana UI 中能看到 3 条告警规则且状态正常（Inactive 或 Pending）
- 手动触发条件后告警变为 Firing
- 告警消息包含正确的租户 ID 和窗口类型
- 告警恢复（使用率降至 75%）后自动变回 Inactive

#### 输出产物
- `docs/grafana/window_quota_dashboard.json`（~500 行）
- `docs/prometheus/window_quota_alerts.yml`（~100 行）
- 告警测试报告：`docs/audit/window-quota-alerts-test.md`

#### 风险
- **高**：Grafana/Prometheus 可能不在本仓控制范围
  - **缓解**：提前与运维确认部署流程和权限
  - **降级方案**：只提交配置文件和部署文档，实际部署由运维执行

---

## Week 2: 前端管理台（P2）

### 🎯 目标
提供用户友好的窗口配额配置和监控界面

---

### Day 4-6: 窗口配置表单（3 天）

#### Day 4: API 层实现

**任务清单**:
1. **定义请求/响应结构体**
   - 文件：`admin/window_quota_types.go`（新增）
   - 结构体：
     ```go
     type WindowQuotaConfigRequest struct {
         Windows []WindowQuotaSpec `json:"windows"`
     }
     
     type WindowQuotaSpec struct {
         Window         string `json:"window"`          // "five_hour" | "weekly" | "monthly"
         LimitCredits   int64  `json:"limit_credits"`   // > 0
         OveragePolicy  string `json:"overage_policy"`  // "bill" | "warn" | "block"
     }
     
     type WindowQuotaConfigResponse struct {
         TenantID string              `json:"tenant_id"`
         Windows  []WindowQuotaSpec   `json:"windows"`
     }
     ```

2. **实现 API 端点**
   - 文件：`admin/window_quota_handlers.go`（新增）
   - 端点 1: `GET /api/admin/tenants/{code}/window-quotas`
     - 读取 `billing_configs.engine_config->window_quotas`
     - 返回当前配置
   - 端点 2: `PUT /api/admin/tenants/{code}/window-quotas`
     - 验证：window 值合法、limit_credits > 0、overage_policy 合法
     - 更新 `engine_config` JSONB 字段
     - 触发配置缓存失效

3. **单元测试**
   - 文件：`admin/window_quota_handlers_test.go`（新增）
   - 场景：
     - GET 空配置返回空数组
     - PUT 合法配置成功
     - PUT 非法配置返回 400
     - PUT 不存在的租户返回 404

**验证标准**:
```bash
go test ./admin/... -v -run WindowQuota
# 预期：至少 8 个测试 PASS

# 手动测试
curl -X GET http://localhost:8080/api/admin/tenants/test-tenant/window-quotas
curl -X PUT http://localhost:8080/api/admin/tenants/test-tenant/window-quotas \
  -H "Content-Type: application/json" \
  -d '{"windows": [{"window": "five_hour", "limit_credits": 1000000, "overage_policy": "warn"}]}'
```

**输出产物**:
- `admin/window_quota_types.go`（~60 行）
- `admin/window_quota_handlers.go`（~200 行）
- `admin/window_quota_handlers_test.go`（~250 行）
- `admin/routing.go` 修改（+2 行路由注册）

---

#### Day 5: 前端组件实现

**任务清单**:
1. **创建配置表单组件**
   - 文件：`web/src/views/billing/WindowQuotaConfig.vue`（新增）
   - 布局：
     ```
     ┌─────────────────────────────────────┐
     │ 窗口配额管理                          │
     ├─────────────────────────────────────┤
     │ ☐ 5小时窗口                          │
     │   配额上限: [1000000] credits       │
     │   超额策略: [警告 ▼]                 │
     ├─────────────────────────────────────┤
     │ ☐ 周窗口                             │
     │   配额上限: [      ] credits        │
     │   超额策略: [阻断 ▼]                 │
     ├─────────────────────────────────────┤
     │ ☐ 月窗口                             │
     │   ...                               │
     ├─────────────────────────────────────┤
     │        [取消]  [保存配置]            │
     └─────────────────────────────────────┘
     ```

2. **实现表单逻辑**
   - 状态管理：
     ```typescript
     const windowConfigs = ref<WindowQuotaSpec[]>([]);
     const enabledWindows = ref<Set<string>>(new Set());
     
     const loadConfig = async () => {
       const res = await api.get(`/api/admin/tenants/${tenantCode}/window-quotas`);
       windowConfigs.value = res.data.windows;
       enabledWindows.value = new Set(res.data.windows.map(w => w.window));
     };
     
     const saveConfig = async () => {
       const payload = {
         windows: Array.from(enabledWindows.value).map(window => {
           const existing = windowConfigs.value.find(w => w.window === window);
           return existing || { window, limit_credits: 0, overage_policy: 'warn' };
         })
       };
       await api.put(`/api/admin/tenants/${tenantCode}/window-quotas`, payload);
     };
     ```

3. **表单验证**
   - 规则：
     - 启用的窗口必须填写 limit_credits
     - limit_credits 必须 > 0
     - overage_policy 必须从下拉选择

**验证标准**:
```bash
npm run dev
# 访问 http://localhost:5173/admin/billing/window-quota?tenant=test-tenant
# 验证：
# 1. 表单显示正确
# 2. 能加载现有配置
# 3. 能保存新配置
# 4. 验证规则生效（提交空值报错）
```

**输出产物**:
- `web/src/views/billing/WindowQuotaConfig.vue`（~300 行）
- `web/src/api/billing.ts` 修改（+20 行，添加 API 调用）

---

#### Day 6: 集成到系统配置页

**任务清单**:
1. **添加导航菜单项**
   - 文件：`web/src/router/admin.ts` 修改
   - 添加路由：
     ```typescript
     {
       path: 'window-quota',
       name: 'WindowQuotaConfig',
       component: () => import('@/views/billing/WindowQuotaConfig.vue'),
       meta: { title: 'windowQuota.title' }
     }
     ```

2. **集成到系统配置页面**
   - 文件：`web/src/views/admin/SystemConfigView.vue` 修改
   - 添加 Tab：
     ```vue
     <el-tab-pane :label="t('windowQuota.title')" name="window-quota">
       <WindowQuotaConfig />
     </el-tab-pane>
     ```

3. **测试完整流程**
   - 从系统配置页导航到窗口配额 tab
   - 配置 five_hour 窗口
   - 保存后刷新页面验证持久化
   - 切换租户验证隔离性

**验证标准**:
- 从系统配置页能正常访问窗口配额配置
- 多租户配置互不干扰
- 浏览器控制台无错误

**输出产物**:
- `web/src/router/admin.ts` 修改（+10 行）
- `web/src/views/admin/SystemConfigView.vue` 修改（+5 行）

---

### Day 7-8: 用量图表组件（2 天）

#### Day 7: 后端用量接口

**任务清单**:
1. **实现用量查询端点**
   - 文件：`admin/window_quota_usage_handler.go`（新增）
   - 端点：`GET /api/admin/tenants/{code}/window-quotas/usage`
   - 返回结构：
     ```go
     type WindowQuotaUsageResponse struct {
         Windows map[string]WindowUsageDetail `json:"windows"`
     }
     
     type WindowUsageDetail struct {
         Used   int64   `json:"used"`
         Limit  int64   `json:"limit"`
         Ratio  float64 `json:"ratio"`
         Policy string  `json:"policy"`
     }
     ```

2. **实现查询逻辑**
   - 从 `WindowQuotaReader.GetWindowUsage()` 获取当前窗口用量
   - 从 `billing_configs.engine_config` 获取限额配置
   - 计算使用率

3. **单元测试**
   - 场景：
     - 未配置窗口返回空 map
     - 已配置窗口返回正确用量
     - 超额情况 ratio 截断为 1.0

**验证标准**:
```bash
go test ./admin/... -v -run WindowQuotaUsage

curl -s http://localhost:8080/api/admin/tenants/test-tenant/window-quotas/usage | jq
# 预期输出：
# {
#   "windows": {
#     "five_hour": {"used": 350000, "limit": 1000000, "ratio": 0.35, "policy": "warn"}
#   }
# }
```

**输出产物**:
- `admin/window_quota_usage_handler.go`（~120 行）
- `admin/window_quota_usage_handler_test.go`（~150 行）

---

#### Day 8: 前端图表组件

**任务清单**:
1. **创建图表组件**
   - 文件：`web/src/components/billing/WindowQuotaChart.vue`（新增）
   - 使用 ECharts 或现有图表库（检查项目依赖）
   - 显示：
     - 进度条（使用率百分比）
     - 数值显示（已用/总量，格式化为 K/M）
     - 颜色编码：
       - <70% 绿色 (#67C23A)
       - 70-90% 黄色 (#E6A23C)
       - >90% 红色 (#F56C6C)

2. **实现自动刷新**
   - 使用 `setInterval` 每 30 秒刷新一次
   - 组件销毁时清理定时器

3. **集成到配置页**
   - 在 `WindowQuotaConfig.vue` 中引入图表组件
   - 布局：配置表单在左（60% 宽度），实时用量图表在右（40% 宽度）

**验证标准**:
```bash
npm run dev
# 验证：
# 1. 图表实时更新（触发请求后 30 秒内刷新）
# 2. 颜色编码正确（手动修改数据验证）
# 3. 鼠标悬停显示详细数值
# 4. 组件卸载时无内存泄漏（DevTools Profiler 验证）
```

**输出产物**:
- `web/src/components/billing/WindowQuotaChart.vue`（~250 行）
- `web/src/views/billing/WindowQuotaConfig.vue` 修改（+30 行，集成图表）

---

### Day 9-10: 8 语种 i18n + 测试（2 天）

#### Day 9: i18n 键定义

**任务清单**:
1. **添加新键到 8 个语种文件**
   - 文件：`web/src/locales/{zh-CN,zh-TW,en,ja,ko,fr,de,es}/settings.ts`
   - 键空间：`windowQuota.*`（约 20 个键）
   - 参考结构：
     ```typescript
     windowQuota: {
       title: '窗口配额管理',
       description: '配置租户在不同时间窗口的配额限制',
       fiveHour: '5小时窗口',
       weekly: '周窗口',
       monthly: '月窗口',
       limitCredits: '配额上限',
       limitCreditsPlaceholder: '请输入配额上限（credits）',
       overagePolicy: '超额策略',
       overagePolicyBill: '继续计费',
       overagePolicyWarn: '警告提示',
       overagePolicyBlock: '阻断请求',
       currentUsage: '当前用量',
       usageRatio: '使用率',
       remaining: '剩余配额',
       enableWindow: '启用此窗口',
       saveSuccess: '保存成功',
       saveFailed: '保存失败',
       loadFailed: '加载配置失败',
       chartTitle: '窗口配额使用情况',
       noDataHint: '暂无数据，请先配置窗口配额'
     }
     ```

2. **翻译质量保证**
   - zh-TW: 繁体中文（註冊 → 注册、設定 → 設定）
   - en: 英语（Window Quota Management）
   - ja: 日语（ウィンドウクォータ管理）
   - ko: 韩语（윈도우 할당량 관리）
   - fr: 法语（Gestion des quotas de fenêtre）**注意撇号转义**
   - de: 德语（Fensterkontingent-Verwaltung）
   - es: 西班牙语（Gestión de cuotas de ventana）

3. **运行 i18n 质量门**
   ```bash
   npm run test:i18n
   # 预期：parity / localeKeyParity / localePlaceholderParity 全 PASS
   ```

**验证标准**:
- 8 语种键完整性 100%（无 missing/extra keys）
- 占位符一致性检查通过（`{var}` 在所有语种都存在）
- CJK 棘轮上调：4461 → 4481（+20 键）

**输出产物**:
- 8 个 `settings.ts` 文件修改（每个 +20 行）
- `web/scripts/i18n-cjk-baseline.json` 更新（4461→4481，附原因说明）

---

#### Day 10: E2E 测试

**任务清单**:
1. **编写 E2E 测试场景**
   - 文件：`web/tests/e2e/window-quota.spec.ts`（新增）
   - 场景：
     ```typescript
     describe('Window Quota Management', () => {
       test('should load and display config form', async ({ page }) => {
         await page.goto('/admin/system-config?tab=window-quota');
         await expect(page.locator('text=窗口配额管理')).toBeVisible();
       });
       
       test('should save five_hour config', async ({ page }) => {
         await page.goto('/admin/system-config?tab=window-quota');
         await page.check('input[name="enable-five_hour"]');
         await page.fill('input[name="limit-five_hour"]', '1000000');
         await page.selectOption('select[name="policy-five_hour"]', 'warn');
         await page.click('button:has-text("保存配置")');
         await expect(page.locator('text=保存成功')).toBeVisible();
       });
       
       test('should persist config after refresh', async ({ page }) => {
         // 保存配置 → 刷新页面 → 验证配置仍然存在
       });
       
       test('should display usage chart', async ({ page }) => {
         // 验证图表显示且数值正确
       });
       
       test('should support language switching', async ({ page }) => {
         // 切换语言 → 验证所有文本正确翻译
       });
     });
     ```

2. **运行测试**
   ```bash
   npm run test:e2e -- --spec window-quota
   # 预期：至少 5 个测试场景全部 PASS
   ```

3. **TypeScript 类型检查**
   ```bash
   npm run type-check
   # 预期：EXIT=0，无类型错误
   ```

**验证标准**:
- E2E 测试覆盖所有主要用户流程
- 至少覆盖 zh-CN 和 en 两种语言
- 测试稳定性：连续运行 3 次全部通过

**输出产物**:
- `web/tests/e2e/window-quota.spec.ts`（~200 行）
- 测试报告（截图 + 日志）

---

## Week 3: 商业决策与清理（P3+P5）

### 🎯 目标
解决遗留的商业决策和代码清理工作

---

### Day 11: owner 裁决 monthly block 是否启用

#### 任务清单
1. **准备决策材料**
   - 文件：`docs/decisions/monthly-block-decision.md`（新增）
   - 包含：
     - **现状**：monthly 窗口判定逻辑已实现，block 策略未生效
     - **技术可行性**：修复成本低（~1 天），无技术风险
     - **业务影响**：
       - 启用：月度超额租户被阻断（可能导致投诉）
       - 不启用：超额租户继续消耗资源（成本风险）
     - **替代方案**：
       - 方案 A：只启用 warn 策略（告警但不阻断）
       - 方案 B：启用 block 但设置更高的缓冲（如 110%）
       - 方案 C：延后决策，待业务数据积累后再定
     - **建议**：先启用 warn，观察 1 个月后再决定是否启用 block

2. **提交决策请求**
   - 通过 owner 沟通渠道（钉钉/邮件/JIRA）提交决策请求
   - 附上决策文档链接

3. **等待裁决（1-3 天）**
   - 跟踪决策状态
   - 如有疑问及时补充材料

4. **执行裁决结果**
   - **若启用**：修复 `domains/streaming/billing_gate.go` 中的 monthly block 逻辑
     - 添加单元测试覆盖 monthly block 场景
     - 更新文档说明 monthly block 已启用
   - **若禁用**：在代码注释中明确标注
     - `// ★ 2026-12-XX: monthly block 按 owner 决策永久禁用（原因：XXX）`
     - 添加单元测试验证 monthly 窗口不触发 block

**验证标准**:
- 决策文档已提交且得到明确回复（启用/禁用/延后）
- 若启用：单元测试覆盖 monthly block 场景且 PASS
- 若禁用：代码注释更新，测试验证 block 确实不触发

**输出产物**:
- `docs/decisions/monthly-block-decision.md`（~500 字）
- 可能的代码修改（取决于裁决结果）

---

### Day 12-14: 分批清理剩余死键（每天 40 键）

#### 背景
L331 轮登记"剩余 124 条共有死键属上游车道"，分布：
- dashboard 18 键
- sessions 18 键
- standardModelPricing 17 键
- sessionAnalytics 16 键
- simpleMode 12 键
- common 11 键
- 其余 32 键（18 个小命名空间）

#### Day 12: 清理第一批（40 键）

**任务清单**:
1. **确认死键（零消费者）**
   ```bash
   # 对每个键验证零消费者
   grep -r "dashboard\.someKey" web/src --exclude-dir=locales
   # 预期：0 匹配
   ```

2. **删除 8 语种对应键**
   - 命名空间：dashboard (18) + sessions (18) + 其余 (4)
   - 在 8 个 `settings.ts` 中删除整个块或单个键

3. **验证**
   ```bash
   npm run test:i18n
   # 预期：parity 通过

   node web/scripts/i18n-shared-dead-count.mjs
   # 预期：124 → 84
   ```

4. **提交**
   ```bash
   git add web/src/locales/*/settings.ts
   git commit -m "i18n: 删除 dashboard/sessions 命名空间死键 40 条（零消费者，L331 ⑤① 遗留）"
   ```

**验证标准**:
- 删除前每个键都 grep 确认零消费者
- 删除后 parity 测试通过
- 棘轮读数正确：124 → 84

---

#### Day 13: 清理第二批（40 键）

**任务清单**:
- 命名空间：standardModelPricing (17) + sessionAnalytics (16) + 其余 (7)
- 流程同 Day 12
- 验证：棘轮 84 → 44

---

#### Day 14: 清理第三批（44 键，全部剩余）

**任务清单**:
- 命名空间：simpleMode (12) + common (11) + 其余 (21)
- 流程同 Day 12
- 验证：棘轮 44 → 0 ✓

**最终验证**:
```bash
# 1. 死键计数归零
node web/scripts/i18n-shared-dead-count.mjs
# 预期输出：0 dead keys found

# 2. 质量门全绿
npm run test:i18n
# 预期：EXIT=0，所有 parity 测试通过

# 3. 类型检查通过
npm run type-check
# 预期：EXIT=0
```

**输出产物**:
- 3 笔提交（每天一笔）
- 最终：8 × 124 = 992 行删除
- 文档更新：在 L332 台账块中记录"124 条死键已全部清理"

---

### Day 15: 公网路径补充验证（可选）

#### 背景
L331 ④ 已完成基本验证：
- 154 侧 DNS 查询 → 245 公网 IP (8.136.114.245)
- 双域名 (llmgo.kxpms.cn / llm.itestu.cn) → 200
- 版本身份一致

#### 任务清单
1. **从真实外网验证**（如果 owner 要求）
   - 使用非内网机器（如手机热点、公网 VPS）
   - 验证点：
     ```bash
     # 1. DNS 解析
     nslookup llmgo.kxpms.cn 8.8.8.8
     # 预期：8.136.114.245
     
     # 2. HTTPS 访问
     curl -v https://llmgo.kxpms.cn/healthz
     # 预期：HTTP 200, ready=true
     
     # 3. 证书有效性
     echo | openssl s_client -connect llmgo.kxpms.cn:443 2>&1 | grep -A 2 "Verify return code"
     # 预期：Verify return code: 0 (ok)
     
     # 4. 版本一致性
     curl -s https://llmgo.kxpms.cn/version | jq .version
     # 预期：与 L331 轮部署版本一致
     ```

2. **文档化验证结果**
   - 更新 `docs/audit/network-verification.md`
   - 包含：测试时间、测试源 IP、响应时间、证书有效期

**验证标准**:
- 至少 2 个独立公网 IP 的验证结果
- 响应时间 <500ms
- 证书有效期 >30 天
- 版本身份与 L331 轮一致

**输出产物**:
- `docs/audit/network-verification.md` 更新
- 可能的截图或日志

**风险**:
- 低：L331 已验证基本路径可达
- 本任务属锦上添花，非阻塞

---

## 完成标准（Completion Checklist）

### Week 1: 可观测性恢复（P1）

#### 必达标准
- [ ] `cron.go` 中 `CollectWindowQuotaMetrics` 被调用
  - **验证方法**：代码审查 + 单元测试通过
- [ ] `/metrics` 端点输出 `billing_window_quota_*` 指标
  - **验证方法**：`curl /metrics | grep billing_window_quota`
  - **预期**：至少 2 个租户 × 2 个窗口 = 4 组数据点
- [ ] Grafana 配置文件存在且格式正确
  - **验证方法**：JSON/YAML lint 通过
- [ ] 至少 1 条告警规则能在手动触发条件后 Firing
  - **验证方法**：Grafana UI 显示 Firing 状态

#### 可选标准
- [ ] Prometheus Alert Rules 已部署到生产环境（取决于运维配合）
- [ ] Grafana Dashboard 已部署到生产环境（取决于运维配合）

---

### Week 2: 前端管理台（P2）

#### 必达标准
- [ ] 窗口配额配置 API 端点存在且单元测试通过
  - **验证方法**：`go test ./admin/... -v -run WindowQuota`
  - **预期**：至少 10 个测试 PASS
- [ ] 前端配置表单能正确保存和读取
  - **验证方法**：E2E 测试通过 + 手动验证
- [ ] 用量图表组件能实时刷新
  - **验证方法**：浏览器 DevTools Network 验证 30 秒刷新一次
- [ ] 8 语种 i18n 键完整性 100%
  - **验证方法**：`npm run test:i18n` EXIT=0
- [ ] CJK 棘轮上调至 4481
  - **验证方法**：`i18n-cjk-baseline.json` 实测值为 4481

#### 质量标准
- [ ] `vue-tsc --noEmit` EXIT=0（零类型错误）
- [ ] E2E 测试至少 5 个场景 PASS
- [ ] 覆盖至少 zh-CN 和 en 两种语言

---

### Week 3: 商业决策与清理（P3+P5）

#### 必达标准
- [ ] monthly block 决策文档已提交且有明确回复
  - **验证方法**：文档存在 + 回复邮件/记录
- [ ] 死键清理完成，`i18n-shared-dead-count.mjs` 输出 0
  - **验证方法**：运行脚本实测
- [ ] 质量门全绿：parity / dead-key-ratchet / CJK baseline
  - **验证方法**：`npm run test:i18n` EXIT=0

#### 可选标准
- [ ] 公网验证文档更新（如果执行）
- [ ] monthly block 修复（取决于 owner 裁决）

---

## 风险管理

### 高风险项（P0）

#### Risk 1: Grafana/Prometheus 配置部署权限
- **影响**：无法部署告警规则，Week 1 目标未达成
- **概率**：中（30%）
- **缓解措施**：
  - 提前与运维确认部署流程（提前 3 天）
  - 准备详细的部署文档和配置文件
- **降级方案**：
  - 只交付配置文件，实际部署延后
  - 告警规则在开发环境验证通过即可

#### Risk 2: 前端 E2E 测试环境不稳定
- **影响**：测试频繁失败，Week 2 进度延误
- **概率**：中（25%）
- **缓解措施**：
  - 优先保证单元测试和手动验证
  - E2E 测试标记为 `@slow`，不阻塞合并
- **降级方案**：
  - E2E 测试在 CI 中标记为 optional
  - 手动验证通过即可

---

### 中风险项（P1）

#### Risk 3: owner 决策响应时间长
- **影响**：Day 11-15 进度阻塞
- **概率**：低（15%）
- **缓解措施**：
  - 提前 1 周提交决策请求
  - 准备详细的决策材料
- **降级方案**：
  - monthly block 决策延后到下一轮
  - 先完成死键清理工作

#### Risk 4: 窗口配额计算逻辑有误
- **影响**：指标数据不准确，需返工修复
- **概率**：低（10%）
- **缓解措施**：
  - Day 2 进行充分的数值验证
  - 使用已知配额手动验证计算结果
- **降级方案**：
  - 临时禁用窗口配额采集
  - 修复后重新启用

---

### 低风险项（P2）

#### Risk 5: i18n 翻译质量不佳
- **影响**：用户体验不佳，但不阻塞功能
- **概率**：低（5%）
- **缓解措施**：
  - 使用专业翻译工具（如 DeepL）
  - 请母语者审校（如有资源）
- **降级方案**：
  - 先交付 zh-CN/en 两种语言
  - 其余语言后续迭代优化

---

## 时间 Buffer 与里程碑

### 时间分配
- **Week 1**: 3 天计划 + 1 天 buffer = **4 天**
- **Week 2**: 7 天计划 + 2 天 buffer = **9 天**
- **Week 3**: 5 天计划 + 1 天 buffer = **6 天**
- **总计**: 15 天计划 + 4 天 buffer = **19 个工作日**

### 里程碑
- **M1 (Day 3)**: Prometheus 指标有数据 ✓
- **M2 (Day 6)**: 窗口配置 API 可用 ✓
- **M3 (Day 10)**: 前端管理台交付 ✓
- **M4 (Day 14)**: 死键清理完成 ✓
- **M5 (Day 15)**: 全部完成 ✓

---

## 下一步行动

### 立即可开始（T+0）
1. **Week 1 Day 1**: 修改 `cron.go` 装配采集器
   - 文件：`maas/billing/cron.go` + `config_lister.go`
   - 工作量：1 天
   - 阻塞：无

2. **Week 2 Day 4**: 开始设计前端 API 接口
   - 文件：`admin/window_quota_types.go`
   - 工作量：0.5 天
   - 阻塞：无（可与 Week 1 并行）

### 需要等待（T+N）
1. **Grafana 告警规则部署** → 需运维配合（预计 T+3 天）
2. **monthly block 决策** → 需 owner 裁决（预计 T+5 天）

### 建议优先级
1. **P0**: Week 1 可观测性（无数据则告警无意义）
2. **P1**: Week 2 前端管理台（依赖 API 先行）
3. **P2**: Week 3 清理工作（可与 Week 2 并行）

---

## 变更记录
- **2026-12-04**: 初始版本，基于 L331 轮审计结果
  - 现状审计：已交付功能 + 3 个缺口
  - Week 1-3 详细任务清单
  - 完成标准 + 风险管理
