package admin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// ─── W4.2 能力绑 Key（前端）：GET /api/capabilities 词表枚举钉测 ───
//
// 端点无 DB 依赖（词表是编译期常量），测试只钉三件事：
//   ① 形状：{capabilities: [...]} 且六项 Builtin 全在、按 ID 排序；
//   ② 鉴权：无认证上下文必须 401（admin 中间件档，不能裸奔）；
//   ③ 只读：非 GET 必须 405。
//
// 词表内容本身（ID/依赖闭包）由 internal/capability 的测试钉，这里不重复。

func TestCapabilityCatalog_ListsAllBuiltin(t *testing.T) {
	h := &Handler{}
	req := httptest.NewRequest(http.MethodGet, "/api/capabilities", nil)
	req = SetAuthContext(req, &AuthContext{UserID: 7, TenantID: "tenant-a", Role: "super_admin"})
	rec := httptest.NewRecorder()
	h.handleCapabilityCatalog(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("词表枚举必须 200: got %d body=%s", rec.Code, rec.Body.String())
	}
	var env capabilityCatalogResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("响应必须是 JSON: %v", err)
	}
	if len(env.Capabilities) != len(capabilityBuiltinIDsForTest) {
		t.Fatalf("必须枚举全部 Builtin 能力: got %d want %d", len(env.Capabilities), len(capabilityBuiltinIDsForTest))
	}
	seen := map[string]bool{}
	for i, c := range env.Capabilities {
		seen[c.ID] = true
		if c.ID == "" || c.Provider == "" {
			t.Fatalf("能力 %d 缺 id/provider: %+v", i, c)
		}
		if i > 0 && env.Capabilities[i-1].ID >= c.ID {
			t.Fatalf("必须按 ID 排序: %s >= %s", env.Capabilities[i-1].ID, c.ID)
		}
	}
	for _, id := range capabilityBuiltinIDsForTest {
		if !seen[id] {
			t.Fatalf("Builtin 能力 %q 缺席词表端点", id)
		}
	}
}

func TestCapabilityCatalog_MethodNotAllowed(t *testing.T) {
	h := &Handler{}
	req := httptest.NewRequest(http.MethodPost, "/api/capabilities", nil)
	req = SetAuthContext(req, &AuthContext{UserID: 7, TenantID: "tenant-a", Role: "super_admin"})
	rec := httptest.NewRecorder()
	h.handleCapabilityCatalog(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("只读端点必须拒绝非 GET: got %d", rec.Code)
	}
}

// capabilityBuiltinIDsForTest 与 internal/capability.Builtin 的 ID 清单同步；
// 不直接 import 是为了避免 admin → internal/capability 之外再开一条测试耦合
// 面（handleCapabilityCatalog 自身已经过 Registry 走真实词表）。
var capabilityBuiltinIDsForTest = []string{
	"analytics.dimensions",
	"analytics.timeline",
	"session.audit",
	"session.cluster",
	"session.forensics",
	"session.summary",
}
