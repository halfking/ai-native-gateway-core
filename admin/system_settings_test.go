package admin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/settings"
)

// ─────────────────────────────────────────────────────────────────────────────
// 2026-12-04 审计轮：system_settings 此前**零功能测试**，所以「写面写库、
// 读面不读库」这种死写、以及 UI 保存被 validate 永久堵死，都能在「API 返回
// success」的前提下长期不被发现。本文件的每个用例都对应一条已修复缺陷，
// 并在注释里写明「把修复还原 ⇒ 本用例必须红」。
// ─────────────────────────────────────────────────────────────────────────────

// fakeBackend 是 settings.Backend 的最小实现：只按 key 返回预置的 DB 值。
type fakeBackend struct {
	values map[string]string // key → raw JSON
}

func (f *fakeBackend) Get(scope settings.Scope, key string) ([]byte, error) {
	if v, ok := f.values[key]; ok {
		return []byte(v), nil
	}
	return nil, nil // 缺席
}

func (f *fakeBackend) Set(settings.Scope, string, any) ([]byte, error) { return nil, nil }

func (f *fakeBackend) GetTenant(string, string) ([]byte, error) { return nil, nil }

func (f *fakeBackend) SetTenant(string, string, any) ([]byte, error) { return nil, nil }

// withTestRegistry 安装一个只含指定 spec 的临时注册表，测试结束自动还原。
func withTestRegistry(t *testing.T, specs []*settings.Spec, dbValues map[string]string) {
	t.Helper()
	prev := settings.Global
	t.Cleanup(func() { settings.Global = prev })

	r := settings.NewRegistry()
	for _, sp := range specs {
		if err := r.RegisterSpec(sp); err != nil {
			t.Fatalf("RegisterSpec(%s): %v", sp.Key, err)
		}
	}
	r.RegisterBackend(settings.ScopePlatform, &fakeBackend{values: dbValues})
	settings.Global = r
}

func enumSpec(key string, options []string) *settings.Spec {
	return &settings.Spec{
		Key:         key,
		EnvName:     "LLM_GATEWAY_TEST_" + strings.ToUpper(strings.ReplaceAll(key, ".", "_")),
		Type:        settings.TypeEnum,
		Scope:       settings.ScopePlatform,
		Category:    settings.CategoryGeneral,
		Default:     options[0],
		Options:     options,
		Description: "测试用枚举键",
		HotReload:   true,
		DangerLevel: settings.Safe,
	}
}

// ── 1. 读面必须真的读库（死写的反向门）─────────────────────────────────────

// TestGetAllSettingsReadsDatabaseValue 是**本次审计最关键的一条门**：
// 旧实现对 timezone 之类标称 source=database，实则取自桩函数/环境变量，
// 于是 PUT 写进 settings_kv 的值 GET 永远看不到。
// 把修复还原（改成读 env/桩）⇒ 本用例必红。
func TestGetAllSettingsReadsDatabaseValue(t *testing.T) {
	const key = "audit.demo.mode"
	withTestRegistry(t,
		[]*settings.Spec{enumSpec(key, []string{"alpha", "beta"})},
		map[string]string{key: `"beta"`}, // DB 里有值
	)

	h := &Handler{}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/admin/system-settings/all", nil)
	h.handleGetAllSettings(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var body struct {
		Settings map[string]SystemSetting `json:"settings"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v; body=%s", err, rec.Body.String())
	}
	got, ok := body.Settings[key]
	if !ok {
		t.Fatalf("响应里没有 %s；keys=%v", key, settingKeysOf(body.Settings))
	}
	if got.Value != "beta" {
		t.Errorf("value = %#v, want \"beta\"（DB 里的值）—— 读面没读库就是死写", got.Value)
	}
	if got.Source != SourceDatabase {
		t.Errorf("source = %q, want %q（DB 命中必须标 database，不能谎报 env/config）",
			got.Source, SourceDatabase)
	}
	if got.Category == "" {
		t.Error("category 为空 —— 前端动态分组依赖它")
	}
	if got.DangerLevel != "safe" {
		t.Errorf("danger_level = %q, want \"safe\"（DangerLevel 是 int，必须显式映射）", got.DangerLevel)
	}
}

// TestGetAllSettingsSourceIsTruthfulForDefault 钉住「来源标识不许谎报」：
// DB 无值且 env 未设时必须是 config（默认），不是 database。
func TestGetAllSettingsSourceIsTruthfulForDefault(t *testing.T) {
	const key = "audit.demo.default_only"
	withTestRegistry(t,
		[]*settings.Spec{enumSpec(key, []string{"alpha"})},
		map[string]string{}, // DB 空
	)
	t.Setenv("LLM_GATEWAY_TEST_AUDIT_DEMO_DEFAULT_ONLY", "") // env 也空

	h := &Handler{}
	rec := httptest.NewRecorder()
	h.handleGetAllSettings(rec, httptest.NewRequest(http.MethodGet, "/api/admin/system-settings/all", nil))

	var body struct {
		Settings map[string]SystemSetting `json:"settings"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	got := body.Settings[key]
	if got.Source != SourceConfig {
		t.Errorf("source = %q, want %q（既无 DB 也无 env ⇒ 只能是默认兜底）", got.Source, SourceConfig)
	}
}

// TestGetAllSettingsOmitsTenantScopedKeys：统一视图只暴露 platform 键，
// 避免把 tenant 键用空 tenant_id 读成假值。
func TestGetAllSettingsOmitsTenantScopedKeys(t *testing.T) {
	platform := enumSpec("audit.demo.platform", []string{"a"})
	tenant := enumSpec("audit.demo.tenant", []string{"a"})
	tenant.Scope = settings.ScopeTenant
	withTestRegistry(t, []*settings.Spec{platform, tenant}, nil)

	h := &Handler{}
	rec := httptest.NewRecorder()
	h.handleGetAllSettings(rec, httptest.NewRequest(http.MethodGet, "/api/admin/system-settings/all", nil))

	var body struct {
		Settings map[string]SystemSetting `json:"settings"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if _, ok := body.Settings["audit.demo.tenant"]; ok {
		t.Error("tenant 作用域键不应出现在平台统一视图里")
	}
	if _, ok := body.Settings["audit.demo.platform"]; !ok {
		t.Error("platform 作用域键必须出现")
	}
}

// ── 2. validate 必须认真实键（UI 保存被堵死的反向门）────────────────────────

// TestValidateAcceptsRegisteredKeyAndRejectsBadEnum：
// 旧实现只认 database/redis/storage，对真实键一律 valid=false，
// 而前端「validate 通过才保存」⇒ 界面永远存不下去。
// 把修复还原 ⇒ 本用例必红。
func TestValidateAcceptsRegisteredKeyAndRejectsBadEnum(t *testing.T) {
	const key = "audit.demo.mode"
	withTestRegistry(t, []*settings.Spec{enumSpec(key, []string{"alpha", "beta"})}, nil)
	h := &Handler{}

	cases := []struct {
		name      string
		body      string
		wantValid bool
	}{
		{"合法枚举值", `{"setting":"` + key + `","config":{"` + key + `":"alpha"}}`, true},
		{"非法枚举值", `{"setting":"` + key + `","config":{"` + key + `":"banana"}}`, false},
		{"未注册键", `{"setting":"no.such.key","config":{"no.such.key":"x"}}`, false},
		{"config 缺该键", `{"setting":"` + key + `","config":{}}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/admin/system-settings/validate",
				strings.NewReader(tc.body))
			h.handleValidateSettings(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
			}
			var res struct {
				Valid   bool   `json:"valid"`
				Message string `json:"message"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
				t.Fatalf("decode: %v", err)
			}
			if res.Valid != tc.wantValid {
				t.Errorf("valid = %v, want %v (message=%q)", res.Valid, tc.wantValid, res.Message)
			}
			if res.Message == "" {
				t.Error("message 为空 —— 前端要展示给操作者")
			}
		})
	}
}

// TestValidateDoesNotEchoDecodeError：400 响应体不得回显解码器原文
// （守卫门只扫 500，这里是它的盲区，本用例单独钉住）。
func TestValidateDoesNotEchoDecodeError(t *testing.T) {
	withTestRegistry(t, []*settings.Spec{enumSpec("audit.demo.mode", []string{"a"})}, nil)
	h := &Handler{}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/admin/system-settings/validate",
		strings.NewReader(`{"setting": `)) // 故意截断
	h.handleValidateSettings(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	body := rec.Body.String()
	for _, leak := range []string{"unexpected EOF", "invalid character", "json:"} {
		if strings.Contains(body, leak) {
			t.Errorf("400 响应体回显了解码器内部文本 %q：%s", leak, body)
		}
	}
}

// ── 3. 写面不许造死键 ───────────────────────────────────────────────────────

// TestUpdateRejectsUnregisteredKey：未注册键必须 400，且**不得**落库。
func TestUpdateRejectsUnregisteredKey(t *testing.T) {
	withTestRegistry(t, []*settings.Spec{enumSpec("audit.demo.mode", []string{"a"})}, nil)
	h := &Handler{}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/admin/system-settings/test.key",
		strings.NewReader(`{"value":"x"}`))
	req = SetAuthContext(req, &AuthContext{Username: "admin", Role: "super_admin"})
	h.handleUpdateSetting(rec, req, "test.key")

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400（未注册键必须拒写，否则又是死配置）; body=%s",
			rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "unknown setting") {
		t.Errorf("错误文案应指明 unknown setting，实际：%s", rec.Body.String())
	}
}

// TestUpdateRequiresSuperAdminForWrite：写操作只允许 super_admin / admin_key。
func TestUpdateRequiresSuperAdminForWrite(t *testing.T) {
	withTestRegistry(t, []*settings.Spec{enumSpec("audit.demo.mode", []string{"a"})}, nil)
	h := &Handler{}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/admin/system-settings/audit.demo.mode",
		strings.NewReader(`{"value":"a"}`))
	req = SetAuthContext(req, &AuthContext{Username: "u", Role: "tenant_admin"})
	h.handleUpdateSetting(rec, req, "audit.demo.mode")

	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403（平台级设置只允许 super_admin 写）; body=%s",
			rec.Code, rec.Body.String())
	}
}

// ── 4. 路径白名单：前缀绕过 + 符号链接逃逸（P0 安全）────────────────────────

func TestResolveAllowedPathRejectsPrefixBypass(t *testing.T) {
	// 旧实现用 strings.HasPrefix 无边界比对 ⇒ 这些全部会被放行。
	for _, p := range []string{
		"/tmpfoo", "/tmp-evil", "/varfoo", "/optx", "/database", "/variable",
	} {
		if _, ok := resolveAllowedPath(p); ok {
			t.Errorf("resolveAllowedPath(%q) 放行了 —— 前缀匹配无边界 = 白名单外路径可读", p)
		}
	}
}

func TestResolveAllowedPathRejectsTraversalOutOfRoot(t *testing.T) {
	for _, p := range []string{
		"/tmp/../etc",
		"/var/../../etc/passwd",
		"/data/../etc",
	} {
		if got, ok := resolveAllowedPath(p); ok {
			t.Errorf("resolveAllowedPath(%q) 放行 → %q（.. 逃逸未拦）", p, got)
		}
	}
}

func TestResolveAllowedPathRejectsSymlinkEscape(t *testing.T) {
	// t.TempDir() 在 macOS 落在 /var/folders/...（/var 是白名单根），
	// 在 Linux 落在 /tmp —— 两种形态都必须被接受。
	base := t.TempDir()
	if _, ok := resolveAllowedPath(base); !ok {
		t.Fatalf("白名单根下的临时目录被拒：%s（root 解析形态没覆盖）", base)
	}

	escape := filepath.Join(base, "escape")
	if err := os.Symlink("/etc", escape); err != nil {
		t.Skipf("无法创建符号链接（环境不支持）：%v", err)
	}
	if got, ok := resolveAllowedPath(escape); ok {
		t.Errorf("符号链接逃逸被放行 → %q（/tmp 内建链接指向 /etc 即可读任意目录）", got)
	}
	// 链接下的子路径同样必须被拒。
	if got, ok := resolveAllowedPath(filepath.Join(escape, "passwd")); ok {
		t.Errorf("符号链接子路径逃逸被放行 → %q", got)
	}
}

func TestResolveAllowedPathAllowsLegitimateSubdir(t *testing.T) {
	base := t.TempDir()
	sub := filepath.Join(base, "nested", "deeper")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	got, ok := resolveAllowedPath(sub)
	if !ok {
		t.Fatalf("合法子目录被拒：%s", sub)
	}
	if !strings.HasSuffix(got, filepath.Join("nested", "deeper")) {
		t.Errorf("解析结果 = %q, 期望以 nested/deeper 结尾", got)
	}
}

func TestResolveAllowedPathAllowsNotYetExistingChild(t *testing.T) {
	// mkdir 场景：目标尚不存在，但父目录在白名单内 ⇒ 必须允许，
	// 且不能因为「父目录是符号链接」把新目录建到白名单外。
	base := t.TempDir()
	target := filepath.Join(base, "brand-new")
	if _, ok := resolveAllowedPath(target); !ok {
		t.Fatalf("尚不存在的白名单内路径被拒：%s", target)
	}
}

// ── 5. GET 不得有写副作用 ───────────────────────────────────────────────────

// TestBrowseDoesNotMutateDirectory：旧 isWritable 会在被浏览目录里
// 真实创建 .write_test 再删除 ⇒ 一次 GET 往生产数据目录写文件。
func TestBrowseDoesNotMutateDirectory(t *testing.T) {
	base := t.TempDir()
	if err := os.WriteFile(filepath.Join(base, "keep.txt"), []byte("x"), 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}

	h := &Handler{}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/admin/fs/browse?path="+base, nil)
	h.handleBrowseFileSystem(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	entries, err := os.ReadDir(base)
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".write_test") {
			t.Errorf("浏览目录后留下了 %q —— GET 有写副作用", e.Name())
		}
	}
	if len(entries) != 1 {
		t.Errorf("目录条目数 = %d, want 1（只应有 seed 的 keep.txt）", len(entries))
	}
}

// ── 6. 脱敏与类型映射 ───────────────────────────────────────────────────────

func TestMaskSensitiveNeverLeaksPlaintext(t *testing.T) {
	// 旧实现返回 value[:5]+"***"+value[len-5:]：12 位密钥泄露 10/12。
	secret := "abcdefghijkl"
	got := maskSensitive(secret)
	if strings.Contains(got, "abcde") || strings.Contains(got, "hijkl") {
		t.Errorf("maskSensitive 泄露了明文片段：%q", got)
	}
	if strings.Contains(got, secret) {
		t.Errorf("maskSensitive 返回了完整明文：%q", got)
	}
	if maskSensitive("") != "(未设置)" {
		t.Errorf("空值应显式标未设置，实际 %q", maskSensitive(""))
	}
	// 短密钥连长度都不该给。
	if strings.Contains(maskSensitive("short"), "长度") {
		t.Errorf("短密钥不应暴露长度：%q", maskSensitive("short"))
	}
}

func TestMapSettingSourceAndDangerLevel(t *testing.T) {
	for in, want := range map[string]ConfigSource{
		"db": SourceDatabase, "env": SourceEnv, "default": SourceConfig, "": SourceConfig,
	} {
		if got := mapSettingSource(in); got != want {
			t.Errorf("mapSettingSource(%q) = %q, want %q", in, got, want)
		}
	}
	// DangerLevel 是 int：string() 转换会得到乱码 rune（go vet 已拦），
	// 这里钉住显式映射。
	for lvl, want := range map[settings.DangerLevel]string{
		settings.Safe: "safe", settings.Warning: "warning",
		settings.Dangerous: "dangerous", settings.Breaking: "breaking",
	} {
		if got := dangerLevelName(lvl); got != want {
			t.Errorf("dangerLevelName(%d) = %q, want %q", lvl, got, want)
		}
	}
}

func settingKeysOf(m map[string]SystemSetting) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// 编译期断言：fakeBackend 必须满足 settings.Backend（漏实现会在这里报错）。
var _ settings.Backend = (*fakeBackend)(nil)
