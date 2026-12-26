package mcp

import (
	"encoding/json"
	"strings"
)

// ★ 2026-12-26（第九轮批判式审计轮 R9-5）★：**结构感知的 schema 脱敏**。
//
// ★ 本文件存在的理由（★ 一句话 ★）：
//
//	**JSON Schema 是「契约」，不是「内容」**
//	  ⇒ 对它做**值级**脱敏（`Redactor.MaskJSONResult`）⇒ **改写契约**
//	  ⇒ ⇒ 必须换成**只脱敏自由文本取值位**的**结构感知**脱敏。
//
// ★ 为什么「值级脱敏」对 schema 是错的（★ 四条实测 PROBE 证据 ★）：
//
//	① **键名被改写**（★ 最严重 ★）：`properties` 的属性名若带邮箱形状
//	  ⇒ `{"user@example.com": {...}}` ⇒ 属性名被改成 `[REDACTED_EMAIL]`
//	  ⇒ ⇒ **客户端按 schema 生成的入参键名对不上**
//	  ⇒ ⇒ 这不是脱敏，这是**改写契约**。
//	  （★ `MaskJSONResult` 明确「键名也过脱敏」⇒ 对**数据载荷**是对的
//	    —— 载荷里键名带邮箱说明那**就是**一条邮箱 ⇒ 但对 **schema**
//	    完全相反 —— 属性名是**契约** ★。）
//
//	② **数字字面量被改成字符串**：`{"type":"integer","minimum":9999999999999999}`
//	  ⇒ `"minimum":"[REDACTED_BANKCARD]"` ⇒ **类型**从 number 变成 string
//	  ⇒ ⇒ JSON Schema 的**类型契约**破了（客户端的校验器会拒）。
//
//	③ **`required` 数组里的标识符被改写**：`required:["contact"]` 里的
//	  `"contact"` 若命中形状 ⇒ 被占位符替换 ⇒ 与 `properties` 的键名
//	  **对不上** ⇒ 校验器报「required 指向不存在的属性」。
//
//	④ **`enum` 的取值被改写**：`enum:["alice@example.com","b"]`
//	  ⇒ 合法取值被换成占位符 ⇒ 客户端按 enum 选值 ⇒ 选到**不存在的值**。
//
// ★ 本文件的口径：**只脱敏自由文本取值位**。
//
//	· **脱敏**（值位）：`description` / `title` / `$comment` / `deprecated`
//	  / `default` / `example` 的**字符串值**；`examples` 数组的**元素**
//	  ⇒ 这些是**给人看的说明文字**或**样例值** ⇒ 上游在这里写邮箱 ⇒ 该遮。
//	· **不脱敏**（结构位）：
//	  · 所有**键名**（`properties` 的属性名、`$defs` 的名字…）
//	  · `required` / `type` / `pattern` / `format` / `const` 里的标识符
//	  · `enum` 数组里的**取值**
//	  · **一切数字字面量**
//	  ⇒ ⇒ 契约逐字节保真。
//
// ★ 已知取舍（★ 诚实登记 ★）：`default` / `example` 被脱敏后
//   **仍是字符串** ⇒ JSON **类型**不变
//   ⇒ 但若该字段同时被 `pattern` 约束 ⇒ 占位符可能**不再匹配**该 pattern
//   ⇒ ⇒ 这是「**不泄漏 PII**」与「**约束完全保真**」之间的取舍
//   ⇒ ⇒ 选前者（脱敏）⇒ 因为 `pattern` 约束失配只影响**默认值提示**，
//   而不泄漏则会让**上游自述的 PII 直达调用方**。

// schemaFreeTextValueKeys 是「自由文本**取值**位」的归属键名集合。
//
// ★ 只包含「这个字段装的是**给人看的说明**或**样例值**」的键
//
//	⇒ 它们的**值**可以安全脱敏（脱敏后语义仍是说明文字 / 样例）
//	⇒ 而**不**包含 `pattern` / `format` / `const` / `enum` / `required`
//	⇒ ⇒ 那几个装的是**契约标识符**，脱敏会改契约。
var schemaFreeTextValueKeys = map[string]bool{
	"description": true,
	"title":       true,
	"$comment":    true,
	"deprecated":  true,
	"default":     true,
	"example":     true,
}

// schemaFreeTextArrayKeys 是「自由文本**数组**位」的归属键名集合。
//
// ★ `examples` 的元素是**样例值** ⇒ 该遮。
// ★ 而 `enum` / `const` 的元素是**契约标识符** ⇒ **不遮**（★ 关键 ★）。
var schemaFreeTextArrayKeys = map[string]bool{
	"examples": true,
}

// maskSchemaFreeText 对 **JSON Schema 文档**做**结构感知**的脱敏。
//
// ★ 与 `Redactor.MaskJSONResult` 的**根本区别**（★ 本轮 R9-5 的核心 ★）：
//
//	`MaskJSONResult` 是**值级**脱敏器（给**数据载荷**用）
//	  ⇒ 键名也过脱敏、数字字面量也可能被占位
//
//	**schema 是契约**：属性名、`required` / `enum` / `const` 里的标识符、
//	以及 `minimum` / `maximum` 这类数值**都是契约的一部分**
//	  ⇒ 一旦被改写 ⇒ 客户端的 schema 校验器与入参构造**全部对不上**
//	  ⇒ ⇒ 对 schema 而言，「值级脱敏」是**错的工具**。
func maskSchemaFreeText(r *Redactor, raw string) string {
	if r == nil || raw == "" {
		return raw
	}
	// ★ 预筛：schema 里没有敏感形状 ⇒ 原样返回（**不改一个字节**）。
	if !r.mayContainSensitiveEscaped(raw) {
		return raw
	}
	if !json.Valid([]byte(raw)) {
		// 非 JSON（上游写了 YAML 形态的 schema）⇒ 文本级脱敏
		//（与 `MaskJSONResult` 的既有回落一致）⇒ 随后由调用方判非法 ⇒ 清空。
		return r.Mask(raw)
	}
	masked, ok := maskSchemaPreserving(r, raw)
	if !ok {
		return r.Mask(raw)
	}
	return masked
}

// schemaFrame 是一个「容器」帧（对象或数组）的解析状态。
type schemaFrame struct {
	// isObject 区分对象帧与数组帧（★ 数组没有归属键 ★）。
	isObject bool
	// pendingKey 是「本帧下一个值位」的归属键名（★ 空 ⇒ 当前不是值位 ★）。
	pendingKey string
	// hasPending 区分「pendingKey 为空」与「归属键名**确实**是空串」。
	hasPending bool
	// elemFreeText 标记「本数组帧的元素**是不是**自由文本」。
	elemFreeText bool
	// inFreeText 标记「本容器**整体**处在自由文本取值位之内」
	//（例如 default / example 的值是对象或数组，或 examples 的元素是容器）。
	// ★ 第十轮审计 ★：容器内部的**字符串值**同样是样例值 ⇒ 该遮；
	//   容器内部的**键名**仍原样保留。
	inFreeText bool
}

// maskSchemaPreserving 逐字面量重写 JSON Schema，只替换**自由文本取值位**。
//
// ★ 实现：**一次前向扫描**（★ 不是「回头找归属键」★）
//
//	★ 为什么必须前向扫描 ★：归属键名要靠**上下文栈**才能确定
//	  ⇒ 「这个字面量属于哪个键」是**解析状态**问题，不是**局部**问题
//	  ⇒ 任何「从当前位置往回找 `:` 再往回找键名」的写法
//	    ⇒ 在**嵌套**结构里都会取到**错误的键**
//	    ⇒ （★ 本轮实测踩过：`description` 的值被归属成 `":"` ★）。
//
// ★ 返回 (结果, 是否成功)：
//
//	· 成功 ⇒ 结果是**合法 JSON**，且除被替换的说明文字外**逐字节等同**输入。
//	· 失败 ⇒ 调用方回退到文本级脱敏。
func maskSchemaPreserving(r *Redactor, raw string) (string, bool) {
	var out strings.Builder
	out.Grow(len(raw))
	frames := make([]schemaFrame, 0, 8)

	// top 返回栈顶帧（栈空 ⇒ 返回一个零值帧 ⇒ 视作「无归属键」）。
	top := func() schemaFrame {
		if len(frames) == 0 {
			return schemaFrame{}
		}
		return frames[len(frames)-1]
	}
	// popFrame 弹栈并清掉父帧的归属键（★ 子容器整体就是父帧的那个值 ★）。
	popFrame := func() {
		if len(frames) == 0 {
			return
		}
		frames = frames[:len(frames)-1]
		if len(frames) > 0 {
			frames[len(frames)-1].hasPending = false
		}
	}

	for i := 0; i < len(raw); {
		c := raw[i]
		switch {
		case c == '{' || c == '[':
			// ★ 推入子容器帧：数组帧的「元素是否自由文本」
			//   由**父帧的归属键**决定（`examples` ⇒ 是；`enum` / `const` ⇒ 否）。
			frame := schemaFrame{isObject: c == '{'}
			parent := top()
			// ★ 第十轮审计 ★：父容器本身在自由文本位之内，或父对象的归属键
			//   是自由文本取值位（default / example …）⇒ 子容器整体也在自由文本位之内。
			frame.inFreeText = parent.inFreeText ||
				(!parent.isObject && parent.elemFreeText) ||
				(parent.isObject && parent.hasPending && schemaFreeTextValueKeys[parent.pendingKey])
			if !frame.isObject {
				frame.elemFreeText = frame.inFreeText ||
					(parent.hasPending && schemaFreeTextArrayKeys[parent.pendingKey])
			}
			frames = append(frames, frame)
			out.WriteByte(c)
			i++

		case c == '}' || c == ']':
			popFrame()
			out.WriteByte(c)
			i++

		case c == '"':
			end, ok := scanJSONStringEnd(raw, i)
			if !ok {
				return "", false
			}
			literal := raw[i:end]
			var value string
			if err := json.Unmarshal([]byte(literal), &value); err != nil {
				return "", false
			}
			cur := top()
			// ★ ① 判定这是**键名**还是**值**。
			//   键名 ⇒ 对象帧 ＋ 还没有待归属的值 ＋ 下一个非空白字节是 `:`
			isKey := false
			if cur.isObject && !cur.hasPending {
				j := end
				for j < len(raw) && isJSONSpace(raw[j]) {
					j++
				}
				isKey = j < len(raw) && raw[j] == ':'
			}
			if isKey {
				// ★ 键名是**契约** ⇒ **原样保留**（★ 属性名不改写 ★）。
				frames[len(frames)-1].pendingKey = value
				frames[len(frames)-1].hasPending = true
				out.WriteString(literal)
				i = end
				continue
			}
			// ★ ② 这是**值位** ⇒ 只在「归属键是自由文本」时脱敏。
			masked := value
			switch {
			case cur.inFreeText:
				masked = r.MaskToolResult(value)
			case cur.isObject && cur.hasPending && schemaFreeTextValueKeys[cur.pendingKey]:
				masked = r.MaskToolResult(value)
			case !cur.isObject && cur.elemFreeText:
				masked = r.MaskToolResult(value)
			}
			if cur.isObject {
				frames[len(frames)-1].hasPending = false
			}
			if masked == value {
				out.WriteString(literal)
			} else {
				encoded, err := json.Marshal(masked)
				if err != nil {
					return "", false
				}
				out.Write(encoded)
			}
			i = end

		case c == '-' || (c >= '0' && c <= '9'):
			// ★ **数字字面量一律原样**（★ 契约位 ★）
			//   ⇒ `minimum` / `maximum` / `multipleOf` 的**类型**不被改写
			//   ⇒ ⇒ JSON Schema 的**数值类型契约**保真。
			end := scanJSONNumberEnd(raw, i)
			if end == i {
				out.WriteByte(c)
				i++
				continue
			}
			out.WriteString(raw[i:end])
			cur := top()
			if cur.isObject {
				frames[len(frames)-1].hasPending = false
			}
			i = end

		case c == 't' || c == 'f' || c == 'n':
			// ★ `true` / `false` / `null` 字面量 ⇒ 也是值位 ⇒ 清掉归属键。
			literal, end, ok := scanJSONLiteralEnd(raw, i)
			if !ok {
				return "", false
			}
			out.WriteString(raw[i:end])
			cur := top()
			if cur.isObject {
				frames[len(frames)-1].hasPending = false
			}
			i = end
			_ = literal

		default:
			// 结构字符、空白、字面量外的任何字节 ⇒ 原样复制。
			out.WriteByte(c)
			i++
		}
	}
	return out.String(), true
}

// scanJSONLiteralEnd 扫描 `true` / `false` / `null` 字面量，返回**结束下标**（不含）。
func scanJSONLiteralEnd(raw string, start int) (string, int, bool) {
	for _, lit := range []string{"true", "false", "null"} {
		if strings.HasPrefix(raw[start:], lit) {
			return lit, start + len(lit), true
		}
	}
	return "", 0, false
}
