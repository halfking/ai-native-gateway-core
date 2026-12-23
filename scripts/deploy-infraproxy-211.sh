#!/bin/bash
set -euo pipefail

# 211 Gateway Infrastructure Proxy 部署脚本
# 功能: 更新Docker镜像并部署到211生产环境

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
# 专用 Go 构建缓存隔离（仓内统一口径，见 scripts/lib/gocache.sh）
. "$PROJECT_ROOT/scripts/lib/gocache.sh"
gocache_use infraproxy-211
SERVER_211="192.168.31.211"
DEPLOY_PATH="/opt/llm-gateway-go-211"
COMPOSE_PATH="$DEPLOY_PATH/compose"
DOCKER_IMAGE="llm-gateway-211"
CONTAINER_NAME="llm-gateway-211-a"

echo "================================================"
echo "🚀 Gateway Infrastructure Proxy 211部署"
echo "================================================"
echo "时间: $(date '+%Y-%m-%d %H:%M:%S')"
echo "目标: $SERVER_211"
echo ""

# Step 1: 检查本地编译产物
echo "📦 Step 1/6: 检查编译产物..."
if [ ! -f "$PROJECT_ROOT/dist/gateway-linux-amd64" ]; then
    echo "❌ 未找到编译产物，开始编译..."
    cd "$PROJECT_ROOT"
    GOOS=linux GOARCH=amd64 go build -o dist/gateway-linux-amd64 ./cmd/gateway
    echo "✅ 编译完成"
else
    echo "✅ 编译产物已存在: $(du -h "$PROJECT_ROOT/dist/gateway-linux-amd64" | cut -f1)"
fi

# Step 2: 上传二进制到211
echo ""
echo "📤 Step 2/6: 上传二进制到211..."
scp "$PROJECT_ROOT/dist/gateway-linux-amd64" "$SERVER_211:/tmp/gateway-new"
echo "✅ 上传完成"

# Step 3: 备份当前docker-compose配置
echo ""
echo "💾 Step 3/6: 备份docker-compose配置..."
ssh "$SERVER_211" "cd $COMPOSE_PATH && cp docker-compose.yml docker-compose.yml.backup-\$(date +%Y%m%d-%H%M%S)"
echo "✅ 备份完成"

# Step 4: 更新docker-compose.yml添加环境变量
echo ""
echo "⚙️  Step 4/6: 更新docker-compose环境变量..."
ssh "$SERVER_211" bash <<'EOF'
COMPOSE_FILE="/opt/llm-gateway-go-211/compose/docker-compose.yml"

# 检查是否已存在INFRASTRUCTURE配置
if grep -q "INFRASTRUCTURE_PROXY_ENABLED" "$COMPOSE_FILE"; then
    echo "⚠️  配置已存在，跳过"
else
    # 在CASDOOR_ORG_MAPPING_ENABLED行后插入新配置
    sed -i '/CASDOOR_ORG_MAPPING_ENABLED:/a\
\
      # Infrastructure Proxy Configuration\
      INFRASTRUCTURE_PROXY_ENABLED: "true"\
      MEMORA_URL: "http://acc-pg17:12113"' "$COMPOSE_FILE"
    
    echo "✅ 配置已添加"
fi

# 显示更新后的配置
echo ""
echo "当前环境变量配置:"
grep -A 2 "INFRASTRUCTURE_PROXY_ENABLED" "$COMPOSE_FILE" || echo "(配置未找到)"
EOF

# Step 5: 创建新Dockerfile（如果不存在）
echo ""
echo "🏗️  Step 5/6: 准备Docker镜像..."
ssh "$SERVER_211" bash <<'EOF'
cd /opt/llm-gateway-go-211

# 创建Dockerfile（如果不存在）
if [ ! -f "Dockerfile" ]; then
    cat > Dockerfile <<'DOCKERFILE'
FROM registry.itestu.cn/library/alpine:3.18

# 安装基础依赖
RUN apk add --no-cache ca-certificates tzdata

# 设置时区
ENV TZ=Asia/Shanghai

# 创建应用目录
WORKDIR /app

# 复制二进制文件
COPY gateway /app/gateway

# 复制配置文件（如果有）
COPY configs /app/configs

# 暴露端口
EXPOSE 8781

# 运行
CMD ["/app/gateway"]
DOCKERFILE
    echo "✅ Dockerfile已创建"
else
    echo "✅ Dockerfile已存在"
fi

# 复制新二进制到构建目录
cp /tmp/gateway-new ./gateway
chmod +x ./gateway

# 构建Docker镜像
echo ""
echo "🔨 开始构建Docker镜像..."
docker build -t llm-gateway-211 .

# 检查构建结果
if [ $? -eq 0 ]; then
    echo "✅ Docker镜像构建成功"
    docker images | grep llm-gateway-211
else
    echo "❌ Docker镜像构建失败"
    exit 1
fi
EOF

# Step 6: 重启服务
echo ""
echo "🔄 Step 6/6: 重启Gateway服务..."
ssh "$SERVER_211" bash <<'EOF'
cd /opt/llm-gateway-go-211/compose

echo "停止旧容器..."
docker-compose down

echo ""
echo "启动新容器..."
docker-compose up -d

# 等待服务启动
echo ""
echo "等待服务启动（10秒）..."
sleep 10

# 检查容器状态
echo ""
echo "容器状态:"
docker ps | grep llm-gateway-211

# 检查日志
echo ""
echo "最新日志:"
docker logs llm-gateway-211-a --tail 20
EOF

# 验证部署
echo ""
echo "================================================"
echo "✅ 部署完成！"
echo "================================================"
echo ""
echo "🔍 验证步骤:"
echo ""
echo "1. 检查健康状态:"
echo "   curl https://llm.itestu.cn/api/v1/infrastructure/health"
echo ""
echo "2. 查询服务器信息:"
echo "   curl 'https://llm.itestu.cn/api/v1/infrastructure/server?identifier=211' \\"
echo "     -H 'Authorization: Bearer sk-your-key'"
echo ""
echo "3. 语义搜索测试:"
echo "   curl -X POST https://llm.itestu.cn/api/v1/infrastructure/query \\"
echo "     -H 'Authorization: Bearer sk-your-key' \\"
echo "     -d '{\"query\":\"211服务器信息\"}'"
echo ""
echo "4. 查看日志:"
echo "   ssh 192.168.31.211 'docker logs -f llm-gateway-211-a'"
echo ""
echo "================================================"
