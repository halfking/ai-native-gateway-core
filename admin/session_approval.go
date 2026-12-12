package admin

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/kaixuan/llm-gateway-go/domains/sessionaudit" //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/internal/jsonbody"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
)

// ApprovalListRequest 审批列表请求
type ApprovalListRequest struct {
	TenantID string `json:"tenant_id"`
	Status   string `json:"status"` // pending/approved/rejected/timeout
	Limit    int    `json:"limit"`
	Offset   int    `json:"offset"`
}

// ApprovalListResponse 审批列表响应
type ApprovalListResponse struct {
	Approvals []*ApprovalItem `json:"approvals"`
	Total     int             `json:"total"`
	Limit     int             `json:"limit"`
	Offset    int             `json:"offset"`
}

// ApprovalItem 审批项（API 响应）
type ApprovalItem struct {
	ID           string                     `json:"id"`
	SessionID    string                     `json:"session_id"`
	TenantID     string                     `json:"tenant_id"`
	Status       string                     `json:"status"`
	DetectResult *sessionaudit.DetectResult `json:"detect_result"`
	ClientInfo   *sessionaudit.ClientInfo   `json:"client_info,omitempty"`
	ApprovedBy   string                     `json:"approved_by,omitempty"`
	ApprovedAt   *time.Time                 `json:"approved_at,omitempty"`
	Reason       string                     `json:"reason,omitempty"`
	CreatedAt    time.Time                  `json:"created_at"`
	ExpiresAt    time.Time                  `json:"expires_at"`
	TimeLeft     string                     `json:"time_left"` // 剩余时间（人类可读）
}

// ApprovalActionRequest 审批操作请求
type ApprovalActionRequest struct {
	Reason string `json:"reason"`
}

// ApprovalActionResponse 审批操作响应
type ApprovalActionResponse struct {
	Success    bool   `json:"success"`
	ApprovalID string `json:"approval_id"`
	Status     string `json:"status"`
	Message    string `json:"message"`
}

// ApprovalStatusResponse 审批状态响应（客户端轮询）
type ApprovalStatusResponse struct {
	ApprovalID string `json:"approval_id"`
	Status     string `json:"status"`
	Reason     string `json:"reason,omitempty"`
	TimeLeft   string `json:"time_left,omitempty"`
}

// handleApprovalList 查询待审批列表
//
// GET /api/admin/session-approvals?status=pending&limit=50&offset=0
func (h *Handler) handleApprovalList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}

	// 解析查询参数
	query := r.URL.Query()
	req := &ApprovalListRequest{
		TenantID: query.Get("tenant_id"),
		Status:   query.Get("status"),
		Limit:    50,
		Offset:   0,
	}

	if req.Status == "" {
		req.Status = "pending" // 默认查询待审批
	}

	if limitStr := query.Get("limit"); limitStr != "" {
		if limit, err := strconv.Atoi(limitStr); err == nil && limit > 0 && limit <= 200 {
			req.Limit = limit
		}
	}

	if offsetStr := query.Get("offset"); offsetStr != "" {
		if offset, err := strconv.Atoi(offsetStr); err == nil && offset >= 0 {
			req.Offset = offset
		}
	}

	// 租户隔离：admin 调用方的 tenant 必须与请求参数 tenant_id 一致，
	// 否则拒绝（防止 tenant_admin 跨租户窥探）。
	// super_admin / admin_key 可查任意 tenant；tenant_admin 锁定自己。
	callerTenant := GetTenantID(r)
	isSuper := IsSuperAdminOrLegacy(r)
	if !isSuper && req.TenantID != "" && req.TenantID != callerTenant {
		respPkg.WriteJSONError(w, http.StatusForbidden, "cross-tenant access denied", nil)
		return
	}
	// tenant_admin 的 ?tenant_id= 缺失 → 锁定自己 tenant
	if !isSuper && req.TenantID == "" {
		req.TenantID = callerTenant
	}
	// 查询审批记录
	filter := &sessionaudit.ApprovalFilter{
		TenantID: req.TenantID,
		Status:   sessionaudit.ApprovalStatus(req.Status),
		Limit:    req.Limit,
		Offset:   req.Offset,
	}

	records, err := h.approvalMgr.List(r.Context(), filter)
	if err != nil {
		writeInternalErr(w, "list approvals failed", err)
		return
	}

	// 转换为 API 响应格式
	items := make([]*ApprovalItem, 0, len(records))
	for _, rec := range records {
		item := &ApprovalItem{
			ID:           rec.ID,
			SessionID:    rec.SessionID,
			TenantID:     rec.TenantID,
			Status:       string(rec.Status),
			DetectResult: rec.DetectResult,
			ApprovedBy:   rec.ApprovedBy,
			ApprovedAt:   rec.ApprovedAt,
			Reason:       rec.Reason,
			CreatedAt:    rec.CreatedAt,
			ExpiresAt:    rec.ExpiresAt,
		}

		// 提取客户端信息
		if rec.Snapshot != nil {
			item.ClientInfo = &rec.Snapshot.ClientInfo
		}

		// 计算剩余时间
		if rec.Status == sessionaudit.ApprovalPending {
			timeLeft := time.Until(rec.ExpiresAt)
			if timeLeft > 0 {
				item.TimeLeft = formatDurationCN(timeLeft)
			} else {
				item.TimeLeft = "已超时"
			}
		}

		items = append(items, item)
	}
	respPkg.WriteJSON(w, http.StatusOK, &ApprovalListResponse{
		Approvals: items,
		Total:     len(items), // 简化实现，未查询总数
		Limit:     req.Limit,
		Offset:    req.Offset,
	})
}

// handleApprovalGet 获取单个审批记录
//
// GET /api/admin/session-approvals/:id
//
// 租户隔离：admin 调用方的 tenant 必须等于行 tenant，否则 403。
func (h *Handler) handleApprovalGet(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}

	approvalID := extractPathParam(r.URL.Path, "/api/admin/session-approvals/")
	if approvalID == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "missing approval_id", nil)
		return
	}

	// super_admin 传空 tenant → 跨租户查询；其他角色锁自己 tenant
	record, err := h.approvalMgr.GetForTenant(r.Context(), approvalID, ApprovalCallerTenantID(r))
	if err != nil {
		status := http.StatusNotFound
		switch {
		case errors.Is(err, sessionaudit.ErrTenantMismatch):
			status = http.StatusForbidden
		case errors.Is(err, sessionaudit.ErrNotFound):
			status = http.StatusNotFound
		}
		respPkg.WriteJSONError(w, status, fmt.Sprintf("approval not found: %v", err), nil)
		return
	}

	item := &ApprovalItem{
		ID:           record.ID,
		SessionID:    record.SessionID,
		TenantID:     record.TenantID,
		Status:       string(record.Status),
		DetectResult: record.DetectResult,
		ApprovedBy:   record.ApprovedBy,
		ApprovedAt:   record.ApprovedAt,
		Reason:       record.Reason,
		CreatedAt:    record.CreatedAt,
		ExpiresAt:    record.ExpiresAt,
	}

	if record.Snapshot != nil {
		item.ClientInfo = &record.Snapshot.ClientInfo
	}
	respPkg.WriteJSON(w, http.StatusOK, item)
}

// handleApprovalApprove 批准审批
//
// POST /api/admin/session-approvals/:id/approve
// Body: {"reason": "reviewed and approved"}
func (h *Handler) handleApprovalApprove(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}

	approvalID := extractPathParam(r.URL.Path, "/api/admin/session-approvals/")
	approvalID = extractPathParam(approvalID, "/approve")
	if approvalID == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "missing approval_id", nil)
		return
	}

	// 解析请求体
	var req ApprovalActionRequest
	if err := jsonbody.DecodeRequest(r, &req, jsonbody.MaxRequiredBody, true); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid request body", nil)
		return
	}

	// 获取审批人（从 JWT 或 session）
	approvedBy := extractAdminUser(r)
	if approvedBy == "" {
		approvedBy = "system"
	}

	// 执行批准（带租户校验：调用方 tenant 必须等于行 tenant）
	err := h.approvalMgr.Approve(r.Context(), approvalID, ApprovalCallerTenantID(r), approvedBy, req.Reason)
	if err != nil {
		status := http.StatusInternalServerError
		switch {
		case errors.Is(err, sessionaudit.ErrTenantMismatch):
			status = http.StatusForbidden
		case errors.Is(err, sessionaudit.ErrNotFound):
			status = http.StatusNotFound
		case errors.Is(err, sessionaudit.ErrAlreadyDecided):
			status = http.StatusConflict
		}
		respPkg.WriteJSONError(w, status, fmt.Sprintf("approve failed: %v", err), nil)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, &ApprovalActionResponse{
		Success:    true,
		ApprovalID: approvalID,
		Status:     "approved",
		Message:    "Approval granted successfully",
	})
}

// handleApprovalReject 拒绝审批
//
// POST /api/admin/session-approvals/:id/reject
// Body: {"reason": "violates policy"}
func (h *Handler) handleApprovalReject(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}

	approvalID := extractPathParam(r.URL.Path, "/api/admin/session-approvals/")
	approvalID = extractPathParam(approvalID, "/reject")
	if approvalID == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "missing approval_id", nil)
		return
	}

	// 解析请求体
	var req ApprovalActionRequest
	if err := jsonbody.DecodeRequest(r, &req, jsonbody.MaxRequiredBody, true); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid request body", nil)
		return
	}

	// 获取审批人
	approvedBy := extractAdminUser(r)
	if approvedBy == "" {
		approvedBy = "system"
	}

	// 执行拒绝（带租户校验）
	err := h.approvalMgr.Reject(r.Context(), approvalID, ApprovalCallerTenantID(r), approvedBy, req.Reason)
	if err != nil {
		status := http.StatusInternalServerError
		switch {
		case errors.Is(err, sessionaudit.ErrTenantMismatch):
			status = http.StatusForbidden
		case errors.Is(err, sessionaudit.ErrNotFound):
			status = http.StatusNotFound
		case errors.Is(err, sessionaudit.ErrAlreadyDecided):
			status = http.StatusConflict
		}
		respPkg.WriteJSONError(w, status, fmt.Sprintf("reject failed: %v", err), nil)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, &ApprovalActionResponse{
		Success:    true,
		ApprovalID: approvalID,
		Status:     "rejected",
		Message:    "Approval rejected",
	})
}

// handleApprovalStatus 查询审批状态（客户端轮询接口）
//
// GET /v1/approvals/:id/status
//
// NET-004 fix:
//  1. 不再信 X-Tenant-ID header（任何客户端都能伪造）——租户从 JWT/AuthContext 拿
//  2. 跨租户与"不存在"统一返回 404 + 通用响应体，防枚举
//  3. 无 AuthContext（完全匿名）的请求直接 404（修复前 silent success）
//  4. 错误信息脱敏为 "approval not found"
//
// 安全假设：approval_id 即使不可猜，泄漏一个就足以让外人持续枚举——
// 必须依靠 tenant 隔离 + 错误响应一致性来增加攻击成本。
func (h *Handler) handleApprovalStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}

	approvalID := extractPathParam(r.URL.Path, "/v1/approvals/")
	approvalID = extractPathParam(approvalID, "/status")
	if approvalID == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "missing approval_id", nil)
		return
	}

	// 从 JWT/AuthContext 拿租户，绝不信客户端 header。
	callerTenant := ApprovalCallerTenantID(r)
	if callerTenant == "" || callerTenant == "default" {
		respPkg.
			// 没有任何 auth context —— 视为匿名窥探，统一 404 不暴露信息
			WriteJSONError(w, http.StatusNotFound, "approval not found", nil)
		return
	}

	record, err := h.approvalMgr.GetForTenant(r.Context(), approvalID, callerTenant)
	if err != nil {
		// NET-004 fix: 跨租户、未知 ID、任意错误统一 404 + 通用响应，
		// 防止攻击者通过 403/404 差异 + 错误文本枚举 approval_id。
		// 详细错误保留在服务端 slog。
		slog.Debug("approval status lookup failed", "approval_id", approvalID,
			"caller_tenant", callerTenant, "error", err)
		respPkg.WriteJSONError(w, http.StatusNotFound, "approval not found", nil)
		return
	}

	resp := &ApprovalStatusResponse{
		ApprovalID: record.ID,
		Status:     string(record.Status),
		Reason:     record.Reason,
	}

	if record.Status == sessionaudit.ApprovalPending {
		timeLeft := time.Until(record.ExpiresAt)
		if timeLeft > 0 {
			resp.TimeLeft = formatDuration(timeLeft)
		} else {
			resp.TimeLeft = "已超时"
		}
	}
	respPkg.WriteJSON(w, http.StatusOK, resp)
}

// formatDuration 已被提取到 admin/helpers.go，避免与 session_list.go
// 的同名定义冲突（2026-06-27 audit fix）。

// handleApprovalSubrouter 把 /api/admin/session-approvals/{id}[/{action}]
// 分发到 Get / Approve / Reject handler。
//   - GET    /api/admin/session-approvals/{id}              → handleApprovalGet
//   - POST   /api/admin/session-approvals/{id}/approve     → handleApprovalApprove
//   - POST   /api/admin/session-approvals/{id}/reject      → handleApprovalReject
func (h *Handler) handleApprovalSubrouter(w http.ResponseWriter, r *http.Request) {
	if h.approvalMgr == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "approval manager not configured", nil)
		return
	}
	rest := extractPathParam(r.URL.Path, "/api/admin/session-approvals/")
	if rest == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "missing approval_id", nil)
		return
	}
	switch {
	case r.Method == http.MethodGet && !strings.Contains(rest, "/"):
		h.handleApprovalGet(w, r)
	case strings.HasSuffix(rest, "/approve"):
		h.handleApprovalApprove(w, r)
	case strings.HasSuffix(rest, "/reject"):
		h.handleApprovalReject(w, r)
	default:
		respPkg.WriteJSONError(w, http.StatusNotFound, "unknown action", nil)
	}
}

func extractAdminUser(r *http.Request) string {
	// 从 JWT 或 session 提取管理员用户名。
	// 注：认证由 AdminMiddleware 完成；此函数仅在已认证后回填审计字段。
	if user := r.Header.Get("X-Admin-User"); user != "" {
		return user
	}
	return "admin"
}
