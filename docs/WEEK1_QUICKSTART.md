# 🚀 Week 1 快速开始指南

> **5 分钟快速了解 Week 1 交付物使用方法**

---

## 📌 我是谁？我应该看什么？

### 👨‍💻 开发人员
- **你需要的文件**: Day 1 代码和单元测试
- **路径**: `maas/billing/window_quota_config_lister.go` + 测试文件
- **下一步**: 代码已合入主分支，无需操作

### 🔧 运维人员
- **你需要的文件**: 
  1. `docs/WEEK1_DAY2_EXECUTION_CHECKLIST.md` (验证清单)
  2. `scripts/setup-test-tenant.sh` (创建测试数据)
  3. `scripts/verify-window-quota-metrics.sh` (验证指标)
  4. `docs/WEEK1_DAY3_DEPLOYMENT_GUIDE.md` (Grafana/Prometheus 部署)
- **下一步**: 按照清单执行 3 个环境验证 → 部署监控

### 📊 PM / 业务负责人
- **你需要的文件**:
  1. `docs/WEEK1_COMPLETE_DELIVERY.md` (交付总结)
  2. `docs/THREE_WEEK_PLAN_PROGRESS.md` (三周进度)
- **下一步**: 了解 Week 1 完成情况 → 规划 Week 2

---

## ⚡ 最快开始路径

### 路径 A: 我是运维，要验证指标 (15 分钟)

```bash
#1. 创建测试租户 (3 分钟)
bash scripts/setup-test-tenant.sh 172.16.2.210 postgres llm_gateway

# 2. 等待采集器运行 (2 分钟)
sleep 120

# 3. 验证指标 (2 分钟)
bash scripts/verify-window-quota-metrics.sh http://llmgo.kxpms.cn

# 4. 看到 ✅ 就成功了
```

**详细说明**: `docs/WEEK1_DAY2_EXECUTION_CHECKLIST.md`

---

### 路径 B: 我是运维，要部署监控 (10 分钟)

```bash
# 1. 导入 Grafana Dashboard
# → 登录 Grafana → "+" → Import → 粘贴 grafana/dashboards/window-quota.json

# 2. 部署 Prometheus 告警
promtool check rules deploy/prometheus/rules/window-quota-alerts.yml
# 然后更新 prometheus.yml 添加规则文件路径
curl -X POST http://prometheus:9090/-/reload

# 3. 验证
# → 访问 Grafana 搜索 "Window Quota"
# → 访问 Prometheus 查看 /rules
```

**详细说明**: `docs/WEEK1_DAY3_DEPLOYMENT_GUIDE.md`

---

### 路径 C: 我是 PM，要了解进度 (5 分钟)

**阅读顺序**:
1. `docs/WEEK1_COMPLETE_DELIVERY.md` (1 分钟) - Week 1 整体交付
2. `docs/THREE_WEEK_PLAN_PROGRESS.md` (2 分钟) - 三周计划进度
3. `docs/WEEK1_DAY3_DELIVERY_SUMMARY.md` (2 分钟) - Day 3 详情

**关键数据**:
- 交付物: 21 个 (代码/脚本/配置/文档)
- 完成度: 100% (代码层面)
- 待验证: 运维执行环境验证
- 预计 Week 2 开始时间: 验证完成后

---

## 📂 文件导航

```
llm-gateway-go-cursor/
├── maas/billing/
│   ├── window_quota_config_lister.go     [代码] 核心采集器
│   ├── cron.go       [代码] 定时任务
│   └── metrics.go    [代码] Prometheus 指标
│
├── scripts/
│   ├── setup-test-tenant.sh        [脚本] 创建测试数据
│   ├── verify-window-quota-metrics.sh     [脚本] 验证指标
│   └── verify-simulation.sh        [脚本] 本地演示
│
├── grafana/dashboards/
│   └── window-quota.json    [配置] Grafana Dashboard
│
├── prometheus/rules/
│   └── window-quota-alerts.yml     [配置] 告警规则
│
└── docs/
    ├── WEEK1_DAY2_EXECUTION_CHECKLIST.md [文档] ⭐ 运维验证清单
    ├── WEEK1_DAY3_DEPLOYMENT_GUIDE.md    [文档] ⭐ Grafana/Prometheus 部署
    ├── WEEK1_COMPLETE_DELIVERY.md         [文档] ⭐ Week 1 交付总结
    ├── THREE_WEEK_PLAN_PROGRESS.md        [文档] 三周计划进度
    └── INDEX.md      [文档] 文档索引
```

---

## 🎯 核心功能

### 1. 定时采集器 (Day 1)
- **功能**: 每分钟采集窗口配额使用率
- **输出**: 3 个 Prometheus 指标
  - `billing_window_quota_usage_ratio` (使用率)
  - `billing_window_quota_remaining_tokens` (剩余配额)
  - `billing_quota_overage_policy` (超额策略)

### 2. 验证脚本 (Day 2)
- **功能**: 自动化验证 /metrics 端点
- **检查项**:
  - 指标是否存在 ✅
  - Label 是否完整 ✅
  - 数值是否合理 ✅

### 3. 监控告警 (Day 3)
- **Grafana**: 6 个面板，实时监控配额
- **Prometheus**: 5 条告警规则
  - Warning: 使用率 > 80%
  - Critical: 使用率> 90%
  - Overage: 超额且 BLOCK

---

## 💡 常见问题

### Q1: 验证失败怎么办？
**A**: 参考 `docs/WEEK1_DAY2_VERIFICATION.md` 第 7节「故障排查」

### Q2: Grafana Dashboard 无数据？
**A**: 检查:
1. Prometheus 是否能采集到指标 (访问 /metrics)
2. Grafana 数据源配置是否正确
3. 是否等待了足够时间 (2 分钟)

### Q3: 告警规则不生效？
**A**: 检查:
1. 规则是否加载成功 (`curl http://prometheus:9090/api/v1/rules`)
2. 告警条件是否满足 (需要持续一段时间)
3. Alertmanager 是否配置正确

###Q4: 我想看完整的技术细节
**A**: 阅读:
- `docs/WINDOW_QUOTA_API_DESIGN.md` (API 设计)
- `docs/WEEK1_DAY1_DELIVERY_SUMMARY.md` (Day 1 详情)
- `docs/WEEK1_DAY2_VERIFICATION.md` (Day 2 详情)
- `docs/WEEK1_DAY3_DEPLOYMENT_GUIDE.md` (Day 3 详情)

---

## 📞 支持

**问题反馈**:
- GitHub Issues
- 工单系统
- 直接联系 @xutaohuang

**紧急联系**:
- 运维值班 (24/7)
- On-call schedule (告警触发)

---

## ✅ 验证清单 (给运维)

```
环境 154:
  [ ] setup-test-tenant.sh 执行成功
  [ ] verify-window-quota-metrics.sh 显示 ✅
  [ ] /metrics 端点显示 billing_window_quota_* 指标

环境 245:
  [ ]setup-test-tenant.sh 执行成功
  [ ] verify-window-quota-metrics.sh 显示 ✅
  [ ] /metrics 端点显示 billing_window_quota_* 指标

环境 211:
  [ ] setup-test-tenant.sh 执行成功
  [ ] verify-window-quota-metrics.sh 显示 ✅
  [ ]/metrics 端点显示 billing_window_quota_* 指标

监控部署:
  [ ] Grafana Dashboard 导入成功
  [ ] Dashboard 显示数据
  [ ] Prometheus 规则加载成功
  [ ]告警测试通过
```

---

## 📅 时间线

```
2026-12-04:
  ✅ Week 1 Day 1 完成 (定时采集器)
  ✅ Week 1 Day 2 完成 (验证脚本)
  ✅ Week 1 Day 3 完成 (Grafana/Prometheus)

2026-12-05~06 (预计):
  ⏳ 运维执行环境验证
  ⏳ Grafana + Prometheus 部署

2026-12-09~ (预计):
  📅 Week 2: 前端管理台开发

2026-12-16~ (预计):
  📅 Week 3: 商业决策与清理
```

---

**最后更新**: 2026-12-04  
**维护人**: xutaohuang  
**版本**: v1.0  

---

**🎉 感谢使用 Week 1 交付物！**

**有问题？** 参考文档目录或联系开发团队。
