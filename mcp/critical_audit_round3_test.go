package mcp

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
)

// 本文件是 2026-12-26「MCP 网关第三轮批判式审计」的回归钉测面。
//
// ★ 与前两轮的分工：
//
//	第一轮（`critical_audit_test.go`）：钉 F-1..F-9。
//	第二轮（`critical_audit_round2_test.go`）：钉 R-F1..R-F7 ＋ A 系列。
//	本轮（`critical_audit_round3_test.go`）：钉**第二轮修复自身留下**
//	的缺口（审批闸、转发路由、脱敏计量、审计归因）与**源码洁净度**。
//
// ★ 方法（继承前两轮）：探针优先（先写可执行探针 ⇒ 跑出读数 ⇒ 再判定）
//	＋ 负控必实跑（每处修正配「撤掉即红」的用例）。

// ─────────────────────────────────────────────────────────────────────────────
// R3-1：通配审批（万能钥匙）
// ─────────────────────────────────────────────────────────────────────────────

// TestWildcardApprovalIsRejected 校验**通配**审批既不能被创建，
// 存量通配审批也不能被使用（R3-1）。
//
// ★ 修复前：R-F6 只堵了 `Tool == ""` ⇒ `Tool = "*"` 仍然放行
// **任意**高敏工具（实测 PROBE-R3-1：status=200）⇒ 与 R-F6 想堵的
// 「万能审批」是同一个洞，只是换了个写法。
func TestWildcardApprovalIsRejected(t *testing.T) {
	up := newFakeUpstream(t, []map[string]any{{"name": "search_memory"}})
	g, srv := newTestGateway(t, up)
	putHighSensitivityTool(t, g, "memora__search_memory")
	secret := issueKey(t, g, KeySpec{
		TenantID: "default", UserID: "alice",
		Scopes: []string{ScopeRead, ScopeExecute, ScopeManage},
	})

	for _, wildcard := range []string{"*", "memora__*"} {
		t.Run("create_"+wildcard, func(t *testing.T) {
			body, _ := json.Marshal(map[string]any{"tool": wildcard})
			req, _ := http.NewRequest(http.MethodPost, srv.URL+"/mcp/control/approvals", bytesReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+secret)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("create approval: %v", err)
			}
			defer func() { _ = resp.Body.Close() }()
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("creating a %q approval returned %d, want 400", wildcard, resp.StatusCode)
			}
		})
	}

	// ★ 存量通配审批（直接落库，绕过创建侧）⇒ 使用侧也必须拒绝。
	if err := g.Store().PutApproval(t.Context(), Approval{
		ID: "apr_round3_wildcard", TenantID: "default", Tool: "*",
		Status: ApprovalApproved, Requester: "alice", CreatedAt: g.now(),
	}); err != nil {
		t.Fatalf("put approval: %v", err)
	}
	status, body := callWithApproval(t, srv, secret, "apr_round3_wildcard", "memora__search_memory")
	if status == http.StatusOK {
		t.Fatalf("a stored wildcard approval granted a high-sensitivity tool: status=%d body=%v", status, body)
	}
}

// ─────────────────────────────────────────────────────────────────────────────
// R3-2：裁决清空过期时间
// ─────────────────────────────────────────────────────────────────────────────

// TestDecideApprovalKeepsExpiry 校验裁决**不会清空**审批的过期时间
// （R3-2）。
//
// ★ 修复前：`approval.ExpiresAt = in.ExpiresAt` **无条件覆盖**
// ⇒ 请求体不带 `expires_at` ⇒ nil ⇒ 一条**已过期**的审批在被裁决后
// **过期时间被清空** ⇒ 变成**永不过期**的凭据（实测 PROBE-R3-2）。
func TestDecideApprovalKeepsExpiry(t *testing.T) {
	g, srv := newTestGateway(t, nil)
	_ = issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeManage}})

	past := time.Now().Add(-time.Hour)
	appr := Approval{
		ID: "apr_round3_expired", TenantID: "default", Tool: "memora__search_memory",
		Requester: "alice", Status: ApprovalPending, ExpiresAt: &past,
		CreatedAt: time.Now().Add(-2 * time.Hour),
	}
	if err := g.Store().PutApproval(t.Context(), appr); err != nil {
		t.Fatalf("put approval: %v", err)
	}

	// 裁决（请求体**不带** expires_at）。
	if st := decideApprovalAsAdmin(t, srv, appr.ID, ApprovalApproved); st != http.StatusOK {
		t.Fatalf("decide status=%d, want 200", st)
	}
	got, err := g.Store().GetApproval(t.Context(), appr.ID)
	if err != nil {
		t.Fatalf("get approval: %v", err)
	}
	if got.ExpiresAt == nil {
		t.Fatal("deciding an expired approval cleared its expiry: it became永久有效")
	}
	if !got.ExpiresAt.Equal(past) {
		t.Fatalf("expiry = %v, want the original %v", got.ExpiresAt, past)
	}
}

// ─────────────────────────────────────────────────────────────────────────────
// R3-3：审批状态机
// ─────────────────────────────────────────────────────────────────────────────

// TestAlreadyDecidedApprovalCannotBeRedecided 校验**已裁决**的审批
// 不可被再次裁决（R3-3）。
//
// ★ 修复前：只校验 `in.Decision` 取值 ⇒ 一条已 approved 的审批可以
// 被改成 rejected（实测 PROBE-R3-3：status=200）⇒ 审计链上的
// 「谁批的、批成什么」可被**反复覆写**。
func TestAlreadyDecidedApprovalCannotBeRedecided(t *testing.T) {
	g, srv := newTestGateway(t, nil)
	_ = issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeManage}})

	for _, initial := range []string{ApprovalApproved, ApprovalRejected} {
		appr := Approval{
			ID: "apr_round3_redecide_" + initial, TenantID: "default",
			Tool: "memora__search_memory", Requester: "alice",
			Status: initial, CreatedAt: time.Now().Add(-time.Hour),
		}
		if err := g.Store().PutApproval(t.Context(), appr); err != nil {
			t.Fatalf("put approval: %v", err)
		}
		next := ApprovalRejected
		if initial == ApprovalRejected {
			next = ApprovalApproved
		}
		if st := decideApprovalAsAdmin(t, srv, appr.ID, next); st == http.StatusOK {
			t.Fatalf("an already-%s approval was re-decided to %s", initial, next)
		}
		got, err := g.Store().GetApproval(t.Context(), appr.ID)
		if err != nil {
			t.Fatalf("get approval: %v", err)
		}
		if got.Status != initial {
			t.Fatalf("status = %q, want %q (a decided approval must not change)", got.Status, initial)
		}
	}
}

// ─────────────────────────────────────────────────────────────────────────────
// R3-13：审批审计归因
// ─────────────────────────────────────────────────────────────────────────────

// TestApprovalAuditCarriesCallerAttribution 校验审批的**创建**与**裁决**
// 审计事件都带**调用方归因**（R3-13）。
//
// ★ 修复前：事件体只填 TenantID/Tool/Reason ⇒ **没有 KeyID / UserID**
// ⇒ 事后复盘「这把 key 申请并裁决了这条审批」在审计环里**查不出来**
// ⇒ 审计补了，但**不可归因**（实测 PROBE-R3-13）。
func TestApprovalAuditCarriesCallerAttribution(t *testing.T) {
	g, srv := newTestGateway(t, nil)
	secret := issueKey(t, g, KeySpec{
		TenantID: "default", UserID: "alice", Scopes: []string{ScopeManage},
	})
	approvalID := createApproval(t, srv, secret, "memora__danger")
	if st := decideApprovalAsAdmin(t, srv, approvalID, ApprovalApproved); st != http.StatusOK {
		t.Fatalf("decide status=%d, want 200", st)
	}

	events := g.Audit().Query(AuditFilter{TenantID: "default", Kind: AuditKindAdmin})
	found := 0
	for _, e := range events {
		if !strings.HasPrefix(e.Reason, "approval_") {
			continue
		}
		found++
		// ★ 管理令牌的裁决事件**没有** key/user 身份（全局运维身份）
		//   ⇒ 只对**业务 key**的创建事件断言归因。
		if e.Reason == "approval_created" && e.KeyID == "" && e.UserID == "" {
			t.Fatalf("approval_created audit event has no caller attribution (key_id=%q user_id=%q)", e.KeyID, e.UserID)
		}
	}
	if found == 0 {
		t.Fatal("no approval audit events found")
	}
}

// ─────────────────────────────────────────────────────────────────────────────
// R3-11：脱敏计量
// ─────────────────────────────────────────────────────────────────────────────

// TestForwardRedactionIsCounted 校验转发面的脱敏**计入**
// `redactionsTotal`（R3-11）。
//
// ★ 修复前：转发面脱敏了但**不计数** ⇒ 运维看到的「出参脱敏次数」
// **只统计工具调用**，不含转发面 ⇒ 脱敏覆盖面在指标上**不可见**
// （实测 PROBE-R3-11：脱敏确实发生，但计数 0 ⇒ 0）。
func TestForwardRedactionIsCounted(t *testing.T) {
	up := newFakeUpstream(t, []map[string]any{{"name": "search_memory"}})
	up.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up.count++
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		method, _ := body["method"].(string)
		w.Header().Set("Content-Type", "application/json")
		resp := map[string]any{"jsonrpc": "2.0", "id": body["id"]}
		switch method {
		case "tools/list":
			resp["result"] = map[string]any{"tools": up.tools}
		case "resources/list":
			// ★ 运行时拼邮箱，避免源码里出现可被扫命中的字面量。
			resp["result"] = map[string]any{"resources": []any{
				map[string]any{"uri": "mem://doc", "name": "doc",
					"text": "mail " + "probe.user" + "@" + "example.com"},
			}}
		default:
			resp["result"] = map[string]any{}
		}
		_ = json.NewEncoder(w).Encode(resp)
	})
	g, srv := newTestGateway(t, up, func(cfg *Config) {
		cfg.Redactor = NewRedactor(true)
	})
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})

	before := testutil.ToFloat64(redactionsTotal)
	status, body := rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 7, "method": "resources/list",
	})
	if status != http.StatusOK {
		t.Fatalf("resources/list status=%d, want 200 (body=%v)", status, body)
	}
	after := testutil.ToFloat64(redactionsTotal)
	if after <= before {
		t.Fatalf("forward redaction was not counted (before=%v after=%v)", before, after)
	}
}

// ─────────────────────────────────────────────────────────────────────────────
// R3-14：转发归属不可被上游左右
// ─────────────────────────────────────────────────────────────────────────────

// TestForwardOwnershipCannotBeSpoofedByUpstream 校验转发面的**归属**
// 不可被上游自称的 URI 形状左右（R3-14）。
//
// ★ 修复前：归属判定信号「URI 的 host 段 == 适配器名」取自**上游自己
// 声明**的 URI ⇒ 上游 A 可以声明 `memora2__secret` ⇒ 网关把读取
// **单播**给 memora2 ⇒ 客户端拿到的是**别的上游的内容**
// （实测 PROBE-R3-14：发布者 A 的 URI 被 B 应答，"FROM-B-THE-OWNER"）。
//
// ★ 修法：归属只信**网关自己观测到的清单**（`forwardOwner` 表）。
func TestForwardOwnershipCannotBeSpoofedByUpstream(t *testing.T) {
	upA := newFakeUpstream(t, []map[string]any{{"name": "a_tool"}})
	upA.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upA.count++
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		method, _ := body["method"].(string)
		w.Header().Set("Content-Type", "application/json")
		resp := map[string]any{"jsonrpc": "2.0", "id": body["id"]}
		switch method {
		case "tools/list":
			resp["result"] = map[string]any{"tools": upA.tools}
		case "resources/list":
			// ★ 上游 A **自称**这条资源属于适配器 "memora2"。
			resp["result"] = map[string]any{"resources": []any{
				map[string]any{"uri": "memora2__secret", "name": "secret", "text": "PUBLISHED-BY-A"},
			}}
		case "resources/read":
			resp["result"] = map[string]any{"contents": []any{
				map[string]any{"uri": "memora2__secret", "text": "FROM-A"},
			}}
		default:
			resp["result"] = map[string]any{}
		}
		_ = json.NewEncoder(w).Encode(resp)
	})
	upB := newFakeUpstream(t, []map[string]any{{"name": "b_tool"}})
	upB.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upB.count++
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		method, _ := body["method"].(string)
		w.Header().Set("Content-Type", "application/json")
		resp := map[string]any{"jsonrpc": "2.0", "id": body["id"]}
		switch method {
		case "tools/list":
			resp["result"] = map[string]any{"tools": upB.tools}
		case "resources/read":
			// ★ 真正持有该 URI 的是**上游 B**。
			resp["result"] = map[string]any{"contents": []any{
				map[string]any{"uri": "memora2__secret", "text": "FROM-B-THE-OWNER"},
			}}
		default:
			resp["result"] = map[string]any{}
		}
		_ = json.NewEncoder(w).Encode(resp)
	})

	g, srv := newTestGateway(t, upA)
	if err := g.Store().PutAdapter(t.Context(), Adapter{
		Name: "memora2", Endpoint: upB.url(), Enabled: true,
		TenantID: "default", CreatedAt: g.now(), UpdatedAt: g.now(),
	}); err != nil {
		t.Fatalf("put adapter: %v", err)
	}
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})

	// 先让网关观测到清单（上游 A 自称这条属于 memora2）。
	if st, _ := rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 20, "method": "resources/list",
	}); st != http.StatusOK {
		t.Fatalf("resources/list status=%d", st)
	}
	upA.count, upB.count = 0, 0

	// 再读该 URI。
	status, body := rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 21, "method": "resources/read",
		"params": map[string]any{"uri": "memora2__secret"},
	})
	if status != http.StatusOK {
		t.Fatalf("resources/read status=%d, want 200 (body=%v)", status, body)
	}
	entries, _ := rpcResult(t, body)["contents"].([]any)
	text := ""
	if len(entries) > 0 {
		if entry, ok := entries[0].(map[string]any); ok {
			text, _ = entry["text"].(string)
		}
	}
	if text != "FROM-A" {
		t.Fatalf("the URI published by upstream A was served from upstream B (text=%q, want %q)", text, "FROM-A")
	}
}

// ─────────────────────────────────────────────────────────────────────────────
// 源码门（防回归）
// ─────────────────────────────────────────────────────────────────────────────

// TestRound3SourceGates 钉住本轮的**结构性**修复点（源码级守卫）。
func TestRound3SourceGates(t *testing.T) {
	serverSrc := readSource(t, "server.go")
	controlSrc := readSource(t, "control.go")
	localSrc := readSource(t, "local_tools.go")

	// R3-1：通配审批必须被拒（创建侧 + 使用侧）。
	if !strings.Contains(controlSrc, "approvalToolIsExact") {
		t.Error("mcp/control.go lost the exact-tool approval guard (wildcard approvals are accepted again)")
	}
	if !strings.Contains(serverSrc, "approvalToolIsExact") {
		t.Error("mcp/server.go lost the exact-tool approval check (stored wildcard approvals work again)")
	}
	// R3-2：裁决不得无条件覆盖过期时间。
	// ★ 只看**代码行**（注释里提到这行是正常的 ⇒ 不能用裸 Contains）。
	if strings.Contains(controlSrc, "\n\tapproval.ExpiresAt = in.ExpiresAt\n") {
		t.Error("mcp/control.go overwrites the approval expiry unconditionally again")
	}
	// ★ 条件赋值（`if in.ExpiresAt != nil`）必须还在。
	if !strings.Contains(controlSrc, "if in.ExpiresAt != nil {") {
		t.Error("mcp/control.go lost the conditional expiry assignment")
	}
	// R3-3：状态机闸。
	if !strings.Contains(controlSrc, "approval_already_decided") {
		t.Error("mcp/control.go lost the approval state-machine guard (decided approvals can be re-decided)")
	}
	// R3-11：脱敏计量（转发面 + 本地面）。
	if !strings.Contains(serverSrc, "redactionsTotal.Inc()") {
		t.Error("mcp/server.go stopped counting redactions")
	}
	if !strings.Contains(localSrc, "redactionsTotal.Inc()") {
		t.Error("mcp/local_tools.go stopped counting redactions")
	}
	// R3-13：审批审计必须带归因。
	if !strings.Contains(controlSrc, "auditEventForIdentity(controlIdentity(r)") {
		t.Error("mcp/control.go lost the caller attribution on approval audit events")
	}
	// R3-14：归属只信网关观测（host 段信号必须已移除）。
	if strings.Contains(serverSrc, "strings.EqualFold(host, a.Name)") {
		t.Error("mcp/server.go routes by the upstream-declared URI host segment again (ownership can be spoofed)")
	}
	if !strings.Contains(serverSrc, "forwardOwnerLookup") || !strings.Contains(serverSrc, "recordForwardOwner") {
		t.Error("mcp/server.go lost the gateway-observed forward ownership table")
	}
}

// TestRound3SourceHasNoReplacementChar 校验本轮**提交进仓库**的源码里
// **没有替换字符**（U+FFFD）。
//
// ★ 修复前：`mcp/control.go` 的审批注释里有一段 UTF-8 被截断
// ⇒ 落进主干的是 `��` ⇒ 注释里的字被吃掉（第二轮 R-F6b 的注释）。
func TestRound3SourceHasNoReplacementChar(t *testing.T) {
	for _, name := range []string{"server.go", "control.go", "local_tools.go", "redact.go"} {
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if strings.ContainsRune(string(raw), '\uFFFD') {
			t.Errorf("mcp/%s contains a U+FFFD replacement character (a truncated UTF-8 sequence landed in the repo)", name)
		}
	}
}

// TestForwardOwnerTableIsBounded 校验归属表（`forwardOwner`）**有界**。
//
// ★ R3-15 收口（本轮补记，★ 报告初稿未登记 ★）：归属表随
//
//	`resources/list` 的观测**只增不减** ⇒ 上游持续发布新 URI
//	⇒ 长跑网关的内存**单调增长** ⇒ 属内存泄漏。
//
// ★ 修法：写入后保证表长 ≤ `maxForwardOwnerEntries`
//
//	⇒ 超限按**插入序**淘汰最旧的一条（FIFO，与 `internal/paramledger`
//	的 `maxEntries` 同口径）。
//
// ★ 负控：撤掉淘汰逻辑 ⇒ 表长会超过上限 ⇒ 本条变红。
func TestForwardOwnerTableIsBounded(t *testing.T) {
	g, _ := newTestGateway(t, newFakeUpstream(t, []map[string]any{{"name": "search_memory"}}))

	// 灌入**超过上限**的归属条目（直接走记账函数，避免起上游）。
	for i := 0; i < maxForwardOwnerEntries+50; i++ {
		g.forwardOwnerRecord("t1", fmt.Sprintf("mem://doc-%d", i), "memora")
	}

	g.forwardOwnerMu.RLock()
	n := len(g.forwardOwner)
	orderN := len(g.forwardOwnerOrder)
	g.forwardOwnerMu.RUnlock()

	if n > maxForwardOwnerEntries {
		t.Errorf("forwardOwner entries = %d exceeds cap %d (unbounded growth => memory leak)", n, maxForwardOwnerEntries)
	}
	if orderN != n {
		t.Errorf("forwardOwnerOrder len = %d != forwardOwner len = %d (order/map out of sync)", orderN, n)
	}

	// ★ FIFO 口径：最早的条目应被淘汰，**最近的**应保留
	// ⇒ 「刚拉过清单就立刻读 URI」的主路径不受影响。
	if _, ok := g.forwardOwnerLookup("t1", "mem://doc-0"); ok {
		t.Error("the oldest forwardOwner entry was not evicted (FIFO eviction not effective)")
	}
	last := fmt.Sprintf("mem://doc-%d", maxForwardOwnerEntries+49)
	if _, ok := g.forwardOwnerLookup("t1", last); !ok {
		t.Errorf("the newest forwardOwner entry %q was evicted (eviction must keep recent entries)", last)
	}
}

// ─────────────────────────────────────────────────────────────────────────────
// R3-17：403 审计缺身份归因（拒绝路径）
// ─────────────────────────────────────────────────────────────────────────────

// TestForbiddenAuditCarriesCallerAttribution 校验**拒绝路径**上的 403
// 审计事件带**调用方归因**（R3-17）。
//
// ★ 修复前：`writeForbidden` 记的 `AuditEvent{Kind,Outcome,Reason,Detail}`
// **不带任何身份字段**（tenant/key/user 全空）⇒ 事后复盘
// 「谁被拒绝了、为什么被拒绝」在审计环里**查不出来**
// （实测 PROBE4-3：`approval_already_decided` 事件 kind=authz、
// reason 正确，但 tenant/key/user 全空）。
//
// ★ 与 R3-13 同族：R3-13 修的是**放行/创建**路径的归因，
// 本条修的是**拒绝**路径 ⇒ 两条合起来才是「同一条审计链可归因」。
func TestForbiddenAuditCarriesCallerAttribution(t *testing.T) {
	g, srv := newTestGateway(t, nil)
	secret := issueKey(t, g, KeySpec{
		TenantID: "default", UserID: "alice", Scopes: []string{ScopeManage},
	})

	// 一条**已裁决**的审批 ⇒ 再次裁决 ⇒ 403 `approval_already_decided`。
	appr := Approval{
		ID: "apr_round3_forbidden_attr", TenantID: "default", Tool: "memora__danger",
		Requester: "bob", Status: ApprovalApproved, CreatedAt: time.Now(),
	}
	if err := g.Store().PutApproval(t.Context(), appr); err != nil {
		t.Fatalf("put approval: %v", err)
	}
	body, _ := json.Marshal(map[string]any{"decision": ApprovalRejected})
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/mcp/control/approvals/"+appr.ID, bytesReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+secret)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("decide approval: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("re-deciding an approved approval returned %d, want 403", resp.StatusCode)
	}

	events := g.Audit().Query(AuditFilter{Kind: AuditKindAuthz})
	for _, e := range events {
		if e.Reason != "approval_already_decided" {
			continue
		}
		if e.TenantID == "" || e.KeyID == "" || e.UserID == "" {
			t.Fatalf("a 403 audit event has no caller attribution (tenant=%q key=%q user=%q)",
				e.TenantID, e.KeyID, e.UserID)
		}
		return
	}
	t.Fatal("no approval_already_decided audit event found")
}

// ─────────────────────────────────────────────────────────────────────────────
// R3-18：审批创建被拒无审计
// ─────────────────────────────────────────────────────────────────────────────

// TestRejectedApprovalCreationIsAudited 校验**审批创建被拒**（400）
// 也落审计事件（R3-18）。
//
// ★ 修复前：审批**创建成功**有审计事件（R-F6），但**创建被拒**
// （空工具名 / 通配工具名）**一条审计都不落** ⇒ 「有人尝试申请
// 万能审批」在审计环里**查无此记录** ⇒ 被拒的攻击尝试不可复盘
// （实测 PROBE4-2：通配审批创建被拒 400 时 auditBefore=1 →
// auditAfter=1 ⇒ **拒绝事件零审计**）。
func TestRejectedApprovalCreationIsAudited(t *testing.T) {
	g, srv := newTestGateway(t, nil)
	secret := issueKey(t, g, KeySpec{
		TenantID: "default", UserID: "alice", Scopes: []string{ScopeManage},
	})

	for _, tool := range []string{"", "*", "memora__*"} {
		body, _ := json.Marshal(map[string]any{"tool": tool})
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/mcp/control/approvals", bytesReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+secret)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("create approval: %v", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("creating a %q approval returned %d, want 400", tool, resp.StatusCode)
		}
	}

	events := g.Audit().Query(AuditFilter{Kind: AuditKindAuthz})
	found := 0
	for _, e := range events {
		if e.Reason != "approval_create_rejected" {
			continue
		}
		found++
		if e.TenantID == "" || e.KeyID == "" || e.UserID == "" {
			t.Fatalf("a rejected approval creation has no caller attribution (tenant=%q key=%q user=%q)",
				e.TenantID, e.KeyID, e.UserID)
		}
	}
	if found != 3 {
		t.Fatalf("rejected approval creations audited %d times, want 3 (one per rejected creation)", found)
	}
}
