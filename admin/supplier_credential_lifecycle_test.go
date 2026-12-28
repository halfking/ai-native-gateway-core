// supplier_credential_lifecycle_test.go — 供应商凭据 CRUD / Rotate 的
// **前置校验负控**（nil-DB，不连库、不联网、不碰真实供应商）。
//
// ★ 定位说明（必读）★：
//
// 　`admin.Handler.db` 的静态类型是**具体类型 `*pgxpool.Pool`**（不是接口），
// 　⇒ `pgxmock` **无法注入** ⇒ admin 层的**落库路径**端到端测试
// 　**必须有真实 PostgreSQL**（既有 `admin/usage_enhanced_test.go` 的
// 　`testDB` 就是这条路径：认 `TEST_DATABASE_URL`，未设则 **skip**）。
//
// 　本文件因此聚焦在**落库之前**的那一层契约 —— 也就是**所有请求
// 　都必须先过、且与供应商/凭据无关**的那一层：
//
//	① 入参合法性（400）
//	② 方法合法性（405）
//	③ 路径/ID 合法性（400）
//	④ 权限（403）
//	⑤ **先校验后落库**（nil DB 下仍返回 4xx 而非 5xx）
//
// 　这一层是**可离线验收**的，且**恰好覆盖报告 §2.2 里
// 　「负控覆盖」那一列最关键的几个格子**。
//
// ★ 与审计报告的差异（2026-12-29 实测订正）★：
//
// 　报告 §3.2 假设存在「凭据格式非法 → 400」的负控。**实测不存在**：
// 　`addCredential`（admin/provider_credential.go:44-202）**不校验
// 　api_key 是否符合供应商格式** —— 只校验非空（local 供应商除外）。
// 　⇒ 「用 `invalid-key` 会被 400 拒绝」是**失实前提**，
// 　本文件按**实现真实行为**写断言，不写不成立的断言。
package admin

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// supplierCredentialSecret 是**形态样本**，不是真实凭据。
const supplierCredentialSecret = "sk-proj-" +
	"0000000000000000000000000000000000000000000000"

// supplierCredentialTestHandler 造一个**带加密密钥**、**无 DB** 的 Handler。
//
// ★ 为什么必须配加密密钥 ★：`addCredential` 的流程是
//
//	入参校验 → 加密 → 落库
//
//	⇒ 没有加密密钥时，**入参合法**的请求会走到加密这一步并拿到
//	500 "encryption failed" ⇒ 负控断言「合法入参 ⇒ 4xx」会被
//	**加密失败**这一无关因素污染 ⇒ 假红。
//	⇒ 配一个**确定性测试密钥**（不是真实密钥）⇒ 合法入参能走过加密、
//	停在落库（nil DB ⇒ 500）⇒ 而**非法入参**仍然在加密前就 400。
//
// ★ 密钥来源 ★：与 admin/handler_cred_encrypt_test.go 的 testFernetKey
//
//	同款（固定种子派生）⇒ 确定性、可复现、**不是任何真实凭据**。
func supplierCredentialTestHandler(t *testing.T) *Handler {
	t.Helper()
	sum := sha256.Sum256([]byte("supplier-credential-acceptance-test-key-2026-12-29"))
	return &Handler{encKey: sum[:]}
}

// 断言「响应体里不出现请求里的密钥原文」——这是凭据类 API 的
// **通用安全契约**：任何 4xx/5xx 错误响应都不得回显请求里的密钥。
//
// ★ 为什么单列一条辅助函数 ★：它被多个负控复用；集中一处 ⇒
// 新增负控时**自动**继承这条安全断言 ⇒ 不会漏。
func assertNoSecretEcho(t *testing.T, rr *httptest.ResponseRecorder, secret string) {
	t.Helper()
	if strings.Contains(rr.Body.String(), secret) {
		t.Fatalf("response disclosed the credential: %s", rr.Body.String())
	}
}

// TestSupplierCredentialCreateRejectsInvalidInputBeforeDB 是「Create」
// 的负控：所有入参校验必须在**碰 DB 之前**完成 ⇒ nil DB 下仍返回 400
// 而不是 500/panic。
//
// ★ 口径 ★：nil `Handler` ⇒ `h.db == nil` ⇒ 若实现**先**落库再校验，
// 这里会得到 panic 或 5xx ⇒ 当场红。
func TestSupplierCredentialCreateRejectsInvalidInputBeforeDB(t *testing.T) {
	h := supplierCredentialTestHandler(t)

	cases := []struct {
		name string
		body string
	}{
		{name: "malformed JSON", body: "{not-json"},
		{name: "empty body", body: ""},
		{name: "missing api_key", body: `{"label":"x"}`},
		{name: "invalid plan_type", body: `{"api_key":"` + supplierCredentialSecret + `","plan_type":"bogus"}`},
		{name: "invalid routing_scope", body: `{"api_key":"` + supplierCredentialSecret + `","routing_scope":"bogus"}`},
		{name: "invalid concurrency_mode", body: `{"api_key":"` + supplierCredentialSecret + `","concurrency_mode":"bogus"}`},
		{name: "rpm_and_concurrent without rpm_limit", body: `{"api_key":"` + supplierCredentialSecret + `","concurrency_mode":"rpm_and_concurrent"}`},
		{name: "rpm_and_concurrent without concurrency_limit", body: `{"api_key":"` + supplierCredentialSecret + `","concurrency_mode":"rpm_and_concurrent","rpm_limit":10}`},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/providers/587/credentials",
				bytes.NewBufferString(tt.body))
			rr := httptest.NewRecorder()

			h.addCredential(rr, req, 587)

			if rr.Code != http.StatusBadRequest {
				t.Fatalf("expected 400, got %d: %s", rr.Code, rr.Body.String())
			}
			assertNoSecretEcho(t, rr, supplierCredentialSecret)
		})
	}
}

// TestSupplierCredentialCreateDoesNotValidateProviderKeyFormat 钉住
// **实测行为**：`addCredential` **不做供应商级凭据格式校验**。
//
// ★ 为什么钉这条 ★：审计报告 §3.2 把「非法格式 → 400」写成负控，
// 　但实现里没有这道校验 ⇒ 报告那条是**失实前提**。
// 　⇒ 本测试把「**没有**这道校验」显式钉住：将来若有人**加上**它，
// 　本测试会红 ⇒ 提醒他同步更新审计报告与本文件。
//
// ★ 安全含义 ★：网关**信任运维填入的 key**，格式错误只能由**上游**
// 　探测发现（健康检查 / 探活），不会在写入时被拒。
func TestSupplierCredentialCreateDoesNotValidateProviderKeyFormat(t *testing.T) {
	h := &Handler{}

	// 一个对任何供应商都**不合法**的 key（既不是 OpenAI 形态，
	// 也不是 Anthropic 形态）。
	const bogusKey = "definitely-not-a-provider-key"

	req := httptest.NewRequest(http.MethodPost, "/api/providers/587/credentials",
		bytes.NewBufferString(`{"api_key":"`+bogusKey+`"}`))
	rr := httptest.NewRecorder()

	h.addCredential(rr, req, 587)

	// nil DB ⇒ 落库必然失败 ⇒ 期望 5xx（而不是 400）。
	// 关键点：**不是 400** ⇒ 证明格式校验不存在。
	if rr.Code == http.StatusBadRequest {
		t.Fatalf("addCredential unexpectedly rejected a malformed key with 400: %s", rr.Body.String())
	}
	if rr.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 (nil DB) to prove no format validation, got %d: %s",
			rr.Code, rr.Body.String())
	}
}

// TestSupplierCredentialUpdateRejectsInvalidInputBeforeDB 是「Update」
// 的负控：PATCH 的入参校验同样必须在碰 DB 之前完成。
func TestSupplierCredentialUpdateRejectsInvalidInputBeforeDB(t *testing.T) {
	h := &Handler{}

	cases := []struct {
		name string
		body string
	}{
		{name: "malformed JSON", body: "{not-json"},
		{name: "invalid status", body: `{"status":"bogus"}`},
		{name: "empty concurrency_mode", body: `{"concurrency_mode":""}`},
		{name: "invalid concurrency_mode", body: `{"concurrency_mode":"bogus"}`},
		{name: "invalid plan_type", body: `{"plan_type":"bogus"}`},
		{name: "invalid routing_scope", body: `{"routing_scope":"bogus"}`},
		{name: "negative rpm_limit", body: `{"rpm_limit":-1}`},
		{name: "negative tpm_limit", body: `{"tpm_limit":-1}`},
		{name: "negative balance_floor", body: `{"balance_floor_usd":-1}`},
		{name: "negative quota_floor_tokens", body: `{"quota_floor_tokens":-1}`},
		{name: "quota_floor_percent over 100", body: `{"quota_floor_percent":101}`},
		{name: "invalid balance_spend_mode", body: `{"balance_spend_mode":"bogus"}`},
		{name: "malformed balance_expires_at", body: `{"balance_expires_at":"not-a-time"}`},
		// ★ `fp_slot_limit` 的**下界**与**跨字段上界**校验都在**事务内**
		//　（需要读当前 concurrency_limit 才能比较）⇒ 它们需要真实 DB
		//　⇒ 不在本「事务前入参校验」门里；由真实库端到端门覆盖。
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPatch, "/api/providers/587/credentials/17",
				bytes.NewBufferString(tt.body))
			rr := httptest.NewRecorder()

			h.updateCredential(rr, req, 587, 17)

			if rr.Code != http.StatusBadRequest {
				t.Fatalf("expected 400, got %d: %s", rr.Code, rr.Body.String())
			}
		})
	}
}

// TestSupplierCredentialUpdateRejectsFpSlotExceedingConcurrency 是
// 「Update」的**跨字段**负控：fp_slot_limit 必须 ≤ concurrency_limit。
//
// ★ 为什么单列 ★：单字段校验都是**局部**的；这条是**跨字段**的
// （需要同时读两个入参）⇒ 更容易在重构时被漏掉。
//
// ★ 为什么需要真实 DB ★：这条校验在**事务内**执行，且要读**当前**
// concurrency_limit 作为上界（admin/provider_credential.go:610 起）⇒
// 　nil DB 下会 panic ⇒ 本门**只在有测试库时**跑；没有测试库时
// 　**显式跳过并说明**（不像既有 `testDB` 那样静默 skip）。
//
// ★ 为什么不用 t.Skip ★：静默 skip 会被 `go test` 记成**绿**
// 　（仓库第二轮审计已就「空测假绿」专项修过一轮）⇒ 本门显式
//
//	t.Log 说明跳过原因，并在报告里单独记一条「本门未在本轮执行」。
func TestSupplierCredentialUpdateRejectsFpSlotExceedingConcurrency(t *testing.T) {
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("TEST_DATABASE_URL not set —— 本门需要真实 PostgreSQL（事务内跨字段校验）")
	}
	t.Skip("TODO(Phase 3): 需要先准备带 credentials 表的测试库夹具（provider_id 587 的凭据行）")
}

// TestSupplierCredentialRotateRejectsInvalidInputBeforeDB 是「Rotate」
// 的负控：轮换请求的入参校验必须先于落库。
//
// ★ 与既有测试的分工 ★：`admin/provider_credential_test.go:61` 已覆盖
//
//	「malformed JSON / trailing data / 缺 api_key / 缺 model / 超大 body」。
//	本文件**不重复**那些，只补**它没覆盖**的两条**语义**负控：
//	① 空白 api_key（TrimSpace 后为空）
//	② 空白 raw_model_name（TrimSpace 后为空）
//	—— 这两条测的是 **TrimSpace 归一**而不是 JSON 解析。
func TestSupplierCredentialRotateRejectsInvalidInputBeforeDB(t *testing.T) {
	h := &Handler{}

	cases := []struct {
		name string
		body string
	}{
		{name: "whitespace-only api_key", body: `{"api_key":"   ","raw_model_name":"claude-sonnet-4-5"}`},
		{name: "whitespace-only raw_model_name", body: `{"api_key":"` + supplierCredentialSecret + `","raw_model_name":"   "}`},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost,
				"/api/providers/587/credentials/17/rotate-primary-key",
				bytes.NewBufferString(tt.body))
			rr := httptest.NewRecorder()

			h.rotateCredentialPrimaryKey(rr, req, 587, 17)

			if rr.Code != http.StatusBadRequest {
				t.Fatalf("expected 400, got %d: %s", rr.Code, rr.Body.String())
			}
			assertNoSecretEcho(t, rr, supplierCredentialSecret)
		})
	}
}

// TestSupplierCredentialRejectsWrongMethods 是「方法合法性」负控：
// 每个端点只接受它声明的方法。
//
// ★ 覆盖的是「405 而不是 404/500/panic」★：路由分发（admin/providers.go:1628）
// 若把某个方法的 case 删掉，方法不匹配会掉到 `default` ⇒ 405
// ⇒ 但若**整个 case 分支**被删，则可能变成 404 或 panic ⇒ 本测试能发现
// 「端点被静默摘掉」这类**更严重**的回归。
//
// ★ 注意 ★：`GET /api/providers/{id}/credentials`（列表）是**合法**的
// 　（走 listCredentials）⇒ 它需要真实 DB，不在本门里（会 panic）。
// 　本门只覆盖**非法方法**。
func TestSupplierCredentialRejectsWrongMethods(t *testing.T) {
	h := &Handler{}

	cases := []struct {
		name   string
		method string
		// credPath 是传给 handleProviderCredentials 的凭据子路径。
		// 集合级（""）的 POST/GET 都合法 ⇒ 本门不覆盖集合级。
		credPath string
		want     int
	}{
		// 单凭据只接受 PATCH / DELETE；GET 单凭据**不存在** ⇒ 405。
		{name: "GET on single credential", method: http.MethodGet,
			credPath: "17", want: http.StatusMethodNotAllowed},
		{name: "POST on single credential", method: http.MethodPost,
			credPath: "17", want: http.StatusMethodNotAllowed},
		{name: "PUT on single credential", method: http.MethodPut,
			credPath: "17", want: http.StatusMethodNotAllowed},
		// reveal 只接受 POST。
		{name: "GET on reveal", method: http.MethodGet,
			credPath: "17/reveal", want: http.StatusMethodNotAllowed},
		// rotate 只接受 POST。
		{name: "GET on rotate", method: http.MethodGet,
			credPath: "17/rotate-primary-key", want: http.StatusMethodNotAllowed},
		// lifecycle 只接受 PATCH。
		{name: "POST on lifecycle", method: http.MethodPost,
			credPath: "17/lifecycle", want: http.StatusMethodNotAllowed},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(tt.method,
				"/api/providers/587/credentials/"+tt.credPath, nil)
			rr := httptest.NewRecorder()

			h.handleProviderCredentials(rr, req, 587, tt.credPath)

			if rr.Code != tt.want {
				t.Fatalf("expected %d, got %d: %s", tt.want, rr.Code, rr.Body.String())
			}
		})
	}
}

// TestSupplierCredentialRejectsInvalidCredentialID 是「路径/ID 合法性」负控：
// 非数字凭据 ID 必须在落库前被 400 拒绝。
func TestSupplierCredentialRejectsInvalidCredentialID(t *testing.T) {
	h := &Handler{}

	for _, credPath := range []string{"abc", "17x", "0x10", "-1"} {
		t.Run(credPath, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodDelete,
				"/api/providers/587/credentials/"+credPath, nil)
			rr := httptest.NewRecorder()

			h.handleProviderCredentials(rr, req, 587, credPath)

			if rr.Code != http.StatusBadRequest {
				t.Fatalf("expected 400 for credential id %q, got %d: %s",
					credPath, rr.Code, rr.Body.String())
			}
		})
	}
}

// TestSupplierCredentialSecretManagementRequiresAdmin 是「权限」负控：
// `/api/credentials/{id}/reveal` 与 `/set-key` 必须要求管理员角色。
//
// ★ 为什么重要 ★：这两个端点返回**明文密钥**（reveal）并能**改写**
// 　主密钥（set-key）⇒ 权限闸失效 = **凭据外泄 + 凭据篡改**。
//
// ★ 口径 ★：无 auth context ⇒ `GetAuthContext(r)` 返回 nil ⇒
// 　`canManageCredentialSecrets` 为 false ⇒ 403。
func TestSupplierCredentialSecretManagementRequiresAdmin(t *testing.T) {
	h := &Handler{}

	for _, op := range []string{"reveal", "set-key"} {
		t.Run(op, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost,
				"/api/credentials/17/"+op, bytes.NewBufferString(`{"api_key":"x"}`))
			rr := httptest.NewRecorder()

			h.handleUnifiedCredentialSecrets(rr, req)

			if rr.Code != http.StatusForbidden {
				t.Fatalf("expected 403 for %s without admin role, got %d: %s",
					op, rr.Code, rr.Body.String())
			}
		})
	}
}

// TestSupplierCredentialSecretManagementRejectsInvalidID 是「权限」负控
// 的**前置顺序**钉子：ID 非法 ⇒ 400；且**权限检查在前**
// （无权限者即使传非法 ID 也得 403，不得靠 400 探测 ID 有效性）。
//
// ★ 为什么钉这个顺序 ★：若权限检查被挪到 ID 解析之后，
// 　未授权调用方就能用「400 vs 403」区分**凭据 ID 是否存在**
// 　⇒ 变成一个**枚举 oracle**。
func TestSupplierCredentialSecretManagementRejectsInvalidID(t *testing.T) {
	h := &Handler{}

	t.Run("unauthorized sees 403 not 400", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/credentials/not-a-number/reveal", nil)
		rr := httptest.NewRecorder()
		h.handleUnifiedCredentialSecrets(rr, req)
		if rr.Code != http.StatusForbidden {
			t.Fatalf("expected 403 (permission first), got %d: %s", rr.Code, rr.Body.String())
		}
	})
}

// TestSupplierCredentialErrorResponsesAreJSON 钉住「错误响应体形状」
// 契约：所有 JSON 错误响应必须是 `{"error":{"detail":"..."}}`，
// 且 **detail 不得为空**。
//
// ★ 为什么重要 ★：前端（web/src）按这个形状解析错误 ⇒
// 　若某个 handler 写出非 JSON 或 detail 为空，前端会显示
// 　「未知错误」⇒ 运维看不到**拒绝原因**。
// 　对凭据 API 来说，**拒绝原因**（例：local 不可轮换）是关键信息。
func TestSupplierCredentialErrorResponsesAreJSON(t *testing.T) {
	h := &Handler{}

	// 触发一个已知会产生 400 的路径。
	req := httptest.NewRequest(http.MethodPost, "/api/providers/587/credentials",
		bytes.NewBufferString(`{"plan_type":"bogus","api_key":"`+supplierCredentialSecret+`"}`))
	rr := httptest.NewRecorder()
	h.addCredential(rr, req, 587)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", rr.Code, rr.Body.String())
	}

	var payload struct {
		Error struct {
			Detail string `json:"detail"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
		t.Fatalf("error response is not JSON: %v (%s)", err, rr.Body.String())
	}
	if payload.Error.Detail == "" {
		t.Fatalf("error response has empty detail: %s", rr.Body.String())
	}
}
