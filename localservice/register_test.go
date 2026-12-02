package localservice

import (
	"context"
	"errors"
	"strings"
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

// TestRegistrarSyncsStaleEndpointCopy —— 注册时把**端点行副本**对齐到 provider 的
// base_url。
//
// ★ 背景（2026-12-02 第 148 轮实测）：provider_endpoint_protocols 是
// providers.base_url 的**派生副本**；副本停在旧地址（网关原生跑在宿主时的
// `http://127.0.0.1:11434/v1`），而 provider 已被漂移修正成
// `http://host.docker.internal:11434/v1` ⇒ 端点选择器按**副本**地址发请求 ⇒
// 容器里 127.0.0.1 = 容器自己 ⇒ 本地模型必然连不上。
//
// ★ 关键：即便 provider.base_url **没变**（幂等路径）也要对齐 —— 分叉恰恰发生在
// 「provider 已修好、副本没修」的时刻；只在 base_url 变化时对齐会正好漏掉它。
func TestRegistrarSyncsStaleEndpointCopy(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	defer mock.Close()

	// provider.base_url 与扫描值一致 ⇒ 不写 providers（走幂等路径）。
	mock.ExpectQuery("SELECT id, COALESCE").
		WithArgs("ollama").
		WillReturnRows(pgxmock.NewRows([]string{"id", "base_url", "deleted"}).
			AddRow(19, "http://host.docker.internal:11434/v1", false))
	// 但端点行副本**无条件**被对齐。
	//
	// ★★★ 2026-12-02 12h 修订审计轮 P1-4 改写 ★★★：
	//
	//	★ 同步改成**单次往返**返回三组读数（★ changed / changed_protocols /
	//	  local_rows ★）⇒ ★ 因此从 Exec 变成 Query、★ 参数从 3 个变成 2 个
	//	  （★ **协议键不再由调用方传** ★）★
	mock.ExpectQuery("WITH tgt AS").
		WithArgs(19, "http://host.docker.internal:11434/v1").
		WillReturnRows(pgxmock.NewRows([]string{"changed", "changed_protocols", "local_rows"}).
			AddRow(int64(1), "openai-completions", int64(1)))
	mock.ExpectQuery("INSERT INTO credentials").
		WithArgs(19, []byte(localPlaceholderSecret)).
		WillReturnError(pgx.ErrNoRows) // 已存在
	mock.ExpectQuery("SELECT id FROM credentials").
		WithArgs(19).
		WillReturnRows(pgxmock.NewRows([]string{"id"}).AddRow(24))

	reg := &Registrar{DB: mock, Catalog: testCatalog()}
	res, err := reg.Register(context.Background(), Service{
		Kind:    KindOllama,
		RootURL: "http://host.docker.internal:11434",
		BaseURL: "http://host.docker.internal:11434/v1",
	})
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	if res.BaseURLChanged {
		t.Error("BaseURLChanged = true，want false（provider 侧没变）")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("未满足的期望：%v", err)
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
		byHostingType: map[string][]CatalogEntry{KindOllama: {entry}},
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

// TestParseCapabilities 钉住目录 capabilities 的解析口径。
//
// ★ 为什么这条要存在：★ `default_port` 现在有**两个读者**（★ 目录加载 ★ 与
// ★ admin 建本地供应商 ★）⇒ ★ 解析必须**一份实现**（★ `ParseCapabilities` ★）
// ⇒ ★ 否则两边会各自长出一套字段映射、★ 迟早分叉 ★
//
// ★ 而负控也重要：★ 坏 JSON ⇒ **零值**（★ 不 panic、★ 不猜端口 ★）。
func TestParseCapabilities(t *testing.T) {
	caps := ParseCapabilities(`{"hosting_type":"Ollama","default_port":11434,"start_hint":"ollama serve"}`)
	if caps.HostingType != "ollama" {
		t.Fatalf("hosting_type = %q, want %q", caps.HostingType, "ollama")
	}
	if caps.DefaultPort != 11434 {
		t.Fatalf("default_port = %d, want 11434", caps.DefaultPort)
	}
	if caps.StartHint != "ollama serve" {
		t.Fatalf("start_hint = %q, want %q", caps.StartHint, "ollama serve")
	}
	for _, raw := range []string{"", "   ", "not-json", "{"} {
		if got := ParseCapabilities(raw); got != (Capabilities{}) {
			t.Fatalf("ParseCapabilities(%q) = %+v, want zero value", raw, got)
		}
	}
}

// TestCatalogByKindAndPortPicksWhisperTier —— ★ 同一 hosting_type 的**多档**
// 必须**按端口**区分 ★
//
// ★ 为什么需要它（★ 2026-12-02 第 159 轮实测 ★）：★ 目录里 whisper.cpp 有
//
//	两档（★ whisper-cpp 快速档 8081 ＋ whisper-cpp-large 高精档 8082 ★）
//	⇒ ★ 只按 kind 匹配会**分不清是哪一档** ⇒ ★ 而 whisper.cpp 自己**不报**
//	它加载了哪个模型 ⇒ ★ **端口就是唯一的档位线索** ★
//
// ★ 口径三档：★ ① 端口对上 ⇒ 取那档 ｜ ② 端口对不上、但该 kind 只有一档 ⇒
//
//	取那一档 ｜ ③ 端口对不上、且多档 ⇒ **认不出来**（★ 不瞎选 ★ ——
//	否则会把「跑在 9999 的 whisper.cpp」登记成快速档、★ 而它的模型清单是
//	目录里写死的 ⇒ ★ **那是在撒谎** ★）★★
func TestCatalogByKindAndPortPicksWhisperTier(t *testing.T) {
	fast := CatalogEntry{
		Code:            "whisper-cpp",
		HostingType:     "whisper.cpp",
		DefaultPort:     8081,
		BaseURLTemplate: "http://{host}:{port}",
	}
	large := CatalogEntry{
		Code:            "whisper-cpp-large",
		HostingType:     "whisper.cpp",
		DefaultPort:     8082,
		BaseURLTemplate: "http://{host}:{port}",
	}
	cat := &Catalog{
		entries:       []CatalogEntry{fast, large},
		byHostingType: map[string][]CatalogEntry{"whisper.cpp": {fast, large}},
		byCode:        map[string]CatalogEntry{"whisper-cpp": fast, "whisper-cpp-large": large},
	}

	if e, ok := cat.ByKindAndPort("whisper.cpp", 8081); !ok || e.Code != "whisper-cpp" {
		t.Errorf("端口 8081 ⇒ 取到 %q（ok=%v），want whisper-cpp", e.Code, ok)
	}
	if e, ok := cat.ByKindAndPort("whisper.cpp", 8082); !ok || e.Code != "whisper-cpp-large" {
		t.Errorf("端口 8082 ⇒ 取到 %q（ok=%v），want whisper-cpp-large", e.Code, ok)
	}
	if e, ok := cat.ByKindAndPort("whisper.cpp", 9999); ok {
		t.Errorf("端口 9999 ⇒ 取到 %q，★ 多档时端口对不上**必须认不出来** ★", e.Code)
	}

	// 单档运行时跑在非默认端口上 ⇒ 仍应取到那一档（★ 口径② ★）。
	single := CatalogEntry{Code: "ollama", HostingType: "ollama", DefaultPort: 11434}
	cat1 := &Catalog{
		entries:       []CatalogEntry{single},
		byHostingType: map[string][]CatalogEntry{"ollama": {single}},
		byCode:        map[string]CatalogEntry{"ollama": single},
	}
	if e, ok := cat1.ByKindAndPort("ollama", 11435); !ok || e.Code != "ollama" {
		t.Errorf("单档 + 端口 11435 ⇒ 取到 %q（ok=%v），want ollama", e.Code, ok)
	}
}

// TestLocalBaseURLForUsesCatalogTemplate —— ★ base_url 一律**按目录模板**渲染 ★
//
// ★ 为什么需要它（★ 2026-12-02 第 159 轮实测 ★）：★ whisper.cpp 的端点是
//
//	`/inference`（★ **不带 /v1** ★）⇒ ★ 若按「root + /v1」拼、★ 会造出一个
//	它**根本不说**的地址（★ 同 L275／L276 轮那个 `{host}:{port}` 模板残留是
//	同一类病 ★）⇒ ★ ⇒ ★ 目录是**真源** ★
func TestLocalBaseURLForUsesCatalogTemplate(t *testing.T) {
	whisper := CatalogEntry{
		Code:            "whisper-cpp-large",
		BaseURLTemplate: "http://{host}:{port}",
	}
	got := localBaseURLFor(whisper, Service{
		Kind:    "whisper.cpp",
		RootURL: "http://host.docker.internal:8082",
		Host:    "host.docker.internal",
		Port:    8082,
	})
	if got != "http://host.docker.internal:8082" {
		t.Errorf("whisper.cpp 的 base_url = %q，want http://host.docker.internal:8082（★ 不带 /v1 ★）", got)
	}
	if strings.Contains(got, "/v1") {
		t.Errorf("base_url = %q，★ whisper.cpp 不说 OpenAI 兼容面 ⇒ 不许带 /v1 ★", got)
	}

	ollama := CatalogEntry{
		Code:            "ollama",
		BaseURLTemplate: "http://{host}:{port}/v1",
	}
	got = localBaseURLFor(ollama, Service{
		Kind:    "ollama",
		RootURL: "http://host.docker.internal:11434",
		Host:    "host.docker.internal",
		Port:    11434,
	})
	if got != "http://host.docker.internal:11434/v1" {
		t.Errorf("ollama 的 base_url = %q，want http://host.docker.internal:11434/v1", got)
	}

	// 目录没给模板 ⇒ 退回探测面的 base_url（★ 老口径不回归 ★）。
	got = localBaseURLFor(CatalogEntry{Code: "x"}, Service{
		Kind:    "x",
		RootURL: "http://127.0.0.1:1234",
		BaseURL: "http://127.0.0.1:1234/v1",
	})
	if got != "http://127.0.0.1:1234/v1" {
		t.Errorf("无模板时的 base_url = %q，want http://127.0.0.1:1234/v1", got)
	}
}
