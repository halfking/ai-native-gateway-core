package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"github.com/kaixuan/llm-gateway-go/mcp"
)

// RegisterSubjectMCP wires only the host with a directory. A standalone
// deployment without PostgreSQL retains its own registry and ledger.
func (h *Handler) RegisterSubjectMCP(mux *http.ServeMux, g *mcp.Gateway) {
	if mux == nil || g == nil || isNilDB(h.policyDB()) {
		return
	}
	g.SetSubjectAccess(h.resolveMCPAccess)
	g.Audit().SetCallRecorder(h.recordMCPCall)
	mux.HandleFunc("/api/admin/billing/mcp-access", h.admin(func(w http.ResponseWriter, r *http.Request) {
		h.handleMCPAccess(w, r, g.Store())
	}))
}

type accessService struct {
	Name      string `json:"name"`
	Blocked   bool   `json:"blocked"`
	Inherited bool   `json:"inherited"`
}
type accessKey struct {
	ID    int64  `json:"id"`
	Label string `json:"label"`
	Mode  string `json:"mode"`
}

func (h *Handler) handleMCPAccess(w http.ResponseWriter, r *http.Request, store mcp.Store) {
	s, ok := h.resolveReportScope(w, r, false)
	if !ok {
		return
	}
	auth := GetAuthContext(r)
	if r.Method != http.MethodGet && r.Method != http.MethodPut {
		respPkg.WriteJSONError(w, 405, "GET or PUT required", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	adapters, err := store.ListAdapters(ctx, s.Tenant)
	if err != nil {
		writeInternalErr(w, "list MCP services", err)
		return
	}
	services := map[string]accessService{"*": {Name: "*"}, "@local": {Name: "@local"}}
	for _, a := range adapters {
		if a.TenantID == s.Tenant || a.TenantID == "" {
			services[a.Name] = accessService{Name: a.Name}
		}
	}
	var tx pgx.Tx
	db := h.policyDB()
	if r.Method == http.MethodPut {
		tx, ok = h.beginDirectoryChange(ctx, w, auth)
		if !ok {
			return
		}
		defer func() { _ = tx.Rollback(ctx) }()
		db = tx
	}
	manage, err := canManageMCPTarget(ctx, db, s, auth, tx != nil)
	if err != nil {
		writeInternalErr(w, "verify MCP target", err)
		return
	}
	manageKeys := manage && s.Scope == "user" && IsSuperAdminOrLegacy(r)
	if r.Method == http.MethodPut {
		if !manage {
			respPkg.WriteJSONError(w, 403, "MCP access management not allowed", nil)
			return
		}
		var change struct {
			Service string `json:"service"`
			Blocked *bool  `json:"blocked"`
			KeyID   int64  `json:"key_id"`
			Mode    string `json:"mode"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&change) != nil {
			respPkg.WriteJSONError(w, 400, "invalid access change", nil)
			return
		}
		if change.KeyID != 0 {
			if !manageKeys {
				respPkg.WriteJSONError(w, 403, "only an operator can grant MCP key access", nil)
				return
			}
			if change.KeyID < 0 || change.Blocked != nil || change.Service != "" ||
				(change.Mode != "off" && change.Mode != "read" && change.Mode != "execute") {
				respPkg.WriteJSONError(w, 400, "invalid key access", nil)
				return
			}
			if !updateMCPKey(ctx, tx, w, s, change.KeyID, change.Mode, auth.Username) {
				return
			}
		} else {
			if change.Service == "" || change.Blocked == nil || change.Mode != "" {
				respPkg.WriteJSONError(w, 400, "service and blocked required", nil)
				return
			}
			if *change.Blocked {
				if _, ok := services[change.Service]; !ok {
					respPkg.WriteJSONError(w, 404, "unknown service", nil)
					return
				}
				_, err = tx.Exec(ctx, `INSERT INTO mcp_scope_blocks(tenant_id,scope,subject_key,service,updated_by)
       VALUES($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING`, s.Tenant, s.Scope, s.subjectKey(), change.Service, auth.Username)
			} else {
				_, err = tx.Exec(ctx, `DELETE FROM mcp_scope_blocks WHERE tenant_id=$1 AND scope=$2 AND subject_key=$3 AND service=$4`, s.Tenant, s.Scope, s.subjectKey(), change.Service)
			}
			if err != nil {
				writeInternalWriteErr(w, "update MCP service access", err)
				return
			}
		}
		if err := tx.Commit(ctx); err != nil {
			writeInternalWriteErr(w, "commit MCP access", err)
			return
		}
	}
	h.readMCPAccess(ctx, w, s, services, manage, manageKeys)
}

// Both the UI capability flag and the write gate use the current target
// hierarchy. A PUT retains these locks through the actual change.
func canManageMCPTarget(ctx context.Context, db actorReader, s reportScope, a *AuthContext, write bool) (bool, error) {
	if !s.canManageAccess(a) {
		return false, nil
	}
	var lock string
	if write {
		lock = " FOR SHARE"
	}
	switch s.Scope {
	case "tenant":
		var exists bool
		err := db.QueryRow(ctx, `SELECT true FROM tenants WHERE code=$1`+lock, s.Tenant).Scan(&exists)
		if isNoRows(err) {
			return false, nil
		}
		return exists, err
	case "org":
		var enabled bool
		err := db.QueryRow(ctx, `SELECT enabled FROM organizations WHERE tenant_id=$1 AND id=$2`+lock, s.Tenant, s.OrgID).Scan(&enabled)
		if isNoRows(err) {
			return false, nil
		}
		return enabled, err
	case "user":
		var primary string
		var roles []string
		err := db.QueryRow(ctx, `SELECT u.role,u.roles FROM users u
			JOIN organizations o ON o.id=u.org_id AND o.tenant_id=u.tenant_id
			WHERE u.tenant_id=$1 AND u.id=$2 AND u.org_id=$3 AND u.username=$4
			AND u.enabled AND o.enabled`+lock, s.Tenant, s.UserID, s.OrgID, s.Username).Scan(&primary, &roles)
		if isNoRows(err) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if a.HasRole(RoleSuperAdmin) || a.HasRole("admin_key") {
			return true, nil
		}
		return int64(a.UserID) != s.UserID && ValidateActorOverTarget(a.EffectiveTopRole(), targetGrantRole(primary, roles)) == nil, nil
	default:
		return false, nil
	}
}

func (h *Handler) readMCPAccess(ctx context.Context, w http.ResponseWriter, s reportScope, services map[string]accessService, manage, manageKeys bool) {
	rows, err := h.policyDB().Query(ctx, `SELECT scope, service FROM mcp_scope_blocks WHERE tenant_id=$1 AND
   ((scope='tenant' AND subject_key=$1) OR (scope='org' AND subject_key=$2) OR (scope='user' AND subject_key=$3))`,
		s.Tenant, strconv.FormatInt(s.OrgID, 10), strconv.FormatInt(s.UserID, 10))
	if err != nil {
		writeInternalErr(w, "read MCP blocks", err)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var level, name string
		if err := rows.Scan(&level, &name); err != nil {
			writeInternalErr(w, "read MCP block", err)
			return
		}
		item := services[name]
		item.Name = name
		if level == s.Scope {
			item.Blocked = true
		} else {
			item.Inherited = true
		}
		services[name] = item
	}
	if rows.Err() != nil {
		writeInternalErr(w, "list MCP blocks", rows.Err())
		return
	}
	items := make([]accessService, 0, len(services))
	for _, item := range services {
		item.Inherited = item.Inherited || services["*"].Inherited
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	keys := []accessKey{}
	if manageKeys {
		keys, err = h.listMCPKeys(ctx, s)
		if err != nil {
			writeInternalErr(w, "read MCP key grants", err)
			return
		}
	}
	respPkg.WriteJSON(w, 200, map[string]any{"services": items, "keys": keys, "can_manage": manage, "can_grant": manageKeys})
}

func (h *Handler) listMCPKeys(ctx context.Context, s reportScope) ([]accessKey, error) {
	rows, err := h.policyDB().Query(ctx, `SELECT k.id,COALESCE(NULLIF(k.key_alias,''),LEFT(k.key_prefix,8),''),COALESCE(g.access_mode,'off')
   FROM api_keys k LEFT JOIN mcp_key_access g ON g.api_key_id=k.id AND g.tenant_id=k.tenant_id AND g.user_id=$3
   WHERE k.tenant_id=$1 AND k.owner_user=$2 AND NOT k.is_system AND k.enabled AND k.status='active' ORDER BY k.id`, s.Tenant, s.Username, s.UserID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	keys := []accessKey{}
	for rows.Next() {
		var k accessKey
		if err := rows.Scan(&k.ID, &k.Label, &k.Mode); err != nil {
			return nil, err
		}
		keys = append(keys, k)
	}
	return keys, rows.Err()
}

func updateMCPKey(ctx context.Context, tx pgx.Tx, w http.ResponseWriter, s reportScope, key int64, mode, actor string) bool {
	if mode == "off" {
		_, err := tx.Exec(ctx, `DELETE FROM mcp_key_access WHERE tenant_id=$1 AND user_id=$2 AND api_key_id=$3`, s.Tenant, s.UserID, key)
		if err != nil {
			writeInternalWriteErr(w, "revoke MCP key", err)
			return false
		}
		return true
	}
	tag, err := tx.Exec(ctx, `INSERT INTO mcp_key_access(api_key_id,tenant_id,user_id,access_mode,updated_by)
   SELECT k.id,k.tenant_id,u.id,$4,$5 FROM api_keys k JOIN users u ON u.tenant_id=k.tenant_id AND u.username=k.owner_user
   WHERE k.tenant_id=$1 AND u.id=$2 AND k.id=$3 AND NOT k.is_system AND k.enabled AND k.status='active' AND u.enabled
   ON CONFLICT(api_key_id) DO UPDATE SET user_id=EXCLUDED.user_id,tenant_id=EXCLUDED.tenant_id,
     access_mode=EXCLUDED.access_mode,updated_by=EXCLUDED.updated_by,updated_at=now()`, s.Tenant, s.UserID, key, mode, actor)
	if err != nil {
		writeInternalWriteErr(w, "set MCP key access", err)
		return false
	}
	if tag.RowsAffected() != 1 {
		respPkg.WriteJSONError(w, 404, "active user key not found", nil)
		return false
	}
	return true
}
