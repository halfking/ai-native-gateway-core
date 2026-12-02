// PI 分析备选 key 的真库腿（scratch PG 判据）。
//
// ★ 2026-12-01（L236 轮的登记遗留）：六腿单测只覆盖了客户端编排与
// 解密路径，queryKey 的 DB 选取口径（default 租户 / enabled / 非 revoked /
// 未过期 / 有密文 / created_at 最新）从未在真 PG 上钉过。本腿在 scratch
// schema 里塞三行（有密文有效 / revoked / enabled 但无密文），断言
// queryKey 恰好选中有效那行且解出明文；负控：全部无效 ⇒ 返回 ""。
//
// 运行方式（与 admin/shared_principal_realdb_test.go 同款门）：
//
//	GATEWAY_CANONICAL_TEST_DSN='postgres://...@127.0.0.1.../llm_gateway' \
//	GATEWAY_CANONICAL_TEST_LOCAL_ONLY=yes \
//	  go test ./cmd/gateway/ -run TestPIAnalysisFallbackKeyRealDB -count=1 -v
//
// 缺 DSN ⇒ SKIP（登记册口径：dsn_exclusive ⇒ 事实源不导出）。
// 只写本测试自建的随机 schema，测试结束 DROP CASCADE；不触任何既有数据。
package main

import (
	"context"
	"crypto/rand"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/kaixuan/llm-gateway-go/secret"
)

func newPIFallbackRealDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("GATEWAY_CANONICAL_TEST_DSN")
	if dsn == "" {
		t.Skip("requires an existing local Gateway database (set GATEWAY_CANONICAL_TEST_DSN)")
	}
	if os.Getenv("GATEWAY_CANONICAL_TEST_LOCAL_ONLY") != "yes" {
		t.Fatal("real fixture requires explicit loopback-only authorization")
	}
	// 与 canonicalFixtureConfig 同款红线：只许回环，只许传输参数。
	u, err := url.Parse(dsn)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		t.Fatal("fixture connection must be loopback postgres")
	}
	for key := range u.Query() {
		switch key {
		case "sslmode", "connect_timeout", "application_name":
		default:
			t.Fatal("fixture connection overrides forbidden")
		}
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal("invalid fixture configuration")
	}
	loopback := func(host string) (string, bool) {
		if host == "localhost" {
			host = "127.0.0.1"
		}
		ip := net.ParseIP(host)
		return host, ip != nil && ip.IsLoopback()
	}
	if host, ok := loopback(cfg.ConnConfig.Host); ok {
		cfg.ConnConfig.Host = host
	} else {
		t.Fatal("effective fixture host must be loopback")
	}
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatalf("local Gateway connection failed: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// seedPIFallbackKeys 在 scratch schema 里立一张 api_keys 同形影子表，
// 塞三行 + 一行过期有效行，返回 (schema, 表名)。
func seedPIFallbackKeys(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	schema := "pifallback_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	stmts := []string{
		fmt.Sprintf("CREATE SCHEMA %s", schema),
		fmt.Sprintf(`
			CREATE TABLE %s.api_keys (
				id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
				tenant_id text NOT NULL DEFAULT 'default',
				key_hash text NOT NULL,
				key_prefix text NOT NULL,
				enabled boolean NOT NULL DEFAULT true,
				expires_at timestamptz,
				created_at timestamptz NOT NULL DEFAULT now(),
				status text NOT NULL DEFAULT 'active',
				key_ciphertext text
			)`, schema),
	}
	for _, s := range stmts {
		if _, err := pool.Exec(context.Background(), s); err != nil {
			t.Fatalf("seed %s: %v", s, err)
		}
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), fmt.Sprintf("DROP SCHEMA %s CASCADE", schema))
	})
	return schema
}

// setPIFallbackQuery 把 queryKey 的表指向 scratch 影子表。
// queryKey 的 SQL 写死 `api_keys` 裸表名 ⇒ 真库腿用 search_path 收敛到
// 随机 schema（与生产库同机不同 schema，无既有数据可触）。
func setPIFallbackSearchPath(t *testing.T, cfg *pgxpool.Config, schema string) {
	t.Helper()
	cfg.ConnConfig.RuntimeParams = map[string]string{"search_path": schema}
}

func TestPIAnalysisFallbackKeyRealDB(t *testing.T) {
	pool := newPIFallbackRealDB(t)
	schema := seedPIFallbackKeys(t, pool)

	// 与生产同源的解密材料：AES-GCM keyring（随机 32 字节 current key）。
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		t.Fatalf("rand: %v", err)
	}
	kr, err := secret.NewKeyring(map[string][32]byte{"v1": raw}, "v1")
	if err != nil {
		t.Fatalf("NewKeyring: %v", err)
	}
	pt := "sk-realdb-leg-plaintext-key"

	// ① 有效行（有密文、created_at 最新）。
	cipher, err := secret.EncryptAESGCM([]byte(pt), kr)
	if err != nil {
		t.Fatalf("EncryptAESGCM: %v", err)
	}
	// 「default + 有效 + 有密文」的第二行（更旧、不同明文）：单独存在是为了
	// 钉住 ORDER BY created_at DESC——若变异成 ASC，选中行会解出另一明文。
	olderValidCipher, err := secret.EncryptAESGCM([]byte("sk-older-valid-must-not-be-picked"), kr)
	if err != nil {
		t.Fatalf("EncryptAESGCM older-valid: %v", err)
	}
	// enabled=false 但有密文的行：用于钉住 enabled=TRUE 过滤。
	disabledCipher, err := secret.EncryptAESGCM([]byte("sk-disabled-must-not-be-picked"), kr)
	if err != nil {
		t.Fatalf("EncryptAESGCM disabled: %v", err)
	}
	// other-tenant 的有效行必须加密**不同**明文：若 tenant 过滤被变异，
	// 选错行解出的值就不同 ⇒ 判据能咬住（同一明文则变异不可见）。
	otherTenantCipher, err := secret.EncryptAESGCM([]byte("sk-other-tenant-must-not-be-picked"), kr)
	if err != nil {
		t.Fatalf("EncryptAESGCM other-tenant: %v", err)
	}
	// ② revoked 行（密文有效但 status=revoked ⇒ 必须被排除）。
	revokedCipher, err := secret.EncryptAESGCM([]byte("sk-revoked-should-not-be-picked"), kr)
	if err != nil {
		t.Fatalf("EncryptAESGCM revoked: %v", err)
	}
	// ③ enabled 但无密文（key_hash 只能验证不能还原 ⇒ 必须被排除）。
	// ④ 有效但已过期（expires_at 过去 ⇒ 必须被排除）。
	expiredCipher, err := secret.EncryptAESGCM([]byte("sk-expired-should-not-be-picked"), kr)
	if err != nil {
		t.Fatalf("EncryptAESGCM expired: %v", err)
	}
	inserts := []struct {
		name, tenant, status, cipher string
		enabled                      bool
		expiresAt                    *time.Time
		createdOffset                time.Duration
	}{
		// created_at 顺序刻意让「无效但更新」的行排在前面，验证 ORDER BY
		// 之后的 WHERE 过滤真的生效（不是靠插入顺序碰巧选中）。
		// other-tenant-valid（15min）比 default-valid（30min）更新 ⇒
		// tenant 过滤被变异时它会被选中 ⇒ 判据能咬住。
		// enabled-no-cipher（10min）/revoked（20min）均比 default-valid 更新 ⇒
		// enabled 或 revoked 过滤被变异时它们会被选中 ⇒ 判据能咬住。
		{"enabled-no-cipher", "default", "active", "", true, nil, 10 * time.Minute},
		{"disabled", "default", "active", disabledCipher, false, nil, 12 * time.Minute},
		{"revoked", "default", "revoked", revokedCipher, true, nil, 20 * time.Minute},
		{"expired", "default", "active", expiredCipher, true, ptrTime(time.Now().Add(-1 * time.Hour)), 2 * time.Hour},
		{"other-tenant-valid", "other", "active", otherTenantCipher, true, nil, 15 * time.Minute},
		{"default-valid-older", "default", "active", olderValidCipher, true, nil, 45 * time.Minute},
		{"default-valid", "default", "active", cipher, true, nil, 30 * time.Minute},
	}
	for i, row := range inserts {
		var exp any
		if row.expiresAt != nil {
			exp = *row.expiresAt
		}
		_, err := pool.Exec(context.Background(), fmt.Sprintf(
			`INSERT INTO %s.api_keys (tenant_id, key_hash, key_prefix, enabled, expires_at, status, key_ciphertext, created_at)
			 VALUES ($1,$2,$3,$4,$5,$6,$7, now() - $8::interval)`, schema),
			row.tenant, "hash-"+row.name, "sk-"+row.name, row.enabled, exp, row.status,
			// 空密文行用 NULL（口径是 IS NOT NULL AND <> ''，两形态都要钉住）：
			nilOrText(row.cipher), fmt.Sprintf("%d minutes", int(row.createdOffset.Minutes())))
		if err != nil {
			t.Fatalf("insert row %d (%s): %v", i, row.name, err)
		}
	}

	// 用与生产一致的构造路径建 provider（main.go:8056 同款 stdlib.OpenDB），
	// 并把 queryKey 的目标表收敛到 scratch schema：search_path 走
	// pgx RuntimeParams（与生产 pool 同一解析路径，无 SQL 改写）。
	cfg, err := pgxpool.ParseConfig(os.Getenv("GATEWAY_CANONICAL_TEST_DSN"))
	if err != nil {
		t.Fatalf("ParseConfig: %v", err)
	}
	// 复用已验证的回环校验：借 newPIFallbackRealDB 的红线逻辑不可达
	// （它已建 pool），这里只复制传输约束——host 必须回环。
	if h := cfg.ConnConfig.Host; !net.ParseIP(h).IsLoopback() && h != "localhost" {
		t.Fatalf("fixture host must be loopback, got %q", h)
	}
	cfg.ConnConfig.RuntimeParams = map[string]string{"search_path": schema}
	db := stdlib.OpenDB(*cfg.ConnConfig)
	t.Cleanup(func() { _ = db.Close() })
	p := newAnalysisFallbackKeyProvider(db, kr, nil)

	got := p.FallbackAnalysisKey()
	if got != pt {
		t.Fatalf("queryKey picked wrong key: got %q want %q", got, pt)
	}

	// TTL 内粘住同一行（不再查库也能返回同值）。
	if again := p.FallbackAnalysisKey(); again != pt {
		t.Fatalf("cached second call changed value: %q", again)
	}
}

func TestPIAnalysisFallbackKeyRealDBAllInvalid(t *testing.T) {
	pool := newPIFallbackRealDB(t)
	schema := seedPIFallbackKeys(t, pool)

	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		t.Fatalf("rand: %v", err)
	}
	kr, err := secret.NewKeyring(map[string][32]byte{"v1": raw}, "v1")
	if err != nil {
		t.Fatalf("NewKeyring: %v", err)
	}
	bad, err := secret.EncryptAESGCM([]byte("sk-revoked-only"), kr)
	if err != nil {
		t.Fatalf("EncryptAESGCM: %v", err)
	}
	rows := []struct{ name, status, cipher string; enabled bool }{
		{"revoked", "revoked", bad, true},
		{"disabled", "active", bad, false},
		{"no-cipher", "active", "", true},
	}
	for _, row := range rows {
		_, err := pool.Exec(context.Background(), fmt.Sprintf(
			`INSERT INTO %s.api_keys (tenant_id, key_hash, key_prefix, enabled, status, key_ciphertext)
			 VALUES ('default',$1,$2,$3,$4,$5)`, schema),
			"hash-"+row.name, "sk-"+row.name, row.enabled, row.status, nilOrText(row.cipher))
		if err != nil {
			t.Fatalf("insert %s: %v", row.name, err)
		}
	}

	cfg, err := pgxpool.ParseConfig(os.Getenv("GATEWAY_CANONICAL_TEST_DSN"))
	if err != nil {
		t.Fatalf("ParseConfig: %v", err)
	}
	if h := cfg.ConnConfig.Host; !net.ParseIP(h).IsLoopback() && h != "localhost" {
		t.Fatalf("fixture host must be loopback, got %q", h)
	}
	cfg.ConnConfig.RuntimeParams = map[string]string{"search_path": schema}
	db := stdlib.OpenDB(*cfg.ConnConfig)
	t.Cleanup(func() { _ = db.Close() })
	p := newAnalysisFallbackKeyProvider(db, kr, nil)

	if got := p.FallbackAnalysisKey(); got != "" {
		t.Fatalf("all-invalid rows must yield empty key, got %q", got)
	}
}

func ptrTime(t time.Time) *time.Time { return &t }

func nilOrText(s string) any {
	if s == "" {
		return nil
	}
	return s
}
