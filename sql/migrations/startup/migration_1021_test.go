package startup

import (
	"os"
	"strings"
	"testing"
)

func TestScopedMCPMigration1021(t *testing.T) {
	for _, direction := range []string{"", ".down"} {
		name := "1021_scoped_mcp" + direction + ".sql"
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		mirror, err := os.ReadFile("../../../installer/cmd/llm-gw-installer/embeddata/startup/" + name)
		if err != nil || string(mirror) != string(raw) {
			t.Fatalf("installer mismatch for %s: %v", name, err)
		}
		op := "CREATE TABLE IF NOT EXISTS public."
		if direction != "" {
			op = "DROP TABLE IF EXISTS public."
		}
		for _, want := range []string{"BEGIN;", "SET LOCAL lock_timeout", "SET LOCAL statement_timeout", op + "mcp_scope_blocks", op + "mcp_key_access", op + "mcp_call_facts", "public.schema_migrations", "'1021'", "COMMIT;"} {
			if !strings.Contains(string(raw), want) {
				t.Errorf("%s: missing %q", name, want)
			}
		}
	}
}
