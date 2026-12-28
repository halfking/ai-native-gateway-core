# 限流自动回退功能 - 部署Handoff文档

## 📋 当前状态总结

**审计日期**: 2026-12-29
**功能**: Auto模式下rate_limit触发模型自动切换
**代码状态**: ✅ 已合并到main分支
**测试状态**: ✅ 核心测试全绿
**部署状态**: ⚠️ 待211验证

---

## ✅ 已完成工作

### 1. 批判式审计
- **代码质量审查**: 已确认P0修复（commit 32abdcb09d）和初始实现（commit 48bfcc0ed4）已存在
- **测试覆盖验证**: 核心测试`TestExecuteDispatchAutoRequestSwitchesModelOnUpstream429`通过（2.01s）
- **端到端测试**: E2E回归测试全绿
- **文档审查**: 修复总结和技术分析文档完整

### 2. 问题发现与修正
- **发现**: 代码已合并但部署状态不明确
- **修正**: 创建部署和验证脚本
- **文档**: 创建完整的HTML审计报告

### 3. 交付物
- ✅ `docs/audit/2026-12-29-rate-limit-auto-fallback-audit-report.html` - 完整审计报告
- ✅ `scripts/deploy-rate-limit-fix-to-211.sh` - 部署脚本
- ✅ `scripts/verify-rate-limit-fix-211.sh` - 验证脚本
- ✅ 已提交并推送到main分支（commit 3b4e6232f4）

---

## ⏳ 待执行任务（需要211访问权限）

### P0 - 立即执行（阻塞验证）

#### Task 1: 验证211当前部署状态

**执行者要求**: 需要ssh访问211的权限

**命令**:
```bash
cd /Users/xutaohuang/workspace/ai-native-tools/llm-gateway/llm-gateway-go-cursor
bash scripts/verify-rate-limit-fix-211.sh
```

**预期输出**:
- 如果已部署: `✅ 限流回退代码已部署`
- 如果未部署: `❌ 限流回退代码未找到`

**如果未部署，继续Task 2**

---

#### Task 2: 部署到211生产环境

**执行者要求**: 需要ssh访问211的权限 + systemctl权限

**命令**:
```bash
cd /Users/xutaohuang/workspace/ai-native-tools/llm-gateway/llm-gateway-go-cursor
bash scripts/deploy-rate-limit-fix-to-211.sh
```

**部署流程**:
1. 检查211当前版本
2. 确认部署（需手动输入yes）
3. 自动备份当前版本（创建git tag）
4. 拉取最新代码
5. 验证关键commit存在
6. 重启网关服务
7. 健康检查

**风险控制**:
- 自动创建备份tag: `backup-YYYYMMDD-HHMMSS`
- 健康检查失败自动回滚
- 提供手动回滚命令

**预期耗时**: 约3-5分钟

---

#### Task 3: 真机功能验证

**执行者要求**: 需要ssh访问211 + 有效的API密钥

**验证步骤**:

1. **观察日志**（开启另一个终端）
```bash
ssh root@211 'tail -f /var/log/llm-gateway/gateway.log | grep rate_limit'
```

2. **发送测试请求**（触发rate_limit）
```bash
# 方式1: 使用已知会rate_limit的模型
curl -X POST http://211:8080/v1/chat/completions \
  -H "Authorization: Bearer YOUR_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "auto",
    "messages": [{"role": "user", "content": "test rate limit fallback"}]
  }'

# 方式2: 通过频繁请求触发rate_limit
for i in {1..20}; do
  curl -X POST http://211:8080/v1/chat/completions \
    -H "Authorization: Bearer YOUR_API_KEY" \
    -H "Content-Type: application/json" \
    -d '{"model":"auto","messages":[{"role":"user","content":"test '$i'"}]}'
  sleep 0.1
done
```

3. **验证日志输出**

**成功标志** (按顺序出现):
```
rate_limit: all candidates failed
  request_id=...
  model=...
  is_auto_request=true
  has_alternatives=true
  
rate_limit: ENTERING model fallback logic  ⬅️ 🎯 关键日志
  request_id=...
  from_model=...
  alternatives_remaining=N
  
rate_limit: model-level fallback triggered
  from=model-a
  to=model-b
  
rate_limit: model-level fallback succeeded  ⬅️ 🎯 成功标志
```

**失败情况**:
- 只看到 `rate_limit: all candidates failed`，但没有 `ENTERING model fallback logic`
  → 检查是否有备选模型、是否是auto请求
- 看到 `ENTERING`，但没有 `succeeded`
  → 检查备选模型是否可用、日志中的错误信息

4. **验证请求成功**
- HTTP响应码应该是200，不是429
- 响应体包含正常的completion内容
- 响应头中应该有实际使用的模型名称

---

### P1 - 本周内完成（优化项）

#### Task 4: 补充监控指标

**目标**: 添加metrics统计限流切换效果

**需要添加的指标**:
```go
// 在 handler.go 模型切换成功后
metrics.IncrCounter("auto_model.rate_limit_fallback.attempts", 1,
    "from_model", clientModel,
    "to_model", nextModel,
    "result", "success")

// 在切换失败时
metrics.IncrCounter("auto_model.rate_limit_fallback.attempts", 1,
    "from_model", clientModel,
    "to_model", nextModel,
    "result", "failed")

// 记录切换耗时
metrics.RecordTiming("auto_model.rate_limit_fallback.duration_ms", durationMs,
    "from_model", clientModel,
    "to_model", nextModel)
```

**验证**: Grafana中创建dashboard观测指标

---

#### Task 5: 创建运维手册

**目标**: 编写`docs/runbook/rate-limit-auto-fallback.md`

**内容包括**:
- 功能说明
- 如何观测功能是否生效
- 常见问题排查步骤
- 监控指标说明
- 告警阈值建议

---

#### Task 6: 收集真实数据

**目标**: 观察生产环境中的限流切换情况

**数据收集**:
```bash
# 统计限流切换次数
ssh root@211 'grep "rate_limit: ENTERING" /var/log/llm-gateway/gateway.log | wc -l'

# 统计成功率
ssh root@211 'grep "rate_limit: model-level fallback succeeded" /var/log/llm-gateway/gateway.log | wc -l'

# 分析切换模式
ssh root@211 'grep "rate_limit: model-level fallback triggered" /var/log/llm-gateway/gateway.log | tail -20'
```

**输出**: 整理成数据报告，评估功能效果

---

## 🚨 遗留风险（需要Owner决策）

### 风险1: 流式请求不支持切换

**现状**: 代码中有 `!isStream` 守卫，流式请求不会触发切换

**影响**: 流式auto请求遇到429仍会失败

**决策选项**:
- A. 保持现状，文档说明限制
- B. 实现流式中断后切换（复杂度高）
- C. 流式请求禁用auto模式

**建议**: A（先观察非流式效果）

---

### 风险2: 单次切换限制

**现状**: 只尝试一次切换（`AutoFallbackModels[0]`）

**影响**: 备选模型也429则失败

**决策选项**:
- A. 保持现状（单次切换）
- B. 实现递归切换（遍历AutoFallbackModels）
- C. 增加重试预算

**建议**: 先收集数据，评估单次切换的成功率

---

### 风险3: IQ Gate分歧

**现状（2026-12-29 订正）**: 表外模型（如glm-5.3-flash）已按 **fail-open** 处理 —— 视为 IQ=0 并允许全部表内模型作为备选（`autoroute/model_alternatives.go:67-73`，commit `24de6d2506`）；本节原写「被 IQ gate 拒绝」系该提交之前的状态。

**影响（已收口）**: 原「部分模型无法切换」已由 fail-open 修复。

**待明确**:
- IQ gate和live filter的逻辑差异是什么？
- 分歧是设计预期还是bug？

**建议**: IQ gate 与 live filter 的逻辑差异仍待评估（本次仅修 fail-open 分支）；建议单独立项调查IQ gate行为

---

## 📊 验收标准

### 最小验收标准（必须满足）
- [ ] 211上部署了包含commit 32abdcb09d的版本
- [ ] 能够通过日志观测到 `rate_limit: ENTERING model fallback logic`
- [ ] 至少一次真实请求成功触发限流切换并成功

### 完整验收标准（建议满足）
- [ ] 最小验收标准全部满足
- [ ] 补充了监控指标
- [ ] 创建了运维手册
- [ ] 收集了至少7天的真实数据
- [ ] 限流切换成功率 > 80%

---

## 📞 联系方式与支持

### 如果遇到问题

1. **部署失败**: 检查备份tag，执行回滚命令
2. **服务启动失败**: 查看systemctl日志，联系oncall
3. **功能不生效**: 
   - 检查日志级别是否为INFO
   - 确认请求是auto模式
   - 确认有备选模型配置

### 相关文档
- 完整审计报告: `docs/audit/2026-12-29-rate-limit-auto-fallback-audit-report.html`
- 修复总结: `docs/audit/2026-12-18-rate-limit-fix-summary.md`
- Bug分析: `docs/audit/2026-12-18-rate-limit-fix-bug-analysis.md`

### 脚本位置
- 部署脚本: `scripts/deploy-rate-limit-fix-to-211.sh`
- 验证脚本: `scripts/verify-rate-limit-fix-211.sh`

---

## 🎯 下一个执行者的行动清单

```bash
# 1. 拉取最新代码
cd /Users/xutaohuang/workspace/ai-native-tools/llm-gateway/llm-gateway-go-cursor
git pull origin main

# 2. 阅读审计报告
open docs/audit/2026-12-29-rate-limit-auto-fallback-audit-report.html

# 3. 验证211状态
bash scripts/verify-rate-limit-fix-211.sh

# 4. 如果未部署，执行部署
bash scripts/deploy-rate-limit-fix-to-211.sh

# 5. 验证功能（见上文Task 3详细步骤）

# 6. 更新本handoff文档，记录验证结果
```

---

**Handoff完成日期**: 2026-12-29
**Handoff创建者**: AI Assistant
**下一步执行者**: 需要211访问权限的运维人员或Owner
**预计完成时间**: 1-2小时（包含部署+验证）
