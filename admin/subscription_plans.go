package admin

import (
	"context"
	"encoding/json"
	"fmt"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// subscription_plans.go —— 套餐产品管理端点（2026-12-06）
//
// 路由（super_admin only）：
//
//	GET    /api/admin/subscription-plans           列出所有套餐
//	GET    /api/admin/subscription-plans/{id}      获取单个套餐详情
//	POST   /api/admin/subscription-plans           创建新套餐
//	PATCH  /api/admin/subscription-plans/{id}      更新套餐
//	DELETE /api/admin/subscription-plans/{id}      删除套餐（软删除，设为 inactive）
//
// 租户订阅套餐：
//
//	POST   /api/admin/tenants/{tenant_id}/subscribe    租户订阅套餐
//	GET    /api/admin/tenants/{tenant_id}/subscription 获取租户当前订阅

// SubscriptionPlan 套餐产品
type SubscriptionPlan struct {
	ID               int64                  `json:"id"`
	PlanCode         string                 `json:"plan_code"`
	PlanType         string                 `json:"plan_type"` // tokenplan | api
	DisplayName      map[string]string      `json:"display_name"`
	Description      map[string]string      `json:"description,omitempty"`
	Features         []string               `json:"features,omitempty"`
	BillingMode      string                 `json:"billing_mode"` // pay_as_you_go | token_plan | booster_pack
	BasePriceCents   int64                  `json:"base_price_cents"`
	Currency         string                 `json:"currency"`
	MonthlyQuota     *int64                 `json:"monthly_quota,omitempty"`
	OverageRateCents *int64                 `json:"overage_rate_cents,omitempty"`
	WindowQuotas     map[string]interface{} `json:"window_quotas,omitempty"`
	IsActive         bool                   `json:"is_active"`
	IsFeatured       bool                   `json:"is_featured"`
	DisplayOrder     int                    `json:"display_order"`
	CreatedAt        time.Time              `json:"created_at"`
	UpdatedAt        time.Time              `json:"updated_at"`
}

// CreatePlanRequest 创建套餐请求
type CreatePlanRequest struct {
	PlanCode         string                 `json:"plan_code"`
	PlanType         string                 `json:"plan_type"`
	DisplayName      map[string]string      `json:"display_name"`
	Description      map[string]string      `json:"description,omitempty"`
	Features         []string               `json:"features,omitempty"`
	BillingMode      string                 `json:"billing_mode"`
	BasePriceCents   int64                  `json:"base_price_cents"`
	Currency         string                 `json:"currency"`
	MonthlyQuota     *int64                 `json:"monthly_quota,omitempty"`
	OverageRateCents *int64                 `json:"overage_rate_cents,omitempty"`
	WindowQuotas     map[string]interface{} `json:"window_quotas,omitempty"`
	IsActive         *bool                  `json:"is_active,omitempty"`
	IsFeatured       *bool                  `json:"is_featured,omitempty"`
	DisplayOrder     *int                   `json:"display_order,omitempty"`
}

// UpdatePlanRequest 更新套餐请求
type UpdatePlanRequest struct {
	DisplayName      map[string]string      `json:"display_name,omitempty"`
	Description      map[string]string      `json:"description,omitempty"`
	Features         []string               `json:"features,omitempty"`
	BasePriceCents   *int64                 `json:"base_price_cents,omitempty"`
	MonthlyQuota     *int64                 `json:"monthly_quota,omitempty"`
	OverageRateCents *int64                 `json:"overage_rate_cents,omitempty"`
	WindowQuotas     map[string]interface{} `json:"window_quotas,omitempty"`
	IsActive         *bool                  `json:"is_active,omitempty"`
	IsFeatured       *bool                  `json:"is_featured,omitempty"`
	DisplayOrder     *int                   `json:"display_order,omitempty"`
}

// SubscribeRequest 租户订阅套餐请求
type SubscribeRequest struct {
	PlanID    int64          `json:"plan_id"`
	StartAt   *time.Time     `json:"start_at,omitempty"`  // 默认立即生效
	ExpireAt  *time.Time     `json:"expire_at,omitempty"` // NULL = 永久有效
	Overrides *PlanOverrides `json:"overrides,omitempty"` // 覆盖套餐默认值（可选）
}

// PlanOverrides 套餐配置覆盖（允许客户在标准套餐基础上微调）
type PlanOverrides struct {
	MonthlyQuota     *int64                 `json:"monthly_quota,omitempty"`
	OverageRateCents *int64                 `json:"overage_rate_cents,omitempty"`
	WindowQuotas     map[string]interface{} `json:"window_quotas,omitempty"`
}

// TenantSubscription 租户订阅信息
type TenantSubscription struct {
	TenantID        string                 `json:"tenant_id"`
	Plan            *SubscriptionPlan      `json:"plan"`
	PlanStartedAt   time.Time              `json:"plan_started_at"`
	PlanExpiresAt   *time.Time             `json:"plan_expires_at,omitempty"`
	EffectiveConfig map[string]interface{} `json:"effective_config"` // 实际生效的配置（套餐默认值 + 覆盖值）
	BillingConfigID int64                  `json:"billing_config_id"`
}

// subscriptionPlanAccessDecision —— 判定本次请求在「套餐目录」上的权限。
//
// 为什么不写在 handler 里直接判：原先的内联判定
// （`auth.Role != "super_admin" && auth.Role != "admin_key"` ⇒ 403）
// **即使把中间件换成 h.admin 也仍然会 403** —— 中间件只是「能不能进 handler」，
// handler 自己还有第二道闸 ⇒ 只改中间件是**无效改动**（2026-12-08 实测纠正）。
//
// 语义（2026-12-08，owner 已拍板：**tenant_admin 只读**）：
// super_admin / admin_key ⇒ 全权（读写）
// tenant_admin ⇒ **只读**套餐目录；必须带租户绑定
// 其它角色 ⇒ 403
// 返回 (allowed, status, message)；allowed=true 时 status/message 无意义。
func subscriptionPlanAccessDecision(auth *AuthContext, method string) (bool, int, string) {
	if auth == nil {
		return false, http.StatusUnauthorized, "authentication required"
	}
	switch auth.Role {
	case "super_admin", "admin_key":
		return true, 0, ""
	case "tenant_admin":
		if auth.TenantID == "" {
			// 没有租户绑定 ⇒ 无法安全隔离 ⇒ 拒绝（与 model-integrity / format-anomaly 同口径）
			return false, http.StatusForbidden, "tenant_admin must have a tenant binding to access subscription-plans"
		}
		if method != http.MethodGet {
			return false, http.StatusForbidden, "tenant_admin has read-only access to subscription-plans"
		}
		return true, 0, ""
	default:
		return false, http.StatusForbidden, "super_admin or tenant_admin role required for this endpoint"
	}
}

// handleSubscriptionPlans 处理套餐列表相关路由
func (h *Handler) handleSubscriptionPlans(w http.ResponseWriter, r *http.Request) {
	if allowed, status, msg := subscriptionPlanAccessDecision(GetAuthContext(r), r.Method); !allowed {
		respPkg.WriteJSONError(w, status, msg, nil)
		return
	}

	// 检查是否有 ID 路径（例如 /api/admin/subscription-plans/123）
	path := strings.TrimPrefix(r.URL.Path, "/api/admin/subscription-plans")
	path = strings.Trim(path, "/")

	if path != "" {
		// 有 ID，处理单个套餐操作
		h.handleSubscriptionPlanDetail(w, r, path)
		return
	}

	// 无 ID，处理列表操作
	switch r.Method {
	case http.MethodGet:
		h.listSubscriptionPlans(w, r)
	case http.MethodPost:
		h.createSubscriptionPlan(w, r)
	default:
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
	}
}

// handleSubscriptionPlanDetail 处理单个套餐的操作
func (h *Handler) handleSubscriptionPlanDetail(w http.ResponseWriter, r *http.Request, idStr string) {
	planID, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid plan ID", nil)
		return
	}

	switch r.Method {
	case http.MethodGet:
		h.getSubscriptionPlan(w, r, planID)
	case http.MethodPatch:
		h.updateSubscriptionPlan(w, r, planID)
	case http.MethodDelete:
		h.deleteSubscriptionPlan(w, r, planID)
	default:
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
	}
}

// getSubscriptionPlan 获取单个套餐详情
func (h *Handler) getSubscriptionPlan(w http.ResponseWriter, r *http.Request, planID int64) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	var p SubscriptionPlan
	var displayNameJSON, descJSON, featuresJSON, windowQuotasJSON []byte

	err := h.policyDB().QueryRow(ctx, `
		SELECT id, plan_code, plan_type, display_name, description, features,
		      billing_mode, base_price_cents, currency, monthly_quota, overage_rate_cents,
		      window_quotas, is_active, is_featured, display_order, created_at, updated_at
		FROM subscription_plans
		WHERE id = $1
	`, planID).Scan(
		&p.ID, &p.PlanCode, &p.PlanType,
		&displayNameJSON, &descJSON, &featuresJSON,
		&p.BillingMode, &p.BasePriceCents, &p.Currency,
		&p.MonthlyQuota, &p.OverageRateCents, &windowQuotasJSON,
		&p.IsActive, &p.IsFeatured, &p.DisplayOrder,
		&p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		// ★ 分类而非「一切 err 都 404」（2026-12-14 12h 审计轮补）：
		// ★ 连接超时／缺表／权限错误原写法一律 404 ⇒ 把运维引向「数据被删了」。
		writeLookupErr(w, "subscription plan not found", err)
		return
	}

	// ★ JSONB 解析错误不再静默吞掉（2026-12-14 12h 审计轮补）：
	// ★ 原写法丢弃 json.Unmarshal 的 error ⇒ 数据列损坏时返回 200 + null 字段。
	if len(displayNameJSON) > 0 {
		if err := json.Unmarshal(displayNameJSON, &p.DisplayName); err != nil {
			respPkg.WriteJSONError(w, http.StatusInternalServerError, "invalid display_name in database", nil)
			return
		}
	}
	if len(descJSON) > 0 {
		if err := json.Unmarshal(descJSON, &p.Description); err != nil {
			respPkg.WriteJSONError(w, http.StatusInternalServerError, "invalid description in database", nil)
			return
		}
	}
	if len(featuresJSON) > 0 {
		if err := json.Unmarshal(featuresJSON, &p.Features); err != nil {
			respPkg.WriteJSONError(w, http.StatusInternalServerError, "invalid features in database", nil)
			return
		}
	}
	if len(windowQuotasJSON) > 0 {
		if err := json.Unmarshal(windowQuotasJSON, &p.WindowQuotas); err != nil {
			respPkg.WriteJSONError(w, http.StatusInternalServerError, "invalid window_quotas in database", nil)
			return
		}
	}

	respPkg.WriteJSON(w, http.StatusOK, p)
}

// updateSubscriptionPlan 更新套餐
func (h *Handler) updateSubscriptionPlan(w http.ResponseWriter, r *http.Request, planID int64) {
	var req UpdatePlanRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalidrequest body", nil)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	// 构建动态更新语句
	updates := []string{}
	args := []interface{}{planID}
	argCount := 1

	if req.DisplayName != nil {
		argCount++
		updates = append(updates, fmt.Sprintf("display_name = $%d::text::jsonb", argCount))
		displayNameJSON, _ := json.Marshal(req.DisplayName)
		args = append(args, string(displayNameJSON))
	}
	if req.Description != nil {
		argCount++
		updates = append(updates, fmt.Sprintf("description = $%d::text::jsonb", argCount))
		descJSON, _ := json.Marshal(req.Description)
		args = append(args, string(descJSON))
	}
	if req.Features != nil {
		argCount++
		updates = append(updates, fmt.Sprintf("features = $%d::text::jsonb", argCount))
		featuresJSON, _ := json.Marshal(req.Features)
		args = append(args, string(featuresJSON))
	}
	if req.BasePriceCents != nil {
		argCount++
		updates = append(updates, fmt.Sprintf("base_price_cents = $%d", argCount))
		args = append(args, *req.BasePriceCents)
	}
	if req.MonthlyQuota != nil {
		argCount++
		updates = append(updates, fmt.Sprintf("monthly_quota = $%d", argCount))
		args = append(args, *req.MonthlyQuota)
	}
	if req.OverageRateCents != nil {
		argCount++
		updates = append(updates, fmt.Sprintf("overage_rate_cents = $%d", argCount))
		args = append(args, *req.OverageRateCents)
	}
	if req.WindowQuotas != nil {
		argCount++
		updates = append(updates, fmt.Sprintf("window_quotas = $%d::text::jsonb", argCount))
		windowQuotasJSON, _ := json.Marshal(req.WindowQuotas)
		args = append(args, string(windowQuotasJSON))
	}
	if req.IsActive != nil {
		argCount++
		updates = append(updates, fmt.Sprintf("is_active = $%d", argCount))
		args = append(args, *req.IsActive)
	}
	if req.IsFeatured != nil {
		argCount++
		updates = append(updates, fmt.Sprintf("is_featured = $%d", argCount))
		args = append(args, *req.IsFeatured)
	}
	if req.DisplayOrder != nil {
		argCount++
		updates = append(updates, fmt.Sprintf("display_order = $%d", argCount))
		args = append(args, *req.DisplayOrder)
	}

	if len(updates) == 0 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "no fields to update", nil)
		return
	}

	updates = append(updates, "updated_at = NOW()")
	// 2026-12-08（12h 审计轮 P1-6）：原为 `SET%s` / `WHEREid = $1`。
	// ★ PostgreSQL 分词器把 `SET` 与 `%s` 之间的空白当作必需分隔，
	//   而 `WHEREid` 被读成**单一标识符**「WHEREid」⇒ 语句在 `=` 处语法错
	//   ⇒ UPDATE 100% 失败 ⇒ 套餐编辑/软删端点全红。
	// ★ 修法：SET 与列名之间补空格、WHERE 与 id 之间补空格。
	query := fmt.Sprintf(`
		UPDATE subscription_plans
		SET %s
		WHERE id = $1
	`, strings.Join(updates, ", "))

	_, err := h.policyDB().Exec(ctx, query, args...)
	if err != nil {
		writeInternalWriteErr(w, "update subscription plan failed", err)
		return
	}

	respPkg.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"id":      planID,
		"message": "subscription plan updated successfully",
	})
}

// deleteSubscriptionPlan 删除（软删除）套餐
func (h *Handler) deleteSubscriptionPlan(w http.ResponseWriter, r *http.Request, planID int64) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	// 2026-12-08（12h 审计轮 P1-6）：原为 `SETis_active` / `WHEREid`，
	// ★ 两者各被 PostgreSQL 读成单一标识符 ⇒ 软删语句 100% 语法错。
	_, err := h.policyDB().Exec(ctx, `
		UPDATE subscription_plans
		SET is_active = false, updated_at = NOW()
		WHERE id = $1
	`, planID)
	if err != nil {
		writeInternalWriteErr(w, "delete subscription plan failed", err)
		return
	}

	respPkg.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"id":      planID,
		"message": "subscription plan deactivated successfully",
	})
}

// listSubscriptionPlans 列出所有套餐
func (h *Handler) listSubscriptionPlans(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	// 查询参数：?type=tokenplan|api&active=true|false
	planType := r.URL.Query().Get("type")
	activeFilter := r.URL.Query().Get("active")

	query := `
		SELECT id, plan_code, plan_type, display_name, description, features,
		       billing_mode, base_price_cents, currency, monthly_quota, overage_rate_cents,
		       window_quotas, is_active, is_featured, display_order, created_at, updated_at
		FROM subscription_plans
		WHERE 1=1
	`
	args := []interface{}{}
	argCount := 0

	if planType != "" {
		argCount++
		query += ` AND plan_type = $` + fmt.Sprintf("$%d", argCount)
		args = append(args, planType)
	}

	if activeFilter != "" {
		argCount++
		query += ` AND is_active = $` + fmt.Sprintf("$%d", argCount)
		args = append(args, activeFilter == "true")
	}

	query += ` ORDER BY display_order, created_at DESC`

	rows, err := h.policyDB().Query(ctx, query, args...)
	if err != nil {
		writeInternalErr(w, "query subscription plans failed", err)
		return
	}
	defer rows.Close()

	plans := []SubscriptionPlan{}
	for rows.Next() {
		var p SubscriptionPlan
		var displayNameJSON, descJSON, featuresJSON, windowQuotasJSON []byte

		if err := rows.Scan(
			&p.ID, &p.PlanCode, &p.PlanType,
			&displayNameJSON, &descJSON, &featuresJSON,
			&p.BillingMode, &p.BasePriceCents, &p.Currency,
			&p.MonthlyQuota, &p.OverageRateCents, &windowQuotasJSON,
			&p.IsActive, &p.IsFeatured, &p.DisplayOrder,
			&p.CreatedAt, &p.UpdatedAt,
		); err != nil {
			writeInternalErr(w, "scan plan failed", err)
			return
		}

		// 解析 JSONB 字段
		if err := json.Unmarshal(displayNameJSON, &p.DisplayName); err != nil {
			writeInternalErr(w, "parse display_name failed", err)
			return
		}
		// ★ JSONB 解析错误不再静默吞掉（2026-12-14 12h 审计轮补）
		if len(descJSON) > 0 {
			if err := json.Unmarshal(descJSON, &p.Description); err != nil {
				writeInternalErr(w, "parse description failed", err)
				return
			}
		}
		if len(featuresJSON) > 0 {
			if err := json.Unmarshal(featuresJSON, &p.Features); err != nil {
				writeInternalErr(w, "parse features failed", err)
				return
			}
		}
		if len(windowQuotasJSON) > 0 {
			if err := json.Unmarshal(windowQuotasJSON, &p.WindowQuotas); err != nil {
				writeInternalErr(w, "parse window_quotas failed", err)
				return
			}
		}

		plans = append(plans, p)
	}
	// ★ 2026-12-07 L417 轮补：rows 迭代终检（R66 门「每个 rows 循环必须有
	// ★ 终结检查或跳行留痕」★）⇒ 迭代被打断时不再静默返回半截列表。
	if writeAggRowsErr(w, r.Context(), "subscriptionPlans.list", rows.Err()) {
		return
	}

	respPkg.WriteJSON(w, http.StatusOK, plans)
}

// createSubscriptionPlan 创建新套餐
func (h *Handler) createSubscriptionPlan(w http.ResponseWriter, r *http.Request) {
	var req CreatePlanRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid request body", nil)
		return
	}

	// 验证必填字段
	if req.PlanCode == "" || req.PlanType == "" || req.BillingMode == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "plan_code, plan_type and billing_mode are required", nil)
		return
	}

	if req.PlanType != "tokenplan" && req.PlanType != "api" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "plan_type must be 'tokenplan' or 'api'", nil)
		return
	}

	// tokenplan 类型必须有 monthly_quota
	if req.PlanType == "tokenplan" && req.MonthlyQuota == nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "monthly_quota is required for tokenplan type", nil)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	// 转换为 JSONB
	displayNameJSON, _ := json.Marshal(req.DisplayName)
	descJSON, _ := json.Marshal(req.Description)
	featuresJSON, _ := json.Marshal(req.Features)
	windowQuotasJSON, _ := json.Marshal(req.WindowQuotas)

	isActive := true
	if req.IsActive != nil {
		isActive = *req.IsActive
	}
	isFeatured := false
	if req.IsFeatured != nil {
		isFeatured = *req.IsFeatured
	}
	displayOrder := 0
	if req.DisplayOrder != nil {
		displayOrder = *req.DisplayOrder
	}

	var planID int64
	err := h.policyDB().QueryRow(ctx, `
		INSERT INTO subscription_plans (
			plan_code, plan_type, display_name, description, features,
			billing_mode, base_price_cents, currency, monthly_quota, overage_rate_cents,
			window_quotas, is_active, is_featured, display_order
		) VALUES ($1, $2, $3::text::jsonb, $4::text::jsonb, $5::text::jsonb,
		          $6, $7, $8, $9, $10, $11::text::jsonb, $12, $13, $14)
		RETURNING id
	`,
		req.PlanCode, req.PlanType, string(displayNameJSON), string(descJSON), string(featuresJSON),
		req.BillingMode, req.BasePriceCents, req.Currency, req.MonthlyQuota, req.OverageRateCents,
		string(windowQuotasJSON), isActive, isFeatured, displayOrder,
	).Scan(&planID)

	if err != nil {
		writeInternalWriteErr(w, "create subscription plan failed", err)
		return
	}

	respPkg.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"id":      planID,
		"message": "subscription plan created successfully",
	})
}

// handleTenantSubscribe 处理租户订阅套餐
func (h *Handler) handleTenantSubscribe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}

	// 从路径提取 tenant_id
	tenantID := strings.TrimPrefix(r.URL.Path, "/api/admin/tenants/")
	tenantID = strings.TrimSuffix(tenantID, "/subscribe")
	tenantID = strings.Trim(tenantID, "/")
	if tenantID == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "tenant_id is required in path", nil)
		return
	}

	var req SubscribeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid request body", nil)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	// 1. 检查套餐是否存在且有效
	var plan SubscriptionPlan
	var displayNameJSON, windowQuotasJSON []byte
	err := h.policyDB().QueryRow(ctx, `
		SELECT id, plan_code, plan_type, display_name, billing_mode, 
		       base_price_cents, currency, monthly_quota, overage_rate_cents,
		       window_quotas, is_active
		FROM subscription_plans
		WHERE id = $1
	`, req.PlanID).Scan(
		&plan.ID, &plan.PlanCode, &plan.PlanType, &displayNameJSON,
		&plan.BillingMode, &plan.BasePriceCents, &plan.Currency,
		&plan.MonthlyQuota, &plan.OverageRateCents, &windowQuotasJSON, &plan.IsActive,
	)
	if err != nil {
		// ★ 分类而非「一切 err 都 404」（2026-12-14 12h 审计轮补）
		writeLookupErr(w, "subscription plan not found", err)
		return
	}

	if !plan.IsActive {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "subscription plan is not active", nil)
		return
	}

	// ★ JSONB 解析错误不再静默吞掉（2026-12-14 12h 审计轮补）
	if len(displayNameJSON) > 0 {
		if err := json.Unmarshal(displayNameJSON, &plan.DisplayName); err != nil {
			writeInternalErr(w, "parse display_name failed", err)
			return
		}
	}
	if len(windowQuotasJSON) > 0 {
		if err := json.Unmarshal(windowQuotasJSON, &plan.WindowQuotas); err != nil {
			writeInternalErr(w, "parse window_quotas failed", err)
			return
		}
	}

	// 2. 构建 engine_config（套餐默认值 + 用户覆盖值）
	engineConfig := make(map[string]interface{})
	engineConfig["plan_name"] = plan.DisplayName["zh"] // 默认中文名
	if plan.MonthlyQuota != nil {
		monthlyQuota := *plan.MonthlyQuota
		if req.Overrides != nil && req.Overrides.MonthlyQuota != nil {
			monthlyQuota = *req.Overrides.MonthlyQuota
		}
		engineConfig["monthly_quota"] = float64(monthlyQuota)
	}

	engineConfig["base_price"] = float64(plan.BasePriceCents)

	if plan.OverageRateCents != nil {
		overageRate := float64(*plan.OverageRateCents) / 100.0 // 转换为分/单位
		if req.Overrides != nil && req.Overrides.OverageRateCents != nil {
			overageRate = float64(*req.Overrides.OverageRateCents) / 100.0
		}
		engineConfig["overage_rate"] = overageRate
	}

	engineConfig["currency"] = plan.Currency

	// 窗口限额
	windowQuotas := plan.WindowQuotas
	if req.Overrides != nil && req.Overrides.WindowQuotas != nil {
		windowQuotas = req.Overrides.WindowQuotas
	}
	if windowQuotas != nil {
		engineConfig["window_quotas"] = windowQuotas
	}

	engineConfigJSON, _ := json.Marshal(engineConfig)

	// 3. 创建或更新 billing_configs
	startAt := time.Now()
	if req.StartAt != nil {
		startAt = *req.StartAt
	}

	var configID int64
	err = h.policyDB().QueryRow(ctx, `
		INSERT INTO billing_configs (
			tenant_id, billing_mode, engine_config, subscription_plan_id,
			plan_started_at, plan_expires_at, created_at, updated_at
		) VALUES ($1, $2, $3::text::jsonb, $4, $5, $6, NOW(), NOW())
		ON CONFLICT (tenant_id) DO UPDATE SET
			billing_mode = EXCLUDED.billing_mode,
			engine_config = EXCLUDED.engine_config,
			subscription_plan_id = EXCLUDED.subscription_plan_id,
			plan_started_at = EXCLUDED.plan_started_at,
			plan_expires_at = EXCLUDED.plan_expires_at,
			updated_at = NOW()
		RETURNING id
	`,
		tenantID, plan.BillingMode, string(engineConfigJSON), plan.ID,
		startAt, req.ExpireAt,
	).Scan(&configID)

	if err != nil {
		// 2026-12-08 12h 审计补网：此处是 INSERT/UPSERT 写路径，写超时必须
		// 走 writeInternalWriteErr（非可重试语义），用 writeInternalErr
		// 会返回 503 诱导客户端重试一次可能已提交的非幂等订阅写。
		// 同缺陷 a91e707b0c ⑩（3 处）已修，此处是该轮漏网的第 4 处。
		writeInternalWriteErr(w, "create or update billing config failed", err)
		return
	}

	respPkg.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"billing_config_id": configID,
		"plan_id":           plan.ID,
		"plan_code":         plan.PlanCode,
		"started_at":        startAt,
		"expires_at":        req.ExpireAt,
		"message":           "subscription activated successfully",
	})
}

// handleTenantSubscription 获取租户当前订阅
func (h *Handler) handleTenantSubscription(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}

	// 从路径提取 tenant_id
	tenantID := strings.TrimPrefix(r.URL.Path, "/api/admin/tenants/")
	tenantID = strings.TrimSuffix(tenantID, "/subscription")
	tenantID = strings.Trim(tenantID, "/")
	if tenantID == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "tenant_id is required in path", nil)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	var sub TenantSubscription
	var planID *int64
	var displayNameJSON, engineConfigJSON []byte

	err := h.policyDB().QueryRow(ctx, `
		SELECT bc.id, bc.tenant_id, bc.subscription_plan_id, 
		       bc.plan_started_at, bc.plan_expires_at, bc.engine_config,
		       sp.id, sp.plan_code, sp.plan_type, sp.display_name, sp.billing_mode
		FROM billing_configs bc
		LEFT JOIN subscription_plans sp ON sp.id = bc.subscription_plan_id
		WHERE bc.tenant_id = $1
	`, tenantID).Scan(
		&sub.BillingConfigID, &sub.TenantID, &planID,
		&sub.PlanStartedAt, &sub.PlanExpiresAt, &engineConfigJSON,
		&planID, // 重复扫描用于判断 JOIN 是否成功
	)

	if err != nil {
		// ★ 分类而非「一切 err 都 404」（2026-12-14 12h 审计轮补）
		writeLookupErr(w, "no active subscription found", err)
		return
	}

	// 如果有关联套餐，填充套餐信息
	if planID != nil {
		sub.Plan = &SubscriptionPlan{}
		h.policyDB().QueryRow(ctx, `
			SELECT id, plan_code, plan_type, display_name, billing_mode
			FROM subscription_plans WHERE id = $1
		`, planID).Scan(
			&sub.Plan.ID, &sub.Plan.PlanCode, &sub.Plan.PlanType,
			&displayNameJSON, &sub.Plan.BillingMode,
		)
		// ★ JSONB 解析错误不再静默吞掉（2026-12-14 12h 审计轮补）
		if len(displayNameJSON) > 0 {
			if err := json.Unmarshal(displayNameJSON, &sub.Plan.DisplayName); err != nil {
				writeInternalErr(w, "parse display_name failed", err)
				return
			}
		}
	}

	if len(engineConfigJSON) > 0 {
		if err := json.Unmarshal(engineConfigJSON, &sub.EffectiveConfig); err != nil {
			writeInternalErr(w, "parse engine_config failed", err)
			return
		}
	}

	respPkg.WriteJSON(w, http.StatusOK, sub)
}
