package streaming

import (
	"context"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kaixuan/llm-gateway-go/domains/authentication"
	"github.com/kaixuan/llm-gateway-go/internal/modelpolicy"
)

func TestAutoRequestReselectSkipsForbiddenModels(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is required for the model policy test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	config.MaxConns = 1
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err := pool.Exec(ctx, `
		CREATE TEMP TABLE tenant_model_policies_active (tenant_id text, canonical_name text, mode text);
		CREATE TEMP TABLE org_model_policies_active (org_id bigint, canonical_name text, mode text);
		CREATE TEMP TABLE user_model_policies_active (user_id bigint, canonical_name text, mode text);
		CREATE TEMP TABLE users (id bigint, org_id bigint, username text, enabled boolean);
		CREATE TEMP TABLE applications (id bigint, enabled boolean, allowed_models_json jsonb);
		INSERT INTO tenant_model_policies_active VALUES ('review-tenant', 'tenant-denied', 'deny');
		INSERT INTO org_model_policies_active VALUES (4, 'org-denied', 'deny');
		INSERT INTO user_model_policies_active VALUES (5, 'user-denied', 'deny');
		INSERT INTO users VALUES (5, 4, 'review-owner', true);
		INSERT INTO applications VALUES (6, true, '["tenant-denied","org-denied","user-denied","allowed"]');
	`); err != nil {
		t.Fatal(err)
	}
	checker := modelpolicy.New(pool)
	if err := checker.ReloadAll(ctx); err != nil {
		t.Fatal(err)
	}
	owner := "review-owner"
	key := &authentication.KeyInfo{TenantID: "review-tenant", OwnerUser: &owner, ApplicationID: 6}
	resolver := &reselectResolverStub{routable: map[string]bool{
		"tenant-denied": true, "org-denied": true, "user-denied": true, "app-denied": true, "allowed": true,
	}}
	h := &ChatHandler{provider: resolver, modelPolicy: checker}
	logCtx := &RequestLogContext{
		KeyInfo: key, IsAutoRequest: true,
		AutoReselectModels: []string{"tenant-denied", "org-denied"},
		AutoFallbackModels: []string{"user-denied", "app-denied", "allowed"},
	}
	result := h.autoRequestReselect(ctx, logCtx, "chosen", "smart", key.TenantID,
		[]byte(`{"model":"chosen","messages":[]}`))
	if !result.Switched || result.Model != "allowed" {
		t.Fatalf("reselected model = %q, want allowed", result.Model)
	}
	if !slices.Equal(resolver.asked, []string{"allowed"}) {
		t.Fatalf("provider resolution consulted %v, want only allowed", resolver.asked)
	}
}
