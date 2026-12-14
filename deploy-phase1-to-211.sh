#!/bin/bash
# Phase 1 部署脚本 - 192.168.31.211
# 执行者：QA 工程师
# 日期：2026-12-12

set -e  # 遇到错误立即退出

# ★ 专用构建缓存（2026-12-14 12h 审计轮补）：接仓内共享入口 scripts/lib/gocache.sh
# ★ 的 gocache_use ⇒ ★ 本脚本的 go build 不再写进**用户默认 GOCACHE**
# ★ （失败安全语义与 _fpslot-make-cipher.sh／scripts/ia-preview-up.sh 逐字同款：
# ★   专用目录建不出来或不可写时**不 export** ⇒ ⇒ 宁可漏隔离也不许把脚本弄坏）。
__gocache_dir="$(cd "$(dirname "${BASH_SOURCE[0]:-$0}")" 2>/dev/null && pwd)" || __gocache_dir=""
while [ -n "$__gocache_dir" ] && [ ! -f "$__gocache_dir/scripts/lib/gocache.sh" ] && [ "$__gocache_dir" != "/" ]; do
  __gocache_dir="$(dirname "$__gocache_dir")"
done
if [ -n "$__gocache_dir" ] && [ -f "$__gocache_dir/scripts/lib/gocache.sh" ]; then
  . "$__gocache_dir/scripts/lib/gocache.sh"
  gocache_use script
fi

SERVER="192.168.31.211"
DEPLOY_USER="root"  # 根据实际情况修改
APP_NAME="llm-gateway"
BINARY_NAME="gateway"
BACKUP_DIR="/opt/llm-gateway/backups"
DEPLOY_DIR="/opt/llm-gateway"

echo "=== Phase 1 部署到 ${SERVER} ==="
echo "开始时间: $(date)"

# Step 1: 本地交叉编译
echo ""
echo "Step 1: 本地交叉编译（linux/amd64）..."
# ★ 仓根按脚本自身位置定位（2026-12-14 12h 审计轮补）：原写法硬编码
# ★ `/Users/niuer/workspace/...`（★ 别人的家目录路径 ★）⇒ ★ 本机跑必失败。
cd "$(cd "$(dirname "${BASH_SOURCE[0]:-$0}")" && pwd)"
GOOS=linux GOARCH=amd64 go build -o ${BINARY_NAME}-linux-amd64 ./cmd/server/main.go
if [ $? -ne 0 ]; then
    echo "❌ 编译失败"
    exit 1
fi
echo "✅ 编译成功: ${BINARY_NAME}-linux-amd64"
ls -lh ${BINARY_NAME}-linux-amd64

# Step 2: 备份 211 上旧版本
echo ""
echo "Step 2: 备份 211 上旧版本..."
ssh ${DEPLOY_USER}@${SERVER} "mkdir -p ${BACKUP_DIR} && \
    if [ -f ${DEPLOY_DIR}/${BINARY_NAME} ]; then \
        cp ${DEPLOY_DIR}/${BINARY_NAME} ${BACKUP_DIR}/${BINARY_NAME}.backup.$(date +%Y%m%d%H%M%S); \
        echo '✅ 旧版本已备份'; \
    else \
        echo '⚠️ 未找到旧版本（首次部署？）'; \
    fi"

# Step 3: 上传新二进制
echo ""
echo "Step 3: 上传新二进制到 211..."
scp ${BINARY_NAME}-linux-amd64 ${DEPLOY_USER}@${SERVER}:${DEPLOY_DIR}/${BINARY_NAME}.new
if [ $? -ne 0 ]; then
    echo "❌ 上传失败"
    exit 1
fi
echo "✅ 上传成功"

# Step 4: 应用数据库迁移（如需要）
echo ""
echo "Step 4: 检查数据库迁移..."
echo "⚠️ 请手动确认 V023 迁移是否已应用："
echo "   ssh ${DEPLOY_USER}@${SERVER}"
echo "   psql -U <user> -d <db> -c '\\dt supplier_billing_aggregates'"
read -p "是否已确认迁移完成？(y/n) " -n 1 -r
echo
if [[ ! $REPLY =~ ^[Yy]$ ]]; then
    echo "❌ 请先应用数据库迁移后再继续"
    exit 1
fi

# Step 5: 替换二进制并重启服务
echo ""
echo "Step 5: 替换二进制并重启服务..."
ssh ${DEPLOY_USER}@${SERVER} "cd ${DEPLOY_DIR} && \
    chmod +x ${BINARY_NAME}.new && \
    mv ${BINARY_NAME} ${BINARY_NAME}.old 2>/dev/null || true && \
    mv ${BINARY_NAME}.new ${BINARY_NAME} && \
    systemctl restart ${APP_NAME} && \
    echo '✅ 服务已重启'"

# Step 6: 等待服务启动
echo ""
echo "Step 6: 等待服务启动（10 秒）..."
sleep 10

# Step 7: 验证服务状态
echo ""
echo "Step 7: 验证服务状态..."
ssh ${DEPLOY_USER}@${SERVER} "systemctl status ${APP_NAME} --no-pager | head -20"

# Step 8: 验证 Admin API（需要根据实际认证方式调整）
echo ""
echo "Step 8: 验证 Admin API..."
echo "⚠️ 请手动验证 Admin API："
echo "   curl -H 'Authorization: Bearer <ADMIN_API_KEY>' http://${SERVER}:8781/api/admin/quota/suppliers?tenant_id=test"
echo "   或通过 nginx："
echo "   curl http://${SERVER}/api/admin/quota/suppliers?tenant_id=test"

echo ""
echo "=== 部署完成 ==="
echo "结束时间: $(date)"
echo ""
echo "✅ 部署成功！"
echo ""
echo "📋 验证清单："
echo "1. 服务状态：systemctl status ${APP_NAME}"
echo "2. 日志检查：journalctl -u ${APP_NAME} -f"
echo "3. Admin API GET：测试配额查询"
echo "4. Admin API POST：测试路由模拟"
echo ""
echo "🔧 如需回滚："
echo "   ssh ${DEPLOY_USER}@${SERVER}"
echo "   cd ${DEPLOY_DIR}"
echo "   mv ${BINARY_NAME} ${BINARY_NAME}.failed"
echo "   mv ${BINARY_NAME}.old ${BINARY_NAME}"
echo "   systemctl restart ${APP_NAME}"
