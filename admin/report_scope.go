package admin

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
)

// The subject and its parents are resolved server-side. The client cannot
// authorize a foreign user by supplying a different tenant or organization.
type reportScope struct {
	Scope     string
	Tenant    string
	OrgID     int64
	UserID    int64
	Username  string
	Name      string
	Session   string
	OriginOrg string
	MemberID  *int64
}

func (s reportScope) subjectKey() string {
	switch s.Scope {
	case "user":
		return strconv.FormatInt(s.UserID, 10)
	case "org":
		return strconv.FormatInt(s.OrgID, 10)
	default:
		return s.Tenant
	}
}

func (s reportScope) canManageAccess(a *AuthContext) bool {
	return a.HasRole("super_admin") || a.HasRole("admin_key") ||
		(s.Scope != "tenant" && a.HasRole("tenant_admin") && a.TenantID == s.Tenant)
}

func (h *Handler) resolveReportScope(w http.ResponseWriter, r *http.Request, allowAll bool) (reportScope, bool) {
	var s reportScope
	reject := func(status int, reason string) (reportScope, bool) {
		respPkg.WriteJSONError(w, status, reason, nil)
		return reportScope{}, false
	}
	if !requireUserManager(w, r) {
		return s, false
	}
	a := GetAuthContext(r)
	global := a.HasRole("super_admin") || a.HasRole("admin_key")
	q := r.URL.Query()
	s.Scope = q.Get("scope")
	tenant := strings.TrimSpace(q.Get("tenant_id"))
	org, _ := strconv.ParseInt(q.Get("org_id"), 10, 64)
	user, _ := strconv.ParseInt(q.Get("user_id"), 10, 64)
	if (q.Has("org_id") && org <= 0) || (q.Has("user_id") && user <= 0) ||
		(s.Scope != "user" && q.Has("user_id")) || (s.Scope == "tenant" && q.Has("org_id")) {
		return reject(400, "invalid subject")
	}
	switch s.Scope {
	case "all":
		if !allowAll || !global {
			return reject(403, "global scope not permitted")
		}
		if q.Has("tenant_id") || q.Has("org_id") {
			return reject(400, "global scope cannot include a subject")
		}
		return s, true
	case "tenant":
		if tenant == "" {
			return reject(400, "tenant_id required")
		}
		if !global && (!a.HasRole("tenant_admin") || a.TenantID != tenant) {
			return reject(403, "tenant scope not permitted")
		}
	case "org":
		if org <= 0 {
			return reject(400, "org_id required")
		}
	case "user":
		if user <= 0 {
			return reject(400, "user_id required")
		}
	default:
		return reject(400, "invalid scope")
	}
	if isNilDB(h.policyDB()) {
		return reject(503, "database not configured")
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	db := h.policyDB()
	var err error
	switch s.Scope {
	case "tenant":
		err = db.QueryRow(ctx, "SELECT code,name FROM tenants WHERE code=$1", tenant).Scan(&s.Tenant, &s.Name)
	case "org":
		err = db.QueryRow(ctx, "SELECT tenant_id,id,name FROM organizations WHERE id=$1", org).Scan(&s.Tenant, &s.OrgID, &s.Name)
	case "user":
		err = db.QueryRow(ctx, "SELECT tenant_id,COALESCE(org_id,0),id,username,COALESCE(NULLIF(display_name,''),username) FROM users WHERE id=$1", user).Scan(&s.Tenant, &s.OrgID, &s.UserID, &s.Username, &s.Name)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return reject(404, "subject not found")
	}
	if err != nil {
		writeInternalErr(w, "resolve report subject", err)
		return reportScope{}, false
	}
	if (tenant != "" && s.Tenant != tenant) || (org > 0 && s.OrgID != org) || (!global && s.Tenant != a.TenantID) {
		return reject(403, "subject outside requested scope")
	}
	if !global && !a.HasRole("tenant_admin") {
		actorOrg, e := h.actorOrgID(ctx, r)
		if e != nil || actorOrg <= 0 || s.OrgID != int64(actorOrg) {
			return reject(403, "organization scope not permitted")
		}
	}
	return s, true
}
