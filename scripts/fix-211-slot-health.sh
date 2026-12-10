#!/usr/bin/env bash
# 快速修复 211 槽位健康问题的脚本
# 用法: bash scripts/fix-211-slot-health.sh [--auto]

set -euo pipefail

AUTO_FIX=0
if [[ "${1:-}" == "--auto" ]]; then
    AUTO_FIX=1
fi

SSH_TARGET="${DD_SSH_TARGET:-211}"
SLOT_A_PORT="${DD_SLOT_A_PORT:-8781}"
SLOT_B_PORT="${DD_SLOT_B_PORT:-8783}"

echo "=== 211 槽位健康自动修复 ==="
echo

# 确认 SSH 连接
if ! ssh -o ConnectTimeout=5 -o BatchMode=yes "$SSH_TARGET" "echo 'connected'" &>/dev/null; then
    echo "尝试使用 211-mesh..."
    SSH_TARGET="211-mesh"
    if ! ssh -o ConnectTimeout=20 -o BatchMode=yes "$SSH_TARGET" "echo 'connected'" &>/dev/null; then
        echo "✗ 无法连接到 211，请检查网络"
        exit 1
    fi
fi

echo "✓ SSH 连接正常 ($SSH_TARGET)"
echo

# 获取当前活跃槽
echo "检查 nginx upstream 配置..."
UPSTREAM_PORT=$(ssh "$SSH_TARGET" "
    conf_file='/etc/nginx/conf.d/ns-gateway-211.conf'
    [[ -f \"\$conf_file\" ]] || exit 1
    awk '
        /^[[:space:]]*upstream[[:space:]]+ns_llm_gateway_upstream/ { in_block=1 }
        in_block && /^[[:space:]]*server[[:space:]]+127\.0\.0\.1:/ {
            if (\$0 !~ /^[[:space:]]*#/) {
                match(\$0, /127\.0\.0\.1:([0-9]+)/, arr)
                if (arr[1] != \"\") print arr[1]
            }
        }
        in_block && /^[[:space:]]*}/ { in_block=0 }
    ' \"\$conf_file\" | head -1
" 2>/dev/null || echo "")

if [[ -z "$UPSTREAM_PORT" ]]; then
    echo "✗ 无法读取 upstream 端口"
    exit 1
fi

if [[ "$UPSTREAM_PORT" == "$SLOT_A_PORT" ]]; then
    ACTIVE_SLOT="a"
elif [[ "$UPSTREAM_PORT" == "$SLOT_B_PORT" ]]; then
    ACTIVE_SLOT="b"
else
    echo "✗ upstream 端口 $UPSTREAM_PORT 不是已知的槽位端口"
    exit 1
fi

echo "✓ 活跃槽: $ACTIVE_SLOT (端口 $UPSTREAM_PORT)"
echo

# 检查容器状态
echo "检查容器 llm-gateway-211-$ACTIVE_SLOT..."
CONTAINER_STATUS=$(ssh "$SSH_TARGET" "
    docker inspect llm-gateway-211-$ACTIVE_SLOT --format '{{.State.Status}}' 2>/dev/null || echo 'not_found'
")

if [[ "$CONTAINER_STATUS" == "not_found" ]]; then
    echo "✗ 容器不存在"
    echo
    echo "需要完整部署或回滚。建议："
    echo "  bash scripts/deploy-211.sh --rollback $ACTIVE_SLOT"
    exit 1
fi

echo "  容器状态: $CONTAINER_STATUS"

# 如果容器未运行，尝试启动
if [[ "$CONTAINER_STATUS" != "running" ]]; then
    echo "  容器未运行，尝试启动..."
    
    if [[ $AUTO_FIX -eq 1 ]]; then
        ssh "$SSH_TARGET" "docker start llm-gateway-211-$ACTIVE_SLOT" >/dev/null 2>&1
        echo "  ✓ 已发送启动命令"
    else
        echo
        echo "建议执行："
        echo "  ssh $SSH_TARGET 'docker start llm-gateway-211-$ACTIVE_SLOT'"
        echo
        echo "或使用自动修复模式："
        echo "  bash scripts/fix-211-slot-health.sh --auto"
        exit 1
    fi
    
    # 等待容器启动
    echo "  等待容器启动..."
    for i in {1..10}; do
        sleep 2
        NEW_STATUS=$(ssh "$SSH_TARGET" "docker inspect llm-gateway-211-$ACTIVE_SLOT --format '{{.State.Status}}' 2>/dev/null || echo 'unknown'")
        if [[ "$NEW_STATUS" == "running" ]]; then
            echo "  ✓ 容器已启动"
            break
        fi
        echo "    ... ($i/10) 状态: $NEW_STATUS"
    done
    
    if [[ "$NEW_STATUS" != "running" ]]; then
        echo "  ✗ 容器启动失败"
        echo
        echo "查看日志："
        echo "  ssh $SSH_TARGET 'docker logs --tail 50 llm-gateway-211-$ACTIVE_SLOT'"
        exit 1
    fi
fi

# 检查健康端点
echo
echo "检查健康端点 /readyz..."

for attempt in {1..30}; do
    HEALTH_STATUS=$(ssh "$SSH_TARGET" "
        response=\$(curl -fsS --max-time 2 'http://127.0.0.1:$UPSTREAM_PORT/readyz' 2>/dev/null) || echo 'FAILED'
        if [[ \"\$response\" != 'FAILED' ]]; then
            http_code=200
            ready_state=\$(echo \"\$response\" | python3 -c 'import sys,json; d=json.load(sys.stdin); print(d.get(\"ready_state\",\"unknown\"))' 2>/dev/null || echo 'unknown')
            echo \"HTTP:\$http_code\"
            echo \"STATE:\$ready_state\"
        else
            echo 'FAILED'
        fi
    " 2>/dev/null || echo "FAILED")
    
    if [[ "$HEALTH_STATUS" == "FAILED" ]]; then
        echo "  尝试 $attempt/30: 连接失败，等待应用启动..."
        sleep 2
        continue
    fi
    
    HTTP_CODE=$(echo "$HEALTH_STATUS" | grep "^HTTP:" | cut -d: -f2)
    READY_STATE=$(echo "$HEALTH_STATUS" | grep "^STATE:" | cut -d: -f2)
    
    if [[ "$HTTP_CODE" == "200" ]] && [[ "$READY_STATE" == "ok" ]]; then
        echo "  ✓ 健康检查通过 (尝试 $attempt/30)"
        echo
        echo "=== 修复完成 ==="
        echo "✓ 槽位 $ACTIVE_SLOT (端口 $UPSTREAM_PORT) 现在健康"
        echo
        echo "可以继续部署："
        echo "  bash scripts/deploy-211.sh"
        exit 0
    else
        echo "  尝试 $attempt/30: HTTP=$HTTP_CODE, ready_state=$READY_STATE (等待 ok)"
        sleep 2
    fi
done

# 超时
echo
echo "✗ 健康检查超时（60秒）"
echo
echo "容器正在运行但未就绪。可能原因："
echo "  1. 数据库连接问题"
echo "  2. Redis 连接问题"
echo "  3. 应用启动时间过长"
echo "  4. 配置错误"
echo
echo "查看日志："
echo "  ssh $SSH_TARGET 'docker logs --tail 100 llm-gateway-211-$ACTIVE_SLOT'"
echo
echo "查看详细诊断："
echo "  bash scripts/diagnose-211-slot-status.sh"

exit 1
