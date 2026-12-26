package mcp

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"github.com/kaixuan/llm-gateway-go/internal/httpx"
)

func unrestrictedInventory(k *Key) bool {
	return k != nil && len(k.AllowedAdapters) == 0 && len(k.Bindings) == 0 && len(k.AllowedTools) == 0 && len(k.DeniedTools) == 0 && !k.ToolAllowEnforce
}

// Filter edges before counting or exposing either end of a binding.
func managedRows(items map[string]managedItem, resource string, key *Key, identity *Identity) map[string]any {
	rows := map[string]any{}
	refs := map[string][]string{}
	enabled := map[string]int{}
	for id, x := range items {
		if !strings.HasPrefix(id, "c2.") || !keyAllowsAdapter(key, x.Name) || !bindingEnabled(key, x.Name) {
			continue
		}
		a := x.adapter(items)
		if !serviceVisible(&a, identity) {
			continue
		}
		refs[x.ProviderID] = append(refs[x.ProviderID], id)
		if x.CredentialID != "" {
			refs[x.CredentialID] = append(refs[x.CredentialID], id)
		}
		if x.Enabled {
			enabled[x.ProviderID]++
		}
		if resource == "connections" {
			row := MCPConnectionView{ID: id, Name: x.Name, TenantID: x.TenantID, ProviderID: x.ProviderID, CredentialID: x.CredentialID, Enabled: x.Enabled, ProtocolVersion: ProtocolVersion, Description: x.Description, Managed: true}
			if identity.HasScope(ScopeTopology) {
				if u, err := url.Parse(x.Endpoint); err == nil {
					row.Endpoint = u.Scheme + "://" + u.Host
				}
			}
			rows[id] = row
		}
	}
	for id, x := range items {
		if !strings.HasPrefix(id, managedPrefixes[resource]) || (!unrestrictedInventory(key) && len(refs[id]) == 0) {
			continue
		}
		switch resource {
		case "providers":
			rows[id] = MCPProviderView{ID: id, Name: x.Name, TenantID: x.TenantID, Description: x.Description, Managed: true, ConnectionCount: len(refs[id]), EnabledConnections: enabled[id]}
		case "credentials":
			sort.Strings(refs[id])
			rows[id] = MCPCredentialView{ID: id, Name: x.Name, TenantID: x.TenantID, Description: x.Description, Managed: true, AuthMode: x.AuthMode, ConnectionIDs: refs[id]}
		}
	}
	return rows
}

func (c *ControlPlane) writeManaged(w http.ResponseWriter, r *http.Request, resource string) {
	identity := controlIdentity(r)
	key := c.gateway.keyOf(identity)
	tenant := c.tenantOf(r)
	fail := func(status int, message string) {
		_ = httpx.WriteJSON(w, status, "application/json", map[string]string{"error": message})
	}
	if tenant == "" || strings.ContainsRune(tenant, 0) || !unrestrictedInventory(key) {
		fail(403, "tenant-wide management required")
		return
	}
	store, ok := c.gateway.store.(managedStore)
	if !ok {
		fail(501, "managed inventory unavailable")
		return
	}
	remove := r.Method == http.MethodDelete
	var in managedInput
	if !remove {
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
		d.DisallowUnknownFields()
		if d.Decode(&in) != nil || d.Decode(new(any)) != io.EOF || in == (managedInput{}) {
			fail(400, "invalid resource body")
			return
		}
		if in.TenantID != "" && in.TenantID != tenant {
			c.writeTenantMismatch(w, identity, tenant, in.TenantID)
			return
		}
	}
	var row any
	var changed managedItem
	var invalidate []string
	err := store.mutateInventory(func(items map[string]managedItem, legacy map[string]Adapter) error {
		var err error
		changed, err = in.apply(resource, tenant, r.PathValue("id"), remove, items, legacy)
		if err != nil {
			return err
		}
		local := map[string]managedItem{}
		for id, x := range items {
			if x.TenantID == tenant {
				local[id] = x
				if x.CredentialID == changed.ID {
					invalidate = append(invalidate, x.Name)
				}
			}
		}
		if resource == "connections" {
			invalidate = append(invalidate, changed.Name)
		}
		if !remove {
			row = managedRows(local, resource, key, identity)[changed.ID]
		}
		return nil
	})
	if err != nil {
		if e, ok := err.(inventoryError); ok {
			fail(int(e), e.Error())
		} else {
			fail(500, "cannot persist managed inventory")
		}
		return
	}
	for _, name := range invalidate {
		c.gateway.invalidateToolCache(name)
	}
	c.gateway.audit.Record(AuditEvent{Kind: AuditKindAdmin, Outcome: OutcomeAllowed, TenantID: tenant, KeyID: identity.KeyID, Reason: resource + " " + r.Method + " " + changed.ID})
	if remove {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	status := http.StatusOK
	if r.Method == http.MethodPost {
		status = http.StatusCreated
	}
	_ = httpx.WriteJSON(w, status, "application/json", row)
}
