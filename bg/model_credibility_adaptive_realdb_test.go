// model_credibility_adaptive_realdb_test.go — 可信度探针自适应消解的**真库端到端**
// 判据。
//
// ★ 为什么还需要真库腿（2026-11-30）：纯函数判据（model_credibility_adaptive_test.go）
// 与源码锚点判据各自都能红，但它们**测不到接线是否真的把模型名带进去**——
// 纯函数测的是函数，锚点测的是源码文本。真库腿测的是**产物**：
// DiscoverTargets 实际吐出来的 NodeTarget.Protocol 是什么。
//
// 这正是本仓判据纪律里「判据必须落在产物上」那条（照搬 R170 的原则）。
//
// # 运行方式
//
// 需要一个**一次性 scratch 库**（本测试只建 fixture、不 TRUNCATE 共享表）：
//
//	GUARD_IT_DSN='postgres://postgres:scratch@127.0.0.1:25433/cred_adaptive_itgate?sslmode=disable' \
//	  go test ./bg/ -run TestCredibilityDiscoverTargetsResolvesPerModel -count=1 -v
//
// 未设置 GUARD_IT_DSN ⇒ 本腿 SKIP（不静默绿）。
//
// ★ 库名守卫：与 bg/balance_floor_guard_integration_test.go 同款——DSN 必须指向
// 一次性库（名字含 itgate/scratch/e2e/tmp/bench/test/pg_），否则 Fatal。
// 本测试**不 TRUNCATE**任何表，但仍要有守卫：DSN 指错库时下面的 INSERT 会
// 往产品库写 fixture 行。
package bg

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kaixuan/llm-gateway-go/domains/modelcredibility"
)

// credibilityAdaptiveScratchPool 连一次性 scratch 库并建最小 fixture。
func credibilityAdaptiveScratchPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("GUARD_IT_DSN")
	if dsn == "" {
		t.Skip("GUARD_IT_DSN 未设置：需要指向一次性 scratch 库（见文件头注释）")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatalf("connect scratch db: %v", err)
	}
	t.Cleanup(pool.Close)

	// 库名守卫（同 balance_floor_guard_integration_test.go 的口径）。
	var name string
	if err := pool.QueryRow(context.Background(), `SELECT current_database()`).Scan(&name); err != nil {
		t.Fatalf("read current_database(): %v", err)
	}
	if !isCredibilityScratchDBName(name) {
		t.Fatalf("拒绝在非一次性库 %q 上建 fixture（请指向名字含 itgate/scratch/e2e/tmp/bench 的库）", name)
	}
	return pool
}

func isCredibilityScratchDBName(name string) bool {
	for _, token := range []string{"itgate", "scratch", "e2e", "tmp", "bench", "test", "pg_"} {
		if len(name) >= len(token) && containsFold(name, token) {
			return true
		}
	}
	return false
}

func containsFold(s, sub string) bool {
	lower := func(b byte) byte {
		if b >= 'A' && b <= 'Z' {
			return b + 32
		}
		return b
	}
	for i := 0; i+len(sub) <= len(s); i++ {
		ok := true
		for j := 0; j < len(sub); j++ {
			if lower(s[i+j]) != lower(sub[j]) {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

// TestCredibilityDiscoverTargetsResolvesPerModel 是真库端到端腿：
// 建一条 provider（protocol=adaptive）+ 一条声明 + 两条模型绑定
// （claude / deepseek），跑 DiscoverTargets，断言**产物**里两条 target 的
// Protocol 分别是 anthropic-messages 与 openai-completions。
//
// ★ 这条判据直接钉住缺陷形态：若无模型口径（或未接消解），两条 target 的
// Protocol 都会是 'adaptive'（选择器）或都是 completions（基协议）⇒ 精确红。
func TestCredibilityDiscoverTargetsResolvesPerModel(t *testing.T) {
	pool := credibilityAdaptiveScratchPool(t)
	ctx := context.Background()

	// ---- fixture -------------------------------------------------------
	// 表结构取生产口径的最小子集（见 sql/objects/tables/）。全部用一次性
	// 高位 ID，避免与任何共享数据撞号。
	const (
		providerID   = 990001
		credentialID = 990001
		canonicalID  = 990001
	)

	if _, err := pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS providers (
			id BIGINT PRIMARY KEY,
			tenant_id TEXT NOT NULL DEFAULT 'default',
			display_name TEXT NOT NULL DEFAULT '',
			code TEXT NOT NULL DEFAULT '',
			protocol TEXT NOT NULL DEFAULT 'openai-completions',
			catalog_code TEXT NOT NULL DEFAULT '',
			base_url TEXT NOT NULL DEFAULT '',
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			manual_disabled BOOLEAN NOT NULL DEFAULT FALSE
		)`); err != nil {
		t.Fatalf("create providers: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS provider_settings (
			provider_id BIGINT NOT NULL,
			setting_key TEXT NOT NULL,
			setting_value JSONB NOT NULL,
			enabled BOOLEAN NOT NULL DEFAULT TRUE
		)`); err != nil {
		t.Fatalf("create provider_settings: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS credentials (
			id BIGINT PRIMARY KEY,
			provider_id BIGINT NOT NULL,
			secret_ciphertext BYTEA,
			status TEXT NOT NULL DEFAULT 'active',
			lifecycle_status TEXT NOT NULL DEFAULT 'active',
			manual_disabled BOOLEAN NOT NULL DEFAULT FALSE,
			availability_state TEXT NOT NULL DEFAULT 'ready',
			quota_state TEXT NOT NULL DEFAULT 'ok'
		)`); err != nil {
		t.Fatalf("create credentials: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS provider_models (
			id BIGINT PRIMARY KEY,
			raw_model_name TEXT NOT NULL,
			outbound_model_name TEXT NOT NULL DEFAULT '',
			standardized_name TEXT NOT NULL DEFAULT '',
			canonical_id BIGINT NOT NULL DEFAULT 0,
			available BOOLEAN NOT NULL DEFAULT TRUE,
			unavailable_reason TEXT NOT NULL DEFAULT ''
		)`); err != nil {
		t.Fatalf("create provider_models: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS credential_model_bindings (
			id BIGINT PRIMARY KEY,
			credential_id BIGINT NOT NULL,
			provider_model_id BIGINT NOT NULL,
			available BOOLEAN NOT NULL DEFAULT TRUE,
			unavailable_reason TEXT NOT NULL DEFAULT ''
		)`); err != nil {
		t.Fatalf("create credential_model_bindings: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS models_canonical (
			id BIGINT PRIMARY KEY,
			canonical_name TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'active'
		)`); err != nil {
		t.Fatalf("create models_canonical: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS routing_policy (
			id BIGINT,
			tenant_id TEXT NOT NULL,
			featured_models TEXT[] NOT NULL DEFAULT ARRAY[]::TEXT[]
		)`); err != nil {
		t.Fatalf("create routing_policy: %v", err)
	}

	// 清理本测试专属行（幂等；用一次性 ID 精确删，不 TRUNCATE）。
	defer func() {
		_, _ = pool.Exec(ctx, `DELETE FROM credential_model_bindings WHERE credential_id = $1`, credentialID)
		_, _ = pool.Exec(ctx, `DELETE FROM provider_models WHERE id IN (990001, 990002)`)
		_, _ = pool.Exec(ctx, `DELETE FROM credentials WHERE id = $1`, credentialID)
		_, _ = pool.Exec(ctx, `DELETE FROM provider_settings WHERE provider_id = $1`, providerID)
		_, _ = pool.Exec(ctx, `DELETE FROM providers WHERE id = $1`, providerID)
		_, _ = pool.Exec(ctx, `DELETE FROM models_canonical WHERE id = $1`, canonicalID)
	}()

	if _, err := pool.Exec(ctx, `
		INSERT INTO providers (id, tenant_id, display_name, protocol, base_url, enabled)
		VALUES ($1, 'default', 'adaptive-it', 'adaptive', 'https://example.invalid/v1', TRUE)`,
		providerID); err != nil {
		t.Fatalf("insert provider: %v", err)
	}
	// 声明清单取**生产真实声明**（供应商 36，2026-11-28 22:16:14 写入）。
	if _, err := pool.Exec(ctx, `
		INSERT INTO provider_settings (provider_id, setting_key, setting_value, enabled)
		VALUES ($1, 'protocol.adaptive.allowed', $2::jsonb, TRUE)`,
		providerID, `["openai-completions","openai-responses","anthropic-messages"]`); err != nil {
		t.Fatalf("insert provider_settings: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO credentials (id, provider_id) VALUES ($1, $2)`,
		credentialID, providerID); err != nil {
		t.Fatalf("insert credential: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO models_canonical (id, canonical_name) VALUES ($1, 'adaptive-it-claude')`,
		canonicalID); err != nil {
		t.Fatalf("insert models_canonical: %v", err)
	}
	for i, rawModel := range []string{"claude-sonnet-5", "deepseek-v4-1-flash"} {
		pmID := int64(990001 + i)
		if _, err := pool.Exec(ctx, `
			INSERT INTO provider_models (id, raw_model_name, standardized_name, canonical_id)
			VALUES ($1, $2, $2, $3)`, pmID, rawModel, canonicalID); err != nil {
			t.Fatalf("insert provider_models %s: %v", rawModel, err)
		}
		if _, err := pool.Exec(ctx, `
			INSERT INTO credential_model_bindings (id, credential_id, provider_model_id)
			VALUES ($1, $2, $3)`, 990001+i, credentialID, pmID); err != nil {
			t.Fatalf("insert binding %s: %v", rawModel, err)
		}
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO routing_policy (id, tenant_id) VALUES (1, 'default')`); err != nil {
		t.Fatalf("insert routing_policy: %v", err)
	}

	// ---- 断言 -----------------------------------------------------------
	resetAdaptiveProbeCacheForTest()
	t.Cleanup(resetAdaptiveProbeCacheForTest)

	src := NewCredibilityNodeSource(pool, nil, nil)
	targets, err := src.DiscoverTargets(ctx, modelcredibility.ScopeAll)
	if err != nil {
		t.Fatalf("DiscoverTargets: %v", err)
	}
	if len(targets) != 2 {
		t.Fatalf("期望 2 个 target，实际 %d（%+v）", len(targets), targets)
	}

	got := map[string]string{}
	for _, tg := range targets {
		got[tg.RawModelName] = tg.Protocol
	}

	want := map[string]string{
		"claude-sonnet-5":     "anthropic-messages",
		"deepseek-v4-1-flash": "openai-completions",
	}
	for model, wantProto := range want {
		gotProto, ok := got[model]
		if !ok {
			t.Fatalf("target 缺少模型 %s（拿到 %+v）", model, got)
		}
		if gotProto != wantProto {
			t.Fatalf("模型 %s 的出站协议 = %q，期望 %q（target 协议未按模型消解：adaptive 选择器或基协议 fallback 都会红在这里）",
				model, gotProto, wantProto)
		}
	}
}
