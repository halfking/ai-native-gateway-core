package mcp

import (
	"bytes"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func seedManagedStore(items map[string]managedItem, _ map[string]Adapter) error {
	items["p2.a"] = managedItem{ID: "p2.a", Name: "vendor", TenantID: "a", Enabled: true}
	items["k2.a"] = managedItem{ID: "k2.a", Name: "key", TenantID: "a", ProviderID: "p2.a", Enabled: true, AuthMode: AuthModeBearer, Secret: "private-value-123"}
	items["c2.a"] = managedItem{ID: "c2.a", Name: "service", TenantID: "a", ProviderID: "p2.a", CredentialID: "k2.a", Endpoint: "https://example.com", Enabled: true}
	return nil
}

func TestManagedStoreRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "store.json")
	s, err := NewFileStore(path)
	if err != nil {
		t.Fatal(err)
	}
	const env = "MCP_GATEWAY_CREDENTIAL_KEY"
	t.Setenv(env, "")
	ms := s.(managedStore)
	if ms.mutateInventory(seedManagedStore) == nil {
		t.Fatal("missing key accepted")
	}
	if _, items := ms.inventory("a"); len(items) != 0 {
		t.Fatal("failed mutation visible")
	}
	t.Setenv(env, base64.StdEncoding.EncodeToString(make([]byte, 32)))
	if err := ms.mutateInventory(seedManagedStore); err != nil {
		t.Fatal(err)
	}
	if err := s.PutTool(t.Context(), Tool{Name: "hello"}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil || bytes.Contains(raw, []byte("private-value-123")) {
		t.Fatalf("unsafe persistence: %v", err)
	}
	reopened, err := NewFileStore(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, store := range []Store{NewMemoryStore(), reopened} {
		m := store.(managedStore)
		if store != reopened {
			if err := m.mutateInventory(seedManagedStore); err != nil {
				t.Fatal(err)
			}
		}
		a, err := store.GetAdapter(t.Context(), "a", "service")
		if err != nil || a == nil || a.AuthSecret != "private-value-123" {
			t.Fatal("credential projection failed")
		}
		if rows, err := store.ListAdapters(t.Context(), "a"); err != nil || len(rows) != 1 || rows[0].Name != "service" {
			t.Fatal("list projection failed")
		}
		if legacy, items := m.inventory("a"); len(legacy) != 0 || len(items) != 3 {
			t.Fatal("invalid inventory")
		}
		if _, items := m.inventory("b"); len(items) != 0 {
			t.Fatal("foreign inventory")
		}
		if err := store.PutAdapter(t.Context(), Adapter{Name: "service"}); !errors.Is(err, ErrConflict) {
			t.Fatal("shared write collision")
		}
		if err := store.PutAdapter(t.Context(), *a); !errors.Is(err, ErrConflict) {
			t.Fatal("legacy write collision")
		}
		if err := store.DeleteAdapter(t.Context(), "a", "service"); !errors.Is(err, ErrConflict) {
			t.Fatal("legacy delete collision")
		}
	}
	for _, key := range []string{"", base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32))} {
		t.Setenv(env, key)
		if _, err := NewFileStore(path); err == nil {
			t.Fatal("bad key accepted")
		}
	}
}

func TestManagedStoreRollback(t *testing.T) {
	dir := t.TempDir()
	store, err := NewFileStore(filepath.Join(dir, "cannot-create", "store.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cannot-create"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	ms := store.(managedStore)
	if err := ms.mutateInventory(func(items map[string]managedItem, _ map[string]Adapter) error {
		items["p2.a"] = managedItem{ID: "p2.a", TenantID: "a"}
		return nil
	}); err == nil {
		t.Fatal("expected persistence failure")
	}
	if _, items := ms.inventory("a"); len(items) != 0 {
		t.Fatal("failed mutation visible")
	}
}

func TestManagedStaleProjection(t *testing.T) {
	store := NewMemoryStore()
	ms := store.(managedStore)
	if err := ms.mutateInventory(seedManagedStore); err != nil {
		t.Fatal(err)
	}
	a, err := store.GetAdapter(t.Context(), "a", "service")
	if err != nil || a == nil {
		t.Fatal("missing adapter")
	}
	if err := ms.mutateInventory(func(items map[string]managedItem, _ map[string]Adapter) error { delete(items, "c2.a"); return nil }); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(store.PutAdapter(t.Context(), *a), ErrConflict) {
		t.Fatal("stale projection became a legacy adapter")
	}
}
