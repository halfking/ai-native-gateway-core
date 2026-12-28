#!/usr/bin/env bash
# 协议转换合规性测试执行脚本
#
# 用途：运行协议转换相关的所有测试，验证厂商规则合规性和数据完整性
# 使用：bash scripts/test-protocol-conversion-compliance.sh [--verbose]
#
# 判定口径：
#   - 每个测试模式都必须真实匹配到至少一个测试（输出含 `=== RUN`），否则退出 1（防「-run 未命中仍 exit 0」假绿）。
#   - 任一测试命令非零退出即整体失败（错误处理段不再用 `|| true` 吞失败）。
#   - 覆盖率低于 75% 只告警不失败（与既有口径一致）；覆盖率命令本身失败则退出 1。

set -euo pipefail

# ★★ GOCACHE 专用目录隔离（★ 2026-12-29 L572 轮补）：★ 本脚本在【宿主】上调用编译型 go 命令
# ★★ ⇒ 子进程会往 Go 的**用户全局**构建缓存写产物 ⇒ 必须指向【专用缓存】
# ★★ （★ 目录约定与 6 GB 上限见 `scripts/lib/gocache.sh`；★ 失败安全：找不到共享入口 ⇒ 不设 GOCACHE）★
__gocache_dir="$(cd "$(dirname "${BASH_SOURCE[0]:-$0}")" 2>/dev/null && pwd)" || __gocache_dir=""
while [ -n "$__gocache_dir" ] && [ ! -f "$__gocache_dir/scripts/lib/gocache.sh" ] && [ "$__gocache_dir" != "/" ]; do
  __gocache_dir="$(dirname "$__gocache_dir")"
done
if [ -n "$__gocache_dir" ] && [ -f "$__gocache_dir/scripts/lib/gocache.sh" ]; then
  . "$__gocache_dir/scripts/lib/gocache.sh"
  gocache_use script
fi

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"

VERBOSE=0
if [[ "${1:-}" == "--verbose" ]]; then
    VERBOSE=1
fi

log() {
    echo "[$(date +'%Y-%m-%d %H:%M:%S')] $*"
}

# run_ir_pattern <pattern> <label> [race]
# 跑 internal/ir 的一个 -run 模式；失败或未命中任何测试时退出 1。
run_ir_pattern() {
    local pattern="$1"
    local label="$2"
    local extra="${3:-}"
    local log_file
    log_file="$(mktemp "${TMPDIR:-/tmp}/ir-test-XXXXXX")"
    local args=(./internal/ir -run "$pattern" -v -count=1 -timeout=600s)
    if [[ "$extra" == "race" ]]; then
        args=(-race "${args[@]}")
    fi
    if [[ $VERBOSE -eq 1 ]]; then
        log "  → ${label} (${pattern})"
        if ! go test "${args[@]}" 2>&1 | tee "$log_file"; then
            rm -f "$log_file"
            log "  ✗ ${label} FAILED"
            exit 1
        fi
    else
        if ! go test "${args[@]}" > "$log_file" 2>&1; then
            cat "$log_file"
            rm -f "$log_file"
            log "  ✗ ${label} FAILED"
            exit 1
        fi
    fi
    if ! grep -q '^=== RUN' "$log_file"; then
        rm -f "$log_file"
        log "  ✗ ${label}: 模式「${pattern}」未匹配到任何测试（防假绿）"
        exit 1
    fi
    rm -f "$log_file"
    log "  ✓ ${label}"
}

log "========================================"
log "协议转换合规性测试套件"
log "========================================"

cd "$PROJECT_ROOT"

# ============================================================================
# 1. 协议解析测试
# ============================================================================
log ""
log "→ 1. 运行协议解析测试..."

PARSE_TESTS=(
    "TestParseOpenAI"
    "TestParseAnthropic"
    "TestParseGemini"
    "TestParseResponses"
    "TestParseOllama"
)

for test in "${PARSE_TESTS[@]}"; do
    run_ir_pattern "^${test}" "$test"
done

# ============================================================================
# 2. 序列化测试
# ============================================================================
log ""
log "→ 2. 运行序列化测试..."

SERIALIZE_TESTS=(
    "TestSerializeOpenAI"
    "TestSerializeAnthropic"
    "TestSerializeGemini"
    "TestSerializeOllama"
    "TestSerializeResponses"
)

for test in "${SERIALIZE_TESTS[@]}"; do
    run_ir_pattern "^${test}" "$test"
done

# ============================================================================
# 3. 往返测试
# ============================================================================
log ""
log "→ 3. 运行往返幂等性测试..."

run_ir_pattern "Roundtrip|Integration" "往返幂等性测试"

# ============================================================================
# 4. 生产回放测试
# ============================================================================
log ""
log "→ 4. 运行生产会话回放测试..."

run_ir_pattern "TestProductionReplay" "生产会话回放测试"

# ============================================================================
# 5. 工具调用测试
# ============================================================================
log ""
log "→ 5. 运行工具调用完整性测试..."

# 注意：这里必须是**测试函数名**的正则（go test -run 匹配的是 Test 名，不是源码内容）。
# 旧版写的 "tool_call"/"tool_use"/"functionCall" 一个测试也匹配不到（曾被静默放过）。
TOOL_TESTS=(
    "TestTool"
    "ToolCall"
    "ToolResult"
    "FunctionCall|FunctionResponse"
)

for pattern in "${TOOL_TESTS[@]}"; do
    run_ir_pattern "$pattern" "工具调用测试(${pattern})"
done

# ============================================================================
# 6. 错误处理测试
# ============================================================================
log ""
log "→ 6. 运行错误处理测试..."

ERROR_TESTS=(
    "Error"
    "Invalid"
    "Malformed"
)

for pattern in "${ERROR_TESTS[@]}"; do
    run_ir_pattern "$pattern" "错误处理测试(${pattern})"
done

# ============================================================================
# 7. 覆盖率分析
# ============================================================================
log ""
log "→ 7. 生成覆盖率报告..."

COVERAGE_FILE="$(mktemp "${TMPDIR:-/tmp}/ir-coverage-XXXXXX")"
COVERAGE_LOG="$(mktemp "${TMPDIR:-/tmp}/ir-coverage-log-XXXXXX")"
trap 'rm -f "${COVERAGE_FILE:-}" "${COVERAGE_LOG:-}"' EXIT

if ! go test ./internal/ir -coverprofile="$COVERAGE_FILE" -covermode=atomic -count=1 > "$COVERAGE_LOG" 2>&1; then
    cat "$COVERAGE_LOG"
    log "  ✗ 覆盖率测试运行失败"
    exit 1
fi

COVERAGE=$(go tool cover -func="$COVERAGE_FILE" | awk '/^total:/ {gsub("%","",$3); print $3}')
if [[ -z "$COVERAGE" ]]; then
    log "  ✗ 无法解析覆盖率"
    exit 1
fi
log "  ✓ 覆盖率: ${COVERAGE}%"

if awk -v c="$COVERAGE" 'BEGIN { exit !(c < 75) }'; then
    log "  ✗ 警告: 覆盖率低于 75% 门禁"
else
    log "  ✓ 覆盖率达标 (≥75%)"
fi

rm -f "$COVERAGE_FILE" "$COVERAGE_LOG"

# ============================================================================
# 8. 并发安全测试
# ============================================================================
log ""
log "→ 8. 运行并发安全测试 (race detector)..."

run_ir_pattern "Concurrent" "并发安全测试" race

# ============================================================================
# 总结
# ============================================================================
log ""
log "========================================"
log "✓ 所有协议转换测试通过"
log "========================================"
log ""
log "测试覆盖范围："
log "  • 5 种协议解析 (OpenAI, Anthropic, Gemini, Responses, Ollama)"
log "  • 5 种协议序列化"
log "  • 往返幂等性测试 (4×5 矩阵)"
log "  • 生产会话回放"
log "  • 工具调用完整性"
log "  • 错误处理"
log "  • 覆盖率: ${COVERAGE}%"
log "  • 并发安全 (race detector)"
log ""
log "详细测试方案请参阅："
log "  docs/testing/protocol-conversion-compliance-test-plan.md"
log ""
