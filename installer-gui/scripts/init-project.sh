#!/bin/bash

# LLM Gateway Installer GUI - 项目初始化脚本
# 用于设置开发环境和验证项目结构

set -e

PROJECT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
FRONTEND_DIR="$PROJECT_DIR/frontend"

echo "================================"
echo "LLM Gateway Installer GUI 项目初始化"
echo "================================"
echo ""

# 检查 Node.js
echo "[1/5] 检查 Node.js 环境..."
if ! command -v node &> /dev/null; then
    echo "❌ Node.js 未安装"
    exit 1
fi
NODE_VERSION=$(node -v)
echo "✅ Node.js $NODE_VERSION"

# 检查 npm
echo "[2/5] 检查 npm 环境..."
if ! command -v npm &> /dev/null; then
    echo "❌ npm 未安装"
    exit 1
fi
NPM_VERSION=$(npm -v)
echo "✅ npm $NPM_VERSION"

# 检查 Go
echo "[3/5] 检查 Go 环境..."
if ! command -v go &> /dev/null; then
    echo "❌ Go 未安装"
    exit 1
fi
GO_VERSION=$(go version | awk '{print $3}')
echo "✅ Go $GO_VERSION"

# 验证项目结构
echo "[4/5] 验证项目结构..."
REQUIRED_FILES=(
    "frontend/src/main.ts"
    "frontend/src/App.vue"
    "frontend/src/stores/installer.ts"
    "frontend/src/composables/useWails.ts"
    "frontend/src/composables/useValidation.ts"
    "frontend/src/components/StepNavigation.vue"
    "frontend/src/components/steps/WelcomeStep.vue"
    "frontend/src/components/steps/LicenseStep.vue"
    "frontend/src/components/steps/PathSelectStep.vue"
    "frontend/src/components/steps/ModeSelectStep.vue"
    "frontend/src/components/steps/ConfigFormStep.vue"
    "frontend/src/components/steps/PasswordFormStep.vue"
    "frontend/src/components/steps/InstallingStep.vue"
    "frontend/src/components/steps/CompleteStep.vue"
    "frontend/index.html"
    "frontend/package.json"
    "frontend/vite.config.ts"
    "frontend/tsconfig.json"
    "cmd/gui/main.go"
    "wails.json"
)

MISSING_FILES=()
for file in "${REQUIRED_FILES[@]}"; do
    if [ ! -f "$PROJECT_DIR/$file" ]; then
        MISSING_FILES+=("$file")
    fi
done

if [ ${#MISSING_FILES[@]} -gt 0 ]; then
    echo "❌ 缺失以下文件:"
    for file in "${MISSING_FILES[@]}"; do
        echo "   - $file"
    done
    exit 1
fi
echo "✅ 所有必需文件存在"

# 安装依赖
echo "[5/5] 安装项目依赖..."
cd "$FRONTEND_DIR"

if [ ! -d "node_modules" ]; then
    echo "   安装 npm 依赖..."
    npm install
else
    echo "   npm 依赖已安装"
fi

cd "$PROJECT_DIR"

if ! grep -q "github.com/wailsapp/wails/v2" go.mod 2>/dev/null; then
    echo "   配置 Go 依赖..."
    go mod tidy
fi

echo ""
echo "================================"
echo "✅ 初始化完成！"
echo "================================"
echo ""
echo "下一步："
echo ""
echo "开发模式："
echo "  cd frontend && npm run dev"
echo "  # 然后在新终端运行:"
echo "  wails dev"
echo ""
echo "构建：
"
echo "  wails build -platform windows -arch amd64"
echo ""
echo "更多信息参见 PHASE2-IMPLEMENTATION.md"
