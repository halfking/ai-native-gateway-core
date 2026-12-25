package metricsstore

import (
	"strings"
	"testing"
)

func TestProjectionPreservesTenantAndInitialOrg(t *testing.T) {
	for _, fragment := range []string{"u.tenant_id=f.tenant_id", "org_id=COALESCE(NULLIF(rm.org_id,''),EXCLUDED.org_id)"} {
		if !strings.Contains(projectBatchSQL, fragment) {
			t.Errorf("missing attribution rule %q", fragment)
		}
	}
}
