#!/bin/bash
# 侧栏折叠功能 - 人工UI验证助手
# 此脚本提供验证指导并收集验证结果

echo "================================================================================"
echo "侧栏折叠功能 - 人工UI验证助手"
echo "================================================================================"
echo ""
echo "开发服务器地址: http://localhost:5173/?ia=next"
echo ""
echo "验证时间: $(date)"
echo ""

# 检查服务器是否在运行
echo "【准备工作】检查开发服务器状态"
echo "--------"
if curl -s -o /dev/null -w "" "http://localhost:5173/" --connect-timeout 2; then
    echo "✓ 开发服务器正在运行"
    echo "  访问地址: http://localhost:5173/?ia=next"
else
    echo "✗ 开发服务器未运行"
    echo "  请先启动: cd web && npm run dev -- --port 5173"
    exit 1
fi
echo ""

echo "================================================================================"
echo "【人工验证清单】- 请在浏览器中逐项完成"
echo "================================================================================"
echo ""

echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
echo "验证项 1: 访问应用并检查按钮可见性"
echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
echo ""
echo "操作步骤:"
echo "  1. 在浏览器中打开: http://localhost:5173/?ia=next"
echo "  2. 如需要，完成登录"
echo "  3. 观察顶部导航栏"
echo ""
echo "预期结果:"
echo "  ✓ 顶部导航栏左侧显示品牌logo"
echo "  ✓ logo右侧显示一个按钮（带Fold图标或Expand图标）"
echo "  ✓ 左侧显示导航侧栏（宽度约248px）"
echo ""
read -p "验证项1是否通过？(y/n): " verify1
echo ""

if [ "$verify1" != "y" ]; then
    echo "⚠️  验证项1未通过，请检查问题后重试"
    exit 1
fi

echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
echo "验证项 2: 测试折叠功能"
echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
echo ""
echo "操作步骤:"
echo "  1. 点击折叠按钮"
echo "  2. 观察侧栏变化"
echo ""
echo "预期结果:"
echo "  ✓ 侧栏宽度从约248px缩小到约56px"
echo "  ✓ 侧栏中的文字消失或隐藏"
echo "  ✓ 有平滑的过渡动画（约0.2秒）"
echo "  ✓ 按钮图标从Fold变为Expand"
echo ""
read -p "验证项2是否通过？(y/n): " verify2
echo ""

if [ "$verify2" != "y" ]; then
    echo "⚠️  验证项2未通过，请检查问题后重试"
    exit 1
fi

echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
echo "验证项 3: 测试展开功能"
echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
echo ""
echo "操作步骤:"
echo "  1. 点击展开按钮（Expand图标）"
echo "  2. 观察侧栏变化"
echo ""
echo "预期结果:"
echo "  ✓ 侧栏宽度从约56px恢复到约248px"
echo "  ✓ 侧栏中的文字重新显示"
echo "  ✓ 有平滑的过渡动画"
echo "  ✓ 按钮图标从Expand变回Fold"
echo ""
read -p "验证项3是否通过？(y/n): " verify3
echo ""

if [ "$verify3" != "y" ]; then
    echo "⚠️  验证项3未通过，请检查问题后重试"
    exit 1
fi

echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
echo "验证项 4: 测试状态持久化"
echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
echo ""
echo "操作步骤:"
echo "  1. 点击折叠按钮使侧栏处于折叠状态"
echo "  2. 刷新页面（F5或Cmd+R）"
echo "  3. 观察侧栏状态"
echo ""
echo "预期结果:"
echo "  ✓ 页面重新加载后，侧栏保持折叠状态（56px）"
echo ""
read -p "验证项4是否通过？(y/n): " verify4
echo ""

if [ "$verify4" != "y" ]; then
    echo "⚠️  验证项4未通过，请检查问题后重试"
    exit 1
fi

echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
echo "验证项 5: 测试localStorage"
echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
echo ""
echo "操作步骤:"
echo "  1. 打开浏览器开发者工具（F12或Cmd+Option+I）"
echo "  2. 进入Application/Storage → Local Storage → http://localhost:5173"
echo "  3. 查找键 'llm-gateway-sidebar-collapsed'"
echo "  4. 点击折叠按钮，观察值的变化"
echo ""
echo "预期结果:"
echo "  ✓ 找到键 'llm-gateway-sidebar-collapsed'"
echo "  ✓ 折叠时值为 'true'"
echo "  ✓ 展开时值为 'false'"
echo ""
read -p "验证项5是否通过？(y/n): " verify5
echo ""

if [ "$verify5" != "y" ]; then
    echo "⚠️  验证项5未通过，请检查问题后重试"
    exit 1
fi

echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
echo "验证项 6: 测试国际化（可选）"
echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
echo ""
echo "操作步骤:"
echo "  1. 切换界面语言（使用语言选择器）"
echo "  2. 悬停在折叠/展开按钮上"
echo "  3. 观察tooltip文字"
echo ""
echo "预期结果:"
echo "  ✓ 中文: 折叠侧边栏 / 展开侧边栏"
echo "  ✓ English: Collapse Sidebar / Expand Sidebar"
echo "  ✓ 其他语言显示对应翻译"
echo ""
read -p "验证项6是否通过？(y/n/skip): " verify6
echo ""

if [ "$verify6" = "n" ]; then
    echo "⚠️  验证项6未通过"
fi

echo ""
echo "================================================================================"
echo "验证结果汇总"
echo "================================================================================"
echo ""

all_passed=true
[ "$verify1" != "y" ] && all_passed=false
[ "$verify2" != "y" ] && all_passed=false
[ "$verify3" != "y" ] && all_passed=false
[ "$verify4" != "y" ] && all_passed=false
[ "$verify5" != "y" ] && all_passed=false

if [ "$all_passed" = true ]; then
    echo "✅ 所有核心验证项通过！"
    echo ""
    echo "功能状态: ✅ 验证完成"
    echo "  ✓ 折叠按钮可见"
    echo "  ✓ 折叠功能正常"
    echo "  ✓ 展开功能正常"
    echo "  ✓ 状态持久化工作"
    echo "  ✓ localStorage正确保存"
    if [ "$verify6" = "y" ]; then
        echo "  ✓ 国际化正常"
    fi
    echo ""
    echo "🎉 侧栏折叠功能验证通过！"
    echo ""
    echo "================================================================================"
    echo "验证完成记录"
    echo "================================================================================"
    echo "验证时间: $(date)" 
    echo "验证者: $(whoami)"
    echo "提交: cd1339652d"
    echo "功能: 侧栏折叠/展开按钮"
    echo "状态: ✅ 完全验证通过"
    echo "================================================================================"
    
    # 保存验证记录
    cat > /tmp/sidebar-collapse-verification-result.txt << EOFRESULT
侧栏折叠功能验证报告
=====================

验证时间: $(date)
验证者: $(whoami)
提交哈希: cd1339652d
服务器: http://localhost:5173

验证结果:
✅ 验证项1: 按钮可见性 - 通过
✅ 验证项2: 折叠功能 - 通过
✅ 验证项3: 展开功能 - 通过
✅ 验证项4: 状态持久化 - 通过
✅ 验证项5: localStorage - 通过
$([ "$verify6" = "y" ] && echo "✅ 验证项6: 国际化 - 通过" || echo "⚠️  验证项6: 国际化 - 跳过")

总体结论: ✅ 功能验证完全通过

签名: __________________
日期: $(date +%Y-%m-%d)
EOFRESULT
    
    echo ""
    echo "验证记录已保存到: /tmp/sidebar-collapse-verification-result.txt"
    echo ""
else
    echo "❌ 部分验证项未通过，请修复后重新验证"
    exit 1
fi
