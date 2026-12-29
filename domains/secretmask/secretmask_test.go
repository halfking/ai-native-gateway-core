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
		{"openai-proj", "project key sk-proj-" + strings.Repeat("p", 48) + " ready"},
		{"anthropic", "use sk-ant-" + strings.Repeat("c", 40) + " for this"},
		{"openai-generic", "sk-" + strings.Repeat("d", 40)},
		{"aws", "creds AKIA" + strings.Repeat("0", 16) + " secret"},
		{"aws-sts", "temp ASIA" + strings.Repeat("T", 16) + " session"},
		{"google", "api AIza" + strings.Repeat("e", 35) + " done"},
		{"groq", "token gsk_" + strings.Repeat("g", 52) + " active"},
		{"cohere", "cohere key co-" + strings.Repeat("h", 40) + " live"},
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

// TestMaskSecrets_UnderscoreAndVendorFamilies covers the vendor families that
// F1 registered as residual leaks and L507 (audit §7-2) now masks.
//
// ★ 2026-12-27（12 小时内修订审计 §7-2／L507 轮）★：修前实测 ——
//
//	`gsk_`+52 ⇒ `g[REDACTED]`（首字母 `g` 残留）；`dop_v1_`/`hf_`/
//	`xoxb-`/`glpat-` ⇒ 整条明文穿过；`sk_live_` 短体（24 位）落在通用
//	规则 32 位下界之外 ⇒ 漏。
func TestMaskSecrets_UnderscoreAndVendorFamilies(t *testing.T) {
	cases := []struct {
		name string
		key  string
	}{
		{"groq", "gsk_" + strings.Repeat("g", 52)},
		{"digitalocean", "dop_v1_" + strings.Repeat("a", 64)},
		{"huggingface", "hf_" + strings.Repeat("h", 34)},
		{"stripe_live_short", "sk_live_" + strings.Repeat("s", 24)},
		{"stripe_test", "sk_test_" + strings.Repeat("t", 24)},
		{"stripe_restricted_live", "rk_live_" + strings.Repeat("r", 24)},
		{"github_ghp", "ghp_" + strings.Repeat("p", 36)},
		{"github_gho", "gho_" + strings.Repeat("o", 36)},
		{"github_fine_grained", "github_pat_" + strings.Repeat("q", 60)},
		{"slack_xoxb", "xoxb-1234567890-abcdefghijklmnop"},
		{"slack_xoxp", "xoxp-" + strings.Repeat("x", 20)},
		{"gitlab_glpat", "glpat-" + strings.Repeat("z", 20)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out := MaskSecrets(c.key)
			if out != Placeholder {
				t.Fatalf("whole key must collapse to %q, got %q", Placeholder, out)
			}
			// Guard the old gsk_ residual: a leading alphabet char must not survive.
			if strings.Contains(out, "g[REDACTED]") {
				t.Fatalf("leading prefix char survived masking: %q", out)
			}
		})
	}
}

// TestMaskSecrets_WordInternalIdentifiersSurvive guards the word-boundary fix
// for the generic sk[-_] rule.
//
// ★ 2026-12-27（12 小时内修订审计 §7-2／L507 轮）★：无 `\b` 时全仓 14 个
// 文件里的普通标识符（如 task_type_…）被整段遮掉；加 `\b` 后必须原样保留，
// 同时真实凭据（前接空格/引号/`=`/CJK）仍要遮。
func TestMaskSecrets_WordInternalIdentifiersSurvive(t *testing.T) {
	unchanged := []string{
		"TestProviderRefreshRunFromTask_RestoresSnapshotAndOverridesStatus",
		"task_type_tier_config_min_confidence_check",
		"task_default_routing_audit_action_check",
		"constraint task_type_tier_config_preferred_tier_check",
	}
	for _, in := range unchanged {
		if out := MaskSecrets(in); out != in {
			t.Fatalf("legit identifier altered: %q -> %q", in, out)
		}
	}
	masked := []string{
		" key sk-" + strings.Repeat("a", 40),
		"\"sk-" + strings.Repeat("b", 40) + "\"",
		"token=sk-" + strings.Repeat("c", 40),
		"密钥sk-" + strings.Repeat("d", 40),
		"api_key: sk-" + strings.Repeat("e", 40),
		// MCP 工具名把工具名拼在凭据前面（`chosen__` + secret）⇒ 必须仍遮。
		"chosen__sk-proj-" + strings.Repeat("f", 48),
		// 词内 sk_ 与真实凭据粘在同一 token：跳过词内命中后必须续扫到
		// `_` 后的真实凭据（修前整段被吞 ⇒ 漏遮）。
		"task_type_sk-" + strings.Repeat("f", 40),
		"task_type_sk-proj-" + strings.Repeat("f", 40),
		"risk_sk_live_" + strings.Repeat("g", 24),
	}
	for _, in := range masked {
		out := MaskSecrets(in)
		if out == in || !strings.Contains(out, Placeholder) {
			t.Fatalf("real key next to delimiter must still be masked: %q -> %q", in, out)
		}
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
		"gsk_" + strings.Repeat("g", 52),
		"hf_" + strings.Repeat("h", 34),
		"sk_live_" + strings.Repeat("s", 24),
		"xoxb-1234567890-abcdefghijklmnop",
		"glpat-" + strings.Repeat("z", 20),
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
