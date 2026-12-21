package executors

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/kaixuan/llm-gateway-go/domains/hooks/audit"
)

// AnswerlessTerminalDetail is the client-facing explanation of an
// AnswerlessTerminal ExecuteError: what the upstream did on the attempt and
// what the client can change. The protocol faces render it as a 4xx with
// retryable=false — the same request re-yields the same result, so neither a
// gateway retry nor an SDK backoff can turn reasoning into an answer.
//
// 2026-12-22（answerless 无感切换轮）：这个终态只在同节点重试与候选切换
// 全部耗尽之后才出现（此前是首次出现即终态，一次 failover 都不做）。
type AnswerlessTerminalDetail struct {
	// Message is the headline sentence.
	Message string `json:"message"`
	// Reason states what the upstream did, with the observed numbers.
	Reason string `json:"reason"`
	// Hint is the action the client can take.
	Hint string `json:"hint"`

	FinishReason     string `json:"finish_reason,omitempty"`
	CompletionTokens int    `json:"completion_tokens,omitempty"`
	// OutputBudget is the output-token ceiling the gateway sent upstream
	// (max_completion_tokens / max_tokens), 0 when the body carries none.
	OutputBudget int `json:"output_budget,omitempty"`
	// ReasoningOnly reports that reasoning frames reached the client while no
	// assistant answer did.
	ReasoningOnly bool `json:"reasoning_only"`
}

// ClientError renders the detail as one sentence for the protocol faces
// whose error envelope carries a message only.
func (d *AnswerlessTerminalDetail) ClientError() string {
	if d == nil {
		return defaultAnswerlessTerminalMessage()
	}
	return d.Message + " " + d.Reason + " " + d.Hint
}

// AnswerlessTerminalClientError renders the answerless-terminal explanation
// as one sentence for the protocol faces whose error envelope carries a
// message only (anthropic-messages, responses).
func (e *ExecuteError) AnswerlessTerminalClientError() string {
	return AnswerlessTerminalDetailOf(e).ClientError()
}

const answerlessTerminalHintBudget = "Raise max_tokens / max_completion_tokens (reasoning tokens count toward it) or lower the reasoning effort / disable thinking, then retry."
const answerlessTerminalHintReasoning = "Lower the reasoning effort / disable thinking or switch to another model, then retry."
const answerlessTerminalHintEmpty = "Switch to another model, or retry later if the upstream keeps returning empty responses."

func defaultAnswerlessTerminalMessage() string {
	return "The upstream model ended the response without producing an assistant answer."
}

// finishReasonExhaustsBudget reports whether an upstream finish reason means
// "stopped because the output-token ceiling was reached" (OpenAI `length`,
// Anthropic `max_tokens`).
func finishReasonExhaustsBudget(finishReason string) bool {
	switch finishReason {
	case "length", "max_tokens":
		return true
	default:
		return false
	}
}

// buildAnswerlessTerminalDetail renders the explanation from what the stream
// capture observed on the attempt. The capture is request-scoped and shared
// with the executor (ExecParams.Capture); a nil capture yields the wording
// that does not depend on numbers.
func buildAnswerlessTerminalDetail(params *ExecParams) *AnswerlessTerminalDetail {
	clientModel := ""
	var capture *audit.StreamCapture
	body := []byte(nil)
	if params != nil {
		clientModel = params.ClientModel
		capture = params.Capture
		body = params.BodyBytes
		if len(body) == 0 {
			body = params.ResponsesBodyBytes
		}
	}
	return newAnswerlessTerminalDetail(clientModel,
		// UpstreamFinishReason, not FinalFinishReason: the latter was already
		// overwritten by the interruption code when the stream was marked.
		capture.UpstreamFinishReason(),
		capture.CurrentAttemptUsage().CompletionTokens,
		capture.ReasoningChunkCountersSnapshot(),
		requestedOutputBudget(body))
}

func newAnswerlessTerminalDetail(clientModel, finishReason string, completionTokens *int, reasoningChunks, outputBudget int) *AnswerlessTerminalDetail {
	if clientModel == "" {
		clientModel = "unknown"
	}
	finish := finishReason
	if finish == "" {
		finish = "unknown"
	}
	d := &AnswerlessTerminalDetail{
		FinishReason:  finishReason,
		OutputBudget:  outputBudget,
		ReasoningOnly: reasoningChunks > 0 || (completionTokens != nil && *completionTokens > 0),
	}
	switch {
	case finishReasonExhaustsBudget(finishReason):
		d.Message = fmt.Sprintf("Upstream model '%s' used up its output budget without producing an assistant answer.", clientModel)
		d.Reason = fmt.Sprintf("finish_reason=%s: the output-token budget was used up before any assistant answer", finishReason)
		d.Hint = answerlessTerminalHintBudget
	case d.ReasoningOnly:
		d.Message = fmt.Sprintf("Upstream model '%s' emitted reasoning only and ended without an assistant answer.", clientModel)
		d.Reason = fmt.Sprintf("finish_reason=%s: the model emitted reasoning only and then stopped", finishReason)
		d.Hint = answerlessTerminalHintReasoning
	default:
		d.Message = fmt.Sprintf("Upstream model '%s' ended the response without an assistant answer.", clientModel)
		d.Reason = fmt.Sprintf("finish_reason=%s: the model returned no assistant content", finish)
		d.Hint = answerlessTerminalHintEmpty
	}
	if completionTokens != nil && *completionTokens > 0 {
		d.CompletionTokens = *completionTokens
		d.Reason += fmt.Sprintf(" (generated_tokens=%d", d.CompletionTokens)
		if outputBudget > 0 {
			d.Reason += fmt.Sprintf(", max_tokens=%d", outputBudget)
		}
		d.Reason += ")"
	} else if outputBudget > 0 {
		d.Reason += fmt.Sprintf(" (max_tokens=%d)", outputBudget)
	}
	return d
}

// requestedOutputBudget returns the output-token ceiling carried by a request
// body (OpenAI max_completion_tokens, then the deprecated max_tokens;
// Anthropic max_tokens), 0 when there is none or the body does not decode.
// Only the two fields are materialised; the rest of a large body is skipped
// by the decoder.
func requestedOutputBudget(body []byte) int {
	if len(body) == 0 {
		return 0
	}
	var head struct {
		MaxTokens           *int `json:"max_tokens"`
		MaxCompletionTokens *int `json:"max_completion_tokens"`
	}
	if err := json.NewDecoder(bytes.NewReader(body)).Decode(&head); err != nil {
		return 0
	}
	if head.MaxCompletionTokens != nil {
		return *head.MaxCompletionTokens
	}
	if head.MaxTokens != nil {
		return *head.MaxTokens
	}
	return 0
}

// AnswerlessTerminalDetailOf returns the detail attached to an
// AnswerlessTerminal ExecuteError, or the number-free wording when the error
// was built without one (tests, synthetic errors). Nil-safe.
func AnswerlessTerminalDetailOf(ee *ExecuteError) *AnswerlessTerminalDetail {
	if ee == nil || ee.Answerless == nil {
		return &AnswerlessTerminalDetail{
			Message: defaultAnswerlessTerminalMessage(),
			Reason:  "the gateway retried and switched across the available candidates, but every attempt reproduced this result on this model",
			Hint:    answerlessTerminalHintReasoning,
		}
	}
	return ee.Answerless
}
