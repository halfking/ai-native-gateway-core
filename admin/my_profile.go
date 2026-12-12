package admin

// my_profile.go — 用户自查「综合信息」只读端点（2026-12-02 用户综合信息轮）。
//
// GET /api/my/profile
//
// 诉求（owner 原话要点）：用户综合信息（模型策略 + 额度钱包 + 用量摘要）
// 「用户自己也可以查看，但原则上这些配置不能修改」。
//   - 读面 = 本人一行：user 档（role=user）只读自己的；
//     tenant_admin 读自己那一行（它能改别人是 /users 那条管理面的事）；
//     super_admin 同理。
//   - 写面不存在：本文件没有任何写路径；配置变更仍走
//     /api/users/{id}/model-policies 与 /api/users/{id}/wallet（super_admin 闸）。
//
// 载荷三块：
//   ① wallet     —— user_credit_wallets 行（无行 = 未配置，不造默认值）
//   ② org_wallet —— 所属组织的 org_credit_wallets 行（org_id 为 NULL ⇒ null）
//   ③ model_policies —— user_model_policies 活跃行（deny/allow + canonical_name）
//   ④ usage      —— 近 30 天本人用量摘要（request_metrics owner_user 口径，
//      与 /api/usage/my 同源同谓词；currency_scope 显式披露）

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
)

type myWalletInfo struct {
	BalanceCredits     *int64     `json:"balance_credits"`
	CreditLimitCredits *int64     `json:"credit_limit_credits"`
	CreditPolicy       string     `json:"credit_policy"`
	UpdatedAt          *time.Time `json:"updated_at,omitempty"`
}

type myModelPolicy struct {
	ID            int64     `json:"id"`
	Mode          string    `json:"mode"`
	CanonicalName string    `json:"canonical_name"`
	Reason        string    `json:"reason"`
	UpdatedAt     time.Time `json:"updated_at"`
}

type myUsageSummary struct {
	RequestCount          int     `json:"request_count"`
	TotalCostUSD          float64 `json:"total_cost_usd"`
	TotalPromptTokens     int64   `json:"total_prompt_tokens"`
	TotalCompletionTokens int64   `json:"total_completion_tokens"`
	WindowDays            int     `json:"window_days"`
	CurrencyScope         string  `json:"currency_scope"`
}

type myProfileResponse struct {
	UserID        int             `json:"user_id"`
	Username      string          `json:"username"`
	DisplayName   string          `json:"display_name"`
	TenantID      string          `json:"tenant_id"`
	Role          string          `json:"role"`
	OrgID         *int            `json:"org_id,omitempty"`
	OrgName       string          `json:"org_name,omitempty"`
	Wallet        *myWalletInfo   `json:"wallet"`
	OrgWallet     *myWalletInfo   `json:"org_wallet,omitempty"`
	ModelPolicies []myModelPolicy `json:"model_policies"`
	Usage         myUsageSummary  `json:"usage"`
	ReadOnly      bool            `json:"read_only"`
}

// myProfileDB 是本文件读写路径的窄注入面（orgPolicyDB 同款范式）：
// h.db 是具体 *pgxpool.Pool，单测无法注入 pgxmock ⇒ 开窄口让判据能钉住
// 「查询形状」与「无写路径」。nil ⇒ 生产 h.db。
type myProfileDB interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func (h *Handler) myDB() myProfileDB {
	if h.myProfileDB != nil {
		return h.myProfileDB
	}
	return h.db
}

// handleMyProfile GET /api/my/profile —— 当前认证用户的综合信息只读自查。
func (h *Handler) handleMyProfile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	if RequireUserOrHigher(w, r) {
		return
	}
	auth := GetAuthContext(r)
	if h.myDB() == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	resp := myProfileResponse{
		UserID: auth.UserID, Username: auth.Username,
		DisplayName: auth.Username, TenantID: auth.TenantID, Role: auth.Role,
		ModelPolicies: []myModelPolicy{},
		Usage:         myUsageSummary{WindowDays: 30, CurrencyScope: "USD"},
		ReadOnly:      true,
	}

	// ① 用户行（display_name / org 归属）。查不到 = token 晚于行删除 ⇒ 404。
	var orgID sql.NullInt32
	var displayName string
	if err := h.myDB().QueryRow(ctx, `SELECT display_name, org_id FROM users WHERE id = $1`, auth.UserID).
		Scan(&displayName, &orgID); err != nil {
		respPkg.WriteJSONError(w, http.StatusNotFound, "user not found", nil)
		return
	}
	resp.DisplayName = displayName
	if orgID.Valid {
		v := int(orgID.Int32)
		resp.OrgID = &v
		var orgName string
		if err := h.myDB().QueryRow(ctx, `SELECT name FROM organizations WHERE id = $1`, v).Scan(&orgName); err == nil {
			resp.OrgName = orgName
		}
	}

	// ② 本人钱包（无行 = 未配置 ⇒ null，不造默认值）。
	// Scan 用 sql.Null*（非指针目的地）：列本身可空（credit_limit_credits
	// NULL = 无额度上限），且 pgxmock 的行扫描对「指针目的地」支持不完整
	//（'ptr' not supported）—— Null* 是两条腿都稳的形状。
	var wBal sql.NullInt64
	var wLimit sql.NullInt64
	var wPolicy sql.NullString
	var wUpdated sql.NullTime
	if err := h.myDB().QueryRow(ctx, `
		SELECT balance_credits, credit_limit_credits, credit_policy, updated_at
		FROM user_credit_wallets WHERE user_id = $1
	`, auth.UserID).Scan(&wBal, &wLimit, &wPolicy, &wUpdated); err == nil {
		policy := "warn"
		if wPolicy.Valid && wPolicy.String != "" {
			policy = wPolicy.String
		}
		info := &myWalletInfo{CreditPolicy: policy}
		if wBal.Valid {
			v := wBal.Int64
			info.BalanceCredits = &v
		}
		if wLimit.Valid {
			v := wLimit.Int64
			info.CreditLimitCredits = &v
		}
		if wUpdated.Valid {
			t := wUpdated.Time
			info.UpdatedAt = &t
		}
		resp.Wallet = info
	}

	// ③ 组织钱包（有组织才有）。Scan 形状与本人钱包同款（Null*）。
	if resp.OrgID != nil {
		var oBal sql.NullInt64
		var oLimit sql.NullInt64
		var oPolicy sql.NullString
		var oUpdated sql.NullTime
		if err := h.myDB().QueryRow(ctx, `
			SELECT balance_credits, credit_limit_credits, credit_policy, updated_at
			FROM org_credit_wallets WHERE org_id = $1
		`, *resp.OrgID).Scan(&oBal, &oLimit, &oPolicy, &oUpdated); err == nil {
			policy := "warn"
			if oPolicy.Valid && oPolicy.String != "" {
				policy = oPolicy.String
			}
			info := &myWalletInfo{CreditPolicy: policy}
			if oBal.Valid {
				v := oBal.Int64
				info.BalanceCredits = &v
			}
			if oLimit.Valid {
				v := oLimit.Int64
				info.CreditLimitCredits = &v
			}
			if oUpdated.Valid {
				t := oUpdated.Time
				info.UpdatedAt = &t
			}
			resp.OrgWallet = info
		}
	}

	// ④ 本人模型策略（活跃行；deleted_at IS NULL）。
	rows, err := h.myDB().Query(ctx, `
		SELECT id, mode, canonical_name, COALESCE(reason, ''), updated_at
		FROM user_model_policies
		WHERE user_id = $1 AND deleted_at IS NULL
		ORDER BY id DESC
	`, auth.UserID)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var p myModelPolicy
			if err := rows.Scan(&p.ID, &p.Mode, &p.CanonicalName, &p.Reason, &p.UpdatedAt); err != nil {
				writeInternalErr(w, "read model policies", err)
				return
			}
			resp.ModelPolicies = append(resp.ModelPolicies, p)
		}
		if err := rows.Err(); err != nil {
			writeInternalErr(w, "read model policies", err)
			return
		}
	}

	// ⑤ 近 30 天用量摘要（与 /api/usage/my 同源谓词：tenant + owner_user + USD）。
	query := `
		SELECT COUNT(*), COALESCE(SUM(cost_amount), 0),
		       COALESCE(SUM(prompt_tokens), 0), COALESCE(SUM(completion_tokens), 0)
		FROM request_metrics
		WHERE tenant_id = $1
		  AND owner_user = $2
		  AND cost_currency = 'USD'
		  AND occurred_at >= NOW() - INTERVAL '30 days'`
	_ = h.myDB().QueryRow(ctx, query, auth.TenantID, auth.Username).Scan(
		&resp.Usage.RequestCount, &resp.Usage.TotalCostUSD,
		&resp.Usage.TotalPromptTokens, &resp.Usage.TotalCompletionTokens,
	)

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}
