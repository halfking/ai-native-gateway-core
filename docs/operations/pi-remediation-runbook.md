# PI 分析结果运维手册

## 一、概览

**PI（Prompt Injection）分析管线**在 211 生产环境已全开，能够：
- 自动分析 `request_failed` 和 `output_guard_blocked` 错误
- 生成 `rule_adjustment`（配置/routing 建议）和 `suggested_fix`（操作指令）
- **但不自动应用** ⇒ 需运维巡检并手工执行

---

## 二、巡检流程

### 2.1 查询待处理的 PI 建议

```sql
-- 查询最近 24 小时内 PI 分析产出的建议（尚未应用）
SELECT 
  q.id,
  q.error_type,
  q.request_id,
  q.created_at,
  r.root_cause,
  r.error_category,
  r.suggested_fix,
  r.rule_adjustment::text as rule_adj,
  r.confidence_score
FROM error_analysis_queue q
JOIN error_analysis_results r ON r.queue_id = q.id
WHERE q.created_at >= NOW() - INTERVAL '24 hours'
  AND r.auto_applied = false
  AND (r.rule_adjustment IS NOT NULL OR r.suggested_fix IS NOT NULL)
ORDER BY r.confidence_score DESC, q.created_at DESC;
```

**执行方式**：
```bash
ssh 211 "docker exec -i acc-pg17 psql -U postgres -d llm_gateway" < query.sql
```

---

### 2.2 解读 `rule_adjustment` 字段

`rule_adjustment` 是 JSONB 格式，常见结构：

```json
{
  "action": "disable_node" | "credential_demote" | "config_change",
  "target": {
    "provider_id": 123,
    "credential_id": 456
  },
  "reason": "LLM 生成的原因描述"
}
```

---

## 三、执行操作（按类型分档）

### 3.1 凭据降级（`credential_demote`）

**场景**：供应商 429 且凭据有健康替代

**API 调用**：
```bash
# 1. 铸造管理员 JWT（如果密码失效）
ssh 211 'docker exec llm-gateway-211-b /opt/llm-gateway-go/bin/llm-gateway-go \
  mint-jwt \
  --user-id 1 \
  --tenant default \
  --role super_admin \
  --ttl 1h'

# 2. 执行降级
curl -X POST http://192.168.31.211:8783/api/credentials/demote \
  -H "Authorization: Bearer <JWT>" \
  -H "Content-Type: application/json" \
  -d '{
    "credential_id": 456,
    "reason": "从 PI 分析复制的原因"
  }'
```

**验证**：
```sql
SELECT id, status, health_score, demoted_at, demotion_reason
FROM credentials
WHEREid = 456;
```

---

### 3.2 节点禁用（`disable_node`）

**场景**：节点探测失败且建议禁用

**API 调用**：
```bash
# 禁用节点
curl -X PATCH http://192.168.31.211:8783/api/admin/providers/123 \
  -H "Authorization: Bearer <JWT>" \
  -H "Content-Type: application/json" \
  -d '{"enabled": false}'

# 重新启用
curl -X PATCH http://192.168.31.211:8783/api/admin/providers/123 \
  -H "Authorization: Bearer <JWT>" \
  -H "Content-Type: application/json" \
  -d '{"enabled": true}'
```

**验证**：
```sql
SELECT id, name, enabled, last_probe_at, consecutive_failures
FROM providers
WHERE id = 123;
```

---

### 3.3 配置调整（`config_change`）

**场景**：PI 建议修改 billing/routing 配置

⚠️ **警告**：配置变更影响全局 ⇒ **必须人工审批**

**流程**：
1. 从 `rule_adjustment.config_change` 提取建议的配置片段
2. 在测试环境验证
3. 通过`PUT /api/billing/configs/{id}` 或对应端点应用

---

## 四、标记 PI 建议为「已应用」

```sql
--执行完操作后，标记为已应用
UPDATE error_analysis_results
SET 
  auto_applied = true,
  applied_at = NOW(),
  applied_by = 'ops:your-name',
  applied_actions = jsonb_build_object(
    'action', 'credential_demote',
    'credential_id', 456,
    'executed_at', NOW()
  )
WHEREqueue_id = <queue_id>;
```

---

## 五、监控指标

### 5.1 PI 分析覆盖率

```sql
-- 最近 24 小时内 PI 分析了多少错误
SELECT 
  error_type,
  COUNT(*) as analyzed,
  COUNT(*) FILTER (WHERE rule_adjustment IS NOT NULL) as has_adjustment
FROM error_analysis_queue q
JOIN error_analysis_results r ON r.queue_id = q.id
WHERE q.created_at >= NOW() - INTERVAL '24 hours'
GROUPBY error_type;
```

### 5.2 建议执行率

```sql
-- 有多少建议被执行了
SELECT 
  COUNT(*) FILTER (WHERE auto_applied = false) as pending,
  COUNT(*) FILTER (WHERE auto_applied = true) as applied,
  ROUND(100.0 * COUNT(*) FILTER (WHERE auto_applied = true) / NULLIF(COUNT(*), 0), 2) as apply_rate
FROM error_analysis_results
WHERE rule_adjustment IS NOT NULL
  AND created_at >= NOW() - INTERVAL '7 days';
```

---

## 六、已知限制

| 错误类型 | PI 能力 | 自动化程度 |
|---------|---------|-----------|
| 供应商429 | ✅ 生成 `credential_demote` | ⚠️ 需手工执行 |
| 节点探测失败 | ✅ 生成 `disable_node` | ⚠️ 需手工执行 |
| 格式守卫（tool_json_invalid） | ✅ 分析根因 | ❌ 无 operational API |
| 断流（ErrStreamTerminated） | ❌ 不进 PI queue | ✅ 代码层自动重试 |
| Ingress429 | ❌ 不进 PI queue | ➖ 属边界外 |

---

## 七、故障排查

### 7.1 PI 分析没有产出建议

**可能原因**：
1. 错误形态不在覆盖范围（如 ingress 429）
2. LLM 置信度低（`confidence_score < 0.5`）
3. `LLMGatewayPIAnalysisEnabled` 环境变量未开启

**验证**：
```bash
# 检查环境变量
ssh 211 'docker exec llm-gateway-211-b env | grep LLMGatewayPI'

# 检查分析队列
ssh 211 "docker exec acc-pg17 psql -U postgres -d llm_gateway -c '
  SELECT COUNT(*), error_type 
  FROM error_analysis_queue 
  WHERE created_at >= NOW() - INTERVAL '1 hour'
  GROUP BY error_type;
'"
```

### 7.2 凭据降级失败

**常见错误**：
- `401 Unauthorized` ⇒ JWT 过期，重新 mint
- `404 Not Found` ⇒ credential_id 不存在，检查 ID
- `409 Conflict` ⇒ 凭据已被降级，查询当前状态

---

## 八、联系方式

- **文档维护者**：网关运维团队
- **代码位置**：`domains/promptinjection/`、`admin/pi_analysis_handler.go`
- **相关 memory**：`tool-json-invalid-211-forensics-2026-12-03.md`
