# 211 Deployment Verification Checklist for Operations Team

**Task**: Verify commit 3f18998cf7 security fix on production server 211  
**Date**: 2026-12-09  
**Owner**: Operations / DevOps  
**Approval Required**: Security Team + Infra Lead

---

## Pre-Deployment Tasks (Staging Environment)

### Environment Setup
- [ ] Clone repo: `git clone ... && cd eelgrass`
- [ ] Checkout commit: `git checkout 3f18998cf7`
- [ ] Verify commit signature (if signed): `git verify-commit 3f18998cf7`

### Build Verification
```bash
[ ] go clean -cache
[ ] go mod download
[ ] go mod verify
[ ] go build -v -o /tmp/llm-gateway-test ./...
  Expected: Compiles without errors
```

### Unit Tests
```bash
[ ] go test -v ./admin/...    # Admin auth tests
[ ] go test -v ./middleware/...      # Middleware tests
[ ] go test -v -race ./...    # Race condition detection
  Expected: All tests PASS, 0 failures
```

### Authentication Tests (Staging)
```bash
[ ] Deploy test binary to staging-211
[ ] Test 1 - Empty Password:
    curl -X POST http://staging-211:3425/api/admin/login \
      -H 'Content-Type: application/json' \
      -d '{"username":"admin","password":""}' \
      -w '\nHTTP %{http_code}\n'
    Expected: HTTP 401 Unauthorized

[ ] Test 2 - Whitespace Password:
    curl -X POST http://staging-211:3425/api/admin/login \
      -H 'Content-Type: application/json' \
      -d '{"username":"admin","password":"   "}' \
      -w '\nHTTP %{http_code}\n'
    Expected: HTTP 401 Unauthorized

[ ] Test 3 - Wrong Password:
    curl -X POST http://staging-211:3425/api/admin/login \
      -H 'Content-Type: application/json' \
      -d '{"username":"admin","password":"wrongpassword"}' \
      -w '\nHTTP %{http_code}\n'
    Expected: HTTP 401 Unauthorized

[ ] Test 4 - Correct Password:
    curl -X POST http://staging-211:3425/api/admin/login \
      -H 'Content-Type: application/json' \
      -d '{"username":"admin","password":"<correct_password>"}' \
      -w '\nHTTP %{http_code}\n' \
      -c /tmp/cookies.txt
    Expected: HTTP 200 OK + Set-Cookie header
```

### Environment Variable Verification
```bash
[ ] Verify LLM_GATEWAY_ADMIN_PASSWORD is configured:
    echo "Length: $(echo -n $LLM_GATEWAY_ADMIN_PASSWORD | wc -c) chars"
    Expected: ≥ 32 characters

[ ] Verify password in env, NOT hardcoded in binary:
    strings /tmp/llm-gateway-test | grep -i 'hardcoded\|const.*password' | wc -l
    Expected: 0 (no hardcoded passwords found)

[ ] Check deployment script sets env var:
    grep -n 'LLM_GATEWAY_ADMIN_PASSWORD' deploy/systemd/llm-gateway.service
    or
    grep -n 'LLM_GATEWAY_ADMIN_PASSWORD' docker/Dockerfile | head -5
    Expected: Found in environment configuration
```

### CVE Dependency Check
```bash
[ ] go list -json all | jq '.Module | select(.Version | contains("-rc") or contains("-beta") or contains("-alpha")) | .Path'
    Expected: (empty output - no pre-release versions)

[ ] Nancy security check (if installed):
    nancy sleuth -n
    Expected: No CVE alerts OR all marked as accepted

[ ] Manual CVE check for golang.org/x:
    * golang.org/x/crypto v0.59.0  → Check https://pkg.go.dev/golang.org/x/crypto
    * golang.org/x/net v0.63.0     → Check https://pkg.go.dev/golang.org/x/net
    * golang.org/x/oauth2 v0.36.0  → Check https://pkg.go.dev/golang.org/x/oauth2
    Expected: No active CVE for any version
```

### Code Injection Tests
```bash
[ ] SQL Injection Test:
    curl -X POST http://staging-211:3425/api/admin/login \
      -H 'Content-Type: application/json' \
      -d '{"username":"admin; DROP TABLE users;--","password":"test"}' \
      -w '\nHTTP %{http_code}\n'
    Expected: HTTP 401 (not 500 database error)

[ ] OS Command Injection Test:
    curl -X POST http://staging-211:3425/api/admin/login \
      -H 'Content-Type: application/json' \
      -d '{"username":"admin","password":"$(whoami)"}' \
      -w '\nHTTP %{http_code}\n'
    Expected: HTTP 401 (not 200, not system command execution)

[ ] Path Traversal Test:
    curl -X POST http://staging-211:3425/api/admin/login \
      -H 'Content-Type: application/json' \
      -d '{"username":"../../../admin","password":"test"}' \
      -w '\nHTTP %{http_code}\n'
    Expected: HTTP 401 (not 200, not path traversal)
```

### Sign-Off
```
Staging Verification: ☐ APPROVED   ☐ FAILED   ☐ CONDITIONAL

Reviewed by: ________________   Date: __________
Approved by: ________________   Date: __________
```

---

## Deployment to Production (211 Server)

### Pre-Deployment Backup
```bash
[ ] SSH into 211:
    ssh root@211

[ ] Backup current binary:
    cp /usr/local/bin/llm-gateway /usr/local/bin/llm-gateway.backup-$(date +%s)
    ls -lh /usr/local/bin/llm-gateway*

[ ] Backup current systemd service:
    cp /etc/systemd/system/llm-gateway.service \
       /etc/systemd/system/llm-gateway.service.backup-$(date +%s)

[ ] Record current version:
    /usr/local/bin/llm-gateway -version > /tmp/version-before.txt 2>&1 || \
    curl http://localhost:3425/health | jq .version > /tmp/version-before.txt
    cat /tmp/version-before.txt

[ ] Record current commit:
    git rev-parse HEAD > /tmp/commit-before.txt
    cat /tmp/commit-before.txt
```

### Deployment Steps
```bash
[ ] Stop service:
    systemctl stop llm-gateway
    sleep 5
    ps aux | grep llm-gateway | grep -v grep
    Expected: (empty output - service stopped)

[ ] Deploy new binary:
    cp /path/to/new/llm-gateway-build /usr/local/bin/llm-gateway
    chmod +x /usr/local/bin/llm-gateway
    ls -lh /usr/local/bin/llm-gateway

[ ] Verify file permissions:
    stat /usr/local/bin/llm-gateway | grep -i 'access.*-rwxr'
    Expected: Executable by owner, readable by others

[ ] Check for missing dependencies:
    ldd /usr/local/bin/llm-gateway | grep -i 'not found'
    Expected: (empty output - all dependencies available)

[ ] Start service:
    systemctl start llm-gateway
    sleep 5

[ ] Verify service started:
    systemctl status llm-gateway
    ps aux | grep llm-gateway | grep -v grep
    Expected: Service running, 1-2 processes visible

[ ] Check startup logs:
    journalctl -u llm-gateway -n 20 --no-pager
    Expected: No errors, service listening on 0.0.0.0:3425
```

### Post-Deployment Verification (Immediate)

#### Health Check
```bash
[ ] Service responds to health endpoint:
    curl -s http://localhost:3425/health | jq .
    Expected: {"status":"healthy",...,"version":"..."}

[ ] Response time < 100ms:
    time curl -s http://localhost:3425/health > /dev/null
    Expected: real 0m0.0XX real time

[ ] Service logs have no errors:
    journalctl -u llm-gateway -n 50 --no-pager | grep -i 'error\|panic\|fatal'
    Expected: (empty output or non-fatal warnings only)
```

#### Authentication Tests
```bash
[ ] Admin Login - Empty Password (MUST FAIL):
    curl -X POST http://localhost:3425/api/admin/login \
      -H 'Content-Type: application/json' \
      -d '{"username":"admin","password":""}' \
      -w '\nHTTP %{http_code}\n' \
      -s -o /tmp/response.json
    cat /tmp/response.json
    Expected: HTTP 401 (NOT 200)
    
    ☐ PASS: Got 401 Unauthorized
    ☐ FAIL: Got 200 OK (SECURITY BREACH!)
    ☐ FAIL: Got 500 (service error)

[ ] Admin Login - Correct Credentials (MUST PASS):
    curl -X POST http://localhost:3425/api/admin/login \
      -H 'Content-Type: application/json' \
      -d '{"username":"admin","password":"<password>"}' \
      -w '\nHTTP %{http_code}\n' \
      -s -c /tmp/cookies.txt -o /tmp/response.json
    cat /tmp/response.json
    grep -i 'Set-Cookie' /tmp/response.json
    Expected: HTTP 200 + Session-Cookie header
    
    ☐ PASS: Got 200 OK with session cookie
    ☐ FAIL: Got 401 Unauthorized (config error)
    ☐ FAIL: Got 500 (service error)

[ ] Admin Login - Wrong Password (MUST FAIL):
    curl -X POST http://localhost:3425/api/admin/login \
      -H 'Content-Type: application/json' \
      -d '{"username":"admin","password":"wrongpassword"}' \
      -w '\nHTTP %{http_code}\n'
    Expected: HTTP 401 Unauthorized
    
    ☐ PASS: Got 401 Unauthorized
    ☐ FAIL: Got 200 OK (SECURITY BREACH!)
```

#### Version Check
```bash
[ ] New binary deployed:
    /usr/local/bin/llm-gateway -version 2>&1 || \
    curl http://localhost:3425/health | jq .version
    Expected: Version updated, commit matches 3f18998cf7

[ ] Git history shows new commit:
    git log --oneline -1
    Expected: Commit 3f18998cf7 or later

[ ] Database migrations applied (if any):
    curl -s http://localhost:3425/admin/status | jq .database_version
    Expected: Latest version (no migration pending)
```

#### Performance Check
```bash
[ ] Response latency stable:
    for i in {1..10}; do time curl -s http://localhost:3425/health > /dev/null; done
    Expected: All responses < 50ms

[ ] Memory usage reasonable:
    ps aux | grep llm-gateway | awk '{print $6}' | head -1
    Expected: < 500MB RSS (adjust based on baseline)

[ ] CPU usage normal:
    top -b -n 1 | grep llm-gateway
    Expected: < 5% CPU at idle

[ ] No goroutine leaks:
    curl -s http://localhost:3425/debug/pprof/goroutine | wc -l
    Expected: Stable goroutine count (not growing exponentially)
```

### Sign-Off for Deployment
```
Post-Deployment Verification: ☐ PASSED   ☐ FAILED   ☐ CONDITIONAL

Verified by:    ________________   Date: __________
Approved by:    ________________   Date: __________

Rollback Plan:  [ ] Ready if needed
```

---

## 24-Hour Monitoring (Post-Deployment)

### Hourly Checks (First 6 Hours)
```bash
[ ] Minute 5: systemctl status llm-gateway
[ ] Minute 15: curl http://localhost:3425/health | jq .version
[ ] Minute 30: journalctl -u llm-gateway -n 20 --since '30 min ago' | grep -i error
[ ] Minute 45: ps aux | grep llm-gateway | grep -c llm-gateway
[ ] Minute 60: Repeat all above
```

### Daily Logs Review (24 Hours Post-Deploy)
```bash
[ ] No authentication bypass attempts logged:
    grep -i 'admin.*login.*success' /var/log/llm-gateway/admin.log | \
    grep -i '{"password":""}'
    Expected: (empty output - no empty password logins)

[ ] No nil pointer panics:
    journalctl -u llm-gateway --since '24 hours ago' | grep -i 'panic\|segfault'
    Expected: (empty output)

[ ] No unhandled database errors:
    journalctl -u llm-gateway --since '24 hours ago' | grep -i 'database.*error'
    Expected: (empty output or expected connection errors only)

[ ] Admin API endpoints working:
    grep -c 'POST /api/admin' /var/log/llm-gateway/access.log | head -1
    Expected: > 10 (at least some admin requests)

[ ] Service uptime stable:
    systemctl show -p ActiveEnterTimestamp llm-gateway
    Expected: Timestamp from deployment time (no restart)
```

### Security Logs Review (24 Hours Post-Deploy)
```bash
[ ] Review failed login attempts:
    grep 'password.*mismatch\|unauthorized' /var/log/llm-gateway/*.log | wc -l
    Expected: 0-10 (normal, not hundreds)

[ ] Check for brute force attempts:
    grep 'login.*failed' /var/log/llm-gateway/admin.log | \
    awk '{print $1}' | sort | uniq -c | sort -nr | head -5
    Expected: No single IP with > 50 failed attempts in 1 hour

[ ] Verify no credentials in logs:
    grep -i 'password\|LLM_GATEWAY_ADMIN' /var/log/llm-gateway/*.log | \
    grep -v 'LLM_GATEWAY_ADMIN_PASSWORD.*set'
    Expected: (empty output - no plaintext passwords logged)

[ ] Check for privilege escalation attempts:
    grep -i 'admin.*root\|sudo.*admin\|privilege' /var/log/llm-gateway/*.log
    Expected: (empty output - no escalation attempts)
```

### Decision Gate After 24 Hours
```
Is deployment stable and secure?

[ ] YES - All checks PASSED, production ready
    → Close deployment ticket, document lessons learned
    → Schedule routine CVE scans (monthly)
    → Update runbooks with new version info

[ ] NO - Some checks FAILED or inconclusive
    → Investigate root cause immediately
    → Document findings in incident report
    → Prepare rollback if needed
    → Re-verify after fixes applied
    
[ ] ROLLBACK REQUIRED - Critical security issue found
    → Execute rollback procedure immediately
    → Restore /usr/local/bin/llm-gateway.backup-*
    → Restart service: systemctl restart llm-gateway
    → File incident report (security team)
    → Block further deployments until issue resolved
```

---

## Rollback Procedure (If Needed)

### Emergency Rollback
```bash
# 1. Stop current service
systemctl stop llm-gateway

# 2. Restore previous binary
cp /usr/local/bin/llm-gateway.backup-$(ls -t /usr/local/bin/llm-gateway.backup-* | head -1 | xargs basename) \
   /usr/local/bin/llm-gateway
   
# 3. Restore previous systemd config (if changed)
cp /etc/systemd/system/llm-gateway.service.backup-* \
   /etc/systemd/system/llm-gateway.service
   
# 4. Reload and start
systemctl daemon-reload
systemctl start llm-gateway
sleep 5

# 5. Verify restoration
systemctl status llm-gateway
curl http://localhost:3425/health | jq .
```

---

## Approval Sign-Off

| Role | Name | Signature | Date |
|------|------|-----------|------|
| Code Reviewer | _____________ | _____________ | ______ |
| Security Team | _____________ | _____________ | ______ |
| Ops Lead | _____________ | _____________ | ______ |
| Infra Lead | _____________ | _____________ | ______ |

**Deployment Approval**: ☐ APPROVED   ☐ REJECTED   ☐ ON HOLD

**Conditional Approvals**:
- [ ] Must complete Phase 1 staging tests first
- [ ] Security team must review auth test results
- [ ] No deploy window conflicts with other services

**Deployment Window**: _________________ (UTC)  
**Estimated Duration**: 15-30 minutes  
**Rollback Window**: 24 hours

---

**Document Version**: 1.0  
**Last Updated**: 2026-12-09  
**Maintained by**: Security + Infrastructure Team

