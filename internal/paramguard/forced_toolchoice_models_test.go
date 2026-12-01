package paramguard

import (
	"encoding/json"
	"testing"

	"github.com/kaixuan/llm-gateway-go/internal/paramreg"
)

// ─── claude-sonnet-5-5 拒绝 forced tool_choice（2026-11-29 事故轮）───
//
// 契约来源：211 生产活体（candidate_failure_logs，request
// 0bc7af3ba575833381ca10c4cc9bb474，2026-11-29 22:37 +08）：
//
//	tool_choice {"type":"tool","name":X} ⇒ 400
//	  "claude-sonnet-5-5 does not support forced tool_choice; use auto or none"
//	tool_choice {"type":"any"}           ⇒ 400（同文案；Bedrock 回显
//	  "tool_choice: type \"tool\" and \"any\" are not supported for this model"
//	  ⇒ 模型代际属性，非中继怪癖）
//	tool_choice {"type":"auto"}          ⇒ 200（同日同中继大量成功流量）
//	无 tool_choice                        ⇒ 200
//
// 事故链：ZCode（openai-chat 入口）→ 网关解析 apiclaude
// （anthropic-messages 出口）→ IR 投影 forced 形态 → 全候选 4 次尝试
// 全 400 → 客户端「Provider rejected the model request / invalid_request /
// retryable=false」。同族 14 天窗口 451 请求。
//
// 对照组（同方言）：多数 claude 代际对 forced 全兼容（生产日常流量在用）
// ⇒ 门控必须是**精确模型名**；前缀匹配会误伤其余代际。

func toolChoiceType(t *testing.T, body []byte) string {
	t.Helper()
	var obj map[string]any
	if err := json.Unmarshal(body, &obj); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	tc, ok := obj["tool_choice"].(map[string]any)
	if !ok {
		return ""
	}
	typ, _ := tc["type"].(string)
	return typ
}

func TestForcedToolChoice_ToolBecomesAuto(t *testing.T) {
	body := []byte(`{"model":"claude-sonnet-5-5","max_tokens":1024,"tool_choice":{"type":"tool","name":"Bash"},"messages":[]}`)
	out, reports := ApplyReported(body, paramreg.DialectAnthropic)

	if got := toolChoiceType(t, out); got != "auto" {
		t.Fatalf("tool_choice.type = %q, want auto (body=%s)", got, out)
	}
	if len(reports) != 1 {
		t.Fatalf("reports = %+v, want exactly 1", reports)
	}
	if reports[0].Field != "tool_choice.type" || reports[0].Original != "tool" || reports[0].Sent != "auto" {
		t.Fatalf("report = %+v, want tool_choice.type tool→auto", reports[0])
	}
	if reports[0].Action != "normalize" {
		t.Fatalf("action = %q, want normalize", reports[0].Action)
	}
}

func TestForcedToolChoice_AnyBecomesAuto(t *testing.T) {
	// {"type":"any"} 是 OpenAI required 在 IR 投影后的形态（Bedrock 同拒）。
	body := []byte(`{"model":"claude-sonnet-5-5","max_tokens":1024,"tool_choice":{"type":"any"},"messages":[]}`)
	out, reports := ApplyReported(body, paramreg.DialectAnthropic)

	if got := toolChoiceType(t, out); got != "auto" {
		t.Fatalf("tool_choice.type = %q, want auto (body=%s)", got, out)
	}
	if len(reports) != 1 || reports[0].Original != "any" {
		t.Fatalf("reports = %+v, want any→auto", reports)
	}
}

func TestForcedToolChoice_AutoAndNoneUntouched(t *testing.T) {
	for _, tc := range []string{"auto", "none"} {
		body := []byte(`{"model":"claude-sonnet-5-5","max_tokens":1024,"tool_choice":{"type":"` + tc + `"},"messages":[]}`)
		out, reports := ApplyReported(body, paramreg.DialectAnthropic)

		if got := toolChoiceType(t, out); got != tc {
			t.Fatalf("tool_choice.type = %q, want untouched %q (body=%s)", got, tc, out)
		}
		if len(reports) != 0 {
			t.Fatalf("reports = %+v, want none for accepted form %q", reports, tc)
		}
	}
}

func TestForcedToolChoice_AbsentStaysAbsent(t *testing.T) {
	body := []byte(`{"model":"claude-sonnet-5-5","max_tokens":1024,"messages":[]}`)
	out, reports := ApplyReported(body, paramreg.DialectAnthropic)

	var obj map[string]any
	if err := json.Unmarshal(out, &obj); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if _, ok := obj["tool_choice"]; ok {
		t.Fatalf("tool_choice must not be invented: %s", out)
	}
	if len(reports) != 0 {
		t.Fatalf("reports = %+v, want none", reports)
	}
}

func TestForcedToolChoice_OtherClaudeGenerationsUntouched(t *testing.T) {
	// 精确名判据的对照臂：同族其它代际不钳制（它们对 forced 全兼容）。
	for _, model := range []string{"claude-sonnet-5", "claude-opus-5-5", "claude-fable-5-2", "claude-opus-4-8"} {
		body := []byte(`{"model":"` + model + `","max_tokens":1024,"tool_choice":{"type":"tool","name":"Bash"},"messages":[]}`)
		out, reports := ApplyReported(body, paramreg.DialectAnthropic)

		if got := toolChoiceType(t, out); got != "tool" {
			t.Fatalf("%s: tool_choice.type = %q, want untouched tool (body=%s)", model, got, out)
		}
		if len(reports) != 0 {
			t.Fatalf("%s: reports = %+v, want none (model accepts forced)", model, reports)
		}
	}
}

func TestForcedToolChoice_VendorPrefixedName(t *testing.T) {
	body := []byte(`{"model":"anthropic/claude-sonnet-5-5","max_tokens":1024,"tool_choice":{"type":"tool","name":"Bash"},"messages":[]}`)
	out, _ := ApplyReported(body, paramreg.DialectAnthropic)

	if got := toolChoiceType(t, out); got != "auto" {
		t.Fatalf("vendor-prefixed: tool_choice.type = %q, want auto (body=%s)", got, out)
	}
}

func TestForcedToolChoice_OtherDialectsUntouched(t *testing.T) {
	// {"type":"tool"} 是 Anthropic 词汇；OpenAI 方言的 forced 形态不同，
	// 本规则不越方言改写。
	body := []byte(`{"model":"claude-sonnet-5-5","max_tokens":1024,"tool_choice":{"type":"tool","name":"Bash"},"messages":[]}`)
	out, reports := ApplyReported(body, paramreg.DialectOpenAIChat)

	if got := toolChoiceType(t, out); got != "tool" {
		t.Fatalf("openai dialect: tool_choice.type = %q, want untouched (body=%s)", got, out)
	}
	if len(reports) != 0 {
		t.Fatalf("openai dialect: reports = %+v, want none", reports)
	}
}

func TestForcedToolChoice_NonObjectFormNotGuessed(t *testing.T) {
	// 裸字符串形态不是本规则的对象（unknown type 原样交上游判定，网关不猜）。
	body := []byte(`{"model":"claude-sonnet-5-5","max_tokens":1024,"tool_choice":"auto","messages":[]}`)
	out, reports := ApplyReported(body, paramreg.DialectAnthropic)

	var obj map[string]any
	if err := json.Unmarshal(out, &obj); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if obj["tool_choice"] != "auto" {
		t.Fatalf("string tool_choice must pass through: %s", out)
	}
	if len(reports) != 0 {
		t.Fatalf("reports = %+v, want none", reports)
	}
}

// 变异自证：把集合清空 ⇒ 钳制失效 ⇒ 事故形态（forced tool 直通上游）必须
// 被测试抓住。这条测试钉的是「测试自己会咬」。
func TestForcedToolChoice_MutationProbeRejectionSet(t *testing.T) {
	orig := forcedToolChoiceRejectedModels
	forcedToolChoiceRejectedModels = map[string]bool{}
	defer func() { forcedToolChoiceRejectedModels = orig }()

	body := []byte(`{"model":"claude-sonnet-5-5","max_tokens":1024,"tool_choice":{"type":"tool","name":"Bash"},"messages":[]}`)
	out, reports := ApplyReported(body, paramreg.DialectAnthropic)

	if got := toolChoiceType(t, out); got != "tool" {
		t.Fatalf("mutation probe: empty rejection set must disable clamp, got %q (body=%s)", got, out)
	}
	if len(reports) != 0 {
		t.Fatalf("mutation probe: reports = %+v, want none when set empty", reports)
	}
}
