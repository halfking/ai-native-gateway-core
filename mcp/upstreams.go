package mcp

import (
	"encoding/base64"
	"net/http"
	"net/url"
	"sort"

	"github.com/kaixuan/llm-gateway-go/internal/httpx"
)

type MCPProviderView struct {
	ID                 string `json:"id"`
	Name               string `json:"name"`
	TenantID           string `json:"tenant_id"`
	ConnectionCount    int    `json:"connection_count"`
	EnabledConnections int    `json:"enabled_connections"`
}

type MCPConnectionView struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	TenantID        string `json:"tenant_id"`
	ProviderID      string `json:"provider_id"`
	CredentialID    string `json:"credential_id,omitempty"`
	Endpoint        string `json:"endpoint,omitempty"`
	ProtocolVersion string `json:"protocol_version"`
	Enabled         bool   `json:"enabled"`
}

type MCPCredentialView struct {
	ID           string `json:"id"`
	TenantID     string `json:"tenant_id"`
	ProviderID   string `json:"provider_id"`
	ConnectionID string `json:"connection_id"`
	AuthMode     string `json:"auth_mode"`
}

// Encode each component separately so arbitrary legacy names stay in one URL segment.
func upstreamID(kind, owner, name string) string {
	encode := base64.RawURLEncoding.EncodeToString
	return kind + "." + encode([]byte(owner)) + "." + encode([]byte(name))
}

func (c *ControlPlane) mountUpstreamViews(mux *http.ServeMux) {
	for _, resource := range []string{"providers", "connections", "credentials"} {
		handler := c.scoped(ScopeRegister, func(w http.ResponseWriter, r *http.Request) {
			c.upstreamViews(w, r, resource)
		})
		mux.HandleFunc("GET /"+resource, handler)
		mux.HandleFunc("GET /"+resource+"/{id}", handler)
	}
}

func (c *ControlPlane) upstreamViews(w http.ResponseWriter, r *http.Request, resource string) {
	id := controlIdentity(r)
	key := c.gateway.keyOf(id)
	adapters, err := c.gateway.store.ListAdapters(r.Context(), c.tenantOf(r))
	if err != nil {
		_ = httpx.WriteJSON(w, 500, "application/json", map[string]string{"error": "upstream inventory unavailable"})
		return
	}
	providers := map[string]*MCPProviderView{}
	rows := map[string]any{}
	for _, a := range adapters {
		if !serviceVisible(&a, id) || !keyAllowsAdapter(key, a.Name) || !bindingEnabled(key, a.Name) {
			continue
		}
		name := a.ProviderName
		if name == "" {
			name = a.Name
		}
		pid := upstreamID("p", a.TenantID, name)
		if resource == "providers" {
			p := providers[pid]
			if p == nil {
				p = &MCPProviderView{ID: pid, Name: name, TenantID: a.TenantID}
				providers[pid] = p
				rows[pid] = p
			}
			p.ConnectionCount++
			if a.Enabled {
				p.EnabledConnections++
			}
			continue
		}
		conn := MCPConnectionView{ID: upstreamID("c", a.TenantID, a.Name), TenantID: a.TenantID, Name: a.Name, ProviderID: pid, Enabled: a.Enabled, ProtocolVersion: a.ProtocolVersion}
		if conn.ProtocolVersion == "" {
			conn.ProtocolVersion = ProtocolVersion
		}
		switch a.AuthMode {
		case AuthModeAPIKey, AuthModeBearer, AuthModeLLMGateway:
			conn.CredentialID = upstreamID("k", a.TenantID, a.Name)
			if resource == "credentials" {
				rows[conn.CredentialID] = MCPCredentialView{ID: conn.CredentialID, TenantID: a.TenantID, ProviderID: pid, ConnectionID: conn.ID, AuthMode: a.AuthMode}
			}
		}
		if resource == "connections" {
			if id.HasScope(ScopeTopology) {
				if u, err := url.Parse(a.Endpoint); err == nil && u.Host != "" && (u.Scheme == "https" || u.Scheme == "http") {
					conn.Endpoint = u.Scheme + "://" + u.Host
				}
			}
			rows[conn.ID] = conn
		}
	}
	if requested := r.PathValue("id"); requested != "" {
		row, ok := rows[requested]
		if !ok {
			_ = httpx.WriteJSON(w, 404, "application/json", map[string]string{"error": "not found"})
			return
		}
		_ = httpx.WriteJSON(w, 200, "application/json", row)
		return
	}
	keys := make([]string, 0, len(rows))
	for k := range rows {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	items := make([]any, 0, len(keys))
	for _, k := range keys {
		items = append(items, rows[k])
	}
	_ = httpx.WriteJSON(w, 200, "application/json", map[string]any{resource: items, "count": len(items)})
}
