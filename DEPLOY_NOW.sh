#!/usr/bin/env bash
#
# 立即部署到 211 服务器 - 执行脚本
#
# 此脚本是 deploy-and-test-211-auto-routing.sh 的简化版本
# 专为快速执行设计
#

set -e

echo "════════════════════════════════════════════════════════════════"
echo "  ✅ Auto 模型路由修复 - 211 服务器部署"
echo "════════════════════════════════════════════════════════════════"
echo ""

# 检查是否在项目根目录
if [ ! -f "scripts/deploy-and-test-211-auto-routing.sh" ]; then
  echo "❌ 错误:请在项目根目录执行此脚本"
   echo "  cd /path/to/llm-gateway-go-cursor"
    exit 1
fi

# 确认执行
echo "📋 准备部署到 211 服务器 (192.168.6.211)"
echo""
echo "  修复: Auto 模型路由自动切换"
echo "   Commit: 0bd3ac2b91 + 文档"
echo "   测试: 3 个功能验证"
echo ""
read -p"是否继续?(y/N) " -n 1-r
echo ""

if [[ ! $REPLY =~ ^[Yy]$ ]]; then
 echo "取消部署"
    exit 0
fi

#执行完整的部署测试脚本
echo ""
echo "▶ 开始执行部署和测试..."
echo ""

exec ./scripts/deploy-and-test-211-auto-routing.sh
