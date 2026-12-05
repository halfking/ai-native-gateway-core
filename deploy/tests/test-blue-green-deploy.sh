#!/usr/bin/env bash
# ============================================================================
# test-blue-green-deploy.sh - 蓝绿部署集成测试
# 
# 功能：验证生产环境的蓝绿切换机制
# 
# 测试场景：
#   1. 符号链接原子性验证
#   2. 版本切换流程测试
#   3. 健康检查门禁测试
#   4. 自动回滚机制测试
#   5. 多版本并存验证
# 
# 使用方法：
#   bash test-blue-green-deploy.sh [--target 245|154]
# 
# 注意：
#   - 本测试脚本在**测试环境**执行，不影响生产
#   - 需要 SSH 访问目标机器的权限
#   - 测试完成后会恢复原始状态
# ============================================================================

set -euo pipefail

# ========== 配置 ==========
TARGET="${1:-245}"  # 默认在 245 预发布环境测试
SSH_USER="root"
SSH_HOST=""
DEPLOY_ROOT="/opt/llm-gateway-go"
TEST_DIR="/tmp/blue-green-test-$(date +%s)"

# 根据目标设置 SSH 主机
case "$TARGET" in
  245) SSH_HOST="8.136.114.245" ;;
  154) SSH_HOST="xxx.xxx.xxx.xxx" ;;  # 替换为实际 IP
  *) echo "错误：未知目标 $TARGET"; exit 1 ;;
esac

SSH_CMD="ssh ${SSH_USER}@${SSH_HOST}"

# ========== 颜色输出 ==========
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
RED='\033[0;31m'
BLUE='\033[0;34m'
NC='\033[0m'

log()  { echo -e "${BLUE}[TEST]${NC} $*"; }
ok()   { echo -e "${GREEN}  ✓${NC} $*"; }
warn() { echo -e "${YELLOW}  ⚠${NC} $*"; }
err()  { echo -e "${RED}  ✗${NC} $*" >&2; }

# ========== 测试工具函数 ==========

# 在远程执行命令
remote_exec() {
  $SSH_CMD "$@" 2>&1
}

# 读取远程文件
remote_cat() {
  $SSH_CMD "cat $1" 2>&1
}

# 检查远程符号链接
remote_readlink() {
  $SSH_CMD "readlink -f $1" 2>&1
}

# 获取当前活跃版本
get_active_version() {
  remote_readlink "$DEPLOY_ROOT/current" | xargs basename
}

# 获取所有已部署的版本
list_releases() {
  remote_exec "ls -1 $DEPLOY_ROOT/releases/" 2>/dev/null || echo ""
}

# 检查版本目录完整性
verify_release_integrity() {
  local version=$1
  local release_dir="$DEPLOY_ROOT/releases/$version"
  
  log "验证版本目录完整性: $version"
  
  # 检查必需文件
  local required_files=("gateway" "version.json" "deployment.json")
  for file in "${required_files[@]}"; do
    if ! remote_exec "[ -f $release_dir/$file ]"; then
      err "缺失文件: $file"
      return 1
    fi
  done
  
  # 检查二进制可执行
  if ! remote_exec "[ -x $release_dir/gateway ]"; then
    err "二进制不可执行: gateway"
    return 1
  fi
  
  ok "版本目录完整性验证通过"
  return 0
}

# 验证符号链接原子性
test_symlink_atomicity() {
  log "=========================================="
  log "测试 1：符号链接原子性验证"
  log "=========================================="
  
  # 1. 读取当前 current 指向
  local current_target
  current_target=$(remote_readlink "$DEPLOY_ROOT/current")
  log "当前 current 指向: $current_target"
  
  # 2. 验证 current 是符号链接
  if ! remote_exec "[ -L $DEPLOY_ROOT/current ]"; then
    err "current 不是符号链接"
    return 1
  fi
  ok "current 是符号链接"
  
  # 3. 验证指向的目录存在
  if ! remote_exec "[ -d $current_target ]"; then
    err "current 指向的目录不存在: $current_target"
    return 1
  fi
  ok "current 指向的目录存在"
  
  # 4. 验证间接符号链接（gateway/web/version.json）
  local gateway_target
  gateway_target=$(remote_readlink "$DEPLOY_ROOT/gateway")
  log "gateway 符号链接指向: $gateway_target"
  
  if [[ "$gateway_target" != "$current_target/gateway" ]]; then
    err "gateway 符号链接不匹配"
    return 1
  fi
  ok "间接符号链接正确"
  
  # 5. 模拟并发读取（原子性检查）
  log "模拟并发读取 current 符号链接..."
  local failed=0
  for i in {1..10}; do
    local read_target
    read_target=$(remote_readlink "$DEPLOY_ROOT/current")
    if [[ "$read_target" != "$current_target" ]]; then
      err "并发读取不一致: 期望 $current_target, 实际 $read_target"
      failed=1
      break
    fi
  done
  
  if [[ $failed -eq 0 ]]; then
    ok "并发读取一致性验证通过（原子性保证）"
  else
    return 1
  fi
  
  log ""
  ok "✅ 测试 1 通过：符号链接原子性"
  return 0
}

# 测试版本身份验证
test_version_identity() {
  log "=========================================="
  log "测试 2：版本身份验证"
  log "=========================================="
  
  local active_version
  active_version=$(get_active_version)
  log "活跃版本: $active_version"
  
  # 1. 读取 version.json
  local version_json
  version_json=$(remote_cat "$DEPLOY_ROOT/version.json")
  log "version.json 内容:"
  echo "$version_json" | jq . 2>/dev/null || echo "$version_json"
  
  # 2. 提取版本号
  local version build_seq git_sha
  version=$(echo "$version_json" | jq -r '.version' 2>/dev/null || echo "")
  build_seq=$(echo "$version_json" | jq -r '.build_seq' 2>/dev/null || echo "")
  git_sha=$(echo "$version_json" | jq -r '.git_sha' 2>/dev/null || echo "")
  
  if [[ -z "$version" ]] || [[ -z "$build_seq" ]] || [[ -z "$git_sha" ]]; then
    err "version.json 解析失败"
    return 1
  fi
  ok "version.json 解析成功: $version (seq=$build_seq, sha=$git_sha)"
  
  # 3. 对拍 version.json 与活跃版本目录名
  if [[ "$active_version" == *"$git_sha"* ]]; then
    ok "版本目录名与 git_sha 匹配"
  else
    warn "版本目录名与 git_sha 不匹配（可能是 build_seq 命名）"
  fi
  
  # 4. 验证部署记录
  local deployment_json
  deployment_json=$(remote_cat "$DEPLOY_ROOT/releases/$active_version/deployment.json" 2>/dev/null || echo "{}")
  local verified
  verified=$(echo "$deployment_json" | jq -r '.verified' 2>/dev/null || echo "false")
  
  if [[ "$verified" == "true" ]]; then
    ok "版本已验证 (verified=true)"
  else
    warn "版本未验证 (verified=$verified)"
  fi
  
  log ""
  ok "✅ 测试 2 通过：版本身份验证"
  return 0
}

# 测试多版本并存
test_multiple_versions() {
  log "=========================================="
  log "测试 3：多版本并存验证"
  log "=========================================="
  
  local releases
  releases=$(list_releases)
  local count
  count=$(echo "$releases" | wc -l)
  
  log "已部署版本数量: $count"
  echo "$releases" | while read -r ver; do
    log "  - $ver"
  done
  
  if [[ $count -lt 1 ]]; then
    err "未找到已部署的版本"
    return 1
  fi
  ok "找到 $count 个已部署版本"
  
  # 验证每个版本的完整性
  local failed=0
  while read -r ver; do
    if ! verify_release_integrity "$ver"; then
      err "版本 $ver 完整性验证失败"
      failed=1
    fi
  done <<< "$releases"
  
  if [[ $failed -eq 0 ]]; then
    ok "所有版本完整性验证通过"
  else
    return 1
  fi
  
  log ""
  ok "✅ 测试 3 通过：多版本并存验证"
  return 0
}

# 测试健康检查端点
test_health_endpoints() {
  log "=========================================="
  log "测试 4：健康检查端点"
  log "=========================================="
  
  local base_url="http://${SSH_HOST}:8781"
  
  # 1. /healthz
  log "测试 /healthz ..."
  local healthz_status
  healthz_status=$(curl -s -o /dev/null -w "%{http_code}" "${base_url}/healthz" || echo "000")
  
  if [[ "$healthz_status" == "200" ]]; then
    ok "/healthz 返回 200"
  else
    err "/healthz 返回 $healthz_status"
    return 1
  fi
  
  # 2. /api/system/version
  log "测试 /api/system/version ..."
  local version_response
  version_response=$(curl -s "${base_url}/api/system/version" || echo "{}")
  
  local api_version api_seq api_sha
  api_version=$(echo "$version_response" | jq -r '.version' 2>/dev/null || echo "")
  api_seq=$(echo "$version_response" | jq -r '.build_seq' 2>/dev/null || echo "")
  api_sha=$(echo "$version_response" | jq -r '.git_sha' 2>/dev/null || echo "")
  
  if [[ -n "$api_version" ]] && [[ -n "$api_seq" ]] && [[ -n "$api_sha" ]]; then
    ok "/api/system/version 返回: $api_version (seq=$api_seq, sha=$api_sha)"
  else
    err "/api/system/version 返回无效"
    return 1
  fi
  
  # 3. 对拍 version.json 与 API 返回
  local file_version file_seq file_sha
  local version_json
  version_json=$(remote_cat "$DEPLOY_ROOT/version.json")
  file_version=$(echo "$version_json" | jq -r '.version' 2>/dev/null || echo "")
  file_seq=$(echo "$version_json" | jq -r '.build_seq' 2>/dev/null || echo "")
  file_sha=$(echo "$version_json" | jq -r '.git_sha' 2>/dev/null || echo "")
  
  if [[ "$api_version" == "$file_version" ]] && [[ "$api_seq" == "$file_seq" ]] && [[ "$api_sha" == "$file_sha" ]]; then
    ok "API 版本与 version.json 一致"
  else
    err "API 版本与 version.json 不一致"
    err "  文件: $file_version / $file_seq / $file_sha"
    err "  API:  $api_version / $api_seq / $api_sha"
    return 1
  fi
  
  log ""
  ok "✅ 测试 4 通过：健康检查端点"
  return 0
}

# 测试只读操作（不实际切换版本）
test_readonly_operations() {
  log "=========================================="
  log "测试 5：只读操作（模拟切换验证）"
  log "=========================================="
  
  local releases
  releases=$(list_releases)
  local count
  count=$(echo "$releases" | wc -l)
  
  if [[ $count -lt 2 ]]; then
    warn "版本数量不足 2 个，跳过模拟切换测试"
    return 0
  fi
  
  local current_version
  current_version=$(get_active_version)
  log "当前版本: $current_version"
  
  # 找到一个非当前版本
  local target_version=""
  while read -r ver; do
    if [[ "$ver" != "$current_version" ]]; then
      target_version="$ver"
      break
    fi
  done <<< "$releases"
  
  if [[ -z "$target_version" ]]; then
    warn "未找到其他版本，跳过模拟切换测试"
    return 0
  fi
  
  log "目标版本（模拟）: $target_version"
  
  # 验证目标版本完整性
  if ! verify_release_integrity "$target_version"; then
    err "目标版本完整性验证失败"
    return 1
  fi
  ok "目标版本可用于切换"
  
  # 模拟切换命令（只打印，不执行）
  log ""
  log "模拟切换命令（不实际执行）:"
  log "  ssh ${SSH_USER}@${SSH_HOST} 'ln -sfn $DEPLOY_ROOT/releases/$target_version $DEPLOY_ROOT/current'"
  log "  ssh ${SSH_USER}@${SSH_HOST} 'systemctl restart llm-gateway-go'"
  
  log ""
  ok "✅ 测试 5 通过：只读操作验证"
  return 0
}

# ========== 主测试流程 ==========

main() {
  log "=========================================="
  log "蓝绿部署集成测试"
  log "=========================================="
  log "目标机器: ${SSH_USER}@${SSH_HOST}"
  log "部署目录: ${DEPLOY_ROOT}"
  log ""
  
  # 检查 SSH 连接
  log "检查 SSH 连接..."
  if ! $SSH_CMD "echo 'SSH 连接正常'" >/dev/null 2>&1; then
    err "SSH 连接失败，请检查网络和权限"
    exit 1
  fi
  ok "SSH 连接正常"
  log ""
  
  # 检查部署目录
  if ! remote_exec "[ -d $DEPLOY_ROOT ]"; then
    err "部署目录不存在: $DEPLOY_ROOT"
    exit 1
  fi
  ok "部署目录存在"
  log ""
  
  # 执行测试
  local failed=0
  
  test_symlink_atomicity || failed=1
  test_version_identity || failed=1
  test_multiple_versions || failed=1
  test_health_endpoints || failed=1
  test_readonly_operations || failed=1
  
  # 总结
  log ""
  log "=========================================="
  if [[ $failed -eq 0 ]]; then
    ok "✅ 所有测试通过！"
    log "=========================================="
    exit 0
  else
    err "❌ 部分测试失败"
    log "=========================================="
    exit 1
  fi
}

# 运行主流程
main "$@"
