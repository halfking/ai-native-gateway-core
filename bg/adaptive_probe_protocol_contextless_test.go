package bg

import (
	"context"
	"os"
	"strings"
	"testing"

	providercatalog "github.com/kaixuan/llm-gateway-go/provider/catalog"
)

// TestResolveProbeProtocolWithoutModel 验证无模型上下文探针的自适应协议消解。
func TestResolveProbeProtocolWithoutModel(t *testing.T) {
	resetAdaptiveProbeCacheForTest()
	ctx := context.Background()

	tests := []struct {
		name     string
		protocol string
		want     string
	}{
		{
			name:     "非自适应协议原样返回 - completions",
			protocol: "openai-completions",
			want:     "openai-completions",
		},
		{
			name:     "非自适应协议原样返回 - responses",
			protocol: "openai-responses",
			want:     "openai-responses",
		},
		{
			name:     "非自适应协议原样返回 - anthropic",
			protocol: "anthropic-messages",
			want:     "anthropic-messages",
		},
		{
			name:     "非自适应协议原样返回 - gemini",
			protocol: "gemini-generate",
			want:     "gemini-generate",
		},
		{
			name:     "非自适应协议原样返回 - ollama",
			protocol: "ollama-native",
			want:     "ollama-native",
		},
		{
			name:     "自适应协议且无声明 → 基协议 completions",
			protocol: "adaptive",
			want:     providercatalog.ProtocolOpenAICompletions,
		},
		{
			name:     "自适应协议大小写不敏感",
			protocol: "ADAPTIVE",
			want:     providercatalog.ProtocolOpenAICompletions,
		},
		{
			name:     "自适应协议带空白",
			protocol: " adaptive ",
			want:     providercatalog.ProtocolOpenAICompletions,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// nil db + providerID <= 0 → fail-open 返回空声明
			got := resolveProbeProtocolWithoutModel(ctx, nil, 0, tt.protocol)
			if got != tt.want {
				t.Errorf("resolveProbeProtocolWithoutModel(%q) = %q, want %q", tt.protocol, got, tt.want)
			}
		})
	}
}

// TestAdaptiveProbeWiring_ContextlessProbes 验证「无模型上下文探针」的接线
// **调用点**，而不是只验证函数存在。
//
// ★ 2026-11-30 修正（判据自证）：本判据此前只做「函数存在性」证明
// （`var _ = resolveProbeProtocolWithoutModel` + 一句 t.Logf 列出文件名），
// **不检查任何调用点** ⇒ 把某个探针的接线摘掉、或把一个**有模型上下文**的
// 探针错接成无模型口径，本判据都恒绿 ⇒ 量具无牙齿。
//
// 现在改为源码锚点判据：对每个「无模型上下文探针」文件，钉住
//   - 必须出现 resolveProbeProtocolWithoutModel(（接线在位）；且
//   - 必须**不**出现 resolveProbeProtocol(ctx/timeout（那是按模型口径，
//     用在无上下文探针上会让家族判定退化成基协议）。
//
// 同时用 model_credibility_source.go 作为**反例**：它是**有**模型上下文的
// 探针（逐 (credential, model) 对探测），必须走按模型口径。
func TestAdaptiveProbeWiring_ContextlessProbes(t *testing.T) {
	// 文档登记的「无模型上下文」探针：它们只探凭据级能力，没有具体模型名
	// 可供家族判定 ⇒ 只能用声明的基协议。
	contextlessProbes := []string{
		"credential_probe_v2.go",
		"modality_verification.go",
		"balance_floor_guard.go",
		"capability_backfill.go",
	}

	for _, file := range contextlessProbes {
		t.Run(file, func(t *testing.T) {
			raw, err := os.ReadFile(file)
			if err != nil {
				t.Fatalf("read %s: %v", file, err)
			}
			src := string(raw)
			if !strings.Contains(src, "resolveProbeProtocolWithoutModel(") {
				t.Fatalf("%s: 缺 resolveProbeProtocolWithoutModel( 接线——无模型上下文探针必须把自适应选择器消解到声明的基协议", file)
			}
			// 反证：无上下文探针不得改用按模型口径（家族判定对它没有依据）。
			if strings.Contains(src, "resolveProbeProtocol(ctx") || strings.Contains(src, "resolveProbeProtocol(timeout") {
				t.Fatalf("%s: 无模型上下文探针不得走 resolveProbeProtocol(（按模型口径）——它没有模型名可供家族判定", file)
			}
		})
	}

	// ★ 反例文件：model_credibility_source.go 是**有**模型上下文的探针
	// （NodeTarget.RawModelName = 上游真实模型名），必须走按模型口径。
	// 这一条钉住的是 2026-11-30 修掉的缺陷：它此前错接成无模型口径，
	// 导致 claude 族节点按 chat 腿探测（与真实流量 anthropic-messages 腿相反）。
	t.Run("model_credibility_source.go 是按模型口径", func(t *testing.T) {
		raw, err := os.ReadFile("model_credibility_source.go")
		if err != nil {
			t.Fatalf("read model_credibility_source.go: %v", err)
		}
		src := string(raw)
		if !strings.Contains(src, "resolveProbeProtocol(ctx") {
			t.Fatalf("model_credibility_source.go: 缺 resolveProbeProtocol( 按模型接线——它逐 (credential, model) 探测，有完整模型上下文")
		}
		if strings.Contains(src, "resolveProbeProtocolWithoutModel(") {
			t.Fatalf("model_credibility_source.go: 仍有 resolveProbeProtocolWithoutModel( —— 该探针有模型上下文（RawModelName），按无模型口径会让 claude 族按 chat 腿探测")
		}
	})
}
