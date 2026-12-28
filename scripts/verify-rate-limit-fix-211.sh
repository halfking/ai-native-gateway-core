#!/bin/bash
# 验证211上的限流自动回退功能
# 不修改任何状态，仅读取和验证

set -euo pipefail

DEPLOY_HOST="${DEPLOY_HOST:-root@211}"
DEPLOY_PATH="${DEPLOY_PATH:-/opt/llm-gateway}"

echo "=== 验证211限流自动回退功能 ==="
echo "目标主机: $DEPLOY_HOST"
echo ""

# 1. 检查当前版本
echo "1. 检查当前部署版本..."
CURRENT_COMMIT=$(ssh "$DEPLOY_HOST" "cd $DEPLOY_PATH && git log -1 --format='%H %s'" 2>/dev/null || echo "ERROR: 无法连接")
if [ "$CURRENT_COMMIT" = "ERROR: 无法连接" ]; then
    echo "   ❌ 无法连接到211"
    exit 1
fi
echo "   当前commit: $CURRENT_COMMIT"
echo ""

# 2. 检查关键代码是否存在
echo "2. 检查限流回退代码..."
if ssh "$DEPLOY_HOST" "cd $DEPLOY_PATH && grep -q 'rate_limit: ENTERING model fallback logic' domains/streaming/handler.go"; then
    echo "   ✅ 限流回退代码已部署"
    LINE_NUM=$(ssh "$DEPLOY_HOST" "cd $DEPLOY_PATH && grep -n 'rate_limit: ENTERING model fallback logic' domains/streaming/handler.go | cut -d: -f1")
    echo "   位置: handler.go:$LINE_NUM"
else
    echo "   ❌ 限流回退代码未找到"
    echo "   需要部署commit: 32abdcb09d"
    exit 1
fi
echo ""

# 3. 检查关键commit历史
echo "3. 检查关键commit..."
if ssh "$DEPLOY_HOST" "cd $DEPLOY_PATH && git log --oneline -100 | grep -q '32abdcb09d'"; then
    echo "   ✅ P0修复 (32abdcb09d) 已包含"
else
    echo "   ❌ P0修复未部署"
fi

if ssh "$DEPLOY_HOST" "cd $DEPLOY_PATH && git log --oneline -100 | grep -q '48bfcc0ed4'"; then
    echo "   ✅ 初始实现 (48bfcc0ed4) 已包含"
else
    echo "   ❌ 初始实现未部署"
fi
echo ""

# 4. 检查服务状态
echo "4. 检查服务状态..."
if ssh "$DEPLOY_HOST" "systemctl is-active llm-gateway >/dev/null 2>&1"; then
    echo "   ✅ 网关服务运行中"
    UPTIME=$(ssh "$DEPLOY_HOST" "systemctl show llm-gateway -p ActiveEnterTimestamp | cut -d= -f2")
    echo "   启动时间: $UPTIME"
else
    echo "   ❌ 网关服务未运行"
fi
echo ""

# 5. 检查最近日志中是否有限流切换记录
echo "5. 检查最近日志（最近100行）..."
FALLBACK_COUNT=$(ssh "$DEPLOY_HOST" "tail -100 /var/log/llm-gateway/gateway.log 2>/dev/null | grep -c 'rate_limit: ENTERING model fallback logic' || echo 0")
if [ "$FALLBACK_COUNT" -gt 0 ]; then
    echo "   ✅ 发现 $FALLBACK_COUNT 次限流切换记录"
    echo "   最近一次:"
    ssh "$DEPLOY_HOST" "tail -100 /var/log/llm-gateway/gateway.log | grep 'rate_limit: ENTERING model fallback logic' | tail -1"
else
    echo "   ℹ️  最近100行日志中无限流切换记录（可能未触发或日志轮转）"
fi
echo ""

echo "=== 验证完成 ==="
echo ""
echo "下一步建议："
if [ "$FALLBACK_COUNT" -gt 0 ]; then
    echo "✅ 功能已部署且有使用记录，可进一步观测效果"
    echo "   - 查看完整日志: ssh $DEPLOY_HOST 'tail -f /var/log/llm-gateway/gateway.log | grep rate_limit'"
    echo "   - 统计切换次数: ssh $DEPLOY_HOST 'grep \"rate_limit: ENTERING\" /var/log/llm-gateway/gateway.log | wc -l'"
else
    echo "⚠️  代码已部署但未观测到使用，建议："
    echo "   1. 确认是否有auto请求触发rate_limit"
    echo "   2. 主动测试: 发送model=auto请求并模拟429响应"
    echo "   3. 检查日志级别是否为INFO"
fi
