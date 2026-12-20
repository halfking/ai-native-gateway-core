#!/bin/bash
# 211 部署与 E2E 测试脚本
# Deploy gateway with infraproxy to 211 and run E2E tests

set -euo pipefail

HOST="192.168.31.211"
GATEWAY_DIR="/opt/kaixuan/llm-gateway"

echo "=== 211 Gateway Infraproxy 部署与测试 ==="
echo ""

# Step 1: 编译新版本 gateway
echo "Step 1: 编译 gateway (带 infraproxy)..."
cd ~/workspace/ai-native-tools/llm-gateway/llm-gateway-go-orca
GOOS=linux GOARCH=amd64 go build -o dist/gateway-linux-amd64 ./cmd/gateway
echo "✓ 编译完成"
echo ""

# Step 2: 上传到 211
echo "Step 2: 上传到 211..."
scp dist/gateway-linux-amd64 ${HOST}:/tmp/gateway-new
echo "✓ 上传完成"
echo ""

# Step 3: 配置环境变量
echo "Step 3: 配置 infraproxy 环境变量..."
ssh ${HOST} << 'EOF'
cd /opt/kaixuan/llm-gateway/config
# 备份现有配置
cp .env .env.backup.$(date +%Y%m%d_%H%M%S)

# 添加 infraproxy 配置
if ! grep -q "INFRASTRUCTURE_PROXY_ENABLED" .env; then
    cat >> .env << 'ENVEOF'

# Infrastructure Proxy Configuration (Added $(date +%Y-%m-%d))
INFRASTRUCTURE_PROXY_ENABLED=true
MEMORA_URL=http://acc-pg17:12113
# IDENTITY_SHARED_SECRET 已在上方配置
ENVEOF
    echo "✓ 配置已添加到 .env"
else
    echo "✓ 配置已存在"
fi
EOF
echo ""

# Step 4: 部署新版本（蓝绿切换）
echo "Step 4: 部署新版本..."
ssh ${HOST} << 'EOF'
cd /opt/kaixuan/llm-gateway

# 停止当前服务
./stop.sh

# 备份当前版本
if [ -f bin/gateway ]; then
    cp bin/gateway bin/gateway.backup.$(date +%Y%m%d_%H%M%S)
fi

# 部署新版本
mv /tmp/gateway-new bin/gateway
chmod +x bin/gateway

# 启动服务
./start.sh

# 等待启动
sleep 5

# 检查服务状态
./status.sh
EOF
echo "✓ 部署完成"
echo ""

# Step 5: E2E 测试
echo "Step 5: E2E 测试..."
echo ""

# 5.1 健康检查
echo "Test 1: 健康检查..."
HEALTH_RESULT=$(curl -s https://llm.itestu.cn/api/v1/infrastructure/health | jq -r '.status' 2>/dev/null || echo "failed")
if [ "$HEALTH_RESULT" = "ok" ]; then
    echo "✓ 健康检查通过"
else
    echo "✗ 健康检查失败: $HEALTH_RESULT"
fi
echo ""

# 5.2 语义搜索测试
echo "Test 2: 语义搜索 - 查询211服务器..."
# 需要有效的 API Key，这里使用占位符
API_KEY="${LLM_GATEWAY_API_KEY:-sk-test}"
SEARCH_RESULT=$(curl -s -X POST https://llm.itestu.cn/api/v1/infrastructure/query \
    -H "Authorization: Bearer $API_KEY" \
    -H "Content-Type: application/json" \
    -d '{"query":"211服务器信息","limit":3}' | jq -r '.count' 2>/dev/null || echo "0")

if [ "$SEARCH_RESULT" -gt 0 ]; then
    echo "✓ 语义搜索成功，返回 $SEARCH_RESULT 条结果"
else
    echo "✗ 语义搜索失败或无结果"
fi
echo ""

# 5.3 服务器查询测试
echo "Test 3: 精确查询 - server-211..."
SERVER_RESULT=$(curl -s "https://llm.itestu.cn/api/v1/infrastructure/server?identifier=211" \
    -H "Authorization: Bearer $API_KEY" | jq -r '.id' 2>/dev/null || echo "null")

if [ "$SERVER_RESULT" = "server-211" ]; then
    echo "✓ 服务器查询成功"
else
    echo "✗ 服务器查询失败"
fi
echo ""

# 5.4 服务查询测试
echo "Test 4: 服务查询 - memora..."
SERVICE_RESULT=$(curl -s "https://llm.itestu.cn/api/v1/infrastructure/service?identifier=memora" \
    -H "Authorization: Bearer $API_KEY" | jq -r '.id' 2>/dev/null || echo "null")

if [ "$SERVICE_RESULT" = "service-memora" ]; then
    echo "✓ 服务查询成功"
else
    echo "✗ 服务查询失败"
fi
echo ""

# Step 6: 检查日志
echo "Step 6: 检查 gateway 日志..."
ssh ${HOST} "tail -50 /opt/kaixuan/llm-gateway/logs/gateway.log | grep -i 'infrastructure\|infraproxy' || echo 'No infrastructure logs found'"
echo ""

# 总结
echo "=== 部署与测试完成 ==="
echo ""
echo "下一步："
echo "1. 如测试失败，检查日志: ssh ${HOST} 'tail -100 /opt/kaixuan/llm-gateway/logs/gateway.log'"
echo "2. 验证配置: ssh ${HOST} 'cat /opt/kaixuan/llm-gateway/config/.env | grep INFRA'"
echo "3. 手动测试: 使用有效的 API Key 进行完整测试"
echo ""
echo "测试命令："
echo "curl -X POST https://llm.itestu.cn/api/v1/infrastructure/query \\"
echo "  -H 'Authorization: Bearer \$YOUR_API_KEY' \\"
echo "  -d '{\"query\":\"memora部署在哪里\"}'"
