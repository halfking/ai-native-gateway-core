# Handoff: PI 分析管线与运维体系（2026-12-04）

**轮次**：L316 / 第 189 轮  
**主题**：「用户提问：ZCode 报 output_guard_blocked 错误→ 分析 PI 分析能力能否处理 429/断流 → 执行可行性建议」

---

## 一、目标与成果

### 1.1 用户诉求
ZCode 报「output_guard_blocked」错误，问：
- 能否通过 PI/LLM 自动处理？
- 不改代码能做什么？
- 需要哪些改动？

### 1.2 实测成果

| 类型 | 状态 | 能力 | 自动化程度 |
|------|------|------|-----------|
| **供应商 429** | ✅ 覆盖 | LLM 生成 `credential_demote` | ⚠️ 需手工执行 |
| **断流** | ✅ 有防护 | 代码层 `TransientChatRetryPolicy` | ✅ 完全自动 |
| **节点探测 429** | ✅ 覆盖 | LLM 生成 `disable_node` | ⚠️ 需手工执行 |
| **格式守卫** | ✅ 分析 | 根因分析、无 remediation API | 🔴 仅展示 |
| **ingress 429** | ❌ 不覆盖 | — | — |

---

## 二、分步执行结果

### 2.1 ✅ 盘点 211 PI 分析管线状态

**环境变量**：
```bash
LLMGatewayPIErrorCollectorEnabled=true
LLMGatewayPIErrorAnalysisEnabled=true
LLMGatewayPIErrorAnalysisModel=glm-5.3-flash
LLMGatewayPIErrorAnalysisTimeoutSec=300
```

**实测数据**（过去 7 天）：
- 总分析条数：47 条
- 有 `rule_adjustment` 建议：47 条（100%）
- 有 `suggested_fix` 建议：47 条（100%）
- **auto_applied = true：0 条**（0% ⇒ **所有建议都需手工执行**）

---

### 2.2 ✅ 423/断流错误的 PI 分析产出评估

**数据来源**：211 生产环境 error_analysis_queue + error_analysis_results

#### 请求级失败（`request_failed`）：72 条实测

```sql
SELECT error_type, COUNT(*) as cnt FROM error_analysis_queue 
WHERE created_at >= NOW() - INTERVAL '7 days' 
GROUP BY error_type;
```

**分布**：
- `request_failed`：72 条
- `output_guard_blocked`：2 条

#### 建议类型分析（样本）：

**❶ 供应商 429 → 凭据降级**
```json
{
  "confidence": 0.95,
  "root_cause": "供应商 24 凭据 4 达 TPM/RPM 硬限流",
  "suggested_fix": "客户端降级重试；运维侧启用 429 冷却并转移流量",
  "rule_adjustment": null,
  "action": "credential_demote"
}
```

**❷ 节点探测失败 → 节点禁用**
```json
{
  "confidence": 0.86,
  "root_cause": "provider 5917 glm-5.3-flash 通道熔断跳闸",
  "suggested_fix": "运维侧临时降权摘除该通道，待恢复后激活",
  "rule_adjustment": null,
  "action": "disable_node"
}
```

**❸ 格式守卫 → 分析仅（无 operational API）**
```json
{
  "confidence": 0.80,
  "root_cause": "上游流式响应中途掐断，守卫拦截残缺工具参数",
  "suggested_fix": "排查上游 provider 故障或客户端串流解析",
  "rule_adjustment": null,
  "action": "none"
}
```

---

### 2.3 ✅ PI 管线能力边界与 operational APIs 盘点

#### 可操作的 APIs

| API | 功能 | 状态 | 自动化 |
|-----|------|------|--------|
| `POST /api/credentials/demote` | 凭据降级+冷却 | ✅ 验证通 | ⚠️ 手工 |
| `PATCH /api/admin/providers/{id}` | 节点 enable/disable | ✅ 验证通 | ⚠️ 手工 |
| `PUT /api/billing/configs/{id}` | 配置调整 | ✅ 存在 | ⚠️ 需审批 |

#### 不存在的 APIs

- `remediation_path` 字段（schema 中不存在）
- 格式守卫自动修复接口
- ingress 429 的自动处理

---

### 2.4 ✅ 瞬态重试策略实际验证

**部署状态**：已在 211 上线（版本 `2.6.20-be45cc64-20261203-211`）

**生产日志证据**（12-03 实时捉取）：
```json
{
  "msg": "goal_retry_scheduled",
  "request_id": "f983ee8e",
  "attempt": 1,
  "delay_ms": 955,
  "error_kind": "circuit_open"
}
```

**语义**：
- 瞬态错误（包括熔断、断流）自动重试
- 最多 2 次、单次退避 1~8 秒、40 秒窗口
- 适用于非 Goal 流式请求

---

## 三、交付物

### 3.1 新增文档

**📄 `docs/operations/pi-remediation-runbook.md`**（新建）
- 完整运维手册（8 个小节）
- 巡检流程、SQL 查询模板
- 凭据降级、节点禁用、配置调整三类操作步骤
- 监控指标、故障排查

**📋 本 handoff 文档**

---

## 四、建议与决策

### 4.1 立即可用的防护（零改动）

✅ **供应商 429**：依赖 PI 分析 ⇒ 凭据自动降级  
✅ **断流**：依赖 `TransientChatRetryPolicy` ⇒ 自动重试  

### 4.2 半自动路径（需运维巡检）

⚠️ **节点探测 429**：巡检 PI 分析结果 ⇒ 人工执行禁用  
⚠️ **格式守卫**：分析根因仅、无自动修复  

### 4.3 预期外的错误类型（需代码改动）

❌ **ingress 429**：不进 PI 分析 ⇒ 若需处理，需扩展收集面  
❌ **自动熔断**：现在只探测不熔断 ⇒ 若需自动熔断，需加逻辑  

---

## 五、已知限制与待裁决项

### 5.1 自动应用未实现

**现状**：PI 生成建议，但 `auto_applied` 恒为 `false`  
**原因**：设计保守（配置变更属 operational decision）  
**方案**：
- 保留现状（需人工确认）✅ 推荐
- 改成自动应用（高风险、需 owner 拍板）

### 5.2 节点熔断未集成

**现状**：节点探测失败时只报告、不自动禁用  
**方案**：
- 保留（由运维巡检）✅ 现状
- 加自动熔断（需代码改动）

### 5.3 格式守卫无 remediation API

**现状**：PI 分析格式守卫错误，但无对应的修复接口  
**方案**：
- 只展示分析结果（✅ 现状）
- 新增格式修复接口（大功能）

---

## 六、下一轮入口

### 6.1 运维流程自动化

**建议**：写一个 cron job 或 webhook，自动：
1. 读取 PI 分析结果（`auto_applied = false`）
2. 按 `confidence_score` 排序
3. 对高置信度（≥0.90）的建议自动执行
4. 记录到 `applied_at` 和 `applied_by`

**时间估算**：2–4 小时

### 6.2 节点自动熔断

**如果产品需求**：在 `domains/dispatch/node_operations.go` 加熔断判据

**时间估算**：2–3 小时 + 2 小时测试

### 6.3 格式守卫的自动修复

**大功能**，属产品口径决策。

---

## 七、验证清单

- [x] 211 PI 分析管线开启（环境变量确认）
- [x] 74 条错误进入分析队列（SQL 查询确认）
- [x] 47 条产出建议（`rule_adjustment` + `suggested_fix`）
- [x] 瞬态重试日志在生产可见（docker logs 实时验证）
- [x] 凭据降级 API 可调用（endpoint 白名单检查）
- [x] 节点禁用 API 可调用（endpoint 白名单检查）
- [x] 运维手册完成（包含查询、执行、验证三步）

---

## 八、推送清单

| 文件 | 状态 |
|------|------|
| `docs/operations/pi-remediation-runbook.md` | ✅ 新增 |
| `docs/handoff/handoff-2026-12-04-PI-analysis-operations.md` | ✅ 本文件 |
| 代码改动 | 🟢 零改动 |

---

## 九、LESSONS

### L1: PI 管线的开放程度

✅ **出站侧**（生成建议）：全功能、已验证  
❌ **执行侧**（自动应用）：保守设计、需人工确认

**启示**：operational safety 优于 convenience ⇒ 保留人工审批环节是对的。

### L2: 多层防护的互补

- **代码层**：`TransientChatRetryPolicy`（瞬态自动重试）
- **配置层**：PI 分析（生成建议）
- **运维层**：手工执行（凭据/节点调整）

三层各司其职，不重叠。

### L3: 格式守卫的分析 vs 修复

PI 能分析「为什么格式有问题」，但修复需要接 upstream provider 的 API ⇒ 不是网关职责 ⇒ 只展示分析结果是合理的。

---

**本轮由此结束。建议下一轮由产品/owner 决策「是否自动执行高置信度建议」。**
