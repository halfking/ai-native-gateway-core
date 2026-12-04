package maas

import (
	"os"
	"strings"
	"testing"
)

// A request can have separate tenant, organization, and user postings.
// Billing entry points must share the tenant-only replay lookup so a replay
// returns the original charge without summing across wallet levels.
func TestIdempotencyQueryPoolScopeIsAligned(t *testing.T) {
	const lookupCall = "lookupChargedRequest(ctx, tx, tenantID, requestID)"
	for _, file := range []string{"deduct_credits.go", "deduct_three_tier.go", "service.go"} {
		source, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		if !strings.Contains(string(source), lookupCall) {
			t.Errorf("%s does not use the shared request replay lookup", file)
		}
	}

	source, err := os.ReadFile("deduct_credits.go")
	if err != nil {
		t.Fatal(err)
	}
	_, lookup, found := strings.Cut(string(source), "func lookupChargedRequest(")
	if !found {
		t.Fatal("missing shared request replay lookup")
	}
	query, _, found := strings.Cut(lookup, "ORDER BY id, created_at DESC")
	if !found {
		t.Fatal("missing replay query")
	}
	if !strings.Contains(query, "AND (pool IS NULL OR pool NOT IN ('org_wallet','user_wallet'))") {
		t.Error("replay must include current and historical tenant postings and exclude organization and user postings")
	}
}
