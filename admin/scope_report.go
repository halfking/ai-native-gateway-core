package admin

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kaixuan/llm-gateway-go/domains/reportrollup"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"github.com/kaixuan/llm-gateway-go/settings"
)

const reportRowLimit = 50000
const reportCellLimit = 1500000

var errReportSize = errors.New("too many report rows or columns, narrow the date range or scope")

type scopeTable struct {
	Columns    []string `json:"columns"`
	Rows       [][]any  `json:"rows"`
	Timezone   string   `json:"timezone"`
	Restricted bool     `json:"restricted,omitempty"`
}

func (h *Handler) handleScopeReport(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	kind, format, metric := q.Get("table"), q.Get("format"), q.Get("metric")
	if metric == "" {
		metric = "requests"
	}
	if !validReport(kind, metric, format) || (q.Has("session") && kind != "requests") ||
		((kind == "reconcile" || kind == "ledger" || kind == "members") && (q.Has("member") || q.Has("resource"))) {
		respPkg.WriteJSONError(w, 400, "invalid report type, metric or format", nil)
		return
	}
	from, to, err := parseUsageStatsRange(q.Get("start"), q.Get("end"), time.Now())
	if err != nil || to.Sub(from) > 366*24*time.Hour+time.Hour || (q.Get("start") == "") != (q.Get("end") == "") {
		respPkg.WriteJSONError(w, 400, "invalid date range (maximum 366 days)", nil)
		return
	}
	s, ok := h.resolveReportScope(w, r, kind == "models" || kind == "mcp" || kind == "calls")
	if !ok {
		return
	}
	if q.Has("member_id") {
		id, err := strconv.ParseInt(q.Get("member_id"), 10, 64)
		if err != nil || id < 0 || (kind != "requests" && kind != "calls") {
			respPkg.WriteJSONError(w, 400, "invalid report member", nil)
			return
		}
		s.MemberID = &id
	}
	s.Session = q.Get("session")
	s.OriginOrg = q.Get("origin_org")
	// A current org manager must not see a transferred member's prior org.
	restrictOrg := s.Scope == "org"
	if a := GetAuthContext(r); s.Scope == "user" && !a.HasRole("admin_key") && a.EffectiveTopRole() == RoleOrgAdmin {
		restrictOrg = true
	}
	org := ""
	if restrictOrg {
		org = fmt.Sprint(s.OrgID)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	args := []any{from, to, s.Tenant, org, s.UserID, settings.SystemTimezoneName(), q.Get("resource"), q.Get("member")}
	tab, err := h.loadScopeTable(ctx, s, kind, metric, args)
	if errors.Is(err, errReportSize) {
		respPkg.WriteJSONError(w, 422, err.Error(), nil)
		return
	}
	if err != nil {
		writeInternalErr(w, "load scoped report", err)
		return
	}
	// The provider price is a platform cost, distinct from a member's
	// charged credits. Filter both the JSON and Excel representations.
	if kind == "requests" && !canSeeProviderCosts(GetAuthContext(r)) {
		tab.removeProviderCosts()
	}
	tab.Timezone = settings.SystemTimezoneName()
	tab.Restricted = restrictOrg && s.Scope == "user"
	w.Header().Set("Cache-Control", "private, no-store")
	if format != "xlsx" {
		respPkg.WriteJSON(w, 200, tab)
		return
	}
	headers := make([]string, len(tab.Columns))
	for i, key := range tab.Columns {
		headers[i] = strings.TrimPrefix(key, "resource:")
		if name := reportLabels[key]; name != "" && q.Get("lang") != "en" {
			headers[i] = name
		}
	}
	filters := fmt.Sprintf("%s · %s · %s/%s · %s – %s [%s] · %s · %s · %s", kind, s.Tenant, s.Scope, s.subjectKey(), from.In(settings.SystemTimezoneLocation()).Format("2006-01-02"), to.Add(-time.Nanosecond).In(settings.SystemTimezoneLocation()).Format("2006-01-02"), tab.Timezone, metric, q.Get("member"), q.Get("resource"))
	if tab.Restricted {
		filters += " · org/" + org + " only"
	}
	if s.MemberID != nil {
		filters += fmt.Sprintf(" · member/%d", *s.MemberID)
	}
	if s.Session != "" {
		filters += " · " + s.Session + " · org/" + s.OriginOrg
	}
	if kind == "members" {
		filters = fmt.Sprintf("members · %s · %s/%s · %s", s.Tenant, s.Scope, s.subjectKey(), time.Now().In(settings.SystemTimezoneLocation()).Format(time.RFC3339))
	}
	data, err := reportrollup.TabularWorkbook(headers, tab.Rows, filters)
	if err != nil {
		writeInternalErr(w, "export scoped report", err)
		return
	}
	w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	w.Header().Set("Content-Disposition", `attachment; filename="`+kind+`.xlsx"`)
	w.WriteHeader(200)
	_, _ = w.Write(data)
}

func validReport(kind, metric, format string) bool {
	if format != "" && format != "xlsx" {
		return false
	}
	if metric != "requests" && !(kind == "models" && (metric == "tokens" || metric == "credits")) {
		return false
	}
	switch kind {
	case "members", "models", "mcp", "sessions", "reconcile", "ledger", "requests", "calls":
		return true
	}
	return false
}

// A user may have calls with many services. Only the server pivots the data,
// so the Excel file and the browser share counts, column order and totals.
func usageMatrix(rows [][]any, kind, metric string) (scopeTable, error) {
	names := map[string]int{}
	for _, row := range rows {
		names[row[3].(string)] = 0
	}
	cols := []string{"tenant", "user_id", "username", "requests", "success", "failures", "denied"}
	if kind == "models" {
		cols = append(cols, "tokens", "credits")
	}
	split := len(cols)
	for name := range names {
		cols = append(cols, "resource:"+name)
	}
	sort.Strings(cols[split:])
	for i, key := range cols[split:] {
		names[strings.TrimPrefix(key, "resource:")] = i + split
	}
	if len(cols) > 1024 {
		return scopeTable{}, errReportSize
	}
	out := scopeTable{Columns: cols, Rows: make([][]any, 0)}
	type identity struct {
		tenant, name string
		id           int64
	}
	index := make(map[identity]int)
	for _, src := range rows {
		user := identity{src[0].(string), src[2].(string), src[1].(int64)}
		idx, ok := index[user]
		if !ok {
			idx = len(out.Rows)
			if (idx+1)*len(cols) > reportCellLimit {
				return scopeTable{}, errReportSize
			}
			index[user] = idx
			row := make([]any, len(cols))
			copy(row, src[:3])
			for i := 3; i < len(row); i++ {
				row[i] = int64(0)
			}
			out.Rows = append(out.Rows, row)
		}
		target := out.Rows[idx]
		total, success, denied := src[4].(int64), src[5].(int64), src[6].(int64)
		tokens, credits := src[7].(int64), src[8].(int64)
		values := []int64{total, success, total - success - denied, denied}
		if kind == "models" {
			values = append(values, tokens, credits)
		}
		for i, v := range values {
			target[3+i] = target[3+i].(int64) + v
		}
		weight := total
		if metric == "tokens" {
			weight = tokens
		} else if metric == "credits" {
			weight = credits
		}
		col := names[src[3].(string)]
		target[col] = target[col].(int64) + weight
	}
	sort.SliceStable(out.Rows, func(i, j int) bool { return out.Rows[i][3].(int64) > out.Rows[j][3].(int64) })
	return out, nil
}

func canSeeProviderCosts(a *AuthContext) bool {
	return a != nil && (a.HasRole("admin_key") || a.HasRole(RoleSuperAdmin) && a.TenantID == "default")
}

func (tab *scopeTable) removeProviderCosts() {
	for i := len(tab.Columns) - 1; i >= 0; i-- {
		if tab.Columns[i] == "cost" || tab.Columns[i] == "currency" {
			tab.Columns = append(tab.Columns[:i], tab.Columns[i+1:]...)
			for j, row := range tab.Rows {
				tab.Rows[j] = append(row[:i], row[i+1:]...)
			}
		}
	}
}
