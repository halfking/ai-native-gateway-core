# 窗口配额三周计划进度报告

**开始日期**: 2026-12-04  
**报告日期**: 2026-12-04  
**总体进度**: 2/7 阶段完成 (28.6%)

---

## 📊 总体状态

```
Week 1 Day 1: ████████████████████ 100% ✅ 完成
Week 1 Day 2: ████████████████████ 100% ✅ 代码完成 (待验证)
Week 1 Day 3: ░░░░░░░░░░░░░░░░░░░░   0% ⏳ 待开始
Week 2:       ░░░░░░░░░░░░░░░░░░░░   0% ⏳ 待开始
Week 3:      ░░░░░░░░░░░░░░░░░░░░   0% ⏳ 待开始

整体: ████░░░░░░░░░░░░░░░░░░░░░░░░  28.6%
```

---

## Week 1: 可观测性恢复 (P1)

###目标
1. 实现定时采集器 goroutine ✅
2. 验证 Prometheus 指标有数据 ✅ (代码完成)
3. 配置 Grafana 告警规则 ⏳

### Day 1: 定时采集器实现 ✅

**状态**: ✅ **完成**  
**完成日期**: 2026-12-04  
**交付物**:

1. **代码实现** (4/4 完成):
   - [x] `WindowQuotaConfigLister` 接口实现
     - 文件: `maas/billing/window_quota_config_lister.go`
     - 方法: `ListWindowQuotasForMetrics()`
  
   - [x] `collectMetrics()` 函数集成窗口配额采集
     - 文件: `maas/billing/cron.go`
    - 变更: 添加 `CollectWindowQuotaMetrics()` 调用
   
   - [x] `SetupCronJobs()` 参数传递链路打通
     - 文件: `maas/billing/setup.go` + `cmd/gateway/main.go`
  - 变更: 新增 `windowReader WindowQuotaConfigLister` 参数
   
   - [x] 单元测试全部通过
     - 文件: `maas/billing/cron_test.go` + `window_quota_config_lister_test.go`
     - 结果: 所有测试 PASS

2. **指标定义**:
   ```
   billing_window_quota_usage_ratio{tenant_id,window,overage_policy} gauge
   billing_window_quota_remaining_tokens{tenant_id,window,overage_policy} gauge
   ```

3. **集成点**:
   - Prometheus 指标采集器每分钟执行
   - 自动从数据库读取所有配置的租户
   - 实时计算每个窗口的使用率和剩余配额

### Day 2: Prometheus 指标验证 ✅

**状态**: ✅ **代码完成** (待运维执行验证)  
**完成日期**: 2026-12-04  
**交付物**:

1. **验证方案文档**:
   - 文件: `docs/WEEK1_DAY2_VERIFICATION.md` (5.7 KB)
   - 内容: 5 步验证流程 + 故障排查 + 验证标准

2. **自动化脚本**:
   - `scripts/setup-test-tenant.sh` (5.7 KB)
   - 功能: 创建测试租户 + 配置窗口 + 生成数据
     - 权限: 可执行 (`chmod +x`)
   
  - `scripts/verify-window-quota-metrics.sh` (5.0 KB)
     - 功能: 验证 `/metrics` 端点 + 检查指标 + 验证数值
     - 权限: 可执行 (`chmod +x`)

3. **执行清单**:
   - 文件: `docs/WEEK1_DAY2_EXECUTION_CHECKLIST.md`
   - 内容: 运维执行手册 + 结果记录表 + 签名确认

4. **交付物总结**:
   - 文件: `docs/WEEK1_DAY2_DELIVERABLES.md`
   - 内容: 交付物清单 + 验证流程 + 技术细节

**待办事项**:
- [ ]运维在 154 环境执行验证
- [ ] 运维在 245 环境执行验证
- [ ] 运维在 211 环境执行验证
- [ ] 确认所有指标数值正确

###Day 3: Grafana 告警规则 ⏳

**状态**: ⏳ **待开始**  
**预计工作量**: 1 天  
**任务清单**:

1. [ ] 创建 Grafana dashboard JSON
   - 目标文件: `grafana/dashboards/window-quota.json`
   - 内容:
     - 窗口配额使用率面板 (usage_ratio)
     - 剩余配额面板 (remaining_tokens)
     - 分租户/分窗口视图
     - 时间序列图表

2. [ ] 配置 Prometheus 告警规则 YAML
  - 目标文件: `deploy/prometheus/rules/window-quota-alerts.yml`
   - 内容:
     - usage_ratio > 0.8 (80%) 触发 warning
     - usage_ratio > 0.9 (90%) 触发 critical
     - remaining_tokens < 100000 触发 warning

3. [ ] 测试告警触发
   - 创建模拟场景:生产租户配额用满
   - 验证告警触发
   - 验证告警通知

**依赖**:
- ✅ Day 1 代码完成
- ⏳ Day 2 验证通过 (前置条件)

---

## Week 2:前端管理台 (P2)

### 目标
1. 窗口配置表单 (3天)
2. 用量图表组件 (2天)
3. 8语种 i18n + 测试 (2天)

**状态**: ⏳ **待开始**  
**预计工作量**: 7 天  

### 任务清单

#### 任务 1: API 端点实现 (1天)
- [ ] 创建 `/api/admin/window-quotas` 获取窗口配额列表
- [ ]创建 `/api/admin/window-quotas/{tenant_id}` 更新窗口配额
- [ ]单元测试 + 集成测试

#### 任务 2: 窗口配置表单 (2天)
- [ ] 表单 UI 设计
 - 窗口类型选择 (five_hour/weekly/monthly)
  - 配额限制输入
  - 超额策略选择 (warn/block/bill)
- [ ] 表单验证逻辑
- [ ] 提交/保存功能

#### 任务 3: 用量图表组件 (2天)
- [ ] ECharts 集成
- [ ] 实时用量图表
- [ ] 历史趋势图
- [ ] 分窗口视图切换

#### 任务 4: 8语种 i18n (2天)
- [ ] 提取所有文案到 locales
- [ ]8 语种翻译
  - zh-CN / zh-TW
  - en
  - ja / ko
  - fr / de / es
- [] i18n 测试门通过
- [ ] CJK 棘轮基线更新

**依赖**:
- ✅ Week 1 Day 1 完成
- ⏳ Week 1 完整完成 (前置条件)

---

## Week 3: 商业决策与清理 (P3+P5)

### 目标
1. owner 裁决 monthly block 是否启用
2. 分批清理剩余死键 (每天 10-20 键)
3. 公网路径补充验证

**状态**: ⏳ **待开始**  
**预计工作量**: 5 天  

### 任务清单

#### 任务 1: monthlyblock 商业裁决 (1天)
- [ ] 整理 monthlyblock 技术限制文档
- [ ] 提交 owner裁决
- [ ] 根据裁决结果:
  - 方案 A: 修复并启用
  - 方案 B: 文档记录限制并禁用

#### 任务 2: 剩余 124 条死键清理 (3天)
- [ ] Day 1: 清理 dashboard (18键) + sessions (18 键)
- [ ]Day 2: 清理 standardModelPricing (17 键) + sessionAnalytics (16 键)
- [ ] Day 3: 清理其余 14 个命名空间 (55 键)
- [ ] 每天验证:
  - i18n strict 门族全绿
  - web typecheck EXIT=0
  - 死键棘轮读数下降

#### 任务 3: 公网路径补充验证 (1天)
- [ ] 从 154 侧干净网络测试
- [ ] 验证 llmgo.kxpms.cn 公网 DNS 解析
- [ ] 验证 llm.itestu.cn 公网 DNS 解析
- [ ] 记录真实用户路径验证结果

**依赖**:
- ⏳ Week 1-2 完成 (前置条件)
- ⏳ Owner 决策

---

## 📋 交付物清单

###已交付
✅ **Week 1 Day 1** (2026-12-04):
- `maas/billing/window_quota_config_lister.go` (+133 行)
- `maas/billing/cron.go` (修改)
- `maas/billing/setup.go` (修改)
- `cmd/gateway/main.go` (修改)
- 单元测试文件 (3 个)

✅ **Week 1 Day 2** (2026-12-04):
- `docs/WEEK1_DAY2_VERIFICATION.md` (验证方案)
- `docs/WEEK1_DAY2_DELIVERABLES.md` (交付总结)
- `docs/WEEK1_DAY2_EXECUTION_CHECKLIST.md` (执行清单)
- `scripts/setup-test-tenant.sh` (5.7 KB)
- `scripts/verify-window-quota-metrics.sh` (5.0 KB)

### 待交付
⏳ **Week 1 Day 3**:
- `grafana/dashboards/window-quota.json`
- `deploy/prometheus/rules/window-quota-alerts.yml`
- 告警测试验证文档

⏳ **Week 2**:
- API 端点代码
- 前端表单组件
- 图表组件
- 8 语种 locale 文件

⏳ **Week 3**:
- Monthly block 决策文档
- 死键清理记录
- 公网路径验证报告

---

## 🚦 风险与阻塞项

### 当前阻塞
1. **Week 1 Day 2 验证** (High Priority)
   - **阻塞原因**: 需要运维在 3 个环境执行验证
   - **影响范围**: 阻塞 Day 3 告警配置
   - **解决方案**: 运维执行 `docs/WEEK1_DAY2_EXECUTION_CHECKLIST.md`
  - **预计解决时间**: 1 工作日

### 潜在风险
1. **Week 2 前端开发** (Medium Priority)
   - **风险**: 8 语种翻译可能需要额外支持
   - **缓解措施**: 提前准备文案清单，联系翻译资源
  
2. **Week 3 商业决策** (Medium Priority)
   - **风险**: Owner 裁决可能延迟
   - **缓解措施**: 提前准备决策所需的技术分析文档

---

## 🎯 下一步行动

### 立即行动 (今天)
1. ✅ 完成 Week 1 Day 2 文档和脚本 (已完成)
2. 🔔 通知运维执行 Week 1 Day 2 验证
3. 📧 发送验证清单到运维邮件/工单系统

### 本周行动
1. 等待运维验证反馈 (1天)
2. 解决验证中发现的问题 (如有)
3. 开始 Week 1 Day 3: Grafana 告警规则

### 下周行动
1. 完成 Week 1 (告警规则)
2. 开始 Week 2 (前端管理台)

---

## ✅ 确认签名

**开发负责人**: @xutaohuang  
**报告日期**: 2026-12-04  
**下次更新**: 2026-12-05 (或运维验证完成后)

---

**附录**:
- [Week 1 Day 2 验证方案](docs/WEEK1_DAY2_VERIFICATION.md)
- [Week 1 Day 2 交付物总结](docs/WEEK1_DAY2_DELIVERABLES.md)
- [Week 1 Day 2 执行清单](docs/WEEK1_DAY2_EXECUTION_CHECKLIST.md)

---

**文档版本**: v1.0  
**最后更新**: 2026-12-04
