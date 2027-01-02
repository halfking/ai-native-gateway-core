package ir

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// redactRawPart 去掉未识别 part 里**不可外泄**的内容，只留描述性字段。
//
// ★ 2026-11-11（48h 审计 P1）：★ 与 redactReasoningItem（parse_responses.go，
// ★ 2026-11-11 审计 P2-I）同族：★ 原实现把**整个原始 part**（map{"raw": ...}）
// ★ 塞进 ReportParseUnknownField 的 metadata ⇒ ★ part 里的用户文本 / 工具调用
// ★ 参数 / inline media 的 base64 会**逐字**进 ir.anomaly 事件 ⇒ ★ 随
// ★ slog.Warn 落进可全文检索的日志面、并随 format-anomaly 采集落库 ⇒ ★
// ★ 这是内容外泄面，而 rule 71 的模式脱敏（bearer/JWT/sk- 等）对普通用户
// ★ 内容不命中 ⇒ ★ 兜不住这条路。★ 修法同族：★ 只留「有多大 / 有哪些键」，
// ★ 不留「内容是什么」。★ 去重键不含 metadata（anomaly_reporter.go dedupKey）
// ★ ⇒ ★ 脱敏不改变去重行为。
func redactRawPart(raw json.RawMessage) map[string]any {
	out := map[string]any{"bytes": len(raw)}
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err == nil {
		keys := make([]string, 0, len(probe))
		for k := range probe {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		out["keys"] = keys
	}
	return out
}

// ParseGemini parses a Gemini generateContent request body into IR.
//
// Gemini generateContent request shape:
//
//	{
//	  "contents": [{"role":"user","parts":[{"text":"..."}]}],
//	  "systemInstruction": {"parts":[{"text":"..."}]},
//	  "tools": [{"functionDeclarations":[...]}],
//	  "toolConfig": {"functionCallingConfig":{"mode":"AUTO","allowedFunctionNames":[...]}},
//	  "safetySettings": [{"category":"...","threshold":"..."}],
//	  "generationConfig": {"temperature":0.7,"topP":0.9,"maxOutputTokens":1024,
//	                       "responseMimeType":"application/json","responseSchema":{...},
//	                       "thinkingConfig":{"thinkingBudget":8192}},
//	  "cachedContent": "cachedContents/xxx"
//	}
//
// audit-gemini-adapter (2026-07-13): Adds native Gemini → IR conversion as the
// third inbound protocol alongside OpenAI and Anthropic.
func ParseGemini(body []byte) (*InternalRequest, error) {
	if len(body) == 0 {
		return nil, fmt.Errorf("empty gemini body")
	}

	// Phase 1: extract unknown fields to Extensions
	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(body, &rawMap); err != nil {
		return nil, fmt.Errorf("unmarshal gemini body to map: %w", err)
	}

	// Phase 2: parse known fields
	var src struct {
		Contents          json.RawMessage `json:"contents"`
		SystemInstruction json.RawMessage `json:"systemInstruction,omitempty"`
		Tools             json.RawMessage `json:"tools,omitempty"`
		ToolConfig        json.RawMessage `json:"toolConfig,omitempty"`
		SafetySettings    json.RawMessage `json:"safetySettings,omitempty"`
		GenerationConfig  json.RawMessage `json:"generationConfig,omitempty"`
		CachedContent     string          `json:"cachedContent,omitempty"`
	}

	// 2026-11-11 客户端错误修正：数值/布尔参数被客户端写成字符串时，
	// 先做一次**无歧义**的容错修正再解析（详见 coerce_numeric.go）。
	if fixed, changed := coerceNumericStrings(body, &src); changed {
		body = fixed
		// Phase 1 的 rawMap 也要同步（Extensions 取值基于它）。
		if err := json.Unmarshal(fixed, &rawMap); err != nil {
			return nil, fmt.Errorf("unmarshal gemini body to map: %w", err)
		}
	}

	if err := json.Unmarshal(body, &src); err != nil {
		return nil, fmt.Errorf("unmarshal gemini body: %w", err)
	}

	// Known fields whitelist (other top-level fields flow to Extensions)
	knownFields := map[string]bool{
		"contents": true, "systemInstruction": true, "tools": true, "toolConfig": true,
		"safetySettings": true, "generationConfig": true, "cachedContent": true,
	}
	extensions := make(map[string]json.RawMessage)
	for key, val := range rawMap {
		if !knownFields[key] && len(val) > 0 && string(val) != "null" {
			extensions[key] = val
			// Step 4.10 (2026-07-28): parse-time unknown-field anomaly.
			ReportParseUnknownField("unknown", ProtocolGeminiGenerate, key, nil)
		}
	}

	ir := &InternalRequest{
		SourceProtocol: ProtocolGeminiGenerate,
		Extensions:     extensions,
	}

	// Parse contents → IR Messages
	if src.Contents != nil && string(src.Contents) != "null" {
		msgs, err := parseGeminiContents(src.Contents)
		if err != nil {
			return nil, fmt.Errorf("parse contents: %w", err)
		}
		ir.Messages = msgs
	}

	// Parse systemInstruction → IR System (Gemini uses "parts" only)
	if src.SystemInstruction != nil && string(src.SystemInstruction) != "null" {
		sys, err := parseGeminiSystemInstruction(src.SystemInstruction)
		if err != nil {
			return nil, fmt.Errorf("parse systemInstruction: %w", err)
		}
		ir.System = sys
	}

	// Parse tools → IR Tools
	if src.Tools != nil && string(src.Tools) != "null" {
		tools, err := parseGeminiTools(src.Tools)
		if err != nil {
			return nil, fmt.Errorf("parse tools: %w", err)
		}
		ir.Tools = tools
	}

	// Parse toolConfig → IR ToolChoice (Gemini: AUTO / ANY / NONE)
	if src.ToolConfig != nil && string(src.ToolConfig) != "null" {
		tc, err := parseGeminiToolConfig(src.ToolConfig)
		if err != nil {
			return nil, fmt.Errorf("parse toolConfig: %w", err)
		}
		ir.ToolChoice = tc
	}

	// Parse generationConfig → IR sampling params
	if src.GenerationConfig != nil && string(src.GenerationConfig) != "null" {
		if err := parseGeminiGenerationConfig(src.GenerationConfig, ir); err != nil {
			return nil, fmt.Errorf("parse generationConfig: %w", err)
		}
	}

	// Parse safetySettings → IR SafetySettings（2026-08-11 P3 修复）。
	//
	// 修复前这个字段被解析进 src.SafetySettings 就丢在那里：既因为列入
	// knownFields 而进不了 Extensions，又从未赋值给 IR，也没有 loss 事件。
	// 全包 grep SafetySettings 只有一处声明，是彻底的静默丢失。
	if src.SafetySettings != nil && string(src.SafetySettings) != "null" {
		var settings []SafetySetting
		if err := json.Unmarshal(src.SafetySettings, &settings); err == nil {
			ir.SafetySettings = settings
		} else {
			// 解析失败不阻断请求，但要留痕 —— 安全参数丢失需可观测。
			ReportUnknownField("", ProtocolGeminiGenerate, "safetySettings",
				map[string]any{"reason": "unmarshal_failed"})
		}
	}

	// Parse cachedContent → IR CachedContent（同上，此前静默丢失）。
	if src.CachedContent != "" {
		ir.CachedContent = src.CachedContent
	}

	return ir, nil
}

// parseGeminiContents converts Gemini `contents[]` to IR Messages.
// Gemini uses role="model" for assistant turns (mapped to "assistant") and
// role="function" for tool responses (mapped to "tool").
func parseGeminiContents(raw json.RawMessage) ([]Message, error) {
	// R72: parts are kept as raw JSON and decoded per part, so a part type this
	// struct does not know about (executableCode / codeExecutionResult are live
	// Gemini code-execution parts) can still reach ContentBlock.RawContent
	// instead of being dropped on the floor. The previous shape — a closed
	// anonymous struct with no default branch — silently discarded them: no IR
	// carrier, and no anomaly either.
	var contents []struct {
		Role  string            `json:"role"`
		Parts []json.RawMessage `json:"parts"`
	}
	if err := json.Unmarshal(raw, &contents); err != nil {
		return nil, fmt.Errorf("unmarshal contents: %w", err)
	}

	out := make([]Message, 0, len(contents))
	for _, c := range contents {
		role := c.Role
		switch role {
		case "model":
			role = "assistant"
		case "function":
			role = "tool"
		}

		msg := Message{Role: role}
		for partIdx, rawPart := range c.Parts {
			var p geminiPart
			if err := json.Unmarshal(rawPart, &p); err != nil {
				// A part that is not even an object: keep it verbatim rather
				// than dropping it, and say so.
				msg.Content = append(msg.Content, ContentBlock{
					Type:       "raw",
					RawContent: string(rawPart),
				})
				ReportParseUnknownField("", ProtocolGeminiGenerate, "contents[].parts", redactRawPart(rawPart))
				continue
			}
			// Gemini thinking part. R34 (2026-09-17 audit): the real wire
			// marker is a boolean ("thought": true, text rides in "text" —
			// see docs/archive gemini generate-content reference); a string
			// unmarshal of `true` failed the whole request with 400. The
			// legacy gateway-only string shape stays tolerated.
			if isThought, legacyText := geminiThoughtMarker(p.Thought); isThought {
				thoughtText := p.Text
				if thoughtText == "" {
					thoughtText = legacyText
				}
				if thoughtText != "" {
					msg.Content = append(msg.Content, ContentBlock{
						Type:     "thinking",
						Thinking: &ThinkingBlock{Thinking: thoughtText},
					})
				}
				continue
			}

			// Inline media (base64)
			if len(p.InlineData) > 0 && string(p.InlineData) != "null" {
				var id struct {
					MimeType string `json:"mimeType"`
					Data     string `json:"data"`
				}
				if err := json.Unmarshal(p.InlineData, &id); err == nil && id.Data != "" {
					msg.Content = append(msg.Content, geminiMediaBlock(id.MimeType, id.Data))
				} else {
					// 2026-11-11 审计第二轮（批 2）：载荷畸形（unmarshal 失败
					// 或 data 为空）此前静默丢 —— 与未识别 part 的 raw+anomaly
					// 兜底不对齐（已知 part 反而无痕）。
					reportClientShapeFix(ProtocolGeminiGenerate, "contents[].parts[].inlineData", "malformed_part_dropped",
						map[string]any{"reason": geminiMalformedReason(err, id.Data == "")})
				}
				continue
			}

			// File URI reference (Gemini Files API)
			if len(p.FileData) > 0 && string(p.FileData) != "null" {
				var fd struct {
					MimeType string `json:"mimeType"`
					FileURI  string `json:"fileUri"`
				}
				if err := json.Unmarshal(p.FileData, &fd); err == nil && fd.FileURI != "" {
					msg.Content = append(msg.Content, geminiFileURIMediaBlock(fd.MimeType, fd.FileURI))
				} else {
					reportClientShapeFix(ProtocolGeminiGenerate, "contents[].parts[].fileData", "malformed_part_dropped",
						map[string]any{"reason": geminiMalformedReason(err, fd.FileURI == "")})
				}
				continue
			}

			// Function call (assistant tool call)
			if len(p.FunctionCall) > 0 && string(p.FunctionCall) != "null" {
				var fc struct {
					Name string          `json:"name"`
					Args json.RawMessage `json:"args"`
				}
				if err := json.Unmarshal(p.FunctionCall, &fc); err == nil && fc.Name != "" {
					argsStr := "{}"
					if len(fc.Args) > 0 {
						argsStr = string(fc.Args)
					}
					// Gemini does not assign tool_use IDs in the wire format, and parallel
					// functionCall parts of the same Name would otherwise collapse onto a
					// single ID. Disambiguate by the position within this content entry's
					// parts array so parallel calls round-trip with distinct IDs.
					msg.Content = append(msg.Content, ContentBlock{
						Type: "tool_use",
						ToolUse: &ToolUse{
							ID:               fmt.Sprintf("gemini_call_%s_%d", fc.Name, partIdx),
							Name:             fc.Name,
							Input:            fc.Args,
							ThoughtSignature: p.ThoughtSignature,
						},
					})
					_ = argsStr
				} else {
					reportClientShapeFix(ProtocolGeminiGenerate, "contents[].parts[].functionCall", "malformed_part_dropped",
						map[string]any{"reason": geminiMalformedReason(err, fc.Name == "")})
				}
				continue
			}

			// Function response (tool role)
			if len(p.FunctionResponse) > 0 && string(p.FunctionResponse) != "null" {
				var fr struct {
					Name     string          `json:"name"`
					Response json.RawMessage `json:"response"`
				}
				if err := json.Unmarshal(p.FunctionResponse, &fr); err == nil && fr.Name != "" {
					// Mirror the disambiguator used on the function_call side: parallel
					// functionResponse parts of the same Name get the same partIdx
					// disambiguator so the tool_use_id round-trips correctly.
					result := &ToolResult{
						ToolUseID: fmt.Sprintf("gemini_call_%s_%d", fr.Name, partIdx),
						Content: []ContentBlock{
							{Type: "text", Text: string(fr.Response)},
						},
					}
					if fr.Response != nil {
						result.GeminiResponse = append(json.RawMessage(nil), fr.Response...)
					}
					msg.Content = append(msg.Content, ContentBlock{
						Type:       "tool_result",
						ToolResult: result,
					})
				} else {
					reportClientShapeFix(ProtocolGeminiGenerate, "contents[].parts[].functionResponse", "malformed_part_dropped",
						map[string]any{"reason": geminiMalformedReason(err, fr.Name == "")})
				}
				continue
			}

			// Plain text part
			if p.Text != "" {
				msg.Content = append(msg.Content, ContentBlock{
					Type: "text",
					Text: p.Text,
				})
				continue
			}

			// Nothing above claimed this part. Preserve it verbatim so the
			// round-trip does not silently lose it, and report it — an
			// unrepresented part is exactly the shape of "the gateway quietly
			// changed what the model sees".
			if trimmed := bytes.TrimSpace(rawPart); len(trimmed) > 0 && string(trimmed) != "null" && string(trimmed) != "{}" {
				msg.Content = append(msg.Content, ContentBlock{
					Type:       "raw",
					RawContent: string(trimmed),
				})
				ReportParseUnknownField("", ProtocolGeminiGenerate, "contents[].parts", redactRawPart(trimmed))
			}
		}
		out = append(out, msg)
	}

	return out, nil
}

// geminiMediaBlock dispatches an inline_data part into the correct IR block
// (image/audio/video) based on MIME type.
// geminiThoughtMarker decodes the "thought" field of a Gemini part.
// The real wire marker is a boolean ("thought": true marks the part as
// thinking; the text itself rides in "text" — see the archived Gemini
// generate-content reference). Older gateway builds emitted the thinking
// text directly in "thought"; tolerate that legacy string shape too.
// Returns (isThought, legacyText).
func geminiThoughtMarker(raw json.RawMessage) (bool, string) {
	if len(raw) == 0 || string(raw) == "null" {
		return false, ""
	}
	var b bool
	if err := json.Unmarshal(raw, &b); err == nil {
		return b, ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s != "", s
	}
	return false, ""
}

func geminiMediaBlock(mimeType, base64Data string) ContentBlock {
	switch {
	case len(mimeType) >= 5 && mimeType[:5] == "image":
		return ContentBlock{
			Type: "image",
			Image: &ImageSource{
				Type:      "base64",
				MediaType: mimeType,
				Data:      base64Data,
			},
		}
	case len(mimeType) >= 5 && mimeType[:5] == "audio":
		return ContentBlock{
			Type: "audio",
			Audio: &MediaSource{
				Type:      "base64",
				MediaType: mimeType,
				Data:      base64Data,
				Format:    mimeType[6:], // strip "audio/" prefix
			},
		}
	case len(mimeType) >= 5 && mimeType[:5] == "video":
		return ContentBlock{
			Type: "video",
			Video: &MediaSource{
				Type:      "base64",
				MediaType: mimeType,
				Data:      base64Data,
				Format:    mimeType[6:],
			},
		}
	default:
		// Unknown MIME → store as document
		return ContentBlock{
			Type: "document",
			Document: &DocumentBlock{
				MIMEType: mimeType,
				Source: &DocumentSource{
					Type:      "base64",
					MediaType: mimeType,
					Data:      base64Data,
				},
			},
		}
	}
}

// geminiMediaFormat extracts the **subtype** of a media MIME type
// ("audio/mp3" ⇒ "mp3", "audio/mpeg" ⇒ "mpeg").
//
// ★★ 2026-10-27（12h 审计轮）：★ 它存在的唯一理由是**别让子类型在第一跳
// ★★ 就丢**：★ Gemini 的 fileData 只给 mimeType（"audio/mp3"），
// ★★ 而网关转成 OpenAI 线时写的是 `format` 字段 ⇒ ⇒ Format 不带值
// ★★ ⇒ ★★ mimeType 的子类型**当场蒸发** ⇒ ★★ 往返回来只能拼出畸形的
// ★★ `"audio/"` ⇒ ★★ ⇒ Gemini 线上 fileData.mimeType 非法。
// ★★ ⇒ 把子类型单独存进 MediaSource.Format ⇒ 两跳都带得上。
func geminiMediaFormat(mimeType string) string {
	if i := strings.IndexByte(mimeType, '/'); i >= 0 && i+1 < len(mimeType) {
		return mimeType[i+1:]
	}
	return ""
}

// geminiFileURIMediaBlock converts a fileData part into the appropriate IR
// block using file_uri as the source carrier.
func geminiFileURIMediaBlock(mimeType, fileURI string) ContentBlock {
	switch {
	case len(mimeType) >= 5 && mimeType[:5] == "image":
		return ContentBlock{
			Type: "image",
			Image: &ImageSource{
				Type:      "file_uri",
				MediaType: mimeType,
				URL:       fileURI,
			},
		}
	case len(mimeType) >= 5 && mimeType[:5] == "audio":
		return ContentBlock{
			Type: "audio",
			Audio: &MediaSource{
				Type:      "file_uri",
				MediaType: mimeType,
				FileURI:   fileURI,
				// ★★ 2026-10-27（12h 审计轮）：★ **同时**记下格式
				// ★★ （"audio/mp3" ⇒ "mp3"）⇒ ⇒ 理由：★ Gemini→OpenAI 的
				// ★★ 第一跳（serializeOpenAIAudioBlock 的 file_uri 分支）
				// ★★ 只把 `audio.Format` 写进 OpenAI 线的 `format` 字段 ⇒
				// ★★ ★★ Format 空 ⇒ **mimeType 的子类型在第一跳就丢了**
				// ★★ ⇒ ★★ 往返回来时只能拼出 `"audio/"`（**畸形 MIME**）⇒
				// ★★ ⇒ Gemini 线上 fileData.mimeType 非法。
				// ★★ ⇒ 把子类型一并记进 Format ⇒ 两跳都带得上。
				Format: geminiMediaFormat(mimeType),
			},
		}
	case len(mimeType) >= 5 && mimeType[:5] == "video":
		return ContentBlock{
			Type: "video",
			Video: &MediaSource{
				Type:      "file_uri",
				MediaType: mimeType,
				FileURI:   fileURI,
			},
		}
	default:
		return ContentBlock{
			Type: "document",
			Document: &DocumentBlock{
				MIMEType: mimeType,
				Source: &DocumentSource{
					Type:      "url",
					Data:      fileURI,
					MediaType: mimeType,
				},
			},
		}
	}
}

// parseGeminiSystemInstruction converts Gemini's systemInstruction.parts to IR System.
func parseGeminiSystemInstruction(raw json.RawMessage) (*SystemPrompt, error) {
	var si struct {
		Parts []struct {
			Text string `json:"text"`
		} `json:"parts"`
	}
	if err := json.Unmarshal(raw, &si); err != nil {
		return nil, fmt.Errorf("unmarshal systemInstruction: %w", err)
	}
	if len(si.Parts) == 0 {
		return nil, nil
	}
	sys := &SystemPrompt{}
	for _, p := range si.Parts {
		if p.Text != "" {
			sys.Parts = append(sys.Parts, ContentBlock{Type: "text", Text: p.Text})
		}
	}
	return sys, nil
}

// parseGeminiTools converts Gemini `tools[].functionDeclarations[]` to IR Tools.
// Gemini has no `tools[].type:"function"` wrapper — declarations sit directly under tools[].
func parseGeminiTools(raw json.RawMessage) ([]ToolDefinition, error) {
	var toolsArr []struct {
		FunctionDeclarations []struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			Parameters  json.RawMessage `json:"parameters"`
		} `json:"functionDeclarations"`
	}
	if err := json.Unmarshal(raw, &toolsArr); err != nil {
		return nil, fmt.Errorf("unmarshal tools: %w", err)
	}

	out := make([]ToolDefinition, 0)
	for _, t := range toolsArr {
		for _, fd := range t.FunctionDeclarations {
			out = append(out, ToolDefinition{
				Name:        fd.Name,
				Description: fd.Description,
				Parameters:  fd.Parameters,
			})
		}
	}
	return out, nil
}

// parseGeminiToolConfig converts Gemini `toolConfig.functionCallingConfig`
// to IR ToolChoice. Mode mapping:
//   - "AUTO"  → "auto"
//   - "ANY"   → "any" (Anthropic) / "required" (OpenAI)
//   - "NONE"  → "none"
func parseGeminiToolConfig(raw json.RawMessage) (*ToolChoice, error) {
	var tc struct {
		FunctionCallingConfig struct {
			Mode                 string   `json:"mode"`
			AllowedFunctionNames []string `json:"allowedFunctionNames"`
		} `json:"functionCallingConfig"`
	}
	if err := json.Unmarshal(raw, &tc); err != nil {
		return nil, fmt.Errorf("unmarshal toolConfig: %w", err)
	}

	out := &ToolChoice{}
	switch tc.FunctionCallingConfig.Mode {
	case "AUTO":
		out.Type = "auto"
	case "ANY":
		out.Type = "any"
	case "NONE":
		out.Type = "none"
	default:
		out.Type = "auto"
	}

	// If allowedFunctionNames has exactly one entry, force that specific tool.
	if len(tc.FunctionCallingConfig.AllowedFunctionNames) == 1 {
		out.Type = "tool"
		out.Name = tc.FunctionCallingConfig.AllowedFunctionNames[0]
	}

	return out, nil
}

// parseGeminiGenerationConfig populates IR sampling params from Gemini's
// generationConfig block.
func parseGeminiGenerationConfig(raw json.RawMessage, ir *InternalRequest) error {
	var gc struct {
		Temperature      *float64              `json:"temperature,omitempty"`
		TopP             *float64              `json:"topP,omitempty"`
		TopK             *int                  `json:"topK,omitempty"`
		MaxOutputTokens  *int                  `json:"maxOutputTokens,omitempty"`
		StopSequences    []string              `json:"stopSequences,omitempty"`
		ResponseMimeType string                `json:"responseMimeType,omitempty"`
		ResponseSchema   json.RawMessage       `json:"responseSchema,omitempty"`
		CandidateCount   *int                  `json:"candidateCount,omitempty"`
		PresencePenalty  *float64              `json:"presencePenalty,omitempty"`
		FrequencyPenalty *float64              `json:"frequencyPenalty,omitempty"`
		Seed             *int64                `json:"seed,omitempty"`
		ThinkingConfig   *GeminiThinkingConfig `json:"thinkingConfig,omitempty"`
	}
	if err := json.Unmarshal(raw, &gc); err != nil {
		return err
	}

	ir.Temperature = gc.Temperature
	ir.TopP = gc.TopP
	ir.TopK = gc.TopK
	if gc.MaxOutputTokens != nil {
		ir.MaxTokens = *gc.MaxOutputTokens
	}
	if len(gc.StopSequences) > 0 {
		ir.Stop = gc.StopSequences
	}
	if gc.Seed != nil {
		ir.Seed = gc.Seed
	}
	if gc.CandidateCount != nil {
		ir.N = *gc.CandidateCount
	}
	// 2026-09-05 audit A-#3: GenerationConfig declared these fields but the
	// parse struct never read them, so they vanished on the Gemini round trip
	// (same silent-loss shape as the safetySettings fix above).
	ir.PresencePenalty = gc.PresencePenalty
	ir.FrequencyPenalty = gc.FrequencyPenalty

	// Unknown generationConfig subfields must not disappear silently: the
	// top-level whitelist already pulled "generationConfig" out of Extensions,
	// so without this anomaly the only trace was the raw payload.
	knownSubfields := map[string]bool{
		"temperature": true, "topP": true, "topK": true, "maxOutputTokens": true,
		"stopSequences": true, "responseMimeType": true, "responseSchema": true,
		"candidateCount": true, "presencePenalty": true, "frequencyPenalty": true,
		"seed": true, "thinkingConfig": true,
		// Gemini also documents responseLogprobs / logprobs — parsed upstream
		// is not wired yet, but they are known fields, not anomalies.
		"responseLogprobs": true, "logprobs": true,
	}
	var rawSubfields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &rawSubfields); err == nil {
		for key := range rawSubfields {
			if !knownSubfields[key] {
				ReportUnknownField("", ProtocolGeminiGenerate, "generationConfig."+key, nil)
			}
		}
	}

	// Map Gemini responseMimeType/Schema to IR ResponseFormat
	if gc.ResponseMimeType == "application/json" {
		rf := &ResponseFormat{Type: "json_object"}
		if gc.ResponseSchema != nil {
			rf.Schema = gc.ResponseSchema
			rf.Type = "json_schema"
		}
		ir.ResponseFormat = rf
	}

	// Map Gemini thinkingConfig to IR ReasoningConfig.
	//
	// R45（budget=0 反转缺陷修正）：Gemini 的 0 是"关闭推理"哨兵（reasonnorm
	// norm.go renderGemini25 同语义：ModeDisabled → thinkingBudget: 0），-1 是
	// dynamic（模型自行决定）。旧映射把任意非 nil budget 一律标 Type:"enabled"
	// ——R45 的 context 恢复链使该 intent 首次真正到达上游线，budget=0 的
	// 显式关推理请求会被渲染成 adaptive/enabled（语义反转）。0 → disabled；
	// 负值 → enabled 且不携带 budget（各方言渲染为 adaptive/enabled 型开关，
	// -1 数值本身不上 wire）。
	if gc.ThinkingConfig != nil && gc.ThinkingConfig.ThinkingBudget != nil {
		budget := *gc.ThinkingConfig.ThinkingBudget
		switch {
		case budget == 0:
			ir.Reasoning = &ReasoningConfig{Type: "disabled"}
		case budget < 0:
			ir.Reasoning = &ReasoningConfig{Type: "enabled"}
		default:
			ir.Reasoning = &ReasoningConfig{
				Type:         "enabled",
				BudgetTokens: gc.ThinkingConfig.ThinkingBudget,
			}
		}
	}

	return nil
}

// geminiPart is the decoded shape of one Gemini `contents[].parts[]` entry.
// Unknown keys are not an error: R72 keeps the raw bytes alongside this struct
// so a part type we do not model yet survives into ContentBlock.RawContent.
type geminiPart struct {
	Text             string          `json:"text"`
	InlineData       json.RawMessage `json:"inlineData"`
	FileData         json.RawMessage `json:"fileData"`
	FunctionCall     json.RawMessage `json:"functionCall"`
	FunctionResponse json.RawMessage `json:"functionResponse"`
	Thought          json.RawMessage `json:"thought"`
	// ThoughtSignature rides on Gemini 3 functionCall parts; echoed back on
	// the next turn by clients. Preserved on ToolUse.ThoughtSignature.
	ThoughtSignature string `json:"thoughtSignature"`
}
