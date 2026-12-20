// sql/migrations/startup/migration_1017_test.go —— 余额归一化与访问套餐迁移的契约门
//
// 钉住三件事：
//  1. 幂等性（通道会按内容指纹重放：ADD COLUMN / CREATE TABLE / CREATE INDEX
//     全部 IF NOT EXISTS，台账自登记带 ON CONFLICT，自带 BEGIN/COMMIT）；
//  2. 锁守卫（强锁 DDL 必须自带 SET LOCAL lock_timeout / statement_timeout）；
//  3. 产物齐全（credentials 四列 + 访问套餐四表 + 消耗类型 CHECK），
//     且 down 件逐项可回滚。

package startup

import (
	"os"
	"strings"
	"testing"
)

func TestMigration1017BalanceAndAccessPackages(t *testing.T) {
	raw, err := os.ReadFile("1017_balance_routing_and_access_packages.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := string(raw)

	for _, required := range []string{
		"BEGIN;",
		"SET LOCAL lock_timeout = '5s';",
		"SET LOCAL statement_timeout = '10min';",
		"ADD COLUMN IF NOT EXISTS balance_expiring_usd",
		"ADD COLUMN IF NOT EXISTS balance_expires_at",
		"ADD COLUMN IF NOT EXISTS balance_period_value_usd",
		"ADD COLUMN IF NOT EXISTS balance_spend_mode",
		"CHECK (balance_spend_mode IN ('fast', 'balanced', 'deferred'))",
		"CREATE TABLE IF NOT EXISTS public.access_packages",
		"CREATE TABLE IF NOT EXISTS public.access_package_members",
		"CREATE TABLE IF NOT EXISTS public.access_package_grants",
		"CREATE TABLE IF NOT EXISTS public.access_package_prices",
		"CREATE INDEX IF NOT EXISTS idx_access_package_members_member",
		"CREATE INDEX IF NOT EXISTS idx_access_package_grants_tenant",
		"CREATE INDEX IF NOT EXISTS idx_access_package_prices_package",
		"INSERT INTO public.schema_migrations (version, description)",
		"VALUES ('1017',",
		"ON CONFLICT (version) DO UPDATE",
		"COMMIT;",
	} {
		if !strings.Contains(sql, required) {
			t.Errorf("migration 1017 缺 %q", required)
		}
	}

	// 幂等复核：所有 CREATE TABLE / CREATE INDEX 都必须带 IF NOT EXISTS。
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

func TestMigration1017DownIsIdempotent(t *testing.T) {
	raw, err := os.ReadFile("1017_balance_routing_and_access_packages.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := string(raw)
	for _, required := range []string{
		"BEGIN;",
		"DROP TABLE IF EXISTS public.access_package_prices;",
		"DROP TABLE IF EXISTS public.access_package_grants;",
		"DROP TABLE IF EXISTS public.access_package_members;",
		"DROP TABLE IF EXISTS public.access_packages;",
		"DROP CONSTRAINT IF EXISTS credentials_balance_spend_mode_check",
		"DROP COLUMN IF EXISTS balance_expiring_usd",
		"DROP COLUMN IF EXISTS balance_expires_at",
		"DROP COLUMN IF EXISTS balance_period_value_usd",
		"DROP COLUMN IF EXISTS balance_spend_mode",
		"DELETE FROM public.schema_migrations WHERE version = '1017';",
		"COMMIT;",
	} {
		if !strings.Contains(sql, required) {
			t.Errorf("migration 1017 down 缺 %q", required)
		}
	}
}
