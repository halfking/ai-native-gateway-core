# 本地模型服务启动检查清单

**版本**: 1.1  
**生成时间**: 2026-12-02（v1.1 同日订正：端口撞车根因实测）  
**适用场景**: 网关启动前/部署后验证本地推理服务可用性

---

## 🚨 v1.1 订正总览（2026-12-02 23:2x 复核实锤）

v1.0 把 8082/8086 记为"服务未启动/配置疑似不一致"；复核证明是 **catalog 级端口撞车**，启动服务解决不了：

| 端口 | providers 表里的 code | 实际占用者（实测） | 结论 |
|---|---|---|---|
| 8082 | `llamacpp`（migration 671 默认端口） | whisper-server（`whisper-cpp-large`，migration 911 默认端口，PID 实测在跑） | **两个 catalog 条目撞同一端口**；且 `llama-server` 二进制本机不存在 |
| 8086 | `mlx`（当前 base_url 指向） | modelhub-tts-server.py（`macos-say` TTS 垫片，migration 911 登记） | **mlx 配置撞 TTS 端口**；MLX 真实默认端口是 8080（migration 671），`mlx_lm.server` 在 `~/.local/bin/` 但未运行 |
| 1234 | `lmstudio` | 无监听 | **LM Studio 应用未安装**（/Applications 无），无法"打开应用启动" |
| 8000 | `vllm` | 无监听 | **vllm 二进制不存在**（v1.0 未收录该条） |

**最小可逆处置**（不动在途进程、不动 whisper/macos-say 这两个**有意登记**的服务）：
```sql
UPDATE providers SET enabled = false WHERE code IN ('llamacpp','lmstudio','mlx','vllm');
```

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

**已知问题**: 实测返回 `File Not Found (/v1/models)`  
**v1.1 根因订正（实测）**: 端口 8082 被 **whisper-server（whisper-cpp-large）占用**——`whisper-server -m ~/.cache/whisper/ggml-large-v3.bin --host 0.0.0.0 --port 8082`（migration 911 给 whisper-cpp-large 的默认端口同样是 8082，两个 catalog 条目撞端口）。且本机 **`llama-server` 二进制不存在**，处置方案 A（启动服务）当前不可行。  
**处置**:
1. 确认占用: `lsof -nP -iTCP:8082 -sTCP:LISTEN`
2. **不要杀 whisper 进程**——它是 migration 911 有意登记的音频服务
3. 可行路径二选一:
   - 给 llamacpp 换端口: 安装 llama.cpp 后用 `--port <新端口>` 启动，再 `UPDATE providers SET base_url='http://127.0.0.1:<新端口>/v1' WHERE code='llamacpp';`
   - 暂时禁用: `UPDATE providers SET enabled = false WHERE code = 'llamacpp';`

**数据库配置**:
```sql
SELECT code, base_url, enabled FROM providers WHERE code = 'llamacpp';
-- 当前: llamacpp | http://127.0.0.1:8082/v1 | t  ← 8082 实际是 whisper 的
```

**风险**: 数据库已启用但端口被占 → 路由打到 whisper 的非 LLM 端点 → **用户请求失败**

---

### ⚠️ LM Studio (端口 1234)

**状态检查**:
```bash
curl -s -m 3 http://localhost:1234/v1/models 2>&1
```

**已知问题**: 实测无响应（连接超时）  
**v1.1 根因订正（实测）**: **LM Studio 应用未安装**（/Applications 下无 LM Studio.app），v1.0 的"打开 GUI → Start Server"处置不可行。  
**处置**:
1. 确认: `ls /Applications | grep -i "lm studio"`；`lsof -nP -iTCP:1234 -sTCP:LISTEN`
2. 可行路径二选一:
   - 安装 LM Studio 并启动本地服务器（GUI → Developer → Start Server，确认端口 1234）
   - 暂时禁用: `UPDATE providers SET enabled = false WHERE code = 'lmstudio';`

**数据库配置**:
```sql
SELECT code, base_url, enabled FROM providers WHERE code = 'lmstudio';
-- 当前: lmstudio | http://127.0.0.1:1234/v1 | t
```

**风险**: 数据库已启用但服务未启动 → 路由失败 → **用户请求 500**

---

### ⚠️ MLX (端口 8086 → 应为 8080)

**状态检查**:
```bash
curl -s -m 3 http://localhost:8086/v1/models | jq '.data[].id' 2>/dev/null
```

**实测输出**: `"tts-macos-say"` → 不是 LLM  
**v1.1 根因订正（实测）**: 8086 被 **modelhub-tts-server.py（macos-say TTS 垫片）占用**——`/Users/niuer/bin/modelhub-tts-server.py --host 0.0.0.0 --port 8086`，这是 migration 911 有意登记的 TTS 服务，**不要杀它**。mlx 的 base_url 配错端口撞上了它；MLX 自己的默认端口是 **8080**（migration 671 `default_port`），且 `mlx_lm.server` 在 `~/.local/bin/mlx_lm.server` 已存在但未运行。  
**处置**:
1. 确认占用: `lsof -nP -iTCP:8086 -sTCP:LISTEN`（预期看到 TTS Python 进程）
2. 启动 MLX LLM 服务（注意端口用 8080）:
   ```bash
   ~/.local/bin/mlx_lm.server --model <模型路径> --port 8080
   ```
3. 改数据库指向真实端口:
   ```sql
   UPDATE providers SET base_url = 'http://host.docker.internal:8080/v1' WHERE code = 'mlx';
   ```
4. 验证模型列表包含 LLM（如 `mlx-llama-3.1-8B`）
5. 或暂时禁用: `UPDATE providers SET enabled = false WHERE code = 'mlx';`

**数据库配置**:
```sql
SELECT code, base_url, enabled FROM providers WHERE code = 'mlx';
-- 当前: mlx | http://host.docker.internal:8086/v1 | t  ← 8086 是 TTS 的
-- 应为: http://host.docker.internal:8080/v1（migration 671 默认端口）
```

**风险**: 路由到 TTS 服务 → 返回格式不符合 LLM API → **解析失败**

---

### ⚠️ vLLM (端口 8000) —— v1.1 新增

**状态检查**:
```bash
curl -s -m 3 http://localhost:8000/v1/models 2>&1
```

**已知问题**: 实测无监听；本机 **`vllm` 二进制不存在**  
**处置**:
1. 确认: `command -v vllm`；`lsof -nP -iTCP:8000 -sTCP:LISTEN`
2. 可行路径二选一: 安装 vLLM 后 `vllm serve <model> --port 8000`（migration 671 start_hint），或禁用:
   ```sql
   UPDATE providers SET enabled = false WHERE code = 'vllm';
   ```

**数据库配置**:
```sql
SELECT code, base_url, enabled FROM providers WHERE code = 'vllm';
-- 当前: vllm | http://127.0.0.1:8000/v1 | t
```

**风险**: 数据库已启用但服务未启动 → 路由失败 → **用户请求 500**

---

## 🔧 批量检查脚本

```bash
#!/bin/bash
# 文件: scripts/monitoring/check-local-providers.sh
# 用途: 批量检查本地推理服务健康状态

set -euo pipefail

echo "=== 本地推理服务健康检查 ==="
echo

# Ollama
echo -n "Ollama (11434): "
if curl -s -m 3 http://localhost:11434/api/tags | jq -e '.models' >/dev/null 2>&1; then
    COUNT=$(curl -s -m 3 http://localhost:11434/api/tags | jq -r '.models | length' 2>/dev/null || echo "?")
    echo "✅ OK ($COUNT models)"
else
    echo "❌ FAIL"
fi

# LlamaCpp
echo -n "LlamaCpp (8082): "
RESPONSE=$(curl -s -m 3 http://localhost:8082/v1/models 2>&1 || true)
if echo "$RESPONSE" | grep -q '"object"'; then
    echo "✅ OK"
else
    echo "❌ FAIL ($(echo "$RESPONSE" | head -c 60))"
fi

# LM Studio
echo -n "LM Studio (1234): "
RESPONSE=$(curl -s -m 3 http://localhost:1234/v1/models 2>&1 || true)
if echo "$RESPONSE" | grep -q '"object"'; then
    echo "✅ OK"
else
    echo "❌ FAIL (no response)"
fi

# MLX
echo -n "MLX (8086): "
MODELS=$(curl -s -m 3 http://localhost:8086/v1/models 2>/dev/null | jq -r '.data[].id' 2>/dev/null || true)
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
echo "=== 数据库配置 (providers 表) ==="
if command -v docker >/dev/null 2>&1 && docker ps --filter name=llm-gateway-pg --format '{{.Names}}' | grep -q llm-gateway-pg; then
    docker exec llm-gateway-pg sh -c 'psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -c "SELECT code, base_url, enabled FROM providers WHERE code IN ('"'"'llamacpp'"'"', '"'"'lmstudio'"'"', '"'"'mlx'"'"', '"'"'ollama'"'"') ORDER BY code;"' 2>/dev/null || echo "⚠️  数据库查询失败"
else
    echo "⚠️  llm-gateway-pg 容器未运行，跳过数据库检查"
fi

echo
echo "=== 建议 ==="
echo "- enabled=true 但服务未启动的 provider 会导致路由失败"
echo "- 部署前必须确保所有 enabled provider 对应服务已启动"
``````

**使用**:
```bash
chmod +x scripts/monitoring/check-local-providers.sh
./scripts/monitoring/check-local-providers.sh
```

---

## 🚨 部署前强制检查

**部署 211/154/245 前必须执行**:
1. **在目标机器**运行批量检查脚本（注意: 8082/8086/1234/8000 这几个本地服务都是**部署目标机自己的**，本机检查通过不代表目标机通过）
2. 确认所有 enabled=true 的 provider 对应服务**已启动且返回正确格式**
3. 对于未启动的服务:
   - **方案 A**: 启动服务（推荐；注意 llamacpp:8082 与 whisper-cpp-large 撞端口、mlx 应改指 8080，见上文 v1.1 订正）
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
- **发现逻辑**: `discovery/`（仓库根目录，`internal/discovery/` 从未存在）

---

## 📝 变更记录

| 日期 | 版本 | 变更内容 | 作者 |
|------|------|----------|------|
| 2026-12-02 | 1.0 | 初版，基于 2026-12-02 批判审计发现 | 网关运维团队 |
| 2026-12-02 | 1.1 | 根因订正: 8082=whisper 占用（撞端口）、8086=macos-say TTS 占用、LM Studio 未安装、新增 vllm 条目；订正后处置方案 A/B 均给出可执行路径；明确"不杀在途 whisper/TTS 进程" | MCode 审计会话 |
