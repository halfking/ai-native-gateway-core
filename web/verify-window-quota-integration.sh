#!/bin/bash
# Verification script for window quota frontend integration

echo "=== Window Quota Frontend Integration Verification ==="
echo

# Check 1: Router entry
echo "✓ Check 1: Router entry"
if grep -q "path: '/admin/billing/window-quota'" src/router.ts && \
   grep -q "WindowQuotaUsageView" src/router.ts; then
  echo "  ✅ Router entry exists with correct path and component"
else
  echo "  ❌ Router entry missing or incorrect"
  exit 1
fi
echo

# Check 2: Menu entry in appNav.ts
echo "✓ Check 2: Menu entry in appNav.ts"
if grep -q "path: '/admin/billing/window-quota'" src/config/appNav.ts && \
   grep -q "labelKey: 'nav.item.windowQuota'" src/config/appNav.ts; then
 echo "  ✅ Menu entry exists with correct path and labelKey"
else
  echo "  ❌ Menu entry missing or incorrect"
 exit 1
fi
echo

# Check 3: i18n keys in all 8 locales
echo "✓ Check 3: i18n keys in all locales"
locales=("ar-SA" "de-DE" "en-US" "es-ES""fr-FR" "ja-JP" "zh-CN" "zh-TW")
all_present=true
for locale in "${locales[@]}"; do
  if grep -q "windowQuota:" "src/locales/$locale/nav.ts"; then
  echo "  ✅ $locale: windowQuota key present"
  else
    echo "  ❌ $locale: windowQuota key missing"
   all_present=false
  fi
done
if [ "$all_present" = false ]; then
  exit 1
fi
echo

# Check 4: navCounts.lock.json updated
echo "✓Check 4: navCounts.lock.json updated"
if grep -q '"items": 71' src/config/navCounts.lock.json&& \
   grep -q '"paths": 70'src/config/navCounts.lock.json; then
  echo "  ✅ navCounts.lock.jsonhas correctcounts (items: 71, paths: 70)"
else
  echo "  ❌ navCounts.lock.jsoncounts incorrect"
  exit 1
fi
echo

# Check 5: View component exists
echo "✓ Check 5: View component exists"
if [ -f "src/views/billing/WindowQuotaUsage.vue" ]; then
 echo " ✅ WindowQuotaUsage.vue exists"
else
 echo "  ❌ WindowQuotaUsage.vue missing"
  exit 1
fi
echo

# Check 6: API module exists
echo "✓ Check 6: API module exists"
if [ -f "src/api/windowQuota.ts" ]; then
  echo " ✅ windowQuota.ts API module exists"
else
  echo "  ❌ windowQuota.ts API module missing"
  exit 1
fi
echo

echo "=== All checks passed! ==="
echo
echo "Next steps:"
echo "1. Start dev server:pnpm dev"
echo "2. Navigate to http://localhost:5173/admin/billing/window-quota"
echo "3. Verify the menu item appears in the sidebar under '运营中心'"
echo "4. Verify clicking the menu item navigates to the window quota page"
