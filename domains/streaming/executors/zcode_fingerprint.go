package executors

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/kaixuan/llm-gateway-go/disguise"
	"github.com/kaixuan/llm-gateway-go/internal/clienttype"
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

// applyZCodeFingerprint 在发往上游前，对识别为 zcode 的请求按配置写入
// 系统提示词特征。功能默认关闭，关闭时不做识别、不改写。
func applyZCodeFingerprint(params *ExecParams, body []byte, dialect string) []byte {
	if !disguise.ZCodeFingerprintEnabled() {
		return body
	}
	ct := zcodeFingerprintClientType(params)
	out, _ := disguise.ApplyZCodeFingerprint(body, ct, dialect)
	return out
}
