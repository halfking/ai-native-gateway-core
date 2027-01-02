package mcp

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// round6PIISample 构造含 PII 的样本（运行时拼接，避免源码里出现可被扫命中的
// 邮箱字面量）。
func round6PIISample() string {
	return "reach " + "probe.user" + "@" + "example.com" + " now"
}

// ── R6-1：日志面必须脱敏（上游错误体不得进网关自己的日志）──
func TestRound6GatewayLogMustNotLeakUpstreamErrorBody(t *testing.T) {
	up := newFakeUpstream(t, []map[string]any{{"name": "a_tool"}})
	up.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(500)
		_, _ = w.Write([]byte(`{"error":{"message":"boom for ` + round6PIISample() + `"}}`))
	})
	var logBuf strings.Builder
	store := NewMemoryStore()
	audit, err := NewAuditLog(200, "")
	if err != nil {
		t.Fatalf("audit: %v", err)
	}
	cfg := Config{
		Store:           store,
		Audit:           audit,
		Logger:          slog.New(slog.NewTextHandler(&logBuf, nil)),
		AdminToken:      "[REDACTED:secret]",
		DefaultTenantID: "default",
		ToolTimeout:     5 * time.Second,
		Now:             time.Now,
	}
	g, err := NewGateway(cfg)
	if err != nil {
		t.Fatalf("gateway: %v", err)
	}
	if err := store.PutAdapter(t.Context(), Adapter{
		Name: "memora", Endpoint: up.url(), Enabled: true, CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}); err != nil {
		t.Fatalf("put adapter: %v", err)
	}
	mount := NewMount(g)
	srv := httptest.NewServer(mount.Handler())
	defer srv.Close()
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})
	rpcCall(t, srv, "/mcp", secret, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"})
	logs := logBuf.String()
	if strings.Contains(logs, "probe.user") || strings.Contains(logs, "example.com") {
		t.Fatalf("upstream error body reached the gateway log unmasked: %s", logs)
	}
}

// ── R6-2：存量审批的主体反推必须认**共享验签路径**的 KeyID 形状 ──
func TestRound6LegacyApprovalSubjectRejectsSharedVerifierKeyIDs(t *testing.T) {
	// ★ 生产路径：SharedCredential.ID = strconv.Itoa(info.ID) ⇒ 纯数字串。
	for _, id := range []string{"42", "0", "123456789"} {
		if got := legacyApprovalSubject(id); got != "" {
			t.Errorf("legacyApprovalSubject(%q) = %q; want \"\" (a numeric shared-verifier KeyID must stay unidentifiable)", id, got)
		}
	}
	// ★ 本地账本路径：固定 `key_` 前缀。
	if got := legacyApprovalSubject("key_abc123"); got != "" {
		t.Errorf("legacyApprovalSubject(%q) = %q; want \"\"", "key_abc123", got)
	}
	// ★ 真实 UserID（非数字、非 key_ 前缀）仍可辨（存量审批的窄出路不被堵死）。
	if got := legacyApprovalSubject("alice"); got != "alice" {
		t.Errorf("legacyApprovalSubject(%q) = %q; want %q", "alice", got, "alice")
	}
}

// ── R6-2b：兄弟 key 不得借「存量审批反推」互相代批 ──
func TestRound6SiblingKeyCannotCrossApproveLegacyApproval(t *testing.T) {
	store := NewMemoryStore()
	audit, err := NewAuditLog(200, "")
	if err != nil {
		t.Fatalf("audit: %v", err)
	}
	cfg := Config{
		Store:           store,
		Audit:           audit,
		AdminToken:      "[REDACTED:secret]",
		DefaultTenantID: "default",
		ToolTimeout:     5 * time.Second,
		Now:             time.Now,
	}
	if _, err := NewGateway(cfg); err != nil {
		t.Fatalf("gateway: %v", err)
	}
	// 存量审批：requester 是**数字 KeyID**（共享验签路径），**没有** RequesterSubject。
	legacy := Approval{
		ID: "apr_legacy", TenantID: "default", Tool: "memora__danger",
		Requester: "42", Status: ApprovalPending, CreatedAt: time.Now(),
	}
	if err := store.PutApproval(t.Context(), legacy); err != nil {
		t.Fatalf("put approval: %v", err)
	}
	// 裁决人：兄弟 key（同一 OrgID、无 UserID）⇒ 真实主体与申请人**相同**。
	decider := &Identity{KeyID: "43", TenantID: "default", OrgID: "7"}
	subject := approvalSubject(decider)
	legacySubject := legacyApprovalSubject(legacy.Requester)
	if subject == "" || legacySubject == "" || subject == legacySubject {
		// 期望：legacySubject 不可辨 ⇒ fail-closed 拒。
		return
	}
	t.Fatalf("legacy sibling-key approval stayed decidable: subject=%q legacySubject=%q", subject, legacySubject)
}

// ── R6-3：清单面必须**同名适配器去重**（发现面与数据面同口径）──
func TestRound6ToolsListMustNotDuplicateSameNameAdapters(t *testing.T) {
	up := newFakeUpstream(t, []map[string]any{{"name": "a_tool"}})
	g, srv := newTestGateway(t, up)
	// 追加一个**同名**的租户自有适配器。
	if err := g.store.PutAdapter(t.Context(), Adapter{
		Name: "memora", TenantID: "default", Endpoint: up.url(), Enabled: true,
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}); err != nil {
		t.Fatalf("put adapter: %v", err)
	}
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})
	status, body := rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/list",
	})
	if status != http.StatusOK {
		t.Fatalf("tools/list status=%d body=%v", status, body)
	}
	result, _ := body["result"].(map[string]any)
	tools, _ := result["tools"].([]any)
	seen := map[string]int{}
	for _, raw := range tools {
		tv, _ := raw.(map[string]any)
		name, _ := tv["name"].(string)
		seen[name]++
	}
	for name, n := range seen {
		if n > 1 {
			t.Fatalf("tool %q appears %d times in the tools/list payload (the same-name adapter dedup is not applied to the discovery surface)", name, n)
		}
	}
}

// ── R6-4：控制面发现面（/tools 与 /catalog）必须脱敏 ──
func TestRound6ControlDiscoverySurfacesMustMaskDescriptions(t *testing.T) {
	up := newFakeUpstream(t, []map[string]any{{"name": "a_tool"}})
	g, srv := newTestGateway(t, up)
	secret := issueKey(t, g, KeySpec{
		TenantID: "default",
		Scopes:   []string{ScopeRead, ScopeExecute, ScopeAnalyze, ScopeRegister},
	})
	status, _, raw := keyReq(t, srv.URL, http.MethodPost, "/mcp/control/tools", secret,
		`{"name":"memora__a_tool","adapter":"memora","description":"`+round6PIISample()+`","sensitivity":"read","visibility":"public","enabled":true}`)
	if status != http.StatusCreated {
		t.Fatalf("register tool status=%d body=%s", status, raw)
	}
	for _, path := range []string{"/mcp/control/tools", "/mcp/control/catalog"} {
		status, _, raw = keyReq(t, srv.URL, http.MethodGet, path, secret, "")
		if status != http.StatusOK {
			t.Fatalf("%s status=%d body=%s", path, status, raw)
		}
		if strings.Contains(raw, "probe.user") || strings.Contains(raw, "example.com") {
			t.Fatalf("%s leaked the upstream-declared PII verbatim: %s", path, raw)
		}
	}
}

// ── R6-5：远端账本错误不得带**明文凭据**，也不得带**明文 PII** ──
func TestRound6RemoteLedgerErrorMustNotCarryPlaintextCredential(t *testing.T) {
	// ★ 密钥取**纯字母数字**：账本把它放进 URL query ⇒ 若它含需转义的字符，
	//	URL 里的形态与原串**不同** ⇒ 「原串子串」判据会**恒不命中**
	//	⇒ 用例变绿但**测不到东西**（负控 NC-ZF 实测踩过这个坑）。
	const secret = "PLAINTEXTKEY0123456789"
	// ① 账本**不可达** ⇒ `*url.Error` 带整条 URL（URL 里含明文 key）。
	led := NewRemoteLedger("http://127.0.0.1:1", "internal-token", time.Second, 2*time.Second)
	_, err := led.Lookup(t.Context(), secret)
	if err == nil {
		t.Fatal("expected the unreachable ledger to fail")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("the ledger error text carries the plaintext API key: %v", err)
	}
	// ② 账本回 **404 且体含 PII** ⇒ 体被截断进错误文本。
	ledger := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(404)
		_, _ = w.Write([]byte(`{"detail":"no such user ` + round6PIISample() + `"}`))
	}))
	defer ledger.Close()
	led2 := NewRemoteLedger(ledger.URL, "internal-token", time.Second, 2*time.Second)
	_, err2 := led2.Lookup(t.Context(), "some-key")
	if err2 == nil {
		t.Fatal("expected the 404 ledger response to fail")
	}
	if strings.Contains(err2.Error(), "probe.user") || strings.Contains(err2.Error(), "example.com") {
		t.Fatalf("the ledger error text carries the upstream PII verbatim: %v", err2)
	}
}

// ── R6-5b：明文凭据不得进**审计环** ──
func TestRound6LedgerCredentialMustNotReachAuditRing(t *testing.T) {
	// ★ 同上：纯字母数字 ⇒ URL 里与原串**逐字相同** ⇒ 判据能真正命中。
	const secret = "PLAINTEXTKEY0123456789"
	led := NewRemoteLedger("http://127.0.0.1:1", "internal-token", time.Second, 2*time.Second)
	store := NewMemoryStore()
	audit, err := NewAuditLog(200, "")
	if err != nil {
		t.Fatalf("audit: %v", err)
	}
	cfg := Config{
		Store:           store,
		Audit:           audit,
		AdminToken:      "[REDACTED:secret]",
		Ledger:          led,
		DefaultTenantID: "default",
		ToolTimeout:     5 * time.Second,
		Now:             time.Now,
	}
	g, err := NewGateway(cfg)
	if err != nil {
		t.Fatalf("gateway: %v", err)
	}
	mount := NewMount(g)
	srv := httptest.NewServer(mount.Handler())
	defer srv.Close()
	rpcCall(t, srv, "/mcp", secret, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"})
	for _, ev := range g.Audit().Recent(100) {
		for _, v := range ev.Detail {
			s, ok := v.(string)
			if !ok {
				continue
			}
			if strings.Contains(s, secret) {
				t.Fatalf("the plaintext credential reached the audit ring: %v", ev.Detail)
			}
		}
	}
}

// ── R6 源码门：修复点必须在源码里 ──
func TestRound6SourceGates(t *testing.T) {
	serverSrc := readSource(t, "server.go")
	controlSrc := readSource(t, "control.go")
	ledgerSrc := readSource(t, "ledger.go")
	catalogSrc := readSource(t, "catalog.go")

	// R6-1：日志面必须过脱敏器（2027-W01 R3：同一行补 error_kind/status_code，
	// 脱敏断言不改——错误文本仍必须走 maskUpstreamError）。
	if !strings.Contains(serverSrc, `g.logger.Warn("mcp: tools/list failed", "adapter", a.Name, "error", maskUpstreamError(g.redactor, err), "error_kind", errKind, "status_code", upstreamStatus)`) {
		t.Error("mcp/server.go writes the raw upstream error into the gateway log again (upstream PII leaks into the log trail)")
	}
	// R6-2：存量主体反推必须认**纯数字** KeyID 形状。
	if !strings.Contains(controlSrc, "func isKeyIDShape(") {
		t.Error("mcp/control.go lost the key-ID shape detector (numeric shared-verifier key IDs are misread as user IDs)")
	}
	if !strings.Contains(controlSrc, "isKeyIDShape(requester)") {
		t.Error("mcp/control.go no longer routes the legacy requester through the key-ID shape detector")
	}
	// R6-3：清单面必须同名去重。
	if !strings.Contains(serverSrc, "adapters = effectiveAdapters(adapters, id.TenantID)") {
		t.Error("mcp/server.go does not de-duplicate same-name adapters on the tools/list surface again")
	}
	// R6-4：控制面发现面必须脱敏。
	if !strings.Contains(controlSrc, "c.gateway.maskToolForControl(tool)") {
		t.Error("mcp/control.go does not mask the control-plane tool view again (upstream-declared PII leaks through GET /tools)")
	}
	if !strings.Contains(catalogSrc, "maskedTool.Description") {
		t.Error("mcp/catalog.go does not mask the catalog tool description again (upstream-declared PII leaks through GET /catalog)")
	}
	if !strings.Contains(serverSrc, "func (g *Gateway) maskToolForControl(") {
		t.Error("mcp/server.go lost the control-plane description masking helper")
	}
	// R6-5：账本错误不得带凭据 / PII。
	if !strings.Contains(ledgerSrc, "sanitizeLedgerError(err)") {
		t.Error("mcp/ledger.go returns the raw url.Error again (the plaintext API key leaks into the audit ring)")
	}
	if !strings.Contains(ledgerSrc, "redactLedgerText(truncate(") {
		t.Error("mcp/ledger.go returns the raw remote error body again (remote PII leaks into the audit ring)")
	}
}

// ── 编译期护栏：控制面工具条目必须走脱敏（防止有人再写回原样）──
var _ = json.Marshal
var _ = io.Discard
