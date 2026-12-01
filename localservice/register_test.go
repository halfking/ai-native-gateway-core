package localservice

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/pashagolub/pgxmock/v4"
)

// TestValidateLocalBaseURL —— 「本地供应商只能指向回环/私网」这条规则。
//
// ★ 关键负例：伪私网主机名（10.evil.com）必须被拒 ——
//
//	否则「本地供应商」这个洞就成了 SSRF 通道。
func TestValidateLocalBaseURL(t *testing.T) {
	cases := []struct {
		url  string
		want string // "" 表示合法
	}{
		{"http://127.0.0.1:11434/v1", ""},
		{"http://localhost:11434/v1", ""},
		{"http://host.docker.internal:11434/v1", ""},
		{"http://192.168.1.20:8080/v1", ""},
		{"http://10.0.0.5:8000/v1", ""},
		{"http://172.16.3.4:1234/v1", ""},
		{"https://127.0.0.1:11434/v1", ""},
		{"http://8.8.8.8:11434/v1", "must point to a loopback/private host"},
		{"http://10.evil.com:11434/v1", "must point to a loopback/private host"},
		{"http://192.168.attacker.tld/v1", "must point to a loopback/private host"},
		{"ftp://127.0.0.1:11434/v1", "must use http(s)"},
		{"", "requires base_url"},
		{"http://169.254.169.254/latest", "must point to a loopback/private host"},
	}
	for _, c := range cases {
		got := ValidateLocalBaseURL(c.url)
		if c.want == "" {
			if got != "" {
				t.Errorf("ValidateLocalBaseURL(%q) = %q，want 空（合法）", c.url, got)
			}
			continue
		}
		if got == "" {
			t.Errorf("ValidateLocalBaseURL(%q) 通过了，want 被拒（理由含 %q）", c.url, c.want)
			continue
		}
		if !contains(got, c.want) {
			t.Errorf("ValidateLocalBaseURL(%q) = %q，want 含 %q", c.url, got, c.want)
		}
	}
}

// TestRegistrarCreatesProviderAndCredential —— 首次注册：建供应商 + 建占位凭据 +
// 触发发现。
func TestRegistrarCreatesProviderAndCredential(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	defer mock.Close()

	mock.ExpectQuery("SELECT id, COALESCE").
		WithArgs("ollama").
		WillReturnError(pgx.ErrNoRows)
	mock.ExpectQuery("INSERT INTO providers").
		WithArgs("ollama", "Ollama", "ollama", "openai-completions", "http://127.0.0.1:11434/v1").
		WillReturnRows(pgxmock.NewRows([]string{"id"}).AddRow(42))
	mock.ExpectQuery("INSERT INTO credentials").
		WithArgs(42, []byte(localPlaceholderSecret)).
		WillReturnRows(pgxmock.NewRows([]string{"id"}).AddRow(7))

	triggered := 0
	reg := &Registrar{
		DB:      mock,
		Catalog: testCatalog(),
		Trigger: func(ctx context.Context, providerID int) error {
			triggered++
			if providerID != 42 {
				t.Errorf("trigger provider_id = %d，want 42", providerID)
			}
			return nil
		},
	}
	res, err := reg.Register(context.Background(), Service{
		Kind:    KindOllama,
		RootURL: "http://127.0.0.1:11434",
		BaseURL: "http://127.0.0.1:11434/v1",
	})
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	if !res.Created {
		t.Error("Created = false，want true（首次注册是新建）")
	}
	if res.ProviderID != 42 {
		t.Errorf("ProviderID = %d，want 42", res.ProviderID)
	}
	if res.CredentialID != 7 {
		t.Errorf("CredentialID = %d，want 7", res.CredentialID)
	}
	if triggered != 1 {
		t.Errorf("trigger 调用 %d 次，want 1", triggered)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("未满足的期望：%v", err)
	}
}

// TestRegistrarRepairsBaseURLDrift —— 既有供应商的 base_url 漂了（历史 seed
// 留下的 `http://{host}:{port}` 残留）⇒ 就地修正，而不是报冲突。
func TestRegistrarRepairsBaseURLDrift(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	defer mock.Close()

	mock.ExpectQuery("SELECT id, COALESCE").
		WithArgs("ollama").
		WillReturnRows(pgxmock.NewRows([]string{"id", "base_url", "deleted"}).AddRow(19, "http://{host}:{port}", false))
	mock.ExpectExec("UPDATE providers").
		WithArgs("http://127.0.0.1:11434/v1", 19).
		WillReturnResult(pgxmock.NewResult("UPDATE", 1))
	mock.ExpectQuery("INSERT INTO credentials").
		WithArgs(19, []byte(localPlaceholderSecret)).
		WillReturnError(pgx.ErrNoRows) // 已存在
	mock.ExpectQuery("SELECT id FROM credentials").
		WithArgs(19).
		WillReturnRows(pgxmock.NewRows([]string{"id"}).AddRow(24))

	reg := &Registrar{DB: mock, Catalog: testCatalog()}
	res, err := reg.Register(context.Background(), Service{
		Kind:    KindOllama,
		RootURL: "http://127.0.0.1:11434",
		BaseURL: "http://127.0.0.1:11434/v1",
	})
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	if res.Created {
		t.Error("Created = true，want false（既有行）")
	}
	if !res.BaseURLChanged {
		t.Error("BaseURLChanged = false，want true（模板残留被修正）")
	}
	if res.ProviderID != 19 {
		t.Errorf("ProviderID = %d，want 19", res.ProviderID)
	}
	if res.CredentialID != 24 {
		t.Errorf("CredentialID = %d，want 24（复用既有占位凭据）", res.CredentialID)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("未满足的期望：%v", err)
	}
}

// TestRegistrarSkipsUnknownKind —— 认得出「是本地推理服务」但认不出家数时，
// **不注册**（provider_catalog 没有对应条目 ⇒ 硬塞一个供应商是造假）。
func TestRegistrarSkipsUnknownKind(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	defer mock.Close()

	reg := &Registrar{DB: mock, Catalog: testCatalog()}
	res, err := reg.Register(context.Background(), Service{
		Kind:    KindOpenAICompat,
		RootURL: "http://127.0.0.1:9999",
		BaseURL: "http://127.0.0.1:9999/v1",
	})
	if err != nil {
		t.Fatalf("Register 不该报错：%v", err)
	}
	if res.Skipped == "" {
		t.Error("Skipped 为空，want 说明为什么没注册")
	}
	if res.ProviderID != 0 {
		t.Errorf("ProviderID = %d，want 0（没注册）", res.ProviderID)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("不该有 DB 期望被触发：%v", err)
	}
}

// TestRegistrarRejectsPublicBaseURL —— base_url 指向公网 ⇒ 拒绝注册
// （本地供应商指向公网 = 把「本地」这条安全边界捅穿）。
func TestRegistrarRejectsPublicBaseURL(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	defer mock.Close()

	reg := &Registrar{DB: mock, Catalog: testCatalog()}
	res, err := reg.Register(context.Background(), Service{
		Kind:    KindOllama,
		RootURL: "http://8.8.8.8:11434",
		BaseURL: "http://8.8.8.8:11434/v1",
	})
	if err != nil {
		t.Fatalf("Register 不该报错（跳过而非失败）：%v", err)
	}
	if res.Skipped == "" {
		t.Error("Skipped 为空，want 说明 base_url 被拒")
	}
	if res.ProviderID != 0 {
		t.Errorf("ProviderID = %d，want 0", res.ProviderID)
	}
}

// TestRegistrarSurfacesDBError —— DB 报错必须冒泡（不能静默跳过）。
func TestRegistrarSurfacesDBError(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	defer mock.Close()

	mock.ExpectQuery("SELECT id, COALESCE").
		WithArgs("ollama").
		WillReturnError(errors.New("boom"))

	reg := &Registrar{DB: mock, Catalog: testCatalog()}
	_, err = reg.Register(context.Background(), Service{
		Kind:    KindOllama,
		RootURL: "http://127.0.0.1:11434",
		BaseURL: "http://127.0.0.1:11434/v1",
	})
	if err == nil {
		t.Fatal("DB 报错必须冒泡，不能静默")
	}
}

// testCatalog 造一份最小目录快照（ollama 一条）。
func testCatalog() *Catalog {
	entry := CatalogEntry{
		Code:                   "ollama",
		DisplayName:            "Ollama",
		Protocol:               "openai-completions",
		HostingType:            KindOllama,
		DefaultPort:            11434,
		ModelsEndpointTemplate: "/models",
	}
	return &Catalog{
		entries:       []CatalogEntry{entry},
		byHostingType: map[string]CatalogEntry{KindOllama: entry},
		byCode:        map[string]CatalogEntry{"ollama": entry},
	}
}

func contains(haystack, needle string) bool {
	return len(needle) == 0 || (len(haystack) >= len(needle) && indexOf(haystack, needle) >= 0)
}

func indexOf(haystack, needle string) int {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return i
		}
	}
	return -1
}
