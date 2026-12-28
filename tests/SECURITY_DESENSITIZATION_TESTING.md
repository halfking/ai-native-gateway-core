# Security Desensitization Testing Guide

## Overview

This document describes the independent test suite for gateway model invocation desensitization and security checks. The test suite validates the complete security stack without touching production systems or using real credentials.

## Test Scope

### Layers Tested

1. **domains/secretmask** - Credential pattern masking
   - Vendor-specific patterns (OpenAI, Anthropic, Groq, DigitalOcean, HuggingFace, Stripe, GitHub, Slack, GitLab, AWS, Google)
   - Word boundary detection (avoid false positives on identifiers)
   - Idempotency guarantees
   - Edge cases (empty, unicode, very large payloads)

2. **mcp/redact** - Tool result redaction with PII
   - Fast-path pre-screening coverage
   - JSON structure preservation
   - PII sensitivity level controls
   - Credential and PII layered masking

3. **Cross-layer integration**
   - Audit environment credential detection
   - End-to-end desensitization pipeline
   - Performance characteristics

## Test Design Principles

✅ **Uses ONLY mock data** - No real credentials ever used  
✅ **Complete isolation** - No network calls, no production connections  
✅ **Self-contained** - All test fixtures generated in-memory  
✅ **Clear reporting** - Pass/fail with detailed logs  
✅ **CI/CD ready** - Exit codes and output suitable for automation  
✅ **Performance aware** - Includes baseline performance tests  

## Running the Tests

### Local Execution

```bash
# Run the complete test suite
cd /path/to/llm-gateway-go-codex
bash tests/security_desensitization_integration_test.sh

# Output will be in tests/.test-output/desensitization-TIMESTAMP/
```

### Expected Output

```
[INFO] ==================================================
[INFO] Security Desensitization Integration Test Suite
[INFO] Output: tests/.test-output/desensitization-20261228-095700
[INFO] ==================================================
[INFO] Prerequisites verified

[INFO] === SECTION 1: secretmask Layer Tests ===
[INFO] Running: secretmask_vendor_patterns
[PASS] secretmask_vendor_patterns
[INFO] Running: secretmask_word_boundary
[PASS] secretmask_word_boundary
...

[INFO] ==================================================
[INFO] Test Summary
[INFO] ==================================================
[INFO] Total Tests: 11
[PASS] Passed: 11
[INFO] Failed: 0
[PASS] OVERALL: PASSED (11/11 tests passed)
```

### Exit Codes

- `0` - All tests passed
- `1` - One or more tests failed
- `2` - Setup error (missing dependencies, wrong directory, etc.)

## Test Categories

### Section 1: secretmask Layer Tests (4 tests)

**secretmask_vendor_patterns**
- Tests all vendor-specific credential patterns added in L507 audit
- Verifies: Groq, DigitalOcean, HuggingFace, Stripe, GitHub, Slack, GitLab
- Ensures credentials are completely redacted (no partial leaks)

**secretmask_word_boundary**
- Tests word boundary detection (L507 fix for false positives)
- Verifies identifiers like `task_type_sk_config` are NOT masked
- Verifies actual credentials after boundaries (space, quote, CJK) ARE masked

**secretmask_idempotency**
- Verifies masking is idempotent (mask(mask(x)) = mask(x))
- Tests single credentials, multiple credentials, pre-masked input

**secretmask_boundary_cases**
- Edge cases: empty strings, whitespace only, no credentials, very large (100KB)
- Unicode mixing, multiple identical credentials

### Section 2: MCP Redaction Layer Tests (3 tests)

**mcp_fast_path_coverage**
- Tests fast-path pre-screening catches all credential types
- Addresses L507 audit finding: previously missed pure-numeric PII and AKIA/AIza
- Verifies: phone numbers, bank cards, AWS keys, Google API keys

**mcp_json_structure_preservation**
- Ensures JSON remains valid after redaction
- Keys preserved, structure intact, only text values redacted
- Safe values unchanged, sensitive values masked

**mcp_pii_sensitivity_levels**
- Tests PII masking can be disabled for low-sensitivity tools
- Credentials always masked regardless of PII setting
- Configurable sensitivity levels work correctly

### Section 3: Cross-Layer Integration Tests (1 test)

**audit_credential_detection_coverage**
- Verifies all layers (secretmask + MCP) handle same credential types
- No gaps between layers
- Consistent masking behavior

### Section 4: Performance Tests (1 test)

**desensitization_performance**
- Baseline performance for typical request sizes
- Small payload (1KB): should process ~1000/sec
- Large payload (100KB): should complete in reasonable time
- Regression guard: alerts if performance degrades

### Section 5: Mutation/Negative Tests (2 tests)

**mutation_detection**
- Verifies test suite would catch broken masking
- Ensures credentials that MUST be masked are detected
- Guards against test suite false negatives

## Test Output Structure

```
tests/.test-output/desensitization-TIMESTAMP/
├── test.log                          # Full test execution log
├── secretmask_vendor.go             # Generated test programs
├── secretmask_vendor.log            # Individual test output
├── secretmask_boundary.go
├── secretmask_boundary.log
├── secretmask_idempotent.go
├── secretmask_idempotent.log
├── secretmask_edges.go
├── secretmask_edges.log
├── mcp_fastpath.go
├── mcp_fastpath.log
├── mcp_json.go
├── mcp_json.log
├── mcp_pii.go
├── mcp_pii.log
├── audit_coverage.go
├── audit_coverage.log
├── performance.go
├── performance.log
├── mutation.go
└── mutation.log
```

Each `.log` file contains detailed output from that specific test, making debugging straightforward.

## CI/CD Integration

### GitHub Actions Example

```yaml
name: Security Desensitization Tests

on:
  pull_request:
    paths:
      - 'domains/secretmask/**'
      - 'mcp/redact*.go'
      - 'mcp/audit*.go'
  push:
    branches: [main]

jobs:
  security-tests:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v3
      
      - name: Setup Go
        uses: actions/setup-go@v4
        with:
          go-version: '1.21'
      
      - name: Run Security Desensitization Tests
        run: |
          bash tests/security_desensitization_integration_test.sh
      
      - name: Upload Test Results
        if: always()
        uses: actions/upload-artifact@v3
        with:
          name: desensitization-test-results
          path: tests/.test-output/desensitization-*/
          retention-days: 30
```

### Makefile Integration

Add to `Makefile`:

```makefile
.PHONY: test-security-desensitization
test-security-desensitization:
	@echo "Running security desensitization tests..."
	@bash tests/security_desensitization_integration_test.sh

.PHONY: test-security
test-security: test-security-desensitization
	@echo "All security tests completed"
```

Usage: `make test-security-desensitization`

## Extending the Test Suite

### Adding New Tests

1. Create a new test function following the pattern:

```bash
test_my_new_test() {
    local test_file="${TEST_OUTPUT_DIR}/my_test.go"
    
    cat > "${test_file}" <<'EOF'
package main
import (
    "fmt"
    "github.com/kaixuan/llm-gateway-go/domains/secretmask"
)

func main() {
    // Your test logic here
    // panic() on failure, print success messages
}
EOF

    cd "${PROJECT_ROOT}" && go run "${test_file}" 2>&1 | tee "${TEST_OUTPUT_DIR}/my_test.log"
    return $?
}
```

2. Add to main execution:

```bash
run_test "my_new_test" test_my_new_test || true
```

### Test Patterns

**Positive Test** - Verify expected behavior:
```go
if output != expected {
    panic(fmt.Sprintf("expected %q, got %q", expected, output))
}
```

**Negative Test** - Verify rejection/masking:
```go
if strings.Contains(output, sensitive) {
    panic("sensitive data leaked")
}
```

**Idempotency Test**:
```go
first := process(input)
second := process(first)
if first != second {
    panic("not idempotent")
}
```

## Known Limitations

### What This Test Suite Covers

✅ Pattern-based credential detection  
✅ PII redaction (email, phone, ID, bank card)  
✅ JSON structure preservation  
✅ Word boundary detection  
✅ Performance baselines  
✅ Layer integration  

### What This Test Suite Does NOT Cover

❌ **Non-canonical credential formats** - Vendor-specific variations not in patterns  
❌ **Semantic analysis** - Understanding context (e.g., "password: hunter2")  
❌ **Binary data** - Only tests text-based credentials  
❌ **Network interception** - Assumes credentials already in gateway memory  
❌ **Storage layer** - Database/disk persistence not tested here  

### Residual Risks (Per L507 Audit)

The test suite validates that **known patterns** are masked. However:

- **Unknown vendor formats** may not be detected
- **This is risk reduction, not elimination**
- Calling code (especially audit environment) should NOT assume "all credentials are masked"

## Troubleshooting

### Test Failures

1. Check the specific `.log` file in test output directory
2. Look for panic messages indicating what failed
3. Verify go.mod dependencies are up to date: `go mod download`

### Common Issues

**"go not found"** - Install Go 1.21+ and ensure in PATH  
**"go.mod not found"** - Run from project root directory  
**Import errors** - Run `go mod tidy` to sync dependencies  
**Permission denied** - Ensure script is executable: `chmod +x tests/security_desensitization_integration_test.sh`  

## Related Documentation

- `domains/secretmask/secretmask.go` - Credential masking implementation
- `mcp/redact.go` - MCP layer redaction logic
- `docs/12小时内修订审计-*.md` - Audit reports with security findings
- L507 audit (§7-2) - Vendor pattern additions and word boundary fix

## Verification Status

| Component | Test Coverage | Status |
|-----------|--------------|--------|
| secretmask vendor patterns | ✅ 7 vendors | VERIFIED |
| secretmask word boundaries | ✅ Positive+negative | VERIFIED |
| secretmask idempotency | ✅ Multiple scenarios | VERIFIED |
| secretmask edge cases | ✅ 6 scenarios | VERIFIED |
| MCP fast-path coverage | ✅ All credential types | VERIFIED |
| MCP JSON preservation | ✅ Structure+semantics | VERIFIED |
| MCP PII sensitivity | ✅ On/off + credentials | VERIFIED |
| Cross-layer integration | ✅ All layers | VERIFIED |
| Performance baselines | ✅ 1KB, 100KB payloads | VERIFIED |
| Mutation detection | ✅ Negative control | VERIFIED |

**Last Verified:** 2026-12-28  
**Test Suite Version:** 1.0  
**Total Tests:** 11  
**Pass Rate Target:** 100%
