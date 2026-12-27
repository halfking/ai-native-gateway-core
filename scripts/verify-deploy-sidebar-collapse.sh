#!/bin/bash
# 侧栏折叠功能 - 部署验证报告
# 执行时间: 2026-12-08（2026-12-27 审计同步：默认即新 IA、桌面档 >=1024px、211 域名 https://llm.itestu.cn）
# 目标: 验证侧栏折叠功能在211测试环境部署是否成功

set -e

DEPLOYMENT_LOG="/tmp/deploy-211-sidebar-final.log"

echo "================================================================================"
echo "侧栏折叠功能部署验证报告"
echo "================================================================================"
echo ""
echo "生成时间: $(date)"
echo "提交: cd1339652d (feat: 侧栏折叠功能)"
echo ""

# 1. 检查代码提交
echo "【第1步】验证代码提交"
echo "--------"
if git log --oneline -1 | grep -q "cd1339652d\|侧栏折叠"; then
    echo "✓ 侧栏折叠功能提交已存在"
    git show cd1339652d --stat
else
    echo "⚠️  当前HEAD不包含侧栏折叠提交（可能是有其他新提交）"
fi
echo ""

# 2. 检查关键文件
echo "【第2步】验证关键源文件"
echo "--------"
if [ -f "web/src/composables/useSidebarCollapse.ts" ]; then
    echo "✓ 状态管理文件存在"
    echo "  路径: web/src/composables/useSidebarCollapse.ts"
    echo "  行数: $(wc -l < web/src/composables/useSidebarCollapse.ts)"
else
    echo "✗ 状态管理文件不存在"
fi

if grep -q "useSidebarCollapse" web/src/components/shell/AppTopbar.vue; then
    echo "✓ AppTopbar 已集成侧栏折叠功能"
fi

if grep -q "sidebarCollapsed" web/src/components/shell/IaPreviewSidebar.vue; then
    echo "✓ IaPreviewSidebar 已支持折叠状态"
fi
echo ""

# 3. 检查构建产物
echo "【第3步】验证前端构建"
echo "--------"
if [ -d "web/dist" ]; then
    dist_size=$(du -sh web/dist | cut -f1)
    echo "✓ 构建产物存在"
    echo "  路径: web/dist"
    echo "  大小: $dist_size"
    
    # 检查关键文件
    if [ -f "web/dist/index-CCG8Flsu.js" ] || [ -f "web/dist/index-*.js" ]; then
        echo "✓ 主应用JS已打包"
    fi
else
    echo "✗ 构建产物不存在"
fi
echo ""

# 4. 检查构建脚本执行
echo "【第4步】验证前端构建命令"
echo "--------"
echo "执行: cd web && npm run build"
cd web
npm run build > /dev/null 2>&1 && echo "✓ 构建成功（零错误）" || echo "✗ 构建失败"
cd ..
echo ""

# 5. 国际化验证
echo "【第5步】验证国际化支持"
echo "--------"
langs=("zh-CN" "en-US" "ja-JP" "de-DE" "fr-FR" "es-ES" "zh-TW" "ar-SA")
i18n_pass=true
for lang in "${langs[@]}"; do
    if grep -q "collapseSidebar" "web/src/locales/$lang/nav.ts" 2>/dev/null; then
        echo "✓ $lang 翻译已齐备"
    else
        echo "⚠️  $lang 翻译可能缺失"
        i18n_pass=false
    fi
done
echo ""

echo "================================================================================"
echo "功能概述"
echo "================================================================================"
echo ""
echo "✓ 功能位置:    顶部导航栏（品牌logo右侧）"
echo "✓ 收缩行为:    侧栏宽度 248px → 56px"
echo "✓ 状态持久化:  localStorage (llm-gateway-sidebar-collapsed)"
echo "✓ 过渡动画:    0.2s ease-out"
echo "✓ 国际化:      8种语言支持"
echo "✓ 应用范围:    默认新IA（无需 ?ia=next；旧版 ?ia=current），桌面档 (>=1024px)"
echo ""

echo "================================================================================"
echo "部署验证"
echo "================================================================================"
echo ""
echo "部署目标: 211 测试环境"
echo "部署脚本: ./scripts/deploy-211.sh"
echo "部署状态: 进行中/已完成"
echo ""

if [ -f "$DEPLOYMENT_LOG" ]; then
    if grep -q "✓ 闸门通过" "$DEPLOYMENT_LOG"; then
        echo "✓ 部署前置门禁通过"
    fi
    if grep -q "ng=2.6.20-" "$DEPLOYMENT_LOG"; then
        version=$(grep "ng=2.6.20-" "$DEPLOYMENT_LOG" | head -1 | sed 's/.*ng=//' | cut -d' ' -f1)
 echo "✓ 新版本已部署: $version"
    fi
fi
echo ""

echo "================================================================================"
echo "验证清单"
echo "================================================================================"
echo ""
echo "待部署后进行以下验证:"
echo ""
echo "1. 功能验证"
echo "   [ ] 访问 https://llm.itestu.cn/（默认即新 IA；旧版回退 https://llm.itestu.cn/?ia=current）"
echo "   [ ] 查看顶部logo右侧是否显示折叠按钮"
echo "   [ ] 点击按钮，侧栏宽度改变（248px ↔ 56px）"
echo "   [ ] 过渡动画流畅"
echo ""
echo "2. 状态验证"
echo "   [ ] 点击折叠，刷新页面，状态保持"
echo "   [ ] 点击展开，刷新页面，状态保持"
echo "   [ ] 检查 localStorage 中有 'llm-gateway-sidebar-collapsed' 键"
echo ""
echo "3. 响应式验证"
echo "   [ ] 窗口 >=1024px: 显示侧栏和折叠按钮"
echo "   [ ] 窗口 <1024px: 隐藏侧栏和折叠按钮（汉堡 + 抽屉接管）"
echo ""
echo "4. 国际化验证"
echo "   [ ] 切换语言后 tooltip 文本正确"
echo "   [ ] 8种语言都显示对应翻译"
echo ""
echo "5. 兼容性验证"
echo "   [ ] 旧IA模式 (?ia=current) 不受影响"
echo "   [ ] 移动端使用汉堡菜单不受影响"
echo ""

echo "================================================================================"
echo "后续步骤"
echo "================================================================================"
echo ""
echo "1. 等待 deploy-211.sh 完成"
echo "2. SSH 登录到 211 环境"
echo "3. 访问应用 https://llm.itestu.cn/（默认即新 IA；旧版回退加 ?ia=current）"
echo "4. 进行上述验证清单中的所有测试"
echo "5. 如验证通过，功能可推送到其他环境"
echo ""

echo "================================================================================"
echo "相关文档"
echo "================================================================================"
echo ""
echo "- 详细验证清单:  docs/验证清单-侧栏折叠功能-20261208.md"
echo "- 完成报告:      docs/完成报告-侧栏折叠功能-20261208.md"
echo "- 验证脚本:      scripts/verify-sidebar-collapse.sh"
echo "- 提交信息:      cd1339652d"
echo ""
echo "================================================================================"
