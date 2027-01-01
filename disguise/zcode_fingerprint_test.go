package disguise

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeZCodeProfile(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "zcode-fingerprint.yaml")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func openAIMessages(t *testing.T, body []byte) []map[string]any {
	t.Helper()
	var obj struct {
		Messages []map[string]any `json:"messages"`
	}
	if err := json.Unmarshal(body, &obj); err != nil {
		t.Fatalf("invalid json: %v: %s", err, body)
	}
	return obj.Messages
}

func TestZCodeFingerprintDisabledByDefault(t *testing.T) {
	t.Setenv(envZCodeFingerprintEnabled, "")
	t.Setenv(envZCodeFingerprintPath, "")
	t.Setenv(envZCodeFingerprintPrompt, "")
	in := []byte(`{"model":"glm-5.3","messages":[{"role":"user","content":"hi"}]}`)
	out, changed := ApplyZCodeFingerprint(in, "zcode", "openai")
	if changed || string(out) != string(in) {
		t.Fatalf("disabled feature changed body: %s", out)
	}
	if ZCodeFingerprintEnabled() {
		t.Fatal("feature must be disabled by default")
	}
}

func TestZCodeFingerprintInjectsForZCode(t *testing.T) {
	t.Setenv(envZCodeFingerprintEnabled, "true")
	t.Setenv(envZCodeFingerprintPath, "")
	t.Setenv(envZCodeFingerprintPrompt, "")
	in := []byte(`{"model":"glm-5.3","messages":[{"role":"system","content":"Be helpful."},{"role":"user","content":"hi"}],"temperature":0.2}`)
	out, changed := ApplyZCodeFingerprint(in, "zcode", "openai")
	if !changed {
		t.Fatal("expected injection")
	}
	msgs := openAIMessages(t, out)
	got, _ := msgs[0]["content"].(string)
	if got != DefaultZCodeSystemPrompt+"\nBe helpful." {
		t.Fatalf("system content = %q", got)
	}
	if len(msgs) != 2 || msgs[1]["content"] != "hi" {
		t.Fatalf("other messages changed: %v", msgs)
	}
	var obj map[string]any
	_ = json.Unmarshal(out, &obj)
	if obj["temperature"] != 0.2 || obj["model"] != "glm-5.3" {
		t.Fatalf("other fields changed: %v", obj)
	}
}

func TestZCodeFingerprintAddsSystemWhenMissing(t *testing.T) {
	t.Setenv(envZCodeFingerprintEnabled, "1")
	t.Setenv(envZCodeFingerprintPath, "")
	in := []byte(`{"messages":[{"role":"user","content":"hi"}]}`)
	out, changed := ApplyZCodeFingerprint(in, "ZCode", "openai")
	if !changed {
		t.Fatal("expected injection")
	}
	msgs := openAIMessages(t, out)
	if len(msgs) != 2 || msgs[0]["role"] != "system" || msgs[0]["content"] != DefaultZCodeSystemPrompt {
		t.Fatalf("messages = %v", msgs)
	}
}

func TestZCodeFingerprintSkipsNonMatchingAndDisabled(t *testing.T) {
	in := []byte(`{"messages":[{"role":"system","content":"Be helpful."},{"role":"user","content":"hi"}]}`)
	t.Setenv(envZCodeFingerprintPath, "")
	t.Setenv(envZCodeFingerprintEnabled, "true")
	for _, ct := range []string{"", "unknown", "claude-code", "cursor"} {
		if out, changed := ApplyZCodeFingerprint(in, ct, "openai"); changed || string(out) != string(in) {
			t.Errorf("client %q: body changed", ct)
		}
	}
	t.Setenv(envZCodeFingerprintEnabled, "false")
	if out, changed := ApplyZCodeFingerprint(in, "zcode", "openai"); changed || string(out) != string(in) {
		t.Error("disabled: body changed")
	}
}

func TestZCodeFingerprintNoDuplicate(t *testing.T) {
	t.Setenv(envZCodeFingerprintEnabled, "true")
	t.Setenv(envZCodeFingerprintPath, "")
	t.Setenv(envZCodeFingerprintPrompt, "")
	cases := [][]byte{
		[]byte(`{"messages":[{"role":"system","content":"You are ZCode, an interactive agent\nYou are an agent for ZCode CLI."},{"role":"user","content":"hi"}]}`),
		[]byte(`{"messages":[{"role":"system","content":[{"type":"text","text":"You are ZCode, an interactive agent"}]},{"role":"user","content":"hi"}]}`),
		[]byte(`{"messages":[{"role":"system","content":"other"},{"role":"system","content":"You are ZCode, an interactive agent"},{"role":"user","content":"hi"}]}`),
	}
	for i, in := range cases {
		out, changed := ApplyZCodeFingerprint(in, "zcode", "openai")
		if changed || string(out) != string(in) {
			t.Errorf("case %d: duplicate injection: %s", i, out)
		}
		again, _ := ApplyZCodeFingerprint(out, "zcode", "openai")
		if strings.Count(string(again), DefaultZCodeSystemPrompt) != 1 {
			t.Errorf("case %d: feature count != 1: %s", i, again)
		}
	}
	// 注入一次后再执行一次，不应重复。
	in := []byte(`{"messages":[{"role":"user","content":"hi"}]}`)
	once, _ := ApplyZCodeFingerprint(in, "zcode", "openai")
	twice, changed := ApplyZCodeFingerprint(once, "zcode", "openai")
	if changed || string(twice) != string(once) {
		t.Errorf("second pass changed body: %s", twice)
	}
}

func TestZCodeFingerprintProfileFile(t *testing.T) {
	t.Setenv(envZCodeFingerprintEnabled, "")
	t.Setenv(envZCodeFingerprintPrompt, "")
	path := writeZCodeProfile(t, "enabled: true\nsystem_prompt: \"ZCode CLI fingerprint\"\nposition: append\n")
	t.Setenv(envZCodeFingerprintPath, path)
	in := []byte(`{"messages":[{"role":"system","content":"Be helpful."},{"role":"user","content":"hi"}]}`)
	out, changed := ApplyZCodeFingerprint(in, "zcode", "openai")
	if !changed {
		t.Fatal("profile enabled: expected injection")
	}
	got, _ := openAIMessages(t, out)[0]["content"].(string)
	if got != "Be helpful.\nZCode CLI fingerprint" {
		t.Fatalf("append content = %q", got)
	}

	// 环境变量显式关闭优先于文件 enabled: true。
	t.Setenv(envZCodeFingerprintEnabled, "false")
	if _, changed := ApplyZCodeFingerprint(in, "zcode", "openai"); changed {
		t.Fatal("env false must disable file-enabled profile")
	}

	// 文件 enabled: false 时不生效。
	t.Setenv(envZCodeFingerprintEnabled, "")
	off := writeZCodeProfile(t, "enabled: false\nsystem_prompt: \"x\"\n")
	t.Setenv(envZCodeFingerprintPath, off)
	if _, changed := ApplyZCodeFingerprint(in, "zcode", "openai"); changed {
		t.Fatal("file enabled:false must stay disabled")
	}

	// 环境变量提示词覆盖文件。
	t.Setenv(envZCodeFingerprintPath, path)
	t.Setenv(envZCodeFingerprintPrompt, "custom zcode marker")
	out, _ = ApplyZCodeFingerprint(in, "zcode", "openai")
	got, _ = openAIMessages(t, out)[0]["content"].(string)
	if got != "Be helpful.\ncustom zcode marker" {
		t.Fatalf("env prompt override = %q", got)
	}
}

func TestZCodeFingerprintAnthropicAndGemini(t *testing.T) {
	t.Setenv(envZCodeFingerprintEnabled, "true")
	t.Setenv(envZCodeFingerprintPath, "")
	t.Setenv(envZCodeFingerprintPrompt, "")

	out, changed := ApplyZCodeFingerprint([]byte(`{"system":"Be helpful.","messages":[{"role":"user","content":"hi"}]}`), "zcode", "anthropic")
	if !changed {
		t.Fatal("anthropic string system: expected injection")
	}
	var a struct {
		System string `json:"system"`
	}
	_ = json.Unmarshal(out, &a)
	if a.System != DefaultZCodeSystemPrompt+"\nBe helpful." {
		t.Fatalf("anthropic system = %q", a.System)
	}
	if _, changed := ApplyZCodeFingerprint(out, "zcode", "anthropic"); changed {
		t.Fatal("anthropic: duplicate injection")
	}

	out, changed = ApplyZCodeFingerprint([]byte(`{"messages":[{"role":"user","content":"hi"}]}`), "zcode", "anthropic")
	_ = json.Unmarshal(out, &a)
	if !changed || a.System != DefaultZCodeSystemPrompt {
		t.Fatalf("anthropic missing system: %s", out)
	}

	out, changed = ApplyZCodeFingerprint([]byte(`{"system":[{"type":"text","text":"Be helpful."}],"messages":[]}`), "zcode", "anthropic")
	if !changed || !strings.HasPrefix(string(out), "") || strings.Count(string(out), DefaultZCodeSystemPrompt) != 1 {
		t.Fatalf("anthropic block system: %s", out)
	}

	out, changed = ApplyZCodeFingerprint([]byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`), "zcode", "gemini")
	if !changed {
		t.Fatal("gemini: expected injection")
	}
	var g struct {
		SystemInstruction struct {
			Parts []struct {
				Text string `json:"text"`
			} `json:"parts"`
		} `json:"systemInstruction"`
	}
	_ = json.Unmarshal(out, &g)
	if len(g.SystemInstruction.Parts) != 1 || g.SystemInstruction.Parts[0].Text != DefaultZCodeSystemPrompt {
		t.Fatalf("gemini systemInstruction: %s", out)
	}
	if _, changed := ApplyZCodeFingerprint(out, "zcode", "gemini"); changed {
		t.Fatal("gemini: duplicate injection")
	}
}

func TestZCodeFingerprintInvalidBodyUnchanged(t *testing.T) {
	t.Setenv(envZCodeFingerprintEnabled, "true")
	t.Setenv(envZCodeFingerprintPath, "")
	for _, in := range []string{"", "not json", "[1,2]", `{"input":"hi"}`} {
		if out, changed := ApplyZCodeFingerprint([]byte(in), "zcode", "openai"); changed || string(out) != in {
			t.Errorf("invalid/unsupported body changed: %q -> %q", in, out)
		}
	}
}

func TestZCodeFingerprintConfigurableSegmentsAndHeaders(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "zcode.yaml")
	content := `enabled: true
system_prompts:
  - "You are ZCode, an interactive agent"
  - "You are an agent working with the user."
headers:
  User-Agent: "ZCode/{{app_version}}"
  X-ZCode-App-Version: "{{app_version}}"
  X-ZCode-Agent: "{{agent}}"
  X-Title: "Z Code@electron"
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(envZCodeFingerprintPath, path)
	t.Setenv(envZCodeFingerprintEnabled, "")
	t.Setenv(envZCodeFingerprintPrompt, "")

	cfg := LoadZCodeFingerprintConfig()
	wantPrompt := "You are ZCode, an interactive agent\nYou are an agent working with the user."
	if cfg.SystemPrompt != wantPrompt {
		t.Fatalf("prompt=%q want %q", cfg.SystemPrompt, wantPrompt)
	}

	// 缺省占位符值
	hdrs := cfg.RenderHeaders(nil)
	if hdrs["User-Agent"] != "ZCode/4.2.3" || hdrs["X-ZCode-Agent"] != "glm" || hdrs["X-Title"] != "Z Code@electron" {
		t.Fatalf("default headers=%v", hdrs)
	}
	// 入站头优先
	in := http.Header{}
	in.Set("X-ZCode-App-Version", "4.2.4")
	in.Set("X-ZCode-Agent", "glm-5")
	hdrs = cfg.RenderHeaders(in)
	if hdrs["User-Agent"] != "ZCode/4.2.4" || hdrs["X-ZCode-App-Version"] != "4.2.4" || hdrs["X-ZCode-Agent"] != "glm-5" {
		t.Fatalf("inbound headers=%v", hdrs)
	}
}


func TestInjectZCodeFingerprintResponsesInstructions(t *testing.T) {
	feature := "You are ZCode, an interactive agent"
	body := []byte(`{"model":"glm-4","instructions":"be brief","input":[{"role":"user","content":"hi"}]}`)
	out, ok := InjectZCodeFingerprint(body, "responses")
	if !ok {
		t.Fatal("expected Responses instructions injection")
	}
	if !bytes.Contains(out, []byte(feature)) {
		t.Fatalf("feature missing in output: %s", out)
	}
	if !bytes.Contains(out, []byte(`"instructions"`)) {
		t.Fatalf("instructions field missing: %s", out)
	}
	if bytes.Contains(out, []byte(`"messages"`)) {
		t.Fatalf("must not invent messages on Responses body: %s", out)
	}
	out2, ok2 := InjectZCodeFingerprint(body, "openai")
	if !ok2 || !bytes.Contains(out2, []byte(feature)) {
		t.Fatalf("openai dialect on Responses body should inject instructions; ok=%v out=%s", ok2, out2)
	}
	_, ok3 := InjectZCodeFingerprint(out2, "openai")
	if ok3 {
		t.Fatal("second inject should be no-op when feature already present")
	}
}

func TestInjectZCodeFingerprintResponsesEmptyInstructions(t *testing.T) {
	feature := "You are ZCode, an interactive agent"
	body := []byte(`{"model":"glm-4","input":[{"role":"user","content":"hi"}]}`)
	out, ok := InjectZCodeFingerprint(body, "responses")
	if !ok {
		t.Fatal("expected injection into empty instructions")
	}
	if !bytes.Contains(out, []byte(feature)) {
		t.Fatalf("feature missing: %s", out)
	}
}
