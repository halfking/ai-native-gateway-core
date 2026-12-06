# Casdoor OAuth & Organization Management Test Flows

**Added**: 2026-12-06  
**Location**: `maestro/flows/10-*.yaml`, `maestro/flows/11-*.yaml`, `maestro/flows/12-*.yaml`  
**Purpose**: Verify Casdoor OAuth integration and organization-level permission management

## Overview

This document describes three new Maestro test flows added to verify:
1. **Flow 10**: Casdoor OAuth authentication integration
2. **Flow 11**: Manual org_id assignment via admin UI
3. **Flow 12**: Organization-level permission isolation

## Flow 10: Casdoor OAuth (`maestro/flows/10-casdoor-oauth.yaml`)

### Purpose
Verify Casdoor OAuth authentication works end-to-end with the gateway.

### Coverage
- OAuth UI elements exist (`/login`)
- OAuth endpoint available (`/api/auth/casdoor/login`)
- Redirect to Casdoor works
- Standard login still functional
- Post-login state verification

### Hybrid Testing Strategy
Due to Maestro web driver limitations (README §6.3, §6.6), full OAuth automation is impossible:
- **Tier 1 (this flow)**: UI state verification
- **Tier 2 (CDP tools)**: OAuth callback simulation (`maestro/tools/simulate-casdoor-oauth.mjs` - TBD)
- **Tier 3 (manual)**: Complete end-to-end OAuth flow

### Prerequisites
- `CASDOOR_CLIENT_SECRET` must be real value (currently placeholder)
- `CASDOOR_CLIENT_ID` matches Casdoor app configuration
- Callback URL in Casdoor whitelist
- Test user exists in Casdoor instance

### Execution
```bash
# Basic run (UI verification only)
maestro test maestro/flows/10-casdoor-oauth.yaml \
  --env ADMIN_USER=admin \
  --env ADMIN_PASSWORD=<password> \
  --env BASE_URL=http://192.168.31.211:8781

# With API-level testing (requires separate script)
bash maestro/tools/test-casdoor-endpoints.sh  # TBD
```

### Known Limitations
- Cannot automate actual OAuth flow in browser
- Cannot verify org_id auto-assignment without database access
- Requires manual verification for complete coverage

## Flow 11: Manual org_id Assignment (`maestro/flows/11-manual-org-assignment.yaml`)

### Purpose
Verify administrators can assign/clear org_id via UI and API constraints are enforced.

### Coverage
- Organization management page (`/orgs`) accessible
- Tenant detail page shows user list with org column
- Organization & user quota tab visible
- Organization detail page structure complete

### Test Scenarios
1. Navigate to organization management
2. View tenant users with org_id column
3. Access organization quota tab
4. View organization details

### API Verification Tool
```bash
# Verify org_id assignment via API
bash maestro/tools/verify-org-assignment.sh <user_id> <expected_org_id> \
  [base_url] [session_token]

# Example
bash maestro/tools/verify-org-assignment.sh 123 456 \
  http://192.168.31.211:8781 "session_token_here"
```

### Execution
```bash
maestro test maestro/flows/11-manual-org-assignment.yaml \
  --env ADMIN_USER=admin \
  --env ADMIN_PASSWORD=<password> \
  --env ADMIN_DISPLAY_NAME="Admin" \
  --env BASE_URL=http://192.168.31.211:8781 \
  --env TENANT_ID=default
```

### Known Limitations
- Cannot operate complex element-plus dropdowns (Maestro limitation)
- Complete org_id assignment workflow requires API-level or manual verification
- Requires `data-testid` attributes on UI components for full automation

### Test Data Requirements
- Use `test-*` prefix for all test resources
- ID range: 9001-9999 (避免与生产数据冲突)
- Example organizations: `test-org-1`, `test-org-2`

## Flow 12: Organization Isolation (`maestro/flows/12-org-isolation.yaml`)

### Purpose
Verify users can only access data from their assigned organization.

### Coverage
- Admin can view all organizations
- Organization management page accessible
- Tenant detail page user filtering
- Organization quota tab data isolation

### Test Scenarios
1. Admin logs in and views all organizations
2. Access tenant detail user list
3. View organization quota distribution
4. Verify isolation (requires test users)

### API Verification Tool
```bash
# Test organization-level isolation
bash maestro/tools/test-org-isolation.sh

# With environment variables
export BASE_URL=http://192.168.31.211:8781
export TEST_ORG_1_ID=1
export TEST_ORG_2_ID=2
export TEST_USER_A_SESSION="session_token_a"
export TEST_USER_B_SESSION="session_token_b"
export ADMIN_SESSION="admin_session_token"

bash maestro/tools/test-org-isolation.sh
```

### Execution
```bash
# Admin perspective only (current implementation)
maestro test maestro/flows/12-org-isolation.yaml \
  --env ADMIN_USER=admin \
  --env ADMIN_PASSWORD=<password> \
  --env ADMIN_DISPLAY_NAME="Admin" \
  --env BASE_URL=http://192.168.31.211:8781 \
  --env TENANT_ID=default

# Full multi-user test (requires test users)
maestro test maestro/flows/12-org-isolation.yaml \
  --env ADMIN_USER=admin \
  --env ADMIN_PASSWORD=<password> \
  --env TEST_USER_A=test-user-org-1 \
  --env TEST_USER_A_PASSWORD=<password> \
  --env TEST_USER_B=test-user-org-2 \
  --env TEST_USER_B_PASSWORD=<password>
```

### Prerequisites
- Test organizations created (IDs: 9001, 9002)
- Test users created with different org_id values
- Test user login credentials configured

## Test Data Setup

### SQL Setup Script
```sql
-- Create test organizations
INSERT INTO organizations (id, name, tenant_id, created_at, updated_at) VALUES
  (9001, 'test-org-1', 'default', NOW(), NOW()),
  (9002, 'test-org-2', 'default', NOW(), NOW());

-- Create test users (password hashes need to be generated)
INSERT INTO users (id, username, tenant_id, org_id, role, display_name, email, password_hash, enabled, created_at, updated_at) VALUES
  (9001, 'test-user-org-1', 'default', 9001, 'user', 'Test User Org 1', 'test1@example.com', '<bcrypt_hash>', true, NOW(), NOW()),
  (9002, 'test-user-org-2', 'default', 9002, 'user', 'Test User Org 2', 'test2@example.com', '<bcrypt_hash>', true, NOW(), NOW());
```

### Cleanup Script
```sql
-- Remove test data
DELETE FROM users WHERE id IN (9001, 9002);
DELETE FROM organizations WHERE id IN (9001, 9002);
```

## Verification Checklist

### Flow 10 (OAuth)
- [ ] OAuth login button visible on `/login`
- [ ] OAuth endpoint returns 302 redirect
- [ ] Callback handler processes OAuth response
- [ ] User session established after OAuth login
- [ ] org_id automatically assigned (database verification)

### Flow 11 (Manual Assignment)
- [ ] Organization management page loads
- [ ] Tenant detail user list shows org column
- [ ] Organization quota tab accessible
- [ ] Organization detail page loads
- [ ] API verification passes for assignment

### Flow 12 (Isolation)
- [ ] Admin views all organizations
- [ ] User A sees only org 1 data (API test)
- [ ] User B sees only org 2 data (API test)
- [ ] Cross-org API access returns 403
- [ ] UI shows appropriate data filtering

## Integration with Existing Test Suite

### Adding to Test Runner
To run all organization-related tests:
```bash
# Create runner script
cat > maestro/run-org-tests.sh << 'EOF'
#!/usr/bin/env bash
set -euo pipefail

BASE_URL="${BASE_URL:-http://192.168.31.211:8781}"
ADMIN_USER="${ADMIN_USER:-admin}"
ADMIN_PASSWORD="${ADMIN_PASSWORD:?ADMIN_PASSWORD required}"

echo "=== Running Organization Management Tests ==="

# Flow 11: Manual org_id assignment
echo "→ Testing manual org_id assignment..."
maestro test maestro/flows/11-manual-org-assignment.yaml \
  --env BASE_URL="$BASE_URL" \
  --env ADMIN_USER="$ADMIN_USER" \
  --env ADMIN_PASSWORD="$ADMIN_PASSWORD" \
  --env ADMIN_DISPLAY_NAME="Admin" \
  --env TENANT_ID=default

# Flow 12: Organization isolation
echo "→ Testing organization isolation..."
maestro test maestro/flows/12-org-isolation.yaml \
  --env BASE_URL="$BASE_URL" \
  --env ADMIN_USER="$ADMIN_USER" \
  --env ADMIN_PASSWORD="$ADMIN_PASSWORD" \
  --env ADMIN_DISPLAY_NAME="Admin" \
  --env TENANT_ID=default

# Flow 10: Casdoor OAuth (if configured)
if [ -n "${CASDOOR_CLIENT_SECRET:-}" ]; then
  echo "→ Testing Casdoor OAuth..."
  maestro test maestro/flows/10-casdoor-oauth.yaml \
    --env BASE_URL="$BASE_URL" \
    --env ADMIN_USER="$ADMIN_USER" \
    --env ADMIN_PASSWORD="$ADMIN_PASSWORD" \
    --env ADMIN_DISPLAY_NAME="Admin"
else
  echo "⚠ Skipping OAuth test: CASDOOR_CLIENT_SECRET not set"
fi

echo "✓ All organization tests completed"
EOF

chmod +x maestro/run-org-tests.sh
```

### Adding to Verification Gates
```bash
# In verify.sh or similar
bash maestro/run-org-tests.sh
```

## Troubleshooting

### OAuth Flow Issues
**Problem**: OAuth redirect fails  
**Solution**: Verify `CASDOOR_CLIENT_SECRET` is real value, not placeholder

**Problem**: Callback returns error  
**Solution**: Check callback URL is in Casdoor whitelist

### org_id Assignment Issues
**Problem**: Cannot assign org_id via UI  
**Solution**: Use API verification tool directly

**Problem**: Cross-tenant assignment succeeds  
**Solution**: Verify tenant_id constraints in database

### Isolation Test Issues
**Problem**: Test users cannot login  
**Solution**: Verify bcrypt password hashes, check user enabled status

**Problem**: API isolation tests skipped  
**Solution**: Set session token environment variables

## References

- Design document: `maestro/CASDOOR_FLOWS_DESIGN.md`
- Main README: `maestro/README.md`
- Maestro web driver limitations: §6.3, §6.6
- CDP session seeding: §6.5

## Changelog

- **2026-12-06**: Initial implementation of flows 10, 11, 12
- **2026-12-06**: Added API verification tools
- **2026-12-06**: Created design document with detailed specifications
