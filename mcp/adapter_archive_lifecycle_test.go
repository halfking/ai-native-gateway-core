package mcp

// adapter_archive_lifecycle_test.go — 适配器软删/生命周期门（2027-W01 R3）。
//
// 守住的契约：
//   - DELETE 保持硬删（清墓碑 + 探测状态/历史）；新增 POST /adapters/{name}/archive
//     与 /adapters/{name}/restore（需 mcp.manage）；墓碑是独立 map（不是 Adapter
//     字段）；旧 store 文件缺 archived map 时由 ensureMaps 兜底；
//   - 数据面（tools/list、tools/call、catalog、routes、health、upstreams、
//     健康检查、探测历史、registry 同步）对已归档适配器一律退场；
//   - 归档后同名创建/更新被 409 拦住（先 restore 或硬删）；删除清墓碑后同名
//     创建立刻可见；归档/恢复幂等且审计各记一次；
//   - 归档的清理集与硬删对齐：工具缓存、熔断、被动状态、主动探测快照/历史；
//   - 共享适配器（owner 为空）归档后对所有租户退场；租户自有归档后回退共享
//     （与硬删后的解析口径一致）；managed 连接不可归档（409）；
//   - 文件存储跨重启保留墓碑，归档+硬删后墓碑也落盘清除。

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func archiveAuditCount(g *Gateway, reason string) int {
	n := 0
	for _, ev := range g.Audit().Recent(200) {
		if ev.Reason == reason {
			n++
		}
	}
	return n
}

func rpcToolNames(t *testing.T, srv *httptest.Server, secret string) map[string]bool {
	t.Helper()
	status, body := rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/list",
	})
	if status != http.StatusOK {
		t.Fatalf("tools/list status=%d body=%v", status, body)
	}
	res := rpcResult(t, body)
	list, _ := res["tools"].([]any)
	out := map[string]bool{}
	for _, it := range list {
		m, _ := it.(map[string]any)
		if name, _ := m["name"].(string); name != "" {
			out[name] = true
		}
	}
	return out
}

func TestAdapterArchiveRestoreLifecycleHTTP(t *testing.T) {
	up := newFakeUpstream(t, []map[string]any{{"name": "echo", "description": "echo tool"}})
	g, srv := newTestGateway(t, nil)

	status, body, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters",
		`{"name":"svc","endpoint":"`+up.url()+`","enabled":true,"capability":"memory","sensitivity":"read"}`)
	if status != http.StatusCreated {
		t.Fatalf("create adapter status=%d raw=%s", status, raw)
	}
	if _, has := body["archived"]; has {
		t.Fatalf("fresh adapter must not carry archived flag: %s", raw)
	}
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})

	// 归档前：工具清单/调用都可用。
	if names := rpcToolNames(t, srv, secret); !names["svc__echo"] {
		t.Fatalf("tools/list before archive missing svc__echo: %v", names)
	}
	status, body = rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "tools/call",
		"params": map[string]any{"name": "svc__echo", "arguments": map[string]any{}},
	})
	if status != http.StatusOK {
		t.Fatalf("tools/call before archive status=%d body=%v", status, body)
	}
	countBefore := up.count

	// 归档。
	status, body, raw = adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters/svc/archive", "")
	if status != http.StatusOK {
		t.Fatalf("archive status=%d raw=%s", status, raw)
	}
	if body["archived"] != true || body["name"] != "svc" {
		t.Fatalf("archive body=%s", raw)
	}
	if got := archiveAuditCount(g, "adapter_archived"); got != 1 {
		t.Fatalf("adapter_archived audit count=%d want 1", got)
	}
	for _, ev := range g.Audit().Recent(200) {
		if ev.Reason == "adapter_archived" {
			if ev.Adapter != "svc" || ev.TenantID != "default" {
				t.Fatalf("adapter_archived audit fields = adapter %q tenant %q", ev.Adapter, ev.TenantID)
			}
			break
		}
	}

	// 控制面：默认列表不含归档；include_archived 才列出并带标记。
	status, body, raw = adminReq(t, srv.URL, http.MethodGet, "/mcp/control/adapters", "")
	if status != http.StatusOK {
		t.Fatalf("list status=%d raw=%s", status, raw)
	}
	if list, _ := body["adapters"].([]any); len(list) != 0 {
		t.Fatalf("default list must exclude archived: %s", raw)
	}
	status, body, raw = adminReq(t, srv.URL, http.MethodGet, "/mcp/control/adapters?include_archived=true", "")
	if status != http.StatusOK {
		t.Fatalf("list include_archived status=%d raw=%s", status, raw)
	}
	list, _ := body["adapters"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["archived"] != true {
		t.Fatalf("include_archived list=%s", raw)
	}
	// 单条详情：含归档并按名可见状态。
	status, body, raw = adminReq(t, srv.URL, http.MethodGet, "/mcp/control/adapters/svc", "")
	if status != http.StatusOK || body["archived"] != true {
		t.Fatalf("detail archived status=%d raw=%s", status, raw)
	}
	// 归档态不可 update / 不可同名重建（先 restore 或硬删）。
	status, _, _ = adminReq(t, srv.URL, http.MethodPut, "/mcp/control/adapters/svc", `{"description":"x"}`)
	if status != http.StatusConflict {
		t.Fatalf("update archived status=%d want 409", status)
	}
	status, _, _ = adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters",
		`{"name":"svc","endpoint":"http://127.0.0.1:9999","enabled":true}`)
	if status != http.StatusConflict {
		t.Fatalf("re-create archived status=%d want 409", status)
	}

	// 数据面：tools/list / tools/call 对已归档适配器不可达（真实路径）。
	if names := rpcToolNames(t, srv, secret); names["svc__echo"] {
		t.Fatalf("tools/list after archive still exposes svc__echo: %v", names)
	}
	status, _ = rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 3, "method": "tools/call",
		"params": map[string]any{"name": "svc__echo", "arguments": map[string]any{}},
	})
	if status != http.StatusNotFound {
		t.Fatalf("tools/call after archive status=%d want 404", status)
	}
	if up.count != countBefore {
		t.Fatalf("archived adapter still called upstream: count %d -> %d", countBefore, up.count)
	}

	// 发现面与健康面：catalog / routes / health / upstreams 均不再出现。
	status, _, raw = adminReq(t, srv.URL, http.MethodGet, "/mcp/control/catalog", "")
	if status != http.StatusOK || strings.Contains(raw, `"name":"svc"`) {
		t.Fatalf("catalog leaked archived adapter: status=%d raw=%s", status, raw)
	}
	status, _, raw = adminReq(t, srv.URL, http.MethodGet, "/mcp/control/routes", "")
	if status != http.StatusOK || strings.Contains(raw, `"adapter":"svc"`) {
		t.Fatalf("routes leaked archived adapter: status=%d raw=%s", status, raw)
	}
	status, body, raw = adminReq(t, srv.URL, http.MethodGet, "/mcp/control/health", "")
	if status != http.StatusOK || body["adapters_total"].(float64) != 0 {
		t.Fatalf("health leaked archived adapter: status=%d raw=%s", status, raw)
	}
	status, body, raw = adminReq(t, srv.URL, http.MethodGet, "/mcp/control/connections", "")
	if status != http.StatusOK || body["count"].(float64) != 0 {
		t.Fatalf("connections leaked archived adapter: status=%d raw=%s", status, raw)
	}
	status, body, raw = adminReq(t, srv.URL, http.MethodGet, "/mcp/control/providers", "")
	if status != http.StatusOK || body["count"].(float64) != 0 {
		t.Fatalf("providers leaked archived adapter: status=%d raw=%s", status, raw)
	}

	// 健康检查 / 探测历史：归档 = 404（批量结果标 not_found）。
	status, _, _ = adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters/svc/health-check", "")
	if status != http.StatusNotFound {
		t.Fatalf("health-check archived status=%d want 404", status)
	}
	status, body, raw = adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters/health-check/batch", `{"names":["svc"]}`)
	if status != http.StatusOK {
		t.Fatalf("batch health-check status=%d raw=%s", status, raw)
	}
	results, _ := body["results"].([]any)
	if len(results) != 1 || results[0].(map[string]any)["error_kind"] != "not_found" {
		t.Fatalf("batch health-check results=%s", raw)
	}
	status, _, _ = adminReq(t, srv.URL, http.MethodGet, "/mcp/control/adapters/svc/probe-history", "")
	if status != http.StatusNotFound {
		t.Fatalf("probe-history archived status=%d want 404", status)
	}

	// 幂等：再 archive 仍 200，但审计不再重复记。
	status, body, _ = adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters/svc/archive", "")
	if status != http.StatusOK || body["archived"] != true {
		t.Fatalf("idempotent archive status=%d body=%v", status, body)
	}
	if got := archiveAuditCount(g, "adapter_archived"); got != 1 {
		t.Fatalf("idempotent archive duplicated audit: %d", got)
	}

	// 恢复。
	status, body, raw = adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters/svc/restore", "")
	if status != http.StatusOK {
		t.Fatalf("restore status=%d raw=%s", status, raw)
	}
	if _, has := body["archived"]; has {
		t.Fatalf("restored adapter must not carry archived flag: %s", raw)
	}
	if got := archiveAuditCount(g, "adapter_restored"); got != 1 {
		t.Fatalf("adapter_restored audit count=%d want 1", got)
	}
	status, body, raw = adminReq(t, srv.URL, http.MethodGet, "/mcp/control/adapters", "")
	if list, _ := body["adapters"].([]any); status != http.StatusOK || len(list) != 1 {
		t.Fatalf("list after restore status=%d raw=%s", status, raw)
	}
	if names := rpcToolNames(t, srv, secret); !names["svc__echo"] {
		t.Fatalf("tools/list after restore missing svc__echo: %v", names)
	}
	status, body = rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 4, "method": "tools/call",
		"params": map[string]any{"name": "svc__echo", "arguments": map[string]any{}},
	})
	if status != http.StatusOK {
		t.Fatalf("tools/call after restore status=%d body=%v", status, body)
	}
	if up.count <= countBefore {
		t.Fatalf("restored adapter did not reach upstream: count=%d", up.count)
	}

	// 幂等：再 restore 仍 200，审计不重复。
	status, body, _ = adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters/svc/restore", "")
	if status != http.StatusOK {
		t.Fatalf("idempotent restore status=%d body=%v", status, body)
	}
	if got := archiveAuditCount(g, "adapter_restored"); got != 1 {
		t.Fatalf("idempotent restore duplicated audit: %d", got)
	}

	// 权限：archive/restore 需要 mcp.manage（只有 mcp.register 的 key 403）。
	regKey := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRegister}})
	mgKey := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeManage}})
	status, _, _ = keyReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters/svc/archive", regKey, "")
	if status != http.StatusForbidden {
		t.Fatalf("register-only key archive status=%d want 403", status)
	}
	status, _, _ = keyReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters/svc/archive", mgKey, "")
	if status != http.StatusOK {
		t.Fatalf("manage key archive status=%d want 200", status)
	}
	status, _, _ = keyReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters/svc/restore", mgKey, "")
	if status != http.StatusOK {
		t.Fatalf("manage key restore status=%d want 200", status)
	}

	// 归档 → 硬删（DELETE 仍 204）：墓碑一并清除，同名创建立刻可见。
	status, _, _ = adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters/svc/archive", "")
	if status != http.StatusOK {
		t.Fatalf("archive before delete status=%d", status)
	}
	status, _, _ = adminReq(t, srv.URL, http.MethodDelete, "/mcp/control/adapters/svc", "")
	if status != http.StatusNoContent {
		t.Fatalf("hard delete archived status=%d want 204", status)
	}
	status, _, _ = adminReq(t, srv.URL, http.MethodGet, "/mcp/control/adapters/svc", "")
	if status != http.StatusNotFound {
		t.Fatalf("get after hard delete status=%d want 404", status)
	}
	status, _, raw = adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters",
		`{"name":"svc","endpoint":"`+up.url()+`","enabled":true}`)
	if status != http.StatusCreated {
		t.Fatalf("re-create after hard delete status=%d raw=%s", status, raw)
	}
	status, body, raw = adminReq(t, srv.URL, http.MethodGet, "/mcp/control/adapters", "")
	if list, _ := body["adapters"].([]any); status != http.StatusOK || len(list) != 1 {
		t.Fatalf("re-created adapter must be visible: status=%d raw=%s", status, raw)
	}

	// 不存在：archive / restore 均 404。
	status, _, _ = adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters/ghost/archive", "")
	if status != http.StatusNotFound {
		t.Fatalf("archive unknown status=%d want 404", status)
	}
	status, _, _ = adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters/ghost/restore", "")
	if status != http.StatusNotFound {
		t.Fatalf("restore unknown status=%d want 404", status)
	}
}

func archiveTestStores(t *testing.T) map[string]Store {
	t.Helper()
	stores := map[string]Store{"memory": NewMemoryStore()}
	fs, err := NewFileStore(filepath.Join(t.TempDir(), "store.json"))
	if err != nil {
		t.Fatalf("file store: %v", err)
	}
	stores["file"] = fs
	return stores
}

func TestAdapterArchiveStoreSemantics(t *testing.T) {
	ctx := context.Background()
	for name, store := range archiveTestStores(t) {
		t.Run(name, func(t *testing.T) {
			put := func(a Adapter) {
				t.Helper()
				if err := store.PutAdapter(ctx, a); err != nil {
					t.Fatalf("put adapter %s/%s: %v", a.TenantID, a.Name, err)
				}
			}
			// 共享 + 租户同名：归档租户自有 ⇒ 回退共享（与硬删后解析口径一致）。
			put(Adapter{Name: "shared", Endpoint: "http://shared", Enabled: true})
			put(Adapter{Name: "shared", TenantID: "t1", Endpoint: "http://t1-shared", Enabled: true})
			if changed, err := store.ArchiveAdapter(ctx, "t1", "shared"); err != nil || !changed {
				t.Fatalf("archive tenant-local shared: changed=%v err=%v", changed, err)
			}
			if a, err := store.GetAdapter(ctx, "t1", "shared"); err != nil || a == nil || a.Endpoint != "http://shared" {
				t.Fatalf("tenant-local archived must fall back to shared: a=%+v err=%v", a, err)
			}
			if changed, err := store.ArchiveAdapter(ctx, "t1", "shared"); err != nil || changed {
				t.Fatalf("repeat archive tenant-local: changed=%v err=%v", changed, err)
			}
			entry, err := store.GetAdapterEntry(ctx, "t1", "shared", true)
			if err != nil || entry == nil || !entry.Archived || entry.Adapter.Endpoint != "http://t1-shared" {
				t.Fatalf("entry(t1 shared, includeArchived) = %+v err=%v", entry, err)
			}
			// 共享归档 ⇒ 其他租户不可见；includeArchived 条目可见。
			if changed, err := store.ArchiveAdapter(ctx, "", "shared"); err != nil || !changed {
				t.Fatalf("archive shared: changed=%v err=%v", changed, err)
			}
			if a, err := store.GetAdapter(ctx, "t2", "shared"); err != nil || a != nil {
				t.Fatalf("archived shared still visible to t2: a=%+v err=%v", a, err)
			}
			if a, err := store.GetAdapter(ctx, "t1", "shared"); err != nil || a != nil {
				t.Fatalf("archived shared still visible to t1: a=%+v err=%v", a, err)
			}
			entries, err := store.ListAdapterEntries(ctx, "t1", true)
			if err != nil || len(entries) != 2 {
				t.Fatalf("ListAdapterEntries(include) len=%d err=%v want 2", len(entries), err)
			}
			for _, e := range entries {
				if !e.Archived {
					t.Fatalf("entry should be archived: %+v", e)
				}
			}
			visible, err := store.ListAdapters(ctx, "t1")
			if err != nil || len(visible) != 0 {
				t.Fatalf("ListAdapters should exclude archived: len=%d err=%v", len(visible), err)
			}
			// 归档键位不可直接 PutAdapter（避免静默不可见的新记录）。
			if err := store.PutAdapter(ctx, Adapter{Name: "shared", TenantID: "t1", Endpoint: "http://x"}); !errors.Is(err, ErrConflict) {
				t.Fatalf("PutAdapter on archived key err=%v want ErrConflict", err)
			}
			// 恢复：租户自有先恢复 → 优先于共享；共享恢复后其他租户可见。
			if changed, err := store.RestoreAdapter(ctx, "t1", "shared"); err != nil || !changed {
				t.Fatalf("restore tenant-local: changed=%v err=%v", changed, err)
			}
			if a, err := store.GetAdapter(ctx, "t1", "shared"); err != nil || a == nil || a.Endpoint != "http://t1-shared" {
				t.Fatalf("restored tenant-local not visible: a=%+v err=%v", a, err)
			}
			if changed, err := store.RestoreAdapter(ctx, "t1", "shared"); err != nil || changed {
				t.Fatalf("repeat restore tenant-local: changed=%v err=%v", changed, err)
			}
			if changed, err := store.RestoreAdapter(ctx, "", "shared"); err != nil || !changed {
				t.Fatalf("restore shared: changed=%v err=%v", changed, err)
			}
			if a, err := store.GetAdapter(ctx, "t2", "shared"); err != nil || a == nil || a.Endpoint != "http://shared" {
				t.Fatalf("restored shared not visible: a=%+v err=%v", a, err)
			}
			if _, err := store.RestoreAdapter(ctx, "t2", "missing"); !errors.Is(err, ErrNotFound) {
				t.Fatalf("restore missing err=%v want ErrNotFound", err)
			}
			if _, err := store.ArchiveAdapter(ctx, "t2", "missing"); !errors.Is(err, ErrNotFound) {
				t.Fatalf("archive missing err=%v want ErrNotFound", err)
			}

			// 归档 → 硬删：墓碑一并清除，同名可重建并可见。
			put(Adapter{Name: "gone", TenantID: "t1", Endpoint: "http://gone", Enabled: true})
			if changed, err := store.ArchiveAdapter(ctx, "t1", "gone"); err != nil || !changed {
				t.Fatalf("archive gone: changed=%v err=%v", changed, err)
			}
			if err := store.DeleteAdapter(ctx, "t1", "gone"); err != nil {
				t.Fatalf("delete archived: %v", err)
			}
			if entry, err := store.GetAdapterEntry(ctx, "t1", "gone", true); err != nil || entry != nil {
				t.Fatalf("tombstone survived delete: entry=%+v err=%v", entry, err)
			}
			put(Adapter{Name: "gone", TenantID: "t1", Endpoint: "http://gone2", Enabled: true})
			if a, err := store.GetAdapter(ctx, "t1", "gone"); err != nil || a == nil || a.Endpoint != "http://gone2" {
				t.Fatalf("recreated after hard delete not visible: a=%+v err=%v", a, err)
			}

			// 归档清该键位探测快照与历史；ClearAdapterProbeState 单独可清。
			put(Adapter{Name: "probed", TenantID: "t1", Endpoint: "http://probed", Enabled: true})
			now := time.Now().UTC()
			if err := store.PutAdapterProbeState(ctx, "t1", "probed", AdapterProbeState{OK: false, StatusCode: 500, ErrorKind: "server", CheckedAt: now}); err != nil {
				t.Fatalf("put probe state: %v", err)
			}
			if h, err := store.GetAdapterProbeHistory(ctx, "t1", "probed"); err != nil || len(h) == 0 {
				t.Fatalf("probe history before archive len=%d err=%v", len(h), err)
			}
			if changed, err := store.ArchiveAdapter(ctx, "t1", "probed"); err != nil || !changed {
				t.Fatalf("archive probed: changed=%v err=%v", changed, err)
			}
			if h, err := store.GetAdapterProbeHistory(ctx, "t1", "probed"); err != nil || len(h) != 0 {
				t.Fatalf("archive must clear probe history: len=%d err=%v", len(h), err)
			}
			if states, err := store.GetAdapterProbeStates(ctx, "t1"); err != nil || len(states) != 0 {
				t.Fatalf("archive must clear probe state: states=%v err=%v", states, err)
			}
			put(Adapter{Name: "probed2", TenantID: "t1", Endpoint: "http://probed2", Enabled: true})
			if err := store.PutAdapterProbeState(ctx, "t1", "probed2", AdapterProbeState{OK: true, CheckedAt: now}); err != nil {
				t.Fatalf("put probe state probed2: %v", err)
			}
			if err := store.ClearAdapterProbeState(ctx, "t1", "probed2"); err != nil {
				t.Fatalf("clear probe state: %v", err)
			}
			if h, err := store.GetAdapterProbeHistory(ctx, "t1", "probed2"); err != nil || len(h) != 0 {
				t.Fatalf("ClearAdapterProbeState history len=%d err=%v", len(h), err)
			}

			// 共享适配器的探测快照按请求租户键位：ClearAdapterProbeState 能清。
			if err := store.PutAdapterProbeState(ctx, "requester", "shared", AdapterProbeState{OK: true, CheckedAt: now}); err != nil {
				t.Fatalf("put requester probe state: %v", err)
			}
			if err := store.ClearAdapterProbeState(ctx, "requester", "shared"); err != nil {
				t.Fatalf("clear requester probe state: %v", err)
			}
			if h, err := store.GetAdapterProbeHistory(ctx, "requester", "shared"); err != nil || len(h) != 0 {
				t.Fatalf("requester probe history len=%d err=%v", len(h), err)
			}
		})
	}

	// managed 连接不可归档（与硬删同口径：ErrConflict）。
	mem := NewMemoryStore()
	if err := mem.(managedStore).mutateInventory(seedManagedStore); err != nil {
		t.Fatalf("seed managed inventory: %v", err)
	}
	if _, err := mem.ArchiveAdapter(ctx, "a", "service"); !errors.Is(err, ErrConflict) {
		t.Fatalf("archive managed connection err=%v want ErrConflict", err)
	}
}

func TestAdapterArchiveFileStoreLegacyAndRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy-store.json")
	// 旧 store 文件：没有 archived map（ensureMaps 必须兜底）。
	legacy := `{
  "adapters": {
    "\u0000old": {"name":"old","endpoint":"http://old","enabled":true}
  },
  "tools": {},
  "keys": {},
  "agents": {},
  "skills": {},
  "approvals": {},
  "bootstrap": {}
}`
	if err := os.WriteFile(path, []byte(legacy), 0o600); err != nil {
		t.Fatalf("write legacy store: %v", err)
	}
	ctx := context.Background()
	store, err := NewFileStore(path)
	if err != nil {
		t.Fatalf("load legacy store: %v", err)
	}
	if a, err := store.GetAdapter(ctx, "", "old"); err != nil || a == nil {
		t.Fatalf("legacy adapter not loaded: a=%+v err=%v", a, err)
	}
	if changed, err := store.ArchiveAdapter(ctx, "", "old"); err != nil || !changed {
		t.Fatalf("archive legacy adapter: changed=%v err=%v", changed, err)
	}
	raw, err := os.ReadFile(path)
	if err != nil || !json.Valid(raw) || !strings.Contains(string(raw), `"archived"`) {
		t.Fatalf("store file must persist archived tombstone (err=%v valid=%v): %s", err, json.Valid(raw), raw)
	}
	reopened, err := NewFileStore(path)
	if err != nil {
		t.Fatalf("reopen after archive: %v", err)
	}
	if a, err := reopened.GetAdapter(ctx, "", "old"); err != nil || a != nil {
		t.Fatalf("archived adapter visible after restart: a=%+v err=%v", a, err)
	}
	entry, err := reopened.GetAdapterEntry(ctx, "", "old", true)
	if err != nil || entry == nil || !entry.Archived {
		t.Fatalf("tombstone lost after restart: entry=%+v err=%v", entry, err)
	}
	if changed, err := reopened.RestoreAdapter(ctx, "", "old"); err != nil || !changed {
		t.Fatalf("restore after restart: changed=%v err=%v", changed, err)
	}
	reopened2, err := NewFileStore(path)
	if err != nil {
		t.Fatalf("reopen after restore: %v", err)
	}
	if a, err := reopened2.GetAdapter(ctx, "", "old"); err != nil || a == nil {
		t.Fatalf("restored adapter not visible after restart: a=%+v err=%v", a, err)
	}

	// 归档 + 硬删后墓碑也落盘清除，同名创建可用。
	if changed, err := reopened2.ArchiveAdapter(ctx, "", "old"); err != nil || !changed {
		t.Fatalf("archive before delete: changed=%v err=%v", changed, err)
	}
	if err := reopened2.DeleteAdapter(ctx, "", "old"); err != nil {
		t.Fatalf("delete archived: %v", err)
	}
	reopened3, err := NewFileStore(path)
	if err != nil {
		t.Fatalf("reopen after delete: %v", err)
	}
	if entry, err := reopened3.GetAdapterEntry(ctx, "", "old", true); err != nil || entry != nil {
		t.Fatalf("tombstone persisted after delete: entry=%+v err=%v", entry, err)
	}
	if err := reopened3.PutAdapter(ctx, Adapter{Name: "old", Endpoint: "http://new", Enabled: true}); err != nil {
		t.Fatalf("re-create after delete: %v", err)
	}
	if a, err := reopened3.GetAdapter(ctx, "", "old"); err != nil || a == nil || a.Endpoint != "http://new" {
		t.Fatalf("recreated adapter not visible: a=%+v err=%v", a, err)
	}
}

func TestAdapterArchiveRegistrySyncSkipsArchived(t *testing.T) {
	payload := `{"servers":[` +
		`{"id":"mcp-memora","name":"memora","transport":"http","endpoint":"http://new/mcp","auth_mode":"llm_gateway","enabled":true},` +
		`{"id":"mcp-off","name":"off","transport":"http","endpoint":"http://off/mcp","auth_mode":"llm_gateway","enabled":false},` +
		`{"id":"mcp-fresh","name":"fresh","transport":"http","endpoint":"http://fresh/mcp","auth_mode":"llm_gateway","enabled":true}` +
		`],"count":3,"scope":"tenant"}`
	srv := registryTestServer(t, 200, payload)
	defer srv.Close()

	ctx := context.Background()
	store := NewMemoryStore()
	for _, name := range []string{"memora", "off"} {
		if err := store.PutAdapter(ctx, Adapter{
			Name: name, TenantID: "default", Endpoint: "http://old", Enabled: true, UpdatedAt: time.Now(),
		}); err != nil {
			t.Fatalf("seed adapter %s: %v", name, err)
		}
		if changed, err := store.ArchiveAdapter(ctx, "default", name); err != nil || !changed {
			t.Fatalf("archive seeded %s: changed=%v err=%v", name, changed, err)
		}
	}
	s := NewRegistrySyncer(RegistrySyncConfig{Enabled: true, URL: srv.URL, Token: "t", Interval: time.Second}, store)
	if err := s.SyncOnce(ctx); err != nil {
		t.Fatalf("sync: %v", err)
	}
	st := s.Status()
	outcomes := map[string]string{}
	for _, e := range st.Entries {
		outcomes[e.Name] = e.Outcome
	}
	for _, name := range []string{"memora", "off"} {
		if outcomes[name] != SyncOutcomeSkipArchived {
			t.Fatalf("archived %s outcome=%q want %q (all=%v)", name, outcomes[name], SyncOutcomeSkipArchived, outcomes)
		}
	}
	if outcomes["fresh"] != SyncOutcomeOK {
		t.Fatalf("fresh outcome=%q want %q (all=%v)", outcomes["fresh"], SyncOutcomeOK, outcomes)
	}
	// 已归档条目不被同步改写/复活（端点保持旧值）。
	for _, name := range []string{"memora", "off"} {
		entry, err := store.GetAdapterEntry(ctx, "default", name, true)
		if err != nil || entry == nil || !entry.Archived || entry.Adapter.Endpoint != "http://old" {
			t.Fatalf("archived %s mutated by sync: entry=%+v err=%v", name, entry, err)
		}
		if a, err := store.GetAdapter(ctx, "default", name); err != nil || a != nil {
			t.Fatalf("archived %s resurrected by sync: a=%+v err=%v", name, a, err)
		}
	}
	if a, err := store.GetAdapter(ctx, "default", "fresh"); err != nil || a == nil || a.Endpoint != "http://fresh/mcp" {
		t.Fatalf("fresh adapter not synced: a=%+v err=%v", a, err)
	}
}

func TestAdapterArchiveCleansRuntimeState(t *testing.T) {
	g := newGatewayWithStore(t, NewMemoryStore())
	ctx := context.Background()
	if err := g.store.PutAdapter(ctx, Adapter{
		Name: "svc", Endpoint: "http://127.0.0.1:1/mcp", Enabled: true, CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}); err != nil {
		t.Fatalf("put adapter: %v", err)
	}
	for i := 0; i < 5; i++ {
		g.breaker.Failure("svc")
	}
	if g.breaker.State("svc") != circuitOpen {
		t.Fatalf("breaker state=%s want open", g.breaker.State("svc"))
	}
	g.recordPassiveState("", "svc", PassiveProbeState{OK: false, StatusCode: 503, ErrorKind: "server", CheckedAt: time.Now()})
	if _, ok := g.passiveState("", "svc"); !ok {
		t.Fatal("passive state not recorded")
	}
	cp := NewControlPlane(g)
	cp.recordProbeState("default", "svc", adapterHealthCheckResult{OK: false, StatusCode: 500, ErrorKind: "server"})
	if _, has := cp.probeStatesFor(ctx, "default")["svc"]; !has {
		t.Fatal("probe state not recorded")
	}
	if len(g.toolCache) == 0 {
		g.toolCache[toolCacheKey{adapter: "svc"}] = toolCacheEntry{}
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/mcp/control/adapters/svc/archive", nil)
	req.Header.Set("X-Admin-Token", "admin-token")
	req.SetPathValue("name", "svc")
	cp.handleArchiveAdapter(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("archive status=%d body=%s", rec.Code, rec.Body.String())
	}
	if g.breaker.State("svc") != circuitClosed {
		t.Fatalf("breaker not reset after archive: %s", g.breaker.State("svc"))
	}
	if _, ok := g.passiveState("", "svc"); ok {
		t.Fatal("passive state not cleared after archive")
	}
	if _, has := cp.probeStatesFor(ctx, "default")["svc"]; has {
		t.Fatal("probe state not cleared after archive")
	}
	g.toolCacheMu.Lock()
	_, cached := g.toolCache[toolCacheKey{adapter: "svc"}]
	g.toolCacheMu.Unlock()
	if cached {
		t.Fatal("tool cache not invalidated after archive")
	}
}

// 归档经由请求租户键位落盘的探测快照（共享适配器场景）也会被清除：
// 请求租户=default、适配器 owner 为空。
func TestAdapterArchiveClearsRequesterKeyedProbeState(t *testing.T) {
	store := NewMemoryStore()
	g := newGatewayWithStore(t, store)
	ctx := context.Background()
	if err := store.PutAdapter(ctx, Adapter{
		Name: "shared-svc", Endpoint: "http://127.0.0.1:1/mcp", Enabled: true, CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}); err != nil {
		t.Fatalf("put shared adapter: %v", err)
	}
	if err := store.PutAdapterProbeState(ctx, "default", "shared-svc", AdapterProbeState{
		OK: false, StatusCode: 502, ErrorKind: "server", CheckedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("put probe state: %v", err)
	}
	cp := NewControlPlane(g)
	cp.recordProbeState("default", "shared-svc", adapterHealthCheckResult{OK: false, StatusCode: 502, ErrorKind: "server"})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/mcp/control/adapters/shared-svc/archive", nil)
	req.Header.Set("X-Admin-Token", "admin-token")
	req.SetPathValue("name", "shared-svc")
	cp.handleArchiveAdapter(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("archive status=%d body=%s", rec.Code, rec.Body.String())
	}
	if h, err := store.GetAdapterProbeHistory(ctx, "default", "shared-svc"); err != nil || len(h) != 0 {
		t.Fatalf("requester-keyed probe history survived archive: len=%d err=%v", len(h), err)
	}
	if _, has := cp.probeStatesFor(ctx, "default")["shared-svc"]; has {
		t.Fatal("requester-keyed probe state survived archive")
	}
}

func TestAdapterArchiveResponseDoesNotLeakSecrets(t *testing.T) {
	g, srv := newTestGateway(t, nil)
	status, _, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters",
		`{"name":"audit-svc","endpoint":"http://127.0.0.1:1/mcp","enabled":true,"headers":{"X-Upstream":"secret-value"}}`)
	if status != http.StatusCreated {
		t.Fatalf("create status=%d raw=%s", status, raw)
	}
	key := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRegister, ScopeManage}})
	status, _, raw = keyReq(t, srv.URL, http.MethodPost, "/mcp/control/adapters/audit-svc/archive", key, "")
	if status != http.StatusOK {
		t.Fatalf("key archive status=%d raw=%s", status, raw)
	}
	// 非管理令牌视图沿用脱敏契约：不外泄静态转发头。
	if strings.Contains(raw, "auth_secret") || strings.Contains(raw, "headers") || strings.Contains(raw, "secret-value") {
		t.Fatalf("archive response leaked secret fields: %s", raw)
	}
	status, _, raw = keyReq(t, srv.URL, http.MethodGet, "/mcp/control/adapters/audit-svc", key, "")
	if status != http.StatusOK || strings.Contains(raw, "headers") || strings.Contains(raw, "secret-value") {
		t.Fatalf("archived detail leaked secret fields: status=%d raw=%s", status, raw)
	}
	if !strings.Contains(raw, `"archived":true`) {
		t.Fatalf("archived detail missing archived flag: %s", raw)
	}
}

func TestAdapterArchiveManagedConnectionConflict(t *testing.T) {
	store := NewMemoryStore()
	if err := store.(managedStore).mutateInventory(seedManagedStore); err != nil {
		t.Fatalf("seed managed inventory: %v", err)
	}
	g := newGatewayWithStore(t, store)
	cp := NewControlPlane(g)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/mcp/control/adapters/service/archive", nil)
	req.Header.Set("X-Admin-Token", "admin-token")
	req.Header.Set("X-Tenant-Id", "a")
	req.SetPathValue("name", "service")
	cp.handleArchiveAdapter(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("archive managed connection status=%d body=%s want 409", rec.Code, rec.Body.String())
	}
	entry, err := store.GetAdapterEntry(context.Background(), "a", "service", true)
	if err != nil || entry == nil || entry.Archived {
		t.Fatalf("managed connection must stay unarchived: entry=%+v err=%v", entry, err)
	}
}
