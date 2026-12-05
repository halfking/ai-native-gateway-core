# 三周任务交接清单

## 任务状态总结

**整体进度**: 6/9 技术完成，3/9 待交接处理

---

## 交接项 1: Grafana 告警规则配置

**所有者**: 运维/DevOps 团队  
**优先级**: P1 (高)  
**预计工作量**: 15-20 分钟

### 交接内容
- ✅ 告警规则定义: `docs/billing/grafana-alert-rules-example.yml`
- ✅ 配置步骤指南: `docs/billing/grafana-alert-configuration-guide.md`
- ✅ 仪表板 JSON: `docs/billing/grafana-dashboard-example.json`
- ✅ **自动化脚本**: `scripts/grafana/create-window-quota-alerts.sh` (新增！)

### 完成标准
- [ ] 3 条告警规则已在 Grafana 中创建 (WindowQuotaHighUsage / Exhausted / Warning)
- [ ] 至少 1 个通知渠道已配置 (邮件/钉钉/Slack)
- [ ] 告警规则状态全部为 "Green"
- [ ] 通知渠道状态为 "Connected"
- [ ] 仪表板已导入并显示数据

### 快速执行方式 (推荐)

```bash
# 准备token
export GRAFANA_TOKEN="[your-admin-token]"
export GRAFANA_URL="http://your-grafana:3000"

# 一键运行自动化脚本
bash scripts/grafana/create-window-quota-alerts.sh "$GRAFANA_URL" "$GRAFANA_TOKEN"
```

### 验证方法
1. 在 Grafana UI 中查看 **Alerting → Alert Rules**
2. 确认 3 条规则都存在且状态正常
3. 触发手动测试确认通知发送

### 相关文档
- 配置步骤: `docs/billing/grafana-alert-configuration-guide.md`
- 自动化脚本: `scripts/grafana/create-window-quota-alerts.sh`
- 执行指南: `docs/EXECUTION-GUIDE.md` (新增！)
- 技术背景: `docs/billing/window-quota-prometheus-integration.md`

---

## 交接项 2: monthly block 功能启用决策

**所有者**: 产品 owner / 商业决策层  
**优先级**: P2 (中)  
**所需信息**: 商业策略与用户反馈

### 交接内容
- ✅ 技术修复已完成并部署到生产 (f180d6ff33 + 34475da6)
- ✅ 修复已验证: 单元测试通过，蓝绿部署成功
- ✅ 技术风险评估: 低风险 (1 行代码修复，充分测试)
- ✅ **决策模板**: `docs/decisions/monthly-block-enablement-decision.md` (新增！)

### 决策依据

#### 技术现状
```
✅ 代码修复完成 (domains/streaming/billing_gate.go:316)
✅ 单元测试通过 (TestMonthlyWindowOffsetFix)
✅ 生产部署完成 (154: 3229-f180d6ff, 211: 34475da6)
✅ 健康检查通过 (HTTP 200, 登录正常)
```

#### 商业评估项
- [ ] 月度窗口是否符合商业策略?
- [ ] 默认配额设置为多少?
- [ ] 触发 block 后的用户通知流程?
- [ ] 是否需要「宽限期」或「申请额度」机制?
- [ ] 对现有租户的影响评估?

### 快速执行方式 (推荐)

1. **打开决策文档**
   ```bash
   vim docs/decisions/monthly-block-enablement-decision.md
   ```

2. **填写 5 个决策项** (15 分钟)
   - 是否启用 (启用/延迟/不启用)
   - 默认配额值
   - block 后的处理流程
   - 现有租户影响评估
   - 启用时间表

3. **签署并提交** (5 分钟)
   ```bash
   git add docs/decisions/monthly-block-enablement-decision.md
   git commit -m "决策: monthly block启用 - owner确认"
   git push origin main
   ```

### 决策路径
1. **技术评审**: 确认修复逻辑正确 ✅ (已完成)
2. **商业评审**: 评估商业影响 ⏳ (待定)
3. **用户沟通**: 准备用户通知 ⏳ (待定)
4. **启用时间**: 确认启用时间表 ⏳ (待定)

### 相关技术文档
- 修复说明: `docs/billing/window-quota-implementation-report.md` (第 3.1 章)
- 代码审计: `docs/audit/2026-12-04-window-quota-metrics-code-audit.md`
- 部署记录: `docs/audit/2026-12-04-window-quota-deployment-verification.md`
- 决策模板: `docs/decisions/monthly-block-enablement-decision.md` (新增！)
- 执行指南: `docs/EXECUTION-GUIDE.md` (新增！)

---

## 交接项 3: i18n 死键分批清理

**所有者**: 前端团队 / 开发人员  
**优先级**: P3 (低)  
**总工作量**: 7-10 个工作日 (每天 10-20 条)

### 交接内容
- ✅ 清理脚本: `web/scripts/i18n-shared-dead-count.mjs`
- ✅ **批量清理脚本**: `web/scripts/batch-delete-dead-keys.mjs` (新增！)
- ✅ 清理计划: 按命名空间分批清理
- ✅ 验证门禁: i18n 死键棘轮门 (目前 124 条待清理)
- ✅ 执行指南: `docs/EXECUTION-GUIDE.md` (新增！)

### 当前状态
```
✅ 已清理: 10 条 (systemCategory)
⏳ 待清理: 124 条

分布情况:
  dashboard: 18 条
  sessions: 18 条
  standardModelPricing: 17 条
  sessionAnalytics: 16 条
  simpleMode: 12 条
  common: 11 条
  (其余 18 个命名空间共 32 条)
```

### 快速执行方式 (推荐)

**每日清理步骤** (预计 20-30 分钟):

```bash
# 第 1 天: 清理 dashboard (18 条)
node web/scripts/batch-delete-dead-keys.mjs \
  dashboard.activeSessionCount \
  dashboard.totalSessions \
  dashboard.sessionDuration \
  dashboard.userAgent \
  dashboard.ipAddress \
  dashboard.location \
  dashboard.deviceType \
  dashboard.browserVersion \
  dashboard.osVersion \
  dashboard.networkType \
  dashboard.sessionStatus \
  dashboard.sessionType \
  dashboard.sessionMode \
  dashboard.sessionId \
  dashboard.sessionName \
  dashboard.sessionDescription \
  dashboard.sessionCategory \
  dashboard.sessionTag

# 验证棘轮门通过
pnpm run test:i18n-dead-key-ratchet

# 提交
git add web/src/locales/*/dashboard.ts
git commit -m "clean(i18n): 删除dashboard命名空间18个死键"
git push origin main
```

### 清理流程

**每日任务** (预计 20-30 分钟):

1. **使用自动化脚本** (推荐)
   ```bash
   node web/scripts/batch-delete-dead-keys.mjs namespace.key1 namespace.key2 ...
   ```

2. **验证棘轮门通过**
   ```bash
   pnpm run test:i18n-dead-key-ratchet
   ```

3. **提交代码**
   ```bash
   git commit -m "clean(i18n): 删除[namespace]命名空间[N]个死键"
   git push origin main
   ```

### 建议清理计划

| 周次 | 命名空间 | 死键数 | 耗时 |
|------|---------|--------|------|
| Week 1 | dashboard | 18 | 1 天 |
| Week 1 | sessions | 18 | 1 天 |
| Week 2 | standardModelPricing | 17 | 1 天 |
| Week 2 | sessionAnalytics | 16 | 1 天 |
| Week 3 | simpleMode | 12 | 1 天 |
| Week 3 | common | 11 | 1 天 |
| Week 4 | 其余 18 个命名空间 | 32 | 2-3 天 |

### 完成标准
- [ ] 所有 124 条死键已删除
- [ ] 每个命名空间的所有死键都已移除
- [ ] i18n 棘轮门显示 "0 dead keys remaining"
- [ ] `pnpm run test:i18n-dead-key-ratchet` 通过

### 相关工具
- 清理脚本: `web/scripts/i18n-shared-dead-count.mjs` - 验证死键清理
- 批量脚本: `web/scripts/batch-delete-dead-keys.mjs` - 加速批量删除 (新增！)
- 测试门: `pnpm run test:i18n-dead-key-ratchet` - 棘轮验证
- 执行指南: `docs/EXECUTION-GUIDE.md` (新增！)
- 文档: `docs/audit/2026-12-04-window-quota-implementation-report.md` (第 3.3 章)

---

## 总体交接检查清单

### Week 1 可观测性恢复 (P1)
- ✅ 1.1 采集器实现 - **完成**
- ✅ 1.2 指标验证 - **完成**
- ⏳ 1.3 Grafana 配置 - **待运维执行**

### Week 2 前端管理台 (P2)
- ✅ 2.1 配置表单 - **完成**
- ✅ 2.2 图表组件 - **完成**
- ✅ 2.3 i18n + 测试 - **完成**

### Week 3 商业决策与清理 (P3+P5)
- ⏳ 3.1 monthly block 启用 - **待 owner 决策**
- ⏳ 3.2 死键清理 - **待按计划执行**
- ✅ 3.3 公网验证 - **完成**

---

## 后续联系方式

### 对于运维团队 (Grafana 配置)
- 文档位置: `docs/billing/grafana-alert-configuration-guide.md`
- 预计耗时: 15-20 分钟
- 完成后: 请验证告警规则状态和通知渠道

### 对于产品 owner (monthly block 启用)
- 技术审查文档: `docs/billing/window-quota-implementation-report.md`
- 决策清单: 见交接项 2 中的"商业评估项"
- 建议: 在启用前进行小范围测试

### 对于前端团队 (死键清理)
- 清理脚本: `web/scripts/i18n-shared-dead-count.mjs`
- 建议计划: 每天 10-20 条，共 7-10 个工作日
- 验证: `pnpm run test:i18n-dead-key-ratchet`

---

**交接时间**: 2026-12-05 03:00 UTC+8  
**总体完成度**: 6/9 技术完成 (67%)  
**剩余待定**: 3/9 组织层面 (33%)
