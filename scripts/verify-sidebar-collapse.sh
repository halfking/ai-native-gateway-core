#!/bin/bash
# 侧栏折叠功能验证脚本
# 用途：快速验证侧栏折叠功能是否正常工作

set -e

echo "==================================================================="
echo "侧栏折叠功能验证脚本"
echo "==================================================================="
echo ""

# 检查是否在正确的目录
if [ ! -f "web/package.json" ]; then
    echo "❌ 错误：请在项目根目录运行此脚本"
    exit 1
fi

echo "✓ 当前目录正确"
echo ""

# 检查提交是否存在
if ! git log --oneline -1 | grep -q "cd1339652d\|侧栏折叠"; then
    echo "⚠️  警告：当前HEAD可能不包含侧栏折叠功能的提交"
    git log --oneline -1
    echo ""
fi

# 检查关键文件是否存在
echo "检查关键文件..."
files=(
    "web/src/composables/useSidebarCollapse.ts"
    "web/src/components/shell/IaPreviewSidebar.vue"
    "web/src/components/shell/AppTopbar.vue"
)

for file in "${files[@]}"; do
    if [ -f "$file" ]; then
        echo "  ✓ $file"
    else
        echo "  ❌ $file 不存在"
        exit 1
    fi
done
echo ""

# 检查构建
echo "执行前端构建..."
cd web
npm run build > /tmp/sidebar-collapse-build.log 2>&1

if [ $? -eq 0 ]; then
    echo "  ✓ 前端构建成功"
else
    echo "  ❌ 前端构建失败，查看日志: /tmp/sidebar-collapse-build.log"
    exit 1
fi
cd ..
echo ""

# 检查构建产物
echo "检查构建产物..."
if [ -d "web/dist" ]; then
    dist_size=$(du -sh web/dist | cut -f1)
    echo "  ✓ dist 目录存在，大小: $dist_size"
else
    echo "  ❌ dist 目录不存在"
    exit 1
fi
echo ""

echo "==================================================================="
echo "✅ 所有检查通过！"
echo "==================================================================="
echo ""
echo "下一步验证方式："
echo ""
echo "方式1: 本地开发服务器（推荐）"
echo "  cd web && npm run dev"
echo "  然后访问: http://localhost:5173/（默认即新 IA；旧版回退加 ?ia=current）"
echo ""
echo "方式2: 部署到测试环境"
echo "  ./scripts/deploy-211.sh  # 或其他测试环境"
echo ""
echo "方式3: 本地部署（需要数据库）"
echo "  ./scripts/deploy-local.sh deploy"
echo ""
echo "功能验证要点："
echo "  1. 访问默认入口（无需 ?ia=next）进入新IA模式"
echo "  2. 查看顶部logo右侧是否有折叠按钮"
echo "  3. 点击按钮测试折叠/展开"
echo "  4. 刷新页面验证状态持久化"
echo "  5. 切换语言验证国际化"
echo ""
echo "详细验证清单: docs/验证清单-侧栏折叠功能-20261208.md"
echo "==================================================================="
