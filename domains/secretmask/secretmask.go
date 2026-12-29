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
// ★ 2026-12-27（12 小时内修订审计 §7-2／L507 轮）★：**扩规则表 + 修词内误伤**。
//
//	F1 登记的下划线族残余本轮收口（逐条按原始报文/公开格式实测）：
//
//	· `gsk_…`（Groq）—— 旧通用规则无词首边界，`sk_` 子串被吞 ⇒ 输出
//	  `g[REDACTED]`（首字母 `g` 残留）；现由独立规则整条遮成 `[REDACTED]`。
//	· `dop_v1_…`（DigitalOcean）、`hf_…`（HuggingFace）、Stripe
//	  `sk_live_`/`sk_test_`/`rk_live_`/`rk_test_`、GitHub `ghp_…` 等与
//	  `github_pat_…`、Slack `xoxb-…` 等、GitLab `glpat-…`
//	  —— 修前**整条明文穿过**；现各有一条独立规则（放在通用 `sk[-_]`
//	  之前，先吃具体前缀）。
//
//	同时修**词内误伤**：通用规则 `sk[-_][a-zA-Z0-9\-_]{32,}` 没有词首守卫
//	⇒ 仓库里 `[A-Za-z0-9]sk[-_]…` 的普通标识符被整段遮掉（实测 14 个
//	  文件：`task_type_tier_config_min_confidence_check`、
//	  `TestProviderRefreshRunFromTask_RestoresSnapshotAndOverridesStatus`
//	  等）⇒ 加「前一字节非 ASCII 字母/数字」守卫后全仓同形扫描 0 命中，
//	  而 `__`、引号、`=`、冒号、CJK 后的真实凭据仍全部遮住
//	  （`\b` 不行：RE2 把 `_` 当词字符 ⇒ `chosen__sk-proj-…` 会漏）。
//
//	★ 仍然登记残余：**厂商未知**（无固定前缀）的凭据形态本层仍抓不到
//	  ⇒ 本层是**减漏**不是**止漏**；调用方（尤其是 MCP 审计环这个
//	  **长期留存面**）不得据此假设"凭据一定已遮"。
package secretmask

import (
	"regexp"
	"strings"
)

// Placeholder replaces any matched secret. Stable and grep-friendly.
const Placeholder = "[REDACTED]"

// secretRule 是一条脱敏规则。
type secretRule struct {
	re *regexp.Regexp
	// wordStart 为 true 时，命中必须落在「词首」：前一个字节不能是 ASCII
	// 字母或数字（字符串开头、空白、标点、CJK、`_` 都算词首）。
	//
	// ★ 2026-12-27（审计 §7-2／L507 轮）★：为什么不用 `\b` —— RE2 的 `\b`
	// 把 `_` 当词字符 ⇒ MCP 工具名 `chosen__sk-proj-…` 里凭据紧贴 `__`
	// ⇒ `\b` 不成立 ⇒ **真实凭据漏遮**（既有审计环测试当场抓红）。
	// 「前一字节非 ASCII 字母/数字」⇒ `__` 后、CJK 后、引号后照样遮，
	// 而 `task_type_…` 里 `sk_` 前是字母 ⇒ 不遮。
	wordStart bool
}

// secretPatterns matches canonical provider credential shapes. Order matters
// only in that specific provider prefixes precede the generic sk[-_] rule;
// matches do not overlap once an earlier rule has replaced its span.
//
// These mirror the detection patterns in safety/rules.go but are intentionally
// a separate, dependency-free set scoped to the summarizer use case — coupling
// summary masking to the (DB-backed, hot-reloaded) safety Rule system would
// add operational surface for a one-way text transform.
var secretPatterns = []secretRule{
	// OpenAI: sk-...T3BlbkFJ... (the base64-decoded middle is constant).
	{re: regexp.MustCompile(`sk-[a-zA-Z0-9]{20}T3BlbkFJ[a-zA-Z0-9]{20}`)},
	// Anthropic: sk-ant-...
	{re: regexp.MustCompile(`sk-ant-[a-zA-Z0-9\-]{20,}`)},
	// ★ 2026-12-27（12 小时内修订审计 §7-2／L507 轮）★：**下划线族／厂商前缀**。
	//
	//	先于通用 `sk[-_]` 匹配；下界按公开格式留余量；厂商未知形态不在
	//	本层承诺范围（见包注释）。这些规则**不加** wordStart：固定前缀
	//	本身够长 ⇒ 词内误伤极小，而凭据贴在 `__`/标识符后时仍要遮。
	//
	// Groq: gsk_<52 alnum>.
	{re: regexp.MustCompile(`gsk_[a-zA-Z0-9]{32,}`)},
	// DigitalOcean personal access token: dop_v1_<64 hex>.
	{re: regexp.MustCompile(`dop_v1_[a-zA-Z0-9]{24,}`)},
	// HuggingFace access token: hf_<34 alnum>.
	{re: regexp.MustCompile(`hf_[a-zA-Z0-9]{30,}`)},
	// Stripe secret / restricted keys: sk_live_/sk_test_/rk_live_/rk_test_.
	// (24+ after prefix in production; 16 keeps fixture-sized keys covered.)
	{re: regexp.MustCompile(`(?:sk|rk)_(?:live|test)_[a-zA-Z0-9]{16,}`)},
	// GitHub classic tokens (ghp/gho/ghu/ghs/ghr) and fine-grained PATs.
	{re: regexp.MustCompile(`gh[pousr]_[a-zA-Z0-9]{30,}`)},
	{re: regexp.MustCompile(`github_pat_[a-zA-Z0-9_]{40,}`)},
	// Slack tokens (xoxa/xoxb/xoxp/xoxr/xoxs).
	{re: regexp.MustCompile(`xox[baprs]-[a-zA-Z0-9-]{10,}`)},
	// GitLab personal access token.
	{re: regexp.MustCompile(`glpat-[a-zA-Z0-9_-]{16,}`)},
	// ★ 2026-12-29（供应商凭据统一测试验收缺口轮）★：**catalog 供应商前缀**。
	//
	//	根因：审计 §4.2 的「secretmask 规则全覆盖」逐条核实 ⇒ 本层**没有**
	//	任何一条规则覆盖以下 5 个**已在 catalog 内启用**的供应商形态
	//	⇒ 它们的 key 在摘要输入 / 审计环（长期留存面）里**整条明文穿过**。
	//
	//	实测（2026-12-29，admin/supplier_credential_mask_test.go 暴露）：
	//
	//	· Cohere      `co-…`      ⇒ 整条明文穿过
	//	· Perplexity  `pplx-…`    ⇒ 整条明文穿过
	//	· xAI (Grok)  `xai-…`      ⇒ 整条明文穿过
	//	· NVIDIA NIM  `nvapi-…`    ⇒ 整条明文穿过
	//	· Fireworks   `fw_…`       ⇒ 整条明文穿过
	//
	//	这 5 条**不加** wordStart（与既有厂商前缀规则同口径：固定前缀本身
	//	够长 ⇒ 词内误伤极小，而凭据贴在 `__`/标识符后时仍要遮）。
	//
	//	下界按各厂商公开格式留余量；`co-` / `xai-` 这类短前缀要求本体
	//	≥ 20 位，避免把普通英文单词（如 `co-` 后接长词）误当凭据。
	//
	//	★ 仍然登记残余：厂商未知（无固定前缀）形态本层仍抓不到
	//	  ⇒ 本层是**减漏**不是**止漏**（见包注释）。
	//
	// Cohere API key: co-<40 alnum>.
	{re: regexp.MustCompile(`co-[a-zA-Z0-9]{20,}`)},
	// Perplexity API key: pplx-<40+ alnum>.
	{re: regexp.MustCompile(`pplx-[a-zA-Z0-9]{20,}`)},
	// xAI (Grok) API key: xai-<80 alnum>.
	{re: regexp.MustCompile(`xai-[a-zA-Z0-9]{20,}`)},
	// NVIDIA NIM API key: nvapi-<40 alnum>.
	{re: regexp.MustCompile(`nvapi-[a-zA-Z0-9]{20,}`)},
	// Fireworks AI API key: fw_<32+ alnum>.
	{re: regexp.MustCompile(`fw_[a-zA-Z0-9]{20,}`)},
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
	//
	//	★ 2026-12-27（12 小时内修订审计 §7-2／L507 轮）★：**词首守卫**。
	//	  修前无守卫 ⇒ 普通标识符里 `[A-Za-z0-9]sk[-_]…`（如
	//	  `task_type_tier_config_min_confidence_check`）被整段遮掉（全仓
	//	  14 个文件命中）；加「前一字节非 ASCII 字母/数字」守卫后全仓
	//	  同形 0 命中，而 `__`／引号／`=`／冒号／CJK 后的真实凭据仍遮。
	{re: regexp.MustCompile(`sk[-_][a-zA-Z0-9\-_]{32,}`), wordStart: true},
	// AWS access key id (AKIA = permanent IAM, ASIA = STS temporary).
	{re: regexp.MustCompile(`(AKIA|ASIA)[0-9A-Z]{16}`)},
	// Google API key.
	//
	// ★ 2026-12-27（12 小时内修订审计 F1）★：**下界改为 35 位或更长**。
	//
	//	根因：原规则 `AIza[0-9A-Za-z\-_]{35}` 的 35 是**恰好** 35 位
	//	  ⇒ ⇒ 更长的 Google key 只被遮掉前 35 位 ⇒ ⇒ **尾部逐字泄漏**
	//	  （实测：`AIza` + 41 位 ⇒ 输出 `[REDACTED]890ab` ⇒ 尾部 6 位外泄）。
	//
	//	修法：`{35,}`（35 位**或更长**）⇒ ⇒ 整条命中，不留尾巴。
	{re: regexp.MustCompile(`AIza[0-9A-Za-z\-_]{35,}`)},
	// Bearer / Authorization header values (case-insensitive scheme), up to the
	// next whitespace or quote — the token itself, not the surrounding header.
	{re: regexp.MustCompile(`(?i)(bearer|authorization:\s*bearer)\s+[a-zA-Z0-9\-_.=]{20,}`)},
	// x-api-key: <value> header form (Anthropic and others).
	{re: regexp.MustCompile(`(?i)x-api-key:\s*[a-zA-Z0-9\-_]{20,}`)},
}

// MaskSecrets returns a copy of text with every recognized credential shape
// replaced by Placeholder. It is safe for concurrent use (the regexps are
// compiled once and never mutated). Returns the original text if it is empty.
func MaskSecrets(text string) string {
	if text == "" {
		return text
	}
	out := text
	for _, rule := range secretPatterns {
		if rule.wordStart {
			out = replaceAtWordStart(rule.re, out)
			continue
		}
		out = rule.re.ReplaceAllString(out, Placeholder)
	}
	return out
}

// replaceAtWordStart 等价于 ReplaceAllString(out, Placeholder)，但跳过
// 「前一字节是 ASCII 字母或数字」的命中（词内标识符，如 `task_type_…`）。
//
// ★ 2026-12-27（L507 补记）★：词内命中被跳过时必须**继续向后扫**，不能
// 直接 continue 到下一个不重叠匹配 —— 正则的贪心匹配会把词内 `sk_` 之后
// 直到 token 末尾的字符全吃进去（字符类含 `-`/`_`/字母数字）⇒ 若同一 token
// 后面还粘着真实凭据（实测 `task_type_sk-<40>`）⇒ 整段被算作「词内命中」
// 跳过 ⇒ **真实凭据漏遮**。修法：跳过时从命中起点 +1 重新搜索，让后面
// 位于词首（如 `_` 之后）的 `sk-…` 仍能被找到。
func replaceAtWordStart(re *regexp.Regexp, text string) string {
	var b strings.Builder
	b.Grow(len(text))
	last, pos := 0, 0
	for pos < len(text) {
		loc := re.FindStringIndex(text[pos:])
		if loc == nil {
			break
		}
		start, end := pos+loc[0], pos+loc[1]
		if start > 0 && isASCIIAlnum(text[start-1]) {
			// 词内命中：只跳过这个起点，继续向后找词首命中。
			pos = start + 1
			continue
		}
		b.WriteString(text[last:start])
		b.WriteString(Placeholder)
		last = end
		pos = end
	}
	if last == 0 {
		return text
	}
	b.WriteString(text[last:])
	return b.String()
}

// isASCIIAlnum 报告字节是否是 ASCII 字母或数字（不含 `_`：`chosen__sk-…`
// 这类凭据紧贴 `__` 的形态仍属词首）。
func isASCIIAlnum(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}
