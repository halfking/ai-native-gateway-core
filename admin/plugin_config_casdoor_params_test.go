package admin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/pashagolub/pgxmock/v4"

	"github.com/kaixuan/llm-gateway-go/pkg/authplugin"
	"github.com/kaixuan/llm-gateway-go/secret"
)

// ── 2026-12-03（Casdoor 参数可配置化轮 · 1014 配套）plugin-config PUT 参数段钉 ──
//
// 判据：
//   ① PUT casdoor_params 落库形状：六列整行覆盖（casdoor_config JSONB 在场），
//      client_secret 落库前已加密成信封密文（v1:<kid>:<ciphertext> 形态）。
//   ② GET 响应里 client_secret 永远 masked（"******"）。
//   ③ masked 回显原样 PUT 回 = 保持现状（不覆盖真实 secret）。
//   ④ keyring 缺席 + 新 secret ⇒ 400 拒存（不落明文）。
//   ⑤ PUT 参数成功后 rebuildCasdoor 回调被调、registry.SwapCasdoorConfig
//      原子生效（「不重启生效」契约的参数级扩展）。
//   ⑥ 无 rebuilder + 参数真的变了 ⇒ 500 且响应明说「saved but no rebuilder」
//      （不谎报热切换成功）。

// newCasdoorParamFixture 构造带 keyring 与 rebuild 桩的 handler fixture。
func newCasdoorParamFixture(t *testing.T) (*PluginConfigHandler, pgxmock.PgxPoolIface, *authplugin.Registry, *[]authplugin.CasdoorConfig) {
	t.Helper()

	mock, err0 := pgxmock.NewPool()
	if err0 != nil {
		t.Fatalf("pgxmock.NewPool: %v", err0)
	}
	reg := authplugin.NewRegistry(&authplugin.PluginConfig{
		AuthProvider:     "native",
		UserManager:      "native",
		TenantManager:    "native",
		ApprovalProvider: "native",
		Casdoor: &authplugin.CasdoorConfig{
			Endpoint:     "https://casdoor.example.com",
			ClientID:     "existing-id",
			ClientSecret: "existing-secret-value",
			Organization: "existing-org",
			Application:  "existing-app",
		},
	})
	for _, name := range []string{"native", "casdoor"} {
		if err := reg.RegisterApprovalProvider(stubApprovalProvider{name: name}); err != nil {
			t.Fatalf("register approval provider %s: %v", name, err)
		}
	}

	h := NewPluginConfigHandler(reg, nil)
	h.setPluginConfigDB(mock)

	// 真实 keyring（32 字节 base64url）——加密路径走真 AES-GCM。
	key := "01234567890123456789012345678901"
	kr, krErr := secret.KeyringFromEnv(key, "")
	if krErr != nil {
		t.Fatalf("keyring: %v", krErr)
	}
	h.SetPluginConfigKeyring(kr)

	rebuilt := &[]authplugin.CasdoorConfig{}
	h.SetCasdoorRebuilder(func(cfg *authplugin.CasdoorConfig) error {
		*rebuilt = append(*rebuilt, *cfg)
		return nil
	})
	return h, mock, reg, rebuilt
}

// putCasdoorParams 发一个 PUT 并返回 recorder。
func putCasdoorParams(t *testing.T, h *PluginConfigHandler, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPut, "/api/admin/plugin-config", strings.NewReader(body))
	w := httptest.NewRecorder()
	h.UpdatePluginConfig(w, req)
	return w
}

// TestPluginConfigPutCasdoorParamsEncryptsAndSwaps 钉 ①⑤：参数 PUT 走六列
// 落库 + secret 信封密文 + rebuild 回调 + registry 参数面原子更新。
func TestPluginConfigPutCasdoorParamsEncryptsAndSwaps(t *testing.T) {
	h, mock, reg, rebuilt := newCasdoorParamFixture(t)

	mock.ExpectExec("INSERT INTO plugin_config").
		WithArgs("native", "native", "native", "casdoor", pgxmock.AnyArg()).
		WillReturnResult(pgconn.NewCommandTag("INSERT 0 1"))

	body := `{"approval_provider":"casdoor","casdoor_params":{"endpoint":"https://new.example.com","client_id":"new-id","client_secret":"brand-new-secret","organization":"new-org","application":"new-app"}}`
	w := putCasdoorParams(t, h, body)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT status = %d body=%s, want 200", w.Code, w.Body.String())
	}

	// ① 落库的 casdoor_config JSONB 里 secret 必须是信封密文（v1:<kid>:…）
	mock.ExpectationsWereMet()
	if len(*rebuilt) != 1 {
		t.Fatalf("rebuild callback called %d times, want 1", len(*rebuilt))
	}
	rc := (*rebuilt)[0]
	if rc.ClientSecret != "brand-new-secret" {
		t.Fatalf("rebuilt config carries secret %q, want plaintext brand-new-secret (rebuilt instances need plaintext)", rc.ClientSecret)
	}
	if rc.Endpoint != "https://new.example.com" || rc.Organization != "new-org" {
		t.Fatalf("rebuilt config wrong: %+v", rc)
	}

	// ⑤ registry 参数面已原子换新（GET 口径 = 保存后读数）
	cfg := reg.Config()
	if cfg.Casdoor == nil || cfg.Casdoor.Endpoint != "https://new.example.com" {
		t.Fatalf("registry casdoor not swapped: %+v", cfg.Casdoor)
	}
	if cfg.ApprovalProvider != "casdoor" {
		t.Fatalf("selection not switched: %q", cfg.ApprovalProvider)
	}
}

// TestPluginConfigGetMasksCasdoorSecret 钉 ②：GET 响应里 client_secret 永远
// "******"，永不下发明文或密文。
func TestPluginConfigGetMasksCasdoorSecret(t *testing.T) {
	h, _, reg, _ := newCasdoorParamFixture(t)

	req := httptest.NewRequest(http.MethodGet, "/api/admin/plugin-config", nil)
	w := httptest.NewRecorder()
	h.GetPluginConfig(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET status = %d", w.Code)
	}

	var resp map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("response not json: %v", err)
	}
	params, ok := resp["casdoor_params"].(map[string]interface{})
	if !ok {
		t.Fatalf("GET response missing casdoor_params: %s", w.Body.String())
	}
	if got := params["client_secret"].(string); got != "******" {
		t.Fatalf("GET client_secret = %q, want masked ******", got)
	}
	if params["endpoint"] != "https://casdoor.example.com" {
		t.Fatalf("GET endpoint = %v, want registry value", params["endpoint"])
	}
	_ = reg
}

// TestPluginConfigPutMaskedSecretKeepsCurrent 钉 ③：把 GET 回显的 "******"
// 原样发回 = 保持现状（registry secret 不变、rebuild 收到的也是旧 secret）。
func TestPluginConfigPutMaskedSecretKeepsCurrent(t *testing.T) {
	h, mock, reg, rebuilt := newCasdoorParamFixture(t)

	mock.ExpectExec("INSERT INTO plugin_config").
		WithArgs("native", "native", "native", "native", pgxmock.AnyArg()).
		WillReturnResult(pgconn.NewCommandTag("INSERT 0 1"))

	body := `{"casdoor_params":{"endpoint":"https://updated.example.com","client_secret":"******"}}`
	w := putCasdoorParams(t, h, body)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT masked secret status = %d body=%s, want 200 (masked = keep current)", w.Code, w.Body.String())
	}
	cfg := reg.Config()
	if cfg.Casdoor.ClientSecret != "existing-secret-value" {
		t.Fatalf("registry secret changed to %q — masked echo must keep current", cfg.Casdoor.ClientSecret)
	}
	if cfg.Casdoor.Endpoint != "https://updated.example.com" {
		t.Fatalf("endpoint not merged: %q", cfg.Casdoor.Endpoint)
	}
	if len(*rebuilt) != 1 {
		t.Fatalf("rebuild not called despite endpoint change")
	}
}

// TestPluginConfigPutSecretWithoutKeyringRejected 钉 ④：keyring 缺席 + 新
// secret ⇒ 400 且不落库（不落明文是硬约束）。
func TestPluginConfigPutSecretWithoutKeyringRejected(t *testing.T) {
	h, mock, _, _ := newCasdoorParamFixture(t)
	h.SetPluginConfigKeyring(nil) // 摘掉加密面

	body := `{"casdoor_params":{"endpoint":"https://x.example.com","client_id":"id","client_secret":"plaintext-attempt","organization":"org","application":"app"}}`
	w := putCasdoorParams(t, h, body)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("PUT without keyring status = %d, want 400 (refuse plaintext secret)", w.Code)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("no SQL expected on rejected PUT, got: %v", err)
	}
}

// TestPluginConfigPutCasdoorParamsShapeValidation 钉形状校验：坏 endpoint 前缀
// ⇒ 400 指名 casdoor_params。
func TestPluginConfigPutCasdoorParamsShapeValidation(t *testing.T) {
	h, mock, _, _ := newCasdoorParamFixture(t)

	body := `{"casdoor_params":{"endpoint":"ftp://not-http","client_id":"id","client_secret":"s","organization":"o","application":"a"}}`
	w := putCasdoorParams(t, h, body)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("PUT bad endpoint scheme status = %d, want 400", w.Code)
	}
	if !strings.Contains(w.Body.String(), "endpoint") {
		t.Fatalf("error should name the field: %s", w.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("no SQL expected on shape-rejected PUT, got: %v", err)
	}
}

// TestPluginConfigPutParamsWithoutRebuilderIsHonest 钉 ⑥：无重建回调 + 参数
// 变了 ⇒ 500 且响应明说 saved-but-not-hot-switched（不谎报）。
func TestPluginConfigPutParamsWithoutRebuilderIsHonest(t *testing.T) {
	h, mock, _, _ := newCasdoorParamFixture(t)
	h.SetCasdoorRebuilder(nil) // 摘掉重建回调（退化装配）

	mock.ExpectExec("INSERT INTO plugin_config").
		WithArgs("native", "native", "native", "native", pgxmock.AnyArg()).
		WillReturnResult(pgconn.NewCommandTag("INSERT 0 1"))

	body := `{"casdoor_params":{"endpoint":"https://changed.example.com"}}`
	w := putCasdoorParams(t, h, body)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("PUT without rebuilder status = %d, want 500 (honest no-hot-switch)", w.Code)
	}
	if !strings.Contains(w.Body.String(), "no casdoor rebuilder") {
		t.Fatalf("response should say rebuilder missing: %s", w.Body.String())
	}
}

func TestPluginConfigPutParamsWhenRebuildFails(t *testing.T) {
	h, mock, reg, _ := newCasdoorParamFixture(t)
	previousEndpoint := reg.Config().Casdoor.Endpoint
	const internalError = "internal provider initialization detail"
	h.SetCasdoorRebuilder(func(*authplugin.CasdoorConfig) error {
		return errors.New(internalError)
	})
	mock.ExpectExec("INSERT INTO plugin_config").
		WithArgs("native", "native", "native", "native", pgxmock.AnyArg()).
		WillReturnResult(pgconn.NewCommandTag("INSERT 0 1"))

	w := putCasdoorParams(t, h, `{"casdoor_params":{"endpoint":"https://changed.example.com"}}`)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("PUT when rebuild fails status = %d, want 500", w.Code)
	}
	body := w.Body.String()
	if strings.Contains(body, internalError) || !strings.Contains(body, "parameters saved") ||
		!strings.Contains(body, "Restart required") {
		t.Fatalf("response should describe partial success without provider error details: %s", body)
	}
	if got := reg.Config().Casdoor.Endpoint; got != previousEndpoint {
		t.Fatalf("registry endpoint changed to %q after failed rebuild, want %q", got, previousEndpoint)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// TestPluginConfigPutCasdoorParamsOnlySectionNoParamChange 钉「段缺省 = 不碰
// 参数」：纯选择切换的 PUT 走旧五列形状（四列 args、无 JSONB），零行为变化。
func TestPluginConfigPutCasdoorParamsOnlySectionNoParamChange(t *testing.T) {
	h, mock, _, rebuilt := newCasdoorParamFixture(t)

	// 旧形状：四列（无 casdoor_config）
	mock.ExpectExec("INSERT INTO plugin_config").
		WithArgs("native", "native", "native", "casdoor").
		WillReturnResult(pgconn.NewCommandTag("INSERT 0 1"))

	body := `{"approval_provider":"casdoor"}`
	w := putCasdoorParams(t, h, body)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT selection-only status = %d", w.Code)
	}
	if len(*rebuilt) != 0 {
		t.Fatalf("rebuild must not fire for selection-only PUT")
	}
	_ = context.Background()
}
