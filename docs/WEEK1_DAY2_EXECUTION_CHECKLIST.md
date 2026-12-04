# ✅ Week 1 Day 2 验证执行清单

**目标**: 验证窗口配额指标采集器在生产环境正常工作  
**执行人**: 运维团队  
**执行日期**: _____  
**环境**: 154 / 245 / 211

---

## 📋 准备阶段 (5 分钟)

### Pre-check
- [ ] 确认网络连接正常
- [ ] 确认数据库可访问
- [ ] 确认 Gateway 服务运行中
- [ ] 确认 Prometheus 服务运行中

```bash
# 验证命令
curl -I http://llmgo.kxpms.cn/healthz  # 应返回 200
psql -h 172.16.2.210 -U postgres -d llm_gateway -c "SELECT 1"  # 应返回 1
curl -s http://llmgo.kxpms.cn/metrics | head -1  # 应有输出
```

### 检查清单
- [ ] 克隆/拉取最新代码: `git pull origin main`
- [ ] 确认脚本存在:
  - [ ] `scripts/setup-test-tenant.sh` (5.7 KB)
  - [ ] `scripts/verify-window-quota-metrics.sh` (5.0 KB)
- [ ] 脚本有执行权限: `ls -l scripts/*.sh | grep "^-rwx"`

---

## 🔧 执行阶段 (10 分钟)

### Phase 1: 创建测试租户和数据 (3 分钟)

**执行命令**:
```bash
cd /path/to/llm-gateway
bash scripts/setup-test-tenant.sh 172.16.2.210 postgres llm_gateway
```

**验证输出**:
- [ ] "🚀 Week 1 Day 2: 测试租户窗口配额配置" 出现
- [ ] "Step 1: 检查现有的窗口配额配置..." 执行
- [ ] "Step 2: 创建测试租户..." 显示 "metrics-test"
- [ ] "Step 3: 配置窗口配额..." 显示 JSON 配置
- [ ] "Step 4: 生成测试使用量数据..." 显示 350000, 200000 等数值
- [ ] 最后显示 "✅ 测试数据生成完成"

**预期输出示例**:
```
📋 Step 2: 创建测试租户...
  tenant_id | code   | name
  ----------+---------------+---------------------
  metrics-test | metrics-test | Metrics Test Tenant

📋 Step 3: 为测试租户配置窗口配额...
  tenant_id    | billing_mode | monthly_limit | window_quotas
  -----------+---------------+---------------+-----...
  metrics-test | token_plan   | 10000000      | [{"window":"five_hour","limit_credits":1000000,...
```

**故障排查**:
```bash
# 如遇数据库连接错误
psql -h 172.16.2.210 -U postgres -d llm_gateway -c "SELECT current_database()"

# 如遇权限错误
psql -h 172.16.2.210 -U <your_user> -d llm_gateway -c "SELECT current_user"
```

### Phase 2: 等待采集器运行 (2 分钟)

**说明**: 采集器每分钟执行一次，请确保至少运行 1 次

**监控采集器**:
```bash
# 方法 1: 查看 Gateway 服务日志
tail -f /path/to/gateway.log | grep "billing"

# 预期日志:
# INFO  billing cron: starting metrics collection
# DEBUG billing metrics: collecting window quota usage tenant_id=metrics-test
```

**时间安排**:
- [ ] 记录脚本执行完成时间: ___:___
- [ ] 等待 2 分钟
- [ ] 记录等待完成时间: ___:___

### Phase 3: 验证指标 (5 分钟)

**执行命令**:
```bash
bash scripts/verify-window-quota-metrics.sh http://llmgo.kxpms.cn
```

**验证清单**:
- [ ] "🚀 Week 1 Day 2: Prometheus 窗口配额指标验证" 出现
- [ ] "✅ /metrics 端点可访问" 显示
- [ ] "✅ 找到 billing_window_quota 指标" 显示
- [ ] "✅ usage_ratio 指标:" 有输出
- [ ] "✅ remaining_tokens 指标:" 有输出
- [ ] "✅ 所有 label 完整"
- [ ] "✅ usage_ratio 值在合理范围内 (0.0-1.0)"
- [ ] "✅ remaining_tokens 为非负值"

**预期输出示例**:
```
✅ /metrics 端点可访问 (共 12345 行)
✅ 找到 billing_window_quota 指标

✅ usage_ratio 指标:
billing_window_quota_usage_ratio{overage_policy="warn",tenant_id="metrics-test",window="five_hour"} 0.70
billing_window_quota_usage_ratio{overage_policy="block",tenant_id="metrics-test",window="weekly"} 0.40

✅ remaining_tokens 指标:
billing_window_quota_remaining_tokens{overage_policy="warn",tenant_id="metrics-test",window="five_hour"} 300000
billing_window_quota_remaining_tokens{overage_policy="block",tenant_id="metrics-test",window="weekly"} 3000000

label 完整性检查:
usage_ratio 指标 labels:
  ✅ tenant_id
  ✅ window
  ✅ overage_policy
remaining_tokens 指标 labels:
  ✅ tenant_id
  ✅ window
  ✅ overage_policy
```

**故障排查**:

如果看到错误:
```
❌ 错误: /metrics 端点无响应
```
排查步骤:
```bash
# 1. 检查 Gateway 是否运行
curl -I http://llmgo.kxpms.cn/healthz

# 2. 检查 /metrics 是否暴露
curl -I http://llmgo.kxpms.cn/metrics

# 3. 查看 Gateway 日志
tail -100 /path/to/gateway.log | grep -E "ERROR|PANIC"
```

如果看到警告:
```
❌ 错误: 未找到 billing_window_quota 指标
```
排查步骤:
```bash
# 1. 检查采集器是否运行过
grep "billing metrics" /path/to/gateway.log | tail -5

# 2. 查看数据库配置
psql -h 172.16.2.210 -U postgres -d llm_gateway -c \
  "SELECT * FROM billing_configs WHERE tenant_id='metrics-test'"

# 3. 等待更长时间再试
sleep 120
bash scripts/verify-window-quota-metrics.sh http://llmgo.kxpms.cn
```

---

## 📊 结果记录

### 环境 1: 154

**执行时间**: _____  
**执行人**: _____

| 步骤 | 预期 | 实际 | 状态 |
|------|------|------|------|
| Phase 1: 创建租户 | 成功 | ☐ 成功 ☐ 失败 | ☐ ✅ ☐ ❌ |
| Phase 2: 等待采集 | 2分钟 | ☐ 完成 | ☐ ✅ ☐ ❌ |
| Phase 3: 验证指标 | 所有检查通过 | ☐ 通过 ☐ 失败 | ☐ ✅ ☐ ❌ |
| **结论** | | | ☐ ✅ ☐ ❌ |

**详细记录**:
```
(在此粘贴完整的脚本输出)
```

**遇到的问题** (如有):
```
(描述问题及解决方案)
```

---

### 环境 2: 245

**执行时间**: _____  
**执行人**: _____

| 步骤 | 预期 | 实际 | 状态 |
|------|------|------|------|
| Phase 1: 创建租户 | 成功 | ☐ 成功 ☐ 失败 | ☐ ✅ ☐ ❌ |
| Phase 2: 等待采集 | 2分钟 | ☐ 完成 | ☐ ✅ ☐ ❌ |
| Phase 3: 验证指标 | 所有检查通过 | ☐ 通过 ☐ 失败 | ☐ ✅ ☐ ❌ |
| **结论** | | | ☐ ✅ ☐ ❌ |

**详细记录**:
```
(在此粘贴完整的脚本输出)
```

**遇到的问题** (如有):
```
(描述问题及解决方案)
```

---

### 环境 3: 211

**执行时间**: _____  
**执行人**: _____

| 步骤 | 预期 | 实际 | 状态 |
|------|------|------|------|
| Phase 1: 创建租户 | 成功 | ☐ 成功 ☐ 失败 | ☐ ✅ ☐ ❌ |
| Phase 2: 等待采集 | 2分钟 | ☐ 完成 | ☐ ✅ ☐ ❌ |
| Phase 3: 验证指标 | 所有检查通过 | ☐ 通过 ☐ 失败 | ☐ ✅ ☐ ❌ |
| **结论** | | | ☐ ✅ ☐ ❌ |

**详细记录**:
```
(在此粘贴完整的脚本输出)
```

**遇到的问题** (如有):
```
(描述问题及解决方案)
```

---

## 🎉 总体结论

### 通过条件

**Week 1 Day 2 验证通过** 需要满足:
- [x] 代码已编译部署
- [ ] 在 154 环境验证通过
- [ ] 在 245 环境验证通过
- [ ] 在 211 环境验证通过
- [ ] 所有指标数值正确

### 最终评分

| 项目 | 权重 | 结果 |
|------|------|------|
| 154 环境验证 | 33% | ☐ 通过 ☐ 失败 |
| 245 环境验证 | 33% | ☐ 通过 ☐ 失败 |
| 211 环境验证 | 34% | ☐ 通过 ☐ 失败 |
| **总体结论** | 100% | ☐ ✅ ✅ ✅ ☐ ⚠️ 部分通过 ☐ ❌ 未通过 |

---

## 📝 签名确认

**运维执行**: _____________ (签名)  
**执行日期**: _____-_____-_____  
**代码版本**: _____________________  
**备注**: ___________________________________________________________

---

**下一步**:
- [ ] 确认验证全部通过
- [ ] 如有失败，记录问题并提交反馈
- [ ] 通过后通知开发进入 Week 1 Day 3: Grafana 告警规则配置

---

**文档版本**: v1.0  
**最后更新**: 2026-12-04
