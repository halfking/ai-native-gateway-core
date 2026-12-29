// supplier_credential_crud_realdb_test.go — 供应商凭据 CRUD / Rotate 的
// **落库路径端到端验收**（真实 PostgreSQL）。
//
// ★ 为什么需要这一层 ★：
//
//　Phase 2 的 `admin/supplier_credential_lifecycle_test.go` 覆盖的是
//　**落库之前**的契约层（入参 400 / 方法 405 / 路径 400 / 权限 403）。
//　而凭据的**真实生命周期**（建 → 读 → 改 → 轮换 → 删）落在 SQL 侧，
//　那里有**本文件才覆盖**的东西：
//
//	① `credentials_unique_provider_label` 约束（provider_id, tenant_id, label）
//	② `credentials_status_check` 约束（含 'deleted' 终态）
//	③ `revision` 触发器（`UPDATE … RETURNING revision`）
//	④ `secret_ciphertext` 的加密→落库→解密→掩码**往返**
//	⑤ 软删除语义（status='deleted' + lifecycle_status='retired'，行仍在表里）
//	⑥ 幂等删除（已删再删仍 200）
//
// ★ 为什么用 build tag 而不是靠环境变量跳过 ★：
//
//　本仓既有真库测试（`admin/usage_enhanced_test.go` 的 `testDB`）在
//　`TEST_DATABASE_URL` 未设时**静默 SKIP 并被 `go test` 记成绿**
//　（仓库第二轮审计已就「空测假绿」专项修过一轮，但该文件仍在）。
//　⇒ 本文件用 `//go:build integration` **显式隔离**：
//　默认 `go test ./admin/` **不跑**本文件（⇒ 不产生假绿），
//　要跑必须显式 `-tags=integration` + 提供 DSN。
//
// ★ 环境准备 ★：
//
//	source scripts/audit/datasource_env.sh "postgres://…@127.0.0.1:15432/llm_gateway_credtest?sslmode=disable"
//	go test -tags=integration ./admin/ -run TestSupplierCredentialCRUD -count=1 -v
//
//　★ DSN 未设时本文件**整包 SKIP 并在输出里说明**（不是静默绿）★。
//
//go:build integration

package admin

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// supplierCRUDTestDBURL 返回真库 DSN；未设则返回空串。
func supplierCRUDTestDBURL() string {
	for _, name := range []string{"TEST_DATABASE_URL", "TEST_PG_DSN", "TEST_DB_URL"} {
		if v := strings.TrimSpace(os.Getenv(name)); v != "" {
			return v
		}
	}
	return ""
}

// supplierCRUDTestPool 建一个连到真库的连接池。
//
// ★ 失败即 FAIL（不是 SKIP）★：DSN 已给却连不上 ⇒ 是**环境问题**，
// 　必须暴露出来 ⇒ 否则「DSN 写错了」会被读成「测试绿」。
func supplierCRUDTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := supplierCRUDTestDBURL()
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL 未设 —— 本文件是真实库腿，未连库（不构成证据）")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("连接测试库失败（DSN 给了但连不上 ⇒ 环境问题，必须暴露）: %v", err)
	}
	t.Cleanup(pool.Close)
	if err := pool.Ping(ctx); err != nil {
		t.Fatalf("ping 测试库失败: %v", err)
	}
	return pool
}

// supplierCRUDTestHandler 造一个带 DB 与加密密钥的 Handler。
func supplierCRUDTestHandler(t *testing.T, pool *pgxpool.Pool) *Handler {
	t.Helper()
	sum := sha256.Sum256([]byte("supplier-credential-crud-realdb-test-key-2026-12-30"))
	return &Handler{db: pool, encKey: sum[:]}
}

// supplierCRUDSeedProvider 在测试库建一个供应商行，返回其 ID。
//
// ★ 清理用 t.Cleanup ★：删测试行 ⇒ 不留残留。
// ★ label/code 唯一化 ★：用测试名派生，避免与既有行撞
// 　（providers 有 UNIQUE (tenant_id, code)）。
func supplierCRUDSeedProvider(t *testing.T, pool *pgxpool.Pool, code, protocol string) int {
	t.Helper()
	ctx := context.Background()
	var id int
	err := pool.QueryRow(ctx, `
		INSERT INTO providers (tenant_id, code, display_name, protocol, base_url, kind, category, enabled)
		VALUES ('default', $1, $1, $2, 'https://example.invalid/v1', 'cloud', 'official', false)
		RETURNING id
	`, code, protocol).Scan(&id)
	if err != nil {
		t.Fatalf("插入测试供应商失败: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM providers WHERE id = $1`, id)
	})
	return id
}

// supplierCRUDSeedProviderModel 建一条 provider_models 行，返回其 ID。
//
// ★ 为什么需要它 ★：轮换（rotate-primary-key）要求 `raw_model_name`
// 　**已绑定**到该凭据 ⇒ 端到端测试必须先造出这个绑定。
func supplierCRUDSeedProviderModel(t *testing.T, pool *pgxpool.Pool, providerID int, rawModelName string) int {
	t.Helper()
	ctx := context.Background()
	var id int
	err := pool.QueryRow(ctx, `
		INSERT INTO provider_models (provider_id, tenant_id, raw_model_name, canonical_raw_name, available)
		VALUES ($1, 'default', $2, $2, true)
		RETURNING id
	`, providerID, rawModelName).Scan(&id)
	if err != nil {
		t.Fatalf("插入测试 provider_model 失败: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(),
			`DELETE FROM credential_model_bindings WHERE provider_model_id = $1`, id)
		_, _ = pool.Exec(context.Background(), `DELETE FROM provider_models WHERE id = $1`, id)
	})
	return id
}

// supplierCRUDBindModel 把模型绑定到凭据上。
//
// ★ 列口径（实测自真实库）★：`credential_model_bindings` **没有**
// 　`tenant_id` 列；`routing_tier`／`weight` 是 **smallint**（不是 text/float）。
func supplierCRUDBindModel(t *testing.T, pool *pgxpool.Pool, credID, modelID int) {
	t.Helper()
	_, err := pool.Exec(context.Background(), `
		INSERT INTO credential_model_bindings (credential_id, provider_model_id, routing_tier, weight)
		VALUES ($1, $2, 2, 100)
		ON CONFLICT (credential_id, provider_model_id) DO NOTHING
	`, credID, modelID)
	if err != nil {
		t.Fatalf("绑定模型失败: %v", err)
	}
}

// supplierCRUDDo 发一个请求给 handleProviderCredentials 并返回 recorder。
func supplierCRUDDo(t *testing.T, h *Handler, method, path, body, credPath string, providerID int) *httptest.ResponseRecorder {
	t.Helper()
	var req *http.Request
	if body == "" {
		req = httptest.NewRequest(method, path, nil)
	} else {
		req = httptest.NewRequest(method, path, strings.NewReader(body))
	}
	rr := httptest.NewRecorder()
	h.handleProviderCredentials(rr, req, providerID, credPath)
	return rr
}

// supplierCRUDDecodeJSON 把响应体解到 map。
func supplierCRUDDecodeJSON(t *testing.T, rr *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatalf("响应不是合法 JSON: %v (%s)", err, rr.Body.String())
	}
	return out
}

// TestSupplierCredentialCRUDLifecycle 覆盖**单个供应商**的完整凭据生命周期：
//
//	Create → List → Update → Rotate → Delete
//
// ★ 为什么这条是本文件的核心 ★：它是「6 操作 × 供应商」矩阵的
// 　**最小完整单元** —— 只有把一个供应商走通，才能把它复制到 40 个。
// 　且它同时钉住了**跨操作的持久化契约**（version/revision 单调、软删除、
// 　幂等、掩码形态、密文往返）。
func TestSupplierCredentialCRUDLifecycle(t *testing.T) {
	pool := supplierCRUDTestPool(t)
	h := supplierCRUDTestHandler(t, pool)

	providerID := supplierCRUDSeedProvider(t, pool,
		"credtest-"+fmt.Sprint(time.Now().UnixNano()), "openai-completions")

	// ── Create ──
	const secret = "sk-proj-" + "0123456789abcdef0123456789abcdef0123456789abcdef"
	createBody := fmt.Sprintf(`{"api_key":%q,"label":"lifecycle-label"}`, secret)
	rr := supplierCRUDDo(t, h, http.MethodPost,
		fmt.Sprintf("/api/providers/%d/credentials", providerID), createBody, "", providerID)
	if rr.Code != http.StatusOK {
		t.Fatalf("create: expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	created := supplierCRUDDecodeJSON(t, rr)
	credID, ok := created["id"].(float64)
	if !ok || credID <= 0 {
		t.Fatalf("create: response has no usable id: %s", rr.Body.String())
	}
	credIDInt := int(credID)
	if msg, _ := created["message"].(string); msg != "ok" {
		t.Fatalf("create: message = %q, want \"ok\"", msg)
	}

	// 密文不得是明文落库（★ 这是「凭据明文」保护的核心断言 ★）。
	var ciphertext []byte
	if err := pool.QueryRow(context.Background(),
		`SELECT secret_ciphertext FROM credentials WHERE id = $1`, credIDInt).Scan(&ciphertext); err != nil {
		t.Fatalf("读取落库密文失败: %v", err)
	}
	if len(ciphertext) == 0 {
		t.Fatalf("create: secret_ciphertext 为空")
	}
	if strings.Contains(string(ciphertext), secret) {
		t.Fatalf("create: 明文密钥落进了 secret_ciphertext")
	}

	// ── List（掩码形态 + 无明文）──
	rr = supplierCRUDDo(t, h, http.MethodGet,
		fmt.Sprintf("/api/providers/%d/credentials", providerID), "", "", providerID)
	if rr.Code != http.StatusOK {
		t.Fatalf("list: expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	if strings.Contains(rr.Body.String(), secret) {
		t.Fatalf("list: 响应体泄露了明文密钥")
	}
	var listed []struct {
		ID        int     `json:"id"`
		Label     string  `json:"label"`
		KeyMasked *string `json:"key_masked"`
		KeyErr    *string `json:"key_mask_error"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &listed); err != nil {
		t.Fatalf("list: 响应不是凭据数组: %v (%s)", err, rr.Body.String())
	}
	if len(listed) != 1 {
		t.Fatalf("list: 期望 1 条凭据，实际 %d 条 (%s)", len(listed), rr.Body.String())
	}
	if listed[0].ID != credIDInt {
		t.Fatalf("list: id = %d, want %d", listed[0].ID, credIDInt)
	}
	if listed[0].KeyErr != nil {
		t.Fatalf("list: key_mask_error = %v（解密失败）", *listed[0].KeyErr)
	}
	if listed[0].KeyMasked == nil {
		t.Fatalf("list: key_masked 为 nil")
	}
	// 掩码必须是「前 4 ... 后 4」，且不含中段。
	if want := secret[:4] + "..." + secret[len(secret)-4:]; *listed[0].KeyMasked != want {
		t.Fatalf("list: key_masked = %q, want %q", *listed[0].KeyMasked, want)
	}
	if strings.Contains(*listed[0].KeyMasked, "0123456789abcdef") {
		t.Fatalf("list: 掩码泄露了密钥中段")
	}

	// ── Update（revision 必须递增）──
	rr = supplierCRUDDo(t, h, http.MethodPatch,
		fmt.Sprintf("/api/providers/%d/credentials/%d", providerID, credIDInt),
		`{"label":"lifecycle-label-updated","notes":"crud-e2e"}`, strconvItoa(credIDInt), providerID)
	if rr.Code != http.StatusOK {
		t.Fatalf("update: expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	updated := supplierCRUDDecodeJSON(t, rr)
	if updated["message"] != "updated" {
		t.Fatalf("update: message = %v, want \"updated\"", updated["message"])
	}
	revisionAfterUpdate, ok := updated["revision"].(float64)
	if !ok {
		t.Fatalf("update: 响应无 revision: %s", rr.Body.String())
	}
	var revisionInDB int64
	if err := pool.QueryRow(context.Background(),
		`SELECT revision FROM credentials WHERE id = $1`, credIDInt).Scan(&revisionInDB); err != nil {
		t.Fatalf("update: 读 revision 失败: %v", err)
	}
	if revisionInDB != int64(revisionAfterUpdate) {
		t.Fatalf("update: 响应 revision=%d 与库内 revision=%d 不一致",
			int64(revisionAfterUpdate), revisionInDB)
	}
	if revisionInDB <= 0 {
		t.Fatalf("update: revision 未递增（= %d）⇒ 触发器没生效", revisionInDB)
	}
	var labelInDB string
	if err := pool.QueryRow(context.Background(),
		`SELECT label FROM credentials WHERE id = $1`, credIDInt).Scan(&labelInDB); err != nil {
		t.Fatalf("update: 读 label 失败: %v", err)
	}
	if labelInDB != "lifecycle-label-updated" {
		t.Fatalf("update: 库内 label = %q, want %q", labelInDB, "lifecycle-label-updated")
	}

	// ── Rotate（主密钥轮换 ⇒ 密文变化、掩码变化）──
	//
	// ★ 契约（实测）★：`POST .../rotate-primary-key` **必须**带
	//　`raw_model_name`（缺则 400「api_key and raw_model_name required」），
	//　带了就还要过「模型绑定存在性」校验
	//　（admin/provider_credential.go:1051-1065）。
	//　⇒ 本测试先建一条模型绑定，再轮换。
	const secret2 = "sk-proj-" + "fedcba9876543210fedcba9876543210fedcba9876543210"

	modelID := supplierCRUDSeedProviderModel(t, pool, providerID, "gpt-4o")
	supplierCRUDBindModel(t, pool, credIDInt, modelID)

	rr = supplierCRUDDo(t, h, http.MethodPost,
		fmt.Sprintf("/api/providers/%d/credentials/%d/rotate-primary-key", providerID, credIDInt),
		fmt.Sprintf(`{"api_key":%q,"raw_model_name":"gpt-4o"}`, secret2),
		strconvItoa(credIDInt)+"/rotate-primary-key", providerID)
	// Rotate 走 202（已受理，探针异步排队）。
	if rr.Code != http.StatusAccepted && rr.Code != http.StatusOK {
		t.Fatalf("rotate: expected 202/200, got %d: %s", rr.Code, rr.Body.String())
	}
	if strings.Contains(rr.Body.String(), secret2) {
		t.Fatalf("rotate: 响应体泄露了新的明文密钥")
	}
	var ciphertext2 []byte
	if err := pool.QueryRow(context.Background(),
		`SELECT secret_ciphertext FROM credentials WHERE id = $1`, credIDInt).Scan(&ciphertext2); err != nil {
		t.Fatalf("rotate: 读落库密文失败: %v", err)
	}
	if string(ciphertext) == string(ciphertext2) {
		t.Fatalf("rotate: 密文未变化 ⇒ 主密钥没有真的被轮换")
	}
	if strings.Contains(string(ciphertext2), secret2) {
		t.Fatalf("rotate: 新明文密钥落进了 secret_ciphertext")
	}

	// ── Rotate 负控：未绑定的 raw_model_name 必须被拒（400）──
	rr = supplierCRUDDo(t, h, http.MethodPost,
		fmt.Sprintf("/api/providers/%d/credentials/%d/rotate-primary-key", providerID, credIDInt),
		`{"api_key":"sk-proj-unbound-model-000000000000000000000000","raw_model_name":"no-such-model"}`,
		strconvItoa(credIDInt)+"/rotate-primary-key", providerID)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("rotate with unbound model: expected 400, got %d: %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "not bound") {
		t.Fatalf("rotate with unbound model: 400 应说明「未绑定」，got: %s", rr.Body.String())
	}

	// ── Delete（软删除 + 终态）──
	rr = supplierCRUDDo(t, h, http.MethodDelete,
		fmt.Sprintf("/api/providers/%d/credentials/%d", providerID, credIDInt),
		"", strconvItoa(credIDInt), providerID)
	if rr.Code != http.StatusOK {
		t.Fatalf("delete: expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	deleted := supplierCRUDDecodeJSON(t, rr)
	if deleted["new_status"] != "deleted" {
		t.Fatalf("delete: new_status = %v, want \"deleted\"", deleted["new_status"])
	}
	var status, lifecycle string
	if err := pool.QueryRow(context.Background(),
		`SELECT status, lifecycle_status FROM credentials WHERE id = $1`, credIDInt).
		Scan(&status, &lifecycle); err != nil {
		t.Fatalf("delete: 读取行失败（软删除应保留行供审计）: %v", err)
	}
	if status != "deleted" {
		t.Fatalf("delete: status = %q, want \"deleted\"", status)
	}
	if lifecycle != "retired" {
		t.Fatalf("delete: lifecycle_status = %q, want \"retired\"", lifecycle)
	}

	// ── List 不再返回软删除的凭据 ──
	rr = supplierCRUDDo(t, h, http.MethodGet,
		fmt.Sprintf("/api/providers/%d/credentials", providerID), "", "", providerID)
	if rr.Code != http.StatusOK {
		t.Fatalf("list after delete: expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	var afterDelete []struct {
		ID int `json:"id"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &afterDelete); err != nil {
		t.Fatalf("list after delete: 解析失败: %v", err)
	}
	for _, c := range afterDelete {
		if c.ID == credIDInt {
			t.Fatalf("list after delete: 软删除的凭据仍在列表里（id=%d）", c.ID)
		}
	}

	// ── 幂等删除（再删一次仍 200）──
	rr = supplierCRUDDo(t, h, http.MethodDelete,
		fmt.Sprintf("/api/providers/%d/credentials/%d", providerID, credIDInt),
		"", strconvItoa(credIDInt), providerID)
	if rr.Code != http.StatusOK {
		t.Fatalf("delete (idempotent): expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	if msg, _ := supplierCRUDDecodeJSON(t, rr)["message"].(string); msg != "already deleted" {
		t.Fatalf("delete (idempotent): message = %q, want \"already deleted\"", msg)
	}

	// ── Update 一个已删凭据 ⇒ 409 冲突 ──
	rr = supplierCRUDDo(t, h, http.MethodPatch,
		fmt.Sprintf("/api/providers/%d/credentials/%d", providerID, credIDInt),
		`{"notes":"should-conflict"}`, strconvItoa(credIDInt), providerID)
	if rr.Code != http.StatusConflict {
		t.Fatalf("update on deleted credential: expected 409, got %d: %s", rr.Code, rr.Body.String())
	}
}

// TestSupplierCredentialCRUDUniqueLabelConstraint 钉住
// `credentials_unique_provider_label` 约束在**真实库**上的行为：
// 同一 provider 下**同名**凭据必须被拒为 **409 冲突**。
//
// ★ 为什么单独一条 ★：这条约束**只在 DB 层**存在（应用层不查重）
// 　⇒ 离线层测不到 ⇒ 删掉约束这条会红 ⇒ 它是一条真守卫。
//
// ★ 2026-12-30：本条同时钉住了本轮**修复**的行为 ——
// 　修前唯一约束冲突冒泡成 **500**（`writeInternalWriteErr` 不认 PG 错误码），
// 　修后是 **409**（与 provider 创建面的 409 口径一致）。
func TestSupplierCredentialCRUDUniqueLabelConstraint(t *testing.T) {
	pool := supplierCRUDTestPool(t)
	h := supplierCRUDTestHandler(t, pool)

	providerID := supplierCRUDSeedProvider(t, pool,
		"credtest-uniq-"+fmt.Sprint(time.Now().UnixNano()), "openai-completions")

	const secret = "sk-proj-" + "aaaabbbbccccddddeeeeffffgggghhhhiiiijjjjkkkkllll"
	body := fmt.Sprintf(`{"api_key":%q,"label":"same-label"}`, secret)

	rr := supplierCRUDDo(t, h, http.MethodPost,
		fmt.Sprintf("/api/providers/%d/credentials", providerID), body, "", providerID)
	if rr.Code != http.StatusOK {
		t.Fatalf("first create: expected 200, got %d: %s", rr.Code, rr.Body.String())
	}

	// 同 provider、同 tenant、同 label ⇒ 必须被唯一约束拒绝为 409。
	rr = supplierCRUDDo(t, h, http.MethodPost,
		fmt.Sprintf("/api/providers/%d/credentials", providerID), body, "", providerID)
	if rr.Code != http.StatusConflict {
		t.Fatalf("duplicate label: expected 409, got %d: %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "already exists") {
		t.Fatalf("duplicate label: 409 应说明「已存在」，got: %s", rr.Body.String())
	}
	// ★ 错误响应不得回显请求里的密钥 ★
	if strings.Contains(rr.Body.String(), secret) {
		t.Fatalf("duplicate label: 响应体泄露了明文密钥")
	}

	// 不同 label ⇒ 必须成功（证明 409 不是「一律拒绝」）。
	rr = supplierCRUDDo(t, h, http.MethodPost,
		fmt.Sprintf("/api/providers/%d/credentials", providerID),
		fmt.Sprintf(`{"api_key":%q,"label":"other-label"}`, secret), "", providerID)
	if rr.Code != http.StatusOK {
		t.Fatalf("different label: expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
}

// TestSupplierCredentialExtraKeysNeverLeakPlaintext 钉住
// **多密钥子表**（extra key）的掩码不变量 —— 这条路径此前**零覆盖**。
//
// ★ 为什么重要 ★：`credential_keys` 表是「一把凭据挂 N 个上游 key」的机制
// 　（`domains/credential/keyrotator.go` 做 round-robin 轮转）⇒
// 　它是**额度放大**的关键路径。
// 　⇒ 若列表端点漏了掩码，多把上游 key 的明文会**同时**出现在
// 　　管理面响应里 ⇒ 泄露面是主 key 的 N 倍 ⇒ 事故半径被放大。
//
// ★ 契约（实测自 admin/credential_keys.go:89 `listCredentialKeys`）★：
// 　解密**只为掩码**，响应字段是 `masked`（**不是** `api_key`）；
// 　形态与主 key 一样是「前 4 ... 后 4」。
func TestSupplierCredentialExtraKeysNeverLeakPlaintext(t *testing.T) {
	pool := supplierCRUDTestPool(t)
	h := supplierCRUDTestHandler(t, pool)

	providerID := supplierCRUDSeedProvider(t, pool,
		"credtest-extrakeys-"+fmt.Sprint(time.Now().UnixNano()), "openai-completions")

	const primarySecret = "sk-proj-" + "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaabbbb"
	rr := supplierCRUDDo(t, h, http.MethodPost,
		fmt.Sprintf("/api/providers/%d/credentials", providerID),
		fmt.Sprintf(`{"api_key":%q,"label":"extrakeys-label"}`, primarySecret),
		"", providerID)
	if rr.Code != http.StatusOK {
		t.Fatalf("seed credential: expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	credID := int(supplierCRUDDecodeJSON(t, rr)["id"].(float64))

	// 追加两把 extra key。
	const extra1 = "sk-proj-" + "ccccccccccccccccccccccccccccccccccccccccc1111"
	const extra2 = "sk-proj-" + "dddddddddddddddddddddddddddddddddddddddd2222"
	for i, extra := range []string{extra1, extra2} {
		rr = supplierCRUDDo(t, h, http.MethodPost,
			fmt.Sprintf("/api/providers/%d/credentials/%d/keys", providerID, credID),
			fmt.Sprintf(`{"api_key":%q,"label":"extra-%d"}`, extra, i),
			strconvItoa(credID)+"/keys", providerID)
		if rr.Code != http.StatusOK {
			t.Fatalf("add extra key %d: expected 200, got %d: %s", i, rr.Code, rr.Body.String())
		}
	}

	// 列表端点：三把 key 的明文都不得出现。
	rr = supplierCRUDDo(t, h, http.MethodGet,
		fmt.Sprintf("/api/providers/%d/credentials/%d/keys", providerID, credID),
		"", strconvItoa(credID)+"/keys", providerID)
	if rr.Code != http.StatusOK {
		t.Fatalf("list keys: expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	for _, secret := range []string{primarySecret, extra1, extra2} {
		if strings.Contains(rr.Body.String(), secret) {
			t.Fatalf("list keys: 响应体泄露了明文密钥")
		}
	}

	var listed struct {
		Keys []struct {
			KidIndex int    `json:"kid_index"`
			Label    string `json:"label"`
			Masked   string `json:"masked"`
			Status   string `json:"status"`
		} `json:"keys"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &listed); err != nil {
		t.Fatalf("list keys: 响应不是 {keys:[...]} 形状: %v (%s)", err, rr.Body.String())
	}
	if len(listed.Keys) != 2 {
		t.Fatalf("list keys: 期望 2 把 extra key，实际 %d 把 (%s)", len(listed.Keys), rr.Body.String())
	}
	// 每把 extra key 都必须被掩码（前 4 ... 后 4），且形态各不相同。
	seen := map[string]bool{}
	for _, k := range listed.Keys {
		if k.Masked == "" {
			t.Fatalf("list keys: kid_index=%d 的 masked 为空", k.KidIndex)
		}
		if strings.Contains(k.Masked, "cccc") || strings.Contains(k.Masked, "dddd") {
			t.Fatalf("list keys: kid_index=%d 的掩码泄露了中段: %q", k.KidIndex, k.Masked)
		}
		seen[k.Masked] = true
	}
	if len(seen) != 2 {
		t.Fatalf("list keys: 两把不同的 extra key 掩码后应当不同，实际集合=%v", seen)
	}
	// 响应里不得出现「主 key 的明文」形态字段名（只有 masked）。
	if strings.Contains(rr.Body.String(), `"api_key"`) {
		t.Fatalf("list keys: 响应体出现了 api_key 字段（应只有 masked）: %s", rr.Body.String())
	}
}

// TestSupplierCredentialCRUDRejectsInvalidCredentialIDOnRealDB 钉住
// 本轮修复的 `credID <= 0` 守卫在**真实库**上的行为。
//
// ★ 为什么在真库上也钉一条 ★：离线层的 nil-DB 断言只证明
// 　「请求在落库前被拒」；真库这条**额外**证明「没有一行被误改」
// 　（负数 ID 落到 `WHERE id = -1` 上会命中 0 行，语义上「无害」，
// 　但一旦某天 WHERE 子句写错就会误伤 ⇒ 必须有守卫）。
func TestSupplierCredentialCRUDRejectsInvalidCredentialIDOnRealDB(t *testing.T) {
	pool := supplierCRUDTestPool(t)
	h := supplierCRUDTestHandler(t, pool)

	providerID := supplierCRUDSeedProvider(t, pool,
		"credtest-badid-"+fmt.Sprint(time.Now().UnixNano()), "openai-completions")

	// 建一条真实凭据，随后用 -1 / 0 去操作它。
	const secret = "sk-proj-" + "11112222333344445555666677778888aaaabbbbccccdddd"
	rr := supplierCRUDDo(t, h, http.MethodPost,
		fmt.Sprintf("/api/providers/%d/credentials", providerID),
		fmt.Sprintf(`{"api_key":%q,"label":"badid-guard"}`, secret), "", providerID)
	if rr.Code != http.StatusOK {
		t.Fatalf("seed credential: expected 200, got %d: %s", rr.Code, rr.Body.String())
	}

	var beforeCount int
	if err := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM credentials WHERE provider_id = $1 AND status <> 'deleted'`,
		providerID).Scan(&beforeCount); err != nil {
		t.Fatalf("count before: %v", err)
	}

	for _, badID := range []string{"-1", "0", "abc"} {
		t.Run(badID, func(t *testing.T) {
			rr := supplierCRUDDo(t, h, http.MethodDelete,
				fmt.Sprintf("/api/providers/%d/credentials/%s", providerID, badID),
				"", badID, providerID)
			if rr.Code != http.StatusBadRequest {
				t.Fatalf("credential id %q: expected 400, got %d: %s",
					badID, rr.Code, rr.Body.String())
			}
		})
	}

	var afterCount int
	if err := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM credentials WHERE provider_id = $1 AND status <> 'deleted'`,
		providerID).Scan(&afterCount); err != nil {
		t.Fatalf("count after: %v", err)
	}
	if afterCount != beforeCount {
		t.Fatalf("非法 ID 请求改动了凭据行数：before=%d after=%d", beforeCount, afterCount)
	}
}

// TestSupplierCredentialFpSlotLimitCrossFieldValidation 钉住
// **fp_slot_limit 跨字段校验**：fp_slot_limit 不得超过 concurrency_limit。
//
// ★ 为什么重要 ★：`fp_slot_limit` 是**指纹池大小**（同一凭据最多
// 　几个不同用户身份并发用）；`concurrency_limit` 是**并发总上限**。
// 　⇒ 若 fp_slot > concurrency，意味着「每个身份槽位的并发数 < 1」
// 　⇒ **语义矛盾** ⇒ 路由层会拒绝分配（credentialfpslot 包会返回
// 　「no slot available」）⇒ 凭据**静默失效**。
//
// ★ 为什么必须真库 ★：校验在**事务内**（`admin/provider_credential.go:691`）
// 　且需读取当前 `concurrency_limit` 与 `fp_slot_limit` ⇒ 离线层无法复现。
func TestSupplierCredentialFpSlotLimitCrossFieldValidation(t *testing.T) {
	pool := supplierCRUDTestPool(t)
	h := supplierCRUDTestHandler(t, pool)

	providerID := supplierCRUDSeedProvider(t, pool,
		"credtest-fpslot-"+fmt.Sprint(time.Now().UnixNano()), "openai-completions")

	// 建一条凭据（concurrency_limit 默认 1000，fp_slot_limit 默认 20）。
	const secret = "sk-proj-" + "fpslotvalidationtestkey1234567890abcdefghijklmn"
	rr := supplierCRUDDo(t, h, http.MethodPost,
		fmt.Sprintf("/api/providers/%d/credentials", providerID),
		fmt.Sprintf(`{"api_key":"%s","label":"fpslot-label"}`, secret),
		"", providerID)
	if rr.Code != http.StatusOK {
		t.Fatalf("create credential: expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	credID := int(supplierCRUDDecodeJSON(t, rr)["id"].(float64))

	// 交叉校验是双向的：先降 fp_slot_limit 到 5，再降 concurrency_limit 到 10。
	rr = supplierCRUDDo(t, h, http.MethodPatch,
		fmt.Sprintf("/api/providers/%d/credentials/%d", providerID, credID),
		`{"fp_slot_limit":5}`,
		strconvItoa(credID), providerID)
	if rr.Code != http.StatusOK {
		t.Fatalf("set fp_slot_limit=5: expected 200, got %d: %s", rr.Code, rr.Body.String())
	}

	rr = supplierCRUDDo(t, h, http.MethodPatch,
		fmt.Sprintf("/api/providers/%d/credentials/%d", providerID, credID),
		`{"concurrency_limit":10}`,
		strconvItoa(credID), providerID)
	if rr.Code != http.StatusOK {
		t.Fatalf("set concurrency_limit=10: expected 200, got %d: %s", rr.Code, rr.Body.String())
	}

	// 尝试把 fp_slot_limit 改成 20（> concurrency_limit 10）⇒ 应被拒。
	rr = supplierCRUDDo(t, h, http.MethodPatch,
		fmt.Sprintf("/api/providers/%d/credentials/%d", providerID, credID),
		`{"fp_slot_limit":20}`,
		strconvItoa(credID), providerID)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("fp_slot_limit=20 > concurrency_limit=10: expected 400, got %d: %s",
			rr.Code, rr.Body.String())
	}
	body := rr.Body.String()
	if !strings.Contains(body, "cannot exceed concurrency_limit") {
		t.Fatalf("错误消息未包含 'cannot exceed concurrency_limit': %s", body)
	}

	// 合法边界：fp_slot_limit=10（等于 concurrency_limit）⇒ 应通过。
	rr = supplierCRUDDo(t, h, http.MethodPatch,
		fmt.Sprintf("/api/providers/%d/credentials/%d", providerID, credID),
		`{"fp_slot_limit":10}`,
		strconvItoa(credID), providerID)
	if rr.Code != http.StatusOK {
		t.Fatalf("fp_slot_limit=10 == concurrency_limit=10: expected 200, got %d: %s",
			rr.Code, rr.Body.String())
	}

	// 读库验证最终值。
	var finalConcurrency, finalFpSlot int
	if err := pool.QueryRow(context.Background(),
		`SELECT concurrency_limit, fp_slot_limit FROM credentials WHERE id = $1`, credID).
		Scan(&finalConcurrency, &finalFpSlot); err != nil {
		t.Fatalf("read final values: %v", err)
	}
	if finalConcurrency != 10 || finalFpSlot != 10 {
		t.Fatalf("final values: concurrency=%d fp_slot=%d, want 10/10", finalConcurrency, finalFpSlot)
	}
}

// strconvItoa 是本文件内的小工具（避免为一个调用引入 strconv 之外的依赖面）。
func strconvItoa(n int) string {
	return fmt.Sprintf("%d", n)
}
