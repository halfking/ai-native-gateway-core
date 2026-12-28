# CI Execution Report - Example

**Generated:** 2026-12-28 22:00:00 UTC  
**Workflow:** full-test-suite.yml  
**Run ID:** 12345678  
**Status:** This is an example report

---

## Summary

| Metric | Value |
|--------|-------|
| Status | completed |
| Conclusion | success |
| Branch | main |
| Trigger | push |
| Title | feat(ci): 完整测试套件CI配置与覆盖率报告 |
| Started | 2026-12-28T13:51:00Z |
| Updated | 2026-12-28T14:15:30Z |
| Duration | 24 minutes 30 seconds |

## Workflow URL

```
https://github.com/org/repo/actions/runs/12345678
```

## Jobs Status

### go-tests

- **Status**: completed
- **Conclusion**: success
- **Started**: 2026-12-28T13:51:15Z
- **Completed**: 2026-12-28T14:03:45Z
- **Duration**: 12 minutes 30 seconds

**Key Metrics**:
- Tests Run: 847 tests
- Tests Passed: 845 tests
- Tests Failed: 0
- Tests Skipped: 2 (database dependent)
- Coverage: 82.4%

### security-tests

- **Status**: completed
- **Conclusion**: success
- **Started**: 2026-12-28T13:51:20Z
- **Completed**: 2026-12-28T13:51:35Z
- **Duration**: 15 seconds

**Key Metrics**:
- Total Tests: 10
- Passed: 10
- Failed: 0
- Coverage: 95%+

### frontend-tests

- **Status**: completed
- **Conclusion**: success
- **Started**: 2026-12-28T13:51:18Z
- **Completed**: 2026-12-28T13:57:30Z
- **Duration**: 6 minutes 12 seconds

**Key Metrics**:
- Test Suites: 466 passed
- Tests: 1,234 passed
- Coverage: 73.8%
  - Statements: 74.2%
  - Branches: 71.5%
  - Functions: 75.1%
  - Lines: 73.8%

### compile-verification

- **Status**: completed
- **Conclusion**: success
- **Started**: 2026-12-28T13:51:25Z
- **Completed**: 2026-12-28T13:53:10Z
- **Duration**: 1 minute 45 seconds

**Key Metrics**:
- Binary Size: 121MB
- Build Warnings: 2 (vendor libraries)
- Build Errors: 0

### coverage-report

- **Status**: completed
- **Conclusion**: success
- **Started**: 2026-12-28T14:03:50Z
- **Completed**: 2026-12-28T14:04:15Z
- **Duration**: 25 seconds

**Artifacts Generated**:
- go-coverage.zip (2.3MB)
- frontend-coverage.zip (5.8MB)
- security-test-results.zip (450KB)
- combined-coverage-report.md (12KB)

### status-check

- **Status**: completed
- **Conclusion**: success
- **Started**: 2026-12-28T14:04:20Z
- **Completed**: 2026-12-28T14:04:25Z
- **Duration**: 5 seconds

---

## Coverage Analysis

### Go Coverage Breakdown

| Package | Coverage | Status |
|---------|----------|--------|
| domains/secretmask | 94.2% | ✅ Excellent |
| domains/streaming | 78.5% | ✅ Good |
| internal/ir | 85.3% | ✅ Excellent |
| admin | 76.8% | ⚠️ Needs improvement |
| mcp | 88.1% | ✅ Excellent |
| cmd/gateway | 65.4% | ⚠️ Needs improvement |
| **Overall** | **82.4%** | ✅ **Target Met** |

### Frontend Coverage Breakdown

| Component Type | Coverage | Status |
|----------------|----------|--------|
| Views | 78.5% | ✅ Good |
| Components | 82.1% | ✅ Excellent |
| Composables | 71.2% | ✅ Good |
| Utils | 85.6% | ✅ Excellent |
| **Overall** | **73.8%** | ✅ **Target Met** |

---

## Artifacts

Download artifacts using:
```bash
gh run download 12345678
```

Available artifacts:

1. **go-coverage.zip** (2.3MB)
   - coverage-go.out
   - coverage-go.html
   - coverage-go-summary.txt

2. **frontend-coverage.zip** (5.8MB)
   - coverage/ (complete HTML report)
   - coverage-summary.json

3. **security-test-results.zip** (450KB)
   - .test-output/ (test logs and results)

4. **combined-coverage-report.md** (12KB)
   - Markdown summary report

---

## Test Failures and Warnings

### Failures

✅ No test failures

### Warnings

⚠️ **Go Build Warnings** (2):
- vendor/github.com/shoenig/go-m1cpu/cpu.go:75 - Variable length array folded (gcc extension)
- vendor/github.com/shoenig/go-m1cpu/cpu.go:77 - Variable length array folded (gcc extension)

**Impact**: None (vendor library warnings)

⚠️ **Coverage Below Target** (2 packages):
- admin: 76.8% (target: 80%)
- cmd/gateway: 65.4% (target: 80%)

**Recommendation**: Add tests for uncovered paths

---

## Performance Metrics

### Execution Times

| Phase | Time | Percentage |
|-------|------|------------|
| Go Tests | 12m 30s | 51% |
| Frontend Tests | 6m 12s | 25% |
| Security Tests | 15s | 1% |
| Compile | 1m 45s | 7% |
| Coverage Report | 25s | 2% |
| Other | 3m 23s | 14% |
| **Total** | **24m 30s** | **100%** |

### Resource Usage

- **CPU**: Average 60% utilization
- **Memory**: Peak 4.2GB
- **Disk**: 1.8GB temporary files
- **Network**: 450MB downloads (dependencies)

---

## Next Steps

✅ **All tests passed!**

### Immediate Actions

1. ✅ Download and review coverage reports
   ```bash
   gh run download 12345678
   open go-coverage/coverage-go.html
   open frontend-coverage/coverage/index.html
   ```

2. ✅ Review warnings (if any)
   - 2 vendor library warnings (non-blocking)

3. ✅ Merge PR if applicable
   - All checks passed
   - Coverage targets met
   - No blocking issues

### Follow-up Actions

1. 📊 **Improve Coverage** (Optional)
   - admin package: Add 3.2% coverage
   - cmd/gateway: Add 14.6% coverage

2. 📈 **Track Trends**
   - Save coverage reports to history
   - Compare with previous runs
   - Monitor coverage trends

3. 📝 **Update Documentation**
   - Update CHANGELOG if needed
   - Document new features
   - Update API docs

---

## Comparison with Previous Run

| Metric | Previous | Current | Change |
|--------|----------|---------|--------|
| Go Coverage | 81.2% | 82.4% | +1.2% ✅ |
| Frontend Coverage | 72.5% | 73.8% | +1.3% ✅ |
| Test Count | 2,075 | 2,091 | +16 ✅ |
| Duration | 25m 15s | 24m 30s | -45s ✅ |
| Failures | 0 | 0 | - ✅ |

**Trend**: 📈 Improving

---

## Related Links

- [CI Configuration](.github/workflows/full-test-suite.yml)
- [CI Usage Guide](docs/ci/full-test-suite-guide.md)
- [CI Monitoring Guide](docs/ci/ci-monitoring-guide.md)
- [Test Validation Report](docs/test/test-validation-report-20261228.md)

---

**Report generated by**: scripts/monitor-ci-status.sh  
**Report type**: Example / Template  
**Actual runs**: Use `bash scripts/monitor-ci-status.sh` to generate real reports
