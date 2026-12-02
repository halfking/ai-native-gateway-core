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
