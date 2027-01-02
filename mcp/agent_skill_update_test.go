package mcp

import (
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func TestUpdateAgentPartialPreservesFields(t *testing.T) {
	_, srv := newTestGateway(t, nil)
	status, created, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/agents",
		`{"name":"agent-x","description":"old desc","system_prompt":"sys prompt","model":"model-a","allowed_tools":["a","b"],"key_ids":["k1"],"enabled":true}`)
	if status != http.StatusCreated {
		t.Fatalf("create agent status=%d body=%s", status, raw)
	}
	id, _ := created["id"].(string)
	if id == "" {
		t.Fatalf("created agent id missing: %s", raw)
	}
	createdAt, _ := created["created_at"].(string)

	// 局部更新：只带 description 与 enabled=false，其余字段必须原样保留。
	status, updated, raw := adminReq(t, srv.URL, http.MethodPut, "/mcp/control/agents/"+id,
		`{"description":"new desc","enabled":false}`)
	if status != http.StatusOK {
		t.Fatalf("update agent status=%d body=%s", status, raw)
	}
	if updated["id"] != id || updated["name"] != "agent-x" || updated["description"] != "new desc" {
		t.Fatalf("updated identity/description wrong: %s", raw)
	}
	if updated["system_prompt"] != "sys prompt" || updated["model"] != "model-a" {
		t.Fatalf("partial update wiped system_prompt/model: %s", raw)
	}
	if updated["enabled"] != false {
		t.Fatalf("enabled not updated to false: %s", raw)
	}
	tools, _ := updated["allowed_tools"].([]any)
	if len(tools) != 2 || tools[0] != "a" || tools[1] != "b" {
		t.Fatalf("allowed_tools not preserved: %s", raw)
	}
	keys, _ := updated["key_ids"].([]any)
	if len(keys) != 1 || keys[0] != "k1" {
		t.Fatalf("key_ids not preserved: %s", raw)
	}
	if updated["created_at"] != createdAt {
		t.Fatalf("created_at changed: %v -> %v", createdAt, updated["created_at"])
	}
	if updated["tenant_id"] == "" {
		t.Fatalf("tenant_id missing after update: %s", raw)
	}

	// 列表面看到同一结果（局部更新已落库）。
	status, list, raw := adminReq(t, srv.URL, http.MethodGet, "/mcp/control/agents", "")
	if status != http.StatusOK {
		t.Fatalf("list agents status=%d body=%s", status, raw)
	}
	agents, _ := list["agents"].([]any)
	if len(agents) != 1 {
		t.Fatalf("agents list=%s, want 1", raw)
	}

	// 空名拒绝、未知 id 404。
	status, _, _ = adminReq(t, srv.URL, http.MethodPut, "/mcp/control/agents/"+id, `{"name":""}`)
	if status != http.StatusBadRequest {
		t.Fatalf("empty name status=%d, want 400", status)
	}
	status, _, _ = adminReq(t, srv.URL, http.MethodPut, "/mcp/control/agents/agent_nope", `{"description":"x"}`)
	if status != http.StatusNotFound {
		t.Fatalf("unknown id status=%d, want 404", status)
	}
}

func TestUpdateSkillPartialPreservesFields(t *testing.T) {
	_, srv := newTestGateway(t, nil)
	status, created, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/skills",
		`{"name":"skill-x","description":"old desc","manifest":{"k":"v"},"tools":["t1"],"entry":"cmd://run","enabled":true}`)
	if status != http.StatusCreated {
		t.Fatalf("create skill status=%d body=%s", status, raw)
	}
	id, _ := created["id"].(string)
	if id == "" {
		t.Fatalf("created skill id missing: %s", raw)
	}

	// 局部更新：只改 description，其余字段必须原样保留。
	status, updated, raw := adminReq(t, srv.URL, http.MethodPut, "/mcp/control/skills/"+id,
		`{"description":"new desc"}`)
	if status != http.StatusOK {
		t.Fatalf("update skill status=%d body=%s", status, raw)
	}
	if updated["id"] != id || updated["name"] != "skill-x" || updated["description"] != "new desc" {
		t.Fatalf("updated skill identity wrong: %s", raw)
	}
	if updated["entry"] != "cmd://run" || updated["enabled"] != true {
		t.Fatalf("partial update wiped entry/enabled: %s", raw)
	}
	tools, _ := updated["tools"].([]any)
	if len(tools) != 1 || tools[0] != "t1" {
		t.Fatalf("tools not preserved: %s", raw)
	}
	manifest, _ := updated["manifest"].(map[string]any)
	if manifest["k"] != "v" {
		t.Fatalf("manifest not preserved: %s", raw)
	}

	// 显式 enabled=false 也能局部更新。
	status, updated, raw = adminReq(t, srv.URL, http.MethodPut, "/mcp/control/skills/"+id,
		`{"enabled":false}`)
	if status != http.StatusOK || updated["enabled"] != false {
		t.Fatalf("disable skill status=%d body=%s", status, raw)
	}

	status, _, _ = adminReq(t, srv.URL, http.MethodPut, "/mcp/control/skills/"+id, `{"name":""}`)
	if status != http.StatusBadRequest {
		t.Fatalf("empty name status=%d, want 400", status)
	}
	status, _, _ = adminReq(t, srv.URL, http.MethodPut, "/mcp/control/skills/skill_nope", `{"description":"x"}`)
	if status != http.StatusNotFound {
		t.Fatalf("unknown id status=%d, want 404", status)
	}
}

// 更新属于管理操作：仅持 mcp.register 的业务 key 不得更新（403）；持 mcp.manage 可更新。
func TestUpdateAgentRequiresManageScope(t *testing.T) {
	g, srv := newTestGateway(t, nil)
	status, created, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/agents",
		`{"name":"agent-scope","description":"d","enabled":true}`)
	if status != http.StatusCreated {
		t.Fatalf("create agent status=%d body=%s", status, raw)
	}
	id, _ := created["id"].(string)

	registerOnly := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeRegister}})
	status, _, _ = keyReq(t, srv.URL, http.MethodPut, "/mcp/control/agents/"+id, registerOnly, `{"description":"nope"}`)
	if status != http.StatusForbidden {
		t.Fatalf("register-only PUT status=%d, want 403", status)
	}

	manage := issueKey(t, g, KeySpec{TenantID: "default", Scopes: []string{ScopeManage}})
	status, _, raw = keyReq(t, srv.URL, http.MethodPut, "/mcp/control/agents/"+id, manage, `{"description":"ok"}`)
	if status != http.StatusOK {
		t.Fatalf("manage PUT status=%d body=%s", status, raw)
	}
}

// 更新响应面必须与读响应面同口径脱敏：PUT 回显的既有原文不得泄漏 PII。
func TestUpdateAgentSkillResponseMasked(t *testing.T) {
	const pii = "putprobe" + "@" + "example.com"
	_, srv := newTestGateway(t, nil)
	status, created, raw := adminReq(t, srv.URL, http.MethodPost, "/mcp/control/agents",
		`{"name":"mask-agent","description":"old","system_prompt":"sys `+pii+`","enabled":true}`)
	if status != http.StatusCreated {
		t.Fatalf("create agent status=%d body=%s", status, raw)
	}
	agentID, _ := created["id"].(string)
	status, _, raw = adminReq(t, srv.URL, http.MethodPut, "/mcp/control/agents/"+agentID,
		`{"description":"new desc"}`)
	if status != http.StatusOK {
		t.Fatalf("update agent status=%d body=%s", status, raw)
	}
	if strings.Contains(raw, pii) {
		t.Fatalf("PUT /agents response leaked preserved PII: %s", raw)
	}

	status, created, raw = adminReq(t, srv.URL, http.MethodPost, "/mcp/control/skills",
		`{"name":"mask-skill","description":"desc","manifest":{"note":"`+pii+`"},"enabled":true}`)
	if status != http.StatusCreated {
		t.Fatalf("create skill status=%d body=%s", status, raw)
	}
	skillID, _ := created["id"].(string)
	status, _, raw = adminReq(t, srv.URL, http.MethodPut, "/mcp/control/skills/"+skillID,
		`{"entry":"cmd://x"}`)
	if status != http.StatusOK {
		t.Fatalf("update skill status=%d body=%s", status, raw)
	}
	if strings.Contains(raw, pii) {
		t.Fatalf("PUT /skills response leaked preserved PII: %s", raw)
	}
}

// patch 字段集合配平门（与 toolPatch/adapterPatch 同款）：
// Agent/Skill 的每个可写字段都必须能通过 PUT 更新，服务端字段不得暴露。
func TestAgentSkillPatchFieldCoverage(t *testing.T) {
	assertPatch := func(name string, patchType reflect.Type, writable, forbidden []string) {
		t.Helper()
		supported := map[string]bool{}
		for i := 0; i < patchType.NumField(); i++ {
			tag := patchType.Field(i).Tag.Get("json")
			tagName := strings.Split(tag, ",")[0]
			if tagName == "" || tagName == "-" {
				continue
			}
			supported[tagName] = true
		}
		for _, want := range writable {
			if !supported[want] {
				t.Errorf("%s is missing writable field %q ⇒ it can never be updated", name, want)
			}
		}
		for _, bad := range forbidden {
			if supported[bad] {
				t.Errorf("%s must not expose server-owned field %q", name, bad)
			}
		}
	}
	assertPatch("agentPatch", reflect.TypeOf(agentPatch{}),
		[]string{"name", "description", "system_prompt", "model", "allowed_tools", "key_ids", "enabled"},
		[]string{"id", "tenant_id", "created_at", "updated_at"})
	assertPatch("skillPatch", reflect.TypeOf(skillPatch{}),
		[]string{"name", "description", "manifest", "tools", "entry", "enabled"},
		[]string{"id", "tenant_id", "created_at", "updated_at"})
}
