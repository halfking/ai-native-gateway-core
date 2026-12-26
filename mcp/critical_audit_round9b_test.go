package mcp

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// ★ 2026-12-26（第九轮批判式审计轮 R9-5）★：**复审 R9-3 的修法本身**。
//
// ★ 起点 ★＝第九轮 R9-3 给控制面发现面的**输入 schema** 加了脱敏，
//	  方向是对的（schema 里确实有自由文本）
//	  ⇒ 但它**直接调了** `Redactor.MaskJSONResult`
//	  ⇒ 而 `MaskJSONResult` 是给**数据载荷**用的**值级**脱敏器
//	  ⇒ ⇒ 对 schema 这个**结构文档**做**值级**处理
//	  ⇒ ⇒ 实测**四条**契约破坏（★ 每条都有 PROBE 证据 ★）。
//
// ★ 本轮用例逐条钉死「**契约必须逐字节保真**」：

// ── R9-5a：schema 的**键名**不得被改写（★ 最严重 ★） ──
//
//	根因：`MaskJSONResult` 明确「键名也过脱敏」⇒ 对**数据载荷**是对的
//	  （载荷里键名带邮箱 ⇒ 那**就是**一条邮箱）
//	  ⇒ 但对 **schema** 完全相反 —— **属性名是契约**，不是数据。
//
//	实测 PROBE-R9-J：`properties` 的属性名带邮箱形状
//	  ⇒ 旧修法把它改成 `[REDACTED_EMAIL]`
//	  ⇒ ⇒ 客户端按 schema 生成的入参键名对不上 ⇒ **调不通**。
func TestRound9SchemaPropertyNamesAreNotRewritten(t *testing.T) {
	r := NewRedactor(true)
	raw := `{"type":"object","properties":{"user@example.com":{"type":"string"}}}`
	out := maskSchemaFreeText(r, raw)

	var schema map[string]any
	if err := json.Unmarshal([]byte(out), &schema); err != nil {
		t.Fatalf("masked schema is not valid JSON: %v (%s)", err, out)
	}
	props, ok := schema["properties"].(map[string]any)
	if !ok {
		t.Fatalf("properties missing: %s", out)
	}
	// ★ 原始属性名必须**原样**存在（键名是契约）。
	if _, ok := props["user@example.com"]; !ok {
		t.Errorf("R9-5a FAIL: property name was rewritten by masking: %s", out)
	}
	// ★ 反向对照：占位符**不得**出现在属性名位置上。
	if _, ok := props["[REDACTED_EMAIL]"]; ok {
		t.Errorf("R9-5a FAIL: property name was replaced by a placeholder: %s", out)
	}
}

// ── R9-5b：schema 的**数字字面量**不得被改成字符串（类型契约） ──
//
//	根因：`MaskJSONResult` 会把命中的数字字面量占位成**字符串**
//	  ⇒ `"minimum":9999999999999999` ⇒ `"minimum":"[REDACTED_BANKCARD]"`
//	  ⇒ ⇒ **类型**从 number 变成 string ⇒ 客户端校验器会拒。
//
//	实测 PROBE-R9-K：`minimum` / `maximum` 同时被改成字符串。
func TestRound9SchemaNumericLiteralsKeepTheirType(t *testing.T) {
	r := NewRedactor(true)
	raw := `{"type":"integer","minimum":9999999999999999,"maximum":99999999999999999}`
	out := maskSchemaFreeText(r, raw)

	var schema map[string]any
	if err := json.Unmarshal([]byte(out), &schema); err != nil {
		t.Fatalf("masked schema is not valid JSON: %v (%s)", err, out)
	}
	for _, key := range []string{"minimum", "maximum"} {
		v, ok := schema[key]
		if !ok {
			t.Errorf("R9-5b FAIL: %s dropped: %s", key, out)
			continue
		}
		if _, isNum := v.(float64); !isNum {
			t.Errorf("R9-5b FAIL: %s changed type to %T (want number): %s", key, v, out)
		}
	}
}

// ── R9-5c：`required` 里的标识符不得被改写（与 properties 键名对得上） ──
//
//	实测 PROBE-R9-L：`required:["someone@example.com"]` 被改成
//	  `required:["[REDACTED_EMAIL]"]` ⇒ 与 `properties` 的键名对不上
//	  ⇒ 校验器报「required 指向不存在的属性」。
func TestRound9SchemaRequiredIdentifiersAreNotRewritten(t *testing.T) {
	r := NewRedactor(true)
	raw := `{"type":"object","properties":{"someone@example.com":{"type":"string"}},"required":["someone@example.com"]}`
	out := maskSchemaFreeText(r, raw)

	var schema map[string]any
	if err := json.Unmarshal([]byte(out), &schema); err != nil {
		t.Fatalf("masked schema is not valid JSON: %v (%s)", err, out)
	}
	req, ok := schema["required"].([]any)
	if !ok || len(req) != 1 {
		t.Fatalf("required missing/reshaped: %s", out)
	}
	if req[0] != "someone@example.com" {
		t.Errorf("R9-5c FAIL: required identifier was rewritten: %v (%s)", req[0], out)
	}
	// ★ 契约自洽：required 的每一项都必须在 properties 里存在。
	props, _ := schema["properties"].(map[string]any)
	for _, item := range req {
		name, _ := item.(string)
		if _, ok := props[name]; !ok {
			t.Errorf("R9-5c FAIL: required[%q] does not exist in properties: %s", name, out)
		}
	}
}

// ── R9-5d：`enum` 的取值不得被改写（客户端按 enum 选值） ──
//
//	实测 PROBE-R9-M：`enum:["alice@example.com","b"]` 的首项被占位
//	  ⇒ 客户端按 enum 选值 ⇒ 选到**不存在的值**。
func TestRound9SchemaEnumValuesAreNotRewritten(t *testing.T) {
	r := NewRedactor(true)
	raw := `{"type":"object","properties":{"kind":{"type":"string","enum":["alice@example.com","b"]}}}`
	out := maskSchemaFreeText(r, raw)

	var schema map[string]any
	if err := json.Unmarshal([]byte(out), &schema); err != nil {
		t.Fatalf("masked schema is not valid JSON: %v (%s)", err, out)
	}
	props, _ := schema["properties"].(map[string]any)
	kind, _ := props["kind"].(map[string]any)
	enum, ok := kind["enum"].([]any)
	if !ok || len(enum) != 2 {
		t.Fatalf("enum missing/reshaped: %s", out)
	}
	if enum[0] != "alice@example.com" || enum[1] != "b" {
		t.Errorf("R9-5d FAIL: enum values were rewritten: %v (%s)", enum, out)
	}
}

// ── R9-5e：**自由文本取值位**仍然必须被脱敏（★ 防止「修过头」★） ──
//
//	★ 口径 ★：本轮修的是「**改写契约**」⇒ 但**不能**退化成
//	  「schema 完全不过脱敏器」⇒ ⇒ 自由文本位**仍须**遮。
//
//	★ 负控（NC-R9-E）★：把 `schemaValueIsFreeText` 恒返回 false
//	  ⇒ 本用例**变红** ⇒ 还原后逐字节一致。
func TestRound9SchemaFreeTextIsStillMasked(t *testing.T) {
	r := NewRedactor(true)
	raw := `{"type":"object","properties":{"contact":{"type":"string","description":"reach 56551681@qq.com now"}}}`
	out := maskSchemaFreeText(r, raw)

	if strings.Contains(out, "56551681@qq.com") {
		t.Errorf("R9-5e FAIL: the description free text was NOT masked: %s", out)
	}
	if !strings.Contains(out, "[REDACTED_EMAIL]") {
		t.Errorf("R9-5e FAIL: expected the redaction placeholder: %s", out)
	}
}

// ── R9-5f：`default` / `example` 是自由文本位 ⇒ 也要遮 ──
//
//	★ 口径 ★：`default` / `example` 装的是**样例值**
//	  ⇒ 上游在这里写邮箱 ⇒ 同样直达调用方 ⇒ 该遮。
func TestRound9SchemaDefaultAndExampleAreMasked(t *testing.T) {
	r := NewRedactor(true)
	raw := `{"type":"object","properties":{"contact":{"type":"string","default":"kimmy.huang@gmail.com","example":"bob@x.com"}}}`
	out := maskSchemaFreeText(r, raw)

	if strings.Contains(out, "kimmy.huang@gmail.com") || strings.Contains(out, "bob@x.com") {
		t.Errorf("R9-5f FAIL: default/example were not masked: %s", out)
	}
}

// ── R9-5g：无敏感形状的 schema 必须**逐字节不变** ──
//
//	★ 口径 ★：结构感知脱敏**不得**改写任何结构
//	  ⇒ ⇒ 干净的 schema **一个字节都不动**（含空白与键序）。
func TestRound9CleanSchemaIsByteIdentical(t *testing.T) {
	r := NewRedactor(true)
	raw := "{\n  \"type\": \"object\",\n  \"properties\": {\n    \"contact\": {\"type\": \"string\"}\n  },\n  \"required\": [\"contact\"]\n}"
	out := maskSchemaFreeText(r, raw)
	if out != raw {
		t.Errorf("R9-5g FAIL: a clean schema was rewritten:\n got: %s\nwant: %s", out, raw)
	}
}

// ── R9-6：IPv6 形态的直接对端必须能被可信代理网段采信 ──
//
//	根因：`splitHostPort` 原本用 `strings.LastIndex(addr, ":")`
//	  ⇒ IPv6 的 `[::1]:8080` 被切出 host=`[::1]`（**带方括号**）
//	  ⇒ ⇒ `net.ParseIP("[::1]")` 恒 nil ⇒ `trustedProxyPeer` 恒 false
//	  ⇒ ⇒ **IPv6 对端永远不被采信** ⇒ 即使配了 `::1/128` 也不行。
//
//	★ 负控（NC-R9-F）★：把 `splitHostPort` 退回 `LastIndex` 版本
//	  ⇒ 本用例**变红** ⇒ 还原后逐字节一致。
func TestRound9IPv6PeerIsTrustedWhenConfigured(t *testing.T) {
	t.Setenv(EnvTrustedProxyCIDRs, "::1/128")
	r9ResetTrustedProxyCache()

	req, _ := http.NewRequest(http.MethodGet, "http://x/mcp", nil)
	req.RemoteAddr = "[::1]:8080"
	req.Header.Set("X-Forwarded-For", "2001:db8::5")
	got := ClientIP(req)
	if got != "2001:db8::5" {
		t.Errorf("R9-6 FAIL: IPv6 peer in a trusted CIDR was not believed: got %q (want the XFF hop)", got)
	}

	// ★ 反向对照：IPv6 对端**不在**可信网段 ⇒ 不信 XFF ⇒ 回落直接对端。
	t.Setenv(EnvTrustedProxyCIDRs, "10.0.0.0/8")
	r9ResetTrustedProxyCache()
	req2, _ := http.NewRequest(http.MethodGet, "http://x/mcp", nil)
	req2.RemoteAddr = "[::1]:8080"
	req2.Header.Set("X-Forwarded-For", "2001:db8::5")
	if got := ClientIP(req2); got != "::1" {
		t.Errorf("R9-6 FAIL: untrusted IPv6 peer must fall back to RemoteAddr: got %q", got)
	}
}
