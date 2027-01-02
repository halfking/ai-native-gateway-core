package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStoreAdapterProbeHistoryRingAndCopy(t *testing.T) {
	store := NewMemoryStore()
	ctx := context.Background()
	base := time.Now().UTC().Add(-time.Hour)
	for i := 0; i < maxAdapterProbeHistory+5; i++ {
		if err := store.PutAdapterProbeState(ctx, "default", "demo", AdapterProbeState{
			OK: true, LatencyMs: int64(i), CheckedAt: base.Add(time.Duration(i) * time.Second),
		}); err != nil {
			t.Fatalf("put probe state %d: %v", i, err)
		}
	}
	history, err := store.GetAdapterProbeHistory(ctx, "default", "demo")
	if err != nil {
		t.Fatalf("get history: %v", err)
	}
	if len(history) != maxAdapterProbeHistory {
		t.Fatalf("history len=%d want %d (bounded window)", len(history), maxAdapterProbeHistory)
	}
	// 旧→新，淘汰最旧 5 条。
	if history[0].LatencyMs != 5 || history[len(history)-1].LatencyMs != int64(maxAdapterProbeHistory+4) {
		t.Fatalf("history window wrong: first=%d last=%d", history[0].LatencyMs, history[len(history)-1].LatencyMs)
	}
	// 返回副本：调用方改写不得污染 store。
	history[0].LatencyMs = -1
	again, _ := store.GetAdapterProbeHistory(ctx, "default", "demo")
	if again[0].LatencyMs != 5 {
		t.Fatalf("history slice aliased store: %d", again[0].LatencyMs)
	}
	// 不同租户隔离；空键返回空。
	if other, _ := store.GetAdapterProbeHistory(ctx, "other", "demo"); len(other) != 0 {
		t.Fatalf("cross-tenant history leaked: %v", other)
	}
	if empty, _ := store.GetAdapterProbeHistory(ctx, "", "demo"); len(empty) != 0 {
		t.Fatalf("empty tenant history=%v want nil", empty)
	}
}

func TestFileStoreProbeHistoryPersistsAndDeleteClears(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp-store.json")
	store, err := NewFileStore(path)
	if err != nil {
		t.Fatalf("new file store: %v", err)
	}
	ctx := context.Background()
	putProbeTestAdapter(t, store, "default", "probe-demo")
	base := time.Now().UTC().Add(-time.Minute)
	for i, st := range []AdapterProbeState{
		{OK: false, StatusCode: 401, ErrorKind: "auth", CheckedAt: base},
		{OK: true, StatusCode: 200, LatencyMs: 9, CheckedAt: base.Add(time.Second)},
	} {
		if err := store.PutAdapterProbeState(ctx, "default", "probe-demo", st); err != nil {
			t.Fatalf("put %d: %v", i, err)
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read store file: %v", err)
	}
	if !strings.Contains(string(raw), `"probe_history"`) {
		t.Fatalf("store file must persist probe_history: %s", raw)
	}

	reloaded, err := NewFileStore(path)
	if err != nil {
		t.Fatalf("reload file store: %v", err)
	}
	history, err := reloaded.GetAdapterProbeHistory(ctx, "default", "probe-demo")
	if err != nil {
		t.Fatalf("get history: %v", err)
	}
	if len(history) != 2 || history[0].ErrorKind != "auth" || !history[1].OK {
		t.Fatalf("reloaded history=%+v", history)
	}

	if err := reloaded.DeleteAdapter(ctx, "default", "probe-demo"); err != nil {
		t.Fatalf("delete adapter: %v", err)
	}
	if h, _ := reloaded.GetAdapterProbeHistory(ctx, "default", "probe-demo"); len(h) != 0 {
		t.Fatalf("history after delete=%+v want empty", h)
	}
	again, err := NewFileStore(path)
	if err != nil {
		t.Fatalf("reload after delete: %v", err)
	}
	if h, _ := again.GetAdapterProbeHistory(ctx, "default", "probe-demo"); len(h) != 0 {
		t.Fatalf("persisted history after delete=%+v want empty", h)
	}
}

func TestControlPlaneAdapterProbeHistoryEndpoint(t *testing.T) {
	g, srv := newTestGateway(t, nil)
	putProbeTestAdapter(t, g.store, "default", "probe-demo")
	cp := NewControlPlane(g)
	cp.recordProbeState("default", "probe-demo", adapterHealthCheckResult{
		OK: false, StatusCode: 401, ErrorKind: "auth", Error: "upstream status 401",
	})
	time.Sleep(2 * time.Millisecond)
	cp.recordProbeState("default", "probe-demo", adapterHealthCheckResult{
		OK: true, StatusCode: 200, LatencyMs: 7,
	})

	status, body, raw := adminReq(t, srv.URL, http.MethodGet, "/mcp/control/adapters/probe-demo/probe-history", "")
	if status != http.StatusOK {
		t.Fatalf("probe-history status=%d body=%s", status, raw)
	}
	if body["name"] != "probe-demo" || body["total"] != float64(2) {
		t.Fatalf("probe-history meta wrong: %s", raw)
	}
	history, _ := body["history"].([]any)
	if len(history) != 2 {
		t.Fatalf("history len=%d want 2: %s", len(history), raw)
	}
	// 最新在前。
	latest, _ := history[0].(map[string]any)
	older, _ := history[1].(map[string]any)
	if latest["ok"] != true || latest["status_code"] != float64(200) || latest["latency_ms"] != float64(7) {
		t.Fatalf("latest entry wrong: %v", latest)
	}
	if older["ok"] != false || older["status_code"] != float64(401) || older["error_kind"] != "auth" {
		t.Fatalf("older entry wrong: %v", older)
	}
	if checked, _ := latest["checked_at"].(string); checked == "" {
		t.Fatalf("checked_at missing: %v", latest)
	}

	// 未知适配器 404。
	status, _, _ = adminReq(t, srv.URL, http.MethodGet, "/mcp/control/adapters/nope/probe-history", "")
	if status != http.StatusNotFound {
		t.Fatalf("unknown adapter status=%d, want 404", status)
	}

	// 仅持 mcp.register 的业务 key 无权读拓扑历史（403）；持 mcp.topology 可读（200）。
	registerOnly := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRegister}})
	status, _, _ = keyReq(t, srv.URL, http.MethodGet, "/mcp/control/adapters/probe-demo/probe-history", registerOnly, "")
	if status != http.StatusForbidden {
		t.Fatalf("register-only status=%d, want 403", status)
	}
	topology := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeTopology}})
	status, _, raw = keyReq(t, srv.URL, http.MethodGet, "/mcp/control/adapters/probe-demo/probe-history", topology, "")
	if status != http.StatusOK {
		t.Fatalf("topology key status=%d body=%s, want 200", status, raw)
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		t.Fatalf("decode topology body: %v", err)
	}

	// 绑定禁用该适配器的 key：与 /health 同口径不可见（404）。
	disabled := issueKey(t, g, KeySpec{
		TenantID: "default",
		Scopes:   []string{ScopeTopology},
		Bindings: map[string]bool{"probe-demo": false},
	})
	status, _, _ = keyReq(t, srv.URL, http.MethodGet, "/mcp/control/adapters/probe-demo/probe-history", disabled, "")
	if status != http.StatusNotFound {
		t.Fatalf("binding-disabled status=%d, want 404", status)
	}
}

// 历史必须按 CheckedAt 排序（旧→新存储，端点最新在前）：并发探测下
// CheckedAt 在锁外生成，入锁/追加顺序可能与时间顺序相反 ⇒ 不得按追加序
// 展示"最新"。
func TestAdapterProbeHistoryOrderedByCheckedAt(t *testing.T) {
	g, srv := newTestGateway(t, nil)
	putProbeTestAdapter(t, g.store, "default", "probe-demo")
	ctx := context.Background()
	now := time.Now().UTC()
	newer := AdapterProbeState{OK: true, StatusCode: 200, LatencyMs: 11, CheckedAt: now}
	older := AdapterProbeState{OK: false, StatusCode: 503, ErrorKind: "server", CheckedAt: now.Add(-time.Minute)}
	// 故意先写新、再写旧（追加顺序与时间顺序相反）。
	if err := g.store.PutAdapterProbeState(ctx, "default", "probe-demo", newer); err != nil {
		t.Fatalf("put newer: %v", err)
	}
	if err := g.store.PutAdapterProbeState(ctx, "default", "probe-demo", older); err != nil {
		t.Fatalf("put older: %v", err)
	}
	history, err := g.store.GetAdapterProbeHistory(ctx, "default", "probe-demo")
	if err != nil {
		t.Fatalf("get history: %v", err)
	}
	if len(history) != 2 || !history[0].CheckedAt.Equal(older.CheckedAt) || !history[1].CheckedAt.Equal(newer.CheckedAt) {
		t.Fatalf("store history not ascending by CheckedAt: %+v", history)
	}

	status, body, raw := adminReq(t, srv.URL, http.MethodGet, "/mcp/control/adapters/probe-demo/probe-history", "")
	if status != http.StatusOK {
		t.Fatalf("probe-history status=%d body=%s", status, raw)
	}
	items, _ := body["history"].([]any)
	if len(items) != 2 {
		t.Fatalf("history len=%d want 2: %s", len(items), raw)
	}
	first, _ := items[0].(map[string]any)
	if first["ok"] != true || first["status_code"] != float64(200) || first["latency_ms"] != float64(11) {
		t.Fatalf("newest-first violated: first=%v raw=%s", first, raw)
	}
}
