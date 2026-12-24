// sql/migrations/startup/migration_1019_test.go —— 模型目录 residency 迁移契约门
//
// 钉住：
//  1. 幂等性（ADD COLUMN IF NOT EXISTS、约束 DO 块、台账自登记 ON CONFLICT、
//     自带 BEGIN/COMMIT）；
//  2. 锁守卫（SET LOCAL lock_timeout / statement_timeout）；
//  3. 产物齐全（residency 列 + 封闭词表 CHECK），down 件可回滚。

package startup

import (
	"os"
	"strings"
	"testing"
)

func TestMigration1019ModelResidency(t *testing.T) {
	raw, err := os.ReadFile("1019_model_residency.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := string(raw)

	for _, required := range []string{
		"BEGIN;",
		"SET LOCAL lock_timeout = '5s';",
		"SET LOCAL statement_timeout = '10min';",
		"ADD COLUMN IF NOT EXISTS residency TEXT NOT NULL DEFAULT 'unknown'",
		"models_canonical_residency_check",
		"CHECK (residency IN ('local', 'domestic_cloud', 'overseas', 'unknown'))",
		"INSERT INTO public.schema_migrations (version, description)",
		"VALUES ('1019',",
		"ON CONFLICT (version) DO UPDATE",
		"COMMIT;",
	} {
		if !strings.Contains(sql, required) {
			t.Errorf("migration 1019 缺 %q", required)
		}
	}
}

func TestMigration1019DownIsIdempotent(t *testing.T) {
	raw, err := os.ReadFile("1019_model_residency.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := string(raw)
	for _, required := range []string{
		"BEGIN;",
		"DROP CONSTRAINT IF EXISTS models_canonical_residency_check",
		"DROP COLUMN IF EXISTS residency;",
		"DELETE FROM public.schema_migrations WHERE version = '1019';",
		"COMMIT;",
	} {
		if !strings.Contains(sql, required) {
			t.Errorf("migration 1019 down 缺 %q", required)
		}
	}
}
