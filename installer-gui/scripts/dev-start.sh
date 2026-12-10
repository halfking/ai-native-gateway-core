#!/bin/bash

# LLM Gateway Installer GUI - 开发环境启动脚本

set -e

PROJECT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
FRONTEND_DIR="$PROJECT_DIR/frontend"

echo "🚀 启动 LLM Gateway Installer GUI 开发环境..."
echo ""

# 验证依赖
echo "[1/3] 检查依赖..."
if [ ! -d "$FRONTEND_DIR/node_modules" ]; then
    echo "   安装 npm 依赖..."
    cd "$FRONTEND_DIR"
    npm install
    cd "$PROJECT_DIR"
fi

# 启动前端开发服务器
echo "[2/3] 启动前端开发服务器..."
cd "$FRONTEND_DIR"
npm run dev &
FRONTEND_PID=$!
echo "   前端进程 PID: $FRONTEND_PID"

cd "$PROJECT_DIR"

# 启动 Wails 应用
echo "[3/3] 启动 Wails GUI..."
sleep 2
wails dev

# 清理
kill $FRONTEND_PID 2>/dev/null || true
