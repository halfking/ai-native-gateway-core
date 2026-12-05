# Three-Tier Quota System - Implementation Completion Guide

## Summary of Completed Work

This session has successfully laid the groundwork for the three-tier quota system implementation:

### 1. API Layer Enhancement ✅
**File**: `web/src/api/windowQuota.ts`

Added comprehensive three-tier quota support:
```typescript
// Three-tier data structures
export interface OrgQuotaInfo { org_id, org_name, balance_credits, limit_credits, utilization }
export interface UserQuotaInfo { user_id, username, balance_credits, limit_credits, utilization }
export interface ThreeTierQuotaSummary { tenant_id, tenant_balance, organizations[], users[], timestamp }

// API client functions
export async function getOrgQuotas(tenantId: string): Promise<OrgQuotaInfo[]>
export async function getUserQuotasByOrg(orgId: number): Promise<UserQuotaInfo[]>
export async function getThreeTierQuotaSummary(tenantId: string): Promise<ThreeTierQuotaSummary>

// Utility functions
export function getRemainingQuota(tenantBalance, orgBalance, userBalance): number
export function isOverLimitAnyTier(tenantBalance, orgBalance, userBalance): boolean
```

**Status**: Ready for use. Backend APIs must be verified to exist.

### 2. Organization Users Management Component ✅
**File**: `web/src/views/OrganizationUsersView.vue`

A new Vue component for displaying all users in an organization with their quota information:
- Lists users with their balance_credits, limit_credits, and utilization percentage
- Responsive table design with proper styling
- Color-coded utilization (green <50%, amber 50-80%, red >80%)
- Error handling and loading states
- Uses lazy loading pattern

**Key Features**:
- Fetches user quotas from backend via `getUserQuotasByOrg(orgId)`
- Displays formatted quota values
- Shows utilization percentage with color coding
- Integrates with existing i18n system (8 languages)

### 3. Router Configuration ✅
**File**: `web/src/router.ts`

Added new route:
```typescript
{ path: '/orgs/:orgId/users', component: OrganizationUsersView, meta: { requiresSuper: true } }
```

**Access Control**: Requires super_admin role (via `meta: { requiresSuper: true }`)

### 4. i18n Support ✅
**Files**: `web/src/locales/*/windowQuota.ts` (8 languages)

Added/Updated keys across all 8 supported languages:
- `common.unlimited` - "Unlimited" label
- `common.users` - "Users" label  
- `dialog.confirmTitle` - Confirmation dialog title
- `windowQuota.balance` - "Balance"
- `windowQuota.limit` - "Limit"
- `windowQuota.utilization` - "Utilization"
- `windowQuota.orgUsersSubtitle` - Organization users subtitle

---

## Remaining Implementation Tasks

### Phase 1: Core Display (Priority: HIGH)

#### Task 1.1: Verify Backend API Endpoints
**Files to check**:
- `admin/billing_handlers.go` - Look for endpoints:
  - `GET /api/admin/billing/orgs/{tenantID}/quotas`
  - `GET /api/admin/billing/orgs/{orgId}/users/quotas`
  - `GET /api/admin/billing/quotas/{tenantID}?tier=all`

**Action Required**:
```bash
grep -n "handleBilling.*Org\|handleBilling.*User" admin/billing_handlers.go
# If not found, may need to implement or verify endpoint naming
```

#### Task 1.2: TenantDetailView Enhancement
**File**: `web/src/views/TenantDetailView.vue`

**Changes Required**:
1. Add new tab type to `activeTab` ref: `'org-quotas'`
2. Import API functions:
   ```typescript
   import { getThreeTierQuotaSummary, type ThreeTierQuotaSummary } from '../api/windowQuota'
   ```
3. Add data refs:
   ```typescript
   const threeUtierSummary = ref<ThreeTierQuotaSummary | null>(null)
   const quotaLoading = ref(false)
   ```
4. Add tab button in template: `<button :class="{ active: activeTab === 'org-quotas' }" @click="switchTab('org-quotas')">Organizations & Users Quota</button>`
5. Add tab content with:
   - Tenant-level balance and utilization bar
   - Organization-level table with drill-down links to OrganizationUsersView
   - User-level aggregated metrics

**Component Structure**:
```vue
<!-- Three-Tier Quota Matrix Tab -->
<div v-if="activeTab === 'org-quotas'" class="tab-content">
  <!-- Tenant Summary Card -->
  <TenantQuotaCard :summary="threeUtierSummary" />
  
  <!-- Organization Grid/Table -->
  <OrganizationQuotaTable 
    :orgs="threeUtierSummary?.organizations" 
    @drill-down="openOrgUsers"
  />
  
  <!-- User Aggregated Metrics -->
  <UserQuotaAggregates :users="threeUtierSummary?.users" />
</div>
```

#### Task 1.3: UsersView Enhancement
**File**: `web/src/views/UsersView.vue`

**Changes Required**:
1. Add wallet data structure to User interface:
   ```typescript
   interface User {
     // ... existing fields
     balance_credits?: number
     limit_credits?: number
   }
   ```
2. Create function to fetch wallet info (batch or per-user):
   ```typescript
   async function loadUserWallets() {
     // For each user, fetch wallet via API
     // Pattern: /api/admin/users/{tenantId}/{userId}/wallet
   }
   ```
3. Add table column header: `<th>{{ t('windowQuota.balance') }}</th>`
4. Add table cell in row: 
   ```vue
   <td class="col-num">{{ fmtNum(u.balance_credits) }}</td>
   ```
5. Optional: Add filter button for "over-limit users"

**Performance Consideration**: Batch load all wallets in one API call if possible to avoid N+1 queries.

### Phase 2: Analytics & Utilities (Priority: MEDIUM)

#### Task 2.1: Create Quota Utility Module
**File**: `web/src/utils/quotaHelper.ts` (new file)

```typescript
/**
 * Format quota balance for display
 * @example formatQuotaBalance(1000) => "1,000"
 */
export function formatQuotaBalance(credits: number | undefined): string

/**
 * Get alert level based on utilization
 * @returns 'normal' | 'warning' | 'critical'
 */
export function getQuotaAlertLevel(utilization: number): string

/**
 * Determine which tier is the bottleneck
 * @returns { tier: 'tenant' | 'org' | 'user', remaining: number }
 */
export function getBottleneckTier(tenant: number, org: number, user: number)

/**
 * Get color code for quota status
 * @returns CSS color value
 */
export function getQuotaStatusColor(alertLevel: string): string

/**
 * Check if any tier is over limit
 */
export function isAnyTierOverLimit(tenant: number, org: number, user: number): boolean
```

#### Task 2.2: Enhance UsageTrendExplorer
**File**: `web/src/views/admin/UsageTrendExplorer.vue`

**Changes Required**:
1. Add drill-down controls to switch between tenant/org/user views
2. When viewing org, show user distribution breakdown
3. Display quota consumption as percentage of limit
4. Add comparison mode: "Show remaining quota vs. consumption"
5. Legend to indicate: tenant quota > org quota > user quota (priority chain)

### Phase 3: Testing & Deployment (Priority: HIGH)

#### Task 3.1: Run Linting & Type Checking
```bash
cd web
npx tsc --noEmit 2>&1 | grep -E "(windowQuota|OrganizationUsers|router)" || echo "No errors in quota components"
npx eslint src/views/OrganizationUsersView.vue src/api/windowQuota.ts --fix
```

#### Task 3.2: Test New Component
```bash
cd web
npm run test -- OrganizationUsersView.test.ts
# If no test file exists, create basic one:
# - Test API call invoked
# - Test table renders with data
# - Test error state
# - Test loading state
```

#### Task 3.3: Build Frontend
```bash
cd web
npm run build
# Check for warnings/errors
```

#### Task 3.4: Deploy to 211 Environment
```bash
# Follow existing deployment procedure
bash deploy-211.sh
```

#### Task 3.5: Maestro Verification Script
```bash
# Create: tests/maestro/quota-verification.yaml
# Scenario 1: Admin login → Navigate to Tenants → Click tenant → View org quotas
# Scenario 2: Admin login → Navigate to Org users → Verify user balances display
# Scenario 3: Super admin → Check Users list → Verify quota column
```

---

## Code Snippets for Reference

### Adding i18n Keys (if needed in future)
```typescript
// web/src/locales/en-US/windowQuota.ts
export const windowQuota = {
  balance: 'Balance',
  limit: 'Limit',
  utilization: 'Utilization (%)',
  orgUsersSubtitle: 'Display all users in this organization with their quota balance',
  tierTenant: 'Tenant Quota',
  tierOrg: 'Organization Quota',
  tierUser: 'User Quota',
  bottleneckTier: 'Bottleneck Tier (limits this user)',
}
```

### Data Fetching Pattern
```typescript
async function loadThreeTierQuota(tenantId: string) {
  quotaLoading.value = true
  try {
    threeUtierSummary.value = await getThreeTierQuotaSummary(tenantId)
  } catch (err) {
    error.value = surfaceError(err)
  } finally {
    quotaLoading.value = false
  }
}
```

### Component Navigation Pattern
```typescript
function openOrgUsers(orgId: number, orgName: string) {
  router.push({
    path: `/orgs/${orgId}/users`,
    query: { orgName }
  })
}
```

---

## Blockers & Notes

1. **Backend API Verification Required**: The three API endpoints must exist:
   - `/api/admin/billing/orgs/{tenantID}/quotas`
   - `/api/admin/billing/orgs/{orgId}/users/quotas`
   - `/api/admin/billing/quotas/{tenantID}?tier=all`

2. **i18n Keys**: 8 languages supported - all keys must be added to all language files

3. **Performance**: Consider pagination for organizations/users lists if tenant has 100+ orgs/users

4. **Error Handling**: All API calls should handle:
   - 404 (endpoint not found)
   - 403 (permission denied)
   - 500 (server error)
   - Network timeout

---

## Testing Checklist Before Deployment

- [ ] `npx tsc --noEmit` passes (no type errors)
- [ ] `npx eslint` passes (no lint errors)
- [ ] `npm run build` succeeds (no build errors)
- [ ] OrganizationUsersView component renders correctly
- [ ] New route `/orgs/:orgId/users` is accessible
- [ ] i18n keys display correctly in 8 languages
- [ ] API calls include proper error handling
- [ ] No console warnings/errors in browser
- [ ] Maestro test scenarios pass

---

## Success Criteria

✅ **Phase 1 Complete When**:
- TenantDetailView shows three-tier quota matrix
- OrganizationUsersView displays user quotas
- UsersView includes quota balance column
- All new i18n keys are present and correct

✅ **Phase 2 Complete When**:
- Quota utility helpers reduce code duplication
- UsageTrendExplorer shows aggregated metrics across tiers
- Dashboard widgets display quota status

✅ **Phase 3 Complete When**:
- All TypeScript/lint checks pass
- Build succeeds without warnings
- Deployed to 211 environment
- Maestro tests verify functionality for admin and chenb roles
