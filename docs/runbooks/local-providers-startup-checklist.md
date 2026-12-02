# 本地模型服务启动检查清单

**版本**: 1.0  
**生成时间**: 2026-12-02  
**适用场景**: 网关启动前/部署后验证本地推理服务可用性

---

## 📋 检查清单

### ✅ Ollama (端口 11434)

**状态检查**:
```bash
curl -s -m 3 http://localhost:11434/api/tags | jq '.models[].name' 2>/dev/null
```

**预期输出**: 模型列表（如 `e2e-magpie-211-only:latest`）  
**失败处置**:
- 检查服务是否启动: `ps aux | grep ollama`
- 手动启动: `ollama serve &`
- 验证端口: `lsof -i :11434`

**数据库配置**:
```sql
SELECT code, base_url, enabled FROM providers WHERE code = 'ollama';
-- 预期: ollama | http://host.docker.internal:11434/v1 | t
```

---

### ⚠️ LlamaCpp (端口 8082)

**状态检查**:
```bash
curl -s -m 3 http://localhost:8082/v1/models 2>&1
```

**已知问题**: 实测返回 `File Not Found (/v1/models)` → **服务未正确启动**  
**根因**: llama.cpp server 未在后台运行，或未加载模型  
**处置**:
1. 检查进程: `ps aux | grep llama-server`
2. 手动启动:
   ```bash
   # 假设模型在 ~/models/llama2.gguf
   llama-server -m ~/models/llama2.gguf --port 8082 &
   ```
3. 验证: `curl http://localhost:8082/v1/models`

**数据库配置**:
```sql
SELECT code, base_url, enabled FROM providers WHERE code = 'llamacpp';
-- 预期: llamacpp | http://127.0.0.1:8082/v1 | t
```

**风险**: 数据库已启用但服务未启动 → 路由失败 → **用户请求 500**

---

### ⚠️ LM Studio (端口 1234)

**状态检查**:
```bash
curl -s -m 3 http://localhost:1234/v1/models 2>&1
```

**已知问题**: 实测无响应（连接超时） → **服务未启动**  
**根因**: LM Studio GUI 未打开，或未启动本地服务器  
**处置**:
1. 打开 LM Studio 应用
2. 在 GUI 里点击 "Start Server"，确认端口 1234
3. 验证: `curl http://localhost:1234/v1/models`

**数据库配置**:
```sql
SELECT code, base_url, enabled FROM providers WHERE code = 'lmstudio';
-- 预期: lmstudio | http://127.0.0.1:1234/v1 | t
```

**风险**: 数据库已启用但服务未启动 → 路由失败 → **用户请求 500**

---

### ⚠️ MLX (端口 8086)

**状态检查**:
```bash
curl -s -m 3 http://localhost:8086/v1/models | jq '.data[].id' 2>/dev/null
```

**实测输出**: `"tts-macos-say"` → **不是预期的 LLM 模型**  
**疑似问题**: 配置指向了 TTS 服务而非 MLX LLM 服务  
**处置**:
1. 确认 MLX LLM 服务实际端口:
   ```bash
   lsof -i :8086
   # 如果是别的服务，找到 MLX 的真实端口
   ```
2. 更新数据库配置:
   ```sql
   UPDATE providers SET base_url = 'http://host.docker.internal:<真实端口>/v1' WHERE code = 'mlx';
   ```
3. 验证模型列表包含 LLM（如 `mlx-llama-3.1-8B`）

**数据库配置**:
```sql
SELECT code, base_url, enabled FROM providers WHERE code = 'mlx';
-- 当前: mlx | http://host.docker.internal:8086/v1 | t
-- 需确认: 8086 是否为正确的 MLX LLM 端口
```

**风险**: 路由到错误的服务类型 → TTS 返回格式不符合 LLM API → **解析失败**

---

## 🔧 批量检查脚本

```bash
#!/bin/bash
# 文件: scripts/monitoring/check-local-providers.sh

echo "=== 本地推理服务健康检查 ==="
echo

# Ollama
echo -n "Ollama (11434): "
if curl -s -m 3 http://localhost:11434/api/tags | jq -e '.models' >/dev/null 2>&1; then
    echo "✅ OK ($(curl -s -m 3 http://localhost:11434/api/tags | jq -r '.models | length') models)"
else
    echo "❌ FAIL"
fi

# LlamaCpp
echo -n "LlamaCpp (8082): "
if curl -s -m 3 http://localhost:8082/v1/models 2>&1 | grep -q '"object"'; then
    echo "✅ OK"
else
    echo "❌ FAIL ($(curl -s -m 3 http://localhost:8082/v1/models 2>&1 | head -c 60))"
fi

# LM Studio
echo -n "LM Studio (1234): "
if curl -s -m 3 http://localhost:1234/v1/models 2>&1 | grep -q '"object"'; then
    echo "✅ OK"
else
    echo "❌ FAIL (no response)"
fi

# MLX
echo -n "MLX (8086): "
MODELS=$(curl -s -m 3 http://localhost:8086/v1/models 2>/dev/null | jq -r '.data[].id' 2>/dev/null)
if [ -n "$MODELS" ]; then
    if echo "$MODELS" | grep -qE 'llama|qwen|mistral|gemma'; then
        echo "✅ OK ($MODELS)"
    else
        echo "⚠️  服务在线但模型疑似非 LLM: $MODELS"
    fi
else
    echo "❌ FAIL"
fi

echo
echo "=== 数据库配置 ==="
docker exec llm-gateway-pg sh -c 'psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -c "SELECT code, base_url, enabled FROM providers WHERE code IN ('\''llamacpp'\'', '\''lmstudio'\'', '\''mlx'\'', '\''ollama'\'') ORDER BY code;"' 2>/dev/null
```

**使用**:
```bash
chmod +x scripts/monitoring/check-local-providers.sh
./scripts/monitoring/check-local-providers.sh
```

---

## 🚨 部署前强制检查

**部署 211/154/245 前必须执行**:
1. 在目标机器运行批量检查脚本
2. 确认所有 enabled=true 的 provider 对应服务**已启动且返回正确格式**
3. 对于未启动的服务:
   - **方案 A**: 启动服务（推荐）
   - **方案 B**: 在数据库禁用该 provider:
     ```sql
     UPDATE providers SET enabled = false WHERE code = '<provider_code>';
     ```

**风险**: 跳过检查直接部署 → 用户请求路由到未启动服务 → **大量 500 错误**

---

## 📊 监控指标

**建议指标**:
- `provider_health{code="ollama"}`: 0/1（探活）
- `provider_request_errors{code="llamacpp"}`: 错误计数
- `provider_response_time{code="mlx"}`: 响应时间

**告警规则**:
- 任一 enabled provider 连续 3 次探活失败 → P2
- 错误率 > 10% → P2

---

## 🔗 相关资源

- **台账**: `AGENTS.md` L300 块（第 172 轮）及之前的本地模型感知实现
- **provider 表**: `sql/migrations/startup/*.sql`
- **发现逻辑**: `internal/discovery/` (待审计确认路径)

---

## 📝 变更记录

| 日期 | 版本 | 变更内容 | 作者 |
|------|------|----------|------|
| 2026-12-02 | 1.0 | 初版，基于 2026-12-02 批判审计发现 | 网关运维团队 |
