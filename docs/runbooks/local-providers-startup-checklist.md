# 本地模型服务启动检查清单

**版本** 1.2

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

## 推理内容与回退边界

启用直连前，先核实运行时确实在本机或受管私网执行该模型，且不会转发到云端。内网地址和客户端自报的本地标记都不足以证明这一点。网关依赖可信的供应商配置，无法探知服务内部的二次转发。

| 请求条件 | 网关处理 |
|---|---|
| 鉴权后，所有可能接收该请求的候选均为可信直连 | 跳过模型输入脱敏、提示注入及输出内容检查，保留认证、租户隔离、模型授权、额度、计费和协议校验。内联附件随请求送给本地模型，跳过附件提取、对象存储上传和 URL 改写。 |
| 本地与云端均可尝试，或目标未知 | 从首发起使用受保护的内容。即使首选本地，重读请求体、重试和回退也使用受保护的副本。 |
| 明确的流式能力限制或经授权的凭据硬指定 | 仅按允许的目标判定。聊天候选暂时不可用，之后仍可能恢复。归档内容尚未解析时不按流式能力缩小范围。 |
| 向量和音频接口 | 用实际可尝试的同一组候选判定并重试。保留半开探测，排除缺少密钥、协议不适用或不可尝试的候选。 |
| 图像和视频生成 | 纯本地直连保留提示词。混合或外部候选在第一次发送前统一处理 `prompt` 和 `negative_prompt`，重试复用处理结果。 |
| Bank 安全画像、聊天自动选模或可能进入后台恢复的请求 | 保留内容保护。仅声明恢复能力的同步调用、缺少数据库密钥 ID 而无法入队的静态密钥调用仍可直连。原文请求不会写成可由后台重新选路的恢复任务。 |

检查供应商的 `kind=local`、`category=self_host`、`egress_profile=direct` 和空代理订阅。供应商不能是 Magpie 中转。主地址和原生端点都必须通过本地地址判定，模型驻留标记仅允许空、`unknown` 或 `local`。实际出站模型名必须非空，云转发标记（如 `:cloud`）不享受豁免。详见 [供应商判据](../../provider/local_inference.go) 和 [入口筛选](../../domains/streaming/local_inference.go)。

Chat、Completions、Messages 和 Responses 的受保护请求按协议识别文本字段。例如 Responses 的 `Input` 和 `input` 都会执行脱敏。角色名不决定是否处理消息正文。识别内容类型时忽略大小写和两端空白，兼容扩展中的标准 `text` 和 `content` 字段也会处理。重复的 JSON 键、同一受保护字段的冲突拼写、结构化工具参数中的重复键和超出深度限制的嵌套内容会在出站前返回 HTTP 400。普通对话中展示的 JSON 示例仍按文本处理。图像和视频接口会脱敏每种大小写的提示词字段。向量接口只使用精确匹配的 `input`。纯本地直连路径跳过这些内容检查。

Responses 转换协议时可能从 `text` 切换到 `content`，也可能读取 `arguments`、`output` 或额外的 `messages`。所有可选正文都要处理，回放的消息还包括 `refusal` 拒答文本。对受保护请求，扩展项复用这些字段时应遵循协议类型。例如把 `text` 写成对象或把 `output` 写成数字会返回 HTTP 400。

保护范围由协议字段和生效规则共同决定。不要在自定义元数据、文件或不透明扩展中放入需脱敏的提示词。带签名的 `thinking` 块仍按[现有分级策略](../../security/sanitize/input_protocols.go)处理，命中强凭据时拒绝请求，弱命中时可能原样转发以保持签名有效。

请求一旦携带未脱敏内容，候选刷新、同级重试和协议切换只能使用已固定的供应商、凭据、地址和模型组合。每次按当前候选展开模型映射模板，结果指向其他模型时拒绝该次尝试。切换到 Responses 等协议时，重新绑定顶层模型名，保留嵌套元数据。上下文预算按实际出站内容计算。禁止通过 HTTP 重定向或代理扩大原文去向。若直连失败，请核对供应商记录、端点和模型映射。需要云端处理时，应由客户端重新提交受保护的请求。

向量、语音合成、转写、图像和视频生成在内部调用时也会遵守已有的目标限制。同一地址下换了凭据或模型，仍需重新匹配已允许的组合。找不到匹配项时沿用接口的无可用供应商错误。向量接口只发送校验过的 `input` 字段，忽略与它大小写冲突的副本。

重试与切换通知会在下一次尝试写响应前完成。取消请求后，网关等待正在写入的通知结束，并丢弃后到的通知。定时重试在等待通知发出期间到期时，由通知写入方继续处理该请求，定时器可继续唤醒其他请求。

入口在读取请求前固定规则版本。只有需要缩减历史内容的受保护请求才构建历史检查器。无需缩减的外部请求仍执行输入脱敏。纯本地请求跳过历史检查和记忆预热。

请求日志、失败记录和格式异常记录保留状态、用量和路由证据，省略原文样本及上游错误回显。纯本地请求的流式诊断也会省略异常帧预览、上游返回的自由文本字段、读写错误详情和捕获的 panic 内容。排查时请用请求 ID 关联中断原因、已发送块数和重试结果。入口原始请求归档仍按原有配置执行。该策略不清理历史记录，也不对图片、音频或视频的二进制内容做脱敏。

### 离线验证

在网关仓库根目录运行以下命令。测试使用合成样本、回环 HTTP 服务和临时存储。`TestLocalInferenceHTTPFallback` 覆盖 Chat、Messages、Responses、Gemini、流式响应和大请求归档六条路径，并额外验证字段名、角色名、内容类型和扩展块等兼容写法。首个候选返回 503，测试逐次核对首发、同节点重试和备用节点收到的内容。若云端候选在纯本地判定后才加入，预期该候选收到零次请求。流式响应已开始时，还要检查 SSE 终止帧。其余测试检查内联附件、半开探测、协议切换、代理、重定向及错误回显。

```bash
go test -count=1 -race ./provider ./internal/inferencepath ./internal/memoraprewarm ./domains/dispatch \
  ./domains/streaming ./domains/streaming/executors ./security/sanitize ./upstream \
  -run 'Test(ProtectedProtocolFieldNames|Local|DirectLocal|TrustedCredential|PinLocal|EmbeddingUsesOnlyAttemptedPool|RawInference|ProxyRechecksLocal|AuxiliaryInference|MediaMasks|NodeSwitchNotice|RetryDueWaits|CancelWaitsForActiveNotice|CloseDuringRetryNotice)'
```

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
| 2026-12-27 | 1.2 | 补充可信直连、重试和回退判定、日志与附件边界及离线验证步骤 | Codex |
| 2026-12-02 | 1.0 | 初版，基于 2026-12-02 批判审计发现 | 网关运维团队 |
| 2026-12-02 | 1.1 | 根因订正: 8082=whisper 占用（撞端口）、8086=macos-say TTS 占用、LM Studio 未安装、新增 vllm 条目；订正后处置方案 A/B 均给出可执行路径；明确"不杀在途 whisper/TTS 进程" | MCode 审计会话 |
