package admin

import (
	"context"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestScopeQueriesPostgres(t *testing.T) {
	dsn := os.Getenv("SCOPE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("needs migrated local SCOPE_TEST_DATABASE_URL with quota simulation fixtures")
	}
	u, err := url.Parse(dsn)
	if err != nil || (u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost") || !strings.HasSuffix(u.Path, "_test") {
		t.Fatal("require isolated local test database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(cfg.ConnConfig.Database, "_test") || (cfg.ConnConfig.Host != "localhost" && cfg.ConnConfig.Host != "127.0.0.1") {
		t.Fatal("local _test database required")
	}
	for _, fallback := range cfg.ConnConfig.Fallbacks {
		if fallback.Host != "localhost" && fallback.Host != "127.0.0.1" {
			t.Fatal("remote fallback not permitted")
		}
	}
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	h := &Handler{db: db}
	var s reportScope
	if err := db.QueryRow(ctx, "SELECT tenant_id,org_id,id::bigint,username FROM users WHERE username='sim3t-a1'").Scan(&s.Tenant, &s.OrgID, &s.UserID, &s.Username); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for _, scope := range []string{"tenant", "org", "user"} {
		target := s
		target.Scope = scope
		org := ""
		if scope != "user" {
			target.UserID = 0
		}
		if scope == "org" {
			org = target.subjectKey()
		}
		for kind := range scopeQueries {
			t.Run(scope+"_"+kind, func(t *testing.T) {
				tab, err := h.loadScopeTable(ctx, target, kind, "requests", []any{now.Add(-48 * time.Hour), now, target.Tenant, org, target.UserID, "Asia/Shanghai", "", ""})
				if err != nil {
					t.Fatal(err)
				}
				if len(tab.Columns) == 0 || tab.Rows == nil {
					t.Fatal("missing columns or null records")
				}
				for _, key := range tab.Columns {
					if !strings.HasPrefix(key, "resource:") && reportLabels[key] == "" {
						t.Fatalf("missing header: %q", key)
					}
				}
			})
		}
	}
}
