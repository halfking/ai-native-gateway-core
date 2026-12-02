package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/kaixuan/llm-gateway-go/localservice"
	"github.com/kaixuan/llm-gateway-go/secret"
	"github.com/pashagolub/pgxmock/v4"
)

// newLocalServiceHandler 造一个注入了 pgxmock 的 Handler。
//
// ★ encryptor 走真加密路径（用真实 fernet key 派生）⇒ 测的是**真链路**，
//
//	而不是「假装加密成功」。
func newLocalServiceHandler(t *testing.T, db localServiceDB) *Handler {
	t.Helper()
	fernetKey, err := secret.FernetKeyFromSecret("local-service-test-secret", "")
	if err != nil {
		t.Fatalf("FernetKeyFromSecret: %v", err)
	}
	h := NewHandler(nil, "local-service-test-secret", fernetKey, nil)
	h.SetLocalServiceDB(db)
	return h
}

// fakeScan 造一份固定扫描结果。
func fakeScan(services ...localservice.Service) func(context.Context, []string, []int) localservice.ScanReport {
	return func(ctx context.Context, hosts []string, ports []int) localservice.ScanReport {
		return localservice.ScanReport{
			Services: services,
			Attempts: []localservice.ProbeAttempt{
				{Root: "http://127.0.0.1:11434", Recognized: true, Kind: localservice.KindOllama, Models: 8},
			},
		}
	}
}

// ollamaCatalogRows 是 LoadCatalog 会读到的一行（kind='local' 的 ollama 条目）。
//
// ★ 列与 `localservice.LoadCatalog` 的 SELECT **逐字对齐**（★ 本轮给 SELECT 加了一列
// base_url_template ★）⇒ ★ 少一列 ⇒ ★ pgxmock 直接报「incorrect argument number 6 for
// columns 5」★ ⇒ ★ 而那会让本文件的三条用例**假红**（★ 红的不是实现、★ 是夹具与
// `LoadCatalog` 脱节 ★）★★
func ollamaCatalogRows() *pgxmock.Rows {
	return pgxmock.NewRows([]string{"code", "display_name", "protocol", "models_endpoint_template", "base_url_template", "capabilities"}).
		AddRow("ollama", "Ollama", "openai-completions", "/models", "http://{host}:{port}/v1",
			`{"hosting_type":"ollama","default_port":11434,"start_hint":"ollama serve"}`)
}

// TestHandleLocalServicesScan —— 只读扫描端点：报告里既有「扫到了什么」，
// 也有「DB 里现有的本地供应商」。
func TestHandleLocalServicesScan(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	defer mock.Close()

	mock.ExpectQuery("SELECT code").
		WillReturnRows(ollamaCatalogRows())
	mock.ExpectQuery("SELECT id, code, COALESCE").
		WillReturnRows(pgxmock.NewRows([]string{"id", "code", "base_url", "enabled", "manual_disabled", "deleted"}).
			AddRow(19, "ollama", "http://host.docker.internal:11434/v1", true, false, false))

	h := newLocalServiceHandler(t, mock)
	h.localServiceScan = fakeScan(localservice.Service{
		Kind:        localservice.KindOllama,
		DisplayName: "Ollama",
		RootURL:     "http://host.docker.internal:11434",
		BaseURL:     "http://host.docker.internal:11434/v1",
		Host:        "host.docker.internal",
		Port:        11434,
		Models:      []string{"qwen3.5-4b"},
		Version:     "0.40.18",
	})

	rec := httptest.NewRecorder()
	h.handleLocalServicesScan(rec, httptest.NewRequest(http.MethodGet, "/api/admin/local-services", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d，want 200（body=%.300s）", rec.Code, rec.Body.String())
	}
	var body struct {
		Services []struct {
			Kind    string   `json:"kind"`
			BaseURL string   `json:"base_url"`
			Models  []string `json:"models"`
		} `json:"services"`
		Providers []struct {
			ID      int    `json:"id"`
			Code    string `json:"code"`
			BaseURL string `json:"base_url"`
		} `json:"providers"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("解析响应失败：%v（body=%.300s）", err, rec.Body.String())
	}
	if len(body.Services) != 1 || body.Services[0].Kind != localservice.KindOllama {
		t.Fatalf("services = %+v，want 1 条 ollama", body.Services)
	}
	if body.Services[0].BaseURL != "http://host.docker.internal:11434/v1" {
		t.Errorf("base_url = %q，want 网关可达的那个（host.docker.internal）", body.Services[0].BaseURL)
	}
	if len(body.Providers) != 1 || body.Providers[0].Code != "ollama" {
		t.Errorf("providers = %+v，want 1 条 ollama", body.Providers)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("未满足的期望：%v", err)
	}
}

// TestHandleLocalServicesRegister —— 注册端点：幂等注册 + 返回 provider_id。
func TestHandleLocalServicesRegister(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	defer mock.Close()

	mock.ExpectQuery("SELECT code").
		WillReturnRows(ollamaCatalogRows())
	mock.ExpectQuery("SELECT id, COALESCE").
		WithArgs("ollama").
		WillReturnError(pgx.ErrNoRows)
	mock.ExpectQuery("INSERT INTO providers").
		WithArgs("ollama", "Ollama", "ollama", "openai-completions", "http://host.docker.internal:11434/v1").
		WillReturnRows(pgxmock.NewRows([]string{"id"}).AddRow(42))
	// ★ 占位凭据的密文带随机 IV ⇒ 不能逐字匹配 ⇒ 用 AnyArg（任意值）。
	mock.ExpectQuery("INSERT INTO credentials").
		WithArgs(42, pgxmock.AnyArg()).
		WillReturnRows(pgxmock.NewRows([]string{"id"}).AddRow(7))

	h := newLocalServiceHandler(t, mock)
	h.localServiceScan = fakeScan(localservice.Service{
		Kind:    localservice.KindOllama,
		RootURL: "http://host.docker.internal:11434",
		BaseURL: "http://host.docker.internal:11434/v1",
		Host:    "host.docker.internal",
		Port:    11434,
		Models:  []string{"qwen3.5-4b"},
	})

	rec := httptest.NewRecorder()
	h.handleLocalServicesRegister(rec, httptest.NewRequest(http.MethodPost, "/api/admin/local-services/register", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d，want 200（body=%.400s）", rec.Code, rec.Body.String())
	}
	var body struct {
		Registered []struct {
			Kind         string `json:"kind"`
			ProviderID   int    `json:"provider_id"`
			CredentialID int64  `json:"credential_id"`
			Created      bool   `json:"created"`
		} `json:"registered"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("解析响应失败：%v（body=%.400s）", err, rec.Body.String())
	}
	if len(body.Registered) != 1 {
		t.Fatalf("registered = %+v，want 1 条", body.Registered)
	}
	got := body.Registered[0]
	if got.ProviderID != 42 || got.CredentialID != 7 || !got.Created {
		t.Errorf("registered[0] = %+v，want provider_id=42 / credential_id=7 / created=true", got)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("未满足的期望：%v", err)
	}
}

// TestHandleLocalServicesRegisterReportsSkip —— 认不出家数（catalog 无对应条目）
// ⇒ **跳过**而不是硬塞一个供应商。
func TestHandleLocalServicesRegisterReportsSkip(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	defer mock.Close()

	mock.ExpectQuery("SELECT code").
		WillReturnRows(ollamaCatalogRows())

	h := newLocalServiceHandler(t, mock)
	h.localServiceScan = fakeScan(localservice.Service{
		Kind:    localservice.KindOpenAICompat,
		RootURL: "http://127.0.0.1:9999",
		BaseURL: "http://127.0.0.1:9999/v1",
	})

	rec := httptest.NewRecorder()
	h.handleLocalServicesRegister(rec, httptest.NewRequest(http.MethodPost, "/api/admin/local-services/register", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d，want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "skipped") {
		t.Errorf("响应里没有 skipped 说明：%s", body)
	}
	if strings.Contains(body, `"provider_id":42`) {
		t.Errorf("不该注册出供应商：%s", body)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("未满足的期望：%v", err)
	}
}

// TestHandleLocalServicesStartRejectsUnknownKind —— 未知运行时 ⇒ 400。
func TestHandleLocalServicesStartRejectsUnknownKind(t *testing.T) {
	h := newLocalServiceHandler(t, nil)
	rec := httptest.NewRecorder()
	body := strings.NewReader(`{"kind":"not-a-runtime"}`)
	h.handleLocalServicesStart(rec, httptest.NewRequest(http.MethodPost, "/api/admin/local-services/start", body))

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d，want 400", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "unknown local runtime kind") {
		t.Errorf("响应文案不对：%s", rec.Body.String())
	}
}

// TestHandleLocalServicesStartNotStartable —— 认得出家数但**不能机器启动**
// （vLLM 依赖模型参数）⇒ 400 且把人工启动提示回给操作者。
func TestHandleLocalServicesStartNotStartable(t *testing.T) {
	h := newLocalServiceHandler(t, nil)
	rec := httptest.NewRecorder()
	body := strings.NewReader(`{"kind":"vllm","port":8123}`)
	h.handleLocalServicesStart(rec, httptest.NewRequest(http.MethodPost, "/api/admin/local-services/start", body))

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d，want 400", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "vllm serve") {
		t.Errorf("响应里没有人工启动提示：%s", rec.Body.String())
	}
}
