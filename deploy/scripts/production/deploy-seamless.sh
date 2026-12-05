#!/usr/bin/env bash
# 此文件是自动生成的包装器
# 实际脚本位于：../../../scripts/deploy-seamless.sh

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ACTUAL_SCRIPT="$SCRIPT_DIR/../../../scripts/deploy-seamless.sh"

if [[ ! -f "$ACTUAL_SCRIPT" ]]; then
    echo "错误：找不到实际脚本 $ACTUAL_SCRIPT"
    exit 1
fi

exec bash "$ACTUAL_SCRIPT" "$@"
