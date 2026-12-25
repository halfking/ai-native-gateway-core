package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
)

// ledger_report.go —— 统一台账与逐层下钻只读端点（2026-12-23）。
//
// 端点：GET /api/admin/ledger/report
//
// 查询参数：
//   - tenant   租户 code（必填；兼容 tenant_id 别名）
//   - org_id   可选：组织作用域（租户 → 组织）
//   - user_id  可选：用户作用域（组织 → 用户；可单独给出，后端按 users.org_id 归属组织）
//   - from/to  时间窗（from 含、to 不含）。接受 RFC3339 或 YYYY-MM-DD（日期按 UTC 日界，
//     to 含当日整天）；缺省 from = 当月 1 日 00:00 UTC，to = 当前 + 1 分钟。
//
// 响应：
//   - summary   期初余额 / 充值 / 消耗 / 调整 / 其他 / 期末余额 + 请求数、token、积分
//   - children  下一层（租户 → 组织列表；组织 → 用户列表；用户 → 空）
//   - requests  该作用域内逐请求明细（模型 / token / 积分 / 费用 / 状态 / API Key）
//   - entries   该作用域内台账流水（当前窗口，最多 200 条）
//
// 对账口径（关键）：
//   期末余额 = 当前钱包余额 − to 之后的流水净额
//   期初余额 = 期末余额 − [from, to) 内流水净额
//   ⇒ 期初 + 充值 + 调整 + 其他 − 消耗 = 期末 恒成立；
//     未被台账追踪的历史余额变动自动归入期初（不伪造流水）。
//
// 作用域流水口径：
//   - tenant: credit_ledger_with_current_month 中 tenant_id=租户，且排除
//     pool IN ('org_wallet','user_wallet')（组织/用户层流水不得重复计入租户台账）
//   - org:    pool='org_wallet' 且 note='org_id:<id>'
//   - user:   pool='user_wallet' 且 note='user_id:<id>'。按组织下钻时只含归属该组织的流水。
//     已离开该组织或钱包存在其他组织及归属不明的流水时，余额不能拆分，返回 null。

type ledgerPeriod struct {
	From string `json:"from"`
	To   string `json:"to"`
}

type ledgerTotals struct {
	OpeningBalance *int64 `json:"opening_balance"`
	TopupTotal     int64  `json:"topup_total"`
	ConsumeTotal   int64  `json:"consume_total"`
	AdjustTotal    int64  `json:"adjust_total"`
	OtherTotal     int64  `json:"other_total"`
	ClosingBalance *int64 `json:"closing_balance"`
	CurrentBalance *int64 `json:"current_balance"`
}

type ledgerSummary struct {
	ledgerTotals
	SubscriptionTotal int64 `json:"subscription_total"`
	RequestCount      int64 `json:"request_count"`
	PromptTokens      int64 `json:"prompt_tokens"`
	CompletionTokens  int64 `json:"completion_tokens"`
	TotalTokens       int64 `json:"total_tokens"`
	CreditsCharged    int64 `json:"credits_charged"`
}

type ledgerChild struct {
	Type string `json:"type"`
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Code string `json:"code,omitempty"`
	ledgerSummary
}

type ledgerRequestRow struct {
	RequestID        string   `json:"request_id"`
	OccurredAt       string   `json:"occurred_at"`
	Model            string   `json:"model"`
	PromptTokens     int64    `json:"prompt_tokens"`
	CompletionTokens int64    `json:"completion_tokens"`
	CacheReadTokens  int64    `json:"cache_read_tokens"`
	CacheWriteTokens int64    `json:"cache_write_tokens"`
	TotalTokens      int64    `json:"total_tokens"`
	CreditsCharged   int64    `json:"credits_charged"`
	CostUSD          *float64 `json:"cost_usd,omitempty"`
	CostAmount       *float64 `json:"cost_amount,omitempty"`
	CostCurrency     string   `json:"cost_currency,omitempty"`
	Status           string   `json:"status"`
	ErrorKind        string   `json:"error_kind"`
	APIKeyID         string   `json:"api_key_id"`
	OwnerUser        string   `json:"owner_user"`
	UserID           int64    `json:"user_id"`
	OrgID            int64    `json:"org_id"`
}

type ledgerEntryRow struct {
	ID           int64           `json:"id"`
	CreatedAt    string          `json:"created_at"`
	EntryType    string          `json:"entry_type"`
	Amount       int64           `json:"amount"`
	BalanceAfter *int64          `json:"balance_after"`
	Pool         string          `json:"pool"`
	RefType      string          `json:"ref_type"`
	RefID        string          `json:"ref_id"`
	Note         string          `json:"note"`
	Detail       json.RawMessage `json:"detail"`
}

type ledgerReportResponse struct {
	Level             string             `json:"level"`
	TenantID          string             `json:"tenant_id"`
	TenantName        string             `json:"tenant_name"`
	OrgID             *int64             `json:"org_id,omitempty"`
	OrgName           string             `json:"org_name,omitempty"`
	UserID            *int64             `json:"user_id,omitempty"`
	Username          string             `json:"username,omitempty"`
	Period            ledgerPeriod       `json:"period"`
	Summary           ledgerSummary      `json:"summary"`
	Children          []ledgerChild      `json:"children"`
	Requests          []ledgerRequestRow `json:"requests"`
	Entries           []ledgerEntryRow   `json:"entries"`
	RequestsTruncated bool               `json:"requests_truncated"`
	EntriesTruncated  bool               `json:"entries_truncated"`
	GeneratedAt       string             `json:"generated_at"`
}

// computeLedgerTotals 按「当前钱包余额 − 未来流水」倒推期末、再倒推开期。
// 纯函数，便于单测钉住恒等式。
func computeLedgerTotals(netWindow, netAfterTo, topupSum, adjustSum, consumeSum, currentBalance int64) ledgerTotals {
	closing := currentBalance - netAfterTo
	opening := closing - netWindow
	return ledgerTotals{
		OpeningBalance: &opening,
		TopupTotal:     topupSum,
		ConsumeTotal:   -consumeSum,
		AdjustTotal:    adjustSum,
		OtherTotal:     netWindow - topupSum - adjustSum - consumeSum,
		ClosingBalance: &closing,
		CurrentBalance: &currentBalance,
	}
}

type ledgerRangeError struct{ msg string }

func (e *ledgerRangeError) Error() string { return e.msg }

func parseLedgerTime(s string, isEnd bool) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return time.Time{}, &ledgerRangeError{"invalid time (expected RFC3339 or YYYY-MM-DD)"}
	}
	if isEnd {
		t = t.AddDate(0, 0, 1)
	}
	return t, nil
}

func parseLedgerRange(fromStr, toStr string, now time.Time) (time.Time, time.Time, error) {
	fromStr = strings.TrimSpace(fromStr)
	toStr = strings.TrimSpace(toStr)
	var from, to time.Time
	var err error
	if fromStr == "" {
		u := now.UTC()
		from = time.Date(u.Year(), u.Month(), 1, 0, 0, 0, 0, time.UTC)
	} else {
		from, err = parseLedgerTime(fromStr, false)
		if err != nil {
			return time.Time{}, time.Time{}, err
		}
	}
	if toStr == "" {
		to = now.UTC().Add(time.Minute)
	} else {
		to, err = parseLedgerTime(toStr, true)
		if err != nil {
			return time.Time{}, time.Time{}, err
		}
	}
	if !to.After(from) {
		return time.Time{}, time.Time{}, &ledgerRangeError{"to must be after from"}
	}
	return from, to, nil
}

// ledgerScopeCarrier 描述当前查询作用域与占位符约定：
// $1 tenant、$2 from、$3 to、$4 scopeID（org 或 user 作用域时存在）。
type ledgerScopeCarrier struct {
	level      string
	tenantID   string
	tenantName string
	orgID      int64
	orgName    string
	userID     int64
	username   string
	scopeID    int64
	insideOrg  bool
}

// Child movements must be scoped to their original organization. Older
// consume entries can be proven by their paired organization debit.
const userEntryOrg = `COALESCE(NULLIF(l.detail->>'org_id',''),CASE
 WHEN l.entry_type='consume' AND l.ref_type='request' THEN (
 SELECT max(substring(o.note FROM '^org_id:([0-9]+)$')) FROM credit_ledger_with_current_month o
 WHERE o.tenant_id=l.tenant_id AND o.ref_type='request' AND o.entry_type='consume'
 AND o.ref_id=l.ref_id AND o.pool='org_wallet') END,'')`

func (s *ledgerScopeCarrier) assigned() string {
	if s.insideOrg {
		return userEntryOrg + " = ($5::bigint)::text"
	}
	return "TRUE"
}

func (s *ledgerScopeCarrier) ledgerWhere() string {
	switch s.level {
	case "org":
		return "tenant_id = $1 AND pool = 'org_wallet' AND note = ('org_id:' || ($4::bigint)::text)"
	case "user":
		return "tenant_id = $1 AND pool = 'user_wallet' AND note = ('user_id:' || ($4::bigint)::text)"
	default:
		return "tenant_id = $1 AND COALESCE(pool, '') NOT IN ('org_wallet', 'user_wallet')"
	}
}

func (s *ledgerScopeCarrier) requestWhere() string {
	base := "f.tenant_id = $1 AND f.occurred_at >= $2 AND f.occurred_at < $3"
	switch s.level {
	case "org":
		return base + " AND " + usageOrg + " = ($4::bigint)::text"
	case "user":
		if s.insideOrg {
			return base + " AND u.id=$4 AND " + usageOrg + "=($5::bigint)::text"
		}
		return base + " AND u.id = $4"
	default:
		return base
	}
}

func (s *ledgerScopeCarrier) args(from, to time.Time) []any {
	if s.insideOrg {
		return []any{s.tenantID, from, to, s.scopeID, s.orgID}
	}
	if s.scopeID > 0 {
		return []any{s.tenantID, from, to, s.scopeID}
	}
	return []any{s.tenantID, from, to}
}

func (h *Handler) handleLedgerReport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	if h == nil || h.policyDB() == nil || isNilDB(h.policyDB()) {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}

	q := r.URL.Query()
	tenant := strings.TrimSpace(q.Get("tenant"))
	if tenant == "" {
		tenant = strings.TrimSpace(q.Get("tenant_id"))
	}
	if tenant == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "tenant is required", nil)
		return
	}

	from, to, rerr := parseLedgerRange(q.Get("from"), q.Get("to"), time.Now())
	if rerr != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, rerr.Error(), nil)
		return
	}

	var orgID, userID int64
	if v := strings.TrimSpace(q.Get("org_id")); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n <= 0 {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid org_id", nil)
			return
		}
		orgID = n
	}
	if v := strings.TrimSpace(q.Get("user_id")); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n <= 0 {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid user_id", nil)
			return
		}
		userID = n
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	db := h.policyDB()

	sc := ledgerScopeCarrier{level: "tenant", tenantID: tenant}
	if err := db.QueryRow(ctx, `SELECT name FROM tenants WHERE code = $1`, tenant).Scan(&sc.tenantName); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			respPkg.WriteJSONError(w, http.StatusNotFound, "tenant not found", nil)
			return
		}
		writeInternalErr(w, "tenant precheck failed", err)
		return
	}

	// 组织 / 用户作用域解析与归属校验。
	var orgNameForUser string
	var formerMember bool
	if orgID > 0 {
		var orgTenant string
		if err := db.QueryRow(ctx, `SELECT name, tenant_id FROM organizations WHERE id = $1`, orgID).Scan(&sc.orgName, &orgTenant); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				respPkg.WriteJSONError(w, http.StatusNotFound, "org not found", nil)
				return
			}
			writeInternalErr(w, "org precheck failed", err)
			return
		}
		if orgTenant != tenant {
			respPkg.WriteJSONError(w, http.StatusNotFound, "org not found in tenant", nil)
			return
		}
		sc.orgID = orgID
		sc.level = "org"
		sc.scopeID = orgID
	}
	if userID > 0 {
		var uTenant string
		var uOrgID int64
		if err := db.QueryRow(ctx, `SELECT username, tenant_id, COALESCE(org_id,0) FROM users WHERE id = $1`, userID).Scan(&sc.username, &uTenant, &uOrgID); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				respPkg.WriteJSONError(w, http.StatusNotFound, "user not found", nil)
				return
			}
			writeInternalErr(w, "user precheck failed", err)
			return
		}
		if uTenant != tenant {
			respPkg.WriteJSONError(w, http.StatusNotFound, "user not found in tenant", nil)
			return
		}
		sc.insideOrg = orgID > 0
		formerMember = sc.insideOrg && uOrgID != orgID
		sc.userID = userID
		sc.level = "user"
		sc.scopeID = userID
		if sc.orgID == 0 && uOrgID > 0 {
			sc.orgID = uOrgID
			var orgTenant string
			if err := db.QueryRow(ctx, `SELECT name, tenant_id FROM organizations WHERE id = $1`, uOrgID).Scan(&orgNameForUser, &orgTenant); err != nil && !errors.Is(err, pgx.ErrNoRows) {
				writeInternalErr(w, "org precheck failed", err)
				return
			}
			sc.orgName = orgNameForUser
		}
	}

	args := sc.args(from, to)

	// ① 作用域台账汇总（窗口净额 / 未来净额 / 充值 / 调整 / 消耗）。
	var agg ledgerAgg
	var subscriptionSum int64
	if err := db.QueryRow(ctx, fmt.Sprintf(`
		SELECT `+ledgerAggregateColumns+`,
			COALESCE(-SUM(amount) FILTER (WHERE created_at >= $2 AND created_at < $3 AND assigned AND NOT wallet AND entry_type = 'consume'), 0)::bigint
		FROM (SELECT DISTINCT ON (id) amount,created_at,entry_type,COALESCE(pool,'')<>'subscription_quota' wallet, %s assigned
		      FROM credit_ledger_with_current_month l
		      WHERE %s AND (%t OR created_at >= $2) ORDER BY id,created_at DESC) posted`, sc.assigned(), sc.ledgerWhere(), sc.insideOrg), args...).Scan(
		&agg.netWindow, &agg.netAfter, &agg.topupSum, &agg.adjustSum, &agg.consumeSum, &agg.outsideOrg, &subscriptionSum); err != nil {
		writeInternalErr(w, "query ledger summary failed", err)
		return
	}

	currentBalance, err := h.ledgerWalletBalance(ctx, db, &sc)
	if err != nil {
		writeInternalErr(w, "query wallet balance failed", err)
		return
	}

	// ② 作用域请求统计。
	// ★ FIX-3：按终态去重（JOIN stats_event_dedup）⇒ 不重复计数迟到终态行。
	reqFrom := "FROM usage_facts f" + usageFactsDedupJoin
	if sc.level != "tenant" {
		reqFrom += usageSubjectJoin
	}
	var reqCount, promptTokens, completionTokens, totalTokens, creditsCharged int64
	if err := db.QueryRow(ctx, fmt.Sprintf(`
		SELECT COUNT(*)::bigint,
		       COALESCE(SUM(f.prompt_tokens), 0)::bigint,
		       COALESCE(SUM(f.completion_tokens), 0)::bigint,
		       COALESCE(SUM(f.total_tokens), 0)::bigint,
		       COALESCE(SUM(f.credits_charged), 0)::bigint
		%s
		WHERE %s`, reqFrom, sc.requestWhere()), args...).Scan(&reqCount, &promptTokens, &completionTokens, &totalTokens, &creditsCharged); err != nil {
		writeInternalErr(w, "query ledger request stats failed", err)
		return
	}

	summary := ledgerSummary{
		ledgerTotals:      agg.totals(currentBalance, formerMember),
		SubscriptionTotal: subscriptionSum,
		RequestCount:      reqCount,
		PromptTokens:      promptTokens,
		CompletionTokens:  completionTokens,
		TotalTokens:       totalTokens,
		CreditsCharged:    creditsCharged,
	}

	// ③ 下一层子节点。
	children := []ledgerChild{}
	switch sc.level {
	case "tenant":
		children, err = h.ledgerOrgChildren(ctx, db, &sc, from, to)
	case "org":
		children, err = h.ledgerUserChildren(ctx, db, &sc, from, to)
	}
	if err != nil {
		writeInternalErr(w, "query ledger children failed", err)
		return
	}

	// ④ 请求明细。
	requests, requestsTruncated, err := h.ledgerRequestRows(ctx, db, &sc, args)
	if err != nil {
		writeInternalErr(w, "query ledger requests failed", err)
		return
	}

	// ⑤ 流水明细（当前窗口）。
	entries, entriesTruncated, err := h.ledgerEntryRows(ctx, db, &sc, args)
	if err != nil {
		writeInternalErr(w, "query ledger entries failed", err)
		return
	}

	if formerMember && reqCount == 0 && len(entries) == 0 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "no activity in this organization", nil)
		return
	}
	if summary.CurrentBalance == nil {
		// Wallet patches also carry global before/after snapshots in detail.
		for i := range entries {
			entries[i].BalanceAfter = nil
			entries[i].Detail = json.RawMessage("{}")
		}
	}
	if !canSeeProviderCosts(GetAuthContext(r)) {
		for i := range requests {
			requests[i].CostAmount = nil
			requests[i].CostUSD = nil
			requests[i].CostCurrency = ""
		}
	}
	resp := ledgerReportResponse{
		Level:             sc.level,
		TenantID:          sc.tenantID,
		TenantName:        sc.tenantName,
		OrgName:           sc.orgName,
		Username:          sc.username,
		Period:            ledgerPeriod{From: from.Format(time.RFC3339), To: to.Format(time.RFC3339)},
		Summary:           summary,
		Children:          children,
		Requests:          requests,
		Entries:           entries,
		RequestsTruncated: requestsTruncated,
		EntriesTruncated:  entriesTruncated,
		GeneratedAt:       time.Now().UTC().Format(time.RFC3339),
	}
	if sc.orgID > 0 {
		v := sc.orgID
		resp.OrgID = &v
	}
	if sc.userID > 0 {
		v := sc.userID
		resp.UserID = &v
	}
	respPkg.WriteJSON(w, http.StatusOK, resp)
}

func (h *Handler) ledgerWalletBalance(ctx context.Context, db orgPolicyDB, sc *ledgerScopeCarrier) (int64, error) {
	var query string
	var arg any
	switch sc.level {
	case "org":
		query = `SELECT COALESCE(balance_credits, 0) FROM org_credit_wallets WHERE org_id = $1`
		arg = sc.orgID
	case "user":
		query = `SELECT COALESCE(balance_credits, 0) FROM user_credit_wallets WHERE user_id = $1`
		arg = sc.userID
	default:
		// ★ 2026-12-24 12h 修订审计 FIX-2（★ P0 ★）：租户级余额改读**权威列**
		//   balance_credits，与数据面闸门逐字对齐（maas/balance_precheck.go:67/204）。
		//
		//   原读 granted_balance + purchased_balance ⇒ 与管理台真实余额背离：
		//   管理端充值（admin/tenant_wallet.go:98）**只写 balance_credits**，
		//   不动 granted/purchased ⇒ 任何一次租户钱包调整后，报表的期初/期末
		//   余额就与管理台展示的余额对不上（两套数并存）。
		query = `SELECT COALESCE(balance_credits, 0) FROM tenant_credit_wallets WHERE tenant_id = $1`
		arg = sc.tenantID
	}
	var bal int64
	if err := db.QueryRow(ctx, query, arg).Scan(&bal); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, nil
		}
		return 0, err
	}
	return bal, nil
}

type ledgerAgg struct {
	netWindow  int64
	netAfter   int64
	topupSum   int64
	adjustSum  int64
	consumeSum int64
	outsideOrg bool
}

func (a ledgerAgg) totals(balance int64, formerMember bool) ledgerTotals {
	t := computeLedgerTotals(a.netWindow, a.netAfter, a.topupSum, a.adjustSum, a.consumeSum, balance)
	if formerMember || a.outsideOrg {
		t.OpeningBalance, t.ClosingBalance, t.CurrentBalance = nil, nil, nil
	}
	return t
}

// A wallet is global to the user. Inspect its full history on an organization
// drilldown, even when a different organization's posting predates the window.
// Only assigned movements enter the net and its categories in either view.
const ledgerAggregateColumns = `
	COALESCE(SUM(amount) FILTER (WHERE assigned AND wallet AND created_at >= $2 AND created_at < $3), 0)::bigint,
	COALESCE(SUM(amount) FILTER (WHERE assigned AND wallet AND created_at >= $3), 0)::bigint,
	COALESCE(SUM(amount) FILTER (WHERE assigned AND wallet AND created_at >= $2 AND created_at < $3 AND entry_type IN ('topup','subscribe')), 0)::bigint,
	COALESCE(SUM(amount) FILTER (WHERE assigned AND wallet AND created_at >= $2 AND created_at < $3 AND entry_type IN ('adjust','refund')), 0)::bigint,
	COALESCE(SUM(amount) FILTER (WHERE assigned AND wallet AND created_at >= $2 AND created_at < $3 AND entry_type = 'consume'), 0)::bigint,
	COALESCE(bool_or(NOT assigned), false)`

func scanLedgerAgg(rows pgx.Rows) (map[int64]ledgerAgg, error) {
	out := map[int64]ledgerAgg{}
	for rows.Next() {
		var note string
		var a ledgerAgg
		if err := rows.Scan(&note, &a.netWindow, &a.netAfter, &a.topupSum, &a.adjustSum, &a.consumeSum, &a.outsideOrg); err != nil {
			return nil, err
		}
		suffix := note
		if i := strings.LastIndex(note, ":"); i >= 0 {
			suffix = note[i+1:]
		}
		id, err := strconv.ParseInt(suffix, 10, 64)
		if err != nil {
			continue
		}
		out[id] = a
	}
	return out, rows.Err()
}

func queryChildLedgerAgg(ctx context.Context, db orgPolicyDB, tenantID, pool, notePrefix string, from, to time.Time, orgID int64) (map[int64]ledgerAgg, error) {
	rows, err := db.Query(ctx, `
		SELECT note,`+ledgerAggregateColumns+`
		FROM (SELECT DISTINCT ON (id) note,amount,entry_type,created_at,TRUE AS wallet,
		           ($6::bigint=0 OR `+userEntryOrg+`=($6::bigint)::text) AS assigned
		      FROM credit_ledger_with_current_month l
		      WHERE tenant_id = $1 AND pool = $4 AND note LIKE $5 AND ($6::bigint<>0 OR created_at >= $2) ORDER BY id,created_at DESC) posted
		GROUP BY note
		HAVING bool_or(assigned AND created_at >= $2 AND created_at < $3) OR $6::bigint=0 OR EXISTS (
		 SELECT 1 FROM users cur WHERE cur.tenant_id=$1 AND cur.org_id=$6 AND posted.note='user_id:'||cur.id)
	`, tenantID, from, to, pool, notePrefix+"%", orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanLedgerAgg(rows)
}

func (h *Handler) ledgerOrgChildren(ctx context.Context, db orgPolicyDB, sc *ledgerScopeCarrier, from, to time.Time) ([]ledgerChild, error) {
	rows, err := db.Query(ctx, `
		SELECT o.id, o.name, o.code, COALESCE(w.balance_credits, 0)
		FROM organizations o
		LEFT JOIN org_credit_wallets w ON w.org_id = o.id
		WHERE o.tenant_id = $1
		ORDER BY o.id
	`, sc.tenantID)
	if err != nil {
		return nil, err
	}
	type orgRow struct {
		id         int64
		name, code string
		balance    int64
	}
	var orgs []orgRow
	for rows.Next() {
		var o orgRow
		if err := rows.Scan(&o.id, &o.name, &o.code, &o.balance); err != nil {
			rows.Close()
			return nil, err
		}
		orgs = append(orgs, o)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	aggs, err := queryChildLedgerAgg(ctx, db, sc.tenantID, "org_wallet", "org_id:", from, to, 0)
	if err != nil {
		return nil, err
	}
	stats, err := queryOrgUsageStats(ctx, db, sc.tenantID, from, to)
	if err != nil {
		return nil, err
	}

	children := make([]ledgerChild, 0, len(orgs))
	for _, o := range orgs {
		a := aggs[o.id]
		st := stats[o.id]
		children = append(children, ledgerChild{
			Type: "org",
			ID:   o.id,
			Name: o.name,
			Code: o.code,
			ledgerSummary: ledgerSummary{
				ledgerTotals:     computeLedgerTotals(a.netWindow, a.netAfter, a.topupSum, a.adjustSum, a.consumeSum, o.balance),
				RequestCount:     st.count,
				PromptTokens:     st.prompt,
				CompletionTokens: st.completion,
				TotalTokens:      st.total,
				CreditsCharged:   st.credits,
			},
		})
	}
	return children, nil
}

func (h *Handler) ledgerUserChildren(ctx context.Context, db orgPolicyDB, sc *ledgerScopeCarrier, from, to time.Time) ([]ledgerChild, error) {
	aggs, err := queryChildLedgerAgg(ctx, db, sc.tenantID, "user_wallet", "user_id:", from, to, sc.orgID)
	if err != nil {
		return nil, err
	}
	stats, err := queryUserUsageStats(ctx, db, sc.tenantID, sc.orgID, from, to)
	if err != nil {
		return nil, err
	}

	ids := make([]int64, 0, len(aggs)+len(stats))
	for id := range aggs {
		ids = append(ids, id)
	}
	for id := range stats {
		ids = append(ids, id)
	}

	rows, err := db.Query(ctx, `
		SELECT u.id, u.username, COALESCE(u.display_name, ''), COALESCE(w.balance_credits, 0), u.org_id IS DISTINCT FROM $2
		FROM users u
		LEFT JOIN user_credit_wallets w ON w.user_id = u.id AND w.tenant_id=u.tenant_id
		WHERE u.tenant_id = $1 AND (u.org_id = $2 OR u.id=ANY($3::bigint[]))
		ORDER BY u.id
	`, sc.tenantID, sc.orgID, ids)
	if err != nil {
		return nil, err
	}
	type userRow struct {
		id                    int64
		username, displayName string
		balance               int64
		formerMember          bool
	}
	var users []userRow
	for rows.Next() {
		var u userRow
		if err := rows.Scan(&u.id, &u.username, &u.displayName, &u.balance, &u.formerMember); err != nil {
			rows.Close()
			return nil, err
		}
		users = append(users, u)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	children := make([]ledgerChild, 0, len(users))
	for _, u := range users {
		a := aggs[u.id]
		st := stats[u.id]
		name := u.username
		if u.displayName != "" {
			name = u.displayName + " (" + u.username + ")"
		}
		children = append(children, ledgerChild{
			Type: "user",
			ID:   u.id,
			Name: name,
			Code: u.username,
			ledgerSummary: ledgerSummary{
				ledgerTotals:     a.totals(u.balance, u.formerMember),
				RequestCount:     st.count,
				PromptTokens:     st.prompt,
				CompletionTokens: st.completion,
				TotalTokens:      st.total,
				CreditsCharged:   st.credits,
			},
		})
	}
	return children, nil
}

type usageStatRow struct {
	count                              int64
	prompt, completion, total, credits int64
}

func queryOrgUsageStats(ctx context.Context, db orgPolicyDB, tenantID string, from, to time.Time) (map[int64]usageStatRow, error) {
	rows, err := db.Query(ctx, `
		SELECT COALESCE(o.id,0),
		       COUNT(*)::bigint,
		       COALESCE(SUM(f.prompt_tokens), 0)::bigint,
		       COALESCE(SUM(f.completion_tokens), 0)::bigint,
		       COALESCE(SUM(f.total_tokens), 0)::bigint,
		       COALESCE(SUM(f.credits_charged), 0)::bigint
		FROM usage_facts f`+usageFactsDedupJoin+usageSubjectJoin+`
		JOIN organizations o ON o.tenant_id=f.tenant_id AND o.id::text=`+usageOrg+`
		WHERE f.tenant_id = $1 AND f.occurred_at >= $2 AND f.occurred_at < $3
		GROUP BY o.id
	`, tenantID, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]usageStatRow{}
	for rows.Next() {
		var id int64
		var st usageStatRow
		if err := rows.Scan(&id, &st.count, &st.prompt, &st.completion, &st.total, &st.credits); err != nil {
			return nil, err
		}
		out[id] = st
	}
	return out, rows.Err()
}

func queryUserUsageStats(ctx context.Context, db orgPolicyDB, tenantID string, orgID int64, from, to time.Time) (map[int64]usageStatRow, error) {
	rows, err := db.Query(ctx, `
		SELECT u.id,
		       COUNT(*)::bigint,
		       COALESCE(SUM(f.prompt_tokens), 0)::bigint,
		       COALESCE(SUM(f.completion_tokens), 0)::bigint,
		       COALESCE(SUM(f.total_tokens), 0)::bigint,
		       COALESCE(SUM(f.credits_charged), 0)::bigint
		FROM usage_facts f`+usageFactsDedupJoin+usageSubjectJoin+`
		WHERE f.tenant_id = $1 AND f.occurred_at >= $2 AND f.occurred_at < $3 AND u.id IS NOT NULL AND `+usageOrg+` = ($4::bigint)::text
		GROUP BY u.id
	`, tenantID, from, to, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]usageStatRow{}
	for rows.Next() {
		var id int64
		var st usageStatRow
		if err := rows.Scan(&id, &st.count, &st.prompt, &st.completion, &st.total, &st.credits); err != nil {
			return nil, err
		}
		out[id] = st
	}
	return out, rows.Err()
}

const ledgerDetailLimit = 200

// capLedgerRows 对明细列表做上限截断并返回是否发生截断（纯函数，便于单测）。
// SQL 侧取 LIMIT+1 用来判断是否还有更多行。
func capLedgerRows[T any](rows []T) ([]T, bool) {
	if len(rows) > ledgerDetailLimit {
		return rows[:ledgerDetailLimit], true
	}
	return rows, false
}

func (h *Handler) ledgerRequestRows(ctx context.Context, db orgPolicyDB, sc *ledgerScopeCarrier, args []any) ([]ledgerRequestRow, bool, error) {
	rows, err := db.Query(ctx, fmt.Sprintf(`
		SELECT f.request_id, f.occurred_at, COALESCE(f.raw_model_name, ''),
		       f.prompt_tokens, f.completion_tokens, f.cache_read_tokens, f.cache_write_tokens, f.total_tokens,
		       f.credits_charged, f.cost_amount::float8, COALESCE(f.cost_currency,''), f.status, COALESCE(f.error_kind, ''),
		       COALESCE(f.api_key_id::text, ''), COALESCE(`+usageOwner+`,''),
		       COALESCE(posting.user_id,u.id,0), COALESCE(o.id, 0)
		FROM usage_facts f`+usageFactsDedupJoin+usageSubjectJoin+`
		LEFT JOIN organizations o ON o.tenant_id=f.tenant_id AND o.id::text=`+usageOrg+`
		WHERE %s
		ORDER BY f.occurred_at DESC, f.request_id ASC
		LIMIT %d`, sc.requestWhere(), ledgerDetailLimit+1), args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	out := []ledgerRequestRow{}
	for rows.Next() {
		var row ledgerRequestRow
		var occurred time.Time
		if err := rows.Scan(&row.RequestID, &occurred, &row.Model,
			&row.PromptTokens, &row.CompletionTokens, &row.CacheReadTokens, &row.CacheWriteTokens, &row.TotalTokens,
			&row.CreditsCharged, &row.CostAmount, &row.CostCurrency, &row.Status, &row.ErrorKind,
			&row.APIKeyID, &row.OwnerUser, &row.UserID, &row.OrgID); err != nil {
			return nil, false, err
		}
		if strings.EqualFold(row.CostCurrency, "USD") {
			row.CostUSD = row.CostAmount
		}
		row.OccurredAt = occurred.Format(time.RFC3339)
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	out, truncated := capLedgerRows(out)
	return out, truncated, nil
}

func (h *Handler) ledgerEntryRows(ctx context.Context, db orgPolicyDB, sc *ledgerScopeCarrier, args []any) ([]ledgerEntryRow, bool, error) {
	rows, err := db.Query(ctx, fmt.Sprintf(`
		SELECT id, entry_type, amount, balance_after, COALESCE(pool, ''),
		       COALESCE(ref_type, ''), COALESCE(ref_id, ''), COALESCE(note, ''), detail, created_at
		FROM (SELECT DISTINCT ON (id) * FROM credit_ledger_with_current_month l
		      WHERE %s AND %s AND created_at >= $2 AND created_at < $3 ORDER BY id,created_at DESC) posted
		ORDER BY created_at DESC, id DESC
		LIMIT %d`, sc.ledgerWhere(), sc.assigned(), ledgerDetailLimit+1), args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	out := []ledgerEntryRow{}
	for rows.Next() {
		var row ledgerEntryRow
		var detail []byte
		var createdAt time.Time
		if err := rows.Scan(&row.ID, &row.EntryType, &row.Amount, &row.BalanceAfter, &row.Pool,
			&row.RefType, &row.RefID, &row.Note, &detail, &createdAt); err != nil {
			return nil, false, err
		}
		row.CreatedAt = createdAt.Format(time.RFC3339)
		if len(detail) == 0 {
			row.Detail = json.RawMessage("{}")
		} else {
			row.Detail = json.RawMessage(detail)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	out, truncated := capLedgerRows(out)
	return out, truncated, nil
}
