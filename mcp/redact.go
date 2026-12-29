package mcp

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	"github.com/kaixuan/llm-gateway-go/domains/secretmask"
)

// Redactor 负责出参脱敏（DLP）。
//
// 两层：
//  1. 凭据层：复用 domains/secretmask（OpenAI/Anthropic/Groq/DigitalOcean/
//     HuggingFace/Stripe/GitHub/Slack/GitLab/AWS/Google/Bearer/x-api-key）。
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
//	★ 仍然保留快速路径的理由：`Mask` 要跑 15 条凭据正则 + 4 条 PII 正则
//	  （★ 实测 ~1.8ms/10KB 文本 ★），而绝大多数工具返回体**没有任何**敏感形状
//	  ⇒ 廉价预筛能省掉绝大部分正则开销（★ 实测 ~32µs vs ~1.8ms ★）。
func (r *Redactor) MaskToolResult(raw string) string {
	if raw == "" {
		return raw
	}
	// 快速判断：没有可脱敏特征则原样返回。
	if !r.mayContainSensitiveEscaped(raw) {
		return raw
	}
	return r.Mask(raw)
}

// MaskJSONResult 对 **JSON 结构**做脱敏，且**逐字节保真**。
//
// ★ 2026-12-25（第二轮批判式审计轮 A-2）★：为什么需要结构化脱敏
//
//	`MaskToolResult` 是**文本级**脱敏：它把命中形状替换成占位符文本
//	（如 `[REDACTED_BANKCARD]`）。对**字符串**节点这是对的，但 JSON 里
//	还可能有**数字型**敏感值（`{"card":4111111111111111}`）：
//	数字被替换成**裸文本**后，JSON 立刻变成非法
//	（`{"card":[REDACTED_BANKCARD]}` ⇒ 解析失败）。
//
//	实测（PROBE-Q）：上游 `tools/call` 返回数字型卡号／手机号 ⇒
//	文本级脱敏后整个响应体**解析失败** ⇒ 网关写出 **HTTP 200 + 空 body**
//	（客户端拿不到任何结果，也拿不到任何错误）。
//
// ★ 2026-12-25（A-2b）★：**逐字节保真**的实现约束
//
//	初版用「`json.Unmarshal` 成 `any` ⇒ 递归脱敏 ⇒ `json.Marshal` 回写」
//	⇒ **改写了没被脱敏的数据**（实测 PROBE-R）：
//
//	· **精度丢失**：`12345678901234567890` ⇒ `12345678901234567000`
//	  （`float64` 装不下 64 位整数）⇒ 脱敏**改了业务数据**。
//	· **数字形态丢失**：`1.50` ⇒ `1.5`。
//	· **键序被重排**：Go 的 `json.Marshal` 对 map **按键排序**
//	  ⇒ 上游的字段顺序被改写。
//	· **脱敏计数虚高**：`masked != out` 因**重排**而成立
//	  ⇒ `redactionsTotal` 把「没脱敏」记成「脱敏了」。
//
//	★ 修法：**逐字面量重写**（不解析成 `any`）：
//	· 扫描原始字节，只把**字符串字面量**与**数字字面量**替换掉；
//	· 其余字节（结构、空白、键序、原始数字文本）**原样复制**；
//	· 数字字面量按**原始文本**判定与占位（不经过 `float64`）
//	  ⇒ 精度与形态都不丢。
//
//	★ 非 JSON 响应体（本地工具返回的纯文本）⇒ 回退文本级脱敏
//	  （既有行为不变）。
func (r *Redactor) MaskJSONResult(raw string) string {
	if raw == "" {
		return raw
	}
	// ★ 2026-12-26（第五轮批判式审计轮 R5-5）★：预筛必须**转义感知**。
	//
	//	预筛扫的是**原始字节**，规则跑在**解码后**的值上
	//	⇒ `\uXXXX` 转义把敏感特征藏起来 ⇒ 预筛漏判
	//	⇒ ⇒ 整条结构化脱敏被短路 ⇒ 明文原样到达调用方。
	if !r.mayContainSensitiveEscaped(raw) {
		return raw
	}
	if !json.Valid([]byte(raw)) {
		// 非 JSON（或 JSON 非法）⇒ 文本级脱敏（既有行为）。
		return r.Mask(raw)
	}
	masked, ok := r.maskJSONPreserving(raw)
	if !ok {
		return r.Mask(raw)
	}
	return masked
}

// maskJSONPreserving 逐字面量重写 JSON，只替换**敏感值**。
//
// ★ 返回 (结果, 是否成功)：
//
//	· 成功 ⇒ 结果是**合法 JSON**，且除被替换的字面量外**逐字节等同**输入。
//	· 失败 ⇒ 调用方回退到文本级脱敏。
func (r *Redactor) maskJSONPreserving(raw string) (string, bool) {
	var out strings.Builder
	out.Grow(len(raw))
	// ★ 2026-12-25（A-2c）★：**每个 JSON 对象**内的已发出键名集合
	//	⇒ 防止**键名碰撞**。
	//
	//	两个**不同**的原键名脱敏后可能变成**同一个**占位符
	//	（实测 PROBE-C4：`alice@example.com` 与 `bob@example.com`
	//	都脱成 `[REDACTED_EMAIL]`）⇒ 输出 JSON 出现**重复键**。
	//
	//	★ 重复键的后果：RFC 8259 只说键「SHOULD be unique」⇒ 客户端
	//	  按 map 解析时**后者覆盖前者** ⇒ **静默丢数据**（实测：2 个键
	//	  解析后只剩 1 个）。
	//
	//	修法：**同一对象内**键名唯一 ⇒ 撞名时追加 `#2`／`#3` 后缀
	//	（首次出现保持原样 ⇒ 既有契约「REDACTED_EMAIL」不变）。
	//
	//	★ 作用域必须是**每个对象**而不是全局：不同对象的同名键
	//	  （例如两个 `{"email": ...}`）是**合法**的 JSON，不该被改写。
	scopes := []map[string]bool{}
	for i := 0; i < len(raw); {
		c := raw[i]
		switch {
		case c == '"':
			// 字符串字面量（含**键名**）：整体替换为脱敏后的字面量。
			//
			// ★ 键名也过脱敏：文本级脱敏同样会改键名
			//   （`Mask` 作用于整段文本）⇒ 结构化路径若放过键名，
			//   反而比既有口径更弱 ⇒ 口径必须一致。
			//
			// ★ 但键名脱敏后**必须保证唯一**（见 `scopes`）。
			end, ok := scanJSONStringEnd(raw, i)
			if !ok {
				return "", false
			}
			literal := raw[i:end]
			var value string
			if err := json.Unmarshal([]byte(literal), &value); err != nil {
				return "", false
			}
			masked := r.MaskToolResult(value)
			// ★ 是否是**键名**：前一个非空白字节是 `{` 或 `,`，
			//	且后一个非空白字节是 `:`。
			isKey := isJSONKeyPosition(raw, i, end)
			if isKey && len(scopes) > 0 {
				masked = uniqueJSONKey(masked, scopes[len(scopes)-1])
			}
			if masked == value {
				// ★ 逐字节保真：未脱敏且键名未改 ⇒ 原样写出。
				out.WriteString(literal)
			} else {
				encoded, err := json.Marshal(masked)
				if err != nil {
					return "", false
				}
				out.Write(encoded)
			}
			i = end
		case c == '{':
			out.WriteByte(c)
			scopes = append(scopes, map[string]bool{})
			i++
		case c == '}':
			out.WriteByte(c)
			if len(scopes) > 0 {
				scopes = scopes[:len(scopes)-1]
			}
			i++
		case c == '-' || (c >= '0' && c <= '9'):
			// 数字字面量：按**原始文本**判定与占位（不经过 float64）
			// ⇒ 精度与形态都不丢。
			end := scanJSONNumberEnd(raw, i)
			if end == i {
				out.WriteByte(c)
				i++
				continue
			}
			literal := raw[i:end]
			if hit, placeholder := r.numericPIIForLiteral(literal); hit {
				encoded, err := json.Marshal(placeholder)
				if err != nil {
					return "", false
				}
				out.Write(encoded)
			} else {
				out.WriteString(literal)
			}
			i = end
		default:
			// 结构字符、空白、字面量外的任何字节 ⇒ 原样复制。
			out.WriteByte(c)
			i++
		}
	}
	return out.String(), true
}

// isJSONKeyPosition 判定 raw[start:end) 这个字符串字面量是不是**键名**。
//
// ★ 判据（MCP 上游返回的都是标准 JSON ⇒ 语法可靠）：
//
//	· **前**一个非空白字节必须是 `{`（对象首键）或 `,`（后续键）
//	  ⇒ 数组里的字符串**不是**键。
//	· **后**一个非空白字节必须是 `:`。
//
// 两个条件都满足才算键名。
func isJSONKeyPosition(raw string, start, end int) bool {
	// 前一个非空白字节。
	i := start - 1
	for i >= 0 && isJSONSpace(raw[i]) {
		i--
	}
	if i < 0 {
		return false
	}
	if raw[i] != '{' && raw[i] != ',' {
		return false
	}
	// 后一个非空白字节。
	j := end
	for j < len(raw) && isJSONSpace(raw[j]) {
		j++
	}
	if j >= len(raw) {
		return false
	}
	return raw[j] == ':'
}

// isJSONSpace 判定字节是否是 JSON 空白字符。
func isJSONSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r'
}

// uniqueJSONKey 保证键名在**同一个 JSON 对象内**唯一。
//
// ★ 2026-12-25（A-2c）★：不同原键名脱敏后可能撞成同一个占位符
//
//	（实测 PROBE-C4）⇒ 输出 JSON 出现重复键 ⇒ 客户端按 map 解析时
//	**后者覆盖前者** ⇒ 静默丢数据。
//
//	修法：撞名时追加 `#2`／`#3` 后缀（首次出现保持原样）。
func uniqueJSONKey(key string, used map[string]bool) string {
	if !used[key] {
		used[key] = true
		return key
	}
	for n := 2; ; n++ {
		candidate := key + "#" + strconv.Itoa(n)
		if !used[candidate] {
			used[candidate] = true
			return candidate
		}
	}
}

// numericPIIForLiteral 判定一个 JSON 数字字面量是否命中 PII 数字规则。
//
// ★ 返回 (是否命中, 占位符)。
//
// ★ 2026-12-30（第二十一轮批判式审计轮 R21-2）★：**非整数字面量也要判定**。
//
//	根因：此处曾以 `isJSONIntegerLiteral` 直接放行带小数点／指数的字面量，
//	  注释假定「三条数字类 PII 规则都是整数形状 ⇒ 带小数点的字面量不可能
//	  命中」⇒ ⇒ 该前提**不成立**：`\b\d{16,19}\b` 与手机号规则的 `\b`
//	  把 `.` 视为边界 ⇒ ⇒ `13800138000.0` / `4111111111111111.0`
//	  （Python/pandas 等把数字 JSON 化成浮点的常见形态）的**整数部分**
//	  仍然命中规则。
//	实测 PROBE-R21-N：`{"phone":13800138000.0}` ⇒ 原样回出（明文）。
//	修法：去掉整数限定，所有 JSON 数字字面量一律走同一规则判定；未命中的
//	  小数仍逐字节保真（`1.50` 不改写），20 位大整数仍不命中（规则只覆盖
//	  16–19 位，既有契约不变）。
//
// ★ 用 `Mask` 对「哨兵前缀 + 原始字面量」做一次判定（规则表是唯一事实源）
//
//	⇒ 规则表新增形状时这里自动跟随，不会与规则表漂移。
//	哨兵前缀 `num:` 不含 `@`／凭据特征 ⇒ 不会引入凭据层误命中。
func (r *Redactor) numericPIIForLiteral(literal string) (bool, string) {
	if !r.maskPII {
		return false, ""
	}
	if literal == "" {
		return false, ""
	}
	masked := r.Mask("num:" + literal)
	idx := strings.Index(masked, "[REDACTED_")
	if idx < 0 {
		return false, ""
	}
	end := strings.Index(masked[idx:], "]")
	if end < 0 {
		return true, "[REDACTED]"
	}
	return true, masked[idx : idx+end+1]
}

// scanJSONStringEnd 返回该字符串字面量的**结束下标**（含收尾引号）。
//
// ★ 处理转义：`\"` 不会提前结束字面量。
func scanJSONStringEnd(raw string, start int) (int, bool) {
	if start >= len(raw) || raw[start] != '"' {
		return 0, false
	}
	for i := start + 1; i < len(raw); i++ {
		switch raw[i] {
		case '\\':
			i++
			continue
		case '"':
			return i + 1, true
		}
	}
	return 0, false
}

// scanJSONNumberEnd 返回该数字字面量的**结束下标**（不含）。
//
// ★ 按 JSON 数字文法扫描：`-? int frac? exp?`。
func scanJSONNumberEnd(raw string, start int) int {
	i := start
	if i < len(raw) && raw[i] == '-' {
		i++
	}
	digits := 0
	for i < len(raw) && raw[i] >= '0' && raw[i] <= '9' {
		i++
		digits++
	}
	if digits == 0 {
		return start
	}
	if i < len(raw) && raw[i] == '.' {
		j := i + 1
		frac := 0
		for j < len(raw) && raw[j] >= '0' && raw[j] <= '9' {
			j++
			frac++
		}
		if frac == 0 {
			return start
		}
		i = j
	}
	if i < len(raw) && (raw[i] == 'e' || raw[i] == 'E') {
		j := i + 1
		if j < len(raw) && (raw[j] == '+' || raw[j] == '-') {
			j++
		}
		exp := 0
		for j < len(raw) && raw[j] >= '0' && raw[j] <= '9' {
			j++
			exp++
		}
		if exp == 0 {
			return start
		}
		i = j
	}
	return i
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
//
// ★ 2026-12-27（12 小时内修订审计 §7-2／L507 轮）★：**预筛必须随规则表扩**。
//
//	secretmask 新增下划线族／厂商前缀后，若本预筛不补前缀，`gsk_…` 这类
//	**不含**旧特征（无 `@`/`+`/`sk-`/10 位数字游程）的凭据会被预筛短路 ⇒
//	`MaskToolResult` / `MaskJSONResult` **原样放给调用方**。
//	⇒ 下面两个表与 `secretmask` 规则表一一对应，新增形状必须同步
//	（`TestMaskToolResultFastPathIsRuleSuperset` 兜底）。
var credentialMarkers = []string{
	"sk-", "sk_", "gsk_", "rk_live_", "rk_test_",
	"dop_v1_", "hf_", "ghp_", "gho_", "ghu_", "ghs_", "ghr_",
	"github_pat_", "xoxa-", "xoxb-", "xoxp-", "xoxr-", "xoxs-", "glpat-",
	// ★ 2026-12-29（供应商凭据统一测试验收缺口轮）★：**catalog 供应商前缀**。
	//
	//	与 `domains/secretmask` 同批新增的 5 条厂商规则一一对应
	//	（cohere `co-`／perplexity `pplx-`／xai `xai-`／
	//	 nvidia `nvapi-`／fireworks `fw_`）。
	//
	//	★ 为什么必须同步 ★：本表是**预筛**——若不命中，`MaskToolResult` /
	//	`MaskJSONResult` 会**短路**，压根不跑 secretmask 规则
	//	⇒ ⇒ 规则加了也等于没加（审计 §4.2「MCP 预筛短路」风险项）。
	//
	//	`fw_` 必须与 `gsk_`/`sk_` 同批比对 ⇒ 注意 `sk-`/`sk_` 是
	//	**子串**，`fw_` 不是 ⇒ 无前缀互吃问题。
	"co-", "pplx-", "xai-", "nvapi-", "fw_",
	"bearer", "authorization", "x-api-key",
}

// credentialMarkersCaseSensitive 是大写敏感的两条（AWS / Google 前缀）。
var credentialMarkersCaseSensitive = []string{"AKIA", "AIza"}

func (r *Redactor) mayContainSensitive(raw string) bool {
	// 判据②：邮箱与 `+` 形态（本地邮箱、URL 里的 `+`）。
	if strings.ContainsAny(raw, "@+") {
		return true
	}
	// 判据②：凭据层固定前缀（大小写敏感的两条单独查）。
	for _, marker := range credentialMarkersCaseSensitive {
		if strings.Contains(raw, marker) {
			return true
		}
	}
	// 判据②：头名／scheme／下划线族厂商前缀（大小写不敏感）。
	lower := strings.ToLower(raw)
	for _, marker := range credentialMarkers {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	// 判据①：最长数字游程 ≥ 10。
	return hasLongDigitRun(raw, 10)
}

// mayContainSensitiveEscaped 是 `mayContainSensitive` 的**转义感知**版本。
//
// ★ 2026-12-26（第五轮批判式审计轮 R5-5）★：**JSON 转义绕过预筛**。
//
//	根因：`mayContainSensitive` 扫的是**原始字节** ⇒ JSON 字符串字面量里的
//	`\uXXXX` 转义序列把敏感特征**藏起来**了
//	⇒ 而规则跑在**解码后**的值上（`maskJSONPreserving` 先
//	  `json.Unmarshal` 出 `value` 再 `MaskToolResult(value)`）
//	⇒ ⇒ **预筛漏判 ⇒ 整条结构化脱敏被短路** ⇒ 明文原样到达调用方。
//
//	实测（PROBE-R5-W）：`{"contact":"user\u0040example.com"}`
//	  ⇒ 预筛 `false`（`@` 被转义成 `\u0040`）
//	  ⇒ 输出原样保留 `user\u0040example.com`
//	  ⇒ 客户端解码后就是 `user@example.com` ⇒ **邮箱泄漏**。
//
//	实测（PROBE-R5-X）：`{"tok":"\u0073\u006b-aaaa…"}`
//	  ⇒ `sk-` 前缀被拆成两个转义 ⇒ 预筛 `false` ⇒ **凭据泄漏**。
//
//	★ 修法：预筛在扫描前先把 **`\uXXXX` 转义序列还原成它代表的字符**
//	  ⇒ 预筛看到的形状与规则跑的值**一致**
//	  ⇒ ⇒ 预筛重新成为「规则的超集」（它自己的注释承诺的性质）。
//
//	★ 口径：只还原 **`\uXXXX`**（JSON 的唯一字符转义形式）
//	  ⇒ 不做通用 JSON 解码（那会把 `\/`／`\\` 等也改写，代价与风险都不小）
//	  ⇒ 还原后的副本只用于**判定**，**不参与输出**（输出的逐字节保真不受影响）。
func (r *Redactor) mayContainSensitiveEscaped(raw string) bool {
	if r.mayContainSensitive(raw) {
		return true
	}
	// 没有 `\u` ⇒ 不可能有字符转义 ⇒ 判据已在原始字节上跑过 ⇒ 无需再判。
	if !strings.Contains(raw, `\u`) {
		return false
	}
	return r.mayContainSensitive(unescapeJSONUnicode(raw))
}

// unescapeJSONUnicode 把文本里的 `\uXXXX` 转义序列**还原**成它代表的字符。
//
// ★ 只还原**四进制**形式（`\uXXXX`）；`\u{...}`（JSON 扩展）与
//
//	非十六进制字符一律**原样保留** ⇒ 不改变输入的长度语义之外的东西。
//
// ★ 用于**判定**（预筛），不用于输出 ⇒ 逐字节保真不受影响。
func unescapeJSONUnicode(s string) string {
	if !strings.Contains(s, `\u`) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		// 需要 6 字节： `\u` + 4 位十六进制。
		if i+6 <= len(s) && s[i] == '\\' && s[i+1] == 'u' {
			if v, ok := parseHex4(s[i+2 : i+6]); ok {
				// 代理对：高位后面必须跟 `\uXXXX` 低位 ⇒ 合成一个码点。
				if v >= 0xD800 && v <= 0xDBFF && i+12 <= len(s) &&
					s[i+6] == '\\' && s[i+7] == 'u' {
					if lo, ok2 := parseHex4(s[i+8 : i+12]); ok2 && lo >= 0xDC00 && lo <= 0xDFFF {
						b.WriteRune(rune(0x10000 + (v-0xD800)*0x400 + (lo - 0xDC00)))
						i += 12
						continue
					}
				}
				b.WriteRune(rune(v))
				i += 6
				continue
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

// parseHex4 解析 4 位十六进制数字（大小写皆可）。
func parseHex4(s string) (int, bool) {
	if len(s) != 4 {
		return 0, false
	}
	v := 0
	for i := 0; i < 4; i++ {
		c := s[i]
		switch {
		case c >= '0' && c <= '9':
			v = v*16 + int(c-'0')
		case c >= 'a' && c <= 'f':
			v = v*16 + int(c-'a') + 10
		case c >= 'A' && c <= 'F':
			v = v*16 + int(c-'A') + 10
		default:
			return 0, false
		}
	}
	return v, true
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
