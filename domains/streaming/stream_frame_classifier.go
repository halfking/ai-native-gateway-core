package streaming

import (
	"encoding/json"
	"strings"
)

// stream_frame_classifier.go — SR-W1 (doc 18 §5.1 AttemptCommitGate, §10.1)
//
// Classifies client-facing SSE frames for the three supported wire protocols
// (OpenAI Chat, OpenAI Responses, Anthropic Messages) into a coarse
// FrameClass used by AttemptCommitGate to track commit state:
//
//   - keepalive frames (SSE comments, Anthropic ping) never advance commit
//     state and never enter capture/turns/token accounting;
//   - attempt metadata (opening envelopes, block starts) buffers locally and
//     stays droppable until Commit();
//   - content / tool-call frames are semantic: the first one triggers the
//     normal semantic commit;
//   - terminal frames close the stream for the attempt;
//   - anything unrecognized classifies as FrameClassUnknown — fail closed.
//     The gate treats unknown frames as content so an ambiguous frame can
//     never be silently discarded on transparent retry.

// ClientProtocol identifies the client-facing wire protocol of a stream.
type ClientProtocol int

const (
	// ProtocolOpenAIChat is the OpenAI chat.completions SSE dialect.
	ProtocolOpenAIChat ClientProtocol = iota
	// ProtocolOpenAIResponses is the OpenAI Responses event dialect.
	ProtocolOpenAIResponses
	// ProtocolAnthropic is the Anthropic Messages SSE dialect.
	ProtocolAnthropic
)

// String implements fmt.Stringer for log / metric labels. Centralising
// the rendering here means the survival loop, attempt gate and recovery
// ladder all emit the same canonical token.
func (p ClientProtocol) String() string {
	switch p {
	case ProtocolOpenAIChat:
		return "openai_chat"
	case ProtocolOpenAIResponses:
		return "openai_responses"
	case ProtocolAnthropic:
		return "anthropic"
	default:
		return "unknown"
	}
}

// FrameClass is the coarse, protocol-independent classification of a single
// client-facing SSE frame. Ordering matters: AttemptCommitGate keeps a
// monotonic commit state and higher classes win.
type FrameClass int

const (
	// FrameClassUnknown is an unrecognized frame. Fail closed: gates treat
	// it as content (forces commit, blocks discard).
	FrameClassUnknown FrameClass = iota
	// FrameClassKeepalive is transport-level keepalive: SSE comments and
	// Anthropic ping events. Not data, not commit-relevant.
	FrameClassKeepalive
	// FrameClassConnectionMetadata is gateway-generated, attempt-independent
	// opening envelope content that may be promoted to connection level.
	FrameClassConnectionMetadata
	// FrameClassAttemptMetadata is per-attempt protocol opening metadata
	// (envelope IDs, block starts, role frames). Droppable until commit.
	FrameClassAttemptMetadata
	// FrameClassReasoning is model deliberation (reasoning_content /
	// reasoning / thinking deltas). It is **relayed to the client** — the
	// thinking channel is part of the product's observable behavior — but it
	// is **NOT an assistant answer**, so it must not occupy the semantic
	// commit slot.
	//
	// ★ 2026-12-07（211 生产取证轮）：本类的存在是为了修一个在役缺陷。
	// 211 在役实测（请求 e438f799…，11906 字节，minimax-m3.1-flash）：
	// 上游吐了 **2821 个 reasoning delta、0 个 content delta**，
	// finish_reason=length、completion_tokens=8192（整个输出预算被思考吃光），
	// 网关在**第一个 reasoning 帧**就 commit（生产日志逐字
	// 「attempt_commit_gate: committing on first semantic frame」、
	// frame_class=4＝FrameClassContent）⇒ 后续 643KB 全部落到客户端 ⇒
	// 到 [DONE] 时 sawSemanticOutput=false ⇒ 判 openai_empty_response，
	// 但字节已出 ⇒ 非可恢复 ⇒ ADR-Disp-003 禁止换节点 ⇒
	// 「all 1 candidates failed」⇒客户端看到 ZCode 报的
	// 「upstream completed without an assistant answer」。
	//
	// ★ 归因与属主裁决（r1029，2026-10-17；仓内审计 68bd6c29d 复核）：
	// **reasoning 不是 assistant 答案** ⇒ reasoning-only 的回合仍然判空、
	// 仍然必须 failover。仓内审计早已点名同一根因与同一修法位置
	// （「stream_frame_classifier.go:184-186，reasoning_content delta 现被归
	// FrameClassContent=首语义帧即 commit」），但三轮文档都宣称「已修」
	// ⇒ 本类把那次 no-op 落地。
	//
	// ★ 为什么「照发但不 commit」而不是「缓冲住」：reasoning 是**增量**流
	// （211 实测：帧长非累积，首 3 字节、末 25 字节量级），实测一条失败流
	// 就有 2821 帧 / 643KB / 259s ⇒ 任何「缓冲 reasoning 等答案」的方案都
	// 必然撑爆 attempt缓冲（上限 64KB / 30s）并把整条流拖死。
	// 而「照发不 commit」不新增任何缓冲：字节照旧实时到客户端（与今天
	// 完全一致），只是**不占 commit 槽**。
	//
	// ★ 与既有不变量的关系（逐条说明，避免被误读为新语义）：
	//   - internal/emptyoutcome 的空/非空判定**未改**：reasoning 仍不算
	//     assistant答案（r1029 裁决不动），本类**只管 commit 时机**；
	//   - 客户端可见字节**未改**：reasoning 仍在流中实时可见；
	//   - 改的只有一件事：**当上游最终没给出答案时，这次尝试仍可被丢弃、
	//     可透明换候选**（此前被第一个 reasoning 帧提前焊死）。
	FrameClassReasoning
	// FrameClassContent is semantic model text output.
	FrameClassContent
	// FrameClassToolCall is non-continuable semantic output: tool calls,
	// tool arguments, audio. Forces commit and blocks phase-2 continuation.
	FrameClassToolCall
	// FrameClassTerminal closes the attempt's stream ([DONE],
	// response.completed, message_stop, message_delta).
	FrameClassTerminal
	// FrameClassError is a protocol error frame.
	FrameClassError
)

// ClassifyClientFrame classifies one raw client-facing SSE frame for the
// given protocol. A frame is the full block including "event:"/"data:" lines
// and trailing blank line, exactly as written to the wire.
func ClassifyClientFrame(protocol ClientProtocol, frame string) FrameClass {
	switch protocol {
	case ProtocolOpenAIChat:
		return classifyChatFrame(frame)
	case ProtocolOpenAIResponses:
		return classifyResponsesFrame(frame)
	case ProtocolAnthropic:
		return classifyAnthropicFrame(frame)
	default:
		return FrameClassUnknown
	}
}

func classifyChatFrame(frame string) FrameClass {
	if c, ok := classifyCommonSSEFrame(frame); ok {
		return c
	}
	payload, ok := sseDataPayload(frame)
	if !ok {
		return FrameClassUnknown
	}
	if payload == "[DONE]" {
		return FrameClassTerminal
	}
	return classifyChatDataPayload(payload)
}

// classifyCommonSSEFrame handles protocol-independent frame shapes: SSE
// comment-only frames (keepalive). A frame that also carries data/event
// lines is ONE event whose data must not be mistaken for transport
// keepalive — it falls through to protocol classification. The bool
// reports whether the frame was recognized at this layer.
func classifyCommonSSEFrame(frame string) (FrameClass, bool) {
	first := firstSSELine(frame)
	if !strings.HasPrefix(first, ":") {
		return FrameClassUnknown, false
	}
	for _, line := range strings.Split(frame, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.HasPrefix(line, "data:") || strings.HasPrefix(line, "event:") {
			// Comment + data in the same event block: classify by the data.
			return FrameClassUnknown, false
		}
	}
	return FrameClassKeepalive, true
}

// firstSSELine returns the first non-empty line of the frame.
func firstSSELine(frame string) string {
	for _, line := range strings.Split(frame, "\n") {
		if line != "" {
			return line
		}
	}
	return ""
}

// sseDataPayload extracts the payload of the frame's "data:" field. Chat
// frames carry at most one data line.
func sseDataPayload(frame string) (string, bool) {
	for _, line := range strings.Split(frame, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.HasPrefix(line, "data:") {
			return strings.TrimSpace(strings.TrimPrefix(line, "data:")), true
		}
	}
	return "", false
}

// sseEventName extracts the frame's "event:" field, if present.
func sseEventName(frame string) (string, bool) {
	for _, line := range strings.Split(frame, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.HasPrefix(line, "event:") {
			return strings.TrimSpace(strings.TrimPrefix(line, "event:")), true
		}
	}
	return "", false
}

func classifyChatDataPayload(payload string) FrameClass {
	var f struct {
		Error   *json.RawMessage `json:"error"`
		Choices []struct {
			Delta struct {
				Role      string          `json:"role"`
				Content   json.RawMessage `json:"content"`
				Reasoning json.RawMessage `json:"reasoning_content"`
				// ReasoningAlias is the Ollama /v1 dialect's name for the very
				// same thinking trace (internal/ir's alias unifies the two
				// dialects, so the commit-timing judgment must be identical
				// for both). A plain string is a trace; an object (the
				// Responses-style `reasoning` config) is not — nonEmptyJSONString
				// rejects non-strings, so the config object is ignored.
				ReasoningAlias json.RawMessage `json:"reasoning"`
				ToolCalls      json.RawMessage `json:"tool_calls"`
				Audio          json.RawMessage `json:"audio"`
				FunctionCall   json.RawMessage `json:"function_call"`
			} `json:"delta"`
		} `json:"choices"`
		Usage json.RawMessage `json:"usage"`
	}
	if err := json.Unmarshal([]byte(payload), &f); err != nil {
		return FrameClassUnknown
	}
	if f.Error != nil {
		return FrameClassError
	}
	if len(f.Choices) == 0 {
		// usage-only terminal frame (choices:[] + usage)
		if len(f.Usage) > 0 {
			return FrameClassTerminal
		}
		return FrameClassUnknown
	}
	d := f.Choices[0].Delta
	// "null"/"[]" mean no tool calls: several vendors emit an explicit null
	// on role-only chunks and that must stay droppable metadata.
	hasToolCalls := len(d.ToolCalls) > 0 && string(d.ToolCalls) != "null" && string(d.ToolCalls) != "[]"
	hasContent := nonEmptyJSONString(d.Content)
	hasReasoning := nonEmptyJSONString(d.Reasoning) || nonEmptyJSONString(d.ReasoningAlias)
	switch {
	case hasToolCalls, len(d.Audio) > 0, len(d.FunctionCall) > 0:
		return FrameClassToolCall
	case hasContent:
		// A frame that carries BOTH content and reasoning is an answer ⇒
		// semantic content (the reasoning rides along with the answer).
		return FrameClassContent
	case hasReasoning:
		// 2026-12-07（211 生产取证轮）：**只有** reasoning 的帧是「模型在
		// 思考」，不是「模型答了」⇒ 归 FrameClassReasoning（照发不 commit）。
		// 见 FrameClassReasoning 的完整归因与实测读数。
		return FrameClassReasoning
	default:
		// role-only structural opening frame ("content":"" or null carries
		// no semantic text and must stay droppable metadata)
		return FrameClassAttemptMetadata
	}
}

// nonEmptyJSONString reports whether raw is a JSON string with non-empty
// text. null / absent / empty / non-string values all report false.
func nonEmptyJSONString(raw json.RawMessage) bool {
	if len(raw) == 0 || string(raw) == "null" {
		return false
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		// Non-string content (unexpected shape): fail closed as present.
		return true
	}
	return s != ""
}

func classifyResponsesFrame(frame string) FrameClass {
	if c, ok := classifyCommonSSEFrame(frame); ok {
		return c
	}
	name, ok := sseEventName(frame)
	if !ok {
		return FrameClassUnknown
	}
	switch name {
	case "response.output_text.delta", "response.refusal.delta",
		"response.audio.delta", "response.audio_transcript.delta":
		return FrameClassContent
	case "response.reasoning_text.delta", "response.reasoning_summary_text.delta":
		// ★ 2026-12-22（12h 审计轮 · F3）：**思考不是助手答案** ⇒ 归
		// FrameClassReasoning（照发不 commit），与 OpenAI chat 方言的
		// reasoning_content 口径一致（r1029 裁决 + r1207 钉测）。
		// 修前这两个事件与 output_text.delta 同归 FrameClassContent ⇒
		// attempt_commit_gate 的 answerReached 闩锁会把「纯思考回合」当成
		// 「已出答案」⇒ 终态帧照旧 commit ⇒ 「无答案终态不误提交」在
		// /v1/responses 方言上不成立（只在 chat 方言成立）。
		// ★ refusal / audio 仍是**答案**（模型确实应答了）⇒ 保持 Content。
		return FrameClassReasoning
	case "response.function_call_arguments.delta":
		return FrameClassToolCall
	case "response.created", "response.in_progress",
		"response.content_part.added",
		"response.output_text.annotation.added",
		"response.reasoning_summary_part.added",
		"response.reasoning_summary_part.done",
		"response.reasoning_item.added":
		return FrameClassAttemptMetadata
	case "response.output_item.added":
		return classifyResponsesItemAdded(frame)
	case "response.output_text.done", "response.reasoning_text.done",
		"response.reasoning_summary_text.done", "response.refusal.done",
		"response.audio.done", "response.audio_transcript.done",
		"response.function_call_arguments.done", "response.output_item.done",
		"response.content_part.done", "response.reasoning_item.done",
		"response.completed", "response.incomplete", "response.failed":
		return FrameClassTerminal
	case "error":
		return FrameClassError
	default:
		return FrameClassUnknown
	}
}

// classifyResponsesItemAdded distinguishes message/reasoning item opens
// (structural metadata, droppable until commit) from tool-shaped item opens
// (semantic tool output), mirroring classifyAnthropicContentBlockStart and
// the chat dialect's tool_calls-delta rule: the item-add is the moment the
// model commits to a tool call and must force the gate commit.
//
// r1032 (2026-10-15): a tool-only Responses stream whose argument deltas are
// all empty (claude-sonnet-5 via vapeur chat upstream, raw-logs
// 279e4627a757…) previously never wrote a semantic-class frame, so the
// buffered attempt gate never committed and the client received ZERO frames
// on a 200 whose upstream carried a complete tool call.
func classifyResponsesItemAdded(frame string) FrameClass {
	payload, ok := sseDataPayload(frame)
	if !ok {
		return FrameClassUnknown
	}
	var f struct {
		Item struct {
			Type string `json:"type"`
		} `json:"item"`
	}
	if err := json.Unmarshal([]byte(payload), &f); err != nil {
		return FrameClassUnknown
	}
	switch f.Item.Type {
	case "function_call", "custom_tool_call", "local_shell_call":
		return FrameClassToolCall
	default:
		return FrameClassAttemptMetadata
	}
}

func classifyAnthropicFrame(frame string) FrameClass {
	if c, ok := classifyCommonSSEFrame(frame); ok {
		return c
	}
	name, ok := sseEventName(frame)
	if !ok {
		return FrameClassUnknown
	}
	switch name {
	case "ping":
		// Transport-level keepalive in Anthropic's own dialect: visible to
		// SSE parsers but carries no model output and must not advance
		// commit state.
		return FrameClassKeepalive
	case "message_start", "content_block_stop":
		return FrameClassAttemptMetadata
	case "content_block_start":
		return classifyAnthropicContentBlockStart(frame)
	case "content_block_delta":
		return classifyAnthropicContentBlockDelta(frame)
	case "message_delta", "message_stop":
		return FrameClassTerminal
	case "error":
		return FrameClassError
	default:
		return FrameClassUnknown
	}
}

// classifyAnthropicContentBlockStart distinguishes text/thinking block starts
// (structural metadata) from tool_use block starts (semantic tool output).
func classifyAnthropicContentBlockStart(frame string) FrameClass {
	payload, ok := sseDataPayload(frame)
	if !ok {
		return FrameClassUnknown
	}
	var f struct {
		ContentBlock struct {
			Type string `json:"type"`
		} `json:"content_block"`
	}
	if err := json.Unmarshal([]byte(payload), &f); err != nil {
		return FrameClassUnknown
	}
	switch f.ContentBlock.Type {
	case "text", "thinking":
		return FrameClassAttemptMetadata
	case "tool_use", "server_tool_use", "web_search_tool_result":
		// Any tool-shaped block (incl. server-side/side-effect tools,
		// doc 18 §10.3) is never droppable metadata.
		return FrameClassToolCall
	default:
		return FrameClassUnknown
	}
}

func classifyAnthropicContentBlockDelta(frame string) FrameClass {
	payload, ok := sseDataPayload(frame)
	if !ok {
		return FrameClassUnknown
	}
	var f struct {
		Delta struct {
			Type string `json:"type"`
		} `json:"delta"`
	}
	if err := json.Unmarshal([]byte(payload), &f); err != nil {
		return FrameClassUnknown
	}
	switch f.Delta.Type {
	case "text_delta":
		return FrameClassContent
	case "thinking_delta", "signature_delta":
		// ★ 2026-12-22（12h 审计轮 · F3）：**思考不是助手答案** ⇒ 归
		// FrameClassReasoning（照发不 commit），与 OpenAI chat 方言的
		// reasoning_content 口径一致（r1029 裁决 + r1207 钉测）。
		//
		// ★ signature_delta 一并归 reasoning 的理由：Anthropic 的
		// signature_delta **必然紧跟** thinking_delta（thinking 块的签名，
		// 见 docs/format-conversion/streaming-conversion.md §signature_delta
		// 与 docs/vendor-formats/anthropic.md），它属于**思考块**而不是
		// 工具调用。修前它归 FrameClassToolCall ⇒ isAnswerClass 为真 ⇒
		// 照样置位 answerReached ⇒ **纯思考回合仍在终态帧被 commit**
		// ⇒ 只改 thinking_delta 等于没改（闸门层仍被 signature 焊死）。
		// r1029 裁决亦早已把 signature_delta 排除在「已出内容」之外
		// （docs/audit/2026-10-17-r1029-reasoning-only-empty-response.md：
		// 「emittedContent 不再由 reasoning / signature_delta 置位」）。
		// ★ input_json_delta 仍是 ToolCall（工具实参流，是真正的工具输出）。
		return FrameClassReasoning
	case "input_json_delta":
		return FrameClassToolCall
	default:
		return FrameClassUnknown
	}
}
