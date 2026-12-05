# Three-Tier Quota System Implementation Status (2026-12-06)

## Completed Tasks ✅

### Backend Infrastructure
- ✅ Three-tier deduction logic implemented (`maas/deduct_three_tier.go`)
- ✅ Organization & user wallet support in database migrations
- ✅ Billing API endpoints for three-tier quotas
- ✅ getRemainingQuota() logic (three-level minimum principle)

### Frontend API Layer
- ✅ Extended `web/src/api/windowQuota.ts` with three-tier quota functions:
  - `getOrgQuotas(tenantId)` — Get organization quota list
  - `getUserQuotasByOrg(orgId)` — Get user quotas by organization
  - `getThreeTierQuotaSummary(tenantId)` — Get aggregated three-tier view
  - `getRemainingQuota()` — Calculate effective quota across all tiers
  - `isOverLimitAnyTier()` — Check violation at any level

### Frontend Components
- ✅ `web/src/views/OrganizationUsersView.vue` — New organization user quota display
  - Lists all users in organization with their quotas/balance
  - Shows utilization percentage and balance remaining
  - Responsive table with proper styling
  - Uses lazy loading and error handling

### Router & Navigation
- ✅ Added route: `/orgs/:orgId/users` → OrganizationUsersView
- ✅ Proper meta tags for super_admin access control

### i18n Support
- ✅ Updated locale files (8 languages) with new keys:
  - `common.unlimited` — "Unlimited" label
  - `common.users` — "Users" label
  - `dialog.confirmTitle` — Confirmation dialog title
  - `windowQuota.*` — Window quota labels (all 8 languages)

## Pending Tasks ⏳

### High Priority
1. **TenantDetailView Enhancement** — Add "Organizations & Users Quota" tab
   - Fetch three-tier quota summary for tenant
   - Display matrix: Tenant → Organizations → Users
   - Show balance/utilization bars for each level
   - Navigation to OrganizationUsersView for drill-down

2. **UsersView Enhancement** — Add quota/balance column
   - Fetch wallet info for all users (batch API or per-user)
   - Add column showing balance and utilization
   - Optionally add filter for "over-limit" users
   - Consider performance impact on table load

3. **UsageTrendExplorer Enhancement** — Three-tier aggregation
   - Current: Shows by tenant/org/user separately
   - Add: Cross-level aggregation and comparison
   - Add: Consumption trend across all three tiers
   - Add: Attribution of costs to each tier

### Medium Priority
4. **Helper Functions** — Create utility module
   - `formatQuotaDisplay()` — Format numbers for quota
   - `getQuotaAlertLevel()` — Determine alert state (normal/warn/critical)
   - `calculateTierPriority()` — Get blocking tier
   - `getQuotaStatusColor()` — Color coding for UI

5. **Quota Management Forms** — Create/Edit dialogs
   - Organization quota configuration form
   - User quota configuration form
   - Validation and error handling

### Low Priority
6. **Dashboard Widgets** — Quota overview cards
   - Tenant quota utilization card
   - Organization distribution chart
   - User distribution by quota status

## Implementation Notes

### API Contract Gaps
- Backend `/api/admin/billing/orgs/{tenantID}/quotas` — Not confirmed implemented
- Backend `/api/admin/billing/orgs/{orgId}/users/quotas` — Not confirmed implemented
- Need to verify endpoints exist before frontend integration

### Design Decisions
- Three-tier priority: Tenant limit > Org limit > User limit (all three apply)
- Remaining quota = minimum of three levels (bottleneck principle)
- UI shows per-tier balance and aggregate remaining
- Locale reuse strategy: Extend existing `windowQuota` i18n keys

### Testing Strategy
- Unit tests for `getRemainingQuota()` with various scenarios
- Component tests for OrganizationUsersView
- Integration test with mock backend API
- E2E test with Maestro (admin login → verify quota display)

## Deployment Checklist
- [ ] Verify backend API endpoints exist
- [ ] Lint/TypeScript check all new components
- [ ] Run test suite
- [ ] Build frontend bundle
- [ ] Deploy to 211 environment
- [ ] Maestro verification with admin role
- [ ] Maestro verification with chenb role (if applicable)
- [ ] Monitor error logs for missing endpoints

## References
- Backend: `maas/deduct_three_tier.go` — Three-tier deduction logic
- Backend: `admin/billing_handlers.go` — Billing API endpoints
- Frontend: `web/src/api/windowQuota.ts` — API client functions
- Frontend: `web/src/views/OrganizationUsersView.vue` — New component
- i18n: `web/src/locales/*/windowQuota.ts` — Localized labels (8 languages)
