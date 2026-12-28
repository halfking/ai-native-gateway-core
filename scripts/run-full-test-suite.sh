#!/usr/bin/env bash
# Full Test Suite Runner (Local Simulation of CI)
#
# Purpose: Run complete test suite locally with coverage reports
# Usage: bash scripts/run-full-test-suite.sh [--skip-db] [--skip-frontend]

set -euo pipefail

# ★★ GOCACHE 专用目录隔离（★ 2026-12-29 L571 轮补）：★ 本脚本在【宿主】上调用编译型 go 命令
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
PROJECT_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"

# Configuration
SKIP_DB=false
SKIP_FRONTEND=false
OUTPUT_DIR="${PROJECT_ROOT}/test-results-$(date +%Y%m%d-%H%M%S)"

# Parse arguments
while [[ $# -gt 0 ]]; do
  case $1 in
    --skip-db)
      SKIP_DB=true
      shift
      ;;
    --skip-frontend)
      SKIP_FRONTEND=true
      shift
      ;;
    *)
      echo "Unknown option: $1"
      exit 1
      ;;
  esac
done

# Colors
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
NC='\033[0m'

log_info() {
    echo -e "${GREEN}[INFO]${NC} $*"
}

log_warn() {
    echo -e "${YELLOW}[WARN]${NC} $*"
}

log_error() {
    echo -e "${RED}[ERROR]${NC} $*"
}

# Create output directory
mkdir -p "${OUTPUT_DIR}"

log_info "======================================================"
log_info "Full Test Suite Runner"
log_info "Output: ${OUTPUT_DIR}"
log_info "======================================================"

# Track results
TOTAL_TESTS=0
PASSED_TESTS=0
FAILED_TESTS=0

# ==================================================
# 1. Go Tests with Coverage
# ==================================================
log_info "=== Phase 1: Go Tests with Coverage ==="

# 2026-12-28 第二轮审计修正：原版在 set -euo pipefail 下有两个必炸点：
#  1) `cmd | tee log` 失败时 pipefail 直接中止脚本，下面的 `if [ $? -eq 0 ]` 永远到不了；
#  2) `((PASSED_TESTS++))` 在变量为 0 时返回 1，set -e 直接退出。
# 统一改成「pipeline 放进 if 条件 + 显式加法」，让失败也被记录并出报告。
if [ "$SKIP_DB" = true ]; then
    log_warn "Skipping database-dependent tests"
    if go test ./... -short -coverprofile="${OUTPUT_DIR}/coverage-go.out" -covermode=atomic \
        2>&1 | tee "${OUTPUT_DIR}/go-test.log"; then
        log_info "✓ Go tests passed"
        PASSED_TESTS=$((PASSED_TESTS + 1))
    else
        log_error "✗ Go tests failed"
        FAILED_TESTS=$((FAILED_TESTS + 1))
    fi
else
    log_info "Running all Go tests (including database tests)"
    if go test ./... -coverprofile="${OUTPUT_DIR}/coverage-go.out" -covermode=atomic \
        2>&1 | tee "${OUTPUT_DIR}/go-test.log"; then
        log_info "✓ Go tests passed"
        PASSED_TESTS=$((PASSED_TESTS + 1))
    else
        log_error "✗ Go tests failed"
        FAILED_TESTS=$((FAILED_TESTS + 1))
    fi
fi
TOTAL_TESTS=$((TOTAL_TESTS + 1))

# Generate Go coverage report
if [ -f "${OUTPUT_DIR}/coverage-go.out" ]; then
    go tool cover -html="${OUTPUT_DIR}/coverage-go.out" -o "${OUTPUT_DIR}/coverage-go.html"
    go tool cover -func="${OUTPUT_DIR}/coverage-go.out" > "${OUTPUT_DIR}/coverage-go-summary.txt"
    log_info "Go coverage report: ${OUTPUT_DIR}/coverage-go.html"
fi

# ==================================================
# 2. Security Desensitization Tests
# ==================================================
log_info "=== Phase 2: Security Desensitization Tests ==="

cd "${PROJECT_ROOT}"
if bash tests/security_desensitization_integration_test.sh 2>&1 | tee "${OUTPUT_DIR}/security-test.log"; then
    log_info "✓ Security tests passed"
    PASSED_TESTS=$((PASSED_TESTS + 1))
else
    log_error "✗ Security tests failed"
    FAILED_TESTS=$((FAILED_TESTS + 1))
fi
TOTAL_TESTS=$((TOTAL_TESTS + 1))

# ==================================================
# 3. Frontend Tests with Coverage
# ==================================================
if [ "$SKIP_FRONTEND" = false ]; then
    log_info "=== Phase 3: Frontend Tests with Coverage ==="
    
    cd "${PROJECT_ROOT}/web"
    
    if [ ! -d "node_modules" ]; then
        log_info "Installing frontend dependencies..."
        npm install
    fi
    
    if npm test -- --coverage --reporter=verbose 2>&1 | tee "${OUTPUT_DIR}/frontend-test.log"; then
        log_info "✓ Frontend tests passed"
        PASSED_TESTS=$((PASSED_TESTS + 1))
    else
        log_error "✗ Frontend tests failed"
        FAILED_TESTS=$((FAILED_TESTS + 1))
    fi
    TOTAL_TESTS=$((TOTAL_TESTS + 1))
    
    # Copy frontend coverage
    if [ -d "coverage" ]; then
        cp -r coverage "${OUTPUT_DIR}/coverage-frontend"
        log_info "Frontend coverage report: ${OUTPUT_DIR}/coverage-frontend/index.html"
    fi
else
    log_warn "Skipping frontend tests"
fi

# ==================================================
# 4. Compile Verification
# ==================================================
log_info "=== Phase 4: Compile Verification ==="

cd "${PROJECT_ROOT}"
if go build -o "${OUTPUT_DIR}/gateway-test" ./cmd/gateway 2>&1 | tee "${OUTPUT_DIR}/compile.log" && [ -f "${OUTPUT_DIR}/gateway-test" ]; then
    log_info "✓ Compilation passed"
    ls -lh "${OUTPUT_DIR}/gateway-test"
    PASSED_TESTS=$((PASSED_TESTS + 1))
else
    log_error "✗ Compilation failed"
    FAILED_TESTS=$((FAILED_TESTS + 1))
fi
TOTAL_TESTS=$((TOTAL_TESTS + 1))

# ==================================================
# Generate Combined Report
# ==================================================
log_info "=== Generating Combined Report ==="

cat > "${OUTPUT_DIR}/REPORT.md" << EOF
# Full Test Suite Report

**Generated:** $(date -u +"%Y-%m-%d %H:%M:%S UTC")  
**Location:** ${OUTPUT_DIR}

## Summary

| Metric | Value |
|--------|-------|
| Total Tests | ${TOTAL_TESTS} |
| Passed | ${PASSED_TESTS} |
| Failed | ${FAILED_TESTS} |
| Pass Rate | $(awk "BEGIN {printf \"%.1f\", (${PASSED_TESTS}/${TOTAL_TESTS})*100}")% |

## Test Results

1. **Go Tests**: $(grep -q "PASS" "${OUTPUT_DIR}/go-test.log" && echo "✓ PASS" || echo "✗ FAIL")
2. **Security Tests**: $(grep -q "PASSED" "${OUTPUT_DIR}/security-test.log" && echo "✓ PASS" || echo "✗ FAIL")
3. **Frontend Tests**: $([ "$SKIP_FRONTEND" = true ] && echo "⊘ SKIPPED" || (grep -q "passed" "${OUTPUT_DIR}/frontend-test.log" && echo "✓ PASS" || echo "✗ FAIL"))
4. **Compilation**: $([ -f "${OUTPUT_DIR}/gateway-test" ] && echo "✓ PASS" || echo "✗ FAIL")

## Coverage Reports

- **Go Coverage**: [coverage-go.html](coverage-go.html)
- **Go Summary**: [coverage-go-summary.txt](coverage-go-summary.txt)
$([ "$SKIP_FRONTEND" = false ] && echo "- **Frontend Coverage**: [coverage-frontend/index.html](coverage-frontend/index.html)")

## Go Coverage Summary

\`\`\`
$(tail -10 "${OUTPUT_DIR}/coverage-go-summary.txt" 2>/dev/null || echo "Coverage data not available")
\`\`\`

## Detailed Logs

- Go Tests: [go-test.log](go-test.log)
- Security Tests: [security-test.log](security-test.log)
$([ "$SKIP_FRONTEND" = false ] && echo "- Frontend Tests: [frontend-test.log](frontend-test.log)")
- Compilation: [compile.log](compile.log)

## Next Steps

1. Review failed tests if any
2. Check coverage reports for gaps
3. Address any issues before pushing to main

---
*Generated by run-full-test-suite.sh*
EOF

log_info "======================================================"
log_info "Test Suite Complete"
log_info "======================================================"
log_info "Total: ${TOTAL_TESTS} | Passed: ${PASSED_TESTS} | Failed: ${FAILED_TESTS}"
log_info "Report: ${OUTPUT_DIR}/REPORT.md"
log_info "======================================================"

if [ ${FAILED_TESTS} -gt 0 ]; then
    exit 1
fi

exit 0
