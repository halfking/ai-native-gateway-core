package nativepair

import (
	"testing"

	"github.com/kaixuan/llm-gateway-go/internal/paramreg"
)

func TestMatch_BuiltinPairs(t *testing.T) {
	cases := []struct {
		client  string
		catalog string
		model   string
		want    bool
	}{
		// 内置原生对（正臂）——模型族对上且宿主是原厂 catalog
		{"zcode", "zhipu", "glm-5.3", true},
		{"zcode", "zhipu", "glm-4.6", true},
		{"zcode", "zhipu", "z-ai/glm-5.2", true}, // 宿主前缀容忍
		{"zcode", "bigmodel", "glm-5.3", true},   // 原厂别名
		{"minimax-code", "minimax", "minimax-m2", true},
		{"minimax-code", "minimax", "MiniMax-M2.7", true}, // 大小写不敏感
		{"deepseek-code", "deepseek", "deepseek-chat", true},
		{"deepseek-code", "deepseek", "deepseek-reasoner", true},
		// RISK-6（2026-10-29）：第四条内置原生对 Claude Code↔Claude
		{"claude-code", "anthropic", "claude-sonnet-5", true},
		{"claude-code", "anthropic", "claude-opus-4.5", true},
		{"claude-code", "anthropic", "Claude-Haiku-4", true},            // 大小写不敏感
		{"claude-code", "anthropic", "anthropic/claude-sonnet-5", true}, // 宿主前缀容忍

		// ── 2026-10-29 厂商感知闸门（nvidia 直通事故轮）──────────────────
		// 事故原样：zcode → nvidia 托管的 z-ai/glm-5.3-flash。模型族对上，
		// 但宿主不是原厂 ⇒ 不直通（否则 reasoning/enable_thinking 每请求
		// 两轮 400，且学习式预剥离被豁免永不收敛）。
		{"zcode", "nvidia", "z-ai/glm-5.3-flash", false},
		{"zcode", "NVIDIA", "z-ai/glm-5.3-flash", false}, // catalog 大小写不敏感
		// 其它已知第三方宿主同样不直通
		{"zcode", "openrouter", "glm-5.3", false},
		{"zcode", "siliconflow", "glm-5.3", false},
		{"minimax-code", "nvidia", "minimaxai/minimax-m2.7", false},
		{"deepseek-code", "nvidia", "deepseek-ai/deepseek-r1", false},
		{"claude-code", "apiclaude", "claude-sonnet-5", false}, // 转售商非原厂
		// 空 catalog（未挂 catalog 的中继）—— 按第三方宿主处理
		{"zcode", "", "glm-5.3", false},
		{"zcode", "  ", "glm-5.3", false},

		// 同名前缀但非「前缀-」段 —— 不得误判
		{"zcode", "zhipu", "glmm-x", false},
		{"zcode", "zhipu", "glmxx", false},
		// 原生客户端打到别厂模型 —— 不是原生对
		{"zcode", "zhipu", "deepseek-chat", false},
		{"minimax-code", "minimax", "glm-5.3", false},
		{"deepseek-code", "deepseek", "kimi-k2", false},
		{"claude-code", "anthropic", "minimax-m2", false},
		{"claude-code", "anthropic", "glm-5.3", false},
		// 非原生客户端打到原生模型 —— 也不是
		{"cursor", "zhipu", "glm-5.3", false},
		{"unknown", "zhipu", "glm-5.3", false},
		{"", "zhipu", "glm-5.3", false},
		// 空模型
		{"zcode", "zhipu", "", false},
		{"zcode", "zhipu", "  ", false},
		{"zcode", "zhipu", "vendor/", false},
	}
	for _, tc := range cases {
		if got := Match(tc.client, tc.catalog, tc.model); got != tc.want {
			t.Errorf("Match(%q, %q, %q) = %v, want %v", tc.client, tc.catalog, tc.model, got, tc.want)
		}
	}
}

// TestHomeCatalogAlignsWithParamreg（2026-10-31 审计轮）：每条原厂对的
// homeCatalog 必须是「供应商目录里真实存在的 catalog code」，且与
// internal/paramreg 的 catalog→方言映射同源。
//
// 审计轮抓到的真实缺陷：本表曾凭想象写入 "minimaxai" / "deepseek-ai"
// ——它们是**模型名里的厂商宿主前缀**（"minimaxai/minimax-m2.7"），不是
// catalog code；目录空间里没有这两个码 ⇒ 配置看起来成立、实际永不命中。
// 本断言把「每个原厂码都必须被 paramreg 认识」钉死，新增凭想象的码必红。
func TestHomeCatalogAlignsWithParamreg(t *testing.T) {
	for _, rule := range pairRules {
		for code := range rule.homeCatalog {
			if paramreg.DialectForCatalogCode(code) == paramreg.DialectUnknown {
				t.Errorf("rule %q/%q: catalog code %q is not a known catalog code "+
					"(paramreg SSOT) — model-name vendor prefixes (e.g. \"minimaxai/\") are not catalog codes",
					rule.client, rule.modelPrefix, code)
			}
		}
	}
	// 反向自证：已知的原厂码必须命中（否则断言可能恒真）。
	if paramreg.DialectForCatalogCode("zhipu") == paramreg.DialectUnknown {
		t.Fatalf("paramreg no longer knows zhipu — the SSOT assertion above may be vacuous")
	}
}

func TestIsZhipuGLMUpstream(t *testing.T) {
	for _, tc := range []struct {
		catalog, model string
		want           bool
	}{
		{"zhipu", "glm-5.3", true},
		{"glm", "GLM-4.7", true},
		{"bigmodel", "z-ai/glm-5.2", true},
		{"zai", "glm", true},
		{"nvidia", "z-ai/glm-5.3-flash", false},
		{"openrouter", "z-ai/glm-5.3", false},
		{"siliconflow", "glm-5.3", false},
		{"", "glm-5.3", false},
		{"zhipu", "deepseek-chat", false},
		{"zhipu", "", false},
		{"zhipu", "glmfoo", false},
	} {
		if got := IsZhipuGLMUpstream(tc.catalog, tc.model); got != tc.want {
			t.Errorf("IsZhipuGLMUpstream(%q,%q)=%v want %v", tc.catalog, tc.model, got, tc.want)
		}
	}
}
