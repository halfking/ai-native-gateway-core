#!/bin/bash

# LLM Gateway Installer GUI - 项目验证脚本
# 检查所有必需文件和依赖

set -e

PROJECT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
PASS_COUNT=0
FAIL_COUNT=0

# 颜色定义
GREEN='\033[0;32m'
RED='\033[0;31m'
YELLOW='\033[1;33m'
NC='\033[0m' # No Color

echo "================================"
echo "LLM Gateway Installer GUI 项目验证"
echo "================================"
echo ""

# 检查函数
check_file() {
    local file=$1
    local name=$2
    if [ -f "$PROJECT_DIR/$file" ]; then
        echo -e "${GREEN}✅${NC} $name"
        ((PASS_COUNT++))
    else
        echo -e "${RED}❌${NC} $name (缺失: $file)"
 ((FAIL_COUNT++))
    fi
}

check_dir() {
    local dir=$1
    local name=$2
    if [ -d "$PROJECT_DIR/$dir" ]; then
 echo -e "${GREEN}✅${NC} $name"
 ((PASS_COUNT++))
    else
        echo -e "${RED}❌${NC} $name (缺失: $dir)"
        ((FAIL_COUNT++))
    fi
}

echo "🔍 检查项目结构..."
echo ""

# 配置文件
check_file "frontend/package.json" "前端 package.json"
check_file "frontend/vite.config.ts" "Vite 配置"
check_file "frontend/tsconfig.json" "TypeScript 配置"
check_file "frontend/index.html" "HTML 入口"
check_file "wails.json" "Wails 配置"
check_file "go.mod" "Go 模块定义"
check_file "cmd/gui/main.go" "Go 应用入口"

echo ""
echo "📦 检查前端源代码..."
echo ""

# 核心文件
check_file "frontend/src/main.ts" "Vue 应用入口"
check_file "frontend/src/App.vue" "根组件"
check_file "frontend/src/stores/installer.ts" "Pinia Store"
check_file "frontend/src/composables/useWails.ts" "Wails Composable"
check_file "frontend/src/composables/useValidation.ts" "验证 Composable"
check_file "frontend/src/assets/styles/global.css" "全局样式"

# 组件文件
check_file "frontend/src/components/StepNavigation.vue" "步骤导航组件"
check_file "frontend/src/components/steps/WelcomeStep.vue" "欢迎页"
check_file "frontend/src/components/steps/LicenseStep.vue" "许可页"
check_file "frontend/src/components/steps/PathSelectStep.vue" "路径选择页"
check_file "frontend/src/components/steps/ModeSelectStep.vue" "模式选择页"
check_file "frontend/src/components/steps/ConfigFormStep.vue" "配置表单页"
check_file "frontend/src/components/steps/PasswordFormStep.vue" "密码设置页"
check_file "frontend/src/components/steps/InstallingStep.vue" "安装进度页"
check_file "frontend/src/components/steps/CompleteStep.vue" "完成页"

echo ""
echo "📂 检查目录结构..."
echo ""

check_dir "frontend/src" "前端源代码目录"
check_dir "frontend/src/stores" "状态管理目录"
check_dir "frontend/src/composables" "Composables 目录"
check_dir "frontend/src/components" "组件目录"
check_dir "frontend/src/components/steps" "步骤组件目录"
check_dir "frontend/src/assets" "资源目录"
check_dir "cmd/gui" "GUI 应用目录"
check_dir "scripts" "脚本目录"

echo ""
echo "📄 检查文档..."
echo ""

check_file "PHASE2-IMPLEMENTATION.md" "实现指南"
check_file "PHASE2-COMPLETION-REPORT.md" "完成报告"
check_file "scripts/init-project.sh" "初始化脚本"
check_file "scripts/dev-start.sh" "开发启动脚本"

echo ""
echo "================================"
echo "验证结果："
echo "================================"
echo -e "${GREEN}✅ 通过${NC}: $PASS_COUNT"
echo -e "${RED}❌ 失败${NC}: $FAIL_COUNT"

if [ $FAIL_COUNT -eq 0 ]; then
    echo ""
    echo -e "${GREEN}🎉 所有检查通过！项目结构完整。${NC}"
    echo ""
    echo "快速开始："
    echo "  bash scripts/init-project.sh    # 初始化项目"
    echo "  bash scripts/dev-start.sh       # 启动开发环境"
    exit 0
else
    echo ""
    echo -e "${RED}⚠️ 检查失败！请检查缺失的文件。${NC}"
    exit 1
fi
