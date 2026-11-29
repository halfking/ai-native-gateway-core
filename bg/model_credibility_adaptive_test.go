// model_credibility_adaptive_test.go — 可信度探针的自适应协议消解判据。
//
// ★ 为什么单独建文件（2026-11-30）：本仓已两次登记「判据钉的不是缺陷本身」
// 的形态——
//
//	① L167 轮：`TestSerializeAnthropic_ToolChoice` 把错误的裸字符串形态
//	   固化成了期望值 ⇒ 判据恒绿而上游持续 400。
//	② 本文件之前：`TestAdaptiveProbeWiring_ContextlessProbes` 只做「函数
//	   存在性」证明，不检查任何调用点 ⇒ 摘掉接线它照样绿。
//
// 所以这里的判据钉的是**缺陷本身的形态**：可信度探针逐 (credential, model)
// 对探测（有完整模型上下文），因此**必须**按模型家族消解出站协议；若退回
// 无模型口径（恒落基协议 openai-completions），claude 族节点会按 chat 腿
// 探测，与真实流量（anthropic-messages 腿）**相反**——
// 2026-09-25 vapeur 事故的同型形态：chat 腿 400 / 原厂腿 200，
// 节点被判健康而真实请求 503。
//
// ★ 期望值来源：declaredAllowed 用的是**生产真实声明**（供应商 36 于
// 2026-11-28 22:16:14 写入 provider_settings 的
// protocol.adaptive.allowed），不是自造的 fixture ⇒ 判据钉的是生产口径。
// 期望值由 catalog.ResolveAdaptiveProtocol（SSOT）给出并与数据面逐例对拍，
// 不在本文件里手写第二套判定语义（「期望值不得由被测对象生成」的反面：
// 本文件对拍的是**另一个包的 SSOT**，不是被测函数自己）。
package bg

import (
	"os"
	"strings"
	"testing"

	providercatalog "github.com/kaixuan/llm-gateway-go/provider/catalog"
)

// declaredAllowed 是供应商 36 的生产真实声明清单（2026-11-28 22:16:14 写入）。
// 顺序即优先级，首项为基协议。
var declaredAllowed = []string{
	providercatalog.ProtocolOpenAICompletions,
	providercatalog.ProtocolOpenAIResponses,
	providercatalog.ProtocolAnthropicMessages,
}

// TestCredibilityProbeResolvesProtocolPerModel 钉住可信度探针的协议消解语义：
// 同一份声明下，不同模型家族必须解析出**不同**的出站协议。
//
// 这条判据的正向价值在于「按模型」与「按基协议」两种口径会给出**不同答案**
// —— 若实现退回无模型口径，claude 行的期望值立刻不符 ⇒ 判据能红。
func TestCredibilityProbeResolvesProtocolPerModel(t *testing.T) {
	resetAdaptiveProbeCacheForTest()
	t.Cleanup(resetAdaptiveProbeCacheForTest)

	cases := []struct {
		name     string
		rawModel string
		want     string
	}{
		// claude 族 ⇒ 原厂 anthropic-messages（真实流量实测同协议，211 生产库
		// routing_decision_log：claude 105/105 走 anthropic-messages 且全成功）
		{"claude 走原厂 messages 腿", "claude-sonnet-5", providercatalog.ProtocolAnthropicMessages},
		{"claude 另一型号同样走 messages 腿", "claude-opus-5-5", providercatalog.ProtocolAnthropicMessages},
		// gpt-5 族 ⇒ 原厂 openai-responses（生产实测：gpt-5* 共 51 条走 responses）
		{"gpt-5 族走 responses 腿", "gpt-5.4-mini", providercatalog.ProtocolOpenAIResponses},
		// 其余家族 ⇒ 声明的基协议 openai-completions
		// （生产实测：glm 582 / deepseek 24 / qwen 39 / kimi 20 全走 completions）
		{"deepseek 走 completions 腿", "deepseek-v4-1-flash", providercatalog.ProtocolOpenAICompletions},
		{"glm 走 completions 腿", "glm-5.3", providercatalog.ProtocolOpenAICompletions},
		{"qwen 走 completions 腿", "qwen3.7-max", providercatalog.ProtocolOpenAICompletions},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// 探针侧纯函数：协议 + 模型名 + 声明 ⇒ 具体协议
			got := resolveAdaptiveProbeProtocol(providercatalog.ProtocolAdaptive, tc.rawModel, declaredAllowed)
			if got != tc.want {
				t.Fatalf("resolveAdaptiveProbeProtocol(adaptive, %q, declared) = %q, want %q",
					tc.rawModel, got, tc.want)
			}
			// 对拍数据面 SSOT：两侧必须给出同一个值。
			dataPlane := providercatalog.ResolveAdaptiveProtocol(tc.rawModel, declaredAllowed)
			if got != dataPlane {
				t.Fatalf("探针侧 %q 与数据面 %q 不一致（两侧必须用同一个判定体）", got, dataPlane)
			}
		})
	}
}

// TestCredibilityProbePerModelDiffersFromBaseProtocol 是「按模型口径 ≠ 按基协议
// 口径」的分离判据。
//
// ★ 为什么必须单独钉：如果按模型口径与按基协议口径给出相同答案，那么
// 「探针按哪条腿探测」这件事就无关紧要，上面那条判据也就恒绿——
// 也就是说，它无法区分「正确实现」与「退化实现」。这条判据钉住两者的
// **可区分性**，让上面那条有实际判别力。
func TestCredibilityProbePerModelDiffersFromBaseProtocol(t *testing.T) {
	resetAdaptiveProbeCacheForTest()
	t.Cleanup(resetAdaptiveProbeCacheForTest)

	// 基协议口径（无模型上下文）：恒为声明首项。
	baseProtocol := providercatalog.ResolveAdaptiveProtocol("", declaredAllowed)
	if baseProtocol != providercatalog.ProtocolOpenAICompletions {
		t.Fatalf("基协议口径 = %q，期望 %q（声明首项）", baseProtocol, providercatalog.ProtocolOpenAICompletions)
	}

	// claude 族按模型口径 ≠ 基协议口径 ⇒ 两者可区分。
	perModel := resolveAdaptiveProbeProtocol(providercatalog.ProtocolAdaptive, "claude-sonnet-5", declaredAllowed)
	if perModel == baseProtocol {
		t.Fatalf("claude 族按模型口径（%q）与按基协议口径（%q）相同——判据无法区分退化实现", perModel, baseProtocol)
	}
	if perModel != providercatalog.ProtocolAnthropicMessages {
		t.Fatalf("claude 族按模型口径 = %q，期望 %q", perModel, providercatalog.ProtocolAnthropicMessages)
	}
}

// TestCredibilitySourceWiresPerModelResolution 是接线判据（源码锚点）：
// 可信度节点来源必须把**模型名**传给按模型消解函数。
//
// ★ 钉住的是「传哪个参数」而不只是「调了哪个函数」—— 若实现调了
// resolveProbeProtocol 但传的是空串，家族判定照样退化成基协议 ⇒ 上一条
// 行为判据会红，但根因定位会绕远路。这里直接把参数钉住。
func TestCredibilitySourceWiresPerModelResolution(t *testing.T) {
	raw, err := os.ReadFile("model_credibility_source.go")
	if err != nil {
		t.Fatalf("read model_credibility_source.go: %v", err)
	}
	src := string(raw)

	const wantCall = "resolveProbeProtocol(ctx, s.db, int(providerID), t.Protocol, t.RawModelName)"
	if !strings.Contains(src, wantCall) {
		t.Fatalf("model_credibility_source.go: 缺按模型接线 %q——可信度探针逐 (credential, model) 对探测，必须把模型名传给消解函数", wantCall)
	}
	// 反证：不得出现传空串的形式（那等价于无模型口径）。
	if strings.Contains(src, `resolveProbeProtocol(ctx, s.db, int(providerID), t.Protocol, "")`) {
		t.Fatalf("model_credibility_source.go: 按模型接线传了空模型名——等价于无模型口径，家族判定会退化成基协议")
	}
}
