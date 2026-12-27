package mcp

import (
	"bufio"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRound20AgentReconciliation(t *testing.T) {
	t.Setenv(EnvMaskPII, "1")
	g, s := newTestGateway(t, nil)
	const a, b, missing = "first@example.com", "second@example.com", "missing@example.com"
	for _, e := range []struct{ tenant, id, tool string }{
		{"one", a, "alpha"}, {"one", b, "bravo"}, {"one", a, "alpha"}, {"two", a, "foreign"},
	} {
		g.audit.Record(AuditEvent{TenantID: e.tenant, KeyID: "shared", Kind: AuditKindCall, AgentID: e.id, Tool: e.tool})
	}
	for _, path := range []string{"audit", "audit/export", "analysis"} {
		for _, tc := range []struct {
			name, id     string
			alpha, bravo int
		}{
			{"first", a, 2, 0}, {"second", b, 0, 1}, {"absent", missing, 0, 0}, {"display", "[REDACTED_EMAIL]", 2, 1},
		} {
			t.Run(path+"/"+tc.name, func(t *testing.T) {
				status, obj, body := adminReq(t, s.URL, "GET", "/mcp/control/"+path+"?tenant=one&agent_id="+url.QueryEscape(tc.id), "")
				if status != 200 || strings.Contains(body, "@example.com") || strings.Contains(body, "foreign") {
					t.Fatalf("status=%d or unsafe response", status)
				}
				want := tc.alpha + tc.bravo
				if path == "analysis" {
					if obj["matched_events"] != float64(want) || obj["calls"] != float64(want) || strings.Contains(body, "alpha") != (tc.alpha > 0) || strings.Contains(body, "bravo") != (tc.bravo > 0) {
						t.Error("incorrect analysis counts or tools")
					}
					return
				}
				var rows []AuditEvent
				if path == "audit" {
					var result struct {
						Events []AuditEvent
						Stats  struct{ Total int }
					}
					if err := json.Unmarshal([]byte(body), &result); err != nil || result.Stats.Total != want {
						t.Error("incorrect audit stats")
					}
					rows = result.Events
				} else {
					for _, line := range strings.Split(strings.TrimSpace(body), "\n") {
						if line == "" {
							continue
						}
						var e AuditEvent
						if json.Unmarshal([]byte(line), &e) != nil {
							t.Fatal("invalid NDJSON")
						}
						rows = append(rows, e)
					}
				}
				counts := map[string]int{}
				for _, e := range rows {
					if e.AgentID != "[REDACTED_EMAIL]" {
						t.Fatal("agent display not masked")
					}
					counts[e.Tool]++
				}
				if len(rows) != want || counts["alpha"] != tc.alpha || counts["bravo"] != tc.bravo {
					t.Errorf("wrong agent rows: got %d want %d", len(rows), want)
				}
			})
		}
	}
}

func TestRound20AgentRingEviction(t *testing.T) {
	t.Setenv(EnvMaskPII, "0") // Agent identifiers remain protected independently of free-text settings.
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	l, err := NewAuditLog(1, path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	for _, id := range []string{"old@example.com", "new@example.com"} {
		l.Record(AuditEvent{AgentID: id})
	}
	raw, err := os.ReadFile(path)
	if err != nil || strings.Count(string(raw), "[REDACTED_EMAIL]") != 2 || strings.Contains(string(raw), "@example.com") {
		t.Fatal("invalid masked audit file")
	}
	if len(l.Query(AuditFilter{AgentID: "old@example.com"})) != 0 || len(l.Query(AuditFilter{AgentID: "new@example.com"})) != 1 {
		t.Fatal("evicted agent still matches")
	}
}

func TestRound20AgentWindowAndTotals(t *testing.T) {
	t.Setenv(EnvMaskPII, "1")
	l, err := NewAuditLog(0, "")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	const id = "first@example.com"
	for i, tool := range []string{"old", "z", "a", "z", "b", "late"} {
		l.Record(AuditEvent{At: time.Unix(int64(i), 0), AgentID: id, Tool: tool})
	}
	l.Record(AuditEvent{At: time.Unix(3, 0), AgentID: "second@example.com", Tool: "other"})
	f := AuditFilter{AgentID: id, Since: time.Unix(1, 0), Until: time.Unix(4, 0), Limit: 1}
	if got := l.Query(f); len(got) != 1 || got[0].Tool != "b" {
		t.Fatal("incorrect latest matching event")
	}
	ranked := SortedCounts(l.FilteredStats(f)["by_tool"].(map[string]int))
	if len(ranked) != 3 || ranked[0].Name != "z" || ranked[0].Count != 2 || ranked[1].Name != "a" || ranked[2].Name != "b" {
		t.Fatal("wrong filtered totals")
	}
	f.Before = f.Until
	if got := l.Query(f); len(got) != 1 || got[0].Tool != "z" {
		t.Fatal("incorrect cursor boundary")
	}
	var out strings.Builder
	w := bufio.NewWriter(&out)
	if n, err := l.ExportJSONL(w); err != nil || n != 7 || w.Flush() != nil || strings.Count(out.String(), "[REDACTED_EMAIL]") != 7 || strings.Contains(out.String(), "@example.com") {
		t.Fatal("unsafe full export")
	}
}
