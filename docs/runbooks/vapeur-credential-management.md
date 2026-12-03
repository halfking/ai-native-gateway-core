# vapeur凭据管理与协议回退验证指南

## 状态概览（2026-12-02）

**当前状态**：
- ✅ apiclaude: 100%成功率（provider 587）
- ⚠️  vapeur: 未活跃（provider_id=36）
- ✅ 协议回退机制: 已部署，就绪但未触发

**结论**: vapeur作为备用方案可以保持当前状态。只有在以下情况需要启用：
1. apiclaude出现可用性问题
2. 需要多供应商冗余
3. 成本优化需求

---

## 可选操作：启用vapeur

### 前提条件检查

1. **获取有效的vapeur API key**
   ```bash
   # vapeur需要有效的Claude API key
   # 当前已知无效凭据: credential_id=63, 99041
   # 新凭据来源: vapeur官方平台或授权渠道
   ```

2. **检查vapeur provider配置**
   ```sql
   -- 在211上执行
   SELECT 
     id, 
     code, 
     name, 
     base_url, 
     enabled, 
     kind,
     is_premium
   FROM providers 
   WHERE id = 36 OR code = 'vapeur';
   ```

### 步骤1: 更新vapeur凭据

```sql
-- 方法A: 更新现有凭据（推荐）
UPDATE credentials
SET 
  encrypted_key = pgp_sym_encrypt('your-new-vapeur-api-key', current_setting('app.encryption_key')),
  enabled = TRUE,
  status = 'active',
  updated_at = NOW()
WHERE 
  provider_id = 36 
  AND id IN (63, 99041);  -- 或选择其中一个

-- 方法B: 创建新凭据（如果需要）
INSERT INTO credentials (
  provider_id,
  encrypted_key,
  enabled,
  status,
  credential_type,
  created_at,
  updated_at
) VALUES (
  36,
  pgp_sym_encrypt('your-new-vapeur-api-key', current_setting('app.encryption_key')),
  TRUE,
  'active',
  'api_key',
  NOW(),
  NOW()
);
```

### 步骤2: 触发健康检查

```bash
# 方法A: 通过admin API触发探测
curl -X POST http://localhost:8782/api/admin/credentials/{credential_id}/probe \
  -H "Authorization: Bearer YOUR_ADMIN_TOKEN"

# 方法B: 等待自动探测（周期性probe会自动执行）
# 检查probe队列状态
ssh 211 'docker exec llm-gateway-211-a psql $DATABASE_URL -c "
  SELECT 
    id, 
    provider_id, 
    credential_id, 
    state, 
    lease_until, 
    created_at
  FROM credential_probe_queue 
  WHERE provider_id = 36 
  ORDER BY created_at DESC 
  LIMIT 5;
"'
```

### 步骤3: 验证健康状态

```bash
# 检查availability cache
ssh 211 'docker exec wm-acc-chain-redis redis-cli -n 5 HGETALL "llmgw:avail:credential:36"'

# 检查probe结果
ssh 211 'docker exec llm-gateway-211-a psql $DATABASE_URL -c "
  SELECT 
    credential_id,
    trigger_kind,
    success,
    http_status,
    error_code,
    created_at
  FROM node_probe_runs 
  WHERE credential_id IN (63, 99041)
  ORDER BY created_at DESC 
  LIMIT 10;
"'

# 检查Prometheus metrics
curl -s http://localhost:8782/metrics | grep llmgw_availability_cache_writes_total | grep credential_probe
```

### 步骤4: 验证协议回退（可选）

如果想测试协议回退机制是否生效：

```bash
# 1. 临时禁用apiclaude（谨慎！会影响生产流量）
# 不建议在生产环境执行

# 2. 在dev/staging环境测试
# a. 配置vapeur为sonnet-5-5的候选provider
# b. 触发vapeur健康检查失败（如使用无效key）
# c. 发送sonnet-5-5请求
# d. 观察日志中的协议回退行为：
ssh 211 'docker logs llm-gateway-211-a -f | grep -E "negative memory|falling back|protocol.*fallback"'

# 3. 检查Redis负向记忆
ssh 211 'docker exec wm-acc-chain-redis redis-cli -n 5 KEYS "llmgw:protocol:unsupported:*"'
```

---

## 监控检查清单

**每日检查**（如果vapeur已启用）：
- [ ] vapeur健康状态: `llmgw_availability_cache_writes_total{source="credential_probe"}`
- [ ] vapeur请求成功率: 查询audit日志
- [ ] 协议回退触发次数: 检查Redis负向记忆key
- [ ] 告警规则生效: 检查Alertmanager状态

**每周检查**：
- [ ] vapeur凭据有效期（如有）
- [ ] vapeur配额使用情况
- [ ] 协议回退metrics（如已部署增强版）

---

## 故障排查

### 问题1: vapeur健康检查持续失败

**可能原因**：
1. API key无效或过期
2. vapeur服务端问题
3. 网络连接问题
4. 请求格式不兼容

**排查步骤**：
```bash
# 1. 检查probe详细日志
ssh 211 'docker logs llm-gateway-211-a --since 1h | grep -A 5 "provider_id.*36"'

# 2. 手动测试vapeur端点
curl -X POST https://vapeur-api-endpoint/v1/messages \
  -H "Content-Type: application/json" \
  -H "x-api-key: YOUR_VAPEUR_KEY" \
  -H "anthropic-version: 2023-06-01" \
  -d '{
    "model": "claude-sonnet-5-5",
    "max_tokens": 100,
    "messages": [{"role": "user", "content": "Hello"}]
  }'

# 3. 检查provider_settings
ssh 211 'docker exec llm-gateway-211-a psql $DATABASE_URL -c "
  SELECT setting_key, setting_value, enabled
  FROM provider_settings
  WHERE provider_id = 36;
"'
```

### 问题2: 协议回退未生效

**可能原因**：
1. 负向记忆未写入（协议自适应闸门未触发）
2. TTL过期（默认24小时）
3. 自适应协议声明配置错误

**排查步骤**：
```bash
# 1. 检查vapeur的adaptive_allowed配置
ssh 211 'docker exec llm-gateway-211-a psql $DATABASE_URL -c "
  SELECT setting_key, setting_value, enabled
  FROM provider_settings
  WHERE provider_id = 36 AND setting_key = '\''adaptive_allowed'\'';
"'

# 2. 查看负向记忆key的TTL
ssh 211 'docker exec wm-acc-chain-redis redis-cli -n 5 TTL "llmgw:protocol:unsupported:36:claude-sonnet-5-5:messages"'

# 3. 检查日志中的协议选择决策
ssh 211 'docker logs llm-gateway-211-a --since 1h | grep "adaptive protocol"'
```

### 问题3: 监控指标不更新

**排查步骤**：
```bash
# 1. 验证Prometheus抓取配置
curl -s http://prometheus:9090/api/v1/targets | jq '.data.activeTargets[] | select(.labels.job == "llm-gateway")'

# 2. 检查网关/metrics端点
curl -s http://localhost:8782/metrics | grep llmgw_availability

# 3. 验证告警规则加载
curl -s http://prometheus:9090/api/v1/rules | jq '.data.groups[] | select(.name == "claude_sonnet_protocol_adaptive")'
```

---

## 回滚计划

如果vapeur启用后出现问题，立即回滚：

```sql
-- 1. 禁用vapeur凭据
UPDATE credentials
SET enabled = FALSE
WHERE provider_id = 36;

-- 2. 清除负向记忆（强制重新尝试apiclaude）
-- 在Redis中执行
DEL llmgw:protocol:unsupported:*

-- 3. 验证apiclaude恢复
-- 发送测试请求，确认使用apiclaude
```

---

## 相关文档

- [协议自适应设计](../handoff/HANDOFF-claude-sonnet-5-5-fix-audit.md)
- [告警规则配置](claude-sonnet-5-5-alerts.yml)
- [Metrics增强方案](../monitoring/protocol-adaptive-metrics-enhancement.go.example)
- [部署后验证报告](本文件)

---

## 决策记录

**2026-12-02 决策**: 暂不启用vapeur
- **理由**: apiclaude 100%成功率，无需立即启用备用方案
- **触发条件**: apiclaude成功率<95%时重新评估
- **责任人**: Platform team
- **下次review**: 2周后或apiclaude出现问题时
