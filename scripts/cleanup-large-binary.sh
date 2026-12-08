#!/bin/bash
set -euo pipefail

# ============================================================================
# Git 历史大文件清理脚本
# 目标：从历史中移除 cmd/gateway/gateway (118MB 二进制)
# ============================================================================

REPO_DIR="/Users/niuer/workspace/ai-native-tools/llm-gateway/llm-gateway-go"
BACKUP_DIR="${REPO_DIR}.backup-$(date +%Y%m%d-%H%M%S)"
TARGET_FILE="cmd/gateway/gateway"
LOG_FILE="${REPO_DIR}/cleanup-$(date +%Y%m%d-%H%M%S).log"

log() {
    echo "[$(date '+%Y-%m-%d %H:%M:%S')] $*" | tee -a "$LOG_FILE"
}

abort() {
    log "ERROR: $*"
    log "清理失败，仓库未修改"
    exit 1
}

# ============================================================================
# 阶段 1: 安全检查
# ============================================================================
log "=== 阶段 1: 安全检查 ==="

cd "$REPO_DIR" || abort "无法进入仓库目录"

# 检查是否有未提交的改动
if ! git diff-index --quiet HEAD --; then
    abort "工作树有未提交的改动，请先提交或 stash"
fi

# 检查目标文件是否在历史中
if ! git log --all --oneline -- "$TARGET_FILE" | grep -q .; then
    abort "目标文件 $TARGET_FILE 不在 git 历史中"
fi

# 记录清理前状态
log "清理前状态:"
log "  当前 HEAD: $(git rev-parse HEAD)"
log "  origin/main: $(git rev-parse origin/main)"
log "  github/main: $(git rev-parse github/main)"
log "  涉及提交数: $(git log --all --oneline -- "$TARGET_FILE" | wc -l)"

# ============================================================================
# 阶段 2: 创建备份
# ============================================================================
log "=== 阶段 2: 创建备份 ==="

log "创建完整备份到: $BACKUP_DIR"
cp -a "$REPO_DIR" "$BACKUP_DIR"
log "备份完成"

# ============================================================================
# 阶段 3: 清理历史
# ============================================================================
log "=== 阶段 3: 清理历史 ==="

log "执行 git-filter-repo --path $TARGET_FILE --invert-paths --force"
git filter-repo --path "$TARGET_FILE" --invert-paths --force 2>&1 | tee -a "$LOG_FILE"

if [ $? -eq 0 ]; then
    log "历史清理成功"
else
    abort "git-filter-repo 执行失败"
fi

# ============================================================================
# 阶段 4: 恢复远端配置
# ============================================================================
log "=== 阶段 4: 恢复远端配置 ==="

# git-filter-repo 会删除所有 remote，需要重新添加
git remote add origin codeup.aliyun.com:kaixuan/official-deploy/llm-gateway-go.git
git remote add github github.com:halfking/ai-native-gateway-core.git

log "远端配置已恢复:"
git remote -v | tee -a "$LOG_FILE"

# ============================================================================
# 阶段 5: 验证清理结果
# ============================================================================
log "=== 阶段 5: 验证清理结果 ==="

# 检查目标文件是否已从历史中移除
if git log --all --oneline -- "$TARGET_FILE" | grep -q .; then
    abort "清理失败：目标文件仍在历史中"
fi

# 检查仓库大小
REPO_SIZE=$(du -sh .git | cut -f1)
log "清理后 .git 目录大小: $REPO_SIZE"

# 检查对象数量
OBJECT_COUNT=$(git count-objects -v | grep 'count:' | awk '{print $2}')
log "清理后对象数: $OBJECT_COUNT"

log "验证通过：目标文件已从历史中完全移除"

# ============================================================================
# 阶段 6: 推送准备（不自动推送）
# ============================================================================
log "=== 阶段 6: 推送准备 ==="

log "清理完成！下一步操作："
log ""
log "1. 检查清理结果："
log "   git log --all --oneline -- $TARGET_FILE  # 应该为空"
log "   git count-objects -vH"
log ""
log "2. 强制推送到 origin (codeup)："
log "   git push origin main --force"
log ""
log "3. 推送到 github："
log "   git push github main --force"
log ""
log "4. 如需回滚，使用备份："
log "   rm -rf $REPO_DIR"
log "   mv $BACKUP_DIR $REPO_DIR"
log ""
log "备份位置: $BACKUP_DIR"
log "日志位置: $LOG_FILE"

exit 0
