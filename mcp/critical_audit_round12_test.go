package mcp

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// ★ 2026-12-26（第十二轮批判式审计轮）★：**复审第十一轮的覆盖面**。
//
// ★ 起点 ★＝第十一轮把「上一轮修了『一条路』，这一轮问『这一类路有几条』」
//   这条方法跑通了 ⇒ 第十二轮**继续复审第十一轮** ⇒ 判据再换一个维度：
//
//	**上一轮修了「一个发现面」，这一轮问「其余发现面是不是也被修了」。**
//
// ⇒ 复审对象＝**第十一轮的三条修复**（R11-1..R11-3）
// ⇒ 判据＝**同一个类（发现面契约保真 / 自由文本脱敏）的其余入口**。
//
// ⇒ 结果：**四条**（R12-1..R12-4），其中
//   **R12-1 / R12-3 / R12-4 是本轮复审第十一轮时发现的**
//   ⇒ ⇒ **第十一轮刚补上的洞，本轮发现它只补了一个面**，
//     且**修法本身还引入了两处新问题**（R12-3 泄漏回归、R12-4 自相矛盾）。
//
// ★ 与第十一轮的关系 ★：第十一轮的**三条修法方向都是对的**
//   （逐字段脱敏、契约位保真、自由文本该遮）⇒ 本轮**不推翻**，
//   ⇒ 只把**同一套判据**补到**其余的面**上 ⇒ ⇒ 口径最终统一。

// ── 通用：一个能自定义 resources/list 与 prompts/list 的上游 ──

// r12Upstream 构造一个「清单可定制」的上游。
type r12Upstream struct {
	server    *httptest.Server
	resources []map[string]any
	prompts   []map[string]any
}

func newR12Upstream(t *testing.T, resources, prompts []map[string]any) *r12Upstream {
	t.Helper()
	f := &r12Upstream{resources: resources, prompts: prompts}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		method, _ := body["method"].(string)
		w.Header().Set("Content-Type", "application/json")
		resp := map[string]any{"jsonrpc": "2.0", "id": body["id"]}
		switch method {
		case "tools/list":
			resp["result"] = map[string]any{"tools": []map[string]any{{"name": "probe", "description": "d"}}}
		case "resources/list":
			resp["result"] = map[string]any{"resources": f.resources}
		case "prompts/list":
			resp["result"] = map[string]any{"prompts": f.prompts}
		default:
			resp["result"] = map[string]any{}
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	t.Cleanup(f.server.Close)
	return f
}

func (f *r12Upstream) url() string { return f.server.URL }

// r12Gateway 装配一个只带一个适配器的网关。
func r12Gateway(t *testing.T, up *r12Upstream) (*Gateway, *httptest.Server, string) {
	t.Helper()
	g, srv := newTestGateway(t, nil)
	if err := g.store.PutAdapter(t.Context(), Adapter{
		Name: "memora", TenantID: "default", Endpoint: up.url(), Enabled: true,
		Capability: "memory", CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}); err != nil {
		t.Fatalf("put adapter: %v", err)
	}
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})
	return g, srv, secret
}

// ── R12-1（P0）：兄弟发现面（`resources/list` / `prompts/list`）的契约位 ──
//
// ★ 负控（NC-R12-A）★：把转发面的清单脱敏退回「整份过值级脱敏器」
//
//	⇒ ⇒ 资源的 `uri` / 提示词的 `name` 被改写 ⇒ 必须变红。
func TestRound12ForwardListPreservesContractFields(t *testing.T) {
	const pii = "r12probe" + "@" + "example.com"
	up := newR12Upstream(t,
		[]map[string]any{{"uri": "mem://" + pii + "/doc", "name": pii, "description": "doc " + pii}},
		[]map[string]any{{"name": pii, "description": "prompt " + pii}},
	)
	_, srv, secret := r12Gateway(t, up)

	// ① `resources/list`：资源的 `uri` 是**读取契约** ⇒ 必须原样。
	raw := r11RawRPC(t, srv, secret, "/mcp", map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "resources/list",
	})
	var res struct {
		Result struct {
			Resources []struct {
				URI         string `json:"uri"`
				Name        string `json:"name"`
				Description string `json:"description"`
			} `json:"resources"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		t.Fatalf("decode resources/list: %v body=%s", err, raw)
	}
	if len(res.Result.Resources) == 0 {
		t.Fatalf("no resources: %s", raw)
	}
	item := res.Result.Resources[0]
	if item.URI != "mem://"+pii+"/doc" {
		t.Errorf("R12-1 FAIL: resource uri rewritten (read contract broken): %q", item.URI)
	}
	// ★ 自由文本位**必须**被遮。
	if strings.Contains(item.Description, pii) {
		t.Errorf("R12-1 FAIL: resource description leaked: %q", item.Description)
	}
	if !strings.Contains(item.Description, "[REDACTED_EMAIL]") {
		t.Errorf("R12-1 FAIL: resource description not masked: %q", item.Description)
	}

	// ② `prompts/list`：提示词的 `name` 是**调用契约** ⇒ 必须原样。
	raw2 := r11RawRPC(t, srv, secret, "/mcp", map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "prompts/list",
	})
	var pres struct {
		Result struct {
			Prompts []struct {
				Name        string `json:"name"`
				Description string `json:"description"`
			} `json:"prompts"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(raw2), &pres); err != nil {
		t.Fatalf("decode prompts/list: %v body=%s", err, raw2)
	}
	if len(pres.Result.Prompts) == 0 {
		t.Fatalf("no prompts: %s", raw2)
	}
	if pres.Result.Prompts[0].Name != pii {
		t.Errorf("R12-1 FAIL: prompt name rewritten (call contract broken): %q", pres.Result.Prompts[0].Name)
	}
	if strings.Contains(pres.Result.Prompts[0].Description, pii) {
		t.Errorf("R12-1 FAIL: prompt description leaked: %q", pres.Result.Prompts[0].Description)
	}
}

// ── R12-1 的**后果**：清单里的 URI 必须**读得通** ──
//
// ★ 这是 R12-1 最要紧的读数：修复前客户端照清单读 ⇒ **读不到**
//
//	（因为网关的归属表记的是**原始** URI，客户端手里的是**改写后**的）。
func TestRound12ForwardListedResourceIsReadable(t *testing.T) {
	const pii = "r12probe" + "@" + "example.com"
	// 16 位数字 ID（银行卡形状）⇒ 比邮箱**更常见**的触发形状。
	const uri = "mem://user/1234567890123456/doc"
	up := newR12Upstream(t, []map[string]any{{"uri": uri, "name": "doc", "description": "d"}}, nil)
	_, srv, secret := r12Gateway(t, up)

	raw := r11RawRPC(t, srv, secret, "/mcp", map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "resources/list",
	})
	var res struct {
		Result struct {
			Resources []struct {
				URI string `json:"uri"`
			} `json:"resources"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		t.Fatalf("decode resources/list: %v body=%s", err, raw)
	}
	if len(res.Result.Resources) == 0 {
		t.Fatalf("no resources: %s", raw)
	}
	listed := res.Result.Resources[0].URI
	if strings.Contains(listed, "REDACTED") {
		t.Fatalf("R12-1 FAIL: listed uri rewritten: %q", listed)
	}
	// ★ 照清单读 ⇒ 必须读到**那个 URI**。
	status, body := rpcCall(t, srv, "/mcp", secret, map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "resources/read",
		"params": map[string]any{"uri": listed},
	})
	if status != http.StatusOK {
		t.Errorf("R12-1 FAIL: read of the listed uri failed: status=%d body=%v", status, body)
	}
}

// ── R12-2（P1）：审计环的脱敏口径必须与响应面**同源** ──
//
// ★ 负控（NC-R12-B）★：把审计环的脱敏器退回硬编码 `NewRedactor(true)`
//
//	⇒ ⇒ `MCP_GATEWAY_MASK_PII=0` 时两个面**分裂** ⇒ 必须变红。
func TestRound12AuditRingSharesMaskPIIConfig(t *testing.T) {
	// ① 默认（开）⇒ 审计环**遮** PII。
	t.Setenv(EnvMaskPII, "1")
	if got := maskAuditFreeText("work " + "r12probe@example.com"); strings.Contains(got, "r12probe@example.com") {
		t.Errorf("R12-2 FAIL: audit ring leaked PII with MASK_PII=1: %q", got)
	}
	// ② 关 ⇒ 审计环**不遮**（与响应面同口径）。
	t.Setenv(EnvMaskPII, "0")
	got := maskAuditFreeText("work " + "r12probe@example.com")
	if !strings.Contains(got, "r12probe@example.com") {
		t.Errorf("R12-2 FAIL: audit ring still masks PII with MASK_PII=0 (config split): %q", got)
	}
	// ③ 实例脱敏器与审计环脱敏器**同口径**（**同一段输入**）。
	const probe = "work r12probe@example.com"
	if inst, audit := NewRedactor(false).Mask(probe), maskAuditFreeText(probe); inst != audit {
		t.Errorf("R12-2 FAIL: instance and audit ring disagree: %q vs %q", inst, audit)
	}
}

// ── R12-3（P1）：R11-1 引入的 `_meta.raw_name` 泄漏回归 ──
//
// ★ 负控（NC-R12-C）★：把 `_meta` 退回「整块原样」
//
//	⇒ ⇒ 上游原始名明文回出 ⇒ 必须变红。
func TestRound12DataPlaneMetaRawNameIsMasked(t *testing.T) {
	const pii = "r12probe" + "@" + "example.com"
	up := newFakeUpstream(t, []map[string]any{{"name": pii, "description": "d " + pii}})
	g, srv := newTestGateway(t, up)
	if err := g.store.PutAdapter(t.Context(), Adapter{
		Name: "memora", TenantID: "default", Endpoint: up.url(), Enabled: true,
		Capability: "memory", CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}); err != nil {
		t.Fatalf("put adapter: %v", err)
	}
	secret := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRead, ScopeExecute}})
	raw := r11RawRPC(t, srv, secret, "/mcp", map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/list",
	})
	var resp struct {
		Result struct {
			Tools []struct {
				Name string         `json:"name"`
				Meta map[string]any `json:"_meta"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(raw), &resp); err != nil {
		t.Fatalf("decode tools/list: %v body=%s", err, raw)
	}
	if len(resp.Result.Tools) == 0 {
		t.Fatalf("no tools: %s", raw)
	}
	meta := resp.Result.Tools[0].Meta
	// ★ `_meta.raw_name`（上游自述的自由文本）⇒ 必须被遮。
	rawName, _ := meta["raw_name"].(string)
	if strings.Contains(rawName, pii) {
		t.Errorf("R12-3 FAIL: _meta.raw_name leaked (regression introduced by R11-1): %q", rawName)
	}
	// ★ 但**结构化治理元数据**不得被改（遮了破坏分析口径）。
	if meta["adapter"] != "memora" {
		t.Errorf("R12-3 FAIL: _meta.adapter rewritten: %v", meta["adapter"])
	}
	if meta["capability"] != "memory" {
		t.Errorf("R12-3 FAIL: _meta.capability rewritten: %v", meta["capability"])
	}
}

// ── R12-4（P1）：技能的 manifest **键名**是契约，不得被改写 ──
//
// ★ 负控（NC-R12-D）★：把 manifest 退回值级 `MaskJSONResult`
//
//	⇒ ⇒ 键名被改写 ⇒ 必须变红。
//
// ★ 2026-12-26（第十三轮批判式审计轮 R13-5）★：**断言的锚点被收窄**。
//
//	原断言：「键名**一律**原样」⇒ 但**键名位**同样可能携带 PII
//	  （实测 PROBE-R13-L：manifest＝
//	    `{"note":"…","probecat@example.com":"v"}` ⇒ 键名位**明文**）
//	  ⇒ ⇒ 「一律原样」这条断言**本身**要求明文泄漏 ⇒ ⇒ 它被**收窄**。
//
//	★ **收窄后的口径**（与 R13-5 修法同款）：
//	  · **契约词汇**的键名（`name` / `description` / `tools` / `entry` …）
//	    ⇒ **逐字节原样**（★ 脱敏器的规则表**认不出**它们 ⇒ 自动原样 ★）
//	  · **PII 形状**的键名 ⇒ 该遮（不遮 ⇒ 明文从**键名位**漏出去）
//	  · **值** ⇒ 该遮（既有口径，不变）
//	  · **结构**（键的个数、嵌套、顺序）⇒ 不变
//
//	★ 为什么收窄不破坏契约：
//	  manifest 的键名**不被网关自身按名取用**
//	  （全仓 `mcp/` 只有 `maskSkillForControl` 读它 ⇒ 只做脱敏）
//	  ⇒ ⇒ 键名是**给人看的**自由文本，不是**机器依赖的**契约
//	  ⇒ ⇒ 遮 PII 形状的键名零副作用。
func TestRound12SkillManifestPreservesKeyNames(t *testing.T) {
	const pii = "r12probe" + "@" + "example.com"
	_, srv := newTestGateway(t, nil)
	status, _, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/skills",
		`{"name":"s1","description":"desc `+pii+`","manifest":{"`+pii+`":"v","note":"`+pii+`"},"enabled":true}`)
	if status != http.StatusCreated {
		t.Fatalf("POST /skills status=%d body=%s", status, raw)
	}
	// ★ manifest 的**值**是自由文本 ⇒ 该遮。
	if !strings.Contains(raw, `"note":"[REDACTED_EMAIL]"`) {
		t.Errorf("R12-4 FAIL: skill manifest value not masked: %s", raw)
	}
	if strings.Contains(raw, `"note":"`+pii+`"`) {
		t.Errorf("R12-4 FAIL: skill manifest value leaked: %s", raw)
	}
	// ★ **PII 形状**的键名 ⇒ 该遮（R13-5：不遮 ⇒ 明文从键名位漏出）。
	if strings.Contains(raw, `"`+pii+`":"v"`) {
		t.Errorf("R12-4 FAIL: skill manifest key leaked PII: %s", raw)
	}
	// ★ manifest 的**契约词汇键名**是契约 ⇒ 原样（R13-5 收窄后的口径）。
	status, _, raw = adminReq(t, srv.URL, http.MethodPost, "/mcp/control/skills",
		`{"name":"s2","manifest":{"name":"v","description":"d","tools":[],"entry":"e"},"enabled":true}`)
	if status != http.StatusCreated {
		t.Fatalf("POST /skills status=%d body=%s", status, raw)
	}
	for _, key := range []string{`"name":"v"`, `"description":"d"`, `"tools":[]`, `"entry":"e"`} {
		if !strings.Contains(raw, key) {
			t.Errorf("R12-4 FAIL: skill manifest contract key rewritten (%s): %s", key, raw)
		}
	}
}

// ── 源门禁：第十二轮的**修法形态**必须钉住 ──
func TestRound12SourceGates(t *testing.T) {
	serverSrc := readSource(t, "server.go")

	// R12-1：转发面**不得**再把整份合并结果交给值级脱敏器
	//   （★ 那条路会改写资源的 `uri` / 提示词的 `name` ★）。
	if !strings.Contains(serverSrc, "maskForwardListContractChecked(merged, g.redactor)") {
		t.Error("mcp/server.go does not use the contract-aware forward masker again (resource uri / prompt name are rewritten)")
	}
	if strings.Contains(serverSrc, "masked, ok := maskForwardResult(merged, g.redactor)") {
		t.Error("mcp/server.go hands the whole forward payload to the value-level masker again")
	}
	if !strings.Contains(serverSrc, "func maskForwardListContract(") {
		t.Error("mcp/server.go lost the contract-aware forward masker")
	}
	// ★ fail-closed 闸必须**在**（R11 换路径时丢过一次）。
	if !strings.Contains(serverSrc, `Reason:  "forward_mask_failed"`) {
		t.Error("mcp/server.go lost the forward fail-closed gate")
	}

	// R12-2：审计环的脱敏器必须**按配置**取。
	if !strings.Contains(serverSrc, "auditRedactorFor(maskPIIEnabled())") {
		t.Error("mcp/server.go does not derive the audit redactor from the MaskPII config again (audit and response planes split)")
	}
	if !strings.Contains(serverSrc, "func maskPIIEnabled() bool") {
		t.Error("mcp/server.go lost the MaskPII config reader")
	}

	// R12-3：`_meta.raw_name` 必须被遮。
	if !strings.Contains(serverSrc, "maskToolMetaForDataPlane(v.Meta, r)") {
		t.Error("mcp/server.go does not mask _meta.raw_name again (upstream raw name leaks)")
	}
	if !strings.Contains(serverSrc, "func maskToolMetaForDataPlane(") {
		t.Error("mcp/server.go lost the _meta masker")
	}

	// R12-4：manifest 不得再用值级脱敏器。
	if !strings.Contains(serverSrc, "maskManifestValues(g.redactor, string(s.Manifest))") {
		t.Error("mcp/server.go does not mask skill manifest values field-wise again (key names are contract)")
	}
	if strings.Contains(serverSrc, "g.redactor.MaskJSONResult(string(s.Manifest))") {
		t.Error("mcp/server.go hands the whole skill manifest to the value-level masker again (it rewrites key names)")
	}
}
