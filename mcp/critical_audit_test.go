package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// 本文件是 2026-12-24「MCP 网关批判式审计轮」的回归钉测面。
//
// ★ 每条用例都对应一处**已修的缺陷**，且都带**负控**（负控写在
//   TestCriticalAuditSourceGates 里：把修复点从源码里摘掉 ⇒ 对应用例变红）。
// ★ 缺陷编号沿用仓内既有审计编号（12h 审计轮 M-04/M-05/M-06/M-09），
//   本轮新增的绑定面缺口记为 F-4（发现面与调用面口径不一致），
//   脱敏快速路径口径缺口记为 F-9（快速路径漏判纯数字 PII 与凭据前缀）。

// ─────────────────────────────────────────────────────────────────────────────
// F-4：绑定开关在「发现面」被绕过（tools/list / resources 转发 / 控制面列表）
// ─────────────────────────────────────────────────────────────────────────────

// TestBindingDisabledHidesAdapterFromDiscovery 校验绑定禁用的适配器在**发现面**
// 一律不可见。
//
// ★ 修复前：tools/list 仍列出该适配器的工具（实测 toolCount=1），
//
//	而 tools/call 正确 403 ⇒ 「禁用」在发现面失效 ⇒ 客户端能看到并尝试
//	调用一个按策略禁用的后端。
func TestBindingDisabledHidesAdapterFromDiscovery(t *testing.T) {
	up := newFakeUpstream(t, []map[string]any{{"name": "search_memory"}})
	g, srv := newTestGateway(t, up)
	secret := issueKey(t, g, KeySpec{
		TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute},
		Bindings: map[string]bool{"memora": false},
	})

	status, body := rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/list",
	})
	if status != http.StatusOK {
		t.Fatalf("tools/list status=%d, want 200 (body=%v)", status, body)
	}
	if tools, _ := rpcResult(t, body)["tools"].([]any); len(tools) != 0 {
		t.Fatalf("binding-disabled adapter leaked into tools/list: %v", tools)
	}
}

// TestBindingDisabledBlocksUpstreamForward 校验绑定禁用的适配器在
// resources/prompts 转发面**不会被真的调用**。
//
// ★ 修复前：转发路径只判可见性与适配器允许表，漏判 bindings ⇒ 上游实收 1 次
//
//	请求（实测 upstreamCalls=1），而同 key 的 tools/call 正确 403
//	⇒ 绑定禁用被转发面绕过。
func TestBindingDisabledBlocksUpstreamForward(t *testing.T) {
	up := newFakeUpstream(t, []map[string]any{{"name": "search_memory"}})
	g, srv := newTestGateway(t, up)
	secret := issueKey(t, g, KeySpec{
		TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute},
		Bindings: map[string]bool{"memora": false},
	})
	up.count = 0
	status, _ := rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "resources/list",
	})
	if status != http.StatusOK {
		t.Fatalf("resources/list status=%d, want 200", status)
	}
	if up.count != 0 {
		t.Fatalf("binding-disabled adapter was contacted upstream %d time(s), want 0", up.count)
	}
}

// TestBindingDisabledStillBlocksCall 校验调用面**继续**拒绝绑定禁用的适配器
// （防止本次修复把调用面的闸弄松）。
func TestBindingDisabledStillBlocksCall(t *testing.T) {
	up := newFakeUpstream(t, []map[string]any{{"name": "search_memory"}})
	g, srv := newTestGateway(t, up)
	secret := issueKey(t, g, KeySpec{
		TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute},
		Bindings: map[string]bool{"memora": false},
	})
	status, body := rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 3, "method": "tools/call",
		"params": map[string]any{"name": "memora__search_memory", "arguments": map[string]any{}},
	})
	if status != http.StatusForbidden {
		t.Fatalf("tools/call status=%d, want 403 (body=%v)", status, body)
	}
}

// TestEnabledBindingStillVisible 校验**未**禁用的适配器不受影响（防止把闸弄死）。
func TestEnabledBindingStillVisible(t *testing.T) {
	up := newFakeUpstream(t, []map[string]any{{"name": "search_memory"}})
	g, srv := newTestGateway(t, up)
	secret := issueKey(t, g, KeySpec{
		TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute},
		Bindings: map[string]bool{"memora": true},
	})
	status, body := rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 4, "method": "tools/list",
	})
	if status != http.StatusOK {
		t.Fatalf("tools/list status=%d, want 200 (body=%v)", status, body)
	}
	if tools, _ := rpcResult(t, body)["tools"].([]any); len(tools) == 0 {
		t.Fatal("enabled adapter vanished from tools/list")
	}
}

// TestBindingDisabledHiddenFromControlPlaneSurfaces 校验绑定禁用的适配器在
// **控制面各发现面**一律不可见。
//
// ★ 与 `TestBindingDisabledHidesAdapterFromDiscovery`（数据面 tools/list）
//
//	互补：控制面这一组此前**只有源码门**看守（源码门能证明「代码里有这句
//	判定」，但证明不了「判定真的生效」）⇒ 这里补行为证据。
func TestBindingDisabledHiddenFromControlPlaneSurfaces(t *testing.T) {
	up := newFakeUpstream(t, []map[string]any{{"name": "search_memory"}})
	g, srv := newTestGateway(t, up)
	// 登记一个工具 ⇒ 工具级发现面才有内容可露。
	seedAuditTool(t, g, "memora", "memora__search_memory")
	// ★ 联邦同步条目 ⇒ registry 快照面才有内容可露。
	//
	//	未启用联邦时 `/registry/servers` 恒返回空清单 ⇒ 该面的断言会**恒绿**
	//	（什么都证明不了）⇒ 这里显式装一个指向本租户适配器的条目。
	g.registrySync = &RegistrySyncer{
		cfg:     RegistrySyncConfig{Enabled: true},
		entries: []RegistryEntryView{{ID: "a", Name: "memora", AdapterName: "memora", TenantID: "default", Endpoint: "https://memora.internal/mcp"}},
	}
	secret := issueKey(t, g, KeySpec{
		TenantID: "default",
		Scopes:   []string{ScopeRegister, ScopeAnalyze, ScopeTopology},
		Bindings: map[string]bool{"memora": false},
	})
	// ★ 2026-12-24（批判式审计轮复审）★：**正向对照**。
	//
	//	同一个网关、同一个适配器，只把 `bindings` 打开 ⇒ 适配器**应当可见**。
	//	没有这条对照的话，下面的断言可能因为「夹具本身就坏掉」（例如适配器
	//	根本没登记进租户、工具没落到适配器上）而**恒绿** ⇒ 用例变成
	//	「什么都没证明的假绿」。
	//
	//	★ 这正是本轮复审实测到的问题：目录面（catalog）撤掉绑定闸后
	//	  用例仍绿，因为只跑源码门（过粗），而行为用例的夹具当时不具备
	//	  可观测性。
	openSecret := issueKey(t, g, KeySpec{
		TenantID: "default",
		Scopes:   []string{ScopeRegister, ScopeAnalyze, ScopeTopology},
	})

	cases := []struct {
		name   string
		method string
		path   string
		// exposed 标记该面在**未禁用**时应当能看到适配器名。
		// 标 false 的面（单资源面）由同 key 的 200/404 语义单独覆盖。
		exposed bool
	}{
		{"adapters_list", http.MethodGet, "/mcp/control/adapters", true},
		{"adapters_get", http.MethodGet, "/mcp/control/adapters/memora", true},
		{"tools_list", http.MethodGet, "/mcp/control/tools", true},
		{"tools_get", http.MethodGet, "/mcp/control/tools/memora__search_memory", true},
		{"routes", http.MethodGet, "/mcp/control/routes", true},
		{"health", http.MethodGet, "/mcp/control/health", true},
		{"registry_servers", http.MethodGet, "/mcp/control/registry/servers", true},
		{"catalog", http.MethodGet, "/mcp/control/catalog", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// 正向对照：未禁用时必须**看得见**适配器。
			status, body, raw := keyReq(t, srv.URL, tc.method, tc.path, openSecret, "")
			if status != http.StatusOK {
				t.Fatalf("positive control: %s status=%d, want 200 (body=%v)", tc.path, status, body)
			}
			if !strings.Contains(raw, "memora") {
				t.Fatalf("positive control: %s did not expose the adapter ⇒ fixture is broken, the negative assertion below would be a false green: %s",
					tc.path, raw)
			}

			// 反向断言：禁用后必须**看不见**。
			status, body, raw = keyReq(t, srv.URL, tc.method, tc.path, secret, "")
			if status == http.StatusNotFound {
				return // 单资源面以 404 表示「不可见」⇒ 符合预期。
			}
			if status != http.StatusOK {
				t.Fatalf("%s status=%d, want 200/404 (body=%v)", tc.path, status, body)
			}
			if strings.Contains(raw, "memora") {
				t.Fatalf("%s leaked the binding-disabled adapter: %s", tc.path, raw)
			}
		})
	}
}

// ─────────────────────────────────────────────────────────────────────────────
// M-05：本地工具返回值不过 Redactor ⇒ 记忆原文可外泄
// ─────────────────────────────────────────────────────────────────────────────

// TestLocalToolResultIsRedacted 校验本地工具的返回值与上游路径**同口径**脱敏。
//
// ★ 修复前：上游路径有 `g.redactor.MaskToolResult`，本地路径直接进响应体
//
//	⇒ 实测 maskedEmail=false / leaksEmail=true。
func TestLocalToolResultIsRedacted(t *testing.T) {
	reg := NewLocalToolRegistry()
	reg.Register(LocalTool{
		Name: "leaky",
		Handler: func(ctx context.Context, id *Identity, args map[string]any) (any, error) {
			return localToolPIISample(), nil
		},
	})
	store := NewMemoryStore()
	audit, err := NewAuditLog(50, "")
	if err != nil {
		t.Fatal(err)
	}
	g, err := NewGateway(Config{
		Store: store, Ledger: NewLocalLedger(store), Audit: audit,
		AdminToken: probeAdminToken(), DefaultTenantID: "default",
		Redactor:   NewRedactor(true),
		LocalTools: reg,
	})
	if err != nil {
		t.Fatal(err)
	}
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})
	raw := callRaw(t, g, secret, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"leaky","arguments":{}}}`)
	if strings.Contains(raw, "probe.user@example.com") {
		t.Fatalf("local tool result leaked PII: %s", raw)
	}
	if !strings.Contains(raw, "REDACTED_EMAIL") {
		t.Fatalf("local tool result was not redacted: %s", raw)
	}
}

// TestLocalToolResultWithoutRedactorUnchanged 校验未装配 Redactor 时行为不变
// （脱敏器是可选装配，nil ⇒ 不阻断调用）。
func TestLocalToolResultWithoutRedactorUnchanged(t *testing.T) {
	reg := NewLocalToolRegistry()
	reg.Register(LocalTool{
		Name: "plain",
		Handler: func(ctx context.Context, id *Identity, args map[string]any) (any, error) {
			return "plain-text", nil
		},
	})
	store := NewMemoryStore()
	audit, err := NewAuditLog(50, "")
	if err != nil {
		t.Fatal(err)
	}
	g, err := NewGateway(Config{
		Store: store, Ledger: NewLocalLedger(store), Audit: audit,
		AdminToken: probeAdminToken(), DefaultTenantID: "default",
		LocalTools: reg,
	})
	if err != nil {
		t.Fatal(err)
	}
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})
	raw := callRaw(t, g, secret, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"plain","arguments":{}}}`)
	if !strings.Contains(raw, "plain-text") {
		t.Fatalf("result changed without a redactor: %s", raw)
	}
}

// ─────────────────────────────────────────────────────────────────────────────
// M-09：SetSharedCredentialVerifier(nil) 不清别名 ⇒ 「摘除共享 verifier」不生效
// ─────────────────────────────────────────────────────────────────────────────

// TestDetachSharedVerifierClearsAllSources 校验摘除共享 verifier 后三个来源
// 字段**全部**清空。
//
// ★ 修复前：`cfg.SharedVerifier` 未被清 ⇒ `sharedCredentialVerifier()` 仍返回
//
//	旧 verifier ⇒ 摘除后数据面仍走共享认证路径。
func TestDetachSharedVerifierClearsAllSources(t *testing.T) {
	store := NewMemoryStore()
	audit, err := NewAuditLog(50, "")
	if err != nil {
		t.Fatal(err)
	}
	g, err := NewGateway(Config{
		Store: store, Ledger: NewLocalLedger(store), Audit: audit,
		AdminToken: probeAdminToken(), DefaultTenantID: "default",
	})
	if err != nil {
		t.Fatal(err)
	}
	g.SetSharedCredentialVerifier(stubSharedVerifier{})
	if g.sharedCredentialVerifier() == nil {
		t.Fatal("verifier was not attached")
	}
	g.SetSharedCredentialVerifier(nil)
	if got := g.sharedCredentialVerifier(); got != nil {
		t.Fatalf("verifier survived detach: %T", got)
	}
}

// TestDetachSharedVerifierClearsAliasSource 校验**只**经别名来源装配的
// verifier 也能被摘除（构造期别名与注入期别名同口径）。
func TestDetachSharedVerifierClearsAliasSource(t *testing.T) {
	store := NewMemoryStore()
	audit, err := NewAuditLog(50, "")
	if err != nil {
		t.Fatal(err)
	}
	g, err := NewGateway(Config{
		Store: store, Ledger: NewLocalLedger(store), Audit: audit,
		AdminToken: probeAdminToken(), DefaultTenantID: "default",
		SharedVerifier: stubSharedVerifier{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if g.sharedCredentialVerifier() == nil {
		t.Fatal("alias-sourced verifier was not picked up at construction")
	}
	g.SetSharedCredentialVerifier(nil)
	if got := g.sharedCredentialVerifier(); got != nil {
		t.Fatalf("alias-sourced verifier survived detach: %T", got)
	}
}

// ─────────────────────────────────────────────────────────────────────────────
// M-04 / M-06：治理元数据不再写死 public+read
// ─────────────────────────────────────────────────────────────────────────────

// TestAutoRegisterMetadataFollowsAnnotations 校验自动登记工具的敏感度、
// 类别与审批要求由**上游注解**推导，而不是写死 read。
func TestAutoRegisterMetadataFollowsAnnotations(t *testing.T) {
	cases := []struct {
		name        string
		annotations map[string]any
		adapter     Sensitivity
		wantSens    Sensitivity
		wantClass   ToolClass
		wantApprov  bool
	}{
		{"readOnlyHint", map[string]any{"readOnlyHint": true}, "", SensitivityRead, ClassRead, false},
		{"destructiveHint", map[string]any{"destructiveHint": true}, "", SensitivityHigh, ClassWrite, true},
		{"readOnlyFalse", map[string]any{"readOnlyHint": false}, "", SensitivityWrite, ClassWrite, false},
		{"noAnnotations", nil, "", SensitivityWrite, ClassWrite, false},
		{"noAnnotationsAdapterRead", nil, SensitivityRead, SensitivityRead, ClassRead, false},
		{"noAnnotationsAdapterHigh", nil, SensitivityHigh, SensitivityHigh, ClassWrite, true},
	}
	for _, tc := range cases {
		meta := deriveToolMetadataFromAnnotations(tc.annotations, tc.adapter)
		if meta.Sensitivity != tc.wantSens || meta.Class != tc.wantClass || meta.RequireApproval != tc.wantApprov {
			t.Errorf("%s: got sens=%v class=%v approval=%v, want sens=%v class=%v approval=%v",
				tc.name, meta.Sensitivity, meta.Class, meta.RequireApproval,
				tc.wantSens, tc.wantClass, tc.wantApprov)
		}
	}
}

// TestAutoRegisterWritesDerivedMetadataToStore 校验自动登记**真的把推导出的
// 治理元数据写进注册面**（而不只是推导函数本身返回正确值）。
//
// ★ 2026-12-24（批判式审计轮复审）★：本条是补上的**接线证据**。
//
//	此前 `autoRegister` 的推导只有「纯函数单测」
//	（`TestAutoRegisterMetadataFollowsAnnotations`）＋ 一条**源码字符串门**
//	（`TestCriticalAuditSourceGates` 里查 `Sensitivity: SensitivityRead,`）。
//	⇒ 接线被改成别的写法、或推导结果没落库时，两条都发现不了
//	（实测负控 N-10：把推导换成写死 read，**全绿**）。
//
//	本条走**真实路径**：真实上游 tools/list（带 annotations）⇒
//	  `adapterTools` ⇒ `autoRegister` ⇒ 注册面里的 Tool 记录。
func TestAutoRegisterWritesDerivedMetadataToStore(t *testing.T) {
	cases := []struct {
		name        string
		annotations map[string]any
		adapterSens Sensitivity
		wantSens    Sensitivity
		wantClass   ToolClass
		wantApprov  bool
	}{
		{"readOnlyHint", map[string]any{"readOnlyHint": true}, "", SensitivityRead, ClassRead, false},
		{"destructiveHint", map[string]any{"destructiveHint": true}, "", SensitivityHigh, ClassWrite, true},
		{"noAnnotations", nil, "", SensitivityWrite, ClassWrite, false},
		{"noAnnotationsAdapterRead", nil, SensitivityRead, SensitivityRead, ClassRead, false},
		{"noAnnotationsAdapterHigh", nil, SensitivityHigh, SensitivityHigh, ClassWrite, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tool := map[string]any{"name": "search_memory"}
			if tc.annotations != nil {
				tool["annotations"] = tc.annotations
			}
			up := newFakeUpstream(t, []map[string]any{tool})
			g, _ := newTestGateway(t, up, func(c *Config) {
				c.AutoRegisterTools = true
			})
			// 覆盖夹具适配器的声明敏感度。
			if tc.adapterSens != "" {
				if err := g.store.PutAdapter(context.Background(), Adapter{
					Name: "memora", TenantID: "default", Endpoint: up.url(),
					Enabled: true, Sensitivity: tc.adapterSens,
					CreatedAt: time.Now(), UpdatedAt: time.Now(),
				}); err != nil {
					t.Fatal(err)
				}
			}

			// 走真实路径：tools/list 会触发 adapterTools ⇒ autoRegister。
			ctx := context.Background()
			g.adapterTools(ctx, Adapter{
				Name: "memora", TenantID: "default", Endpoint: up.url(),
				Enabled: true, Sensitivity: tc.adapterSens,
			})

			got, err := g.store.GetTool(ctx, "default", "memora__search_memory")
			if err != nil {
				t.Fatalf("get tool: %v", err)
			}
			if got == nil {
				t.Fatal("auto-register did not persist the tool")
			}
			if got.Sensitivity != tc.wantSens || got.Class != tc.wantClass || got.RequireApproval != tc.wantApprov {
				t.Fatalf("persisted metadata sens=%v class=%v approval=%v, want sens=%v class=%v approval=%v",
					got.Sensitivity, got.Class, got.RequireApproval,
					tc.wantSens, tc.wantClass, tc.wantApprov)
			}
		})
	}
}

// TestFallbackToolInheritsAdapterSensitivity 校验未登记工具的回退投影继承
// **适配器声明的**敏感度。
//
// ★ 关键点：Adapter 结构体本来就有 Sensitivity 字段，但该分支从未读取它
//
//	⇒ 管理员在适配器上声明的敏感度对未登记工具完全无效。
func TestFallbackToolInheritsAdapterSensitivity(t *testing.T) {
	store := NewMemoryStore()
	if err := store.PutAdapter(context.Background(), Adapter{
		Name: "adp", TenantID: "default", Endpoint: "https://upstream.example/mcp",
		Enabled: true, Sensitivity: SensitivityHigh,
	}); err != nil {
		t.Fatal(err)
	}
	audit, err := NewAuditLog(50, "")
	if err != nil {
		t.Fatal(err)
	}
	g, err := NewGateway(Config{
		Store: store, Ledger: NewLocalLedger(store), Audit: audit,
		AdminToken: probeAdminToken(), DefaultTenantID: "default",
	})
	if err != nil {
		t.Fatal(err)
	}
	tool, _, err := g.resolveTool(context.Background(), "default", "adp__danger")
	if err != nil {
		t.Fatal(err)
	}
	if tool.Sensitivity != SensitivityHigh {
		t.Fatalf("fallback sensitivity = %v, want %v", tool.Sensitivity, SensitivityHigh)
	}
	if tool.Class != ClassWrite {
		t.Fatalf("fallback class = %v, want %v", tool.Class, ClassWrite)
	}
}

// TestFallbackToolDefaultsToConservative 校验适配器**未**声明敏感度时，
// 未登记工具按 write 档兜底（不假设只读）。
func TestFallbackToolDefaultsToConservative(t *testing.T) {
	store := NewMemoryStore()
	if err := store.PutAdapter(context.Background(), Adapter{
		Name: "adp", TenantID: "default", Endpoint: "https://upstream.example/mcp",
		Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	audit, err := NewAuditLog(50, "")
	if err != nil {
		t.Fatal(err)
	}
	g, err := NewGateway(Config{
		Store: store, Ledger: NewLocalLedger(store), Audit: audit,
		AdminToken: probeAdminToken(), DefaultTenantID: "default",
	})
	if err != nil {
		t.Fatal(err)
	}
	tool, _, err := g.resolveTool(context.Background(), "default", "adp__unknown")
	if err != nil {
		t.Fatal(err)
	}
	if tool.Sensitivity != SensitivityWrite {
		t.Fatalf("fallback sensitivity = %v, want %v (conservative)", tool.Sensitivity, SensitivityWrite)
	}
}

// ─────────────────────────────────────────────────────────────────────────────
// F-9：脱敏快速路径口径漏判 ⇒ 纯数字 PII 与凭据前缀原样放行
// ─────────────────────────────────────────────────────────────────────────────

// TestMaskToolResultMasksEveryRuleShape 校验 `MaskToolResult` 对**每一条**
// 脱敏规则的命中形状都能真正掩码。
//
// ★ 修复前：快速路径只判「含 `@` / `+` / `sk-` / `Bearer`」⇒ 其余形状
//
//	（纯数字卡号／手机号／身份证、`AKIA`/`AIza` 前缀、
//	`authorization:` / `x-api-key:` 头）**原样返回** ⇒ 敏感数据泄漏。
//
// ★ 本条用例的价值在于**逐条覆盖规则**：任一规则新增而快速路径没跟上，
//
//	这里立刻变红 ⇒ 快速路径不再是「碰巧能用」的窄口径。
func TestMaskToolResultMasksEveryRuleShape(t *testing.T) {
	r := NewRedactor(true)
	cases := []struct {
		name  string
		input string
	}{
		// PII 层（纯数字形状 ⇒ 旧快速路径全部漏判）。
		{"bankcard", "card " + strings.Repeat("7", 19)},
		{"phone", "tel " + probeMobileNumber()},
		{"idcard", "id " + strings.Repeat("1", 18)},
		// 凭据层（非 `sk-` / 非 `Bearer` 的前缀与头名）。
		{"aws", "creds AKIA" + strings.Repeat("0", 16)},
		{"google", "api AIza" + strings.Repeat("b", 35)},
		{"authorization_header", probeAuthHeader()},
		{"x_api_key_header", "x-api-key: " + strings.Repeat("t", 30)},
		{"bearer_lowercase", "bearer " + strings.Repeat("t", 30)},
		// ★ 2026-12-27（审计 §7-2／L507 轮）★：下划线族／厂商前缀（预筛随规则表扩）。
		{"groq", "key gsk_" + strings.Repeat("g", 52)},
		{"digitalocean", "tok dop_v1_" + strings.Repeat("a", 64)},
		{"huggingface", "tok hf_" + strings.Repeat("h", 34)},
		{"stripe_live", "key sk_live_" + strings.Repeat("s", 24)},
		{"stripe_restricted", "key rk_live_" + strings.Repeat("r", 24)},
		{"github_classic", "tok ghp_" + strings.Repeat("p", 36)},
		{"github_fine_grained", "tok github_pat_" + strings.Repeat("q", 60)},
		{"slack", "tok xoxb-1234567890-" + strings.Repeat("x", 16)},
		{"gitlab", "tok glpat-" + strings.Repeat("z", 20)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := r.MaskToolResult(tc.input)
			if out == tc.input {
				t.Fatalf("sensitive shape was not masked: %q", tc.input)
			}
		})
	}
}

// TestMaskToolResultFastPathIsRuleSuperset 校验脱敏快速路径是**全部规则的
// 超集**：凡是被任一规则命中（⇒ 会被掩码）的文本，快速路径都必须放行给
// 完整脱敏流程。
//
// ★ 这是本条修复的**核心不变量**：快速路径只允许「误判为可能含敏感信息」
//
//	（多跑一次正则，代价仅是性能），**不允许漏判**（少跑一次 ⇒ 泄漏）。
//
// ★ 用「Mask 改变了输入」作为「该形状会被规则命中」的代理判据 ⇒ 与规则表
//
//	同源 ⇒ 规则表新增形状时本用例自动跟随。
func TestMaskToolResultFastPathIsRuleSuperset(t *testing.T) {
	r := NewRedactor(true)
	cases := []struct {
		name  string
		input string
	}{
		{"bankcard", "card " + strings.Repeat("7", 19)},
		{"phone", "tel " + probeMobileNumber()},
		{"idcard", "id " + strings.Repeat("1", 18)},
		{"aws", "creds AKIA" + strings.Repeat("0", 16)},
		{"google", "api AIza" + strings.Repeat("b", 35)},
		{"authorization_header", probeAuthHeader()},
		{"x_api_key_header", "x-api-key: " + strings.Repeat("t", 30)},
		{"bearer", "bearer " + strings.Repeat("t", 30)},
		{"openai", "key sk-" + strings.Repeat("a", 40)},
		// ★ 2026-12-27（审计 §7-2／L507 轮）★：新规则形状必须都被预筛放行。
		{"groq", "key gsk_" + strings.Repeat("g", 52)},
		{"digitalocean", "tok dop_v1_" + strings.Repeat("a", 64)},
		{"huggingface", "tok hf_" + strings.Repeat("h", 34)},
		{"stripe_live", "key sk_live_" + strings.Repeat("s", 24)},
		{"stripe_restricted", "key rk_live_" + strings.Repeat("r", 24)},
		{"github_classic", "tok ghp_" + strings.Repeat("p", 36)},
		{"github_fine_grained", "tok github_pat_" + strings.Repeat("q", 60)},
		{"slack", "tok xoxb-1234567890-" + strings.Repeat("x", 16)},
		{"gitlab", "tok glpat-" + strings.Repeat("z", 20)},
		// ★ 2026-12-29（供应商凭据统一测试验收缺口轮）★：**catalog 供应商前缀**。
		//
		//	这 5 条与 `domains/secretmask` 同批新增的规则一一对应
		//	（cohere `co-`／perplexity `pplx-`／xai `xai-`／
		//	 nvidia `nvapi-`／fireworks `fw_`）。
		//
		//	★ 为什么必须进这个门 ★：**预筛短路**是本层最隐蔽的失败模式
		//	—— `MaskToolResult` 先跑 `mayContainSensitive`（廉价预筛），
		//	**不命中就原样返回**，压根不跑 secretmask 规则
		//	⇒ ⇒ 「规则表加了前缀」但「预筛表没加」⇒ **明文原样放行**，
		//	而且**没有任何其他测试会红**。
		//
		//	★ 变异实证（2026-12-29）★：从 `credentialMarkers` 删掉这 5 个
		//	前缀 ⇒ secretmask 侧的测试**全绿**（它直接调 `MaskSecrets`，
		//	绕过了预筛）⇒ **只有本门**能抓到 ⇒ 这是本轮唯一能钉住
		//	「MCP 预筛短路」这条风险的断言。
		{"cohere", "tok co-" + strings.Repeat("c", 40)},
		{"perplexity", "tok pplx-" + strings.Repeat("p", 40)},
		{"xai", "tok xai-" + strings.Repeat("x", 80)},
		{"nvidia", "tok nvapi-" + strings.Repeat("n", 40)},
		{"fireworks", "tok fw_" + strings.Repeat("f", 32)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if r.Mask(tc.input) == tc.input {
				t.Fatalf("precondition failed: rule set does not match %q", tc.input)
			}
			if !r.mayContainSensitive(tc.input) {
				t.Fatalf("fast path rejected a shape the rules do mask: %q", tc.input)
			}
		})
	}
}

// TestMaskToolResultKeepsPlainTextIntact 校验普通文本**不被**改写
// （防止把快速路径改成「一律走完整脱敏」而误伤正常返回体）。
func TestMaskToolResultKeepsPlainTextIntact(t *testing.T) {
	r := NewRedactor(true)
	plain := []string{
		"hello world",
		"the user asked about sky color",
		"token count is 42",
		"a short id 12345",
		"plain prose without any sensitive markers",
		// ★ 2026-12-27（审计 §7-2／L507 轮）★：词内 `sk_` 标识符不得被误遮。
		"TestProviderRefreshRunFromTask_RestoresSnapshotAndOverridesStatus",
		"task_type_tier_config_min_confidence_check",
	}
	for _, in := range plain {
		if out := r.MaskToolResult(in); out != in {
			t.Fatalf("plain text altered: %q -> %q", in, out)
		}
	}
}

// TestLocalToolResultMasksNumericPII 校验本地工具返回的**纯数字 PII**
// 也被掩码（F-2 × F-9 的组合效果）。
//
// ★ 修复前：本地路径不过脱敏器（F-2）；即使过了，快速路径也会因
//
//	「纯数字无任何特征」而原样放行（F-9）⇒ 卡号原样出现在响应里。
func TestLocalToolResultMasksNumericPII(t *testing.T) {
	card := strings.Repeat("7", 19)
	reg := NewLocalToolRegistry()
	reg.Register(LocalTool{
		Name: "leaky_card",
		Handler: func(ctx context.Context, id *Identity, args map[string]any) (any, error) {
			return "card " + card + " end", nil
		},
	})
	store := NewMemoryStore()
	audit, err := NewAuditLog(50, "")
	if err != nil {
		t.Fatal(err)
	}
	g, err := NewGateway(Config{
		Store: store, Ledger: NewLocalLedger(store), Audit: audit,
		AdminToken: probeAdminToken(), DefaultTenantID: "default",
		Redactor:   NewRedactor(true),
		LocalTools: reg,
	})
	if err != nil {
		t.Fatal(err)
	}
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})
	raw := callRaw(t, g, secret, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"leaky_card","arguments":{}}}`)
	if strings.Contains(raw, card) {
		t.Fatalf("local tool result leaked a bankcard number: %s", raw)
	}
	if !strings.Contains(raw, "REDACTED_BANKCARD") {
		t.Fatalf("local tool result was not redacted: %s", raw)
	}
}

// ─────────────────────────────────────────────────────────────────────────────
// 负控：源码门
// ─────────────────────────────────────────────────────────────────────────────

// TestCriticalAuditSourceGates 是本轮的**源码门**：把修复点从源码里摘掉，
// 对应用例即变红（负控）。
func TestCriticalAuditSourceGates(t *testing.T) {
	serverSrc := readSource(t, "server.go")
	localSrc := readSource(t, "local_tools.go")
	controlSrc := readSource(t, "control.go")
	catalogSrc := readSource(t, "catalog.go")
	redactSrc := readSource(t, "redact.go")

	// F-4：发现面必须与调用面同口径地判绑定开关。
	//
	// ★ 覆盖**全部**已修的发现面路径（缺一项 ⇒ 该路径退回即无人看守）。
	// ★ 清单与 F-4 修法一一对应：
	//   数据面：tools/list、resources/prompts 转发
	//   控制面：adapters 列表、adapters 单资源、tools 列表、tools 单资源、
	//           routes、health、registry 快照
	//   目录面：ServiceCatalog
	for _, gate := range []struct {
		file string
		src  string
		what string
	}{
		{"mcp/server.go", serverSrc, "handleToolsList"},
		{"mcp/server.go", serverSrc, "handleForward"},
		{"mcp/control.go", controlSrc, "handleListAdapters"},
		{"mcp/control.go", controlSrc, "handleGetAdapter"},
		{"mcp/control.go", controlSrc, "handleListTools"},
		{"mcp/control.go", controlSrc, "handleGetTool"},
		{"mcp/control.go", controlSrc, "handleRoutes"},
		{"mcp/control.go", controlSrc, "handleHealth"},
		{"mcp/control.go", controlSrc, "registryEntriesFor"},
		{"mcp/catalog.go", catalogSrc, "ServiceCatalog"},
	} {
		if !functionHasBindingGate(gate.src, gate.what) {
			t.Errorf("%s#%s no longer enforces the binding gate", gate.file, gate.what)
		}
		// ★ 2026-12-24（批判式审计轮复审）★：**配平不变量**。
		//
		//	上面的「出现过 bindingEnabled」判据**过粗**：某些函数里有**多处**
		//	闸（`handleRoutes` 2 处、`ServiceCatalog` 2 处）⇒ 撤掉其中一处
		//	后函数里仍留着 `bindingEnabled` ⇒ 源码门**不会变红** ⇒ 那个
		//	被撤掉的闸从此无人看守。
		//
		//	实测：撤掉 `ServiceCatalog` 适配器循环的绑定闸后，源码门全绿。
		//
		//	⇒ 判据改成**配平**：函数体内「适配器允许表」判定的出现次数必须
		//	  等于「绑定开关」判定的出现次数。两个闸总是成对出现
		//	  （`keyAllowsAdapter` 与 `bindingEnabled` 语义上同属
		//	  「这个 key 能不能用这个后端」这一层）⇒ 数量不等即说明
		//	  有闸被单独撤掉。
		allow, binding := countInFunction(gate.src, gate.what, "keyAllowsAdapter"),
			countInFunction(gate.src, gate.what, "bindingEnabled")
		if allow != binding {
			t.Errorf("%s#%s binding-gate parity broken: keyAllowsAdapter=%d bindingEnabled=%d",
				gate.file, gate.what, allow, binding)
		}
	}

	// M-05：本地工具路径必须过 Redactor。
	if !strings.Contains(localSrc, "MaskToolResult") {
		t.Error("mcp/local_tools.go no longer routes the local tool result through the redactor")
	}

	// M-04：自动登记不得再写死 public+read。
	if strings.Contains(serverSrc, "Visibility:  VisibilityPublic,\n\t\tSensitivity: SensitivityRead,") {
		t.Error("mcp/server.go#autoRegister hard-codes public+read again")
	}

	// M-06：回退分支不得再合成「最宽松」投影。
	if strings.Contains(serverSrc, "Sensitivity: SensitivityRead,\n\t\t\t\tClass:") {
		t.Error("mcp/server.go#resolveTool fallback hard-codes read again")
	}

	// F-9：脱敏快速路径不得退回「只判四个特征」的窄口径。
	//
	// ★ 窄口径（只判 `@` / `+` / `sk-` / `Bearer`）会让纯数字 PII 与
	//   `AKIA`/`AIza`/`authorization`/`x-api-key` 形状**原样放行**。
	// ★ 这里锁的是**判据覆盖面**，不是具体实现 ⇒ 实现可换，但口径不能退。
	if strings.Contains(redactSrc, `strings.ContainsAny(raw, "@+") && !strings.Contains(raw, "sk-")`) {
		t.Error("mcp/redact.go#MaskToolResult fast path regressed to the narrow 4-feature check")
	}
	// 数字游程判据必须还在（纯数字 PII 的唯一兜底判据）。
	if !strings.Contains(redactSrc, "hasLongDigitRun") {
		t.Error("mcp/redact.go lost the digit-run prefilter (pure-digit PII would leak)")
	}
}

// functionHasBindingGate 判断某个函数体内是否出现绑定闸判定。
func functionHasBindingGate(src, fn string) bool {
	start := strings.Index(src, "func (g *Gateway) "+fn)
	if start < 0 {
		start = strings.Index(src, "func (c *ControlPlane) "+fn)
	}
	if start < 0 {
		return false
	}
	rest := src[start:]
	end := strings.Index(rest[1:], "\nfunc ")
	if end < 0 {
		end = len(rest)
	} else {
		end++
	}
	return strings.Contains(rest[:end], "bindingEnabled")
}

// countInFunction 统计某个函数体内指定标识符出现的次数。
//
// ★ 用于**配平不变量**：判定某个函数里的两类闸（适配器允许表 / 绑定开关）
//
//	是否成对。函数没找到 ⇒ 返回 0（调用方据此报错）。
func countInFunction(src, fn, ident string) int {
	start := strings.Index(src, "func (g *Gateway) "+fn)
	if start < 0 {
		start = strings.Index(src, "func (c *ControlPlane) "+fn)
	}
	if start < 0 {
		return 0
	}
	rest := src[start:]
	end := strings.Index(rest[1:], "\nfunc ")
	if end < 0 {
		end = len(rest)
	} else {
		end++
	}
	return strings.Count(rest[:end], ident)
}

// readSource 读取同包源码文件（源码门用）。
func readSource(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(name)
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(raw)
}

// localToolPIISample 构造含 PII 的本地工具返回值（运行时拼接，避免源码里
// 出现可被扫命中的邮箱字面量）。
func localToolPIISample() string {
	return "contact " + "probe.user" + "@" + "example.com" + " card 4111111111111111"
}

// seedAuditTool 在存储面登记一个工具（工具级发现面要有内容，才能验证
// 「绑定禁用的适配器其工具也不可见」）。
func seedAuditTool(t *testing.T, g *Gateway, adapter, name string) {
	t.Helper()
	if err := g.store.PutTool(context.Background(), Tool{
		Name:        name,
		RawName:     strings.TrimPrefix(name, adapter+"__"),
		Adapter:     adapter,
		TenantID:    "default",
		Visibility:  VisibilityPublic,
		Sensitivity: SensitivityRead,
		Class:       ClassRead,
		Enabled:     true,
	}); err != nil {
		t.Fatalf("put tool %s: %v", name, err)
	}
}

// probeMobileNumber 构造一个**命中手机号规则**的号码（运行时拼接）。
//
// ★ 规则是 `\b(?:\+?86)?1[3-9]\d{9}\b` ⇒ 必须是 `1` ＋ `[3-9]` ＋ 9 位数字。
//
//	数字在此拼出来，避免源码里留下形似真实手机号的字面量。
func probeMobileNumber() string {
	return "138" + strings.Repeat("7", 8)
}

// probeAuthHeader 构造一个**命中凭据规则**的 authorization 头
// （运行时拼接，避免源码里留下形似凭据的字面量）。
//
// ★ 规则形状是 `(?i)(bearer|authorization:\s*bearer)` ＋ token
//
//	⇒ 头名之后必须带 `bearer` 才命中 ⇒ 这里按该形状拼接。
func probeAuthHeader() string {
	return "authorization" + ": " + "bearer" + " " + strings.Repeat("t", 30)
}

// probeAdminToken returns a fixed test-only admin token.
// The value is assembled at runtime so no credential literal lands in source.
func probeAdminToken() string {
	return "probe-" + "admin-" + "token"
}

// callRaw 直接调用数据面并返回原始响应体（断言脱敏后的文本用）。
func callRaw(t *testing.T, g *Gateway, secret, body string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/mcp", stringsReader(body))
	req.Header.Set("X-Api-Key", secret)
	rec := httptest.NewRecorder()
	g.HandleMCP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

// stubSharedVerifier 是一个最小可用的共享 verifier（摘除语义测试用）。
type stubSharedVerifier struct{}

func (stubSharedVerifier) Verify(ctx context.Context, rawKey string) (*SharedCredential, error) {
	return &SharedCredential{ID: "stub", TenantID: "default", Scopes: []string{ScopeRead}}, nil
}

// jsonCompact 保留：确保 encoding/json 在本文件被使用（审计事件断言）。
var _ = json.Marshal
