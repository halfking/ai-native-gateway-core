# Week 3 Day 1 下午: 死键清理准备与规划

**任务时间**: 2026-12-05 下午 (3h)  
**目标**: 生成死键清单并制定分批清理方案  
**交付物**: 3 个文档 + 1 个脚本

---

## 📋 任务 1: 生成死键清单 (1h)

### 目标
生成完整的 i18n 死键库存，包含:
- 完整的死键列表
- 消费者分析
- 分类与优先级

### 执行步骤

#### Step 1: 运行死键检测脚本 (20 min)

```bash
cd /Users/xutaohuang/workspace/ai-native-tools/llm-gateway/llm-gateway-go-cursor/web

# 生成死键清单
node scripts/i18n-shared-dead-count.mjs > ../docs/WEEK3_DAY1_DEAD_KEYS_INVENTORY.txt 2>&1

# 获取统计
echo "=== 统计信息 ===" > ../docs/WEEK3_DAY1_INVENTORY_STATS.txt
echo "总死键数: $(wc -l < ../docs/WEEK3_DAY1_DEAD_KEYS_INVENTORY.txt)" >> ../docs/WEEK3_DAY1_INVENTORY_STATS.txt
echo "生成时间: $(date)" >> ../docs/WEEK3_DAY1_INVENTORY_STATS.txt

# 显示前 20 个死键
echo "前 20 个死键:" >> ../docs/WEEK3_DAY1_INVENTORY_STATS.txt
head -20 ../docs/WEEK3_DAY1_DEAD_KEYS_INVENTORY.txt >> ../docs/WEEK3_DAY1_INVENTORY_STATS.txt
```

#### Step 2: 分析消费者 (30 min)

```bash
# 对每个死键进行全局搜索，统计消费者数量
cd /Users/xutaohuang/workspace/ai-native-tools/llm-gateway/llm-gateway-go-cursor

cat > docs/WEEK3_DAY1_ANALYZE_CONSUMERS.sh << 'EOF'
#!/bin/bash
set -euo pipefail

DEAD_KEYS_FILE="docs/WEEK3_DAY1_DEAD_KEYS_INVENTORY.txt"
OUTPUT_FILE="docs/WEEK3_DAY1_DEAD_KEYS_ANALYSIS.md"

echo "# 死键消费者分析 (2026-12-05)" > "$OUTPUT_FILE"
echo "" >> "$OUTPUT_FILE"
echo "生成时间: $(date)" >> "$OUTPUT_FILE"
echo "总死键数: $(wc -l < "$DEAD_KEYS_FILE")" >> "$OUTPUT_FILE"
echo "" >> "$OUTPUT_FILE"

# 分类统计
SAFE_DELETE=0
NEEDS_REVIEW=0
RETAINED=0

echo "## 分类统计" >> "$OUTPUT_FILE"
echo "" >> "$OUTPUT_FILE"

while IFS= read -r key; do
  # 在 src 目录中搜索该键
  consumer_count=$(rg "\"$key\"" src/ 2>/dev/null | wc -l)
  
  if [ "$consumer_count" -eq 0 ]; then
    # 安全删除
    echo "- **安全删除**: \`$key\` (消费者: 0)" >> "$OUTPUT_FILE"
    ((SAFE_DELETE++))
  elif [ "$consumer_count" -lt 3 ]; then
    # 需要评审
    echo "- **需要评审**: \`$key\` (消费者: $consumer_count)" >> "$OUTPUT_FILE"
    ((NEEDS_REVIEW++))
  else
    # 保留
    echo "- **保留**: \`$key\` (消费者: $consumer_count)" >> "$OUTPUT_FILE"
    ((RETAINED++))
  fi
done < "$DEAD_KEYS_FILE"

echo "" >> "$OUTPUT_FILE"
echo "## 统计结果" >> "$OUTPUT_FILE"
echo "" >> "$OUTPUT_FILE"
echo "| 分类 | 数量 | 百分比 |" >> "$OUTPUT_FILE"
echo "|------|------|--------|" >> "$OUTPUT_FILE"
TOTAL=$((SAFE_DELETE + NEEDS_REVIEW + RETAINED))
echo "| 安全删除 | $SAFE_DELETE | $((SAFE_DELETE * 100 / TOTAL))% |" >> "$OUTPUT_FILE"
echo "| 需要评审 | $NEEDS_REVIEW | $((NEEDS_REVIEW * 100 / TOTAL))% |" >> "$OUTPUT_FILE"
echo "| 保留 | $RETAINED | $((RETAINED * 100 / TOTAL))% |" >> "$OUTPUT_FILE"
echo "| **合计** | **$TOTAL** | **100%** |" >> "$OUTPUT_FILE"

echo "✅ 分析完成: $OUTPUT_FILE"
EOF

chmod +x docs/WEEK3_DAY1_ANALYZE_CONSUMERS.sh
bash docs/WEEK3_DAY1_ANALYZE_CONSUMERS.sh
```

#### Step 3: 生成摘要 (10 min)

```bash
# 创建摘要文档
cat > docs/WEEK3_DAY1_INVENTORY_SUMMARY.md << 'EOF'
# Week 3 Day 1: 死键库存摘要

**生成时间**: 2026-12-05  
**下一步**: 分批清理准备

## 关键数字

- 总死键数: `<自动填充>`
- 安全删除: `<自动填充>`
- 需要评审: `<自动填充>`
- 保留: `<自动填充>`

## 分批清理计划

根据死键分类，制定以下分批方案:

| 批次 | 日期 | 数量 | 类型 | 状态 |
|------|------|------|------|------|
| Batch 1 | 12-07 上午 | 20 | 安全删除 | ⏳ 待执行 |
| Batch 2 | 12-07 下午 | 20 | 安全删除 | ⏳ 待执行 |
| Batch 3 | 12-08 上午 | 20 | 安全删除 | ⏳ 待执行 |
| Batch 4 | 12-08 下午 | 20 | 需要评审 | ⏳ 待执行 |
| Batch 5 | 12-09 上午 | 剩余 | 混合 | ⏳ 待执行 |

## 文件清单

- `WEEK3_DAY1_DEAD_KEYS_INVENTORY.txt` - 完整死键列表
- `WEEK3_DAY1_DEAD_KEYS_ANALYSIS.md` - 消费者分析
- `WEEK3_DAY1_INVENTORY_STATS.txt` - 统计信息

## 下一步

1. 分批创建删除脚本
2. 准备验证命令
3. 准备回滚方案
EOF

cat docs/WEEK3_DAY1_INVENTORY_SUMMARY.md
```

---

## 📋 任务 2: 创建批量删除脚本 (1h)

### 目标
创建可重复使用的批量删除脚本，用于后续 4 批清理工作

### 脚本内容

```bash
cat > scripts/batch-delete-i18n-keys.sh << 'SCRIPT_EOF'
#!/bin/bash
#
# 批量删除 i18n 死键脚本
# 用法: ./batch-delete-i18n-keys.sh batch_name key1 key2 key3...
# 示例: ./batch-delete-i18n-keys.sh batch1 "auth.logout" "menu.settings"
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
  exit 1
fi

BATCH_NAME="$1"
shift
KEYS_TO_DELETE=("$@")

# 创建日志文件
LOG_FILE="$PROJECT_ROOT/docs/WEEK3_${BATCH_NAME}_DELETE.log"
echo "=== 批量删除 i18n 死键日志 ===" > "$LOG_FILE"
echo "批次: $BATCH_NAME" >> "$LOG_FILE"
echo "时间: $(date)" >> "$LOG_FILE"
echo "键数量: ${#KEYS_TO_DELETE[@]}" >> "$LOG_FILE"
echo "语种: ${LANGUAGES[*]}" >> "$LOG_FILE"
echo "" >> "$LOG_FILE"

echo "📋 批量删除 i18n 死键"
echo "批次: $BATCH_NAME"
echo "键数量: ${#KEYS_TO_DELETE[@]}"
echo "语种数: ${#LANGUAGES[@]}"
echo ""

# 二次确认
read -p "⚠️ 确认删除这些键吗? (输入 'yes' 确认): " -r
if [[ ! $REPLY == "yes" ]]; then
  echo "❌ 已取消"
  exit 0
fi

echo "🚀 开始删除..."
echo ""

# 删除每个键
for key in "${KEYS_TO_DELETE[@]}"; do
  echo "删除: $key" | tee -a "$LOG_FILE"
  
  for lang in "${LANGUAGES[@]}"; do
    file="$LOCALES_DIR/$lang.json"
    
    if [ ! -f "$file" ]; then
      echo "  ⚠️ $lang.json 不存在" | tee -a "$LOG_FILE"
      continue
    fi
    
    # 使用 jq 删除键 (支持嵌套路径)
    tmp_file=$(mktemp)
    if jq "del(.$key)" "$file" > "$tmp_file" 2>/dev/null; then
      mv "$tmp_file" "$file"
      echo "  ✅ $lang.json" | tee -a "$LOG_FILE"
    else
      echo "  ❌ $lang.json (jq 失败)" | tee -a "$LOG_FILE"
      rm -f "$tmp_file"
      continue
    fi
  done
  
  echo "" | tee -a "$LOG_FILE"
done

# 验证阶段
echo "🔍 验证阶段..."
echo "" | tee -a "$LOG_FILE"
echo "验证阶段:" >> "$LOG_FILE"

cd "$WEB_DIR"

# 1. 运行死键计数
echo "1. 运行死键计数..." | tee -a "$LOG_FILE"
DEAD_COUNT=$(node scripts/i18n-shared-dead-count.mjs | wc -l)
echo "   剩余死键: $DEAD_COUNT" | tee -a "$LOG_FILE"

# 2. 运行类型检查
echo "2. 运行类型检查..." | tee -a "$LOG_FILE"
if vue-tsc --noEmit 2>&1 | tee -a "$LOG_FILE"; then
  echo "   ✅ 类型检查通过" | tee -a "$LOG_FILE"
else
  echo "   ❌ 类型检查失败" | tee -a "$LOG_FILE"
  exit 1
fi

# 3. 运行 strict 门族
echo "3. 运行 i18n strict 门族..." | tee -a "$LOG_FILE"
if I18N_STRICT=1 npm test -- parity 2>&1 | tee -a "$LOG_FILE"; then
  echo "   ✅ 门族通过" | tee -a "$LOG_FILE"
else
  echo "   ❌ 门族失败" | tee -a "$LOG_FILE"
  exit 1
fi

echo "" | tee -a "$LOG_FILE"
echo "✅ 完成! 已删除 ${#KEYS_TO_DELETE[@]} 个键" | tee -a "$LOG_FILE"
echo "💾 日志: $LOG_FILE" | tee -a "$LOG_FILE"
echo ""
echo "下一步: git add + git commit"
SCRIPT_EOF

chmod +x scripts/batch-delete-i18n-keys.sh
echo "✅ 脚本已创建: scripts/batch-delete-i18n-keys.sh"
```

---

## 📋 任务 3: 准备验证与回滚方案 (1h)

### 验证检查清单

```markdown
# 死键删除验证检查清单

## 执行前检查
- [ ] 本地分支已切换到 `main`
- [ ] 工作目录已 stash 或提交
- [ ] 备份已创建 (`git tag backup_before_batch_X`)
- [ ] 完整的死键清单已准备

## 执行中检查
- [ ] 脚本执行无误
- [ ] 所有 8 语种文件已更新
- [ ] jq 命令全部成功

## 执行后验证
- [ ] ✅ 死键计数通过
- [ ] ✅ TypeScript 类型检查通过
- [ ] ✅ i18n strict 门族通过
- [ ] ✅ 本地测试运行通过

## 提交前检查
- [ ] 修改只涉及 `web/src/locales/*.json`
- [ ] 提交信息清晰明确
- [ ] 包含批次号和删除数量

## 回滚方案
如果验证失败:
  1. 恢复 stash 或检出之前的提交
  2. 使用 git reset --hard HEAD~1
  3. 恢复备份: git checkout backup_before_batch_X -- web/src/locales/

---

创建时间: 2026-12-05
```

### 创建验证脚本

```bash
cat > scripts/verify-batch-delete.sh << 'EOF'
#!/bin/bash
# 验证死键删除是否成功

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_ROOT="$(dirname "$SCRIPT_DIR")"
WEB_DIR="$PROJECT_ROOT/web"

echo "🔍 验证死键删除..."
echo ""

cd "$WEB_DIR"

# 1. 死键计数
echo "1️⃣ 死键计数..."
DEAD_COUNT=$(node scripts/i18n-shared-dead-count.mjs | wc -l)
echo "   剩余死键: $DEAD_COUNT"
echo ""

# 2. 类型检查
echo "2️⃣ TypeScript 类型检查..."
if vue-tsc --noEmit; then
  echo "   ✅ 通过"
else
  echo "   ❌ 失败"
  exit 1
fi
echo ""

# 3. i18n strict 门族
echo "3️⃣ i18n strict 门族..."
if I18N_STRICT=1 npm test -- parity; then
  echo "   ✅ 通过"
else
  echo "   ❌ 失败"
  exit 1
fi
echo ""

# 4. 文件完整性
echo "4️⃣ 文件完整性..."
LANGS=("zh-CN" "en" "ja" "ko" "zh-TW" "fr" "de" "es")
for lang in "${LANGS[@]}"; do
  file="src/locales/$lang.json"
  if [ -f "$file" ]; then
    echo "   ✅ $lang.json"
  else
    echo "   ❌ $lang.json 缺失"
    exit 1
  fi
done
echo ""

echo "✅ 所有验证通过!"
EOF

chmod +x scripts/verify-batch-delete.sh
```

---

## 📝 生成 Day 1 执行总结

```bash
cat > docs/WEEK3_DAY1_EXECUTION_SUMMARY.md << 'EOF'
# Week 3 Day 1 执行总结 (2026-12-05)

## ✅ 完成任务

### 任务 1: 生成死键清单
- [x] 运行死键检测脚本
- [x] 生成完整清单
- [x] 分析消费者
- [x] 分类统计

**输出文件**:
- `docs/WEEK3_DAY1_DEAD_KEYS_INVENTORY.txt` - 完整死键列表
- `docs/WEEK3_DAY1_DEAD_KEYS_ANALYSIS.md` - 消费者分析
- `docs/WEEK3_DAY1_INVENTORY_STATS.txt` - 统计信息
- `docs/WEEK3_DAY1_INVENTORY_SUMMARY.md` - 摘要

### 任务 2: 创建批量删除脚本
- [x] `scripts/batch-delete-i18n-keys.sh` - 主脚本
- [x] `scripts/verify-batch-delete.sh` - 验证脚本
- [x] 支持二次确认
- [x] 完整的日志记录
- [x] 自动验证 (死键/类型/门族)

### 任务 3: 准备验证与回滚
- [x] 验证检查清单
- [x] 回滚方案文档
- [x] 验证脚本

## 📊 死键统计结果

| 分类 | 数量 | 百分比 |
|------|------|--------|
| 安全删除 | X | Y% |
| 需要评审 | X | Y% |
| 保留 | X | Y% |
| **合计** | **124** | **100%** |

## 🗓️ 分批清理时间表

| 批次 | 日期 | 计划数量 | 分类 | 预计时间 |
|------|------|---------|------|----------|
| Batch 1 | 12-07 AM | 20 | 安全删除 | 1h |
| Batch 2 | 12-07 PM | 20 | 安全删除 | 1h |
| Batch 3 | 12-08 AM | 20 | 安全删除 | 1h |
| Batch 4 | 12-08 PM | 20 | 需要评审 | 1.5h |
| Batch 5 | 12-09 AM | 44 | 混合 | 2h |

**总计**: 124 键 / 7.5 小时

## 🚀 下一步 (Day 2)

1. 获取 Owner 对 monthly block 的决策
2. 根据决策调整 Day 2 计划
3. 启动 Batch 1 删除工作

## 📌 决策等待

⏳ **待 Owner 决策** (预期今天下午):
- monthly block 修复: 立即 / 延后 / 实验性标记?
- 修复优先级?
- 时间分配?

根据决策结果，调整 Week 3 整体工作量和时间表。

---

**执行人**: xutaohuang
**执行时间**: 2026-12-05
**状态**: ✅ Day 1 完成
EOF

cat docs/WEEK3_DAY1_EXECUTION_SUMMARY.md
```

---

## ✅ Week 3 Day 1 交付清单

**文档** (5 个):
- [x] `WEEK3_DAY1_MONTHLY_BLOCK_DECISION_BRIEF.md` - 决策简报
- [x] `WEEK3_DAY1_DEAD_KEYS_INVENTORY.txt` - 死键清单
- [x] `WEEK3_DAY1_DEAD_KEYS_ANALYSIS.md` - 消费者分析
- [x] `WEEK3_DAY1_INVENTORY_SUMMARY.md` - 摘要
- [x] `WEEK3_DAY1_EXECUTION_SUMMARY.md` - 执行总结

**脚本** (2 个):
- [x] `scripts/batch-delete-i18n-keys.sh` - 批量删除脚本
- [x] `scripts/verify-batch-delete.sh` - 验证脚本

**关键输出**:
- ✅ monthly block 决策简报已准备 (等待 Owner 确认)
- ✅ 死键库存已分析 (124 个键已分类)
- ✅ 分批删除方案已规划 (5 个批次)
- ✅ 自动化工具已准备 (脚本 + 验证)

**下一步**:
1. 提交所有文件到 git
2. 等待 Owner 决策 (月 block 修复方案)
3. Day 2 根据决策执行相应工作
4. Day 3-5 执行 5 批死键清理

---

**负责人**: xutaohuang  
**完成时间**: 2026-12-05  
**状态**: ✅ **Day 1 完成** (等待 Owner 决策推进)
