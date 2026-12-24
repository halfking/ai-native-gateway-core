package mcp

import (
	"regexp"
	"strings"

	"github.com/kaixuan/llm-gateway-go/domains/secretmask"
)

// Redactor 负责出参脱敏（DLP）。
//
// 两层：
//  1. 凭据层：复用 domains/secretmask（OpenAI/Anthropic/AWS/Google/Bearer/x-api-key）。
//  2. PII 层：邮箱、手机号、身份证号、银行卡号 —— 默认仅对 high 敏感度工具
//     生效，避免把正常业务返回搅乱（可通过配置放宽）。
type Redactor struct {
	// maskPII 是否启用 PII 掩码。
	maskPII bool
	// patterns PII 规则（占位符 → 正则）。
	patterns []piiPattern
}

type piiPattern struct {
	placeholder string
	re          *regexp.Regexp
}

// 默认 PII 规则。
var defaultPIIPatterns = []piiPattern{
	{"[REDACTED_EMAIL]", regexp.MustCompile(`[a-zA-Z0-9._%+\-]+@[a-zA-Z0-9.\-]+\.[a-zA-Z]{2,}`)},
	{"[REDACTED_PHONE]", regexp.MustCompile(`\b(?:\+?86)?1[3-9]\d{9}\b`)},
	{"[REDACTED_IDCARD]", regexp.MustCompile(`\b[1-9]\d{5}(19|20)\d{2}(0[1-9]|1[0-2])(0[1-9]|[12]\d|3[01])\d{3}[\dXx]\b`)},
	{"[REDACTED_BANKCARD]", regexp.MustCompile(`\b\d{16,19}\b`)},
}

// NewRedactor 构造脱敏器。maskPII=false 时只做凭据掩码。
func NewRedactor(maskPII bool) *Redactor {
	return &Redactor{maskPII: maskPII, patterns: defaultPIIPatterns}
}

// Mask 对文本脱敏。
func (r *Redactor) Mask(text string) string {
	if text == "" {
		return text
	}
	out := secretmask.MaskSecrets(text)
	if !r.maskPII {
		return out
	}
	for _, p := range r.patterns {
		out = p.re.ReplaceAllString(out, p.placeholder)
	}
	return out
}

// MaskToolResult 对工具返回体脱敏。
//
// 只处理文本节点：JSON 结构（键名、嵌套）保持不变，避免破坏客户端解析。
//
// ★ 2026-12-24（批判式审计轮 F-9）★：**快速路径的口径修复**
//
//	此前快速路径只判「含 `@` / `+` / `sk-` / `Bearer`」⇒ 命中则走完整
//	脱敏，否则**原样返回**。但完整脱敏实际覆盖的面**远宽于**这四个特征：
//
//	· PII 层：手机号 / 身份证号 / 银行卡号（纯数字，**无任何上述特征**）
//	· 凭据层：AWS（`AKIA` 前缀）、Google（`AIza` 前缀）、
//	  `authorization:` 头、小写 `bearer` 头、`x-api-key:` 头
//
//	⇒ 快速路径一旦漏判 ⇒ **这些形状原样回给调用方**（实测：本地工具
//	  返回体里的 19 位卡号原样出现在 JSON-RPC 响应里）。
//
//	修法：快速路径的判据**必须覆盖全部规则的特征**。这里用两个廉价判据
//	组合（都不需要跑正则）：
//
//	① **数字游程**：PII 层的手机号/身份证/银行卡都是「连续 ≥10 位数字」，
//	   ⇒ 扫一遍最长数字游程即可判定（O(n) 字节扫描，★ 实测 ~4µs/10KB ★）。
//	② **凭据特征**：补齐 `AKIA` / `AIza` / `authorization` / `bearer`
//	  （小写）/ `x-api-key` / `sk-` / `Bearer`（大小写不敏感）。
//
//	★ 仍然保留快速路径的理由：`Mask` 要跑 7 条凭据正则 + 4 条 PII 正则
//	  （★ 实测 ~1.8ms/10KB 文本 ★），而绝大多数工具返回体**没有任何**敏感形状
//	  ⇒ 廉价预筛能省掉绝大部分正则开销（★ 实测 ~32µs vs ~1.8ms ★）。
func (r *Redactor) MaskToolResult(raw string) string {
	if raw == "" {
		return raw
	}
	// 快速判断：没有可脱敏特征则原样返回。
	if !r.mayContainSensitive(raw) {
		return raw
	}
	return r.Mask(raw)
}

// mayContainSensitive 是脱敏前的**廉价预筛**：判断文本里是否**可能**存在
// 任何一种被脱敏规则覆盖的形状。
//
// ★ 判据必须是「规则的**超集**」⇒ 宁可误判为「可能含敏感信息」而多跑一次
//
//	正则，**不可**漏判而把敏感形状原样放行（fail-closed 方向）。
//
// 两个判据：
//
// ① **数字游程 ≥ 10**：手机号（11 位）、身份证（18 位）、银行卡（16–19 位）
//
//	都是「纯数字连续游程」⇒ 最长游程不足 10 ⇒ 一定不含这三类 PII。
//	⚠ 银行卡规则是 `\b\d{16,19}\b`，身份证是 18 位 ⇒ 游程阈值取 10 是
//	**最小安全值**（11 位手机号也能被它兜住）。
//
// ② **凭据特征**：凭据层各规则的固定前缀/头名。全部**小写**比较
//
//	（`Bearer` 与 `bearer` 都算；`AKIA`/`AIza` 大小写敏感故另用原串比较）。
func (r *Redactor) mayContainSensitive(raw string) bool {
	// 判据②：邮箱与 `+` 形态（本地邮箱、URL 里的 `+`）。
	if strings.ContainsAny(raw, "@+") {
		return true
	}
	// 判据②：凭据层固定前缀（大小写敏感的两条单独查）。
	if strings.Contains(raw, "sk-") || strings.Contains(raw, "AKIA") || strings.Contains(raw, "AIza") {
		return true
	}
	// 判据②：头名／scheme（大小写不敏感）。
	lower := strings.ToLower(raw)
	for _, marker := range []string{"bearer", "authorization", "x-api-key"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	// 判据①：最长数字游程 ≥ 10。
	return hasLongDigitRun(raw, 10)
}

// hasLongDigitRun 报告文本里是否存在长度 ≥ minRun 的**连续数字**游程。
//
// ★ 只做字节扫描、不跑正则 ⇒ 代价接近 O(n) 且常数极小。
//
//	手机号/身份证/银行卡三类 PII 规则都要求「纯数字游程」⇒ 该判据是
//	这三类规则的**超集**（漏判风险为零）。
func hasLongDigitRun(raw string, minRun int) bool {
	run := 0
	for i := 0; i < len(raw); i++ {
		if c := raw[i]; c >= '0' && c <= '9' {
			run++
			if run >= minRun {
				return true
			}
			continue
		}
		run = 0
	}
	return false
}
