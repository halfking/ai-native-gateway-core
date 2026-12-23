// sql/migrations/startup/migration_1018_test.go —— 三级周期性额度策略表的契约门
//
// 钉住三件事：
//  1. 幂等性（CREATE TABLE/INDEX IF NOT EXISTS、台账自登记 ON CONFLICT、自帶 BEGIN/COMMIT）；
//  2. 锁守卫（SET LOCAL lock_timeout / statement_timeout）；
//  3. 产物齐全（period_quota_policies 表、scope/period/overage_policy CHECK、
//     唯一键与索引），且 down 件可回滚。

package startup

import (
	"os"
	"strings"
	"testing"
)

func TestMigration1018PeriodQuotaPolicies(t *testing.T) {
	raw, err := os.ReadFile("1018_period_quota_policies.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := string(raw)

	for _, required := range []string{
		"BEGIN;",
		"SET LOCAL lock_timeout = '5s';",
		"SET LOCAL statement_timeout = '10min';",
		"CREATE TABLE IF NOT EXISTS public.period_quota_policies",
		"CHECK (scope IN ('tenant', 'org', 'user'))",
		"CHECK (period IN ('daily', 'weekly', 'monthly'))",
		"CHECK (overage_policy IN ('warn', 'block'))",
		"CREATE INDEX IF NOT EXISTS idx_period_quota_policies_scope_subject",
		"INSERT INTO public.schema_migrations (version, description)",
		"VALUES ('1018',",
		"ON CONFLICT (version) DO UPDATE",
		"COMMIT;",
	} {
		if !strings.Contains(sql, required) {
			t.Errorf("migration 1018 缺 %q", required)
		}
	}

	for i, line := range strings.Split(sql, "\n") {
		trimmed := strings.TrimSpace(line)
		upper := strings.ToUpper(trimmed)
		if strings.HasPrefix(upper, "CREATE TABLE") && !strings.Contains(upper, "IF NOT EXISTS") {
			t.Errorf("第 %d 行 CREATE TABLE 缺 IF NOT EXISTS：%s", i+1, trimmed)
		}
		if strings.HasPrefix(upper, "CREATE INDEX") && !strings.Contains(upper, "IF NOT EXISTS") {
			t.Errorf("第 %d 行 CREATE INDEX 缺 IF NOT EXISTS：%s", i+1, trimmed)
		}
	}
}

func TestMigration1018DownIsIdempotent(t *testing.T) {
	raw, err := os.ReadFile("1018_period_quota_policies.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := string(raw)
	for _, required := range []string{
		"BEGIN;",
		"DROP TABLE IF EXISTS public.period_quota_policies;",
		"DELETE FROM public.schema_migrations WHERE version = '1018';",
		"COMMIT;",
	} {
		if !strings.Contains(sql, required) {
			t.Errorf("migration 1018 down 缺 %q", required)
		}
	}
}
