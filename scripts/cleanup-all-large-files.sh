#!/bin/bash
set -euo pipefail

# ============================================================================
# Git 仓库大文件彻底清理脚本
# 目标：清理历史中所有编译产物、测试输出和大文件
# 预期效果：仓库从 ~620MB 降至 ~100MB
# ============================================================================

REPO_DIR="/Users/niuer/workspace/ai-native-tools/llm-gateway/llm-gateway-go"
BACKUP_DIR="${REPO_DIR}.backup-full-cleanup-$(date +%Y%m%d-%H%M%S)"
LOG_FILE="${REPO_DIR}/cleanup-all-$(date +%Y%m%d-%H%M%S).log"

log() {
    echo "[$(date '+%Y-%m-%d %H:%M:%S')] $*" | tee -a "$LOG_FILE"
}

abort() {
    log "ERROR: $*"
    exit 1
}

# ============================================================================
# 阶段 1: 安全检查
# ============================================================================
log "=== 阶段 1: 安全检查 ==="

cd "$REPO_DIR" || abort "无法进入仓库目录"

if ! git diff-index --quiet HEAD --; then
    abort "工作树有未提交的改动，请先提交或 stash"
fi

log "清理前 pack 大小: $(git count-objects -vH | grep 'size-pack' | awk '{print $2}')"

# ============================================================================
# 阶段 2: 创建备份
# ============================================================================
log "=== 阶段 2: 创建备份 ==="

log "创建完整备份到: $BACKUP_DIR"
cp -a "$REPO_DIR" "$BACKUP_DIR"
log "备份完成"

# ============================================================================
# 阶段 3: 清理大文件
# ============================================================================
log "=== 阶段 3: 清理历史中的大文件 ==="

# 要清理的文件列表
CLEANUP_FILES=(
    # 编译产物
    "llm-gateway-linux-amd64"
    "llm-gateway-go-bugfix"
    "llm-gateway-go-linux-amd64"
    "cmd/llm-gw-annotator/llm-gw-annotator"
    "query_plan_form"
    "installer/llm-gw-installer"
    "cmd/tools/validate_sessions_v2/validate_sessions_v2"
    "traffic-replay"
    # 测试输出
    "test-reports/k6/02-spike-test.json"
    "test-reports/k6/01-api-load.json"
    # 大图片
    "docs/archive/process/multimodal-testing/samples/test-image-large.jpg"
)

# 使用通配符清理多个版本的 llm-gateway-go
log "清理 llm-gateway-go 二进制文件..."
python3 -m git_filter_repo --path llm-gateway-go --invert-paths --force 2>&1 | tee -a "$LOG_FILE"

# 清理每个指定文件
for file in "${CLEANUP_FILES[@]}"; do
    log "清理: $file"
    python3 -m git_filter_repo --path "$file" --invert-paths --force 2>&1 | tee -a "$LOG_FILE"
done

log "大文件清理完成"

# ============================================================================
# 阶段 4: 恢复远端配置
# ============================================================================
log "=== 阶段 4: 恢复远端配置 ==="

git remote add origin git@codeup.aliyun.com:kaixuan/official-deploy/llm-gateway-go.git 2>/dev/null || true
git remote add github git@github.com:halfking/ai-native-gateway-core.git 2>/dev/null || true

log "远端配置已恢复"
git remote -v | tee -a "$LOG_FILE"

# ============================================================================
# 阶段 5: 垃圾回收
# ============================================================================
log "=== 阶段 5: 垃圾回收 ==="

log "执行垃圾回收..."
git gc --aggressive --prune=now 2>&1 | tee -a "$LOG_FILE"

# ============================================================================
# 阶段 6: 验证结果
# ============================================================================
log "=== 阶段 6: 验证结果 ==="

log "清理后 pack 大小: $(git count-objects -vH | grep 'size-pack' | awk '{print $2}')"
log "对象数量: $(git count-objects -v | grep 'count:' | awk '{print $2}')"

# 验证大文件是否还在
log ""
log "验证大文件清理情况："
for file in "${CLEANUP_FILES[@]}"; do
    count=$(git log --all --oneline -- "$file" | wc -l)
    if [ "$count" -eq 0 ]; then
        log "  ✓ $file: 已清理"
    else
        log "  ✗ $file: 仍有 $count 笔提交"
    fi
done

# ============================================================================
# 完成
# ============================================================================
log ""
log "=== 清理完成 ==="
log ""
log "下一步操作："
log "1. 验证清理结果: git count-objects -vH"
log "2. 强制推送到 origin: git push origin main --force"
log "3. 强制推送到 github: git push github main --force"
log ""
log "⚠️  注意: 所有协作者需要重新克隆仓库"
log ""
log "如需回滚: rm -rf $REPO_DIR && mv $BACKUP_DIR $REPO_DIR"
log ""
log "备份位置: $BACKUP_DIR"
log "日志位置: $LOG_FILE"
