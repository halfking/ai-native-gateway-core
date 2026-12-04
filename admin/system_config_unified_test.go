package admin

import (
	"os"
	"strings"
	"testing"
)

func TestSystemConfigUnifiedRouteUsesSuperAdmin(t *testing.T) {
	source, err := os.ReadFile("system_config_unified.go")
	if err != nil {
		t.Fatal(err)
	}
	const registration = `mux.HandleFunc("/api/admin/system-config-unified", h.superAdmin(h.handleSystemConfigUnified))`
	if !strings.Contains(string(source), registration) {
		t.Fatal("platform system configuration must use the super-admin route guard")
	}
}
