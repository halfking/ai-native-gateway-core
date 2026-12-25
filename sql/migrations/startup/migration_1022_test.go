package startup

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestPeriodQuotaReservationsMigration1022(t *testing.T) {
	const base = "1022_period_quota_reservations"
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
			required = append(required, "CREATE TABLE IF NOT EXISTS public.period_quota_reservations",
				"tenant_id text NOT NULL", "scope text NOT NULL CHECK (scope IN ('tenant','org','user'))",
				"subject_key text NOT NULL", "request_id text NOT NULL", "credits bigint NOT NULL CHECK (credits > 0)",
				"started_at timestamptz NOT NULL", "expires_at timestamptz NOT NULL",
				"PRIMARY KEY (tenant_id, scope, subject_key, request_id)",
				"UNIQUE (tenant_id, request_id, scope)",
				"CREATE TABLE IF NOT EXISTS public.wallet_credit_reservations",
				"LIKE public.period_quota_reservations INCLUDING ALL",
				"INSERT INTO public.schema_migrations", "VALUES ('1022',", "ON CONFLICT (version)")
		} else {
			required = append(required, "DROP TABLE IF EXISTS public.period_quota_reservations",
				"DROP TABLE IF EXISTS public.wallet_credit_reservations",
				"DELETE FROM public.schema_migrations WHERE version = '1022'")
		}
		sql := strings.Join(strings.Fields(string(raw)), " ")
		for _, want := range required {
			if !strings.Contains(sql, want) {
				t.Errorf("%s: missing %q", name, want)
			}
		}
	}
}
