package admin

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"time"

	"github.com/kaixuan/llm-gateway-go/mcp"
)

type scopedMCPAccess struct {
	UserID int64
	OrgID  int64
	Mode   string
	Blocks []string
}

func applyMCPAccess(c *mcp.SharedCredential, a scopedMCPAccess) {
	c.SubjectUserID = a.UserID
	c.OrgID = ""
	if a.OrgID > 0 {
		c.OrgID = strconv.FormatInt(a.OrgID, 10)
	}
	c.BlockedServices = a.Blocks
	// Neither a tier policy nor an unrecognized grant confers management rights.
	c.Scopes = nil
	switch a.Mode {
	case "read":
		c.Scopes = []string{mcp.ScopeRead}
	case "execute":
		c.Scopes = []string{mcp.ScopeRead, mcp.ScopeExecute}
	}
}

func (h *Handler) resolveMCPAccess(ctx context.Context, c *mcp.SharedCredential) error {
	if c.TenantID == "" || isNilDB(h.policyDB()) {
		return errors.New("MCP subject unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var a scopedMCPAccess
	var err error
	if c.ID != "" {
		keyID, e := strconv.ParseInt(c.ID, 10, 64)
		if e != nil || keyID <= 0 || c.UserID == "" {
			return errors.New("MCP key owner required")
		}
		// Do not take a cached team ID for the organization, or carry an access
		// grant across a key transfer. Membership is re-read on every call.
		err = h.policyDB().QueryRow(ctx, `SELECT u.id,COALESCE(u.org_id,0),COALESCE(g.access_mode,'')
    FROM api_keys k JOIN users u ON u.tenant_id=k.tenant_id AND u.username=k.owner_user
    JOIN tenants t ON t.code=k.tenant_id
    LEFT JOIN organizations o ON o.id=u.org_id AND o.tenant_id=u.tenant_id
    LEFT JOIN mcp_key_access g ON g.api_key_id=k.id AND g.tenant_id=k.tenant_id AND g.user_id=u.id
    WHERE k.id=$1 AND k.tenant_id=$2 AND u.username=$3 AND k.enabled AND k.status='active'
      AND (k.expires_at IS NULL OR k.expires_at>now()) AND t.status='active'
      AND u.enabled AND (u.org_id IS NULL OR o.enabled)`, keyID, c.TenantID, c.UserID).Scan(&a.UserID, &a.OrgID, &a.Mode)
		if err != nil {
			return err
		}
	} else {
		// Standalone ledger keys keep their declared scopes. Resolve known owners
		// against the directory, otherwise retain their original organization.
		a.OrgID, _ = strconv.ParseInt(c.OrgID, 10, 64)
		err = h.policyDB().QueryRow(ctx, `SELECT COALESCE(max(id),0),COALESCE(max(org_id),$3::bigint)
    FROM users WHERE tenant_id=$1 AND username=$2`, c.TenantID, c.UserID, a.OrgID).Scan(&a.UserID, &a.OrgID)
		if err != nil {
			return err
		}
	}
	err = h.policyDB().QueryRow(ctx, `SELECT COALESCE(array_agg(DISTINCT service),'{}') FROM mcp_scope_blocks
   WHERE tenant_id=$1 AND ((scope='tenant' AND subject_key=$1)
     OR (scope='org' AND subject_key=$2) OR (scope='user' AND subject_key=$3))`,
		c.TenantID, strconv.FormatInt(a.OrgID, 10), strconv.FormatInt(a.UserID, 10)).Scan(&a.Blocks)
	if err != nil {
		return err
	}
	oldOrg := c.OrgID
	applyMCPAccess(c, a)
	if c.ID == "" && a.UserID == 0 {
		c.OrgID = oldOrg
	}
	return nil
}

func (h *Handler) recordMCPCall(e mcp.AuditEvent) {
	if e.TenantID == "" {
		return
	}
	service := e.Adapter
	if service == "" {
		service = "@unknown"
	}
	orgID, _ := strconv.ParseInt(e.OrgID, 10, 64)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err := h.policyDB().Exec(ctx, `INSERT INTO mcp_call_facts
  (occurred_at,tenant_id,org_id,user_id,username,service,outcome,latency_ms)
  VALUES($1,$2,NULLIF($3::bigint,0),NULLIF($4::bigint,0),$5,$6,$7,$8)`,
		e.At, e.TenantID, orgID, e.SubjectUserID, e.UserID, service, e.Outcome, e.LatencyMS)
	if err != nil {
		slog.Error("MCP usage recording failed", "error", err)
	}
}
