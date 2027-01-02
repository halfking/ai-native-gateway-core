package mcp

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"errors"
	"maps"
	"os"
	"strings"
)

// The callback runs under the adapter write lock. The legacy map is read-only.
type managedStore interface {
	inventory(tenant string) ([]Adapter, map[string]managedItem)
	mutateInventory(func(items map[string]managedItem, legacy map[string]Adapter) error) error
}

type managedItems map[string]managedItem

func (items managedItems) snapshot(tenant string, adapters map[string]Adapter, archived map[string]AdapterArchive) ([]Adapter, map[string]managedItem) {
	var legacy []Adapter
	for key, a := range adapters {
		if !visible(tenant, a.TenantID) {
			continue
		}
		// 已归档的 legacy 适配器与硬删同样不在上游视图中出现（2027-W01 R3）。
		if _, ok := archived[key]; ok {
			continue
		}
		legacy = append(legacy, a)
	}
	local := make(map[string]managedItem)
	for id, item := range items {
		if item.TenantID == tenant {
			local[id] = item
		}
	}
	return legacy, local
}

func (items managedItems) connection(tenant, name string) (managedItem, bool) {
	for id, item := range items {
		if item.TenantID == tenant && item.Name == name && strings.HasPrefix(id, "c2.") {
			return item, true
		}
	}
	return managedItem{}, false
}

func (items managedItems) appendAdapters(out []Adapter, tenant string) []Adapter {
	for id, item := range items {
		if visible(tenant, item.TenantID) && strings.HasPrefix(id, "c2.") {
			out = append(out, item.adapter(items))
		}
	}
	return out
}

func (s *memoryStore) inventory(tenant string) ([]Adapter, map[string]managedItem) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.managed.snapshot(tenant, s.adapters, s.archived)
}

func (s *memoryStore) mutateInventory(fn func(map[string]managedItem, map[string]Adapter) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := maps.Clone(s.managed)
	if err := fn(next, s.adapters); err != nil {
		return err
	}
	s.managed = next
	return nil
}

func (s *fileStore) inventory(tenant string) ([]Adapter, map[string]managedItem) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.data.Managed.snapshot(tenant, s.data.Adapters, s.data.Archived)
}

func (s *fileStore) mutateInventory(fn func(map[string]managedItem, map[string]Adapter) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	before := s.data
	next := maps.Clone(before.Managed)
	if err := fn(next, before.Adapters); err != nil {
		return err
	}
	sealed := make(map[string][]byte)
	if err := next.cryptSecrets(sealed, false); err != nil {
		return err
	}
	s.data.Managed, s.data.Sealed = next, sealed
	if err := s.persistLocked(); err != nil {
		s.data = before
		return err
	}
	return nil
}

func credentialCipher() (cipher.AEAD, error) {
	key, err := base64.StdEncoding.DecodeString(os.Getenv("MCP_GATEWAY_CREDENTIAL_KEY"))
	if err != nil || len(key) != 32 {
		return nil, errors.New("MCP_GATEWAY_CREDENTIAL_KEY must be a base64-encoded 32-byte key")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

// Managed secrets never marshal with metadata. The separate ciphertext map
// survives unrelated store writes without having to access the key again.
func (items managedItems) cryptSecrets(sealed map[string][]byte, load bool) error {
	var aead cipher.AEAD
	for id, item := range items {
		if id != item.ID {
			return errors.New("mcp: inconsistent managed item ID")
		}
		if item.Secret == "" && len(sealed[id]) == 0 && !(strings.HasPrefix(id, "k2.") && (item.AuthMode == AuthModeAPIKey || item.AuthMode == AuthModeBearer)) {
			continue
		}
		if aead == nil {
			var err error
			aead, err = credentialCipher()
			if err != nil {
				return err
			}
		}
		if load {
			secret, err := aead.Open(nil, nil, sealed[id], []byte(id))
			if err != nil || len(secret) == 0 {
				return errors.New("mcp: cannot decrypt managed credential")
			}
			item.Secret = string(secret)
			items[id] = item
		} else {
			if item.Secret == "" {
				return errors.New("mcp: missing managed credential secret")
			}
			sealed[id] = aead.Seal(nil, nil, []byte(item.Secret), []byte(id))
		}
	}
	return nil
}

// A shared adapter would appear in every tenant alongside its managed namesake.
func (items managedItems) conflicts(a Adapter) bool {
	if a.managed {
		return true
	} // A stale projection may outlive the connection.
	for id, x := range items {
		if strings.HasPrefix(id, "c2.") && x.Name == a.Name && visible(a.TenantID, x.TenantID) {
			return true
		}
	}
	return false
}
