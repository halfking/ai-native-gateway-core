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

// The same request id can occur in more than one tenant. The index probes
// must be bounded by request, with tenant checks before any aggregation.
func TestProjectionBatchUsesScopedLookups(t *testing.T) {
	for _, fragment := range []string{
		"WHERE f.fact_id=p.fact_id AND f.occurred_at=p.occurred_at",
		"WHERE f.request_id=p.request_id",
		") f ON f.tenant_id=p.tenant_id",
		"key_labels AS MATERIALIZED",
		"SELECT DISTINCT api_key_id FROM latest",
		"LEFT JOIN key_labels k ON k.id=f.api_key_id AND k.tenant_id=f.tenant_id",
		"ref_type='request' AND ref_id=f.request_id AND entry_type='consume'",
		"WHERE f.credits_charged>0 AND e.tenant_id=f.tenant_id",
		"SELECT s.user_intent FROM public.session_summaries s",
		"WHERE s.tenant_id=f.tenant_id",
	} {
		if !strings.Contains(projectBatchSQL, fragment) {
			t.Errorf("missing scoped lookup %q", fragment)
		}
	}
}
