// Package secretmask redacts provider API keys and common bearer-token /
// credential shapes from text before it is sent to the summarizer LLM.
//
// Context (docs/omni-ref3 C2): compression and session-summary paths build a
// plain-text conversation digest and hand it to a "summary" model. That digest
// is derived from the user's raw message bodies, which can carry pasted API
// keys (OpenAI sk-..., Anthropic sk-ant-..., AWS AKIA..., generic Bearer tokens,
// Authorization headers). Without masking, those secrets leave the data plane
// for whatever model backs summary generation.
//
// Scope: this is a best-effort, pattern-based masker for the summarizer input
// only. It does NOT touch the request body forwarded to the upstream model —
// the outbound body is byte-faithful by design. The mask is one-way (the
// placeholder is not reversible), which is correct for summary input (the LLM
// only needs to know "a credential was present", not its value).
//
// False-negative risk: pattern-based masking can miss non-canonical secret
// shapes; this layer reduces, not eliminates, leakage. False-positive risk is
// bounded: the patterns are anchored to provider-specific prefixes/suffixes or
// well-known header forms, so legitimate prose is unlikely to match.
//
// ★ 2026-12-27（12 小时内修订审计 F1）★：**登记残余漏网面**（不在本轮修复
// 范围，但必须显式登记，避免"以为已经全覆盖"）。
//
//	本层只认**已知厂商前缀**。下列形态**仍然明文穿过**（实测）：
//
//	· `gsk_…`（Groq）—— 前缀不是 `sk-`/`sk_`
//	· `dop_v1_…`（DeepSeek）、`hf_…`（HuggingFace）等下划线族
//	· 任何**厂商未知**的凭据形态
//
//	⇒ ⇒ 本层是**减漏**不是**止漏**；调用方（尤其是 MCP 审计环这个
//	  **长期留存面**）不得据此假设"凭据一定已遮"。
package secretmask

import "regexp"

// Placeholder replaces any matched secret. Stable and grep-friendly.
const Placeholder = "[REDACTED]"

// secretPatterns matches canonical provider credential shapes. Order is not
// significant; matches do not overlap across these patterns.
//
// These mirror the detection patterns in safety/rules.go but are intentionally
// a separate, dependency-free set scoped to the summarizer use case — coupling
// summary masking to the (DB-backed, hot-reloaded) safety Rule system would
// add operational surface for a one-way text transform.
var secretPatterns = []*regexp.Regexp{
	// OpenAI: sk-...T3BlbkFJ... (the base64-decoded middle is constant).
	regexp.MustCompile(`sk-[a-zA-Z0-9]{20}T3BlbkFJ[a-zA-Z0-9]{20}`),
	// Anthropic: sk-ant-...
	regexp.MustCompile(`sk-ant-[a-zA-Z0-9\-]{20,}`),
	// Generic OpenAI-style sk- prefix with enough trailing entropy to avoid
	// clobbering common words; kept lenient to catch Project/Service keys too.
	//
	// ★ 2026-12-27（12 小时内修订审计 F1）★：**分隔符与本体都放宽**。
	//
	//	根因：原规则 `sk-[a-zA-Z0-9]{32,}` 的本体字符类**不含连字符**
	//	  ⇒ ⇒ 而 OpenAI 的 Project / Service / Live 形态
	//	    （`sk-proj-…` / `sk-svcacct-…` / `sk-live-…`）**本体里带连字符**
	//	  ⇒ ⇒ **整条规则匹配不上** ⇒ ⇒ 注释自称「kept lenient to catch
	//	    Project/Service keys too」，**实际恰好抓不到这两种形态**
	//	  ⇒ ⇒ 明文密钥进摘要输入与审计环（长期留存面）。
	//
	//	实测（2026-12-27）：`sk-proj-` + 48 位 ⇒ 脱敏后**逐字未变**。
	//
	//	修法：分隔符取 `[-_]`（并覆盖 `sk_` 形态）＋ 本体允许 `-`/`_`
	//	  ⇒ ⇒ Project / Service / Live / 下划线形态**全部命中**。
	//
	//	★ 误伤口径（fail-closed 方向）：本体阈值仍是 32 位 ⇒ ⇒ 短 slug
	//	  不受影响；长 slug 被遮属**宁可多遮**（本层是一面无回程的遮蔽器）。
	regexp.MustCompile(`sk[-_][a-zA-Z0-9\-_]{32,}`),
	// AWS access key id.
	regexp.MustCompile(`AKIA[0-9A-Z]{16}`),
	// Google API key.
	//
	// ★ 2026-12-27（12 小时内修订审计 F1）★：**下界改为 35 位或更长**。
	//
	//	根因：原规则 `AIza[0-9A-Za-z\-_]{35}` 的 35 是**恰好** 35 位
	//	  ⇒ ⇒ 更长的 Google key 只被遮掉前 35 位 ⇒ ⇒ **尾部逐字泄漏**
	//	  （实测：`AIza` + 41 位 ⇒ 输出 `[REDACTED]890ab` ⇒ 尾部 6 位外泄）。
	//
	//	修法：`{35,}`（35 位**或更长**）⇒ ⇒ 整条命中，不留尾巴。
	regexp.MustCompile(`AIza[0-9A-Za-z\-_]{35,}`),
	// Bearer / Authorization header values (case-insensitive scheme), up to the
	// next whitespace or quote — the token itself, not the surrounding header.
	regexp.MustCompile(`(?i)(bearer|authorization:\s*bearer)\s+[a-zA-Z0-9\-_.=]{20,}`),
	// x-api-key: <value> header form (Anthropic and others).
	regexp.MustCompile(`(?i)x-api-key:\s*[a-zA-Z0-9\-_]{20,}`),
}

// MaskSecrets returns a copy of text with every recognized credential shape
// replaced by Placeholder. It is safe for concurrent use (the regexps are
// compiled once and never mutated). Returns the original text if it is empty.
func MaskSecrets(text string) string {
	if text == "" {
		return text
	}
	out := text
	for _, re := range secretPatterns {
		out = re.ReplaceAllString(out, Placeholder)
	}
	return out
}
