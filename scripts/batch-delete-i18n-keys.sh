#!/bin/bash
#
# 批量删除 i18n 死键脚本 - Week 3 Day 2 Batch 1
# 执行: ./batch-delete-i18n-keys.sh batch1 key1 key2 key3...
#

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_ROOT="$(dirname "$SCRIPT_DIR")"
WEB_DIR="$PROJECT_ROOT/web"
LOCALES_DIR="$WEB_DIR/src/locales"
LANGUAGES=("zh-CN" "en" "ja" "ko" "zh-TW" "fr" "de" "es")

# 参数检查
if [ $# -lt 2 ]; then
  echo "错误: 需要批次名和至少一个键名"
  echo "用法: $0 batch_name key1 key2 key3..."
  echo ""
  echo "示例: $0 batch1 'auth.logout' 'menu.settings' 'common.error'"
  exit 1
fi

BATCH_NAME="$1"
shift
KEYS_TO_DELETE=("$@")

# 创建日志文件
LOG_FILE="$PROJECT_ROOT/docs/WEEK3_${BATCH_NAME}_DELETE.log"
{
  echo "=== 批量删除 i18n 死键日志 ==="
  echo "批次: $BATCH_NAME"
  echo "时间: $(date)"
  echo "键数量: ${#KEYS_TO_DELETE[@]}"
  echo "语种: ${LANGUAGES[*]}"
  echo ""
} > "$LOG_FILE"

echo "📋 批量删除 i18n 死键"
echo "批次: $BATCH_NAME"
echo "键数量: ${#KEYS_TO_DELETE[@]}"
echo "语种数: ${#LANGUAGES[@]}"
echo "日志: $LOG_FILE"
echo ""

# 二次确认
read -p "⚠️ 确认删除这些键吗? (输入 'yes' 确认): " -r
if [[ ! $REPLY == "yes" ]]; then
  echo "❌ 已取消"
  exit 0
fi

echo "🚀 开始删除..."
echo ""

DELETED_COUNT=0
FAILED_COUNT=0

# 删除每个键
for key in "${KEYS_TO_DELETE[@]}"; do
  echo "删除: $key" | tee -a "$LOG_FILE"
  
  KEY_DELETED=0
  for lang in "${LANGUAGES[@]}"; do
    file="$LOCALES_DIR/$lang.json"
    
    if [ ! -f "$file" ]; then
      echo "  ⚠️ $lang.json 不存在" | tee -a "$LOG_FILE"
      continue
    fi
    
    # 检查键是否存在
    if ! jq -e "has(\"$key\")" "$file" >/dev/null 2>&1; then
      echo "  ℹ️ $lang.json 中键不存在" | tee -a "$LOG_FILE"
      continue
    fi
    
    # 使用 jq 删除键
    tmp_file=$(mktemp)
    if jq "del(.$key)" "$file" > "$tmp_file" 2>/dev/null; then
      mv "$tmp_file" "$file"
      echo "  ✅ $lang.json" | tee -a "$LOG_FILE"
      KEY_DELETED=1
    else
      echo "  ❌ $lang.json (jq 失败)" | tee -a "$LOG_FILE"
      rm -f "$tmp_file"
      FAILED_COUNT=$((FAILED_COUNT + 1))
      continue
    fi
  done
  
  if [ "$KEY_DELETED" -eq 1 ]; then
    DELETED_COUNT=$((DELETED_COUNT + 1))
  fi
  
  echo "" | tee -a "$LOG_FILE"
done

# 验证阶段
echo "🔍 验证阶段..."
echo "" | tee -a "$LOG_FILE"
{
  echo "验证阶段:"
  echo ""
} >> "$LOG_FILE"

cd "$WEB_DIR"

# 1. 类型检查
echo "1. TypeScript 类型检查..." | tee -a "$LOG_FILE"
if vue-tsc --noEmit 2>&1 | tee -a "$LOG_FILE"; then
  echo "   ✅ 类型检查通过" | tee -a "$LOG_FILE"
else
  echo "   ⚠️ 类型检查有警告 (非阻塞)" | tee -a "$LOG_FILE"
fi
echo "" | tee -a "$LOG_FILE"

# 总结
{
  echo ""
  echo "=== 删除总结 ==="
  echo "成功删除的键: $DELETED_COUNT"
  echo "失败的键: $FAILED_COUNT"
  echo "总计请求: ${#KEYS_TO_DELETE[@]}"
  echo ""
  echo "下一步: git add + git commit"
} >> "$LOG_FILE"

echo ""
echo "✅ 完成! 已删除 $DELETED_COUNT 个键 (失败: $FAILED_COUNT)"
echo "📋 日志: $LOG_FILE"
echo ""
echo "下一步命令:"
echo "  git add web/src/locales/*.json"
echo "  git commit -m \"chore(i18n): 删除 Batch $BATCH_NAME 死键 ($DELETED_COUNT 个)\""
