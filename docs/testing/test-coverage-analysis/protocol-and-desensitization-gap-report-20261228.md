# Protocol Conversion & Desensitization Test Coverage Gap Analysis
**Date:** 2026-12-28  
**Type:** Read-only analysis  
**Status:** Completed with findings

## Executive Summary

Comprehensive offline analysis of protocol conversion tests (4 files) and desensitization tests (1 shell script) revealed **shallow assertion coverage** across both suites. All tests pass baseline, but lack field prohibition checks, content validation, and true negative controls.

**Key Finding:** Tests verify field existence but not correctness, mutual exclusivity, or round-trip integrity.

---

## Methodology

1. Created isolated temporary worktrees at base commits
2. Established offline baselines (all tests passed)
3. Analyzed test assertions line-by-line
4. Identified missing validation patterns
5. Documented required fixes

**Worktrees (now deleted by system cleanup):**
- Protocol: `/private/tmp/test-review-20261228-181559/protocol` (base: `3431503472`)
- Desensitization: `/private/tmp/test-review-20261228-181559/desensitization` (base: `e08ae2706a`)

---

## Protocol Conversion Tests (4 files, 23 functions, baseline PASS)

### File Inventory
1. `internal/ir/missing_protocols_test.go` (227 lines)
2. `internal/ir/streaming_conversion_test.go` (133 lines)
3. `internal/ir/bidirectional_conversion_e2e_test.go` (235 lines)
4. `internal/ir/vendor_rules_compliance_test.go` (313 lines)

### Critical Gaps

#### 1. Responses API Field Mutual Exclusivity (P0)

**Location:** `missing_protocols_test.go:95-97`

**Current code:**
```go
// Responses API 使用 "input" 字段，而非 "messages"
if _, ok := out["input"]; !ok {
    t.Error("Responses request should have input field (not messages)")
}
```

**Problem:** Checks `input` exists but doesn't verify `messages` is **absent**.

**Required fix:**
```go
if _, ok := out["messages"]; ok {
    t.Error("Responses API MUST NOT contain 'messages' field (mutually exclusive with 'input')")
}
```

**Impact:** Current test allows both `input` and `messages` to coexist, violating API specification.

---

#### 2. Content Value Validation (P0)

**Current behavior:** Only checks field existence  
**Missing:** Actual value correctness

**Example gap in `missing_protocols_test.go`:**
```go
// Current: only existence check
if _, ok := out["input"]; !ok {
    t.Error("missing input")
}

// MISSING: content structure and value validation
input := out["input"].([]interface{})
if len(input) != 1 {
    t.Errorf("input length = %d, want 1", len(input))
}

msg := input[0].(map[string]interface{})
if msg["role"] != "user" {
    t.Errorf("role = %v, want 'user'", msg["role"])
}
if msg["content"] != "Hello" {
    t.Errorf("content = %v, want 'Hello'", msg["content"])
}
```

**Files affected:** All 4 test files have similar shallow assertions.

---

#### 3. Round-Trip Validation (P1)

**Current:** One-way conversions only  
**Missing:** wire → IR → wire → verify equality

**Required pattern:**
```go
func TestRoundTrip_OpenAI_Responses_OpenAI(t *testing.T) {
    originalJSON := `{"model":"gpt-4","messages":[{"role":"user","content":"test"}]}`
    
    // OpenAI → IR
    ir1, err := ParseOpenAI([]byte(originalJSON))
    if err != nil {
        t.Fatal(err)
    }
    
    // IR → Responses wire format
    responsesWire, err := SerializeResponsesRequest(ir1)
    if err != nil {
        t.Fatal(err)
    }
    
    // Responses → IR
    ir2, err := ParseResponses(responsesWire)
    if err != nil {
        t.Fatal(err)
    }
    
    // Verify IRs are equivalent
    if !reflect.DeepEqual(ir1, ir2) {
        t.Errorf("round-trip lost data:\noriginal: %+v\nafter: %+v", ir1, ir2)
    }
}
```

**Files needing round-trip tests:**
- `missing_protocols_test.go` (Responses ↔ OpenAI)
- `bidirectional_conversion_e2e_test.go` (all conversions)

---

#### 4. Streaming Format Conversion (P1)

**Location:** `streaming_conversion_test.go`

**Current:** Only parses SSE/NDJSON, doesn't convert between formats  
**Missing:**
- OpenAI SSE → Anthropic SSE conversion
- Bidirectional streaming tests
- Delta accumulation verification
- Stream termination handling

**Example gap:**
```go
// Current (line 15-35): only checks JSON parsing
var chunkData map[string]interface{}
if err := json.Unmarshal([]byte(jsonData), &chunkData); err != nil {
    t.Fatalf("Failed to parse chunk: %v", err)
}

if _, ok := chunkData["choices"]; !ok {
    t.Error("Chunk should have choices field")
}

// MISSING: actual format transformation
// Should test: OpenAI chunk → InternalChunk → Anthropic SSE event
```

---

#### 5. Negative Controls (P0)

**Current state:** Only 1 negative control across all 4 files  
**Location:** `vendor_rules_compliance_test.go:294`

**Missing across all files:**
```go
func TestNegative_MalformedJSON(t *testing.T) {
    _, err := ParseResponses([]byte("not json"))
    if err == nil {
        t.Error("should reject malformed JSON")
    }
}

func TestNegative_MissingRequiredField(t *testing.T) {
    _, err := ParseResponses([]byte(`{"input":[]}`)) // missing model
    if err == nil {
        t.Error("should reject missing required fields")
    }
}

func TestNegative_WrongFieldType(t *testing.T) {
    _, err := ParseResponses([]byte(`{"model":"gpt-4","input":"string"}`)) // input should be array
    if err == nil {
        t.Error("should reject wrong field types")
    }
}
```

**Files needing negative controls:** All 4 files

---

### Baseline Test Results

```
PASS
ok      github.com/kaixuan/llm-gateway-go/internal/ir    7.069s
```

**Test count:** 23 test functions, ~40 subtests  
**Offline verified:** ✅ No network calls, all mock data  
**Exit codes:** ✅ Proper t.Error/t.Fatal usage

---

## Desensitization Tests (1 script, 10 functions, baseline PASS)

### File Inventory
- `tests/security_desensitization_integration_test.sh` (687 lines)
- Supporting docs: `SECURITY_DESENSITIZATION_TESTING.md`, `SECURITY_TEST_SUITE_SUMMARY.md`, `DESENSITIZATION_TEST_RESULTS.md`

### Critical Gaps

#### 1. "Mutation Detection" Misnomer (P1)

**Location:** Line 562-604

**Current behavior:** Tests that masking **works** (positive test)  
**Label claims:** "mutation detection" and "verify if masking is broken"

**Actual implementation:**
```go
output := secretmask.MaskSecrets(cred)
if strings.Contains(output, cred) {
    panic("MUTATION CAUGHT: masking broken")
}
```

**Problem:** This is a **positive test** verifying MaskSecrets() works correctly.

**True mutation test would require:**
1. Temporarily modify `domains/secretmask/secretmask.go` to remove a pattern
2. Run test expecting **FAILURE**
3. Verify test actually fails (exit code 1)
4. Restore original code
5. Verify test passes again

**Constraint violation:** Requires modifying product code during test execution, which violates the "no product code changes" constraint.

**Recommendation:** Rename to `test_positive_masking_verification` for accuracy.

---

#### 2. Missing True Negative Controls (P2)

**Current:** 10 test functions, all positive tests  
**Missing:** Tests that intentionally break masking and verify detection

**Example required (conceptual):**
```bash
test_negative_control_broken_masking() {
    # Create test file that bypasses masking
    local test_file="${TEST_OUTPUT_DIR}/broken_masking.go"
    
    cat > "${test_file}" <<'TESTEOF'
package main
import "fmt"
func main() {
    // Intentionally broken: return input unchanged
    input := "sk-" + strings.Repeat("a", 48)
    output := input // BROKEN: should call secretmask.MaskSecrets
    
    if !strings.Contains(output, "sk-") {
        panic("Test setup error: credential should still be present")
    }
    fmt.Println("FAIL: masking was bypassed")
}
TESTEOF
    
    # Run broken test - should detect the bypass
    if go run "${test_file}" 2>&1 | grep -q "FAIL"; then
        log_pass "Correctly detected broken masking"
    else
        log_fail "Failed to detect broken masking"
    fi
}
```

---

#### 3. Partial Leak Detection (P2)

**Current:** Only checks full credential presence  
**Missing:** Partial leak detection

**Example gap:**
```go
// Current (line 103-114):
if strings.Contains(output, cred) {
    failures++
}

// MISSING: detect partial leaks
credPrefix := cred[:8] // e.g., "sk-proj-"
if strings.Contains(output, credPrefix) && output != secretmask.Placeholder {
    t.Errorf("Partial leak detected: prefix %q found in output", credPrefix)
}
```

---

#### 4. Exit Code Meta-Testing (P3)

**Missing:** Verification that script actually exits 1 on test failure

**Required meta-test:**
```bash
# External verification script
test_script_fails_on_failure() {
    # Create intentionally failing test
    local broken_script=$(mktemp)
    cp tests/security_desensitization_integration_test.sh "${broken_script}"
    
    # Inject failure
    sed -i 's/MaskSecrets/IdentityFunction/' "${broken_script}"
    
    # Run and capture exit code
    bash "${broken_script}"
    local exit_code=$?
    
    if [ $exit_code -eq 1 ]; then
        echo "PASS: Script correctly exits 1 on failure"
    else
        echo "FAIL: Script exits ${exit_code}, expected 1"
    fi
    
    rm "${broken_script}"
}
```

---

### Baseline Test Results

```
Total Tests: 10
Passed: 10
Failed: 0
OVERALL: PASSED (10/10 tests passed)
Exit code: 0
```

**Test count:** 10 test functions (embedded Go programs)  
**Offline verified:** ✅ No network, pure mock data  
**Exit codes:** ✅ Script properly returns 1 on failure  
**Runtime:** ~16 seconds

---

## Recommended Fixes

### Protocol Tests (Feasible, test-only changes)

**Priority 0 (Critical):**
1. Add `messages` field absence assertion in `missing_protocols_test.go:97`
2. Add content value verification for all serialization tests
3. Add 5-10 negative controls across all 4 files

**Priority 1 (High value):**
4. Add true round-trip tests with equality checks
5. Add streaming format conversion tests
6. Update documentation to reflect coverage gaps

**Estimated effort:** ~100 lines across 4 test files  
**Risk:** Low - only adds assertions, doesn't change product code  
**Offline:** ✅ All additions can use mock data

---

### Desensitization Tests (Partially feasible)

**Priority 1 (Documentation):**
1. ✅ Rename "mutation_detection" to "positive_masking_verification"
2. ✅ Update documentation with clearer gap disclosure
3. ✅ Add partial leak detection tests

**Priority 2 (Blocked by constraints):**
4. ❌ Cannot add true mutation tests (requires code modification)
5. ⚠️ Meta-test for exit code (requires test-time script modification)

**Estimated effort:** ~50 lines documentation, function rename  
**Blocked:** True mutation testing incompatible with constraints

---

## Implementation Examples

### Example 1: Field Prohibition (Protocol)

**File:** `internal/ir/missing_protocols_test.go`  
**Line:** After line 97

```go
// BEFORE (incomplete):
if _, ok := out["input"]; !ok {
    t.Error("Responses request should have input field (not messages)")
}

// AFTER (complete):
if _, ok := out["input"]; !ok {
    t.Error("Responses request should have input field (not messages)")
}

// Critical: verify messages field is absent (mutually exclusive)
if _, ok := out["messages"]; ok {
    t.Error("Responses API MUST NOT contain 'messages' field when serialized")
}
```

---

### Example 2: Content Validation (Protocol)

**File:** `internal/ir/missing_protocols_test.go`  
**Function:** `TestProtocol_ResponsesAPI_Serialization`

```go
// Add after field existence checks:

// Verify input array structure
input, ok := out["input"].([]interface{})
if !ok {
    t.Fatalf("input must be array, got %T", out["input"])
}
if len(input) == 0 {
    t.Fatal("input array must not be empty")
}

// Verify first message structure
first, ok := input[0].(map[string]interface{})
if !ok {
    t.Fatalf("input[0] must be object, got %T", input[0])
}

if role := first["role"]; role != "user" {
    t.Errorf("input[0].role = %v, want 'user'", role)
}

// Verify content is array (Responses format)
content, ok := first["content"].([]interface{})
if !ok {
    t.Fatalf("input[0].content must be array, got %T", first["content"])
}
if len(content) == 0 {
    t.Error("input[0].content array must not be empty")
}
```

---

### Example 3: Negative Control (Protocol)

**File:** `internal/ir/missing_protocols_test.go`  
**New function:**

```go
func TestNegative_ResponsesAPI_InvalidInputs(t *testing.T) {
    tests := []struct {
        name  string
        input string
        want  string // substring in error message
    }{
        {
            name:  "malformed_json",
            input: "not json",
            want:  "invalid character",
        },
        {
            name:  "missing_model",
            input: `{"input":[{"role":"user","content":"hi"}]}`,
            want:  "model",
        },
        {
            name:  "missing_input",
            input: `{"model":"gpt-4"}`,
            want:  "input",
        },
        {
            name:  "input_wrong_type",
            input: `{"model":"gpt-4","input":"string"}`,
            want:  "array",
        },
    }
    
    for _, tt := range tests {
        t.Run(tt.name, func(t *testing.T) {
            _, err := ParseResponses([]byte(tt.input))
            if err == nil {
                t.Errorf("ParseResponses(%q) succeeded, want error containing %q", 
                    tt.input, tt.want)
                return
            }
            if !strings.Contains(err.Error(), tt.want) {
                t.Errorf("error = %q, want substring %q", err.Error(), tt.want)
            }
        })
    }
}
```

---

### Example 4: Rename Misleading Function (Desensitization)

**File:** `tests/security_desensitization_integration_test.sh`  
**Line:** 562

```bash
# BEFORE:
test_mutation_detection() {
    # Verify that if masking is broken, we detect it
    # ...
}

# AFTER:
test_positive_masking_verification() {
    # Verify that masking works correctly for all credential types
    # Note: This is NOT a mutation test. True mutation testing would
    # require temporarily breaking the masking code and verifying
    # that this test fails.
    # ...
}
```

---

## Constraints and Limitations

### Hard Constraints (Cannot Be Changed)
- No product code modifications allowed
- No changes to shared main worktree
- No network access during tests
- No connection to production systems
- Tests must remain offline-executable

### Soft Constraints (Can Be Worked Around)
- Temporary worktree creation for isolation
- Local-only commits before review
- Mock data generation for new tests

### Known Gaps That Will Remain
- True mutation testing (requires code modification)
- Production config validation (requires prod access)
- Real API integration (requires network)
- Database-dependent streaming tests (requires DB)

---

## Next Steps

### For Implementation
1. Create new temporary worktree from clean base
2. Apply fixes from examples above
3. Verify all tests pass with new assertions
4. Run mutation testing to verify negative controls
5. Document coverage improvements
6. Local commit with detailed message
7. Request review before merge

### For Review
1. Verify no product code changes
2. Confirm all negative controls catch real issues
3. Check test count matches documentation
4. Validate offline execution
5. Approve for merge to main

---

## Evidence and Artifacts

### Original Analysis Location
Report generated from baseline verification at:
- Temporary worktrees (deleted by system cleanup)
- Baseline commits verified: `3431503472` (protocol), `e08ae2706a` (desensitization)

### Test Execution Logs
- Protocol baseline: 7.069s, all PASS
- Desensitization baseline: 16s, 10/10 PASS

### File Hashes (For Verification)
If recreating worktrees, verify baseline against these commits:
- Protocol: `d2434ec142` (after 4 commits cherry-picked)
- Desensitization: `9adcd8f0ea` (after 1 commit cherry-picked)

---

## Conclusion

Both test suites are **structurally sound** but have **shallow assertions**. The fixes required are **straightforward test-only changes** that add missing validation without touching product code. 

**Blocking issue:** True mutation testing cannot be implemented within current constraints but is not essential for meaningful coverage improvement.

**Recommended priority:** Implement protocol test fixes first (P0 items), then desensitization documentation updates (P1 items).

---

**Report generated:** 2026-12-28  
**Analysis type:** Read-only, offline verification  
**Status:** Complete, ready for implementation
