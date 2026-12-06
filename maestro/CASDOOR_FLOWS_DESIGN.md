# Maestro Test Flows Design: Casdoor OAuth + org_id Management

**Version**: 2026-12-06  
**Target Environment**: 211 (http://192.168.31.211:8781)  
**Status**: Design Phase

## 1. Executive Summary

This document designs three new Maestro test flows to cover:
1. **Flow 10**: Casdoor OAuth complete authentication flow
2. **Flow 11**: Manual org_id assignment via admin UI
3. **Flow 12**: Organization-level permission isolation verification

**Key Decision**: Given Maestro's web driver limitations (§6.3, §6.6 of README), we adopt a **hybrid approach**:
- Use Maestro for UI state verification and navigation
- Use CDP/API for complex operations (OAuth token exchange, data verification)
- Document manual verification steps where automation is impractical

---

## 2. Prerequisites & Constraints

### 2.1 Environment Requirements
- **211 Gateway**: Running at http://192.168.31.211:8781
- **Casdoor Instance**: https://auth.itestu.cn
- **Admin Credentials**: `ADMIN_USER` / `ADMIN_PASSWORD` (must be set)
- **Casdoor Config**: `CASDOOR_CLIENT_SECRET` must be real value (currently placeholder)

### 2.2 Known Limitations (from README §6.3, §6.6)
❌ `evalScript` is **no-op** in web flows - cannot execute page JavaScript  
❌ `${output.*}` only evaluates in JVM, not in browser context  
❌ `pressKey: Escape` not supported on web  
✓ Can use `id:`, `text:`, `visible:` assertions  
✓ Can use CDP tools for page-level operations  

### 2.3 Test Data Requirements
- **Tenant**: `default` (existing)
- **Test Users**: Create `casdoor-test-user-1`, `casdoor-test-user-2`
- **Test Orgs**: Use existing orgs or create `test-org-1`, `test-org-2`
- **Cleanup**: All test-* resources should be deleted after test completion

---

## 3. Flow 10: Casdoor OAuth Complete Flow

### 3.1 Scope & Objectives
**Goal**: Verify that Casdoor OAuth authentication flow works end-to-end and automatically assigns org_id.

**Coverage**:
- OAuth login button is visible and clickable
- Redirect to Casdoor works
- Callback handler processes OAuth response
- User session is established
- org_id is automatically assigned (if configured in Casdoor)

### 3.2 Design Decision: Hybrid Approach

Given Maestro's limitations, we **cannot** fully automate the OAuth flow through browser. Instead:

**Tier 1 - Maestro Flow (UI States)**:
- Verify OAuth login UI elements exist
- Verify callback URL handling
- Verify post-login state

**Tier 2 - CDP Tool (OAuth Simulation)**:
- Use `maestro/tools/simulate-casdoor-oauth.mjs` (new)
- Simulate OAuth callback with valid tokens
- Verify session establishment

**Tier 3 - Manual Verification** (documented):
- Complete OAuth flow through real browser
- Verify org_id assignment in Casdoor response

### 3.3 Flow Structure

```yaml
# maestro/flows/10-casdoor-oauth.yaml
url: ${BASE_URL}
---
- launchApp

# §1 Verify OAuth UI Elements Exist
- openLink: "${BASE_URL}/login"
- extendedWaitUntil:
    visible: '使用 Casdoor 登录'  # or similar OAuth button text
    timeout: 10000
    
# §2 Verify OAuth Endpoint Availability
- openLink: "${BASE_URL}/api/auth/casdoor/login"
- extendedWaitUntil:
    # Should redirect to Casdoor - verify by checking URL contains auth.itestu.cn
    # Note: Maestro cannot read current URL, so we verify by checking for Casdoor page elements
    visible: '.*Casdoor.*'
    timeout: 10000
    optional: true  # May fail if not configured

# §3 Verify Callback Endpoint Exists
# This section would require manual verification or API-level testing
# See: maestro/tools/test-casdoor-callback.mjs

# §4 Post-OAuth State Verification
# After OAuth login (manual or via CDP tool), verify:
- openLink: "${BASE_URL}/dashboard"
- extendedWaitUntil:
    visible: '仪表盘'
    timeout: 10000
```

### 3.4 Companion Tool: `maestro/tools/simulate-casdoor-oauth.mjs`

```javascript
// Simulates OAuth callback with test token
// Usage: node maestro/tools/simulate-casdoor-oauth.mjs --cdp http://127.0.0.1:9222 --url http://192.168.31.211:8781
// 
// Steps:
// 1. Connect to Chrome via CDP
// 2. Navigate to callback URL with mock OAuth code
// 3. Verify session cookie is set
// 4. Verify user info is populated
// 5. Query database to verify org_id assignment
```

### 3.5 Verification Criteria

| Criterion | Method | Expected Result |
|-----------|--------|-----------------|
| OAuth button visible | Maestro flow | Button with "Casdoor" text exists |
| OAuth redirect works | Manual/API | 302 to auth.itestu.cn |
| Callback handler works | API test | 200 OK, sets session cookie |
| org_id assigned | Database query | User record has org_id > 0 |
| Session established | Maestro flow | Dashboard loads, user menu visible |

### 3.6 Known Gaps & Mitigations

**Gap 1**: Cannot automate actual OAuth flow in browser  
**Mitigation**: Provide manual test procedure + API-level simulation

**Gap 2**: Cannot verify Casdoor user creation without API access  
**Mitigation**: Document prerequisite: test user must exist in Casdoor

**Gap 3**: Cannot read current URL to verify redirect  
**Mitigation**: Verify by checking page elements (Casdoor logo, login form)

---

## 4. Flow 11: Manual org_id Assignment

### 4.1 Scope & Objectives
**Goal**: Verify admin can manually assign/clear org_id via UI and API constraints are enforced.

**Test Cases**:
1. Assign org_id to user (same tenant)
2. Clear org_id (set to 0)
3. Verify cross-tenant protection (cannot assign org from different tenant)
4. Verify UI reflects assignment immediately
5. Verify API returns updated value

### 4.2 Flow Structure

```yaml
# maestro/flows/11-manual-org-assignment.yaml
url: ${BASE_URL}
---
- launchApp
- runFlow:
    file: _shared/login.yaml
    env:
      ADMIN_USER: ${ADMIN_USER}
      ADMIN_PASSWORD: ${ADMIN_PASSWORD}

# §1 Navigate to Users Management
- evalScript: "${output.t0 = Date.now()}"
- openLink: "${BASE_URL}/users"
- extendedWaitUntil:
    visible: '用户管理'
    timeout: 20000

# §2 Open User Detail for Test User
# Assuming user list has test user, we need to click on it
# This requires knowing test user's ID or using search
- tapOn: '测试用户'  # or use data-testid if available
- extendedWaitUntil:
    visible: '组织'  # org_id field label
    timeout: 10000

# §3 Assign Organization
# Look for org_id dropdown/selector
- tapOn:
    id: 'user-org-selector'  # Need to verify actual selector
- tapOn: 'test-org-1'  # Select organization from dropdown
- tapOn: '保存'  # Save button

# §4 Verify Assignment Success
- extendedWaitUntil:
    visible: '保存成功'  # or similar success message
    timeout: 5000

# §5 Verify Assignment Persisted
# Reopen same user, verify org shows selected value
- openLink: "${BASE_URL}/users"
- tapOn: '测试用户'
- extendedWaitUntil:
    visible: 'test-org-1'  # org name should be visible
    timeout: 10000

# §6 Clear Assignment (set org_id = 0)
- tapOn:
    id: 'user-org-selector'
- tapOn: '清除'  # or select "None" option
- tapOn: '保存'

# §7 Verify Clear Success
- extendedWaitUntil:
    visible: '保存成功'
    timeout: 5000
```

### 4.3 API-Level Verification Tool

```bash
# maestro/tools/verify-org-assignment.sh
# Verifies org_id assignment via API

USER_ID=$1
EXPECTED_ORG_ID=$2

# Query user endpoint
ACTUAL=$(curl -s "http://192.168.31.211:8781/api/admin/users/${USER_ID}" \
  -H "Cookie: llmgw_session=${SESSION_TOKEN}" | jq -r '.org_id')

if [ "$ACTUAL" = "$EXPECTED_ORG_ID" ]; then
  echo "✓ org_id verified: ${ACTUAL}"
  exit 0
else
  echo "✗ org_id mismatch: expected=${EXPECTED_ORG_ID}, actual=${ACTUAL}"
  exit 1
fi
```

### 4.4 Test Matrix

| Test Case | Action | Expected Result | Verification |
|-----------|--------|-----------------|--------------|
| TC1: Assign org | Select org from dropdown | org_id set to org's ID | API GET user |
| TC2: Clear org | Select "None" or 0 | org_id set to 0 | API GET user |
| TC3: Same tenant | Assign org in same tenant | Success | API returns 200 |
| TC4: Cross-tenant | Try assign org from diff tenant | Blocked | API returns 403/400 |
| TC5: UI reflection | After assignment | UI shows org name | Visual verification |

### 4.5 Data-testid Requirements

**To implement this flow, frontend needs**:
- `data-testid="user-row-{id}"` on user list rows
- `data-testid="user-org-selector"` on org dropdown
- `data-testid="user-org-save-btn"` on save button
- `data-testid="user-org-value"` to display current org

**Action Required**: Add these testids to `UserDetailDrawer.vue` or relevant component.

---

## 5. Flow 12: Organization Permission Isolation

### 5.1 Scope & Objectives
**Goal**: Verify users can only see data from their assigned organization.

**Test Scenarios**:
1. User A (org=1) logs in → sees org 1 data only
2. User B (org=2) logs in → sees org 2 data only
3. Admin views org detail pages → can see all orgs
4. API returns 403 when accessing other org's data

### 5.2 Flow Structure

```yaml
# maestro/flows/12-org-isolation.yaml
url: ${BASE_URL}
---
- launchApp

# §1 Setup: Ensure test users exist with different orgs
# This requires pre-setup or API calls to create users

# §2 Test User A (org_id = 1)
- runFlow:
    file: _shared/login.yaml
    env:
      ADMIN_USER: ${TEST_USER_A}
      ADMIN_PASSWORD: ${TEST_USER_A_PASSWORD}

# §3 Verify User A sees only org 1 data
- openLink: "${BASE_URL}/orgs"
- extendedWaitUntil:
    visible: 'test-org-1'
    timeout: 10000
- assertNotVisible:
    text: 'test-org-2'  # Should NOT see other org

# §4 Logout User A
- tapOn:
    id: 'app-user-menu'
- tapOn: '退出登录'

# §5 Test User B (org_id = 2)
- runFlow:
    file: _shared/login.yaml
    env:
      ADMIN_USER: ${TEST_USER_B}
      ADMIN_PASSWORD: ${TEST_USER_B_PASSWORD}

# §6 Verify User B sees only org 2 data
- openLink: "${BASE_URL}/orgs"
- extendedWaitUntil:
    visible: 'test-org-2'
    timeout: 10000
- assertNotVisible:
    text: 'test-org-1'  # Should NOT see other org

# §7 Admin can see all
- runFlow:
    file: _shared/login.yaml
    env:
      ADMIN_USER: ${ADMIN_USER}
      ADMIN_PASSWORD: ${ADMIN_PASSWORD}
      
- openLink: "${BASE_URL}/orgs"
- extendedWaitUntil:
    visible: 'test-org-1'
    timeout: 10000
- extendedWaitUntil:
    visible: 'test-org-2'
    timeout: 10000
```

### 5.3 API-Level Isolation Tests

```bash
# maestro/tools/test-org-isolation.sh
# Tests API-level isolation

# Test 1: User A cannot access org 2 data
curl -f "http://192.168.31.211:8781/api/orgs/2" \
  -H "Cookie: llmgw_session=${USER_A_SESSION}" \
  && echo "✗ FAIL: User A accessed org 2" && exit 1

# Test 2: User B cannot access org 1 data  
curl -f "http://192.168.31.211:8781/api/orgs/1" \
  -H "Cookie: llmgw_session=${USER_B_SESSION}" \
  && echo "✗ FAIL: User B accessed org 1" && exit 1

echo "✓ PASS: Isolation verified"
```

### 5.4 Verification Criteria

| Criterion | Method | Expected Result |
|-----------|--------|-----------------|
| UI isolation | Maestro flow | User only sees own org in lists |
| API isolation | API test | 403/404 when accessing other org |
| Admin access | Maestro flow | Admin sees all orgs |
| Data leakage | Database query | No cross-org data joins |

---

## 6. Implementation Plan

### Phase 1: Infrastructure (Estimated 2 hours)
- [ ] Add data-testids to `UserDetailDrawer.vue`
- [ ] Add data-testids to `OrganizationUsersView.vue`
- [ ] Create test users in 211 database
- [ ] Create test orgs in 211 database
- [ ] Set real `CASDOOR_CLIENT_SECRET` in gateway.env

### Phase 2: Flow 11 Implementation (Estimated 2 hours)
- [ ] Write `11-manual-org-assignment.yaml`
- [ ] Create `tools/verify-org-assignment.sh`
- [ ] Test locally against 211
- [ ] Document test data requirements

### Phase 3: Flow 12 Implementation (Estimated 2 hours)
- [ ] Write `12-org-isolation.yaml`
- [ ] Create `tools/test-org-isolation.sh`
- [ ] Test isolation with multiple user sessions
- [ ] Document cleanup procedure

### Phase 4: Flow 10 Implementation (Estimated 4 hours)
- [ ] Write `10-casdoor-oauth.yaml` (UI verification only)
- [ ] Create `tools/simulate-casdoor-oauth.mjs`
- [ ] Document manual OAuth test procedure
- [ ] Test callback handler

### Phase 5: Integration & Documentation (Estimated 2 hours)
- [ ] Update `maestro/README.md` with new flows
- [ ] Add flows to `run-local.sh` or create separate runner
- [ ] Write cleanup scripts
- [ ] Create verification checklist

**Total Estimated Time**: 12 hours

---

## 7. Risk Assessment

| Risk | Probability | Impact | Mitigation |
|------|-------------|--------|------------|
| Casdoor OAuth cannot be automated | High | High | Hybrid approach + manual procedure |
| Test data conflicts with production | Medium | High | Use test-* prefix, document cleanup |
| Maestro limitations block implementation | Medium | Medium | Use CDP tools as fallback |
| 211 environment unavailable | Low | High | Test locally first, document 211 setup |
| Captcha blocks automated login | Medium | High | Use CDP session seeding (§6.5) |

---

## 8. Success Criteria

Flow 10 (OAuth):
- ✓ OAuth UI elements verified
- ✓ Callback handler tested (API level)
- ✓ Manual procedure documented
- ✓ org_id assignment verified (1 case minimum)

Flow 11 (Manual Assignment):
- ✓ Assign org_id via UI
- ✓ Clear org_id via UI
- ✓ Cross-tenant protection verified
- ✓ API verification passes

Flow 12 (Isolation):
- ✓ User A sees only org 1
- ✓ User B sees only org 2
- ✓ Admin sees all orgs
- ✓ API returns 403 for cross-org access

---

## 9. Open Questions for Owner

1. **Casdoor Access**: Do we have admin access to https://auth.itestu.cn to create test users?
2. **OAuth Configuration**: What is the correct `CASDOOR_CLIENT_SECRET` value?
3. **Test Users**: Should we create test users or use existing ones? Preferred naming convention?
4. **Cleanup**: Should tests clean up after themselves or leave data for inspection?
5. **Priority**: Which flow should be implemented first if time is limited?

---

## 10. Next Steps

**Immediate** (Ready to execute):
1. Review this design with owner
2. Answer open questions
3. Add required data-testids to frontend components

**After Approval**:
1. Implement Flow 11 first (simplest, no OAuth complexity)
2. Test on 211 environment
3. Implement Flow 12
4. Implement Flow 10 last (most complex)

---

## Appendix A: File Structure

```
maestro/
├── flows/
│   ├── 10-casdoor-oauth.yaml          # New
│   ├── 11-manual-org-assignment.yaml  # New
│   └── 12-org-isolation.yaml          # New
├── tools/
│   ├── simulate-casdoor-oauth.mjs     # New - OAuth simulation
│   ├── verify-org-assignment.sh       # New - API verification
│   └── test-org-isolation.sh          # New - Isolation test
└── run-org-tests.sh                   # New - Run all org-related tests
```

## Appendix B: Example Test Data

```sql
-- Create test organizations
INSERT INTO organizations (id, name, tenant_id, created_at) VALUES
  (9001, 'test-org-1', 'default', NOW()),
  (9002, 'test-org-2', 'default', NOW());

-- Create test users
INSERT INTO users (id, username, tenant_id, org_id, role, password_hash) VALUES
  (9001, 'test-user-org-1', 'default', 9001, 'user', '...'),
  (9002, 'test-user-org-2', 'default', 9002, 'user', '...');
```

**Cleanup**:
```sql
DELETE FROM users WHERE id IN (9001, 9002);
DELETE FROM organizations WHERE id IN (9001, 9002);
```
