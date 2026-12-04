package litecatalog

// litecatalog 包单测：CGO 开启时真开 SQLite（OpenSQLite 自带建表），
// 用真实 Fernet 加密凭据落库；CGO 关闭时跳过（环境限制）。
//
// 负控设计（绿灯必须能被打红）：
//   - TestGetCandidates_FailClosed_BadCipher：故意落一条非 Fernet 密文，
//     该候选必须从候选集中消失，其余候选不受影响；
//   - TestGetCandidates_TextExcludesEmbedding：embedding 登记模型在 text
//     请求下必须无候选（211 事故语义，判据同源 provider.ModalityAccepts）；
//     正控：同一绑定以 embedding 模态请求时有候选——证明排除来自模态判决
//     而非目录接线（负控不转红 = 目录根本没接通）；
//   - TestModelModalityMismatch_RoutableIgnoringModality：全部绑定不可路由时
//     不得诊断模态（判决顺序：先「可路由」后「能不能服务」，顺序换反即红）。
//
// schema 事实（models.canonical_name UNIQUE）：一个模型名只有一行 models，
// 模态登记在 models 行上；「多凭据」= 多条 credential_model_bindings 指向
// 同一 models 行（模态共享），不是每绑定各自带模态。

import (
	"context"
	"database/sql"
	"encoding/base64"
	"path/filepath"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/provider"
	"github.com/kaixuan/llm-gateway-go/secret"
	sqlitestore "github.com/kaixuan/llm-gateway-go/storage/sqlite"
)

const testSecretKey = "unit-test-secret-key-for-litecatalog"

// testCatalogKey 是显式凭据钥匙：FernetKeyFromSecret 要求 base64 解码后
// 恰 32 字节 ⇒ 用固定 32 字节原料现场编码（与部署形态「运营者粘贴 32 字节
// base64 钥匙」同形）。
var testCatalogKey = base64.URLEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))

// newTestResolver 打开临时 SQLite 并返回（litecatalog.Resolver, *sql.DB）。
func newTestResolver(t *testing.T) (*Resolver, *sql.DB) {
	t.Helper()
	db, err := sqlitestore.OpenSQLite(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Skipf("sqlite driver unavailable in this build: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	res := NewResolver(db, testSecretKey, testCatalogKey, 2*time.Second)
	if !res.Enabled() {
		t.Fatal("resolver should be enabled with a live db")
	}
	return res, db
}

// seedProvider 落共享 provider（幂等：同测试多凭据复用）。
func seedProvider(t *testing.T, db *sql.DB) {
	t.Helper()
	now := time.Now().Unix()
	mustExec(t, db, `INSERT OR IGNORE INTO providers (id,name,base_url,protocol,disabled,metadata_json,created_at,updated_at)
		VALUES ('prov-1','testprov','http://127.0.0.1:1/v1','openai',0,'{"catalog_code":"kaixuan"}',?,?)`, now, now)
}

// seedModel 落一行 models（modality 传实际登记值；空串落 NULL ⇒ resolver 按
// text 归一）。
func seedModel(t *testing.T, db *sql.DB, modelID, canonicalName, modality string) {
	t.Helper()
	now := time.Now().Unix()
	if modality == "" {
		mustExec(t, db, `INSERT INTO models (id,canonical_name,modality,context_window,created_at,updated_at)
			VALUES (?,?,NULL,8192,?,?)`, modelID, canonicalName, now, now)
		return
	}
	mustExec(t, db, `INSERT INTO models (id,canonical_name,modality,context_window,created_at,updated_at)
		VALUES (?,?,?,?,?,?)`, modelID, canonicalName, modality, 8192, now, now)
}

// seedCredential 落一行凭据。encryptionKey 为空 ⇒ encrypted_key 落非 Fernet
// 垃圾密文（fail-closed 负控用）。
func seedCredential(t *testing.T, db *sql.DB, credID string, priority int, encryptionKey string) {
	t.Helper()
	now := time.Now().Unix()
	var enc []byte
	if encryptionKey != "" {
		tok, err := secret.EncryptFernet([]byte(encryptionKey), mustTestFernetKey(t))
		if err != nil {
			t.Fatalf("encrypt fixture key: %v", err)
		}
		enc = tok
	} else {
		enc = []byte("not-a-valid-fernet-token")
	}
	mustExec(t, db, `INSERT INTO credentials (id,tenant_id,provider_id,encrypted_key,priority,status,created_at,updated_at)
		VALUES (?,?,?,?,?,'active',?,?)`, credID, "default", "prov-1", enc, priority, now, now)
}

// seedBinding 落一条凭据-模型绑定。
func seedBinding(t *testing.T, db *sql.DB, credID, modelID string) {
	t.Helper()
	mustExec(t, db, `INSERT INTO credential_model_bindings (credential_id,model_id,available,created_at)
		VALUES (?,?,1,?)`, credID, modelID, time.Now().Unix())
}

// mustTestFernetKey 与 NewResolver 同链构造钥匙（FernetKeyFromSecret：
// 显式钥匙优先，无显式钥匙时取 sha256(secretKey) 的 URL-safe base64）。
func mustTestFernetKey(t *testing.T) []byte {
	t.Helper()
	key, err := secret.FernetKeyFromSecret(testSecretKey, testCatalogKey)
	if err != nil {
		t.Fatalf("fernet key: %v", err)
	}
	return key
}

func mustExec(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.Exec(q, args...); err != nil {
		t.Fatalf("exec %q: %v", q, err)
	}
}

// mustEncrypt 测试辅助：用测试钥匙链加密明文。
func mustEncrypt(t *testing.T, plaintext string) []byte {
	t.Helper()
	tok, err := secret.EncryptFernet([]byte(plaintext), mustTestFernetKey(t))
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	return tok
}

func TestGetCandidates_ProjectionAndOrder(t *testing.T) {
	res, db := newTestResolver(t)
	ctx := context.Background()

	seedProvider(t, db)
	seedModel(t, db, "m-glm", "glm-5.3", "text")
	seedCredential(t, db, "cred-a", 50, "key-for-a")
	seedCredential(t, db, "cred-b", 10, "key-for-b")
	seedBinding(t, db, "cred-a", "m-glm")
	seedBinding(t, db, "cred-b", "m-glm")

	cands, policy, err := res.GetCandidates(ctx, "GLM-5.3", "", "default")
	if err != nil {
		t.Fatalf("GetCandidates: %v", err)
	}
	if policy == nil {
		t.Fatal("policy must not be nil")
	}
	if len(cands) != 2 {
		t.Fatalf("want 2 candidates, got %d", len(cands))
	}
	if cands[0].ManualPriority != 10 || cands[1].ManualPriority != 50 {
		t.Fatalf("priority order wrong: %d then %d", cands[0].ManualPriority, cands[1].ManualPriority)
	}
	// 投影断言：大小写归一命中、BaseURL 尾斜杠剥离、协议/catalog_code/模型名/APIKey。
	c0 := cands[0]
	if c0.CredentialID != stableID("cred-b") {
		t.Fatalf("CredentialID mapping wrong: %d", c0.CredentialID)
	}
	if c0.BaseURL != "http://127.0.0.1:1/v1" || c0.Protocol != "openai" || c0.CatalogCode != "kaixuan" {
		t.Fatalf("projection wrong: %+v", c0)
	}
	if c0.RawModel != "glm-5.3" || c0.StandardizedName != "glm-5.3" {
		t.Fatalf("model name wrong: %q / %q", c0.RawModel, c0.StandardizedName)
	}
	if c0.APIKey != "key-for-b" {
		t.Fatal("APIKey must be the decrypted plaintext")
	}
	if !c0.Routable || c0.CircuitState != "closed" || c0.StreamMode != provider.StreamModeBoth {
		t.Fatalf("routability flags wrong: %+v", c0)
	}
	if c0.ContextWindow == nil || *c0.ContextWindow != 8192 {
		t.Fatalf("context window projection wrong: %v", c0.ContextWindow)
	}
}

// TestGetCandidates_RoutingProjectionDefaults：Tier/Weight/BillingMode 必须取
// PG 投影同款 COALESCE 默认（client.go 候选 SQL：tier→2 / weight→100 /
// billing_mode→'per_token'）。★ Tier 是承重断言：router.planByTier 按
// tierOrder={1,2,3,9} 分桶，Tier=0 不落任何桶被静默丢弃 ⇒ 候选 1→0、
// 转发 503（2026-12-05 部署实测根因；修复前本测试必须红）。
func TestGetCandidates_RoutingProjectionDefaults(t *testing.T) {
	res, db := newTestResolver(t)
	ctx := context.Background()

	seedProvider(t, db)
	seedModel(t, db, "m-tier", "model-tier", "text")
	seedCredential(t, db, "cred-tier", 10, "tier-key")
	seedBinding(t, db, "cred-tier", "m-tier")

	cands, _, err := res.GetCandidates(ctx, "model-tier", "", "default")
	if err != nil {
		t.Fatalf("GetCandidates: %v", err)
	}
	if len(cands) != 1 {
		t.Fatalf("want 1 candidate, got %d", len(cands))
	}
	c := cands[0]
	if c.Tier != 2 {
		t.Fatalf("Tier must default to 2 (a tierOrder bucket), got %d — Tier=0 is silently dropped by planByTier", c.Tier)
	}
	if c.Weight != 100 {
		t.Fatalf("Weight must default to 100, got %d", c.Weight)
	}
	if c.BillingMode != "per_token" {
		t.Fatalf("BillingMode must default to per_token, got %q", c.BillingMode)
	}
}

// TestGetCandidates_FailClosed_BadCipher：坏密文候选必须被剔除且不影响其他候选。
func TestGetCandidates_FailClosed_BadCipher(t *testing.T) {
	res, db := newTestResolver(t)
	ctx := context.Background()

	seedProvider(t, db)
	seedModel(t, db, "m-ok", "model-ok", "text")
	seedModel(t, db, "m-bad", "model-bad", "text")
	seedCredential(t, db, "cred-good", 10, "good-key")
	seedCredential(t, db, "cred-bad", 5, "") // 垃圾密文，priority 更小
	seedBinding(t, db, "cred-good", "m-ok")
	seedBinding(t, db, "cred-bad", "m-bad")

	cands, _, err := res.GetCandidates(ctx, "model-ok", "", "default")
	if err != nil {
		t.Fatalf("GetCandidates: %v", err)
	}
	if len(cands) != 1 || cands[0].RawModel != "model-ok" {
		t.Fatalf("fail-closed broken: want only model-ok, got %+v", cands)
	}
	// 坏密文模型本身：零候选 + ModelKnown 仍为 true（知道但不路由）。
	candsBad, _, err := res.GetCandidates(ctx, "model-bad", "", "default")
	if err != nil {
		t.Fatalf("GetCandidates(bad): %v", err)
	}
	if len(candsBad) != 0 {
		t.Fatalf("bad cipher must yield zero routable candidates, got %d", len(candsBad))
	}
	if !res.ModelKnown(ctx, "model-bad") {
		t.Fatal("ModelKnown must be true for a bad-cipher binding (known but not routable)")
	}
}

// TestGetCandidates_TextExcludesEmbedding：211 事故语义在 lite 等价面成立。
func TestGetCandidates_TextExcludesEmbedding(t *testing.T) {
	res, db := newTestResolver(t)
	ctx := context.Background()

	seedProvider(t, db)
	seedModel(t, db, "m-emb", "qwen3-embedding", "embedding")
	seedCredential(t, db, "cred-emb", 50, "emb-key")
	seedBinding(t, db, "cred-emb", "m-emb")

	cands, _, err := res.GetCandidates(ctx, "qwen3-embedding", "", "default")
	if err != nil {
		t.Fatalf("GetCandidates: %v", err)
	}
	if len(cands) != 0 {
		t.Fatalf("text request must NOT route to embedding-registered model, got %d", len(cands))
	}
	// 正控：embedding 模态请求能拿到候选 ⇒ 证明排除来自模态判决而非接线。
	byMod, _, err := res.GetCandidatesByModality(ctx, "qwen3-embedding", "", "default", "embedding")
	if err != nil {
		t.Fatalf("GetCandidatesByModality: %v", err)
	}
	if len(byMod) != 1 {
		t.Fatalf("embedding request should match embedding-registered binding, got %d", len(byMod))
	}
}

// TestGetCandidates_MultiCredentialSameModel：schema 里 canonical_name UNIQUE，
// 多凭据绑同一 models 行；两条都返回且按 priority 排序。
func TestGetCandidates_MultiCredentialSameModel(t *testing.T) {
	res, db := newTestResolver(t)
	ctx := context.Background()

	seedProvider(t, db)
	seedModel(t, db, "m-multi", "model-multi", "text")
	seedCredential(t, db, "cred-m1", 50, "k1")
	seedCredential(t, db, "cred-m2", 20, "k2")
	seedBinding(t, db, "cred-m1", "m-multi")
	seedBinding(t, db, "cred-m2", "m-multi")

	cands, _, err := res.GetCandidates(ctx, "model-multi", "", "default")
	if err != nil {
		t.Fatalf("GetCandidates: %v", err)
	}
	if len(cands) != 2 {
		t.Fatalf("want 2 candidates, got %d", len(cands))
	}
	if cands[0].CredentialID != stableID("cred-m2") || cands[1].CredentialID != stableID("cred-m1") {
		t.Fatalf("order wrong: want cred-m2(20) first, got %d then %d", cands[0].ManualPriority, cands[1].ManualPriority)
	}
}

// TestModelModalityMismatch_Decision：判决表（顺序承重）。
func TestModelModalityMismatch_Decision(t *testing.T) {
	res, db := newTestResolver(t)
	ctx := context.Background()

	seedProvider(t, db)
	seedModel(t, db, "m-vis", "model-vis", "vision")
	seedModel(t, db, "m-t", "model-t", "text")
	seedCredential(t, db, "cred-v", 50, "kv")
	seedCredential(t, db, "cred-t", 50, "kt")
	seedBinding(t, db, "cred-v", "m-vis")
	seedBinding(t, db, "cred-t", "m-t")

	// text 模型 + vision 请求 ⇒ mismatch。
	mm, err := res.ModelModalityMismatch(ctx, "model-t", "", "default", "vision")
	if err != nil {
		t.Fatalf("diag: %v", err)
	}
	if mm == nil || mm.RequestedModality != "vision" || mm.RegisteredModality != "text" {
		t.Fatalf("want mismatch(vision,text), got %+v", mm)
	}
	// vision 模型 + vision 请求 ⇒ nil。
	mm, err = res.ModelModalityMismatch(ctx, "model-vis", "", "default", "vision")
	if err != nil {
		t.Fatalf("diag: %v", err)
	}
	if mm != nil {
		t.Fatalf("matching modality must not diagnose, got %+v", mm)
	}
	// 目录外的模型 ⇒ nil（known=false，先于模态判决）。
	mm, err = res.ModelModalityMismatch(ctx, "no-such-model", "", "default", "vision")
	if err != nil || mm != nil {
		t.Fatalf("unknown model must diagnose nothing, got %+v err=%v", mm, err)
	}
}

// TestModelModalityMismatch_RoutableIgnoringModality：全部绑定不可路由
// （坏密文）时不得诊断模态——「暂时没东西可路由」不是模态问题。
// 判决顺序负控：把「可路由」检查去掉这条就红。
func TestModelModalityMismatch_RoutableIgnoringModality(t *testing.T) {
	res, db := newTestResolver(t)
	ctx := context.Background()

	seedProvider(t, db)
	seedModel(t, db, "m-bad", "model-bad", "text")
	seedCredential(t, db, "cred-bad", 50, "") // 垃圾密文 ⇒ routable=false
	seedBinding(t, db, "cred-bad", "m-bad")

	mm, err := res.ModelModalityMismatch(ctx, "model-bad", "", "default", "vision")
	if err != nil {
		t.Fatalf("diag: %v", err)
	}
	if mm != nil {
		t.Fatalf("unroutable model must not diagnose modality, got %+v", mm)
	}
}

// TestCacheInvalidatedAfterCatalogChange：TTL 过后目录变更必须可见（非投毒缓存）。
func TestCacheInvalidatedAfterCatalogChange(t *testing.T) {
	res, db := newTestResolver(t)
	ctx := context.Background()

	seedProvider(t, db)
	seedModel(t, db, "m-c", "model-cache", "text")
	seedCredential(t, db, "cred-c", 50, "k")
	seedBinding(t, db, "cred-c", "m-c")

	if !res.ModelKnown(ctx, "model-cache") {
		t.Fatal("model should be known")
	}
	// TTL 内新增绑定对已缓存模型不可见（记录降级：2s TTL 内的写入不可见是设计内）。
	seedCredential(t, db, "cred-d", 10, "kd")
	seedBinding(t, db, "cred-d", "m-c")
	cands, _, err := res.GetCandidates(ctx, "model-cache", "", "default")
	if err != nil {
		t.Fatalf("cached read: %v", err)
	}
	if len(cands) != 1 {
		t.Fatalf("within TTL the cached single-candidate view must hold, got %d", len(cands))
	}
	// TTL 过后必须可见。
	time.Sleep(2100 * time.Millisecond)
	cands, _, err = res.GetCandidates(ctx, "model-cache", "", "default")
	if err != nil {
		t.Fatalf("post-ttl read: %v", err)
	}
	if len(cands) != 2 {
		t.Fatalf("after TTL the new binding must appear, want 2 candidates got %d", len(cands))
	}
	if cands[0].ManualPriority != 10 {
		t.Fatalf("post-ttl order wrong: first should be priority 10, got %d", cands[0].ManualPriority)
	}
}
