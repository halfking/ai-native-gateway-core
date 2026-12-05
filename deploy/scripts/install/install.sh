#!/usr/bin/env bash
# ============================================================================
# deploy/scripts/install/install.sh - 全新安装包装脚本
# 
# 功能：统一入口，调用 installer 执行全新安装
# 
# 使用方法：
#   bash install.sh --mode lite --skip-prompt
#   bash install.sh --mode full
#   bash install.sh uninstall
#   bash install.sh uninstall --purge
# 
# 注意：
#   - 本脚本是 installer 的包装器，简化调用路径
#   - 所有参数透传给 installer
#   - Windows 用户请使用 install.ps1
# ============================================================================

set -euo pipefail

# ========== 配置 ==========
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../../.." && pwd)"
INSTALLER_DIR="$REPO_ROOT/installer"
INSTALLER_BIN="$INSTALLER_DIR/bin/llm-gw-installer"

# ★★ 专用构建缓存（★ 2026-12-05 L343 轮代收口 ★）★★
# ★ 本脚本在 installer 二进制缺失时会跑 `go build -o … ./cmd/llm-gw-installer`
# ★ ⇒ ⇒ 它是仓内「编译型脚本」⇒ ⇒ 而 `scripts/ursmcheck/gocache_script_family_guard_test.go`
# ★ 的判据③要求：**在作用域内的编译型脚本必须把 GOCACHE 指向专用目录** ⇒ ⇒ 否则
# ★ 它的 go 子进程会往【用户的全局缓存】里写产物（★ 实测单包 `go test ./admin/`
# ★ 就要 846 MB ★）⇒ ⇒ ★ ★ 而【本轮末那门点名了本文件】★ ★
# ★
# ★ 【失败安全】（★ 与 `scripts/run-realdb-gate.sh` 逐字同款 ★）：★ 找不到共享
# ★ 入口 ⇒ ⇒ **不设 GOCACHE**（★ 宁可漏隔离、★ 也不要把 GOCACHE 设成垃圾值
# ★ ⇒ ⇒ 那会让 go 直接报错 ⇒ ⇒ 把脚本弄坏 ★）。
__gocache_dir="$(cd "$(dirname "${BASH_SOURCE[0]:-$0}")" 2>/dev/null && pwd)" || __gocache_dir=""
while [ -n "$__gocache_dir" ] && [ ! -f "$__gocache_dir/scripts/lib/gocache.sh" ] && [ "$__gocache_dir" != "/" ]; do
  __gocache_dir="$(dirname "$__gocache_dir")"
done
if [ -n "$__gocache_dir" ] && [ -f "$__gocache_dir/scripts/lib/gocache.sh" ]; then
  . "$__gocache_dir/scripts/lib/gocache.sh"
  gocache_use install
fi

# 颜色输出
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
RED='\033[0;31m'
BLUE='\033[0;34m'
NC='\033[0m'

log()  { echo -e "${BLUE}[install.sh]${NC} $*"; }
ok()   { echo -e "${GREEN}  ✓${NC} $*"; }
warn() { echo -e "${YELLOW}  ⚠${NC} $*"; }
err()  { echo -e "${RED}  ✗${NC} $*" >&2; }

# ========== 检查 installer ==========
check_installer() {
  if [[ -f "$INSTALLER_BIN" ]]; then
    ok "找到 installer: $INSTALLER_BIN"
    return 0
  fi
  
  warn "installer 二进制不存在，尝试编译..."
  
  if ! command -v go &>/dev/null; then
    err "Go 未安装，无法编译 installer"
    err "请先安装 Go 或使用预编译的二进制"
    return 1
  fi
  
  log "编译 installer..."
  cd "$INSTALLER_DIR"
  go build -o "$INSTALLER_BIN" ./cmd/llm-gw-installer || {
    err "编译失败"
    return 1
  }
  ok "编译成功"
  return 0
}

# ========== 主函数 ==========
main() {
  log "=========================================="
  log "LLM Gateway 全新安装"
  log "=========================================="
  log ""
  log "仓库根目录: $REPO_ROOT"
  log "Installer 目录: $INSTALLER_DIR"
  log ""
  
  # 检查 installer
  if ! check_installer; then
    exit 1
  fi
  
  # 透传所有参数给 installer
  log "执行 installer..."
  log "命令: $INSTALLER_BIN $*"
  log ""
  
  "$INSTALLER_BIN" "$@"
  local exit_code=$?
  
  log ""
  if [[ $exit_code -eq 0 ]]; then
    ok "✅ 操作完成"
  else
    err "❌ 操作失败，退出码: $exit_code"
  fi
  
  exit $exit_code
}

# 运行主函数
main "$@"
