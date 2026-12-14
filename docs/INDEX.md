# 📚 窗口配额三周计划文档索引

**项目**: llm-gateway 窗口配额可观测性与管理台  
**时间范围**: Week 1-3  
**最后更新**: 2026-12-04

---

## 🎯 快速导航

### 对于**开发者** 👨‍💻
1. 📖 [Week 1 Day 2 验证方案](WEEK1_DAY2_VERIFICATION.md) - 技术细节和验证流程
2. 🚀 [快速参考指南](WEEK1_DAY2_QUICK_REFERENCE.md) - 命令速查和故障排查
3. 📋 [三周计划进度](THREE_WEEK_PLAN_PROGRESS.md) - 整体进度和下一步行动

### 对于**运维团队** 👷
1. ✅ [执行清单](WEEK1_DAY2_EXECUTION_CHECKLIST.md) - 分步执行指南 + 结果记录
2. 🚀 [快速参考指南](WEEK1_DAY2_QUICK_REFERENCE.md) - 5 分钟快速验证
3. 🐛 [故障排查](#-故障排查文档) - 常见问题解决方案

### 对于**项目经理** 👔
1. 📊 [交付物总结](WEEK1_DAY2_DELIVERABLES.md) - 已交付内容和验证标准
2. 📈 [三周计划进度](THREE_WEEK_PLAN_PROGRESS.md) - 进度报告和风险分析
3. 🎯 [下一步行动](#-关键里程碑) - 时间线和依赖关系

---

## 📂 文档清单

### 核心文档

| 文档 | 文件名 | 页数 | 目标用户 | 状态 |
|------|--------|------|---------|------|
| 验证方案 | `WEEK1_DAY2_VERIFICATION.md` | ~12 页 | 开发者 | ✅ 完成 |
| 执行清单 | `WEEK1_DAY2_EXECUTION_CHECKLIST.md` | ~10 页 | 运维 | ✅ 完成 |
| 交付总结 | `WEEK1_DAY2_DELIVERABLES.md` | ~6 页 | PM | ✅ 完成 |
| 进度报告 | `THREE_WEEK_PLAN_PROGRESS.md` | ~15 页 | 管理层 | ✅ 完成 |
| 快速参考 | `WEEK1_DAY2_QUICK_REFERENCE.md` | ~8 页 | 全员 | ✅ 完成 |

### 自动化脚本

| 脚本 | 文件路径 | 大小 | 功能 | 状态 |
|------|---------|------|------|------|
| 创建测试租户 | `scripts/setup-test-tenant.sh` | 5.7 KB | 自动配置测试环境 | ✅ 完成 |
| 验证指标 | `scripts/verify-window-quota-metrics.sh` | 5.0 KB | 自动验证 Prometheus 指标 | ✅ 完成 |

### 代码实现

| 组件 | 文件路径 | 功能 | 测试状态 |
|------|---------|------|---------|
| 配额列表器 | `maas/billing/window_quota_config_lister.go` | 采集器接口 | ✅ 单测通过 |
| 定时任务 | `maas/billing/cron.go` | 每分钟采集 | ✅ 单测通过 |
|指标定义 | `maas/billing/metrics.go` | Prometheus 指标 | ✅ 单测通过 |
|装配逻辑 | `maas/billing/setup.go` + `cmd/gateway/main.go` | 参数传递 | ✅ 编译通过 |

---

## 📖 文档使用指南

### Scenario 1: 我是**开发者**，想了解技术实现

**阅读顺序**:
1. 📄 [交付物总结](WEEK1_DAY2_DELIVERABLES.md) - 了解整体架构
2. 📖 [验证方案](WEEK1_DAY2_VERIFICATION.md) - 深入技术细节
3. 🔍 查看代码:
   - `maas/billing/window_quota_config_lister.go` (接口实现)
   - `maas/billing/metrics.go` (指标定义)
  - `maas/billing/cron.go` (定时任务)

### Scenario 2: 我是**运维**，需要执行验证

**阅读顺序**:
1. 🚀 [快速参考指南](WEEK1_DAY2_QUICK_REFERENCE.md) - 5 分钟快速了解
2. ✅ [执行清单](WEEK1_DAY2_EXECUTION_CHECKLIST.md) - 逐步执行
3. 🐛 如遇问题，查看 [验证方案 §故障排查](WEEK1_DAY2_VERIFICATION.md#-故障排查)

**执行命令**:
```bash
#1. 创建测试租户
bash scripts/setup-test-tenant.sh 172.16.2.210 postgres llm_gateway

# 2. 等待 2 分钟
sleep 120

# 3. 验证指标
bash scripts/verify-window-quota-metrics.sh http://llmgo.kxpms.cn
```

### Scenario 3:我是**PM**，需要汇报进度

**阅读顺序**:
1. 📈 [三周计划进度](THREE_WEEK_PLAN_PROGRESS.md) - 整体进度概览
2. 📊 [交付物总结](WEEK1_DAY2_DELIVERABLES.md) - Week 1 Day 2 交付清单
3. 📋 检查 [执行清单结果记录](WEEK1_DAY2_EXECUTION_CHECKLIST.md#-结果记录)

**关键数据**:
- **总体进度**: 2/7 阶段完成 (28.6%)
- **Week 1 Day 1**: ✅ 100% 完成
- **Week 1 Day 2**: ✅ 代码完成 (待验证)
- **Week 1 Day3**: ⏳ 待开始

### Scenario 4: 我**遇到问题**，需要排查

**阅读顺序**:
1. 🚀 [快速参考 §故障排查](WEEK1_DAY2_QUICK_REFERENCE.md#-故障排查速查)
2. 📖 [验证方案 §故障排查](WEEK1_DAY2_VERIFICATION.md#-故障排查)
3. 🔧 如仍未解决，查看 [代码实现](#-代码实现)

**常见问题**:
- Q1: 指标未出现在 /metrics → [解决方案](WEEK1_DAY2_QUICK_REFERENCE.md#问题-1-指标未出现在-metrics)
- Q2: /metrics 端点无响应 → [解决方案](WEEK1_DAY2_QUICK_REFERENCE.md#问题-2-metrics-端点无响应)
- Q3: 指标值不合理 →[解决方案](WEEK1_DAY2_QUICK_REFERENCE.md#问题-3-指标值为-0-或不合理)

---

## 🎯 关键里程碑

```
Week 1 Day 1 ━━━━━━━━━━━━━━━━━━━━ ✅ 2026-12-04 (已完成)
  └─ 定时采集器实现 + 单元测试

Week 1 Day 2 ━━━━━━━━━━━━━━━━━━━━ ✅ 2026-12-04 (代码完成)
  ├─ 验证脚本 ✅
  ├─ 验证文档 ✅
  └─ 运维验证 ⏳ (待执行)

Week 1 Day 3 ░░░░░░░░░░░░░░░░░░░░ ⏳ 预计 2026-12-05
  ├─ Grafana dashboard JSON
  └─ Prometheus 告警规则 YAML

Week 2 ░░░░░░░░░░░░░░░░░░░░░░░░░░ ⏳ 预计 2026-12-09~12
  ├─ API 端点实现
  ├─ 前端表单组件
  ├─ 用量图表组件
  └─ 8 语种 i18n

Week 3 ░░░░░░░░░░░░░░░░░░░░░░░░░░ ⏳ 预计 2026-12-16~20
  ├─ monthly block 裁决
  ├─ 124 条死键清理
  └─ 公网路径验证
```

---

## 📊 验证状态矩阵

| 环境 | Step 1<br>创建租户 |Step 2<br>生成数据 | Step 3<br>采集器 | Step 4<br>指标验证 | Step 5<br>数值验证 | 总体 |
|------|-------------------|-------------------|-----------------|-------------------|-------------------|------|
| 154  | ⏳ | ⏳ | ⏳ | ⏳ | ⏳ | ⏳ 待验证 |
| 245  | ⏳ | ⏳ | ⏳ | ⏳ | ⏳ | ⏳ 待验证 |
| 211  | ⏳ | ⏳ | ⏳ | ⏳ | ⏳ | ⏳ 待验证 |

**图例**:
- ✅ 完成
- ⏳ 待执行
- ❌ 失败
- ⚠️ 部分完成

---

## 🔗 外部资源

### Prometheus & Grafana
- [Prometheus 官方文档](https://prometheus.io/docs/)
- [Grafana Dashboard 最佳实践](https://grafana.com/docs/grafana/latest/dashboards/build-dashboards/best-practices/)
- [PromQL 查询语法](https://prometheus.io/docs/prometheus/latest/querying/basics/)

### 项目相关
- [llm-gateway 主仓库](https://codeup.aliyun.com/kaixuan/official-deploy/llm-gateway-go.git)
- [开发指南](./getting-started.md)
- [API 文档](./API.md)

---

## 📝 更新日志

### 2026-12-04
- ✅ 创建 Week 1 Day 2 全套文档 (5 个文档)
- ✅ 创建验证脚本 (2 个脚本)
- ✅ 更新进度报告
- ✅ 创建文档索引

---

## 📞 联系方式

| 角色 | 负责人 | 联系方式 |
|------|-------|---------|
| 开发负责人 | @xutaohuang | GitHub / 内部 IM |
| 运维对接人 | 运维团队 | 工单系统 |
|项目经理 | PM团队 | 邮件 / 会议 |

---

## 🎉 下一步

### 对于**运维**
1. 📋 下载 [执行清单](WEEK1_DAY2_EXECUTION_CHECKLIST.md)
2. 🚀 执行验证 (预计 10 分钟)
3. ✅ 填写结果记录并反馈

### 对于**开发**
1. ⏳ 等待运维验证反馈
2. 🐛 解决验证中发现的问题 (如有)
3. 📅 准备 Week 1 Day 3: Grafana 告警规则

### 对于**PM**
1. 📊 查看 [进度报告](THREE_WEEK_PLAN_PROGRESS.md)
2. 📈 跟踪运维验证进度
3. 📧 向相关方汇报进展

---

**感谢使用本文档！**

如有任何问题或建议，请联系开发团队。

---

**版本**: v1.0  
**最后更新**: 2026-12-04  
**维护人**: @xutaohuang
