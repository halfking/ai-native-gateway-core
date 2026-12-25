package admin

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestUsageMatrixRowsAndResourceIdentity(t *testing.T) {
	rows := [][]any{
		{"a", int64(7), "alice", "model α", int64(3), int64(2), int64(0), int64(30), int64(4)},
		{"a", int64(7), "alice", "requests", int64(1), int64(1), int64(0), int64(80), int64(6)},
		{"b", int64(9), "alice", "model α", int64(2), int64(1), int64(1), int64(90), int64(8)},
	}
	table, err := usageMatrix(rows, "models", "tokens")
	if err != nil {
		t.Fatal(err)
	}
	if len(table.Rows) != 2 || table.Rows[0][3] != int64(4) || table.Rows[0][4] != int64(3) || table.Rows[0][5] != int64(1) {
		t.Fatalf("totals: %+v", table)
	}
	if table.Columns[len(table.Columns)-1] != "resource:requests" || table.Rows[0][len(table.Columns)-1] != int64(80) {
		t.Fatalf("resources: %+v", table)
	}
	other, err := usageMatrix(rows, "mcp", "requests")
	if err != nil || other.Rows[1][len(other.Columns)-1] != int64(0) {
		t.Fatalf("zero fill: %v %+v", err, other)
	}
	if other.Rows[1][5] != int64(0) || other.Rows[1][6] != int64(1) {
		t.Fatalf("deny counted as error: %+v", other)
	}
}
func TestReportQueryValidation(t *testing.T) {
	for _, q := range []string{"table=stuff", "table=mcp&metric=tokens", "table=ledger&start=2023-01-01&end=2026-01-03", "table=models&format=csv", "table=models&start=foo&end=bad", "table=sessions&start=2026-05-20&end=2026-05-01"} {
		req := httptest.NewRequest("GET", "/?scope=tenant&tenant_id=a&"+q, nil)
		req = SetAuthContext(req, &AuthContext{Role: "super_admin"})
		w := httptest.NewRecorder()
		(&Handler{}).handleScopeReport(w, req)
		if w.Code != 400 {
			t.Errorf("%s: %d %s", q, w.Code, strings.TrimSpace(w.Body.String()))
		}
	}
}
