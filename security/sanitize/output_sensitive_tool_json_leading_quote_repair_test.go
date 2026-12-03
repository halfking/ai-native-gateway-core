package sanitize

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"strings"
	"testing"

	compliancehook "github.com/kaixuan/llm-gateway-go/domains/hooks/outputcompliance"
)

// 2026-12-03 211 生产事件（request a9e462c0… / PI 分析 queue #220，apiclaude.cc
// glm-5.3-flash，rv-2089 同族）：上游 GLM 工具格式转 OpenAI JSON 时把**首键名的
// 开引号**吞掉 ⇒ 参数以 `command":"…` 开头（应为 `{"command":"…`）⇒ json.Valid
// fail-closed ⇒ builtin.guard.tool_json_invalid 拦截整条流。
//
// ★ 与 2026-11-15 方案 B 的既有两臂（GLM 原生标记 / 补尾）的边界 ★：
//   - 旧臂 B 只会「补尾」（引号/}/]），本例坏在**开头**且括号引号计数完全
//     平衡 ⇒ 旧臂判「无可识别格式」返回 false ⇒ 拦截。
//   - 新臂 C：文本以「合法键名形 + `":"`」开头、且括号平衡时，前置 `{"`
//     补回首键的开引号再验证。保守性合同与旧臂一致：只补可识别形态、
//     修补结果必须过 json.Valid、失败回落既有 fail-closed 拦截。
//
// ★ 变异对照 ★：把新臂从 tryRepairToolJSON 里去掉 ⇒ TestA 用例红
// （golden 修不回来 ⇒ Blocked）。负控 TestC 钉住：任意文本不许走本臂
// （前置 `{"` 后碰巧合法的不算——必须是键名形开头才算「首键开引号被吞」）。

// golden 是 211 生产拦截载荷的逐字摘录（error_analysis_queue#220
// input_text，有界摘录随事件入队）。它保持损坏形态（缺首键开引号）
// ——这是本测试的被修对象。
//
//go:embed testdata/tool_json_missing_leading_quote.txt
var goldenMissingLeadingQuote string

// TestTryRepairToolJSONMissingLeadingKeyQuote 钉住：211 生产形态
// `command":"…` 必须被新臂 C 修回合法 JSON。
func TestTryRepairToolJSONMissingLeadingKeyQuote(t *testing.T) {
	repaired, ok := tryRepairToolJSON(goldenMissingLeadingQuote, "Bash")
	if !ok {
		t.Fatal("211 生产形态（首键开引号被吞）必须能被修复，却返回 !ok ⇒ 会按旧路径 fail-closed 拦截")
	}
	if !jsonValidForTest(repaired) {
		t.Fatalf("修复结果必须是合法 JSON（got %.80q）", repaired)
	}
	if !strings.HasPrefix(repaired, `{"`) {
		t.Fatalf("修复结果必须以 {\" 前缀开头（got %.20q）", repaired)
	}
	// 修复不能改坏既有字段：解析后 command/description/timeout 三键都在。
	value := decodeForTest(t, repaired)
	for _, key := range []string{"command", "description", "timeout"} {
		if _, present := value[key]; !present {
			t.Fatalf("修复后必须保留键 %q（got keys of len %d）", key, len(value))
		}
	}
}

// TestOutputSensitiveMissingLeadingQuoteLanePasses 钉住端到端语义：
// 该形态经 CheckField 后不再产生 tool_json_invalid 阻断（被修复放行）。
func TestOutputSensitiveMissingLeadingQuoteLanePasses(t *testing.T) {
	s, err := NewSanitizer(NewPatternDetector())
	if err != nil {
		t.Fatal(err)
	}
	c := &outputSensitiveChecker{sanitizer: s, action: OutputMask}

	res, err := c.CheckField(context.Background(), "tenant-1", toolJSONLabelPrefix+"@Bash", goldenMissingLeadingQuote)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res == nil {
		t.Fatal("nil result")
	}
	if res.Blocked {
		t.Fatalf("修复成功的工具参数不许再按 tool_json_invalid 阻断（issues=%v）", res.Issues)
	}
}

// TestTryRepairToolJSONMissingLeadingQuoteNegativeControls 负控：
// 三类「长得像但不该修」的输入必须维持 fail-closed（前置 `{"` 不是免死金牌）。
func TestTryRepairToolJSONMissingLeadingQuoteNegativeControls(t *testing.T) {
	cases := map[string]string{
		// 值已闭合的完整对象缺一个 {（如 {"a":1} 被吞头）——它以 `"` 开头
		// 不匹配键名形，不许被本臂改写。
		"leading-quote-not-key-shape": `"a":1}`,
		// 键名形开头但补头后仍非法（值没闭合）——保守合同：修不出合法就放弃。
		"key-shape-but-still-invalid": `command":"ls -la`,
		// 空串与裸标量：完全不是本臂的对象。
		"empty":     ``,
		"bare-word": `hello`,
	}
	for name, input := range cases {
		if _, ok := tryRepairToolJSON(input, "Bash"); ok {
			t.Fatalf("负控 %q：输入 %.30q 不许被修复放行（fail-closed 必须维持）", name, input)
		}
	}
}

// jsonValidForTest / decodeForTest：测试内的最小 JSON 判定与解码。
// 与生产 tryRepairToolJSON 的 json.Valid 同合同，独立实现避免测试依赖
// 被测函数的内部路径。
func jsonValidForTest(s string) bool {
	var v map[string]any
	dec := json.NewDecoder(bytes.NewReader([]byte(s)))
	dec.UseNumber()
	return dec.Decode(&v) == nil
}

func decodeForTest(t *testing.T, s string) map[string]any {
	t.Helper()
	var v map[string]any
	dec := json.NewDecoder(bytes.NewReader([]byte(s)))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("修复结果解析失败: %v", err)
	}
	return v
}

func decodeJSONForTest(s string, v *map[string]any) error {
	dec := json.NewDecoder(bytes.NewReader([]byte(s)))
	dec.UseNumber()
	return dec.Decode(v)
}

// compliancehook 导入保位（规则名常量在既有用例中使用；本文件保留导入以
// 与同族测试文件形态一致）。
var _ = compliancehook.GuardToolJSONInvalidRuleID
