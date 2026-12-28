#!/bin/bash
# 部署限流自动回退修复到211
# 对应功能：auto模式下rate_limit触发模型切换
# 关键commit: 32abdcb09d (P0修复) + 48bfcc0ed4 (初始实现)

set -euo pipefail

DEPLOY_HOST="${DEPLOY_HOST:-root@211}"
DEPLOY_PATH="${DEPLOY_PATH:-/opt/llm-gateway}"
TARGET_COMMIT="${TARGET_COMMIT:-main}"

echo "=== 部署限流自动回退修复到211 ==="
echo "目标主机: $DEPLOY_HOST"
echo "部署路径: $DEPLOY_PATH"
echo "目标版本: $TARGET_COMMIT"
echo ""

# 1. 检查当前版本
echo "1. 检查211当前版本..."
CURRENT_VERSION=$(ssh "$DEPLOY_HOST" "cd $DEPLOY_PATH && git log -1 --oneline" 2>/dev/null || echo "无法获取")
echo "   当前版本: $CURRENT_VERSION"
echo ""

# 2. 确认部署
read -p "确认部署？(yes/no): " CONFIRM
if [ "$CONFIRM" != "yes" ]; then
    echo "取消部署"
    exit 0
fi

# 3. 备份当前版本
echo "2. 备份当前版本..."
BACKUP_TAG="backup-$(date +%Y%m%d-%H%M%S)"
ssh "$DEPLOY_HOST" "cd $DEPLOY_PATH && git tag $BACKUP_TAG"
echo "   备份标签: $BACKUP_TAG"
echo ""

# 4. 拉取最新代码
echo "3. 拉取最新代码..."
ssh "$DEPLOY_HOST" "cd $DEPLOY_PATH && git fetch origin && git checkout $TARGET_COMMIT && git pull origin $TARGET_COMMIT"
echo ""

# 5. 验证关键commit存在
echo "4. 验证关键commit..."
if ssh "$DEPLOY_HOST" "cd $DEPLOY_PATH && git log --oneline | grep -q '32abdcb09d\|48bfcc0ed4'"; then
    echo "   ✅ 限流回退修复已包含"
else
    echo "   ❌ 警告：关键commit未找到"
    exit 1
fi
echo ""

# 6. 重启服务
echo "5. 重启网关服务..."
ssh "$DEPLOY_HOST" "systemctl restart llm-gateway"
sleep 5
echo ""

# 7. 健康检查
echo "6. 健康检查..."
if ssh "$DEPLOY_HOST" "systemctl is-active llm-gateway"; then
    echo "   ✅ 服务运行正常"
else
    echo "   ❌ 服务启动失败，回滚..."
    ssh "$DEPLOY_HOST" "cd $DEPLOY_PATH && git checkout $BACKUP_TAG && systemctl restart llm-gateway"
    exit 1
fi
echo ""

echo "=== 部署完成 ==="
echo "新版本: $(ssh "$DEPLOY_HOST" "cd $DEPLOY_PATH && git log -1 --oneline")"
echo ""
echo "下一步："
echo "1. 观察日志: ssh $DEPLOY_HOST 'tail -f /var/log/llm-gateway/gateway.log | grep rate_limit'"
echo "2. 触发测试: 发送model=auto请求并触发rate_limit"
echo "3. 验证指标: 确认出现 'rate_limit: ENTERING model fallback logic' 日志"
echo ""
echo "回滚命令（如需）: ssh $DEPLOY_HOST 'cd $DEPLOY_PATH && git checkout $BACKUP_TAG && systemctl restart llm-gateway'"
