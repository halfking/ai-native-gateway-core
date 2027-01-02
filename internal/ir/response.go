package ir

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kaixuan/llm-gateway-go/errorsx"
	"github.com/kaixuan/llm-gateway-go/internal/jsoncol"
)

// InternalResponse is the unified intermediate representation for upstream
// responses. Its field set is the superset of OpenAI Chat Completions and
// Anthropic Messages response fields.
//
// Architecture (response direction):
//
//	Upstream Response (Anthropic/OpenAI) → Parse → IR → Serialize → Client Response
//
// Complexity reduced from O(N²) to O(N): adding a new protocol only requires
// one Parser + one Serializer.
type InternalResponse struct {
	ID             string `json:"id"`
	Model          string `json:"model"`
	Created        int64  `json:"created"`         // Unix timestamp (OpenAI style); 0 if not available
	Role           string `json:"role"`            // "assistant" (Anthropic uses top-level role field)
	SourceProtocol string `json:"source_protocol"` // "openai-chat" | "anthropic-messages" — which upstream we parsed

	// Content is the normalized message content. Both OpenAI messages[] and
	// Anthropic content[] are normalized into this structure.
	Content []ResponseContentBlock `json:"content,omitempty"`

	// ToolCalls is the normalized tool call list. OpenAI's message.tool_calls
	// and Anthropic's content[].tool_use are both normalized here.
	ToolCalls []ResponseToolCall `json:"tool_calls,omitempty"`

	// ReasoningContent holds extended thinking (Claude) from OpenAI's
	// reasoning_content or Anthropic's content[].thinking blocks.
	ReasoningContent string `json:"reasoning_content,omitempty"`

	// FinishReason is the unified stop reason.
	// OpenAI: "stop" | "length" | "content_filter" | "tool_calls"
	// Anthropic: "end_turn" | "stop_sequence" | "max_tokens" | "tool_use"
	// We store the OpenAI form; Anthropic values are mapped via mapFinishReason.
	FinishReason string `json:"finish_reason"`

	// StopReason preserves the upstream-native terminal reason for
	// same-protocol pass-through (R69, non-streaming counterpart of the R68
	// streaming fix on parse_gemini_stream.go). mapAnthropicFinishReason /
	// mapGeminiFinishReason collapse lossy values (Anthropic pause_turn →
	// stop, Gemini RECITATION → content_filter), so an Anthropic→Anthropic
	// or Gemini→Gemini round-trip through the IR would otherwise hand the
	// client a generic "end_turn"/"SAFETY". Serializers use it only when
	// SourceProtocol matches the client protocol — never leaked cross-protocol.
	StopReason string `json:"stop_reason,omitempty"`

	// Usage statistics (both protocols have compatible usage fields)
	Usage ResponseUsage `json:"usage"`

	// Extensions carries non-standard top-level fields extracted by the
	// transport layer for lossless round-trip conversion (same semantics as
	// InternalRequest.Extensions).
	Extensions map[string]json.RawMessage `json:"extensions,omitempty"`

	// UnknownBlockTypes lists response content block types the parser does
	// not model (Anthropic "server_tool_use", "web_search_tool_result",
	// "container_upload", future upstream additions). The types are recorded
	// so consumers can distinguish "upstream sent nothing" from "upstream
	// sent content the gateway cannot represent" — 2026-09-12 audit P1:
	// unknown-only responses used to flatten into an empty parse and get
	// misclassified as empty_response, demoting the provider and refusing
	// billing for real upstream work. Deduped, capped at 8.
	UnknownBlockTypes []string `json:"unknown_block_types,omitempty"`

	// Citations carries the source citations the upstream attached to the
	// answer.
	//
	// ★ 2026-10-27（Gemini 转换面补全轮）：厂方文档
	//   （docs/vendor-formats/gemini.md §特殊字段）写明
	//   「`citationMetadata`：Gemini 在响应中提供引用元数据，IR 需要捕获并可在
	//   序列化为 OpenAI 时映射为 annotations」⇒ 而本仓此前**IR 里根本没有承载
	//   它的字段** ⇒ Gemini 上游的引用在解析那一步就被丢掉了。
	//
	// Gemini 的原生形状是 candidates[].citationMetadata.citations[]，
	// 字段名是 `uri`（不是 `url`）⇒ IR 归一为 URL，使 OpenAI 的
	// `url_citation` annotation 形状可以直接产出。
	Citations []ResponseCitation `json:"citations,omitempty"`
}

// ResponseCitation is one source citation attached to a response.
//
// Gemini: candidates[].citationMetadata.citations[] with
// `uri` / `title` / `startIndex` / `endIndex`.
//
// OpenAI: message.annotations[] entries of type "url_citation" carrying
// url_citation{url, title, start_index, end_index} — the serializer maps
// this struct onto that shape.
type ResponseCitation struct {
	URL        string `json:"url,omitempty"`
	Title      string `json:"title,omitempty"`
	StartIndex int    `json:"start_index,omitempty"`
	EndIndex   int    `json:"end_index,omitempty"`
}

// ResponseContentBlock represents a single content element in a response.
// Type values: "text" | "tool_use" | "thinking" | "redacted_thinking"
type ResponseContentBlock struct {
	Type string `json:"type"` // Discriminant

	// type=text
	Text string `json:"text,omitempty"`

	// type=tool_use
	ID    string          `json:"id,omitempty"`
	Name  string          `json:"name,omitempty"`
	Input json.RawMessage `json:"input,omitempty"` // Already-serialized JSON object

	// type=thinking / redacted_thinking
	Thinking string `json:"thinking,omitempty"`

	// Data carries the encrypted payload of type=redacted_thinking blocks
	// (Anthropic wire key "data"). A-#17: without it redacted blocks were
	// dropped on the response parse → serialize round-trip.
	Data string `json:"data,omitempty"`

	// Signature is the Anthropic chain-of-thought verification token
	// returned with thinking blocks. Populated only for type=thinking.
	// PR-2 (2026-06-24): required for opus-4-8 multi-turn round-trip —
	// without it the next turn is rejected with HTTP 400 and the
	// model loses the prior tool_use context.
	Signature string `json:"signature,omitempty"`

	// ThoughtSignature carries Gemini 3's functionCall thoughtSignature
	// (type=tool_use blocks parsed from Gemini). It is emitted back on the
	// Gemini functionCall part so Gemini clients can echo it next turn. It
	// is NOT folded into the tool call ID: real signatures reach several KB
	// (Magpie #2411/#1536) and clients cap or index IDs by length.
	ThoughtSignature string `json:"thought_signature,omitempty"`
}

// ResponseToolCall represents a tool call from the assistant.
type ResponseToolCall struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Arguments is the JSON-stringified tool input. Populated from
	// OpenAI's `tool_calls[].function.arguments` verbatim so non-JSON
	// strings (e.g. provider-specific edge cases) round-trip without
	// reinterpretation. For Anthropic parsed via ParseAnthropicResponse
	// this is the marshalled `tool_use.input` and InputRaw carries the
	// same payload for callers that need the raw bytes.
	Arguments string `json:"arguments"`
	// InputRaw is the raw JSON of the tool input. It is populated by
	// the parser (Anthropic `tool_use.input`, OpenAI
	// `function.arguments` parsed as JSON) and preferred by serializers
	// that want a lossless wire-round-trip. May be empty if the upstream
	// payload could not be parsed as a JSON object.
	InputRaw json.RawMessage `json:"input_raw,omitempty"`
	// ThoughtSignature mirrors ResponseContentBlock.ThoughtSignature for the
	// ToolCalls fallback path (Gemini functionCall signatures).
	ThoughtSignature string `json:"thought_signature,omitempty"`
}

// ResponseUsage holds token usage statistics.
// audit-ir-multimodal (2026-07-13): Extended to support cache tokens,
// reasoning tokens, and multimodal (vision/audio/video) token breakdowns
// for accurate billing across all providers.
type ResponseUsage struct {
	// Basic token counts (always present)
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`

	// Cache tokens (Anthropic, OpenAI with prompt caching)
	// nil = not applicable for this provider/request
	CacheReadTokens  *int `json:"cache_read_tokens,omitempty"`  // Cache hit tokens (billed at reduced rate)
	CacheWriteTokens *int `json:"cache_write_tokens,omitempty"` // Cache creation tokens (billed at premium rate)
	// 缓存写入的 TTL 分档（2026-10-27 缓存监测轮）。厂商映射：Anthropic
	// usage.cache_creation.{ephemeral_5m→Short, ephemeral_1h→Long}；OpenAI
	// usage.cache_write_tokens_details.{ttl_30m→Short, ttl_12h→Long}。只服务
	// 监测面；序列化器不产出这两个键（Anthropic→Anthropic 走原文透传）。
	CacheWriteTTLShort *int `json:"cache_write_ttl_short,omitempty"`
	CacheWriteTTLLong  *int `json:"cache_write_ttl_long,omitempty"`

	// Reasoning tokens (DeepSeek R1, OpenAI reasoning models)
	ReasoningTokens *int `json:"reasoning_tokens,omitempty"`

	// Multimodal token breakdowns (Vision, Audio, Video)
	// Enables separate billing for different modalities
	ImageTokens *int `json:"image_tokens,omitempty"` // Vision input tokens
	AudioTokens *int `json:"audio_tokens,omitempty"` // Audio input/output tokens
	VideoTokens *int `json:"video_tokens,omitempty"` // Video input tokens

	// Provider-specific token counts (e.g., Doubao seed_token_usage)
	ProviderTokens *int `json:"provider_tokens,omitempty"`
}

// ─── Parse ─────────────────────────────────────────────────────────────────

// maxUnknownBlockTypes bounds UnknownBlockTypes; the list is for
// classification and logging, not lossless inventory.
const maxUnknownBlockTypes = 8

// OnlyUnsupportedBlocks reports whether the response carried no content the
// gateway can represent (no text / tool_use / thinking) but DID carry unknown
// content block types. Such a response must not be classified as an empty
// upstream response: the upstream did real billable work, the gateway lacks
// the conversion for what it returned.
func (ir *InternalResponse) OnlyUnsupportedBlocks() bool {
	return len(ir.Content) == 0 && len(ir.ToolCalls) == 0 &&
		ir.ReasoningContent == "" && len(ir.UnknownBlockTypes) > 0
}

// recordUnknownBlockType deduplicates and appends one unsupported block/item
// type name (bounded by maxUnknownBlockTypes). Audit R20 (2026-09-13): this
// is now shared by ALL response parsers (Anthropic, OpenAI chat, Responses,
// Gemini) — previously only ParseAnthropicResponse recorded unknowns, so an
// unknown-only Responses/Gemini payload collapsed into an empty-looking
// parse and could be misclassified as an empty upstream response.
func (ir *InternalResponse) recordUnknownBlockType(typ string) {
	if typ == "" || len(ir.UnknownBlockTypes) >= maxUnknownBlockTypes ||
		slices.Contains(ir.UnknownBlockTypes, typ) {
		return
	}
	ir.UnknownBlockTypes = append(ir.UnknownBlockTypes, typ)
}

// ParseAnthropicResponse parses an Anthropic Messages API response body into IR.
func ParseAnthropicResponse(body []byte) (*InternalResponse, error) {
	if len(body) == 0 {
		return nil, fmt.Errorf("empty response body")
	}
	var src struct {
		ID      string `json:"id"`
		Type    string `json:"type"`
		Role    string `json:"role"`
		Model   string `json:"model"`
		Content []struct {
			Type      string          `json:"type"`
			Text      string          `json:"text"`
			ID        string          `json:"id"`
			Name      string          `json:"name"`
			Input     json.RawMessage `json:"input"`
			Thinking  string          `json:"thinking"`
			Signature string          `json:"signature"`
			Data      string          `json:"data"`
		} `json:"content"`
		StopReason string `json:"stop_reason"`
		// R51 审计 P3：Claude 4.5+ 的 container（code execution 容器）对象
		// 原样保留 —— 响应侧没有结构化 Container 解析，只有请求侧
		// （parse_anthropic.go）；此前它既不在 IR 结构里、又被
		// transformation 的响应标准字段集认作"标准字段"，两端都不认，
		// 被静默丢弃且无扩展兜底。现捕获原文放进 Extensions，由
		// transport 层 restoreExtensions 往返还原。
		Container json.RawMessage `json:"container,omitempty"`
		Usage     struct {
			InputTokens              int `json:"input_tokens"`
			OutputTokens             int `json:"output_tokens"`
			CacheCreationInputTokens int `json:"cache_creation_input_tokens"` // audit-ir-multimodal (2026-07-13)
			CacheReadInputTokens     int `json:"cache_read_input_tokens"`     // audit-ir-multimodal (2026-07-13)
			CacheCreation            struct {
				Ephemeral5mInputTokens int `json:"ephemeral_5m_input_tokens"`
				Ephemeral1hInputTokens int `json:"ephemeral_1h_input_tokens"`
			} `json:"cache_creation"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(body, &src); err != nil {
		return nil, fmt.Errorf("unmarshal anthropic response: %w", err)
	}

	ir := &InternalResponse{
		ID:             src.ID,
		Model:          src.Model,
		Role:           src.Role,
		SourceProtocol: ProtocolAnthropicMessages,
		FinishReason:   mapAnthropicFinishReason(src.StopReason),
		// R69: keep the native value for same-protocol serialization (the
		// mapping above is lossy: pause_turn/model_context_window_exceeded → stop).
		StopReason: src.StopReason,
		Usage: ResponseUsage{
			PromptTokens:     src.Usage.InputTokens,
			CompletionTokens: src.Usage.OutputTokens,
			TotalTokens:      src.Usage.InputTokens + src.Usage.OutputTokens,
		},
	}

	// audit-ir-multimodal (2026-07-13): Extract Anthropic cache tokens
	// Previously these fields were ignored in non-streaming responses,
	// causing billing inaccuracy for Anthropic requests with prompt caching.
	if src.Usage.CacheCreationInputTokens > 0 {
		v := src.Usage.CacheCreationInputTokens
		ir.Usage.CacheWriteTokens = &v
	}
	if src.Usage.CacheReadInputTokens > 0 {
		v := src.Usage.CacheReadInputTokens
		ir.Usage.CacheReadTokens = &v
	}
	// 2026-10-27 缓存监测轮：嵌套 cache_creation 对象（5m/1h 写入分档，平面
	// 字段是两者之和）。只进监测面，不改变任何串行输出。
	if src.Usage.CacheCreation.Ephemeral5mInputTokens > 0 {
		v := src.Usage.CacheCreation.Ephemeral5mInputTokens
		ir.Usage.CacheWriteTTLShort = &v
	}
	if src.Usage.CacheCreation.Ephemeral1hInputTokens > 0 {
		v := src.Usage.CacheCreation.Ephemeral1hInputTokens
		ir.Usage.CacheWriteTTLLong = &v
	}

	// container 原文进 Extensions，走标准扩展往返（见上方字段注释）。
	if len(src.Container) > 0 && string(bytes.TrimSpace(src.Container)) != "null" {
		if ir.Extensions == nil {
			ir.Extensions = make(map[string]json.RawMessage, 1)
		}
		ir.Extensions["container"] = append(json.RawMessage(nil), src.Container...)
	}

	for _, c := range src.Content {
		switch c.Type {
		case "text":
			ir.Content = append(ir.Content, ResponseContentBlock{Type: "text", Text: c.Text})
		case "tool_use":
			ir.Content = append(ir.Content, ResponseContentBlock{
				Type:  "tool_use",
				ID:    c.ID,
				Name:  c.Name,
				Input: c.Input,
			})
			// 2026-07-27: Preserve the raw tool_use.input so downstream
			// serializers (Anthropic→OpenAI) don't lose arguments when
			// the payload is a JSON scalar (string/number/bool) instead
			// of an object. We still expose Arguments for callers that
			// only need the string form.
			arguments := ""
			if len(c.Input) > 0 {
				trimmed := bytes.TrimSpace(c.Input)
				if json.Valid(trimmed) {
					arguments = string(trimmed)
				} else {
					arguments = string(trimmed)
				}
			}
			ir.ToolCalls = append(ir.ToolCalls, ResponseToolCall{
				ID:        c.ID,
				Name:      c.Name,
				Arguments: arguments,
				InputRaw:  append(json.RawMessage(nil), c.Input...),
			})
		case "thinking":
			if c.Thinking != "" {
				// R12 候选4: join with a newline — multiple thinking blocks
				// concatenated without a separator glued texts together
				// ("thought1thought2"); this also matches the semantics the
				// retired hand-written fallback converter used.
				if ir.ReasoningContent != "" {
					ir.ReasoningContent += "\n"
				}
				ir.ReasoningContent += c.Thinking
			}
			// PR-2 (2026-06-24): always append the thinking block, even
			// when Thinking text is empty, so the signature survives
			// the parse → serialize round-trip. Some upstream responses
			// ship a redacted_thinking with only a signature; dropping
			// it here would break the next-turn request.
			ir.Content = append(ir.Content, ResponseContentBlock{
				Type:      "thinking",
				Thinking:  c.Thinking,
				Signature: c.Signature,
			})
		case "redacted_thinking":
			// A-#17 (audit round2): redacted blocks were dropped entirely,
			// so the next-turn thinking chain could 400. Preserve the
			// encrypted payload (fall back to the thinking key).
			payload := c.Data
			if payload == "" {
				payload = c.Thinking
			}
			ir.Content = append(ir.Content, ResponseContentBlock{
				Type: "redacted_thinking",
				Data: payload,
			})
		default:
			// Unknown block type (server_tool_use, web_search_tool_result,
			// container_upload, ...). Fabricating content from it would be
			// semantically unsafe (these blocks carry tool payloads, not
			// text), so record the type and let the empty-response guards
			// attribute the response as unsupported rather than empty.
			ir.recordUnknownBlockType(c.Type)
		}
	}

	return ir, nil
}

// ParseOpenAIResponse parses an OpenAI Chat Completions response body into IR.
func ParseOpenAIResponse(body []byte) (*InternalResponse, error) {
	if len(body) == 0 {
		return nil, fmt.Errorf("empty response body")
	}
	var src struct {
		ID      string `json:"id"`
		Object  string `json:"object"`
		Created int64  `json:"created"`
		Model   string `json:"model"`
		Choices []struct {
			Message struct {
				Role      string `json:"role"`
				Content   any    `json:"content"`
				ToolCalls []struct {
					ID       string `json:"id"`
					Type     string `json:"type"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
				ReasoningContent string `json:"reasoning_content"`
				// Ollama /v1 OpenAI-compat dialect: the same trace is
				// carried under the shorter name `reasoning`. Kept as a
				// RawMessage so an object-valued `reasoning` (Responses
				// style config echo) cannot break the whole parse.
				// See reasoning_alias.go.
				ReasoningAlias json.RawMessage `json:"reasoning"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
			TotalTokens      int `json:"total_tokens"`
			// audit-ir-multimodal (2026-07-13): OpenAI detailed usage fields
			PromptTokensDetails struct {
				CachedTokens int `json:"cached_tokens"`
				AudioTokens  int `json:"audio_tokens"`
				ImageTokens  int `json:"image_tokens"`
				VideoTokens  int `json:"video_tokens"`
			} `json:"prompt_tokens_details"`
			CompletionTokensDetails struct {
				ReasoningTokens int `json:"reasoning_tokens"`
				AudioTokens     int `json:"audio_tokens"`
			} `json:"completion_tokens_details"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(body, &src); err != nil {
		return nil, fmt.Errorf("unmarshal openai response: %w", err)
	}

	ir := &InternalResponse{
		ID:             src.ID,
		Model:          src.Model,
		Created:        src.Created,
		SourceProtocol: ProtocolOpenAIChat,
		Usage: ResponseUsage{
			PromptTokens:     src.Usage.PromptTokens,
			CompletionTokens: src.Usage.CompletionTokens,
			TotalTokens:      src.Usage.TotalTokens,
		},
	}

	// audit-ir-multimodal (2026-07-13): Extract OpenAI detailed usage fields
	// for accurate multimodal billing (vision, audio, video) and cache tokens.
	//
	// ⚠⚠ 2026-10-06 实测：**上面那句「for accurate multimodal billing」是假的。**
	// 这几个字段解析出来之后就**再没有人读过**（除了同文件下面 ProtocolConvert
	// 的协议互转，见 stream.go:823-837），断链发生在第一环：
	//
	//	ir.Usage.{Reasoning,Image,Audio,Video}Tokens
	//	  →（缺）→ audit.StreamCapture：**没有这四个字段**
	//	  →（缺）→ StreamCapture.SummaryAsMap()：只吐 prompt/completion/cache_read/
	//	           cache_write/input/output 六个 key（domains/hooks/audit/audit.go:819）
	//	  →（缺）→ handler.go:6234-6248：从那个 map 里取值的那段**没有这四个 key**
	//	  →（缺）→ telemetry.RequestLogEntry 的同名字段（声明在 client.go:292-296，
	//	           全树无赋值点）→ usage_facts / _request_logs 的对应列
	//
	// 真库读数（2026-10-05，只读）：
	//   - _request_logs 近 30 天 2,101,395 行：image_tokens / audio_tokens /
	//     video_tokens / reasoning_tokens **全部 NULL**（连非 NULL 的 0 都没有）；
	//   - 而 cache_read_tokens 有 38,044 行为正 ⇒ 不是整条链没写，是**只断在这四个**；
	//   - 量具自证：reasoning_tokens 在 deepseek-v4-pro(8,248 次)、
	//     gpt-5.6-terra(6,192 次)、claude-sonnet-5(5,476 次) 这些确定是推理模型的
	//     流量上也全空 ⇒ 是「没被写」，**不是「没有这种流量」**。
	//     ⇒ 所以「近 30 天 0 次多模态请求」这句话**不可验证**，别当结论用。
	//   - usage_facts 那 221 行 provider_tokens 也是 0（恒为 0，不是上游基准），
	//     拿它对拍网关自算值会算出拿 0 当基准的假差值。
	//
	// 同一串 audit 的 e2e 工具（scripts/audit-ir-e2e）**只验到 IR 层就收工**，
	// 它的头注自称「the end-to-end validation for the audit series」——IR 之后
	// 的那一段从未被审。这就是「实现了」与「接线了」在这里是两件事的现场。
	//
	// ★ 要把这条链接上，**先改一处会立刻发作的账**（它现在被「列没数据」挡着）：
	//   domains/stats/event.go:160 的 TotalTokens
	//      —— 2026-10-06 **已修**：原来把 Prompt+Completion+CacheRead+CacheWrite+
	//      Reasoning+Image+Audio+Video 全加起来，而按 OpenAI 口径
	//      prompt_tokens_details.* 是 **prompt_tokens 的细分**、
	//      completion_tokens_details.reasoning_tokens 是 completion 的细分
	//      ⇒ 那样相加是重复计。成本公式 calcCostWithConvention 也是同一口径
	//      （把 cache_read 当 prompt 的子集：先按原价减再按缓存价入账）。
	//      现在口径是 prompt+completion，与 _request_logs（1,492,562 行实测全部
	//      相等）一致；判据与变异验证见 domains/stats/total_tokens_semantics_test.go。
	//
	// ⚠ 关于「成本少计」：**我一度在这里断言 image/audio/video 都会少计费，
	// 那个说法是错的，已撤回。** 逐模态核对观察源（models.dev）的 cost 键
	// 全表（只有 cache_read / cache_write / context_over_200k / input /
	// input_audio / output / output_audio / reasoning / tiers）之后：
	//   · image —— **没有** input_image 键 ⇒ 按输入文本价计，而它的 token
	//     **已经含在** prompt_tokens 里 ⇒ promptCount*priceIn 已经计过了。
	//   · reasoning —— reasoning 价 == output 价（deepseek 0.6/0.6、
	//     v4-pro 1.98/1.98）⇒ 按输出价，已含在 completion_tokens ⇒ 已计过。
	//   · video —— 源里无独立价 ⇒ 按文本价，与源一致。
	//   · **audio —— 真的少计**：input_audio 是 input 的 2–3.3×
	//     （gemini-2.5-flash 0.3→1.0、gemini-3-flash 0.5→1.0），
	//     output_audio 中位 9.1×（18 个 provider/model 对；221 个对带 input_audio）。
	//     CostPriceInput 没有音频价字段 ⇒ 音频按**文本价**计 ⇒ 少 2–10×。
	//
	// ★ 但 audio 少计**不构成接线的前置条件**，这是与上一版注释的关键差别：
	// 音频 token 无论列接不接，都**已经**在 prompt_tokens 里按文本价计过了。
	// ⇒ 那是**定价模型缺字段**的既存限制（要修得加价列 = schema 决策），
	//   不是「把这条链接上」会引入的新错误。接上这条链只是让音频用量**可见**，
	//   不会改变计费结果。
	//
	// ⇒ 结论：接上这条链现在**没有账务前置条件**。剩下的代价只是它会让
	// 「音频按文本价计」这个既存偏差第一次变得可量化。
	if src.Usage.PromptTokensDetails.CachedTokens > 0 {
		v := src.Usage.PromptTokensDetails.CachedTokens
		ir.Usage.CacheReadTokens = &v
	}
	if src.Usage.PromptTokensDetails.ImageTokens > 0 {
		v := src.Usage.PromptTokensDetails.ImageTokens
		ir.Usage.ImageTokens = &v
	}
	if src.Usage.PromptTokensDetails.AudioTokens > 0 {
		v := src.Usage.PromptTokensDetails.AudioTokens
		ir.Usage.AudioTokens = &v
	}
	if src.Usage.PromptTokensDetails.VideoTokens > 0 {
		v := src.Usage.PromptTokensDetails.VideoTokens
		ir.Usage.VideoTokens = &v
	}
	if src.Usage.CompletionTokensDetails.ReasoningTokens > 0 {
		v := src.Usage.CompletionTokensDetails.ReasoningTokens
		ir.Usage.ReasoningTokens = &v
	}
	if src.Usage.CompletionTokensDetails.AudioTokens > 0 {
		// Audio output tokens (GPT-4o Audio)
		v := src.Usage.CompletionTokensDetails.AudioTokens
		if ir.Usage.AudioTokens == nil {
			ir.Usage.AudioTokens = &v
		} else {
			// Sum input + output audio tokens
			total := *ir.Usage.AudioTokens + v
			ir.Usage.AudioTokens = &total
		}
	}

	if len(src.Choices) > 0 {
		choice := src.Choices[0]
		ir.Role = choice.Message.Role
		ir.FinishReason = choice.FinishReason

		// 2026-08-28 P1-GLM-2: Zhipu GLM uses finish_reason as an error
		// channel (network_error/sensitive/model_context_window_exceeded).
		// Streaming path already detects these (ae1ecaedf); add detection
		// to non-stream path so HTTP 200 responses with these finish_reason
		// values are classified as errors rather than silently succeeding.
		// Wave4-D3 (2026-09-22): detection moved to the single errorsx
		// vendor-channel table (misspelling tolerance included); the
		// canonical GLM values keep their historical diagnostic messages.
		if kind, ok := errorsx.FinishReasonVendorFailureKind(choice.FinishReason); ok {
			msg := "GLM finish_reason error channel: " + choice.FinishReason
			switch choice.FinishReason {
			case "network_error":
				msg = "GLM network_error"
			case "sensitive":
				msg = "GLM content filter: sensitive"
			case "model_context_window_exceeded":
				msg = "GLM context window exceeded"
			}
			return nil, &ParseError{
				Kind:    kind,
				Message: msg,
			}
		}

		if choice.Message.ReasoningContent != "" {
			ir.ReasoningContent = choice.Message.ReasoningContent
		} else if alias := reasoningAliasString(choice.Message.ReasoningAlias); alias != "" {
			// Ollama /v1 dialect: `reasoning` instead of `reasoning_content`.
			ir.ReasoningContent = alias
		}

		// Parse content
		switch c := choice.Message.Content.(type) {
		case string:
			if c != "" {
				ir.Content = append(ir.Content, ResponseContentBlock{Type: "text", Text: c})
			}
		case []any:
			for _, item := range c {
				if m, ok := item.(map[string]any); ok {
					ir.Content = append(ir.Content, parseOpenAIResponseContentBlock(ir, m))
				}
			}
		}

		// Tool calls
		for _, tc := range choice.Message.ToolCalls {
			// 2026-07-27: Preserve the raw arguments payload as JSON
			// when possible so downstream OpenAI/Anthropic serializers
			// emit byte-equivalent arguments instead of an empty string
			// for non-object inputs.
			rawArgs := json.RawMessage(nil)
			if tc.Function.Arguments != "" {
				if json.Valid([]byte(tc.Function.Arguments)) {
					rawArgs = json.RawMessage(tc.Function.Arguments)
				} else {
					// Some upstreams wrap arguments in a literal that
					// isn't valid JSON (e.g. an unquoted string). Keep
					// the original bytes so we don't lose data.
					rawArgs = json.RawMessage(tc.Function.Arguments)
				}
			}
			ir.ToolCalls = append(ir.ToolCalls, ResponseToolCall{
				ID:        tc.ID,
				Name:      tc.Function.Name,
				Arguments: tc.Function.Arguments,
				InputRaw:  rawArgs,
			})
		}
	}

	return ir, nil
}

// parseOpenAIResponseContentBlock parses a single OpenAI-compatible content
// block into IR format. Qwen/DashScope use {"text":"..."} without the
// OpenAI Responses API's type:"text" discriminator. Unsupported payload
// types (image_url, input_audio, ...) keep their type name on the block but
// drop the payload — recordUnknownBlockType makes that loss visible to the
// empty-response guards.
func parseOpenAIResponseContentBlock(ir *InternalResponse, m map[string]any) ResponseContentBlock {
	typ, _ := m["type"].(string)
	switch typ {
	case "text":
		text, _ := m["text"].(string)
		return ResponseContentBlock{Type: "text", Text: text}
	case "tool_use":
		id, _ := m["id"].(string)
		name, _ := m["name"].(string)
		inputRaw, _ := json.Marshal(m["input"])
		// R34 (2026-09-17 audit): content-array tool calls on openai-
		// compatible upstreams (Qwen/DashScope style) never populate the
		// message-level tool_calls field, so serializers that emit tools
		// only from ir.ToolCalls (openai chat, responses) dropped them
		// entirely. Register on both surfaces; serializers dedup by ID.
		ir.ToolCalls = append(ir.ToolCalls, ResponseToolCall{
			ID:        id,
			Name:      name,
			Arguments: string(inputRaw),
			InputRaw:  inputRaw,
		})
		return ResponseContentBlock{Type: "tool_use", ID: id, Name: name, Input: inputRaw}
	case "refusal":
		// R21 (2026-09-13, closes R16 P2-1): the refusal TEXT used to be
		// dropped here — a refusal-only response collapsed to an empty-shell
		// block with no semantics, which downstream guards could mis-count as
		// an empty-but-successful turn. Preserve the text like a text block.
		text, _ := m["refusal"].(string)
		return ResponseContentBlock{Type: "refusal", Text: text}
	case "":
		if text, ok := m["text"].(string); ok {
			return ResponseContentBlock{Type: "text", Text: text}
		}
	default:
		ir.recordUnknownBlockType(typ)
	}
	return ResponseContentBlock{Type: typ}
}

// ─── Serialize ──────────────────────────────────────────────────────────────

// SerializeOpenAIResponse serializes an InternalResponse into an OpenAI
// Chat Completions response body. Used for Q3 (openai client ← anthropic upstream).
func SerializeOpenAIResponse(ir *InternalResponse, clientModel string) ([]byte, error) {
	if ir == nil {
		return nil, fmt.Errorf("response is nil")
	}

	model := ir.Model
	if clientModel != "" {
		model = clientModel
	}

	// Build message content
	messageContent := buildOpenAIResponseContent(ir)

	msg := map[string]any{"role": ir.Role}
	if messageContent != nil {
		msg["content"] = messageContent
	}
	if ir.ReasoningContent != "" {
		msg["reasoning_content"] = ir.ReasoningContent
	}
	// ★ 2026-10-27（Gemini 转换面补全轮）：把 IR 捕获的引用元数据映射成
	// OpenAI 的 `annotations`（厂方文档要求的映射方向：
	// docs/vendor-formats/gemini.md §特殊字段「可在序列化为 OpenAI 时映射为
	// annotations」）。
	// ★ 只在【有引用】时发这个键 ⇒ 没有引用的普通响应逐字不变（不新增
	// 一个空数组字段，避免无谓地改变既有客户端看到的报文）。
	if annotations := buildOpenAIAnnotations(ir.Citations); len(annotations) > 0 {
		msg["annotations"] = annotations
	}

	// Tool calls
	var toolCalls []map[string]any
	// audit #11: count the calls the unified empty-name rejection drops so an
	// all-nameless tool_calls turn can be downgraded below instead of
	// serializing as a tool-call turn with zero calls.
	droppedNameless := 0
	for _, tc := range ir.ToolCalls {
		// Unified empty-name rejection (2026-09-13): a complete-call wire
		// format (chat.completions tool_calls entry) requires id and
		// function.name. Emitting an empty name produces an SDK-side
		// validation error; the Gemini serializer already had this guard.
		if tc.Name == "" {
			droppedNameless++
			continue
		}
		// 2026-07-27: Prefer the preserved raw JSON payload. Fall back to
		// the legacy string form when the parser couldn't produce valid
		// JSON (e.g. non-object tool inputs).
		arguments := tc.Arguments
		if len(tc.InputRaw) > 0 && json.Valid(tc.InputRaw) {
			arguments = string(tc.InputRaw)
		}
		toolCalls = append(toolCalls, map[string]any{
			"id":   tc.ID,
			"type": "function",
			"function": map[string]any{
				"name":      tc.Name,
				"arguments": arguments,
			},
		})
	}
	if len(toolCalls) > 0 {
		msg["tool_calls"] = toolCalls
	}

	created := ir.Created
	if created == 0 {
		created = time.Now().Unix()
	}

	finishReason := ToolCallFinishReason(ir.FinishReason, len(toolCalls) > 0)
	if finishReason == "" {
		finishReason = "stop"
	}
	// audit #11: a tool_calls finish whose calls were ALL dropped by the
	// nameless guard would hand the client a tool-call turn with an empty
	// tool_calls array — a protocol breach. Degrade to a plain "stop" so the
	// client sees a (degenerate but legal) message turn.
	if droppedNameless > 0 && len(toolCalls) == 0 && finishReason == "tool_calls" {
		finishReason = "stop"
	}

	out := map[string]any{
		"id":      ir.ID,
		"object":  "chat.completion",
		"created": created,
		"model":   model,
		"choices": []map[string]any{{
			"index":         0,
			"message":       msg,
			"finish_reason": finishReason,
		}},
		"usage": buildOpenAIUsageObject(&ir.Usage),
	}

	return json.Marshal(out)
}

// buildOpenAIResponseContent builds the OpenAI response content from IR.
// buildOpenAIAnnotations maps IR citations onto OpenAI's `annotations`
// shape (type "url_citation").
//
// ★ OpenAI's shape:
//
//	{"type": "url_citation",
//	 "url_citation": {"url": "...", "title": "...", "start_index": 0, "end_index": 100}}
//
// ★ The index fields are omitted when zero — OpenAI's `start_index` is
//
//	optional, and emitting a hard 0 would claim "the citation starts at
//	offset 0" when the upstream never said so (Gemini omits them when it
//	has no span information).
func buildOpenAIAnnotations(citations []ResponseCitation) []map[string]any {
	if len(citations) == 0 {
		return nil
	}
	out := make([]map[string]any, 0, len(citations))
	for _, c := range citations {
		if strings.TrimSpace(c.URL) == "" {
			continue
		}
		urlCitation := map[string]any{"url": c.URL}
		if c.Title != "" {
			urlCitation["title"] = c.Title
		}
		if c.StartIndex != 0 {
			urlCitation["start_index"] = c.StartIndex
		}
		if c.EndIndex != 0 {
			urlCitation["end_index"] = c.EndIndex
		}
		out = append(out, map[string]any{
			"type":         "url_citation",
			"url_citation": urlCitation,
		})
	}
	return out
}

// buildGeminiCitationMetadata maps IR citations onto Gemini's native
// `citationMetadata` shape.
//
// ★ Gemini's shape:
//
//	{"citations": [{"startIndex": 0, "endIndex": 100, "uri": "...", "title": "..."}]}
//
// ★ The index fields are omitted when zero — Gemini omits them when it has
//
//	no span information, and inventing a 0 would claim "the citation starts
//	at offset 0".
func buildGeminiCitationMetadata(citations []ResponseCitation) map[string]any {
	if len(citations) == 0 {
		return nil
	}
	items := make([]map[string]any, 0, len(citations))
	for _, c := range citations {
		if strings.TrimSpace(c.URL) == "" {
			continue
		}
		item := map[string]any{"uri": c.URL}
		if c.Title != "" {
			item["title"] = c.Title
		}
		if c.StartIndex != 0 {
			item["startIndex"] = c.StartIndex
		}
		if c.EndIndex != 0 {
			item["endIndex"] = c.EndIndex
		}
		items = append(items, item)
	}
	if len(items) == 0 {
		return nil
	}
	return map[string]any{"citations": items}
}

func buildOpenAIResponseContent(ir *InternalResponse) any {
	if len(ir.Content) == 0 && len(ir.ToolCalls) == 0 {
		return nil
	}
	if len(ir.Content) == 1 && ir.Content[0].Type == "text" && len(ir.ToolCalls) == 0 {
		return ir.Content[0].Text
	}

	blocks := make([]map[string]any, 0, len(ir.Content))
	for _, c := range ir.Content {
		switch c.Type {
		case "text":
			blocks = append(blocks, map[string]any{"type": "text", "text": c.Text})
		case "refusal":
			// R30 (2026-09-16, closes IR-audit P1-1): refusal blocks are
			// preserved at parse time (R21) but every serializer dropped
			// them — a refusal-only response collapsed to `content: []`,
			// an empty-shell success. OpenAI chat has no refusal content
			// part; emit the refusal text as a plain text part so the
			// client sees the model's refusal instead of silence.
			blocks = append(blocks, map[string]any{"type": "text", "text": c.Text})
		case "tool_use":
			// 审计 R8 P2：OpenAI chat 客户端的工具调用唯一规范形态是
			// tool_calls 数组（下方已发射，带完整 input）。content 数组里
			// 的 tool_use 块（且无 input 字段）是 Anthropic 形态的残留，
			// 严格 SDK 校验会拒绝——不再重复发射。
		}
	}

	// Add tool_use blocks for tool calls that aren't already in content
	existingIDs := make(map[string]bool)
	for _, c := range ir.Content {
		if c.Type == "tool_use" {
			existingIDs[c.ID] = true
		}
	}
	for _, tc := range ir.ToolCalls {
		// Unified empty-name rejection: same invariant as the OpenAI
		// serializer — a terminal tool_use block without a name violates
		// the Anthropic wire format.
		if tc.Name == "" {
			continue
		}
		if !existingIDs[tc.ID] {
			blocks = append(blocks, map[string]any{
				"type": "tool_use",
				"id":   tc.ID,
				"name": tc.Name,
			})
		}
	}

	return blocks
}

// buildOpenAIUsageObject builds OpenAI usage object with detailed token breakdowns.
// audit-ir-multimodal (2026-07-13): Supports cache tokens, reasoning tokens,
// and multimodal token fields (image, audio, video) for accurate billing.
func buildOpenAIUsageObject(usage *ResponseUsage) map[string]any {
	usageObj := map[string]any{
		"prompt_tokens":     usage.PromptTokens,
		"completion_tokens": usage.CompletionTokens,
		"total_tokens":      usage.TotalTokens,
	}

	// prompt_tokens_details (cache, multimodal input)
	promptDetails := make(map[string]any)
	if usage.CacheReadTokens != nil && *usage.CacheReadTokens > 0 {
		promptDetails["cached_tokens"] = *usage.CacheReadTokens
	}
	if usage.ImageTokens != nil && *usage.ImageTokens > 0 {
		promptDetails["image_tokens"] = *usage.ImageTokens
	}
	if usage.AudioTokens != nil && *usage.AudioTokens > 0 {
		promptDetails["audio_tokens"] = *usage.AudioTokens
	}
	if usage.VideoTokens != nil && *usage.VideoTokens > 0 {
		promptDetails["video_tokens"] = *usage.VideoTokens
	}
	if len(promptDetails) > 0 {
		usageObj["prompt_tokens_details"] = promptDetails
	}

	// completion_tokens_details (reasoning, audio output)
	completionDetails := make(map[string]any)
	if usage.ReasoningTokens != nil && *usage.ReasoningTokens > 0 {
		completionDetails["reasoning_tokens"] = *usage.ReasoningTokens
	}
	if len(completionDetails) > 0 {
		usageObj["completion_tokens_details"] = completionDetails
	}

	return usageObj
}

// SerializeAnthropicResponse serializes an InternalResponse into an Anthropic
// Messages API response body. Used for Q2 (anthropic client ← openai upstream).
func SerializeAnthropicResponse(ir *InternalResponse, clientModel string) ([]byte, error) {
	if ir == nil {
		return nil, fmt.Errorf("response is nil")
	}

	model := ir.Model
	if clientModel != "" {
		model = clientModel
	}

	// Build content blocks
	content := buildAnthropicResponseContent(ir)

	// Build stop_reason (Anthropic form). R69: same-protocol native
	// passthrough first — the FinishReason mapping is lossy (pause_turn →
	// stop → end_turn), so an Anthropic→Anthropic round-trip must hand back
	// the upstream's own stop_reason. Cross-protocol (SourceProtocol !=
	// anthropic) the native value is never leaked: Anthropic clients reject
	// foreign vocabularies, same guard as SerializeGemini's R68 fix.
	stopReason := mapFinishReasonToAnthropic(ir.FinishReason)
	if ir.SourceProtocol == ProtocolAnthropicMessages && ir.StopReason != "" {
		stopReason = ir.StopReason
	}
	// audit #11: mirror of the OpenAI serializer guard. buildAnthropicResponseContent
	// drops nameless tool calls (unified empty-name rejection); when that drop
	// empties an otherwise tool_calls turn, stop_reason=tool_use would make
	// Anthropic clients wait for tool results that can never arrive. Degrade
	// to end_turn.
	droppedNameless, emitted := 0, 0
	for _, tc := range ir.ToolCalls {
		if tc.Name == "" {
			droppedNameless++
		} else {
			emitted++
		}
	}
	if droppedNameless > 0 && emitted == 0 && ir.FinishReason == "tool_calls" {
		stopReason = mapFinishReasonToAnthropic("stop")
	}
	if emitted > 0 && ToolCallFinishReason(ir.FinishReason, true) == "tool_calls" &&
		(stopReason == "" || stopReason == "end_turn") {
		stopReason = "tool_use"
	}

	out := map[string]any{
		"id":            ir.ID,
		"type":          "message",
		"role":          ir.Role,
		"model":         model,
		"content":       content,
		"stop_reason":   stopReason,
		"stop_sequence": nil,
		"usage":         buildAnthropicUsageObject(&ir.Usage),
	}

	return json.Marshal(out)
}

// buildAnthropicUsageObject builds Anthropic usage object with cache token details.
// audit-ir-multimodal (2026-07-13): Exports cache_creation_input_tokens and
// cache_read_input_tokens for accurate Anthropic prompt caching billing.
func buildAnthropicUsageObject(usage *ResponseUsage) map[string]any {
	usageObj := map[string]any{
		"input_tokens":  usage.PromptTokens,
		"output_tokens": usage.CompletionTokens,
	}

	// Anthropic cache token fields
	if usage.CacheWriteTokens != nil && *usage.CacheWriteTokens > 0 {
		usageObj["cache_creation_input_tokens"] = *usage.CacheWriteTokens
	}
	if usage.CacheReadTokens != nil && *usage.CacheReadTokens > 0 {
		usageObj["cache_read_input_tokens"] = *usage.CacheReadTokens
	}

	return usageObj
}

// buildAnthropicResponseContent builds Anthropic content blocks from IR.
func buildAnthropicResponseContent(ir *InternalResponse) []map[string]any {
	content := make([]map[string]any, 0)

	// F7 (2026-11-10 · 属主裁决「恢复 Anthropic 腿的 reasoning trace 转发」):
	// OpenAI 系上游（DeepSeek-R1 / GLM-Z1 / QwQ …）把思考链放在
	// `choices[].message.reasoning_content`，而 ParseOpenAIResponse 只把它
	// 存进 ir.ReasoningContent、**不**建 "thinking" 内容块（Anthropic 原生
	// 上游那条路才建）。⇒ Anthropic 客户端只读 "thinking" 块 ⇒ 此前整条 trace
	// 在 Anthropic 腿被静默丢弃。
	//
	// 线形态：{"type":"thinking","thinking":"<trace>"}，且**排在内容数组最前**
	// （Anthropic 要求 thinking 块先于 text / tool_use）。
	// `signature` 字段在没有时**不写**（IR 把签名挂在内容块上，不在
	// ReasoningContent 上 ⇒ 无块的 trace 没有签名可转；写空签名会被
	// Anthropic API 拒）。
	//
	// 去重：ir.Content 里已经有 "thinking" 块时以那块为准（它同时带文本和
	// 签名）⇒ 不再补第二块（否则 trace 双写；Anthropic→Anthropic 原样透传
	// 也因此保持逐字不变）。
	if ir.ReasoningContent != "" && !hasAnthropicThinkingBlock(ir.Content) {
		content = append(content, map[string]any{
			"type":     "thinking",
			"thinking": ir.ReasoningContent,
		})
	}

	for _, c := range ir.Content {
		switch c.Type {
		case "text":
			content = append(content, map[string]any{"type": "text", "text": c.Text})
		case "refusal":
			// R30 (2026-09-16, closes IR-audit P1-1): same serializer-side
			// refusal drop as the OpenAI builder — Anthropic Messages has no
			// refusal block type, so surface the text verbatim.
			content = append(content, map[string]any{"type": "text", "text": c.Text})
		case "tool_use":
			var input any
			if c.Input != nil {
				// 0458 §1.3 压缩域/会话缓存域收口（2026-10-01）：失败时保
				// 持与旧路径相同的 wire 结果（input=null）并留 Warn——旧
				// `_ =` 会把半填充对象静默发上 Anthropic 线。Gemini 构建器
				// （response.go tool_use→functionCall）与 Anthropic 块序列化
				// （serialize_anthropic.go）对同一 Input 各有显式兜底，本点
				// 是三处中唯一无痕迹的。
				jsoncol.Decode("ir.buildAnthropicResponseContent/tool_use.input", c.Input, &input)
			}
			content = append(content, map[string]any{
				"type":  "tool_use",
				"id":    c.ID,
				"name":  c.Name,
				"input": input,
			})
		case "thinking":
			thinking := map[string]any{
				"type":     "thinking",
				"thinking": c.Thinking,
			}
			// PR-2 (2026-06-24): emit signature on serialize so the
			// next Anthropic turn can verify the chain-of-thought.
			// Anthropic rejects requests missing the field.
			if c.Signature != "" {
				thinking["signature"] = c.Signature
			}
			content = append(content, thinking)
		case "redacted_thinking":
			content = append(content, map[string]any{
				"type": "redacted_thinking",
				"data": c.Data,
			})
		}
	}

	// Add tool_use blocks for tool calls not already in content
	existingIDs := make(map[string]bool)
	for _, c := range ir.Content {
		if c.Type == "tool_use" {
			existingIDs[c.ID] = true
		}
	}
	for _, tc := range ir.ToolCalls {
		// Unified empty-name rejection: same invariant as the OpenAI
		// serializer — this is the full-JSON Anthropic path.
		if tc.Name == "" {
			continue
		}
		if existingIDs[tc.ID] {
			continue
		}
		// 2026-07-27: Use the preserved raw JSON input when available so
		// non-object payloads (string/number/bool) round-trip instead of
		// being silently replaced with an empty object.
		var input any = map[string]any{}
		if len(tc.InputRaw) > 0 && json.Valid(tc.InputRaw) {
			if err := json.Unmarshal(tc.InputRaw, &input); err != nil {
				input = string(tc.InputRaw)
			}
		} else if tc.Arguments != "" {
			if err := json.Unmarshal([]byte(tc.Arguments), &input); err != nil {
				input = tc.Arguments
			}
		}
		content = append(content, map[string]any{
			"type":  "tool_use",
			"id":    tc.ID,
			"name":  tc.Name,
			"input": input,
		})
	}

	if len(content) == 0 {
		content = append(content, map[string]any{"type": "text", "text": ""})
	}
	return content
}

// hasAnthropicThinkingBlock reports whether the IR content already carries
// an Anthropic "thinking" block.
//
// F7 (2026-11-10): the Anthropic response serializer uses it to decide
// whether ir.ReasoningContent still needs to be forwarded as a `thinking`
// block. A block already in the content wins — it carries the text AND the
// signature, so adding a second one would duplicate the trace.
func hasAnthropicThinkingBlock(content []ResponseContentBlock) bool {
	for _, c := range content {
		if c.Type == "thinking" {
			return true
		}
	}
	return false
}

// SerializeResponsesResponse serializes an InternalResponse into a complete
// OpenAI Responses API response body (non-stream). Used for /v1/responses
// when upstream is OpenAI Chat Completions or Anthropic Messages.
//
// The Responses API wraps message content in an `output[]` array whose
// items are typed (`message` | `function_call` | `reasoning`). Reasoning
// content is emitted as a separate `reasoning` item ahead of any text or
// tool-call items so SDK clients can render the thinking trace distinctly.
//
// ID strategy:
//   - response.id  ← ir.ID when set, else "resp_" + short hash of model+time
//   - message.id   ← "msg_" + short hash derived from respID
//   - function_call.id ← "{msgID}_fc_{index}"
//
// Phase E (2026-07-01): adds the Responses API slot to the IR response
// serializer matrix (alongside SerializeOpenAIResponse /
// SerializeAnthropicResponse), so adding the protocol stays O(N) — one
// new serializer, no handler rewrite.
func SerializeResponsesResponse(ir *InternalResponse, clientModel string) ([]byte, error) {
	if ir == nil {
		return nil, fmt.Errorf("response is nil")
	}

	model := ir.Model
	if clientModel != "" {
		model = clientModel
	}

	respID := ir.ID
	if respID == "" {
		respID = "resp_" + shortIDFromSeed(model+":"+time.Now().Format(time.RFC3339Nano))
	}
	msgID := "msg_" + shortIDFromSeed(respID)

	created := ir.Created
	if created == 0 {
		created = time.Now().Unix()
	}

	status := mapFinishReasonToResponsesStatus(ir.FinishReason)

	// audit #11 (Responses-side nameless downgrade): an all-nameless tool_calls
	// turn drops every function_call item below; a status=completed envelope
	// with an empty output array would be a false success (the upstream did
	// emit suppressed content). Degrade to incomplete, mirroring the streaming
	// degenerate-stream guard in responsesScaffold.writeFinalEvents.
	droppedNameless, emitted := 0, 0
	for _, tc := range ir.ToolCalls {
		if tc.Name == "" {
			droppedNameless++
		} else {
			emitted++
		}
	}
	if droppedNameless > 0 && emitted == 0 && ir.FinishReason == "tool_calls" {
		status = "incomplete"
	}

	output := buildResponsesResponseOutput(ir, msgID, status)

	resp := map[string]any{
		"id":         respID,
		"object":     "response",
		"created_at": created,
		"model":      model,
		"status":     status,
		"output":     output,
	}
	// 2026-10-27 缓存标准对齐轮：Responses usage 的缓存命中走
	// input_tokens_details（chat 侧走 prompt_tokens_details，见
	// buildOpenAIUsageObject）。此前 IR 重建的 Responses 响应体整段丢掉
	// cached_tokens，Codex 类客户端读不到命中数。无值不发键，与 chat 侧
	// 同一纪律。
	inputDetails := map[string]any{}
	if ir.Usage.CacheReadTokens != nil && *ir.Usage.CacheReadTokens > 0 {
		inputDetails["cached_tokens"] = *ir.Usage.CacheReadTokens
	}
	if ir.Usage.CacheWriteTokens != nil && *ir.Usage.CacheWriteTokens > 0 {
		inputDetails["cache_write_tokens"] = *ir.Usage.CacheWriteTokens
	}
	usageObj := map[string]any{
		"input_tokens":  ir.Usage.PromptTokens,
		"output_tokens": ir.Usage.CompletionTokens,
		"total_tokens":  ir.Usage.TotalTokens,
	}
	if len(inputDetails) > 0 {
		usageObj["input_tokens_details"] = inputDetails
	}
	resp["usage"] = usageObj
	// audit #11: a status=incomplete envelope without incomplete_details is a
	// protocol gap — Responses SDK clients contract on the reason. Map the
	// finish reason to the Responses API reason vocabulary; omit the field
	// when the finish reason carries no explicit incomplete cause.
	if status == "incomplete" {
		if reason := MapFinishReasonToResponsesIncompleteReason(ir.FinishReason); reason != "" {
			resp["incomplete_details"] = map[string]any{"reason": reason}
		}
	}

	return json.Marshal(resp)
}

// MapFinishReasonToResponsesIncompleteReason maps a unified (OpenAI-form)
// finish reason to the Responses API incomplete_details.reason value
// (audit #11). It is the inverse of the parse-side mapping in
// response_protocols.go:mapResponsesStatus, so reason → finish → reason
// round-trips. Returns "" when the finish reason carries no explicit
// incomplete cause; callers omit the incomplete_details field then.
func MapFinishReasonToResponsesIncompleteReason(reason string) string {
	switch reason {
	case "length", "max_tokens":
		return "max_output_tokens"
	case "content_filter", "refusal":
		return "content_filter"
	default:
		return ""
	}
}

// buildResponsesResponseOutput assembles the Responses API `output[]` array
// from IR. Ordering mirrors what domains/streaming/responses.go previously
// hand-wrote: reasoning first (if any), then a message item (also emitted
// alongside tool calls when the model narrates), else one function_call per tool call.
func buildResponsesResponseOutput(ir *InternalResponse, msgID, status string) []map[string]any {
	output := make([]map[string]any, 0, 2)

	if ir.ReasoningContent != "" {
		output = append(output, map[string]any{
			"type": "reasoning",
			"id":   msgID + "_reasoning",
			"summary": []map[string]any{{
				"type": "summary_text",
				"text": ir.ReasoningContent,
			}},
		})
	}

	// Aggregate text content from IR.Content blocks (type=text). Refusal
	// blocks (R30, closes IR-audit P1-1) join the same text stream so a
	// refusal-only response still reaches Responses clients as output_text
	// instead of an empty message.
	textContent := ""
	for _, c := range ir.Content {
		if c.Type == "text" || c.Type == "refusal" {
			textContent += c.Text
		}
	}

	if len(ir.ToolCalls) > 0 {
		// 2026-09-08 audit: a response that speaks BEFORE calling tools
		// ("让我先看一下…") used to lose its prose entirely here — the early
		// return only emitted function_call items and textContent became a
		// dead variable. Responses clients contract on the accompanying
		// message item for the assistant's narration, so emit it first.
		if textContent != "" {
			output = append(output, map[string]any{
				"type":   "message",
				"id":     msgID,
				"status": status,
				"role":   "assistant",
				"content": []map[string]any{{
					"type":        "output_text",
					"text":        textContent,
					"annotations": []any{},
				}},
			})
		}
		for index, tc := range ir.ToolCalls {
			// Unified empty-name rejection: a function_call output item
			// without a name is not a legal Responses API item.
			if tc.Name == "" {
				continue
			}
			item := map[string]any{
				"type":      "function_call",
				"id":        msgID + "_fc_" + strconv.Itoa(index),
				"call_id":   tc.ID,
				"name":      tc.Name,
				"arguments": tc.Arguments,
				"status":    "completed",
			}
			output = append(output, item)
		}
		return output
	}

	output = append(output, map[string]any{
		"type":   "message",
		"id":     msgID,
		"status": status,
		"role":   "assistant",
		"content": []map[string]any{{
			"type":        "output_text",
			"text":        textContent,
			"annotations": []any{},
		}},
	})
	return output
}

// mapFinishReasonToResponsesStatus maps the unified (OpenAI-form)
// finish_reason to a Responses API status string.
func mapFinishReasonToResponsesStatus(reason string) string {
	switch reason {
	case "length", "max_tokens":
		return "incomplete"
	case "content_filter", "refusal":
		return "incomplete"
	default:
		// "stop" / "end_turn" / "tool_calls" / "tool_use" / "" → completed
		return "completed"
	}
}

// itoa is a small strconv-free integer formatter for tool call indices.
// Tool calls rarely exceed a handful per response, so a tiny allocation-free
// path keeps the hot serializer simple.

// shortIDFromSeed hashes a seed string (model name, response id, timestamp)
// into a 24-char alphanumeric suffix suitable for use in Responses API
// response.id / message.id fields. Uses FNV-1a — fast, allocation-free,
// and the IDs don't need to be cryptographically random (they are opaque
// to the client and only need to be unique within a single response).
func shortIDFromSeed(seed string) string {
	const (
		offset64 uint64 = 14695981039346656037
		prime64  uint64 = 1099511628211
		alphabet        = "0123456789abcdefghijklmnopqrstuvwxyz"
	)
	h := offset64
	for i := 0; i < len(seed); i++ {
		h ^= uint64(seed[i])
		h *= prime64
	}
	// Expand to 24 chars by chaining FNV rounds with salt mixing so
	// adjacent seeds don't share long prefixes in the output.
	out := make([]byte, 24)
	var salt uint64
	for i := 0; i < 24; i++ {
		salt = salt*31 + uint64(i+1)
		h ^= salt
		h *= prime64
		out[i] = alphabet[h%uint64(len(alphabet))]
	}
	return string(out)
}

// ─── Finish reason helpers ───────────────────────────────────────────────────

// ToolCallFinishReason repairs a relay's ordinary stop beside executable tool
// calls. Explicit truncation, filtering and vendor failure reasons stay intact.
func ToolCallFinishReason(reason string, hasNamedTool bool) string {
	if hasNamedTool && (reason == "" || reason == "stop") {
		return "tool_calls"
	}
	return reason
}

// mapAnthropicFinishReason converts Anthropic stop reasons to OpenAI form.
func mapAnthropicFinishReason(reason string) string {
	switch reason {
	case "end_turn":
		return "stop"
	case "tool_use":
		return "tool_calls"
	case "max_tokens":
		return "length"
	case "stop_sequence":
		return "stop"
	case "refusal":
		return "content_filter"
	default:
		return "stop"
	}
}

// mapFinishReasonToAnthropic converts OpenAI finish reasons to Anthropic form.
func mapFinishReasonToAnthropic(reason string) string {
	switch reason {
	case "stop":
		return "end_turn"
	case "tool_calls":
		return "tool_use"
	case "length":
		return "max_tokens"
	case "content_filter":
		return "refusal"
	default:
		return "end_turn"
	}
}

// ─── Gemini Native Response Serializer (audit-gateway-gemini, 2026-07-13) ─────

// SerializeGeminiResponse serializes an InternalResponse into a Gemini
// generateContent response body.
//
// Gemini response shape:
//
//	{
//	  "candidates": [{
//	    "content": {"parts": [...], "role": "model"},
//	    "finishReason": "STOP",
//	    "index": 0
//	  }],
//	  "usageMetadata": {"promptTokenCount": ..., "candidatesTokenCount": ..., "totalTokenCount": ...},
//	  "modelVersion": "..."
//	}
//
// audit-gateway-gemini (2026-07-13): Completes the gateway-side of the
// Gemini native protocol. Used by handler_gemini.go when converting
// upstream OpenAI/Anthropic responses back to Gemini-native format.
func SerializeGeminiResponse(irResp *InternalResponse, clientModel string) ([]byte, error) {
	if irResp == nil {
		return nil, fmt.Errorf("response is nil")
	}

	model := irResp.Model
	if clientModel != "" {
		model = clientModel
	}

	candidate := map[string]any{
		"index": 0,
	}

	parts := make([]map[string]any, 0)
	for _, c := range irResp.Content {
		switch c.Type {
		case "text":
			if c.Text != "" {
				parts = append(parts, map[string]any{"text": c.Text})
			}
		case "tool_use":
			if c.ID != "" && c.Name != "" {
				var args any = map[string]any{}
				if c.Input != nil {
					var parsed any
					if err := json.Unmarshal(c.Input, &parsed); err == nil {
						args = parsed
					}
				}
				functionCall := map[string]any{
					"name": c.Name,
					"args": args,
				}
				// Gemini 3 clients must receive thoughtSignature on the
				// functionCall part to echo it on the next turn.
				if c.ThoughtSignature != "" {
					functionCall["thoughtSignature"] = c.ThoughtSignature
				}
				parts = append(parts, map[string]any{
					"functionCall": functionCall,
				})
			}
		case "thinking":
			if c.Thinking != "" {
				// R34: real Gemini thought parts are {"text": ..., "thought":
				// true}; "thought" carrying the text was never a client shape.
				parts = append(parts, map[string]any{"text": c.Thinking, "thought": true})
			}
		case "refusal":
			// R34 (closes R30 IR P1 residue): the refusal fix (692205664)
			// covered the openai/anthropic/responses serializers but missed
			// this one — a refusal-only response still collapsed to an empty
			// parts array for Gemini clients.
			if c.Text != "" {
				parts = append(parts, map[string]any{"text": c.Text})
			}
		}
	}

	// R52：OpenAI 系上游（DeepSeek-R1 / GLM 等）的 message.reasoning_content
	// 只存进 ir.ReasoningContent（ParseOpenAIResponse），不产生 thinking
	// Content 块——Gemini 客户端非流式侧此前静默丢失推理内容，而流式路径
	// 有 thought part 发射（流式/非流式不对称；R30 refusal 同型
	// "parse 保留、serialize 丢弃"）。仅当 Content 中无 thinking 块时补发：
	// anthropic 上游的 thinking 已作为 Content 块被上方循环发射、且同样
	// 聚合进了 ReasoningContent，再发一次会双写。
	if irResp.ReasoningContent != "" {
		hasThinkingBlock := false
		for _, c := range irResp.Content {
			if c.Type == "thinking" && c.Thinking != "" {
				hasThinkingBlock = true
				break
			}
		}
		if !hasThinkingBlock {
			parts = append([]map[string]any{{"text": irResp.ReasoningContent, "thought": true}}, parts...)
		}
	}

	emittedToolIDs := make(map[string]bool)
	for _, c := range irResp.Content {
		if c.Type == "tool_use" {
			emittedToolIDs[c.ID] = true
		}
	}
	for _, tc := range irResp.ToolCalls {
		if tc.Name == "" {
			continue
		}
		if emittedToolIDs[tc.ID] {
			continue
		}
		var args any = map[string]any{}
		if tc.Arguments != "" {
			var parsed any
			if err := json.Unmarshal([]byte(tc.Arguments), &parsed); err == nil {
				args = parsed
			}
		}
		fallbackCall := map[string]any{
			"name": tc.Name,
			"args": args,
		}
		if tc.ThoughtSignature != "" {
			fallbackCall["thoughtSignature"] = tc.ThoughtSignature
		}
		parts = append(parts, map[string]any{
			"functionCall": fallbackCall,
		})
	}

	if len(parts) > 0 {
		candidate["content"] = map[string]any{
			"role":  "model",
			"parts": parts,
		}
	}

	// ★ 2026-10-27（Gemini 转换面补全轮）：把 IR 捕获的引用元数据还原成
	// Gemini 原生的 `citationMetadata`（字段名是 `uri`，不是 `url`）。
	// ★ 只在【有引用】时发 ⇒ 没有引用的响应逐字不变。
	if citations := buildGeminiCitationMetadata(irResp.Citations); citations != nil {
		candidate["citationMetadata"] = citations
	}

	if irResp.SourceProtocol == ProtocolGeminiGenerate && irResp.StopReason != "" {
		// R69: same-protocol native passthrough (Gemini→Gemini), the
		// non-streaming counterpart of SerializeGemini's R68 streaming fix.
		// RECITATION/MALFORMED_FUNCTION_CALL etc. survive the IR round-trip
		// instead of collapsing to SAFETY/STOP; cross-protocol sources
		// (SourceProtocol != gemini) keep the mapped form so foreign native
		// values (end_turn, pause_turn) never leak onto the Gemini wire.
		candidate["finishReason"] = irResp.StopReason
	} else if irResp.FinishReason != "" {
		// R71: cross-protocol with empty FinishReason emits nothing — the
		// old catch-all mapped mapFinishReasonToGemini("") to a synthetic
		// "STOP". Parse paths guarantee FinishReason non-empty when
		// StopReason is set, so this is a defensive-only gap, but emitting a
		// fabricated terminal reason is worse than omitting the field.
		candidate["finishReason"] = mapFinishReasonToGemini(irResp.FinishReason)
	}

	out := map[string]any{
		"candidates":    []map[string]any{candidate},
		"usageMetadata": buildGeminiResponseUsageMetadata(&irResp.Usage),
	}

	if model != "" {
		out["modelVersion"] = model
	}

	return json.Marshal(out)
}

// buildGeminiResponseUsageMetadata is the non-stream counterpart of
// buildGeminiUsageMetadata in stream.go. Maps IR ResponseUsage → Gemini
// usageMetadata with modality-aware breakdowns.
func buildGeminiResponseUsageMetadata(usage *ResponseUsage) map[string]any {
	md := map[string]any{
		"promptTokenCount":     usage.PromptTokens,
		"candidatesTokenCount": usage.CompletionTokens,
		"totalTokenCount":      usage.TotalTokens,
	}

	var promptDetails []map[string]any
	if usage.ImageTokens != nil && *usage.ImageTokens > 0 {
		promptDetails = append(promptDetails, map[string]any{
			"modality":   "IMAGE",
			"tokenCount": *usage.ImageTokens,
		})
	}
	if usage.AudioTokens != nil && *usage.AudioTokens > 0 {
		promptDetails = append(promptDetails, map[string]any{
			"modality":   "AUDIO",
			"tokenCount": *usage.AudioTokens,
		})
	}
	if len(promptDetails) > 0 {
		md["promptTokensDetails"] = promptDetails
	}

	if usage.CacheReadTokens != nil && *usage.CacheReadTokens > 0 {
		md["cachedContentTokenCount"] = *usage.CacheReadTokens
	}

	if usage.ReasoningTokens != nil && *usage.ReasoningTokens > 0 {
		md["thoughtsTokenCount"] = *usage.ReasoningTokens
	}

	return md
}

// mapFinishReasonToGemini converts IR/OpenAI finish reasons to Gemini form.
func mapFinishReasonToGemini(reason string) string {
	switch reason {
	case "stop":
		return "STOP"
	case "length":
		return "MAX_TOKENS"
	case "content_filter":
		return "SAFETY"
	case "tool_calls":
		return "STOP" // Gemini emits STOP with functionCall parts
	default:
		return "STOP"
	}
}
