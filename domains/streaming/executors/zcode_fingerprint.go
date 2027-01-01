package executors

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/kaixuan/llm-gateway-go/disguise"
	"github.com/kaixuan/llm-gateway-go/internal/clienttype"
	"github.com/kaixuan/llm-gateway-go/internal/nativepair"
	"github.com/kaixuan/llm-gateway-go/provider"
	"github.com/kaixuan/llm-gateway-go/telemetry"
)

// zcodeFingerprintClientType 判定请求的客户端类型，用于 zcode 指纹注入。
// 顺序与 nativePairFor 一致：优先请求边界 ClientType，其次请求头/UA；
// 仅当其为弱名（空或 unknown）时，才采信原始请求体标记
// （metadata.zcode_version / zcode_* 工具名）、ZCode 专有请求头
// （X-ZCode-App-Version / X-ZCode-Agent）以及原始请求体中的系统提示词特征。
func zcodeFingerprintClientType(params *ExecParams) string {
	ct := ""
	if params != nil {
		ct = params.ClientType
	}
	if ct == "" && params != nil && params.R != nil {
		ct = extractClientType(params.R)
	}
	ct = clienttype.Normalize(ct)
	if ct != "" && ct != clienttype.Unknown {
		return ct
	}
	if params == nil {
		return ct
	}
	sessionID := ""
	if params.R != nil {
		sessionID = params.R.Header.Get("X-Code-Session-Id")
		if isZCodeHeaderSignal(params.R.Header) {
			return "zcode"
		}
	}
	if marker := telemetry.ExtractClientTypeFromBody(params.BodyBytes, sessionID); marker != "" {
		return clienttype.Normalize(marker)
	}
	if sys := systemPromptTextOfBody(params.BodyBytes); sys != "" {
		if name := telemetry.DetectAgentFromSystemPrompt(sys); name != "" {
			return clienttype.Normalize(name)
		}
	}
	return ct
}

func isZCodeHeaderSignal(h http.Header) bool {
	return h.Get("X-ZCode-App-Version") != "" || h.Get("X-ZCode-Agent") != ""
}

// systemPromptTextOfBody 提取 OpenAI messages 中 system/developer 内容、
// Anthropic 顶层 system 以及 Gemini systemInstruction 的文本。
func systemPromptTextOfBody(body []byte) string {
	if len(body) == 0 {
		return ""
	}
	var obj struct {
		System   json.RawMessage `json:"system"`
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
		SystemInstruction struct {
			Parts []struct {
				Text string `json:"text"`
			} `json:"parts"`
		} `json:"systemInstruction"`
	}
	if json.Unmarshal(body, &obj) != nil {
		return ""
	}
	var b strings.Builder
	b.WriteString(rawTextOf(obj.System))
	for _, m := range obj.Messages {
		if m.Role == "system" || m.Role == "developer" {
			b.WriteString("\n")
			b.WriteString(rawTextOf(m.Content))
		}
	}
	for _, p := range obj.SystemInstruction.Parts {
		b.WriteString("\n")
		b.WriteString(p.Text)
	}
	return b.String()
}

func rawTextOf(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) == nil {
		var b strings.Builder
		for _, p := range parts {
			b.WriteString(p.Text)
			b.WriteString("\n")
		}
		return b.String()
	}
	return ""
}

// zcodeFingerprintGLMUpstream 判断本候选是否为智谱原厂 GLM 上游。
// 依据 internal/nativepair 的 zcode 原厂对：catalog zhipu/glm/bigmodel/zai，
// 出站模型为 glm 族。出站模型取 resolveOutboundModel，与实际发往上游的名字一致。
func zcodeFingerprintGLMUpstream(params *ExecParams, cand provider.Candidate) bool {
	return nativepair.IsZhipuGLMUpstream(cand.CatalogCode, resolveOutboundModel(params, cand))
}

// applyZCodeFingerprint 在发往上游前按配置写入 zcode 系统提示词特征。
//
// 智谱原厂 GLM 上游默认注入，即使入站客户端不是 zcode；只有环境变量
// LLM_GATEWAY_ZCODE_FINGERPRINT_ENABLED 显式为假，或配置文件 enabled: false
// 时关闭。其它上游保持原行为：默认不注入，仅在显式启用且客户端识别为
// zcode（或 match_clients 命中）时注入。
func applyZCodeFingerprint(params *ExecParams, cand provider.Candidate, body []byte, dialect string) []byte {
	cfg := disguise.LoadZCodeFingerprintConfig()
	glm := zcodeFingerprintGLMUpstream(params, cand)
	ct := ""
	if !glm {
		ct = zcodeFingerprintClientType(params)
	}
	if !cfg.ShouldInjectZCodeFingerprint(glm, ct) {
		return body
	}
	out, _ := disguise.InjectZCodeFingerprint(body, dialect)
	return out
}

// applyZCodeFingerprintHeaders 在命中同一指纹判定时，把档案里配置的出站
// 请求头（如 User-Agent / X-ZCode-*）写入 req。必须在通用 UA 池之后调用，
// 否则档案显式配置的 User-Agent 会被池覆盖（2027-01-02 审计 G2/G9）。
func applyZCodeFingerprintHeaders(req *http.Request, params *ExecParams, cand provider.Candidate) {
	if req == nil {
		return
	}
	cfg := disguise.LoadZCodeFingerprintConfig()
	if len(cfg.Headers) == 0 {
		return
	}
	glm := zcodeFingerprintGLMUpstream(params, cand)
	ct := ""
	if !glm {
		ct = zcodeFingerprintClientType(params)
	}
	if !cfg.ShouldInjectZCodeFingerprint(glm, ct) {
		return
	}
	var inbound http.Header
	if params != nil && params.R != nil {
		inbound = params.R.Header
	}
	for k, v := range cfg.RenderHeaders(inbound) {
		req.Header.Set(k, v)
	}
}
