#!/bin/bash
# GUI 安装程序构建脚本（确保前端与 GUI 编译原子性）
# 用途：防止使用旧前端代码编译 GUI 安装程序
# 作者：龙王
# 日期：2026-12-11

set -e  # 任何命令失败立即退出

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
PROJECT_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
INSTALLER_DIR="$PROJECT_ROOT/installer-gui"
FRONTEND_DIR="$INSTALLER_DIR/frontend"

echo "=== GUI 安装程序构建流水线 ==="
echo "项目根目录: $PROJECT_ROOT"
echo "安装程序目录: $INSTALLER_DIR"
echo ""

# Step 1: 验证前端目录存在
if [ ! -d "$FRONTEND_DIR" ]; then
    echo "❌ 错误：前端目录不存在 $FRONTEND_DIR"
    exit 1
fi

# Step 2: 清理旧的前端构建产物（强制重编译）
echo "📦 Step 1/4: 清理旧前端构建..."
rm -rf "$FRONTEND_DIR/dist"
echo "✅ 旧前端构建已清理"
echo ""

# Step 3: 重新构建前端
echo "🔨 Step 2/4: 重新构建前端..."
cd "$FRONTEND_DIR"
npx vite build
if [ ! -d "$FRONTEND_DIR/dist" ]; then
    echo "❌ 错误：前端构建失败，dist 目录未生成"
    exit 1
fi
FRONTEND_BUILD_TIME=$(stat -f "%Sm" -t "%Y-%m-%d %H:%M:%S" "$FRONTEND_DIR/dist")
echo "✅ 前端构建完成（时间：${FRONTEND_BUILD_TIME}）"
echo ""

# Step 4: 编译 Windows GUI
echo "🪟 Step 3/4: 编译 Windows GUI..."
cd "$INSTALLER_DIR"
/Users/xutaohuang/go/bin/wails build -platform windows/amd64
WINDOWS_EXE="$INSTALLER_DIR/build/bin/LLM-Gateway-Installer.exe"
if [ ! -f "$WINDOWS_EXE" ]; then
    echo "❌ 错误：Windows exe 未生成"
    exit 1
fi
WINDOWS_BUILD_TIME=$(stat -f "%Sm" -t "%Y-%m-%d %H:%M:%S" "$WINDOWS_EXE")
echo "✅ Windows GUI 编译完成（时间：${WINDOWS_BUILD_TIME}）"
echo ""

# Step 5: 编译 macOS GUI
echo "🍎 Step 4/4: 编译 macOS GUI..."
cd "$INSTALLER_DIR"
/Users/xutaohuang/go/bin/wails build -platform darwin/universal
MACOS_APP="$INSTALLER_DIR/build/bin/llm-gateway-installer.app"
if [ ! -d "$MACOS_APP" ]; then
    echo "❌ 错误：macOS app 未生成"
    exit 1
fi
MACOS_BUILD_TIME=$(stat -f "%Sm" -t "%Y-%m-%d %H:%M:%S" "$MACOS_APP")
echo "✅ macOS GUI 编译完成（时间：${MACOS_BUILD_TIME}）"
echo ""

# Step 6: 时间戳验证（确保 GUI 使用最新前端）
echo "🔍 时间戳验证..."
echo "  前端构建: $FRONTEND_BUILD_TIME"
echo "  Windows:  $WINDOWS_BUILD_TIME"
echo "  macOS:    $MACOS_BUILD_TIME"

# 计算时间差（秒）
FRONTEND_TS=$(stat -f "%m" "$FRONTEND_DIR/dist")
WINDOWS_TS=$(stat -f "%m" "$WINDOWS_EXE")
MACOS_TS=$(stat -f "%m" "$MACOS_APP")

if [ $WINDOWS_TS -lt $FRONTEND_TS ] || [ $MACOS_TS -lt $FRONTEND_TS ]; then
    echo "❌ 错误：GUI 编译时间早于前端构建时间（原子性验证失败）"
    exit 1
fi

echo "✅ 原子性验证通过"
echo ""

# Step 7: 生成构建报告
echo "=== 构建报告 ==="
echo "Windows exe: $(ls -lh "$WINDOWS_EXE" | awk '{print $5}')"
echo "macOS app:   $(du -sh "$MACOS_APP" | awk '{print $1}')"
echo ""
echo "✅ 所有 GUI 安装程序构建完成"
echo ""
echo "下一步："
echo "  上传到 154: scp -P 25022 \"$WINDOWS_EXE\" root@154:/var/www/files.kxpms.cn/release/llm-gateway-go/2.6.20/gui/windows/"
echo "  验收测试: 下载并运行 Windows 安装程序"
