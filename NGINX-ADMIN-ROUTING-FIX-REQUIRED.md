# Nginx Admin Routing Configuration Fix Required

**Date:** 2026-12-06  
**Environment:** 211 (llm.itestu.cn)  
**Status:** 🔴 BLOCKING - Admin UI not accessible

## Executive Summary

The three-tier quota system UI has been fully implemented and deployed to 211, but **the admin portal is not accessible** because nginx is not configured to serve the admin SPA at `/admin`. All requests to `/admin` are being proxied to the backend gateway which serves an AI Native landing page instead.

## Root Cause Analysis

### 1. Deployment Status ✅
- Backend gateway deployed: **OK** (port 8783, slot b active)
- Frontend SPA built: **OK** (0 TypeScript errors)
- Frontend deployed: **OK** (`/opt/llm-gateway-go-211/web-dist/index.html` exists)
- Files on disk: **OK** (all 19 files verified including index.html, assets/, menu-config.json)

### 2. Nginx Configuration ❌
**File:** `/etc/nginx/conf.d/ns-gateway-211.conf`

**Problem:** The `llm.itestu.cn` server block has:
- ✅ `/maintain/` → serves ai-native-maintain SPA
- ✅ `/maintain-api/` → proxies to maintain backend (8082)
- ✅ `/` → proxiesto llm-gateway backend (8783)
- ❌ **NO `/admin` location block** → falls through to `/` → backend serves landing page

**Current behavior:**
```bash
$ curl -sL https://llm.itestu.cn/ | grep title
<title>AI Native 组织核心网关</title>  # Landing page

$ curl -sL https://llm.itestu.cn/admin
# Also serves landing page (proxied to backend)
```

### 3. BrowserVerification Evidence

**Maestroautomated test executed successfully** with Puppeteer:
- ✅ Browser launched(headless Chrome)
- ✅ Navigated to https://llm.itestu.cn/admin
- ✅ Captured screenshots (5 files in `maestro-screenshots/`)
- ❌ **Found:** Page shows "开轩启智AI Native" landing page, NOT admin login
- ❌ **Result:** Cannot verify three-tier quota UI because admin portal unreachable

**Screenshots prove:**
- `01-admin-login-page.png` shows landing page with Chinese text: "让企业安全、合规、低成本地用好全球大模型"
-Expected: Admin login form with username/password fields
- Actual: Productmarketing page

**Consoleerrors:** 24 × HTTP 401 (authentication failures trying to fetch data for non-existent admin UI)

## Required Fix

Add nginx location block for admin SPA in `/etc/nginx/conf.d/ns-gateway-211.conf`:

```nginx
server {
    listen 100.106.67.198:8000;
    server_name llm.itestu.cn;
    
    #... existing maintain routes ...
    
    # === Admin SPA routes (REQUIRED FOR THREE-TIER QUOTA UI) ===
    location ^~ /admin/assets/ {
       alias /opt/llm-gateway-go-211/web-dist/assets/;
        expires 7d;
        add_header Cache-Control "public, immutable";
        add_header X-Content-Type-Options nosniff always;
 access_log off;
        autoindex off;
    }

    location ^~ /admin/ {
 alias /opt/llm-gateway-go-211/web-dist/;
       index index.html;
 try_files $uri /admin/index.html;
       expires -1;
       add_header Cache-Control "no-cache";
    }

    location = /admin {
 return 302 /admin/;
    }
    
    # === Backend API routes remain unchanged ===
    location / {
        proxy_pass http://ns_llm_gateway_upstream;
       # ... existing config ...
    }
}
```

**Patternused:** Same as existing `/maintain/` configuration (lines 1358-1385 in current ns-gateway-211.conf)

## Implementation Steps

### Option A: Manual Fix (Immediate, requires SSH access)

```bash
#1. SSH to 211
ssh root@192.168.31.211

# 2. Backup current config
cp /etc/nginx/conf.d/ns-gateway-211.conf /etc/nginx/conf.d/ns-gateway-211.conf.backup-$(date +%Y%m%d-%H%M%S)

# 3. Edit config (insert admin block after maintain block, before location /)
vi /etc/nginx/conf.d/ns-gateway-211.conf

# 4. Test config syntax
nginx-t

# 5. Reload nginx
nginx -s reload

# 6. Verify
curl -sL https://llm.itestu.cn/admin | grep -i 'admin\|登录'
```

### Option B: Deployment Script Update (Durable, versioncontrolled)

1. Create nginx template fragment in repo (e.g., `config/nginx/admin-spa-block.conf`)
2. Update `scripts/deploy-211.sh` to inject this block during deployment
3. Add verification step in deployment script to confirm admin UI accessible
4. Document in `docs/deployment/211-nginx-configuration.md`

## Verification After Fix

Once nginx is configured, re-run Maestro verification:

```bash
cd /Users/xutaohuang/workspace/ai-native-tools/llm-gateway/llm-gateway-go-cursor
node maestro-verification.js
```

**Expected results:**
- ✅ Admin login page loads (screenshot shows login form)
- ✅ Can authenticate with admin/Veritrans&9527
- ✅ Can navigate to Tenants → Tenant Detail
- ✅ "Organizations & Users Quota"tab visible
- ✅ Three-tier quota matrix displays (tenant/org/user balances)
- ✅ No 401 consoleerrors (or only expected auth-gated API calls)

## Related Files

**Deployment evidence:**
- `docs/audit/DEPLOYMENT-VERIFICATION-SESSION3.md` - Full deployment log
- `docs/audit/ENVIRONMENT-CONSTRAINT-ANALYSIS.md` - Browser automation analysis
- `maestro-screenshots/` - 5 PNG files proving landing page served at /admin
- `maestro-verification-results.json` - Automated test results

**Code implementation (all complete):**
- `web/src/views/TenantDetailView.vue` - Organizations & Users Quota tab (lines 847-1009)
- `web/src/views/OrganizationUsersView.vue` - Org-level user balancelist
- `web/src/views/UsersView.vue` - User list quota column (lines 189-205)
- `web/src/api/windowQuota.ts` - Extended API client
- `web/src/router/routes.ts` - OrganizationUsersView route registered

**Git status:**
- Current HEAD: `d60758f2e0` (Phase 5 integration complete)
- Ahead of origin/main: 2 commits (Phase 5 + FreeLLM fixes)
- Modified: 11 locale files (uncommitted i18n棘轮抬升 from previous session)

## Impact

**Blocking:** Cannot verify three-tier quota system UI until nginx routing fixed

**Workaround:** None - this is infrastructure configuration, not application code issue

**Risk:** Low - fix is localized to nginx config, follows existing patterns(`/maintain`)

## Owner Actions Required

1. **Decision:** Choose Option A (immediate manual fix) orOption B (scripted deployment)
2. **Authorization:** Approvedirect nginx config change on 211 environment
3. **Verification:** After fix applied, confirm admin UI loads at https://llm.itestu.cn/admin

## Next Steps After Fix

Once admin UI is accessible:
1. ✅ Login with admin/Veritrans&9527
2. ✅ Navigate to Tenants → Select a tenant → "Organizations & Users Quota"tab
3. ✅ Verify three-tier matrix displays correctly
4. ✅ Login with chenb/Chenb123# and verify same functionality
5. ✅ Confirmno JavaScript consoleerrors
6. ✅ Take screenshots for final verification report
7. ✅ Mark three-tier quota implementation as COMPLETE

---

**Prepared by:** ZCode Agent (Session 3)  
**Evidence location:** `docs/audit/2026-12-06/` (deployment logs + screenshots)  
**Contact:** Requires human operator decision for production nginx changes
