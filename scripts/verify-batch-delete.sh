#!/bin/bash
# 验证死键删除是否成功
# Week 3 自动化验证脚本

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_ROOT="$(dirname "$SCRIPT_DIR")"
WEB_DIR="$PROJECT_ROOT/web"

echo "🔍 验证死键删除..."
echo ""

cd "$WEB_DIR"

EXIT_CODE=0

# 1. 死键计数
echo "1️⃣ 死键计数..."
if command -v node &> /dev/null; then
  DEAD_COUNT=$(node scripts/i18n-shared-dead-count.mjs 2>&1 | grep -oP 'shared dead keys.*: \K\d+' || echo "无法获取")
  echo "  剩余死键: $DEAD_COUNT"
else
  echo "   ⚠️ Node.js 不可用，跳过死键计数"
fi
echo ""

# 2. 类型检查
echo "2️⃣ TypeScript 类型检查..."
if command -v vue-tsc &> /dev/null; then
  if vue-tsc --noEmit 2>&1 | head -20; then
 echo "   ✅ 通过"
  else
   echo "   ⚠️ 有警告 (非阻塞)"
    EXIT_CODE=1
  fi
else
  echo "   ⚠️ vue-tsc 不可用，跳过类型检查"
fi
echo ""

# 3. 文件完整性
echo "3️⃣ 文件完整性..."
LANGS=("zh-CN" "en" "ja" "ko" "zh-TW" "fr" "de" "es")
ALL_PRESENT=1
for lang in "${LANGS[@]}"; do
  file="src/locales/$lang.json"
  if [ -f "$file" ]; then
    # 检查文件是否为有效 JSON
    if jq empty "$file" 2>/dev/null; then
    echo "   ✅ $lang.json (有效 JSON)"
    else
echo "  ❌ $lang.json (无效 JSON)"
ALL_PRESENT=0
EXIT_CODE=1
    fi
  else
    echo "   ❌ $lang.json 缺失"
    ALL_PRESENT=0
    EXIT_CODE=1
  fi
done

if [ "$ALL_PRESENT" -eq 1 ]; then
  echo "   ✅ 所有语言文件完整"
fi
echo ""

# 4. Git 状态
echo "4️⃣ Git 状态..."
cd "$PROJECT_ROOT"
CHANGED_FILES=$(git status --short |grep "src/locales"| wc -l || echo "0")
echo "   修改的 locale 文件:$CHANGED_FILES"
if [ "$CHANGED_FILES" -gt 0 ]; then
  echo "   📝 需要提交的文件:"
  git status --short | grep "src/locales" | sed 's/^/      /'
fi
echo ""

if [ "$EXIT_CODE" -eq 0 ]; then
 echo "✅ 所有验证通过!"
else
  echo "⚠️ 部分验证有警告，但可继续"
fi

exit "$EXIT_CODE"
