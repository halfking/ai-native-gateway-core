#!/usr/bin/env bash
# Security Desensitization Integration Test Suite
#
# Purpose: Comprehensive independent testing of gateway model invocation
# desensitization and security checks across multiple layers:
# - domains/secretmask (credential pattern masking)
# - mcp/redact (tool result redaction with PII)
# - Audit environment credential detection
#
# Design Principles:
# - Uses ONLY mock data (no real credentials)
# - Runs in complete isolation (no network, no production)
# - Tests normal, boundary, and failure cases
# - Self-contained and CI/CD ready
# - Clear pass/fail reporting
#
# Exit codes: 0=PASS, 1=FAIL, 2=SETUP_ERROR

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
PROJECT_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"

# Test counters
PASS_COUNT=0
FAIL_COUNT=0
TEST_TOTAL=0

# Color output for readability
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
NC='\033[0m' # No Color

# Test output directory
TEST_OUTPUT_DIR="${PROJECT_ROOT}/tests/.test-output/desensitization-$(date +%Y%m%d-%H%M%S)"
mkdir -p "${TEST_OUTPUT_DIR}"

# Logging
log_info() {
    echo "[INFO] $*" | tee -a "${TEST_OUTPUT_DIR}/test.log"
}

log_pass() {
    echo -e "${GREEN}[PASS]${NC} $*" | tee -a "${TEST_OUTPUT_DIR}/test.log"
    ((PASS_COUNT++)) || true
}

log_fail() {
    echo -e "${RED}[FAIL]${NC} $*" | tee -a "${TEST_OUTPUT_DIR}/test.log"
    ((FAIL_COUNT++)) || true
}

log_warn() {
    echo -e "${YELLOW}[WARN]${NC} $*" | tee -a "${TEST_OUTPUT_DIR}/test.log"
}

# Test execution wrapper
run_test() {
    local test_name="$1"
    shift
    ((TEST_TOTAL++)) || true
    log_info "Running: ${test_name}"
    if "$@"; then
        log_pass "${test_name}"
        return 0
    else
        log_fail "${test_name}"
        return 1
    fi
}

# =============================================================================
# SECTION 1: secretmask Layer Tests
# =============================================================================

test_secretmask_vendor_patterns() {
    local test_file="${TEST_OUTPUT_DIR}/secretmask_vendor.go"
    
    cat > "${test_file}" <<'EOF'
package main
import (
    "fmt"
    "strings"
    "github.com/kaixuan/llm-gateway-go/domains/secretmask"
)

func main() {
    // Test vendor-specific patterns from L507 audit
    testCases := map[string]string{
        "groq":           "gsk_" + strings.Repeat("a", 52),
        "digitalocean":   "dop_v1_" + strings.Repeat("b", 64),
        "huggingface":    "hf_" + strings.Repeat("c", 34),
        "stripe_live":    "sk_live_" + strings.Repeat("d", 24),
        "github_pat":     "github_pat_" + strings.Repeat("e", 60),
        "slack":          "xoxb-1234567890-1234567890-" + strings.Repeat("f", 20),
        "gitlab":         "glpat-" + strings.Repeat("g", 20),
    }
    
    failures := 0
    for name, cred := range testCases {
        input := "credential: " + cred
        output := secretmask.MaskSecrets(input)
        
        // Verify credential is completely redacted
        if strings.Contains(output, cred) {
            fmt.Printf("FAIL: %s - credential leaked: %s\n", name, output)
            failures++
        } else if !strings.Contains(output, secretmask.Placeholder) {
            fmt.Printf("FAIL: %s - placeholder missing: %s\n", name, output)
            failures++
        } else {
            fmt.Printf("PASS: %s\n", name)
        }
    }
    
    if failures > 0 {
        panic(fmt.Sprintf("%d vendor pattern tests failed", failures))
    }
}
EOF

    cd "${PROJECT_ROOT}" && go run "${test_file}" 2>&1 | tee "${TEST_OUTPUT_DIR}/secretmask_vendor.log"
    return $?
}

test_secretmask_word_boundary() {
    local test_file="${TEST_OUTPUT_DIR}/secretmask_boundary.go"
    
    cat > "${test_file}" <<'EOF'
package main
import (
    "fmt"
    "strings"
    "github.com/kaixuan/llm-gateway-go/domains/secretmask"
)

func main() {
    // Test word-internal identifiers should NOT be masked (L507 fix)
    unchanged := []string{
        "task_type_sk_config",
        "TestFunction_sk_internal",
        "risk_evaluation_sk_check",
    }
    
    for _, input := range unchanged {
        output := secretmask.MaskSecrets(input)
        if output != input {
            panic(fmt.Sprintf("identifier altered: %q -> %q", input, output))
        }
        fmt.Printf("PASS: identifier preserved: %s\n", input)
    }
    
    // But actual credentials after word boundaries MUST be masked
    masked := []string{
        "key: sk-" + strings.Repeat("a", 40),
        "\"sk-" + strings.Repeat("b", 40) + "\"",
        "密钥sk-" + strings.Repeat("c", 40), // CJK boundary
    }
    
    for _, input := range masked {
        output := secretmask.MaskSecrets(input)
        if output == input || !strings.Contains(output, secretmask.Placeholder) {
            panic(fmt.Sprintf("credential not masked: %q", input))
        }
        fmt.Printf("PASS: credential masked with boundary\n")
    }
}
EOF

    cd "${PROJECT_ROOT}" && go run "${test_file}" 2>&1 | tee "${TEST_OUTPUT_DIR}/secretmask_boundary.log"
    return $?
}

test_secretmask_idempotency() {
    local test_file="${TEST_OUTPUT_DIR}/secretmask_idempotent.go"
    
    cat > "${test_file}" <<'EOF'
package main
import (
    "fmt"
    "strings"
    "github.com/kaixuan/llm-gateway-go/domains/secretmask"
)

func main() {
    // Verify masking is idempotent
    inputs := []string{
        "key sk-" + strings.Repeat("a", 48),
        "multiple sk-" + strings.Repeat("b", 40) + " and gsk_" + strings.Repeat("c", 52),
        "[REDACTED] already has placeholder",
    }
    
    for _, input := range inputs {
        first := secretmask.MaskSecrets(input)
        second := secretmask.MaskSecrets(first)
        third := secretmask.MaskSecrets(second)
        
        if first != second || second != third {
            panic(fmt.Sprintf("not idempotent: %q -> %q -> %q", first, second, third))
        }
        fmt.Printf("PASS: idempotent for: %s\n", input[:min(30, len(input))])
    }
}

func min(a, b int) int {
    if a < b {
        return a
    }
    return b
}
EOF

    cd "${PROJECT_ROOT}" && go run "${test_file}" 2>&1 | tee "${TEST_OUTPUT_DIR}/secretmask_idempotent.log"
    return $?
}

test_secretmask_boundary_cases() {
    local test_file="${TEST_OUTPUT_DIR}/secretmask_edges.go"
    
    cat > "${test_file}" <<'EOF'
package main
import (
    "fmt"
    "strings"
    "github.com/kaixuan/llm-gateway-go/domains/secretmask"
)

func main() {
    // Edge cases
    cases := []struct{
        name string
        input string
        expectUnchanged bool
    }{
        {"empty", "", true},
        {"whitespace_only", "   \n\t  ", true},
        {"no_credentials", "normal text without secrets", true},
        {"very_long", strings.Repeat("a", 100000), true},
        {"unicode_mixed", "测试sk-" + strings.Repeat("x", 40) + "文本", false},
        {"multiple_same", "sk-" + strings.Repeat("a", 40) + " sk-" + strings.Repeat("a", 40), false},
    }
    
    for _, tc := range cases {
        output := secretmask.MaskSecrets(tc.input)
        unchanged := (output == tc.input)
        
        if unchanged != tc.expectUnchanged {
            panic(fmt.Sprintf("%s: expected unchanged=%v, got %v", tc.name, tc.expectUnchanged, unchanged))
        }
        fmt.Printf("PASS: %s\n", tc.name)
    }
}
EOF

    cd "${PROJECT_ROOT}" && go run "${test_file}" 2>&1 | tee "${TEST_OUTPUT_DIR}/secretmask_edges.log"
    return $?
}

# =============================================================================
# SECTION 2: MCP Redaction Layer Tests
# =============================================================================

test_mcp_fast_path_coverage() {
    local test_file="${TEST_OUTPUT_DIR}/mcp_fastpath.go"
    
    cat > "${test_file}" <<'EOF'
package main
import (
    "fmt"
    "strings"
    "github.com/kaixuan/llm-gateway-go/mcp"
)

func main() {
    // Test that fast-path pre-screening catches all credential types
    // (L507 audit: previously missed pure-numeric PII and AKIA/AIza prefixes)
    
    redactor := mcp.NewRedactor(true) // Enable PII masking
    
    testCases := []struct{
        name string
        result string
        mustRedact bool
    }{
        {"phone_only", `{"phone": "13812345678"}`, true},
        {"bankcard_only", `{"card": "6222021234567890123"}`, true},
        {"aws_key", `{"key": "AKIAIOSFODNN7EXAMPLE"}`, true},
        {"google_key", `{"api": "AIza` + strings.Repeat("x", 35) + `"}`, true},
        {"clean_text", `{"status": "ok", "count": 42}`, false},
        {"mixed", `{"user": "test@example.com", "count": 100}`, true},
    }
    
    for _, tc := range testCases {
        output := redactor.MaskToolResult(tc.result)
        changed := (output != tc.result)
        
        if changed != tc.mustRedact {
            fmt.Printf("FAIL: %s - expected redact=%v, got changed=%v\n", tc.name, tc.mustRedact, changed)
            fmt.Printf("  Input:  %s\n", tc.result)
            fmt.Printf("  Output: %s\n", output)
            panic("fast-path coverage failure")
        }
        fmt.Printf("PASS: %s\n", tc.name)
    }
}
EOF

    cd "${PROJECT_ROOT}" && go run "${test_file}" 2>&1 | tee "${TEST_OUTPUT_DIR}/mcp_fastpath.log"
    return $?
}

test_mcp_json_structure_preservation() {
    local test_file="${TEST_OUTPUT_DIR}/mcp_json.go"
    
    cat > "${test_file}" <<'EOF'
package main
import (
    "fmt"
    "encoding/json"
    "github.com/kaixuan/llm-gateway-go/mcp"
)

func main() {
    redactor := mcp.NewRedactor(true)
    
    // JSON structure must remain valid after redaction
    input := `{
        "user": {
            "email": "sensitive@example.com",
            "api_key": "sk-proj-` + repeatStr("a", 48) + `",
            "phone": "13912345678"
        },
        "data": [1, 2, 3],
        "status": "active"
    }`
    
    output := redactor.MaskToolResult(input)
    
    // Must be valid JSON
    var parsed map[string]interface{}
    if err := json.Unmarshal([]byte(output), &parsed); err != nil {
        panic(fmt.Sprintf("output not valid JSON: %v\n%s", err, output))
    }
    
    // Keys must be preserved
    if _, ok := parsed["user"]; !ok {
        panic("missing 'user' key after redaction")
    }
    if _, ok := parsed["data"]; !ok {
        panic("missing 'data' key after redaction")
    }
    
    // Safe values must be unchanged
    if parsed["status"] != "active" {
        panic(fmt.Sprintf("status altered: %v", parsed["status"]))
    }
    
    // Sensitive values must be redacted
    user := parsed["user"].(map[string]interface{})
    if email, ok := user["email"].(string); ok && email == "sensitive@example.com" {
        panic("email not redacted")
    }
    
    fmt.Println("PASS: JSON structure preserved, sensitive data redacted")
}

func repeatStr(s string, n int) string {
    result := ""
    for i := 0; i < n; i++ {
        result += s
    }
    return result
}
EOF

    cd "${PROJECT_ROOT}" && go run "${test_file}" 2>&1 | tee "${TEST_OUTPUT_DIR}/mcp_json.log"
    return $?
}

test_mcp_pii_sensitivity_levels() {
    local test_file="${TEST_OUTPUT_DIR}/mcp_pii.go"
    
    cat > "${test_file}" <<'EOF'
package main
import (
    "fmt"
    "github.com/kaixuan/llm-gateway-go/mcp"
)

func main() {
    // Test PII masking can be disabled (for low-sensitivity tools)
    input := "Contact: 13912345678, email: test@example.com"
    
    // With PII enabled
    redactorOn := mcp.NewRedactor(true)
    outputOn := redactorOn.Mask(input)
    if outputOn == input {
        panic("PII not masked when enabled")
    }
    fmt.Println("PASS: PII masked when enabled")
    
    // With PII disabled (credentials still masked)
    redactorOff := mcp.NewRedactor(false)
    outputOff := redactorOff.Mask(input)
    if outputOff != input {
        panic("PII masked when disabled")
    }
    fmt.Println("PASS: PII preserved when disabled")
    
    // Credentials always masked regardless of PII setting
    credInput := "key: sk-" + repeatStr("x", 40)
    if redactorOff.Mask(credInput) == credInput {
        panic("credential not masked with PII=false")
    }
    fmt.Println("PASS: credentials always masked")
}

func repeatStr(s string, n int) string {
    result := ""
    for i := 0; i < n; i++ {
        result += s
    }
    return result
}
EOF

    cd "${PROJECT_ROOT}" && go run "${test_file}" 2>&1 | tee "${TEST_OUTPUT_DIR}/mcp_pii.log"
    return $?
}

# =============================================================================
# SECTION 3: Cross-Layer Integration Tests
# =============================================================================

test_audit_credential_detection_coverage() {
    local test_file="${TEST_OUTPUT_DIR}/audit_coverage.go"
    
    cat > "${test_file}" <<'EOF'
package main
import (
    "fmt"
    "github.com/kaixuan/llm-gateway-go/domains/secretmask"
    "github.com/kaixuan/llm-gateway-go/mcp"
)

func main() {
    // Verify audit environment can detect all credential types
    // that secretmask and MCP redaction handle
    
    credentials := []string{
        "sk-" + repeatStr("a", 48),
        "gsk_" + repeatStr("b", 52),
        "AKIAIOSFODNN7EXAMPLE",
        "AIzaSyD-" + repeatStr("c", 35),
        "github_pat_" + repeatStr("d", 60),
    }
    
    for _, cred := range credentials {
        // All layers must mask it
        secretmaskOutput := secretmask.MaskSecrets(cred)
        if secretmaskOutput == cred {
            panic(fmt.Sprintf("secretmask missed: %s", cred[:20]))
        }
        
        redactor := mcp.NewRedactor(false)
        mcpOutput := redactor.Mask(cred)
        if mcpOutput == cred {
            panic(fmt.Sprintf("MCP missed: %s", cred[:20]))
        }
        
        fmt.Printf("PASS: all layers mask %s...\n", cred[:min(15, len(cred))])
    }
}

func repeatStr(s string, n int) string {
    result := ""
    for i := 0; i < n; i++ {
        result += s
    }
    return result
}

func min(a, b int) int {
    if a < b { return a }
    return b
}
EOF

    cd "${PROJECT_ROOT}" && go run "${test_file}" 2>&1 | tee "${TEST_OUTPUT_DIR}/audit_coverage.log"
    return $?
}

# =============================================================================
# SECTION 4: Performance and Stress Tests
# =============================================================================

test_desensitization_performance() {
    local test_file="${TEST_OUTPUT_DIR}/performance.go"
    
    cat > "${test_file}" <<'EOF'
package main
import (
    "fmt"
    "strings"
    "time"
    "github.com/kaixuan/llm-gateway-go/domains/secretmask"
    "github.com/kaixuan/llm-gateway-go/mcp"
)

func main() {
    // Performance baseline: should handle typical request sizes efficiently
    
    // Small payload (1KB)
    small := strings.Repeat("normal text ", 85) // ~1KB
    start := time.Now()
    for i := 0; i < 1000; i++ {
        _ = secretmask.MaskSecrets(small)
    }
    smallDuration := time.Since(start)
    fmt.Printf("1KB x 1000: %v (%.2f µs/op)\n", smallDuration, float64(smallDuration.Microseconds())/1000)
    
    // Large payload with credentials (100KB)
    large := strings.Repeat("text ", 10000) + "sk-" + strings.Repeat("x", 48)
    start = time.Now()
    for i := 0; i < 100; i++ {
        _ = secretmask.MaskSecrets(large)
    }
    largeDuration := time.Since(start)
    fmt.Printf("100KB x 100: %v (%.2f ms/op)\n", largeDuration, float64(largeDuration.Milliseconds())/100)
    
    // MCP layer with JSON
    jsonPayload := `{"result":"` + strings.Repeat("data", 5000) + `"}`
    redactor := mcp.NewRedactor(true)
    start = time.Now()
    for i := 0; i < 100; i++ {
        _ = redactor.MaskToolResult(jsonPayload)
    }
    mcpDuration := time.Since(start)
    fmt.Printf("MCP 20KB x 100: %v (%.2f ms/op)\n", mcpDuration, float64(mcpDuration.Milliseconds())/100)
    
    // Performance regression guard: should complete in reasonable time
    if smallDuration > 10*time.Second {
        panic("small payload too slow")
    }
    if largeDuration > 30*time.Second {
        panic("large payload too slow")
    }
    
    fmt.Println("PASS: performance within acceptable bounds")
}
EOF

    cd "${PROJECT_ROOT}" && go run "${test_file}" 2>&1 | tee "${TEST_OUTPUT_DIR}/performance.log"
    return $?
}

# =============================================================================
# SECTION 5: Negative/Mutation Tests (Verify detection works)
# =============================================================================

test_mutation_detection() {
    local test_file="${TEST_OUTPUT_DIR}/mutation.go"
    
    cat > "${test_file}" <<'EOF'
package main
import (
    "fmt"
    "strings"
    "github.com/kaixuan/llm-gateway-go/domains/secretmask"
)

func main() {
    // Verify that if masking is broken, we detect it
    // (These should all PASS by detecting the credential)
    
    mustMask := []string{
        "sk-" + strings.Repeat("a", 48),
        "gsk_" + strings.Repeat("b", 52),
        "Bearer " + strings.Repeat("c", 40),
    }
    
    for _, cred := range mustMask {
        output := secretmask.MaskSecrets(cred)
        
        // If credential appears in output, masking is broken
        if strings.Contains(output, cred) {
            fmt.Printf("DETECTED: credential leaked: %s\n", cred[:20])
            panic("MUTATION CAUGHT: masking broken")
        }
        
        // Must contain placeholder
        if !strings.Contains(output, secretmask.Placeholder) {
            fmt.Printf("DETECTED: placeholder missing for: %s\n", cred[:20])
            panic("MUTATION CAUGHT: placeholder missing")
        }
    }
    
    fmt.Println("PASS: mutation detection working (all credentials properly masked)")
}
EOF

    cd "${PROJECT_ROOT}" && go run "${test_file}" 2>&1 | tee "${TEST_OUTPUT_DIR}/mutation.log"
    return $?
}

# =============================================================================
# Main Execution
# =============================================================================

main() {
    log_info "=================================================="
    log_info "Security Desensitization Integration Test Suite"
    log_info "Output: ${TEST_OUTPUT_DIR}"
    log_info "=================================================="
    
    # Verify prerequisites
    if ! command -v go &> /dev/null; then
        echo "ERROR: go not found in PATH"
        exit 2
    fi
    
    if [ ! -f "${PROJECT_ROOT}/go.mod" ]; then
        echo "ERROR: go.mod not found at ${PROJECT_ROOT}"
        exit 2
    fi
    
    log_info "Prerequisites verified"
    echo ""
    
    # SECTION 1: secretmask Layer
    log_info "=== SECTION 1: secretmask Layer Tests ==="
    run_test "secretmask_vendor_patterns" test_secretmask_vendor_patterns || true
    run_test "secretmask_word_boundary" test_secretmask_word_boundary || true
    run_test "secretmask_idempotency" test_secretmask_idempotency || true
    run_test "secretmask_boundary_cases" test_secretmask_boundary_cases || true
    echo ""
    
    # SECTION 2: MCP Redaction Layer
    log_info "=== SECTION 2: MCP Redaction Layer Tests ==="
    run_test "mcp_fast_path_coverage" test_mcp_fast_path_coverage || true
    run_test "mcp_json_structure_preservation" test_mcp_json_structure_preservation || true
    run_test "mcp_pii_sensitivity_levels" test_mcp_pii_sensitivity_levels || true
    echo ""
    
    # SECTION 3: Cross-Layer Integration
    log_info "=== SECTION 3: Cross-Layer Integration Tests ==="
    run_test "audit_credential_detection_coverage" test_audit_credential_detection_coverage || true
    echo ""
    
    # SECTION 4: Performance
    log_info "=== SECTION 4: Performance Tests ==="
    run_test "desensitization_performance" test_desensitization_performance || true
    echo ""
    
    # SECTION 5: Mutation Detection
    log_info "=== SECTION 5: Mutation/Negative Tests ==="
    run_test "mutation_detection" test_mutation_detection || true
    echo ""
    
    # Summary
    log_info "=================================================="
    log_info "Test Summary"
    log_info "=================================================="
    log_info "Total Tests: ${TEST_TOTAL}"
    log_info "Passed: ${PASS_COUNT}"
    if [ "${FAIL_COUNT}" -gt 0 ]; then
        log_fail "Failed: ${FAIL_COUNT}"
    else
        log_info "Failed: ${FAIL_COUNT}"
    fi
    log_info "Output directory: ${TEST_OUTPUT_DIR}"
    echo ""
    
    if [ "${FAIL_COUNT}" -gt 0 ]; then
        echo -e "${RED}[FAIL]${NC}" "OVERALL: FAILED (${FAIL_COUNT}/${TEST_TOTAL} tests failed)"
        exit 1
    else
        echo -e "${GREEN}[PASS]${NC}" "OVERALL: PASSED (${PASS_COUNT}/${TEST_TOTAL} tests passed)"
        exit 0
    fi
}

# Run if executed directly
if [ "${BASH_SOURCE[0]}" = "${0}" ]; then
    main "$@"
fi
