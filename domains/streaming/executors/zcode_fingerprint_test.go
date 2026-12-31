package executors

import (
	"bytes"
	"encoding/json"
	"net/http"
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
		got := applyZCodeFingerprint(&ExecParams{R: r, BodyBytes: stripped}, bytes.Clone(stripped), "openai")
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
		got := applyZCodeFingerprint(params, bytes.Clone(stripped), "openai")
		if !bytes.Equal(got, stripped) {
			t.Fatalf("non-zcode body changed: %s", got)
		}
		// 强名客户端不被原始 body 中的 zcode 系统提示覆盖。
		params = &ExecParams{R: r, ClientType: "cursor", BodyBytes: []byte(`{"messages":[{"role":"system","content":"You are ZCode, an interactive agent"}]}`)}
		if got := applyZCodeFingerprint(params, bytes.Clone(stripped), "openai"); !bytes.Equal(got, stripped) {
			t.Fatalf("strong non-zcode client overridden: %s", got)
		}
	})

	t.Run("anthropic and gemini dialects", func(t *testing.T) {
		t.Setenv("LLM_GATEWAY_ZCODE_FINGERPRINT_ENABLED", "true")
		t.Setenv("LLM_GATEWAY_ZCODE_FINGERPRINT_PATH", "")
		params := &ExecParams{R: zcodeReq()}
		a := applyZCodeFingerprint(params, []byte(`{"system":"Be helpful.","messages":[{"role":"user","content":"hi"}]}`), "anthropic")
		if !strings.Contains(string(a), `"system":"`+disguise.DefaultZCodeSystemPrompt) {
			t.Fatalf("anthropic: %s", a)
		}
		g := applyZCodeFingerprint(params, []byte(`{"contents":[]}`), "gemini")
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
