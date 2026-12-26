package secretmask

import (
	"strings"
	"testing"
)

// TestMaskSecrets_ProviderKeys covers the canonical provider key shapes that
// are the primary C2 concern: keys pasted into conversation bodies.
func TestMaskSecrets_ProviderKeys(t *testing.T) {
	cases := []struct {
		name  string
		input string
	}{
		{"openai", "my key is sk-" + strings.Repeat("a", 20) + "T3BlbkFJ" + strings.Repeat("b", 20) + " ok"},
		{"anthropic", "use sk-ant-" + strings.Repeat("c", 40) + " for this"},
		{"openai-generic", "sk-" + strings.Repeat("d", 40)},
		{"aws", "creds AKIA" + strings.Repeat("0", 16) + " secret"},
		{"google", "api AIza" + strings.Repeat("e", 35) + " done"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out := MaskSecrets(c.input)
			if out == c.input {
				t.Fatalf("input unchanged; secret not masked: %s", c.input)
			}
			if !strings.Contains(out, Placeholder) {
				t.Fatalf("output missing placeholder %q: %s", Placeholder, out)
			}
		})
	}
}

// TestMaskSecrets_HyphenatedOpenAIKeys covers the OpenAI Project / Service /
// Live key shapes.
//
// ★ 2026-12-27（12 小时内修订审计 F1）★：原通用规则 `sk-[a-zA-Z0-9]{32,}`
// 的本体字符类不含连字符 ⇒ 而这三种形态本体带连字符 ⇒ **整条规则匹配不上**
// ⇒ 注释自称"kept lenient to catch Project/Service keys too"，实际恰好抓不到。
func TestMaskSecrets_HyphenatedOpenAIKeys(t *testing.T) {
	cases := []struct {
		name  string
		input string
	}{
		{"project", "sk-proj-" + strings.Repeat("a", 48)},
		{"service", "sk-svcacct-" + strings.Repeat("b", 48)},
		{"live", "sk-live-" + strings.Repeat("c", 48)},
		{"underscore", "sk_live_" + strings.Repeat("d", 40)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out := MaskSecrets(c.input)
			if out == c.input {
				t.Fatalf("input unchanged; secret not masked: %s", c.input)
			}
			if strings.Contains(out, "sk-proj-") || strings.Contains(out, "sk-svcacct-") ||
				strings.Contains(out, "sk-live-") || strings.Contains(out, "sk_live_") {
				t.Fatalf("secret prefix survived masking: %s", out)
			}
			if !strings.Contains(out, Placeholder) {
				t.Fatalf("output missing placeholder %q: %s", Placeholder, out)
			}
		})
	}
}

// TestMaskSecrets_LongerGoogleKeyHasNoTail covers the Google API key rule.
//
// ★ 2026-12-27（12 小时内修订审计 F1）★：原规则 `AIza[0-9A-Za-z\-_]{35}` 的
// 35 是**恰好** 35 位 ⇒ 更长的 key 只被遮掉前 35 位 ⇒ **尾部逐字泄漏**
// （实测 `AIza` + 41 位 ⇒ 输出 `[REDACTED]890ab`）。
func TestMaskSecrets_LongerGoogleKeyHasNoTail(t *testing.T) {
	// 41 位本体（超过规则原定的 35 位）。
	body := strings.Repeat("e", 35) + "TAILET"
	key := "AIza" + body
	out := MaskSecrets("key=" + key)
	if out == "key="+key {
		t.Fatalf("input unchanged; secret not masked: %s", out)
	}
	if strings.Contains(out, "TAILET") {
		t.Fatalf("key tail leaked past the placeholder: %s", out)
	}
	if !strings.Contains(out, Placeholder) {
		t.Fatalf("output missing placeholder %q: %s", Placeholder, out)
	}
}

// TestMaskSecrets_MaskingIsIdempotent guards the audit sink contract.
//
// ★ 2026-12-27（12 小时内修订审计 F1）★：MCP 审计环在**填值处**与**写入口闸**
// 两处都过脱敏器 ⇒ ⇒ 掩码必须**幂等**，否则重复遮一次会改写数据。
func TestMaskSecrets_MaskingIsIdempotent(t *testing.T) {
	inputs := []string{
		"sk-proj-" + strings.Repeat("a", 48),
		"AIza" + strings.Repeat("b", 41),
		"sk-ant-" + strings.Repeat("c", 40),
		"AKIA" + strings.Repeat("0", 16),
		"work 56551681@qq.com",
	}
	for _, in := range inputs {
		once := MaskSecrets(in)
		twice := MaskSecrets(once)
		if once != twice {
			t.Fatalf("masking is not idempotent: %q -> %q -> %q", in, once, twice)
		}
	}
}

// TestMaskSecrets_BearerTokens covers Authorization/Bearer header forms.
func TestMaskSecrets_BearerTokens(t *testing.T) {
	cases := []string{
		"Authorization: Bearer " + strings.Repeat("f", 40),
		"bearer " + strings.Repeat("g", 40),
		"x-api-key: " + strings.Repeat("h", 40),
	}
	for _, in := range cases {
		out := MaskSecrets(in)
		if out == in {
			t.Fatalf("bearer token not masked: %s", in)
		}
		if !strings.Contains(out, Placeholder) {
			t.Fatalf("output missing placeholder: %s", out)
		}
	}
}

// TestMaskSecrets_PreservesLegitText guards against false positives: ordinary
// prose and short tokens must survive unchanged.
func TestMaskSecrets_PreservesLegitText(t *testing.T) {
	cases := []string{
		"hello world",
		"please summarize this conversation",
		"the user asked about sky color", // "sky" must not match sk-
		"token count is 42",
		"a short id 12345",
	}
	for _, in := range cases {
		if out := MaskSecrets(in); out != in {
			t.Fatalf("legit text altered: %q -> %q", in, out)
		}
	}
}

// TestMaskSecrets_MultipleAndEmpty covers edge cases: multiple secrets in one
// string, empty input, and a string with no secrets.
func TestMaskSecrets_MultipleAndEmpty(t *testing.T) {
	// Multiple distinct secrets in one body.
	in := "key1 sk-" + strings.Repeat("a", 40) + " and key2 AKIA" + strings.Repeat("0", 16)
	out := MaskSecrets(in)
	if cnt := strings.Count(out, Placeholder); cnt != 2 {
		t.Fatalf("expected 2 placeholders, got %d in %q", cnt, out)
	}

	if MaskSecrets("") != "" {
		t.Fatal("empty input should return empty")
	}

	plain := "no secrets here at all"
	if MaskSecrets(plain) != plain {
		t.Fatal("plain text altered")
	}
}
