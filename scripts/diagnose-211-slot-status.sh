#!/usr/bin/env bash
# 诊断 211 蓝绿槽位状态的脚本
# 用法: bash scripts/diagnose-211-slot-status.sh

set -euo pipefail

echo "=== 211 蓝绿槽位状态诊断 ==="
echo

# 检查 SSH 连接
echo "[1] 检查 SSH 连接到 211..."
if ssh -o ConnectTimeout=5 -o BatchMode=yes 211 "echo 'SSH 连接正常'" 2>/dev/null; then
    echo "    ✓ SSH 连接正常"
else
    echo "    ✗ SSH 连接失败，尝试 211-mesh..."
    if ssh -o ConnectTimeout=20 -o BatchMode=yes 211-mesh "echo 'SSH mesh 连接正常'" 2>/dev/null; then
        echo "    ✓ SSH mesh 连接正常"
        SSH_TARGET="211-mesh"
    else
        echo "    ✗ 无法连接到 211，请检查网络"
        exit 1
    fi
fi
SSH_TARGET="${SSH_TARGET:-211}"

echo

# 检查 nginx 配置
echo "[2] 检查 nginx upstream 配置..."
UPSTREAM_PORT=$(ssh "$SSH_TARGET" "
    conf_file='/etc/nginx/conf.d/ns-gateway-211.conf'
    if [[ ! -f \"\$conf_file\" ]]; then
        echo 'CONFIG_NOT_FOUND'
        exit 1
    fi
    # 提取 upstream ns_llm_gateway_upstream 块中的 server 端口（排除注释）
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
" 2>/dev/null)

if [[ "$UPSTREAM_PORT" == "CONFIG_NOT_FOUND" ]]; then
    echo "    ✗ nginx 配置文件不存在: /etc/nginx/conf.d/ns-gateway-211.conf"
    exit 1
elif [[ -z "$UPSTREAM_PORT" ]]; then
    echo "    ✗ 无法从 nginx 配置中读取 upstream 端口"
    exit 1
else
    echo "    ✓ nginx upstream 指向端口: $UPSTREAM_PORT"
    if [[ "$UPSTREAM_PORT" == "8781" ]]; then
        ACTIVE_SLOT="a"
        echo "      （活跃槽: a）"
    elif [[ "$UPSTREAM_PORT" == "8783" ]]; then
        ACTIVE_SLOT="b"
        echo "      （活跃槽: b）"
    else
        echo "    ⚠ 警告: 端口 $UPSTREAM_PORT 不是已知的槽位端口（应为 8781 或 8783）"
        ACTIVE_SLOT="unknown"
    fi
fi

echo

# 检查容器状态
echo "[3] 检查容器状态..."
CONTAINER_STATUS=$(ssh "$SSH_TARGET" "
    docker ps -a --format '{{.Names}}\t{{.Status}}\t{{.Ports}}' | grep 'llm-gateway-211-'
" 2>/dev/null || echo "")

if [[ -z "$CONTAINER_STATUS" ]]; then
    echo "    ✗ 未找到任何 llm-gateway-211-* 容器"
else
    echo "$CONTAINER_STATUS" | while IFS=$'\t' read -r name status ports; do
        echo "    容器: $name"
        echo "      状态: $status"
        echo "      端口: $ports"
        
        # 判断是否是活跃槽
        if [[ "$name" == "llm-gateway-211-$ACTIVE_SLOT" ]]; then
            if [[ "$status" == Up* ]]; then
                echo "      ✓ 这是活跃槽，容器正在运行"
            else
                echo "      ✗ 这是活跃槽，但容器未运行！"
            fi
        fi
    done
fi

echo

# 检查健康端点
echo "[4] 检查槽位健康端点..."
for port in 8781 8783; do
    slot=$([ "$port" == "8781" ] && echo "a" || echo "b")
    echo "    检查槽位 $slot (端口 $port)..."
    
    HEALTH_CHECK=$(ssh "$SSH_TARGET" "
        response=\$(curl -fsS --max-time 2 -w '\n%{http_code}' 'http://127.0.0.1:${port}/readyz' 2>/dev/null) || echo 'FAILED'
        if [[ \"\$response\" == 'FAILED' ]]; then
            echo 'FAILED'
        else
            http_code=\${response##*\$'\n'}
            body=\${response%\$'\n'*}
            echo \"HTTP:\$http_code\"
            echo \"BODY:\$body\"
        fi
    " 2>/dev/null || echo "FAILED")
    
    if [[ "$HEALTH_CHECK" == "FAILED" ]]; then
        echo "      ✗ 健康检查失败（连接失败或超时）"
    else
        http_code=$(echo "$HEALTH_CHECK" | grep "^HTTP:" | cut -d: -f2)
        body=$(echo "$HEALTH_CHECK" | grep -v "^HTTP:" | grep -v "^BODY:")
        
        if [[ "$http_code" == "200" ]]; then
            echo "      ✓ HTTP 200"
            echo "      响应: $body"
            
            # 检查是否包含 "ok" 状态
            if echo "$body" | grep -q '"ready_state":"ok"'; then
                echo "      ✓ ready_state: ok"
                if [[ "$port" == "$UPSTREAM_PORT" ]]; then
                    echo "      ✓✓ 这是活跃槽，健康检查通过"
                fi
            else
                echo "      ⚠ ready_state 不是 ok"
            fi
        else
            echo "      ✗ HTTP $http_code（期望 200）"
        fi
    fi
    echo
done

echo "=== 诊断总结 ==="
echo

# 判断是否可以部署
CAN_DEPLOY=1
ERROR_MSGS=()

if [[ -z "$UPSTREAM_PORT" ]] || [[ "$ACTIVE_SLOT" == "unknown" ]]; then
    CAN_DEPLOY=0
    ERROR_MSGS+=("nginx upstream 配置异常")
fi

# 检查活跃槽的健康状态
if [[ -n "$UPSTREAM_PORT" ]] && [[ "$ACTIVE_SLOT" != "unknown" ]]; then
    ACTIVE_HEALTH=$(ssh "$SSH_TARGET" "
        response=\$(curl -fsS --max-time 2 'http://127.0.0.1:${UPSTREAM_PORT}/readyz' 2>/dev/null) || echo 'FAILED'
        if [[ \"\$response\" != 'FAILED' ]]; then
            echo \"\$response\" | python3 -c 'import sys,json; d=json.load(sys.stdin); print(d.get(\"ready_state\",\"unknown\"))'
        else
            echo 'FAILED'
        fi
    " 2>/dev/null || echo "FAILED")
    
    if [[ "$ACTIVE_HEALTH" != "ok" ]]; then
        CAN_DEPLOY=0
        ERROR_MSGS+=("活跃槽 $ACTIVE_SLOT (端口 $UPSTREAM_PORT) 健康检查失败")
    fi
fi

if [[ $CAN_DEPLOY -eq 1 ]]; then
    echo "✓ 系统状态正常，可以进行蓝绿部署"
    echo "  当前活跃槽: $ACTIVE_SLOT (端口 $UPSTREAM_PORT)"
else
    echo "✗ 系统状态异常，无法进行常规蓝绿部署"
    echo
    echo "问题："
    for msg in "${ERROR_MSGS[@]}"; do
        echo "  - $msg"
    done
    echo
    echo "建议的修复步骤："
    echo "  1. 检查活跃槽容器是否在运行："
    echo "     ssh $SSH_TARGET 'docker ps | grep llm-gateway-211'"
    echo
    echo "  2. 如果容器停止了，启动它："
    echo "     ssh $SSH_TARGET 'docker start llm-gateway-211-$ACTIVE_SLOT'"
    echo
    echo "  3. 如果容器损坏，使用回滚命令恢复："
    echo "     bash scripts/deploy-211.sh --rollback $ACTIVE_SLOT"
    echo
    echo "  4. 或者强制部署到候选槽（仅在确认主槽无法恢复时使用）："
    echo "     # 此操作会导致短暂的服务中断"
    echo "     # 请先确保候选槽的镜像存在"
    exit 1
fi
