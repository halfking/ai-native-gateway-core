package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func newGatewayWithStore(t *testing.T, store Store) *Gateway {
	t.Helper()
	audit, err := NewAuditLog(200, "")
	if err != nil {
		t.Fatalf("audit: %v", err)
	}
	g, err := NewGateway(Config{
		Store:           store,
		Audit:           audit,
		Logger:          slog.New(slog.NewTextHandler(io.Discard, nil)),
		AdminToken:      "admin-token",
		DefaultTenantID: "default",
		ToolTimeout:     5 * time.Second,
		Now:             time.Now,
	})
	if err != nil {
		t.Fatalf("gateway: %v", err)
	}
	return g
}

func putProbeTestAdapter(t *testing.T, store Store, tenant, name string) {
	t.Helper()
	if err := store.PutAdapter(context.Background(), Adapter{
		Name:      name,
		Endpoint:  "http://127.0.0.1:1/mcp",
		Enabled:   true,
		TenantID:  tenant,
		CreatedAt: time.Now(),
	}); err != nil {
		t.Fatalf("put adapter: %v", err)
	}
}

// 持久化：文件存储模式下探测快照跨重启保留（重新加载 store 后 /health 仍读得回）。
func TestAdapterProbeStateFileStorePersistsAcrossRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp-store.json")
	store1, err := NewFileStore(path)
	if err != nil {
		t.Fatalf("new file store: %v", err)
	}
	putProbeTestAdapter(t, store1, "default", "probe-demo")
	checkedAt := time.Now().UTC().Add(-time.Minute)
	if err := store1.PutAdapterProbeState(context.Background(), "default", "probe-demo", AdapterProbeState{
		OK: false, StatusCode: 401, LatencyMs: 37, ErrorKind: "auth", Error: "upstream status 401", CheckedAt: checkedAt,
	}); err != nil {
		t.Fatalf("put probe state: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read store file: %v", err)
	}
	if !strings.Contains(string(raw), `"probe_states"`) {
		t.Fatalf("store file must persist probe_states: %s", raw)
	}
	if !json.Valid(raw) {
		t.Fatalf("store file must remain valid JSON")
	}

	// 模拟进程重启：重新从磁盘加载 store，新的 ControlPlane 无内存快照。
	store2, err := NewFileStore(path)
	if err != nil {
		t.Fatalf("reload file store: %v", err)
	}
	cp := NewControlPlane(newGatewayWithStore(t, store2))
	body := healthBody(t, cp)
	adapter := findHealthAdapter(t, body, "probe-demo")
	if adapter["healthy"] != false || adapter["health_source"] != "probe" {
		t.Fatalf("reloaded probe health=%v source=%v", adapter["healthy"], adapter["health_source"])
	}
	last, _ := adapter["last_probe"].(map[string]any)
	if last["error_kind"] != "auth" || last["status_code"] != float64(401) || last["latency_ms"] != float64(37) {
		t.Fatalf("reloaded last_probe=%v", last)
	}
	if last["stale"] != false {
		t.Fatalf("fresh persisted snapshot must not be stale: %v", last)
	}
}

// 过期结论不得从持久化层"复活"：Store 中已超出 TTL 的快照在 /health 上
// 必须直接退场（无 last_probe，口径退回 passive），而不是显示成 stale。
func TestAdapterProbeStateExpiredPersistedNotResurrected(t *testing.T) {
	store := NewMemoryStore()
	putProbeTestAdapter(t, store, "default", "probe-demo")
	if err := store.PutAdapterProbeState(context.Background(), "default", "probe-demo", AdapterProbeState{
		OK: false, StatusCode: 500, ErrorKind: "server", Error: "upstream status 500",
		CheckedAt: time.Now().UTC().Add(-2 * probeStateTTL),
	}); err != nil {
		t.Fatalf("put probe state: %v", err)
	}
	cp := NewControlPlane(newGatewayWithStore(t, store))
	body := healthBody(t, cp)
	adapter := findHealthAdapter(t, body, "probe-demo")
	if adapter["health_source"] != "passive" || adapter["healthy"] != true {
		t.Fatalf("expired persisted probe health=%v source=%v", adapter["healthy"], adapter["health_source"])
	}
	if _, has := adapter["last_probe"]; has {
		t.Fatalf("expired persisted probe must not resurrect as last_probe: %v", adapter["last_probe"])
	}
}

func TestAdapterProbeStateTenantScoping(t *testing.T) {
	store := NewMemoryStore()
	ctx := context.Background()
	stA := AdapterProbeState{OK: true, CheckedAt: time.Now().UTC()}
	stB := AdapterProbeState{OK: false, StatusCode: 503, ErrorKind: "server", CheckedAt: time.Now().UTC()}
	if err := store.PutAdapterProbeState(ctx, "default", "demo", stA); err != nil {
		t.Fatalf("put A: %v", err)
	}
	if err := store.PutAdapterProbeState(ctx, "other", "demo", stB); err != nil {
		t.Fatalf("put B: %v", err)
	}
	if err := store.PutAdapterProbeState(ctx, "", "demo", stA); !errors.Is(err, ErrConflict) {
		t.Fatalf("empty tenant err=%v want ErrConflict", err)
	}
	if err := store.PutAdapterProbeState(ctx, "default", "", stA); !errors.Is(err, ErrConflict) {
		t.Fatalf("empty name err=%v want ErrConflict", err)
	}

	got, err := store.GetAdapterProbeStates(ctx, "default")
	if err != nil {
		t.Fatalf("get default: %v", err)
	}
	if len(got) != 1 || !got["demo"].OK {
		t.Fatalf("default probe states=%v", got)
	}
	got, err = store.GetAdapterProbeStates(ctx, "other")
	if err != nil {
		t.Fatalf("get other: %v", err)
	}
	if len(got) != 1 || got["demo"].OK || got["demo"].StatusCode != 503 {
		t.Fatalf("other probe states=%v", got)
	}
	got, err = store.GetAdapterProbeStates(ctx, "")
	if err != nil {
		t.Fatalf("get all: %v", err)
	}
	// tenantID 为空表示不按租户过滤；跨租户同名适配器在按名索引下只保留一个，
	// 调用方（/health）始终按具体租户查询，不依赖该未限定视图。
	if _, ok := got["demo"]; !ok {
		t.Fatalf("unscoped probe states=%v", got)
	}
}

func TestRecordProbeStatePersistsToStore(t *testing.T) {
	g, _ := newTestGateway(t, nil)
	putProbeTestAdapter(t, g.store, "default", "probe-demo")
	cp := NewControlPlane(g)
	cp.recordProbeState("default", "probe-demo", adapterHealthCheckResult{
		OK: true, StatusCode: 200, LatencyMs: 12,
	})
	persisted, err := g.store.GetAdapterProbeStates(context.Background(), "default")
	if err != nil {
		t.Fatalf("get persisted: %v", err)
	}
	st, ok := persisted["probe-demo"]
	if !ok || !st.OK || st.StatusCode != 200 || st.LatencyMs != 12 || st.CheckedAt.IsZero() {
		t.Fatalf("persisted probe state=%+v ok=%v", st, ok)
	}
	body := healthBody(t, cp)
	adapter := findHealthAdapter(t, body, "probe-demo")
	if adapter["health_source"] != "probe" || adapter["healthy"] != true {
		t.Fatalf("health=%v source=%v", adapter["healthy"], adapter["health_source"])
	}
}

func TestDeleteAdapterClearsProbeState(t *testing.T) {
	ctx := context.Background()
	stores := map[string]Store{"memory": NewMemoryStore()}
	path := filepath.Join(t.TempDir(), "mcp-store.json")
	fs, err := NewFileStore(path)
	if err != nil {
		t.Fatalf("new file store: %v", err)
	}
	stores["file"] = fs

	for label, store := range stores {
		putProbeTestAdapter(t, store, "default", "demo")
		if err := store.PutAdapterProbeState(ctx, "default", "demo", AdapterProbeState{OK: true, CheckedAt: time.Now().UTC()}); err != nil {
			t.Fatalf("%s: put probe state: %v", label, err)
		}
		if err := store.DeleteAdapter(ctx, "default", "demo"); err != nil {
			t.Fatalf("%s: delete adapter: %v", label, err)
		}
		got, err := store.GetAdapterProbeStates(ctx, "default")
		if err != nil {
			t.Fatalf("%s: get probe states: %v", label, err)
		}
		if len(got) != 0 {
			t.Fatalf("%s: probe states after delete=%v", label, got)
		}
	}
	reloaded, err := NewFileStore(path)
	if err != nil {
		t.Fatalf("reload file store: %v", err)
	}
	got, err := reloaded.GetAdapterProbeStates(ctx, "default")
	if err != nil {
		t.Fatalf("reloaded get probe states: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("reloaded probe states after delete=%v", got)
	}
}

// 并发探测记录不得死锁，且持久化后全部可读回（落盘在 probeMu 锁外）。
func TestRecordProbeStateConcurrentPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp-store.json")
	store, err := NewFileStore(path)
	if err != nil {
		t.Fatalf("new file store: %v", err)
	}
	cp := NewControlPlane(newGatewayWithStore(t, store))
	const n = 8
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			cp.recordProbeState("default", "adapter-"+string(rune('a'+idx)), adapterHealthCheckResult{OK: true, StatusCode: 200})
		}(i)
	}
	wg.Wait()
	persisted, err := store.GetAdapterProbeStates(context.Background(), "default")
	if err != nil {
		t.Fatalf("get persisted: %v", err)
	}
	if len(persisted) != n {
		t.Fatalf("persisted count=%d want %d: %v", len(persisted), n, persisted)
	}
}

// 同一 Gateway 上多个 ControlPlane（数据面 Mount 与管理代理各自构造）共享
// 同一 store：A 的旧内存快照不得覆盖 B 已写库的更新结论。
func TestAdapterProbeStateNewerPersistedBeatsOlderMemory(t *testing.T) {
	g, _ := newTestGateway(t, nil)
	putProbeTestAdapter(t, g.store, "default", "probe-demo")
	cpA := NewControlPlane(g)
	cpB := NewControlPlane(g)
	cpA.recordProbeState("default", "probe-demo", adapterHealthCheckResult{
		OK: false, StatusCode: 401, ErrorKind: "auth", Error: "upstream status 401",
	})
	time.Sleep(5 * time.Millisecond)
	cpB.recordProbeState("default", "probe-demo", adapterHealthCheckResult{
		OK: true, StatusCode: 200, LatencyMs: 9,
	})
	body := healthBody(t, cpA)
	adapter := findHealthAdapter(t, body, "probe-demo")
	if adapter["healthy"] != true || adapter["health_source"] != "probe" {
		t.Fatalf("cpA health=%v source=%v (must see newer cpB probe)", adapter["healthy"], adapter["health_source"])
	}
	last, _ := adapter["last_probe"].(map[string]any)
	if last["ok"] != true {
		t.Fatalf("cpA last_probe=%v (must see newer cpB probe)", last)
	}
}

// 旧 store 文件不含 probe_states 字段：加载后应正常补空表并可写入探测快照。
func TestFileStoreLegacyJSONWithoutProbeStates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy-store.json")
	legacy := `{"adapters":{},"tools":{},"keys":{},"agents":{},"skills":{},"approvals":{},"bootstrap":{}}`
	if err := os.WriteFile(path, []byte(legacy), 0o600); err != nil {
		t.Fatalf("write legacy store: %v", err)
	}
	store, err := NewFileStore(path)
	if err != nil {
		t.Fatalf("load legacy store: %v", err)
	}
	ctx := context.Background()
	got, err := store.GetAdapterProbeStates(ctx, "default")
	if err != nil {
		t.Fatalf("get empty probe states: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("legacy store probe states=%v want empty", got)
	}
	putProbeTestAdapter(t, store, "default", "probe-demo")
	if err := store.PutAdapterProbeState(ctx, "default", "probe-demo", AdapterProbeState{
		OK: true, StatusCode: 200, CheckedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("put probe state on legacy store: %v", err)
	}
	reloaded, err := NewFileStore(path)
	if err != nil {
		t.Fatalf("reload legacy store: %v", err)
	}
	got, err = reloaded.GetAdapterProbeStates(ctx, "default")
	if err != nil {
		t.Fatalf("get probe states after reload: %v", err)
	}
	if len(got) != 1 || !got["probe-demo"].OK {
		t.Fatalf("reloaded probe states=%v", got)
	}
}
