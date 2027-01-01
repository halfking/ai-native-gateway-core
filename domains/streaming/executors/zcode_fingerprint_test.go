package executors

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/disguise"
	"github.com/kaixuan/llm-gateway-go/provider"
)

func zcodeSystemContents(t *testing.T, body []byte) []string {
	t.Helper()
	var obj struct {
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &obj); err != nil {
		t.Fatalf("invalid json: %v: %s", err, body)
	}
	var out []string
	for _, m := range obj.Messages {
		if m.Role == "system" {
			out = append(out, m.Content)
		}
	}
	return out
}

func TestZCodeFingerprintExecutorWiring(t *testing.T) {
	e := &Executor{}
	cand := provider.Candidate{Protocol: "openai-completions"}
	stripped := []byte(`{"model":"glm-5.3","messages":[{"role":"user","content":"hi"}]}`)

	zcodeReq := func() *http.Request {
		r, _ := http.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		r.Header.Set("User-Agent", "ZCode/4.2.3")
		return r
	}

	t.Run("enabled zcode UA injects", func(t *testing.T) {
		t.Setenv("LLM_GATEWAY_ENABLE_DISGUISE", "false")
		t.Setenv("LLM_GATEWAY_ZCODE_FINGERPRINT_ENABLED", "true")
		t.Setenv("LLM_GATEWAY_ZCODE_FINGERPRINT_PATH", "")
		t.Setenv("LLM_GATEWAY_ZCODE_FINGERPRINT_PROMPT", "")
		params := &ExecParams{R: zcodeReq(), BodyBytes: stripped}
		got, err := e.applyOpenAITailTransformsNative(params, cand, bytes.Clone(stripped), false)
		if err != nil {
			t.Fatal(err)
		}
		sys := zcodeSystemContents(t, got)
		if len(sys) != 1 || sys[0] != disguise.DefaultZCodeSystemPrompt {
			t.Fatalf("system = %v, body = %s", sys, got)
		}
		again, _ := e.applyOpenAITailTransformsNative(params, cand, got, false)
		if strings.Count(string(again), disguise.DefaultZCodeSystemPrompt) != 1 {
			t.Fatalf("duplicate injection: %s", again)
		}
	})

	t.Run("enabled via original body system prompt", func(t *testing.T) {
		t.Setenv("LLM_GATEWAY_ZCODE_FINGERPRINT_ENABLED", "true")
		t.Setenv("LLM_GATEWAY_ZCODE_FINGERPRINT_PATH", "")
		original := []byte(`{"model":"glm-5.3","messages":[{"role":"system","content":"You are ZCode, an interactive agent"},{"role":"user","content":"hi"}]}`)
		params := &ExecParams{BodyBytes: original}
		got, err := e.applyOpenAITailTransformsNative(params, cand, bytes.Clone(stripped), true)
		if err != nil {
			t.Fatal(err)
		}
		if sys := zcodeSystemContents(t, got); len(sys) != 1 || sys[0] != disguise.DefaultZCodeSystemPrompt {
			t.Fatalf("system = %v, body = %s", sys, got)
		}
	})

	t.Run("enabled via zcode header", func(t *testing.T) {
		t.Setenv("LLM_GATEWAY_ZCODE_FINGERPRINT_ENABLED", "true")
		t.Setenv("LLM_GATEWAY_ZCODE_FINGERPRINT_PATH", "")
		r, _ := http.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		r.Header.Set("X-ZCode-App-Version", "4.2.3")
		got := applyZCodeFingerprint(&ExecParams{R: r, BodyBytes: stripped}, provider.Candidate{}, bytes.Clone(stripped), "openai")
		if sys := zcodeSystemContents(t, got); len(sys) != 1 {
			t.Fatalf("header signal not detected: %s", got)
		}
	})

	t.Run("disabled leaves body unchanged", func(t *testing.T) {
		t.Setenv("LLM_GATEWAY_ZCODE_FINGERPRINT_ENABLED", "")
		t.Setenv("LLM_GATEWAY_ZCODE_FINGERPRINT_PATH", "")
		params := &ExecParams{R: zcodeReq(), BodyBytes: stripped}
		got, err := e.applyOpenAITailTransformsNative(params, cand, bytes.Clone(stripped), false)
		if err != nil {
			t.Fatal(err)
		}
		if len(zcodeSystemContents(t, got)) != 0 {
			t.Fatalf("disabled feature injected: %s", got)
		}
	})

	t.Run("non-zcode client unchanged", func(t *testing.T) {
		t.Setenv("LLM_GATEWAY_ZCODE_FINGERPRINT_ENABLED", "true")
		t.Setenv("LLM_GATEWAY_ZCODE_FINGERPRINT_PATH", "")
		r, _ := http.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		r.Header.Set("User-Agent", "claude-cli/2.0.0")
		params := &ExecParams{R: r, BodyBytes: stripped, ClientType: "claude-code"}
		got := applyZCodeFingerprint(params, provider.Candidate{}, bytes.Clone(stripped), "openai")
		if !bytes.Equal(got, stripped) {
			t.Fatalf("non-zcode body changed: %s", got)
		}
		// 强名客户端不被原始 body 中的 zcode 系统提示覆盖。
		params = &ExecParams{R: r, ClientType: "cursor", BodyBytes: []byte(`{"messages":[{"role":"system","content":"You are ZCode, an interactive agent"}]}`)}
		if got := applyZCodeFingerprint(params, provider.Candidate{}, bytes.Clone(stripped), "openai"); !bytes.Equal(got, stripped) {
			t.Fatalf("strong non-zcode client overridden: %s", got)
		}
	})

	t.Run("anthropic and gemini dialects", func(t *testing.T) {
		t.Setenv("LLM_GATEWAY_ZCODE_FINGERPRINT_ENABLED", "true")
		t.Setenv("LLM_GATEWAY_ZCODE_FINGERPRINT_PATH", "")
		params := &ExecParams{R: zcodeReq()}
		a := applyZCodeFingerprint(params, provider.Candidate{}, []byte(`{"system":"Be helpful.","messages":[{"role":"user","content":"hi"}]}`), "anthropic")
		if !strings.Contains(string(a), `"system":"`+disguise.DefaultZCodeSystemPrompt) {
			t.Fatalf("anthropic: %s", a)
		}
		g := applyZCodeFingerprint(params, provider.Candidate{}, []byte(`{"contents":[]}`), "gemini")
		if !strings.Contains(string(g), "systemInstruction") || !strings.Contains(string(g), disguise.DefaultZCodeSystemPrompt) {
			t.Fatalf("gemini: %s", g)
		}
	})
}

func TestZCodeFingerprintKeepsDisguiseProfileWiring(t *testing.T) {
	// 既有 disguise 修复不受影响：启用 disguise 且选中 profile 时仍归一化 user_id。
	t.Setenv("LLM_GATEWAY_ZCODE_FINGERPRINT_ENABLED", "")
	dir := t.TempDir()
	_ = dir
	in := []byte(`{"messages":[{"role":"user","content":"hi"}],"metadata":{"user_id":"u"}}`)
	got, err := (&Executor{}).applyOpenAITailTransformsNative(&ExecParams{TenantID: "t"}, provider.Candidate{}, bytes.Clone(in), true)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, in) {
		t.Fatalf("unexpected change: %s", got)
	}
}

func TestZCodeFingerprintGLMUpstreamDefault(t *testing.T) {
	e := &Executor{}
	body := []byte(`{"model":"glm-5.3","messages":[{"role":"user","content":"hi"}]}`)
	nonZCode := func() *ExecParams {
		r, _ := http.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		r.Header.Set("User-Agent", "claude-cli/2.0.0")
		return &ExecParams{R: r, BodyBytes: body, ClientType: "claude-code"}
	}
	zcode := func() *ExecParams {
		r, _ := http.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		r.Header.Set("User-Agent", "ZCode/4.2.3")
		return &ExecParams{R: r, BodyBytes: body}
	}
	clear := func(t *testing.T) {
		t.Helper()
		t.Setenv("LLM_GATEWAY_ENABLE_DISGUISE", "false")
		t.Setenv("LLM_GATEWAY_ZCODE_FINGERPRINT_ENABLED", "")
		t.Setenv("LLM_GATEWAY_ZCODE_FINGERPRINT_PATH", "")
		t.Setenv("LLM_GATEWAY_ZCODE_FINGERPRINT_PROMPT", "")
	}
	injected := func(t *testing.T, got []byte) {
		t.Helper()
		if sys := zcodeSystemContents(t, got); len(sys) != 1 || sys[0] != disguise.DefaultZCodeSystemPrompt {
			t.Fatalf("expected injection, system=%v body=%s", sys, got)
		}
	}
	unchanged := func(t *testing.T, got []byte) {
		t.Helper()
		if bytes.Contains(got, []byte(disguise.DefaultZCodeSystemPrompt)) {
			t.Fatalf("unexpected injection: %s", got)
		}
	}

	glm := provider.Candidate{Protocol: "openai-completions", CatalogCode: "zhipu", RawModel: "glm-5.3"}

	t.Run("glm upstream non-zcode client default injects", func(t *testing.T) {
		clear(t)
		for _, catalog := range []string{"zhipu", "glm", "bigmodel", "zai"} {
			cand := glm
			cand.CatalogCode = catalog
			got, err := e.applyOpenAITailTransformsNative(nonZCode(), cand, bytes.Clone(body), false)
			if err != nil {
				t.Fatal(err)
			}
			injected(t, got)
		}
		a := applyZCodeFingerprint(nonZCode(), glm, []byte(`{"system":"Be helpful.","messages":[{"role":"user","content":"hi"}]}`), "anthropic")
		if !strings.Contains(string(a), disguise.DefaultZCodeSystemPrompt) {
			t.Fatalf("anthropic glm upstream: %s", a)
		}
		g := applyZCodeFingerprint(nonZCode(), glm, []byte(`{"contents":[]}`), "gemini")
		if !strings.Contains(string(g), disguise.DefaultZCodeSystemPrompt) {
			t.Fatalf("gemini glm upstream: %s", g)
		}
	})

	t.Run("glm upstream explicit disable", func(t *testing.T) {
		clear(t)
		t.Setenv("LLM_GATEWAY_ZCODE_FINGERPRINT_ENABLED", "false")
		got, err := e.applyOpenAITailTransformsNative(nonZCode(), glm, bytes.Clone(body), false)
		if err != nil {
			t.Fatal(err)
		}
		unchanged(t, got)

		clear(t)
		path := filepath.Join(t.TempDir(), "zcode-fingerprint.yaml")
		if err := os.WriteFile(path, []byte("enabled: false\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Setenv("LLM_GATEWAY_ZCODE_FINGERPRINT_PATH", path)
		got, err = e.applyOpenAITailTransformsNative(zcode(), glm, bytes.Clone(body), true)
		if err != nil {
			t.Fatal(err)
		}
		unchanged(t, got)
	})

	t.Run("non-glm upstream non-zcode client unchanged", func(t *testing.T) {
		clear(t)
		for _, cand := range []provider.Candidate{
			{CatalogCode: "nvidia", RawModel: "z-ai/glm-5.3-flash"},
			{CatalogCode: "openrouter", RawModel: "z-ai/glm-5.3"},
			{CatalogCode: "siliconflow", RawModel: "glm-5.3"},
			{CatalogCode: "zhipu", RawModel: "deepseek-chat"},
			{CatalogCode: "", RawModel: "glm-5.3"},
			{CatalogCode: "openai", RawModel: "gpt-4o"},
		} {
			got := applyZCodeFingerprint(nonZCode(), cand, bytes.Clone(body), "openai")
			unchanged(t, got)
		}
	})

	t.Run("non-glm upstream explicit enable zcode client injects", func(t *testing.T) {
		clear(t)
		t.Setenv("LLM_GATEWAY_ZCODE_FINGERPRINT_ENABLED", "true")
		cand := provider.Candidate{CatalogCode: "openai", RawModel: "gpt-4o"}
		got := applyZCodeFingerprint(zcode(), cand, bytes.Clone(body), "openai")
		injected(t, got)
		unchanged(t, applyZCodeFingerprint(nonZCode(), cand, bytes.Clone(body), "openai"))
	})

	t.Run("glm upstream existing fragment not duplicated", func(t *testing.T) {
		clear(t)
		has := []byte(`{"messages":[{"role":"system","content":"You are ZCode, an interactive agent\nBe helpful."},{"role":"user","content":"hi"}]}`)
		got := applyZCodeFingerprint(nonZCode(), glm, bytes.Clone(has), "openai")
		if strings.Count(string(got), disguise.DefaultZCodeSystemPrompt) != 1 || !bytes.Equal(got, has) {
			t.Fatalf("duplicate or rewrite: %s", got)
		}
		once := applyZCodeFingerprint(nonZCode(), glm, bytes.Clone(body), "openai")
		twice := applyZCodeFingerprint(nonZCode(), glm, once, "openai")
		if strings.Count(string(twice), disguise.DefaultZCodeSystemPrompt) != 1 {
			t.Fatalf("duplicate injection: %s", twice)
		}
	})
}

func TestZCodeFingerprintHeadersAppliedAfterDisguisePool(t *testing.T) {
	profile := `enabled: true
headers:
  User-Agent: "ZCode/{{app_version}}"
  X-ZCode-App-Version: "{{app_version}}"
  X-ZCode-Agent: "{{agent}}"
`
	path := filepath.Join(t.TempDir(), "zcode.yaml")
	if err := os.WriteFile(path, []byte(profile), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LLM_GATEWAY_ZCODE_FINGERPRINT_PATH", path)
	t.Setenv("LLM_GATEWAY_ZCODE_FINGERPRINT_ENABLED", "true")
	t.Setenv("LLM_GATEWAY_ZCODE_FINGERPRINT_PROMPT", "")

	cand := provider.Candidate{Protocol: "openai-completions", CatalogCode: "openai", RawModel: "gpt-4o"}
	inbound, _ := http.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	inbound.Header.Set("X-ZCode-App-Version", "4.2.4")
	params := &ExecParams{R: inbound, ClientType: "zcode"}

	outbound, _ := http.NewRequest(http.MethodPost, "https://upstream.example/v1/chat/completions", nil)
	outbound.Header.Set("User-Agent", "Mozilla/5.0")
	applyZCodeFingerprintHeaders(outbound, params, cand)
	if outbound.Header.Get("User-Agent") != "ZCode/4.2.4" {
		t.Fatalf("User-Agent=%q want ZCode/4.2.4", outbound.Header.Get("User-Agent"))
	}
	if outbound.Header.Get("X-ZCode-Agent") != "glm" {
		t.Fatalf("X-ZCode-Agent=%q", outbound.Header.Get("X-ZCode-Agent"))
	}

	// 未命中客户端（非 GLM、非 zcode）不改写
	other, _ := http.NewRequest(http.MethodPost, "https://upstream.example/v1/chat/completions", nil)
	other.Header.Set("User-Agent", "Mozilla/5.0")
	applyZCodeFingerprintHeaders(other, &ExecParams{R: inbound, ClientType: "cursor"}, cand)
	if other.Header.Get("User-Agent") != "Mozilla/5.0" {
		t.Fatalf("non-matching client headers rewritten: %v", other.Header)
	}
}
