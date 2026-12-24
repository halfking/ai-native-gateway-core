package mcp

import (
	"crypto/rand"
	"net/url"
	"strings"
	"unicode"
)

// Independent IDs prevent a deleted name from reviving old references.
var managedPrefixes = map[string]string{"providers": "p2.", "connections": "c2.", "credentials": "k2."}

type managedItem struct {
	ID           string `json:"id"`
	TenantID     string `json:"tenant_id"`
	Name         string `json:"name"`
	Description  string `json:"description,omitempty"`
	ProviderID   string `json:"provider_id,omitempty"`
	CredentialID string `json:"credential_id,omitempty"`
	Endpoint     string `json:"endpoint,omitempty"`
	Enabled      bool   `json:"enabled,omitempty"`
	AuthMode     string `json:"auth_mode,omitempty"`
	Secret       string `json:"-"`
}

// Only the data plane needs the resolved secret. Never persist this projection.
func (m managedItem) adapter(items map[string]managedItem) Adapter {
	a := Adapter{Name: m.Name, TenantID: m.TenantID, Description: m.Description, Endpoint: m.Endpoint,
		Enabled: m.Enabled, Manual: true, ProtocolVersion: ProtocolVersion, AuthMode: AuthModeNone, managed: true}
	p := items[m.ProviderID]
	if p.TenantID != m.TenantID || !strings.HasPrefix(p.ID, "p2.") {
		a.Enabled = false
		return a
	}
	a.ProviderName = p.Name
	if m.CredentialID != "" {
		k := items[m.CredentialID]
		if k.TenantID != m.TenantID || !strings.HasPrefix(k.ID, "k2.") || (k.Secret == "" && k.AuthMode != AuthModeLLMGateway) {
			a.Enabled = false
			return a
		}
		a.AuthMode, a.AuthSecret = k.AuthMode, k.Secret
	}
	return a
}

type managedInput struct {
	TenantID     string  `json:"tenant_id"`
	Name         *string `json:"name"`
	Description  *string `json:"description"`
	ProviderID   *string `json:"provider_id"`
	CredentialID *string `json:"credential_id"`
	Endpoint     *string `json:"endpoint"`
	Enabled      *bool   `json:"enabled"`
	AuthMode     *string `json:"auth_mode"`
	Secret       *string `json:"auth_secret"`
}

type inventoryError int

func (e inventoryError) Error() string {
	switch e {
	case 404:
		return "resource or reference not found"
	case 409:
		return "name in use or resource still referenced"
	default:
		return "invalid resource fields"
	}
}

func (in managedInput) apply(resource, tenant, id string, remove bool, items map[string]managedItem, legacy map[string]Adapter) (managedItem, error) {
	prefix := managedPrefixes[resource]
	m := items[id]
	if id == "" {
		m = managedItem{ID: prefix + rand.Text(), TenantID: tenant}
	} else if m.TenantID != tenant || !strings.HasPrefix(id, prefix) {
		return m, inventoryError(404)
	}
	if remove {
		for _, x := range items {
			if x.ProviderID == id || x.CredentialID == id {
				return m, inventoryError(409)
			}
		}
		delete(items, id)
		return m, nil
	}
	if in.Name != nil {
		if id != "" && *in.Name != m.Name {
			return m, inventoryError(400)
		}
		m.Name = *in.Name
	}
	if m.Name == "" || len(m.Name) > 128 || strings.TrimSpace(m.Name) != m.Name || strings.ContainsAny(m.Name, "/\\") || strings.IndexFunc(m.Name, unicode.IsControl) >= 0 {
		return m, inventoryError(400)
	}
	if in.Description != nil {
		m.Description = *in.Description
	}
	if resource != "connections" && (in.Endpoint != nil || in.ProviderID != nil || in.CredentialID != nil || in.Enabled != nil) {
		return m, inventoryError(400)
	}
	if resource != "credentials" && (in.Secret != nil || in.AuthMode != nil) {
		return m, inventoryError(400)
	}
	for _, x := range items {
		if x.TenantID == tenant && x.Name == m.Name && strings.HasPrefix(x.ID, prefix) && x.ID != id {
			return m, inventoryError(409)
		}
	}
	switch resource {
	case "credentials":
		if in.AuthMode != nil {
			if m.AuthMode != "" && m.AuthMode != *in.AuthMode {
				m.Secret = ""
			}
			m.AuthMode = *in.AuthMode
		}
		if in.Secret != nil {
			m.Secret = *in.Secret
		}
		switch m.AuthMode {
		case AuthModeBearer, AuthModeAPIKey:
			if strings.TrimSpace(m.Secret) == "" || strings.IndexFunc(m.Secret, unicode.IsControl) >= 0 {
				return m, inventoryError(400)
			}
		case AuthModeLLMGateway:
			if in.Secret != nil {
				return m, inventoryError(400)
			}
		default:
			return m, inventoryError(400)
		}
	case "connections":
		// Tool dispatch splits on the first namespace separator.
		if strings.Contains(m.Name, "__") || strings.HasSuffix(m.Name, "_") {
			return m, inventoryError(400)
		}
		if _, ok := legacy[storeKey(tenant, m.Name)]; ok {
			return m, inventoryError(409)
		}
		if _, ok := legacy[storeKey("", m.Name)]; ok {
			return m, inventoryError(409)
		}
		if in.ProviderID != nil {
			m.ProviderID = *in.ProviderID
		}
		if in.CredentialID != nil {
			m.CredentialID = *in.CredentialID
		}
		if in.Endpoint != nil {
			m.Endpoint = *in.Endpoint
		}
		if in.Enabled != nil {
			m.Enabled = *in.Enabled
		}
		u, err := url.Parse(m.Endpoint)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" {
			return m, inventoryError(400)
		}
		if m.ProviderID == "" {
			return m, inventoryError(400)
		}
		if items[m.ProviderID].TenantID != tenant || !strings.HasPrefix(m.ProviderID, "p2.") {
			return m, inventoryError(404)
		}
		if k := m.CredentialID; k != "" && (items[k].TenantID != tenant || !strings.HasPrefix(k, "k2.")) {
			return m, inventoryError(404)
		}
	}
	items[m.ID] = m
	return m, nil
}
