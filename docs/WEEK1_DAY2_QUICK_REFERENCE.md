# 🚀 Week 1 Day 2 快速参考指南

**最后更新**: 2026-12-04  
**状态**: ✅ 代码完成，待验证

---

## 📄 核心文档

| 文档 | 用途 | 目标用户 |
|------|------|---------|
| [`WEEK1_DAY2_VERIFICATION.md`](WEEK1_DAY2_VERIFICATION.md) | 完整验证方案 (5 步流程) | 开发者 |
| [`WEEK1_DAY2_EXECUTION_CHECKLIST.md`](WEEK1_DAY2_EXECUTION_CHECKLIST.md) | 运维执行手册 + 结果记录 | 运维团队 |
| [`WEEK1_DAY2_DELIVERABLES.md`](WEEK1_DAY2_DELIVERABLES.md) | 交付物总结 + 技术细节 | 项目经理 |
| [`THREE_WEEK_PLAN_PROGRESS.md`](THREE_WEEK_PLAN_PROGRESS.md) | 三周计划进度报告 | 管理层 |

---

## 🛠️ 快速开始 (5 分钟)

### 1️⃣ 准备阶段 (1 分钟)

```bash
# 克隆最新代码
cd /path/to/llm-gateway
git pull origin main

# 检查脚本是否存在
ls -lh scripts/{setup-test-tenant,verify-window-quota-metrics}.sh
```

### 2️⃣ 执行验证 (3 分钟)

```bash
# Step 1: 创建测试租户和数据
bash scripts/setup-test-tenant.sh 172.16.2.210 postgres llm_gateway

# Step 2: 等待 2 分钟 (采集器运行周期)
sleep 120

# Step 3: 验证指标
bash scripts/verify-window-quota-metrics.sh http://llmgo.kxpms.cn
```

### 3️⃣ 检查结果 (1 分钟)

✅ **验证通过条件**:
```
✅ /metrics 端点可访问
✅ 找到 billing_window_quota 指标
✅ usage_ratio 指标有数据
✅ remaining_tokens 指标有数据
✅ 所有 label 完整 (tenant_id, window, overage_policy)
```

---

## 🔍 核心指标

### 指标 1: 使用率
```
billing_window_quota_usage_ratio{
  tenant_id="metrics-test",
  window="five_hour",
  overage_policy="warn"
} 0.70
```
- **范围**: 0.0 ~ 1.0
- **含义**: 已消耗 70% 的五小时窗口配额

### 指标 2: 剩余配额
```
billing_window_quota_remaining_tokens{
  tenant_id="metrics-test",
  window="five_hour",
  overage_policy="warn"
} 300000
```
- **单位**: tokens
- **含义**: 还剩 300,000 个 tokens

---

## 💻 命令速查

| 任务 | 命令 |
|------|------|
| 检查现有配置 | `psql -h 172.16.2.210 -U postgres -d llm_gateway -c "SELECT tenant_id FROM billing_configs WHERE engine_config->>'window_quotas' IS NOT NULL LIMIT 5"` |
| 创建测试租户 | `bash scripts/setup-test-tenant.sh 172.16.2.210 postgres llm_gateway` |
| 查看指标 | `curl -s http://llmgo.kxpms.cn/metrics \| grep billing_window_quota` |
| 验证指标 | `bash scripts/verify-window-quota-metrics.sh http://llmgo.kxpms.cn` |
| 查看日志 | `tail -f /path/to/gateway.log \| grep billing` |

---

## ❌ 故障排查速查

### 问题 1: 指标未出现在 /metrics

```bash
# 检查 1: 采集器是否运行
grep "billing metrics" /path/to/gateway.log | tail -3

# 检查 2: 数据库有配置吗
psql -h 172.16.2.210 -U postgres -d llm_gateway -c \
  "SELECT COUNT(*) FROM billing_configs WHERE engine_config->>'window_quotas' IS NOT NULL"

# 解决: 运行 setup 脚本
bash scripts/setup-test-tenant.sh 172.16.2.210 postgres llm_gateway

# 再等 2 分钟
sleep 120

# 重新验证
bash scripts/verify-window-quota-metrics.sh http://llmgo.kxpms.cn
```

### 问题 2: /metrics 端点无响应

```bash
# 检查 1: Gateway 是否运行
curl -I http://llmgo.kxpms.cn/healthz

# 检查 2: 检查错误日志
tail -100 /path/to/gateway.log | grep ERROR

# 检查 3: 重启 Gateway (如需要)
systemctl restart gateway
```

### 问题 3: 指标值为 0 或不合理

```bash
# 检查 1: 数据库中有使用量吗
psql -h 172.16.2.210 -U postgres -d llm_gateway -c \
  "SELECT * FROM window_quota_usage WHERE tenant_id='metrics-test'"

# 检查 2: 检查时间范围 (窗口是否包含当前时间)
psql -h 172.16.2.210 -U postgres -d llm_gateway -c \
  "SELECT NOW(), window_start, NOW() - window_start as age FROM window_quota_usage WHERE tenant_id='metrics-test'"

# 解决: 重新生成数据
bash scripts/setup-test-tenant.sh 172.16.2.210 postgres llm_gateway
```

---

## 📊 验证结果模板

```
# 环境: 154
# 执行时间: 2026-12-04 14:30

✅ Phase 1: 创建测试租户 - 成功
  - 租户 ID: metrics-test
  - 配置: five_hour (limit=1000000, policy=warn), weekly (limit=5000000, policy=block)

✅ Phase 2: 等待采集 - 完成
  - 等待时间: 2 分钟
  - 采集器日志: INFO billing cron: starting metrics collection

✅ Phase 3: 验证指标 - 通过
  - usage_ratio{window=five_hour}: 0.70
  - remaining_tokens{window=five_hour}: 300000
  - usage_ratio{window=weekly}: 0.40
  - remaining_tokens{window=weekly}: 3000000

✅ **Week 1 Day 2 验证通过**
```

---

## 🎯 验证通过标准

**必需项** (全部必须通过):
- [ ] `/metrics` 端点可访问
- [ ] `billing_window_quota_usage_ratio` 指标存在
- [ ] `billing_window_quota_remaining_tokens` 指标存在
- [ ] 所有 label 完整 (tenant_id, window, overage_policy)
- [ ] usage_ratio 在 0.0-1.0 范围
- [ ] remaining_tokens 为非负整数
- [ ] 指标值与数据库计算值一致 (误差 < 1%)

**通过条件**: ✅ 所有必需项通过 ⇒ **Week 1 Day 2 验证通过** ⇒ 进入 Day 3

---

## 📞 支持渠道

| 问题类型 | 联系人 | 渠道 |
|---------|-------|------|
| 代码问题 | @xutaohuang | GitHub Issues |
| 运维问题 | 运维团队 | 工单系统 |
| Prometheus 问题 | 基础设施团队 | 内部 Slack |

---

## 📝 相关文件

```
llm-gateway/
├── docs/
│   ├── WEEK1_DAY2_VERIFICATION.md    # 完整验证方案
│   ├── WEEK1_DAY2_EXECUTION_CHECKLIST.md   # 运维执行清单
│   ├── WEEK1_DAY2_DELIVERABLES.md          # 交付物总结
│   └── THREE_WEEK_PLAN_PROGRESS.md  # 进度报告
├── scripts/
│   ├── setup-test-tenant.sh         # 创建测试数据
│   └── verify-window-quota-metrics.sh      # 验证指标
└── maas/billing/
    ├── window_quota_config_lister.go       # 采集器实现
    ├── metrics.go     # 指标定义
    ├── cron.go        # 定时任务
    └── window_quota_metrics_test.go        # 单元测试
```

---

## 📌 关键代码位置

| 功能 | 文件 | 行号 |
|------|------|------|
| 窗口配额采集 | `maas/billing/cron.go` | 281-327 |
| 指标定义 | `maas/billing/metrics.go` | 83-92 |
| 指标采集 | `maas/billing/metrics.go` | 348-382 |
| 配置查询 | `maas/billing/window_quota_config_lister.go` | 46-118 |
| 参数传递 | `cmd/gateway/main.go` | 3080-3081 |

---

## 🔗 相关链接

- [Prometheus 指标文档](https://prometheus.io/docs/concepts/data_model/)
- [Grafana 仪表板文档](https://grafana.com/docs/grafana/latest/dashboards/)
- [项目 README](../README.md)
- [开发指南](../DEVELOPMENT.md)

---

**快速参考完成！** 

如有问题，请查看完整文档或联系开发团队。

---

**版本**: v1.0  
**最后更新**: 2026-12-04
