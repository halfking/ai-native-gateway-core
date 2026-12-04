package admin

// system_config_env_test.go —— 敏感环境变量的两个动作端点的**行为门**。
//
// ★ 守的是四条纪律：
//
//	① **明文只给 super_admin**：路由挂在 h.superAdmin 上 ⇒ 非 super 到不了；
//	   端点自身还要再查一次 allowlist（不把本端点变成通用 env 转储口）。
//	② **审计绝不记值**：审计载荷里只有 key（与落笔文件路径）。
//	③ **明文响应不可缓存**：Cache-Control: no-store。
//	④ **危险写是危险写**：两段式 confirm_token（缺令牌/令牌对不上 ⇒ 拒写）、
//	   值含换行 ⇒ 拒写、非敏感键 ⇒ 拒写、原子替换 + 写前备份。

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// envJSONRequest 造一个 JSON POST 请求。
func envJSONRequest(t *testing.T, path string, body any) *http.Request {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(string(raw)))
	return req
}

// captureEnvAudit 把审计调用截下来（测试期间替换全局 sink，结束后还原）。
func captureEnvAudit(t *testing.T) *[]map[string]any {
	t.Helper()
	var calls []map[string]any
	envAuditSink = func(action string, details any) {
		calls = append(calls, map[string]any{"action": action, "details": details})
	}
	t.Cleanup(func() { envAuditSink = nil })
	return &calls
}

// stubEnvResolver 把解析器工厂指向一个「宿主 systemd 形态」的替身。
func stubEnvResolver(t *testing.T, runtimeFile, ssotFile string, runtimeIdx, ssotIdx map[string]int) {
	t.Helper()
	prevFactory := envSourceResolverFactory
	prevSSOT := envSSOTPath
	envSSOTPath = ssotFile
	envSourceResolverFactory = func() *envSourceResolver {
		res := &envSourceResolver{
			shape:           envShapeSystemdHost,
			unitName:        "llmgo-245-canary@8782.service",
			runtimeFile:     runtimeFile,
			runtimeIndex:    runtimeIdx,
			runtimeReadable: runtimeFile != "",
			ssotFile:        ssotFile,
			ssotIndex:       ssotIdx,
			ssotReadable:    ssotFile != "",
			managedBy:       "手工维护（文件头无托管标记）",
		}
		return res
	}
	t.Cleanup(func() {
		envSourceResolverFactory = prevFactory
		envSSOTPath = prevSSOT
	})
}

// TestEnvSecretReveal_RejectsNonSensitiveKey —— 非敏感键不配当 env 转储口。
func TestEnvSecretReveal_RejectsNonSensitiveKey(t *testing.T) {
	t.Setenv("LLM_GATEWAY_LISTEN", ":8781")
	h := &Handler{secret: "test-shared-secret"}
	req := envJSONRequest(t, "/api/admin/system-config-unified/env/reveal", envSecretRequest{Key: "LLM_GATEWAY_LISTEN"})
	rec := httptest.NewRecorder()
	h.handleEnvSecretReveal(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403（body %s）", rec.Code, rec.Body.String())
	}
}

// TestEnvSecretReveal_ReturnsPlaintextWithNoStoreAndAudit —— 明文 + no-store + 审计不记值。
func TestEnvSecretReveal_ReturnsPlaintextWithNoStoreAndAudit(t *testing.T) {
	const secret = "sup3r-secret-value"
	t.Setenv("LLM_GATEWAY_ADMIN_PASSWORD", secret)
	calls := captureEnvAudit(t)

	h := &Handler{secret: "test-shared-secret"}
	req := envJSONRequest(t, "/api/admin/system-config-unified/env/reveal", envSecretRequest{Key: "LLM_GATEWAY_ADMIN_PASSWORD"})
	rec := httptest.NewRecorder()
	h.handleEnvSecretReveal(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200（body %s）", rec.Code, rec.Body.String())
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store（明文不可被缓存）", cc)
	}
	var resp envSecretResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Value != secret {
		t.Fatalf("明文 = %q, want %q", resp.Value, secret)
	}
	if len(*calls) != 1 {
		t.Fatalf("审计调用 %d 次, want 1", len(*calls))
	}
	act := (*calls)[0]["action"].(string)
	if act != "envvar.secret_revealed" {
		t.Fatalf("审计动作 = %q, want envvar.secret_revealed", act)
	}
	// ★ 审计载荷里**绝不能有值**。
	raw, _ := json.Marshal((*calls)[0]["details"])
	if strings.Contains(string(raw), secret) {
		t.Fatalf("审计载荷里出现了明文：%s", raw)
	}
	if !strings.Contains(string(raw), "LLM_GATEWAY_ADMIN_PASSWORD") {
		t.Fatalf("审计载荷里没有 key：%s", raw)
	}
}

// TestEnvSecretReveal_NotSetIs404 —— 没设的变量不能返回空串冒充成功。
func TestEnvSecretReveal_NotSetIs404(t *testing.T) {
	t.Setenv("LLM_GATEWAY_ADMIN_PASSWORD", "")
	os.Unsetenv("LLM_GATEWAY_ADMIN_PASSWORD")
	h := &Handler{secret: "test-shared-secret"}
	req := envJSONRequest(t, "/api/admin/system-config-unified/env/reveal", envSecretRequest{Key: "LLM_GATEWAY_ADMIN_PASSWORD"})
	rec := httptest.NewRecorder()
	h.handleEnvSecretReveal(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404（body %s）", rec.Code, rec.Body.String())
	}
}

// TestEnvSecretWrite_PreviewThenApplyWritesFile —— 两段式走通，文件真的被改。
func TestEnvSecretWrite_PreviewThenApplyWritesFile(t *testing.T) {
	dir := t.TempDir()
	runtime := filepath.Join(dir, "runtime.env")
	ssot := filepath.Join(dir, "ssot.env")
	for _, p := range []string{runtime, ssot} {
		if err := os.WriteFile(p, []byte("export LLM_GATEWAY_ADMIN_PASSWORD=old\n"), 0o600); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	stubEnvResolver(t, runtime, ssot,
		map[string]int{"LLM_GATEWAY_ADMIN_PASSWORD": 1},
		map[string]int{"LLM_GATEWAY_ADMIN_PASSWORD": 1})
	calls := captureEnvAudit(t)

	h := &Handler{secret: "test-shared-secret"}
	// ① preview
	prevRec := httptest.NewRecorder()
	h.handleEnvSecretWrite(prevRec, envJSONRequest(t, "/x", envWriteRequest{
		Key: "LLM_GATEWAY_ADMIN_PASSWORD", Value: "brand-new", Phase: "preview",
	}))
	if prevRec.Code != http.StatusOK {
		t.Fatalf("preview status = %d, want 200（body %s）", prevRec.Code, prevRec.Body.String())
	}
	var prev envWritePreviewResponse
	if err := json.Unmarshal(prevRec.Body.Bytes(), &prev); err != nil {
		t.Fatalf("decode preview: %v", err)
	}
	if prev.ConfirmToken == "" {
		t.Fatal("preview 没签发 confirm_token")
	}
	if len(prev.Targets) != 2 {
		t.Fatalf("落笔目标 %d 个, want 2（SSOT + 运行文件）", len(prev.Targets))
	}
	// preview **不许**改文件。
	raw, _ := os.ReadFile(ssot)
	if strings.Contains(string(raw), "brand-new") {
		t.Fatalf("preview 阶段就把文件改了（preview 必须是只读的）")
	}

	// ② apply
	applyRec := httptest.NewRecorder()
	h.handleEnvSecretWrite(applyRec, envJSONRequest(t, "/x", envWriteRequest{
		Key: "LLM_GATEWAY_ADMIN_PASSWORD", Value: "brand-new", Phase: "apply",
		ConfirmToken: prev.ConfirmToken,
	}))
	if applyRec.Code != http.StatusOK {
		t.Fatalf("apply status = %d, want 200（body %s）", applyRec.Code, applyRec.Body.String())
	}
	for _, p := range []string{runtime, ssot} {
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		if !strings.Contains(string(raw), "LLM_GATEWAY_ADMIN_PASSWORD=brand-new") {
			t.Fatalf("%s 没被改：\n%s", p, raw)
		}
	}
	if len(*calls) != 1 || (*calls)[0]["action"].(string) != "envvar.secret_written" {
		t.Fatalf("审计没记成 envvar.secret_written：%v", *calls)
	}
	rawAudit, _ := json.Marshal((*calls)[0]["details"])
	if strings.Contains(string(rawAudit), "brand-new") {
		t.Fatalf("审计载荷里出现了新值：%s", rawAudit)
	}
}

// TestEnvSecretWrite_ApplyWithoutTokenIsRejected —— 没有令牌不许写。
func TestEnvSecretWrite_ApplyWithoutTokenIsRejected(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "ssot.env")
	os.WriteFile(p, []byte("export LLM_GATEWAY_ADMIN_PASSWORD=old\n"), 0o600)
	stubEnvResolver(t, "", p, map[string]int{}, map[string]int{"LLM_GATEWAY_ADMIN_PASSWORD": 1})

	h := &Handler{secret: "test-shared-secret"}
	rec := httptest.NewRecorder()
	h.handleEnvSecretWrite(rec, envJSONRequest(t, "/x", envWriteRequest{
		Key: "LLM_GATEWAY_ADMIN_PASSWORD", Value: "brand-new", Phase: "apply",
	}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400（body %s）", rec.Code, rec.Body.String())
	}
	raw, _ := os.ReadFile(p)
	if strings.Contains(string(raw), "brand-new") {
		t.Fatalf("没有令牌却把文件改了：\n%s", raw)
	}
}

// TestEnvSecretWrite_TokenBoundToValue —— 令牌必须与本次提交的值绑定。
func TestEnvSecretWrite_TokenBoundToValue(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "ssot.env")
	os.WriteFile(p, []byte("export LLM_GATEWAY_ADMIN_PASSWORD=old\n"), 0o600)
	stubEnvResolver(t, "", p, map[string]int{}, map[string]int{"LLM_GATEWAY_ADMIN_PASSWORD": 1})

	h := &Handler{secret: "test-shared-secret"}
	prevRec := httptest.NewRecorder()
	h.handleEnvSecretWrite(prevRec, envJSONRequest(t, "/x", envWriteRequest{
		Key: "LLM_GATEWAY_ADMIN_PASSWORD", Value: "value-A", Phase: "preview",
	}))
	var prev envWritePreviewResponse
	json.Unmarshal(prevRec.Body.Bytes(), &prev)

	// 换一个值提交同一个令牌 ⇒ 必须被拒（令牌绑的是**值指纹**）。
	applyRec := httptest.NewRecorder()
	h.handleEnvSecretWrite(applyRec, envJSONRequest(t, "/x", envWriteRequest{
		Key: "LLM_GATEWAY_ADMIN_PASSWORD", Value: "value-B", Phase: "apply",
		ConfirmToken: prev.ConfirmToken,
	}))
	if applyRec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400（body %s）", applyRec.Code, applyRec.Body.String())
	}
	raw, _ := os.ReadFile(p)
	if strings.Contains(string(raw), "value-B") {
		t.Fatalf("令牌对不上却把文件改了：\n%s", raw)
	}
}

// TestEnvSecretWrite_RejectsUnsafeInput —— 非敏感键 / 含换行的值 / 未知阶段。
func TestEnvSecretWrite_RejectsUnsafeInput(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "ssot.env")
	os.WriteFile(p, []byte("LLM_GATEWAY_LISTEN=:8781\n"), 0o600)
	stubEnvResolver(t, "", p, map[string]int{}, map[string]int{"LLM_GATEWAY_LISTEN": 1})

	h := &Handler{secret: "test-shared-secret"}
	cases := []struct {
		name string
		body envWriteRequest
	}{
		{"non-sensitive key", envWriteRequest{Key: "LLM_GATEWAY_LISTEN", Value: "x", Phase: "preview"}},
		{"value with newline", envWriteRequest{Key: "LLM_GATEWAY_ADMIN_PASSWORD", Value: "a\nb", Phase: "preview"}},
		{"unknown phase", envWriteRequest{Key: "LLM_GATEWAY_ADMIN_PASSWORD", Value: "ok", Phase: "commit"}},
	}
	for _, c := range cases {
		rec := httptest.NewRecorder()
		h.handleEnvSecretWrite(rec, envJSONRequest(t, "/x", c.body))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: status = %d, want 400（body %s）", c.name, rec.Code, rec.Body.String())
		}
	}
}

// TestEnvSecretWrite_RequiresSharedSigner —— 没有共享密钥就不签令牌（跨实例验不过）。
func TestEnvSecretWrite_RequiresSharedSigner(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "ssot.env")
	os.WriteFile(p, []byte("export LLM_GATEWAY_ADMIN_PASSWORD=old\n"), 0o600)
	stubEnvResolver(t, "", p, map[string]int{}, map[string]int{"LLM_GATEWAY_ADMIN_PASSWORD": 1})

	h := &Handler{secret: ""}
	rec := httptest.NewRecorder()
	h.handleEnvSecretWrite(rec, envJSONRequest(t, "/x", envWriteRequest{
		Key: "LLM_GATEWAY_ADMIN_PASSWORD", Value: "brand-new", Phase: "preview",
	}))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503（body %s）", rec.Code, rec.Body.String())
	}
}

// TestEnvSecretWrite_ContainerShapeHasNoTarget —— 容器形态：没有可写的落点 ⇒ 明确拒。
func TestEnvSecretWrite_ContainerShapeHasNoTarget(t *testing.T) {
	prevFactory := envSourceResolverFactory
	envSourceResolverFactory = func() *envSourceResolver {
		return &envSourceResolver{shape: envShapeContainer, managedBy: "未知"}
	}
	t.Cleanup(func() { envSourceResolverFactory = prevFactory })

	h := &Handler{secret: "test-shared-secret"}
	rec := httptest.NewRecorder()
	h.handleEnvSecretWrite(rec, envJSONRequest(t, "/x", envWriteRequest{
		Key: "LLM_GATEWAY_ADMIN_PASSWORD", Value: "brand-new", Phase: "preview",
	}))
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409（body %s）", rec.Code, rec.Body.String())
	}
}

// TestEnvAuditSinkIsWiredToRealAudit —— 审计缝在生产路径上真的接着 writeAuditLog。
//
// ★ 这是「形状门」：断言 envAudit 的实现里确实调了 h.writeAuditLog ⇒
// ★ 将来有人把审计调用删掉时，这道门会红（而不是让 sink 测试独自假绿）。
func TestEnvAuditSinkIsWiredToRealAudit(t *testing.T) {
	src, err := os.ReadFile("system_config_env.go")
	if err != nil {
		t.Fatalf("read source: %v", err)
	}
	text := string(src)
	idx := strings.Index(text, "func (h *Handler) envAudit(")
	if idx < 0 {
		t.Fatal("envAudit 函数不见了")
	}
	body := text[idx:]
	if end := strings.Index(body, "\n}\n"); end > 0 {
		body = body[:end]
	}
	if !strings.Contains(body, "h.writeAuditLog(") {
		t.Fatalf("envAudit 里没有 h.writeAuditLog ⇒ 审计没落到真实 DB：\n%s", body)
	}
}
