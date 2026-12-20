package executors_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/kaixuan/llm-gateway-go/domains/dispatch"
	"github.com/kaixuan/llm-gateway-go/domains/hooks/audit"
	"github.com/kaixuan/llm-gateway-go/domains/identity"
	"github.com/kaixuan/llm-gateway-go/domains/streaming"
	"github.com/kaixuan/llm-gateway-go/domains/streaming/executors"
	"github.com/kaixuan/llm-gateway-go/errorsx"
	"github.com/kaixuan/llm-gateway-go/provider"
)

// answerless_terminal_pipeline_test.go — 2026-12-20（211 日志取证轮）。
//
// 流式「有终态无答案」：上游用自己的终态正常收尾（finish_reason=length /
// message_stop），但全程没有产出助手答案。211 实证（21 天）：
// openai_empty_response 11,496 次尝试 / 5,371 个请求 / 0 救回 —— 同节点重试
// 与兄弟切换一次都没有把思考变成答案，每个请求却多花 74~188 秒。
//
// 本文件钉住修后的契约：**首次出现即终态**（上游只被调用一次、兄弟凭据
// 不被触碰）、错误带 dispatch.ErrAnswerlessTerminal 与真实 kind
// empty_response、客户端文案带可执行的处理办法；同时用阴性对照保护回归面
// （没有终态的空流 empty_stream_no_content 仍走重试梯子）。

// answerlessChatStream is the MiniMax-M3.1-Flash shape observed on 211:
// reasoning deltas only, finish_reason=length at the requested ceiling, [DONE].
const answerlessChatStream = `data: {"choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"let me think about this"}}]}

data: {"choices":[{"index":0,"delta":{"reasoning_content":" still thinking"},"finish_reason":null}]}

data: {"choices":[{"index":0,"delta":{},"finish_reason":"length"}],"usage":{"prompt_tokens":12,"completion_tokens":8192,"total_tokens":8204}}

data: [DONE]

`

// newAnswerlessChatExecutor wires the real chat stream reader (same call the
// transport integration test uses) so the empty-terminal detection runs.
func newAnswerlessChatExecutor(t *testing.T) *executors.Executor {
	t.Helper()
	exec := newProtocolFailoverExecutor(t)
	exec.StreamChat = func(ctx context.Context, w http.ResponseWriter, resp *http.Response, clientModel, outboundModel, _ string,
		_ executors.NormalizerFunc, capture *audit.StreamCapture, toolsRequested bool) executors.StreamOutcome {
		out := streaming.StreamChatWithPendingCapture(ctx, w, resp, clientModel, outboundModel, streaming.NewNormalizer(), capture, toolsRequested, nil, nil)
		return executors.StreamOutcome{Interrupted: out.Interrupted, Reason: out.Reason, ChunkCount: out.ChunkCount, Kind: out.Kind, Resumable: out.Resumable, TerminalRendered: out.TerminalRendered}
	}
	return exec
}

func TestExecuteChat_AnswerlessTerminalEndsRequestOnFirstAttempt(t *testing.T) {
	var mu sync.Mutex
	var auth []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auth = append(auth, r.Header.Get("Authorization"))
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, answerlessChatStream)
	}))
	defer server.Close()

	exec := newAnswerlessChatExecutor(t)
	capture := audit.NewStreamCapture()
	rec := httptest.NewRecorder()
	_, err := exec.Execute(&executors.ExecParams{
		W:              rec,
		R:              httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{}`)),
		BodyBytes:      []byte(`{"model":"MiniMax-M3.1-Flash","messages":[],"stream":true,"max_tokens":8192}`),
		Model:          "MiniMax-M3.1-Flash",
		ClientModel:    "MiniMax-M3.1-Flash",
		ClientProtocol: "openai-completions",
		IsStream:       true,
		ClientID:       identity.ClientIdentity{IdentityHash: "answerless-terminal"},
		Capture:        capture,
		Candidates: []provider.Candidate{
			protocolCandidate(server.URL, "openai-completions", "openai", "MiniMax-M3.1-Flash", "answerless-a", 501, 5001),
			protocolCandidate(server.URL, "openai-completions", "openai", "MiniMax-M3.1-Flash", "answerless-b", 502, 5002),
		},
		Policy:                      &provider.Policy{TierFallbackMax: 4, RetryPerCredential: 0},
		DispatchAllowProviderChange: true,
	})
	if err == nil {
		t.Fatalf("Execute returned nil error; wire = %q", rec.Body.String())
	}

	var ee *executors.ExecuteError
	if !errors.As(err, &ee) {
		t.Fatalf("Execute error = %T %v, want *executors.ExecuteError", err, err)
	}
	if !errors.Is(err, dispatch.ErrAnswerlessTerminal) {
		t.Fatalf("Execute error does not carry dispatch.ErrAnswerlessTerminal: %v", err)
	}
	if !ee.AnswerlessTerminal || !ee.Exhausted || ee.LastKind != errorsx.KindEmptyResponse {
		t.Fatalf("ExecuteError = AnswerlessTerminal=%v Exhausted=%v LastKind=%q, want true/true/empty_response",
			ee.AnswerlessTerminal, ee.Exhausted, ee.LastKind)
	}
	if ee.Answerless == nil {
		t.Fatal("ExecuteError.Answerless is nil: the client-facing explanation was not built")
	}
	if got := ee.Answerless.FinishReason; got != "length" {
		t.Errorf("detail.FinishReason = %q, want length", got)
	}
	if got := ee.Answerless.OutputBudget; got != 8192 {
		t.Errorf("detail.OutputBudget = %d, want 8192 (the request's max_tokens)", got)
	}
	if !ee.Answerless.ReasoningOnly {
		t.Errorf("detail.ReasoningOnly = false, want true (reasoning frames were streamed)")
	}
	if !strings.Contains(ee.Answerless.Hint, "max_tokens") {
		t.Errorf("detail.Hint = %q, want it to name the output budget", ee.Answerless.Hint)
	}

	// The core of the fix: one upstream call, the sibling credential untouched.
	mu.Lock()
	got := append([]string(nil), auth...)
	mu.Unlock()
	if len(got) != 1 || got[0] != "Bearer answerless-a" {
		t.Fatalf("upstream Authorization sequence = %v, want exactly [Bearer answerless-a] (no same-node retry, no sibling switch)", got)
	}
}

// TestExecuteChat_EmptyStreamWithoutTerminalKeepsRetryLadder is the negative
// control: a stream that ends WITHOUT the upstream's own terminal
// (empty_stream_no_content — immediate [DONE]) is a different evidence class
// and must keep the pre-existing same-node retry + sibling failover.
func TestExecuteChat_EmptyStreamWithoutTerminalKeepsRetryLadder(t *testing.T) {
	var mu sync.Mutex
	var auth []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auth = append(auth, r.Header.Get("Authorization"))
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	exec := newAnswerlessChatExecutor(t)
	rec := httptest.NewRecorder()
	_, err := exec.Execute(&executors.ExecParams{
		W:              rec,
		R:              httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{}`)),
		BodyBytes:      []byte(`{"model":"MiniMax-M3.1-Flash","messages":[],"stream":true,"max_tokens":8192}`),
		Model:          "MiniMax-M3.1-Flash",
		ClientModel:    "MiniMax-M3.1-Flash",
		ClientProtocol: "openai-completions",
		IsStream:       true,
		ClientID:       identity.ClientIdentity{IdentityHash: "empty-no-terminal"},
		Candidates: []provider.Candidate{
			protocolCandidate(server.URL, "openai-completions", "openai", "MiniMax-M3.1-Flash", "empty-a", 511, 5101),
			protocolCandidate(server.URL, "openai-completions", "openai", "MiniMax-M3.1-Flash", "empty-b", 512, 5102),
		},
		Policy:                      &provider.Policy{TierFallbackMax: 4, RetryPerCredential: 0},
		DispatchAllowProviderChange: true,
	})
	if err == nil {
		t.Fatal("Execute returned nil error for a stream with no content")
	}
	var ee *executors.ExecuteError
	if errors.As(err, &ee) && ee.AnswerlessTerminal {
		t.Fatalf("empty_stream_no_content was flagged AnswerlessTerminal: only streams that reached the upstream's own terminal may fail fast")
	}
	if errors.Is(err, dispatch.ErrAnswerlessTerminal) {
		t.Fatalf("error carries ErrAnswerlessTerminal for a stream without an upstream terminal: %v", err)
	}
	mu.Lock()
	got := len(auth)
	mu.Unlock()
	if got < 2 {
		t.Fatalf("upstream calls = %d, want >= 2: the retry ladder for no-terminal empty streams must be unchanged", got)
	}
}

// TestExecuteChat_AnswerThenStopIsSuccess guards the other side of the
// predicate: a stream that does carry an assistant answer is a normal success
// even though reasoning preceded it.
func TestExecuteChat_AnswerThenStopIsSuccess(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"reasoning_content\":\"brief\"}}]}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"the answer\"},\"finish_reason\":null}]}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	exec := newAnswerlessChatExecutor(t)
	rec := httptest.NewRecorder()
	result, err := exec.Execute(&executors.ExecParams{
		W:              rec,
		R:              httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{}`)),
		BodyBytes:      []byte(`{"model":"MiniMax-M3.1-Flash","messages":[],"stream":true,"max_tokens":8192}`),
		Model:          "MiniMax-M3.1-Flash",
		ClientModel:    "MiniMax-M3.1-Flash",
		ClientProtocol: "openai-completions",
		IsStream:       true,
		ClientID:       identity.ClientIdentity{IdentityHash: "answer-then-stop"},
		Candidates: []provider.Candidate{
			protocolCandidate(server.URL, "openai-completions", "openai", "MiniMax-M3.1-Flash", "answer-a", 521, 5201),
			protocolCandidate(server.URL, "openai-completions", "openai", "MiniMax-M3.1-Flash", "answer-b", 522, 5202),
		},
		Policy:                      &provider.Policy{TierFallbackMax: 4, RetryPerCredential: 0},
		DispatchAllowProviderChange: true,
	})
	if err != nil {
		t.Fatalf("Execute: %v (a stream with an assistant answer must succeed)", err)
	}
	if result == nil || (result.Candidate.CredentialID != 5201 && result.Candidate.CredentialID != 5202) {
		t.Fatalf("want a successful result on one of the two credentials; got %+v", result != nil)
	}
	if wire := rec.Body.String(); !strings.Contains(wire, "the answer") {
		t.Fatalf("wire = %q, want the assistant answer on it", wire)
	}
}
