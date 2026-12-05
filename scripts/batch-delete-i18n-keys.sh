#!/bin/bash
#
# 批量删除 i18n 死键脚本 - Week 3 Day 2 Batch 1
#
# 执行: ./batch-delete-i18n-keys.sh batch1 key1 key2 key3...
#
# ── 2026-12-05（12h 修订审计轮 · P0-3）：本脚本改成【web/scripts/batch-delete-dead-keys.mjs 的薄封装】──
#
#   旧形态的三个前提与仓内事实全部不符 ⇒ 它【一次也没真正删过键】：
#   ① LANGUAGES=("zh-CN" "en" "ja" "ko" "zh-TW" "fr" "de" "es")
#      而真实 locale 目录是 zh-CN / zh-TW / en-US / ja-JP / es-ES / fr-FR / de-DE / ar-SA
#      ⇒ 8 个里只有 2 个存在。
#   ② file="$LOCALES_DIR/$lang.json" ⇒ 仓里**根本没有** <lang>.json 这种文件
#      （真实形态是 <lang>/<namespace>.ts 的目录 + 每命名空间一个 TS 模块）
#      ⇒ 每一次都走「⚠️ 不存在」分支 ⇒ KEY_DELETED 恒为 0。
#   ③ jq "del(.$key)" 是按【扁平 JSON】写的 ⇒ 就算文件存在也会删错形态。
#   ④ 验证阶段 `if vue-tsc --noEmit | tee ...` ⇒ 管道的状态码来自 tee（恒 0）
#      ⇒ 「类型检查通过」永远打印 ⇒ 又一处假绿。
#
#   ⇒ 现在【不重复实现】死键删除：统一走 web/scripts/batch-delete-dead-keys.mjs
#     （那一份已修：目录枚举语种、ESM import 正确、引用检查会失败即红、默认演练不写盘）。
#   ⇒ 本封装保留原命令行形态（batch_name + 键列表），但【默认只演练】，
#     真删必须显式 --apply。
#
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_ROOT="$(dirname "$SCRIPT_DIR")"
WEB_DIR="$PROJECT_ROOT/web"
DELETER="$WEB_DIR/scripts/batch-delete-dead-keys.mjs"

if [ $# -lt 2 ]; then
  echo "错误: 需要批次名和至少一个键名"
  echo "用法: $0 [--apply] batch_name key1 key2 key3..."
  echo ""
  echo "示例: $0 batch1 'auth.logout' 'menu.settings' 'common.error'"
  echo ""
  echo "不加 --apply ⇒ 只演练、不写盘（默认）"
  exit 1
fi

APPLY=0
if [ "${1:-}" = "--apply" ]; then
  APPLY=1
  shift
fi

if [ ! -f "$DELETER" ]; then
  echo "❌ 找不到真正的删除工具: $DELETER"
  exit 1
fi

BATCH_NAME="$1"
shift
KEYS_TO_DELETE=("$@")

LOG_FILE="$PROJECT_ROOT/docs/WEEK3_${BATCH_NAME}_DELETE.log"
mkdir -p "$(dirname "$LOG_FILE")"

{
  echo "=== 批量删除 i18n 死键日志 ==="
  echo "批次: $BATCH_NAME"
  echo "时间: $(date)"
  echo "模式: $([ "$APPLY" -eq 1 ] && echo '真删 --apply' || echo '演练（不写盘）')"
  echo "键数量: ${#KEYS_TO_DELETE[@]}"
  echo "真正的删除工具: web/scripts/batch-delete-dead-keys.mjs"
  echo ""
} > "$LOG_FILE"

echo "📋 批量删除 i18n 死键"
echo "批次: $BATCH_NAME"
echo "键数量: ${#KEYS_TO_DELETE[@]}"
echo "模式: $([ "$APPLY" -eq 1 ] && echo '真删 --apply' || echo '演练（不写盘）')"
echo "日志: $LOG_FILE"
echo ""

if [ "$APPLY" -eq 1 ]; then
  # 真删仍要一次人工确认（部署/运维通道非交互时 read 会 EOF ⇒ 退出 ⇒ 不会静默删）。
  read -p "⚠️ 确认删除这些键吗? (输入 'yes' 确认): " -r
  if [[ ! $REPLY == "yes" ]]; then
    echo "❌ 已取消"
    exit 0
  fi
  set -- --apply "${KEYS_TO_DELETE[@]}"
else
  set -- "${KEYS_TO_DELETE[@]}"
fi

# 真正干活的那一份（语种枚举 / 引用检查 / 演练默认都在它里面）。
cd "$WEB_DIR"
set +e
node "$DELETER" "$@" 2>&1 | tee -a "$LOG_FILE"
rc=${PIPESTATUS[0]}
set -e

{
  echo ""
  echo "=== 结束 ==="
  echo "退出码: $rc"
  echo "下一步: git add web/src/locales && git commit"
} >> "$LOG_FILE"

echo ""
if [ "$rc" -eq 0 ]; then
  echo "✅ 完成! 日志: $LOG_FILE"
else
  echo "❌ 有失败项（退出码 ${rc}）⇒ 见日志: $LOG_FILE"
fi
exit "$rc"
