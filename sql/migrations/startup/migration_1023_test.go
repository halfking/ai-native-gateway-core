package startup

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestCredentialsCompositeModeMigration1023(t *testing.T) {
	const base = "1023_credentials_rpm_and_concurrent_mode"
	for _, suffix := range []string{".sql", ".down.sql"} {
		name := base + suffix
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		mirror, err := os.ReadFile("../../../installer/cmd/llm-gw-installer/embeddata/startup/" + name)
		if err != nil || !bytes.Equal(mirror, raw) {
			t.Fatalf("installer mismatch for %s: %v", name, err)
		}
		required := []string{"BEGIN;", "SET LOCAL lock_timeout", "SET LOCAL statement_timeout", "COMMIT;"}
		if suffix == ".sql" {
			required = append(required,
				"DROP CONSTRAINT IF EXISTS credentials_concurrency_mode_check",
				"DROP CONSTRAINT IF EXISTS chk_credentials_concurrency_mode",
				"ADD CONSTRAINT chk_credentials_concurrency_mode",
				"concurrency_mode IN ('concurrency', 'rpm', 'tpm', 'rpm_and_concurrent', 'disabled')",
				"DROP CONSTRAINT IF EXISTS chk_credentials_rpm_and_concurrent_limits",
				"ADD CONSTRAINT chk_credentials_rpm_and_concurrent_limits",
				"concurrency_mode IS DISTINCT FROM 'rpm_and_concurrent'",
				"rpm_limit IS NOT NULL AND rpm_limit > 0",
				"concurrency_limit IS NOT NULL AND concurrency_limit > 0",
				"INSERT INTO public.schema_migrations",
				"VALUES ('1023',",
				"ON CONFLICT (version)")
		} else {
			required = append(required,
				"DROP CONSTRAINT IF EXISTS chk_credentials_rpm_and_concurrent_limits",
				"DROP CONSTRAINT IF EXISTS chk_credentials_concurrency_mode",
				"DELETE FROM public.schema_migrations WHERE version = '1023'")
		}
		sql := strings.Join(strings.Fields(string(raw)), " ")
		for _, want := range required {
			if !strings.Contains(sql, want) {
				t.Errorf("%s: missing %q", name, want)
			}
		}
	}
}
