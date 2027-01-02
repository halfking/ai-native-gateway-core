package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/kaixuan/llm-gateway-go/internal/httpx"
)

// ── 适配器批量启停（2027-W01 R3 续片） ────────────────────────────────────
//
// 缺口（inventory §2）：批量健康检查已有，批量启停仍缺 ⇒ 运维启用/停用一批
// 适配器只能逐个 PUT /adapters/{name}。
//
// 契约与 handleAdapterHealthCheckBatch 同形：
//   - POST /adapters/state/batch，需 mcp.manage（c.scoped(ScopeManage, …)）；
//   - 请求 {"names":[...],"enabled":true|false}，DisallowUnknownFields + 64 KiB
//     读取上限（与批量健康检查同款，超出即解码失败 400）；
//   - names 去重、去空白、非空、最多 20 个；
//   - enabled 用 *bool：**缺省必须 400**（值类型会把缺失当成 false ⇒ 静默
//     关闭整批适配器）；
//   - 逐项部分成功，整体 200，results 顺序与去重后的 names 一致；
//   - 只改 Enabled 与 UpdatedAt（保留 Name/TenantID/CreatedAt/AuthSecret），
//     成功写回后 invalidateToolCache；已是目标状态按幂等成功（changed=false，
//     不写库、不记审计）。
//
// 逐项判据（与 PUT /adapters/{name} 同口径，但不能直接复用
// controlOwnerOK——它自己写 403 响应，不能出现在循环里）：
//   - 共享回退：GetAdapterEntry 会回退到 storeKey("", name)；非 admin 业务 key
//     取到别人的共享适配器时由 owner 判据挡成 tenant_mismatch；
//   - archived / managed 在 PutAdapter 之前判成 conflict（避免只拿到裸
//     ErrConflict 或被误报成 500）。
const maxAdapterBatchState = 20

type adapterBatchStateRequest struct {
	Names   []string `json:"names"`
	Enabled *bool    `json:"enabled"`
}

type adapterBatchStateResult struct {
	Name      string `json:"name"`
	OK        bool   `json:"ok"`
	Enabled   *bool  `json:"enabled,omitempty"`
	Changed   bool   `json:"changed"`
	Error     string `json:"error,omitempty"`
	ErrorKind string `json:"error_kind,omitempty"`
}

type adapterBatchStateResponse struct {
	Total     int                       `json:"total"`
	Succeeded int                       `json:"succeeded"`
	Changed   int                       `json:"changed"`
	Failed    int                       `json:"failed"`
	Results   []adapterBatchStateResult `json:"results"`
}

// handleAdapterBatchState 批量启用/停用已登记适配器。
func (c *ControlPlane) handleAdapterBatchState(w http.ResponseWriter, r *http.Request) {
	var req adapterBatchStateRequest
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<16))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{
			"error": "invalid request body: only names and enabled are allowed",
		})
		return
	}
	// ★ enabled 必须是显式 bool：缺失/null 一律 400。值类型会让缺省请求变成
	// enabled=false ⇒ 把整批适配器静默停用。
	if req.Enabled == nil {
		_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{
			"error": "enabled is required (true or false)",
		})
		return
	}
	if len(req.Names) == 0 {
		_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{
			"error": "names must be a non-empty list",
		})
		return
	}
	seen := make(map[string]struct{}, len(req.Names))
	unique := make([]string, 0, len(req.Names))
	for _, raw := range req.Names {
		name := strings.TrimSpace(raw)
		if name == "" {
			_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{
				"error": "adapter name must not be empty",
			})
			return
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		unique = append(unique, name)
	}
	if len(unique) > maxAdapterBatchState {
		_ = httpx.WriteJSON(w, http.StatusBadRequest, "application/json", map[string]any{
			"error": fmt.Sprintf("batch size %d exceeds maximum %d", len(unique), maxAdapterBatchState),
			"max":   maxAdapterBatchState,
		})
		return
	}

	tenant := c.tenantOf(r)
	id := controlIdentity(r)
	target := *req.Enabled
	results := make([]adapterBatchStateResult, 0, len(unique))
	succeeded, changed := 0, 0
	for _, name := range unique {
		res := c.setAdapterEnabledForBatch(r.Context(), id, tenant, name, target)
		if res.OK {
			succeeded++
		}
		if res.Changed {
			changed++
		}
		results = append(results, res)
	}
	_ = httpx.WriteJSON(w, http.StatusOK, "application/json", adapterBatchStateResponse{
		Total:     len(results),
		Succeeded: succeeded,
		Changed:   changed,
		Failed:    len(results) - succeeded,
		Results:   results,
	})
}

// setAdapterEnabledForBatch 处理单个适配器；不写 HTTP 响应，失败通过 result 返回。
func (c *ControlPlane) setAdapterEnabledForBatch(ctx context.Context, id *Identity, tenant, name string, target bool) adapterBatchStateResult {
	res := adapterBatchStateResult{Name: name}
	fail := func(kind, msg string) adapterBatchStateResult {
		res.OK = false
		res.ErrorKind = kind
		res.Error = msg
		return res
	}
	entry, err := c.gateway.store.GetAdapterEntry(ctx, tenant, name, true)
	if err != nil {
		return fail("internal", err.Error())
	}
	if entry == nil {
		return fail("not_found", "adapter not found")
	}
	existing := entry.Adapter
	// 与 controlOwnerOK 同判据，但逐项返回结果（不写整条 403 响应）。
	if id != nil && !id.Admin && existing.TenantID != id.TenantID {
		// 越权尝试必须留痕（与 writeTenantMismatch 同口径：AuditKindAuthz /
		// OutcomeDenied / tenant_mismatch），否则业务 key 的跨租户批量改写尝试
		// 在审计环里完全静默。
		c.gateway.audit.Record(auditEventForIdentity(id, AuditEvent{
			Kind:     AuditKindAuthz,
			Outcome:  OutcomeDenied,
			TenantID: tenant,
			Adapter:  name,
			Reason:   "tenant_mismatch",
			Detail: map[string]any{
				"requested_tenant": tenant,
				"owner_tenant":     existing.TenantID,
			},
		}))
		return fail("tenant_mismatch", "forbidden")
	}
	if entry.Archived {
		return fail("conflict", "adapter is archived; restore it before updating")
	}
	if existing.managed {
		return fail("conflict", "managed connection")
	}
	if existing.Enabled == target {
		enabled := target
		res.OK = true
		res.Enabled = &enabled
		return res
	}
	merged := existing
	merged.Name = name
	merged.TenantID = existing.TenantID
	merged.CreatedAt = existing.CreatedAt
	merged.Enabled = target
	merged.UpdatedAt = c.gateway.now()
	if err := validateAdapterPolicy(merged); err != nil {
		return fail("invalid", err.Error())
	}
	if err := c.gateway.store.PutAdapter(ctx, merged); err != nil {
		if errors.Is(err, ErrConflict) {
			return fail("conflict", err.Error())
		}
		return fail("internal", err.Error())
	}
	c.gateway.invalidateToolCache(name)
	reason := "adapter_disabled"
	if target {
		reason = "adapter_enabled"
	}
	c.gateway.audit.Record(auditEventForIdentity(id, AuditEvent{
		Kind:     AuditKindAdmin,
		Outcome:  OutcomeAllowed,
		TenantID: existing.TenantID,
		Adapter:  name,
		Reason:   reason,
	}))
	enabled := target
	res.OK = true
	res.Enabled = &enabled
	res.Changed = true
	return res
}
