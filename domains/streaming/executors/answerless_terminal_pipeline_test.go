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
// 本文件钉住修后的契约（2026-12-22 answerless 无感切换轮订正）：
// answerless 不再首现即终态 —— 首个候选无答案先无感切到兄弟候选，兄弟也
// 无答案且同节点重试预算耗尽后才落终态；错误带 dispatch.ErrAnswerlessTerminal
// 与真实 kind empty_response、客户端文案带可执行的处理办法。每个候选尝试
// 都不向客户端泄漏未提交的 terminal 帧（见 durable_gate_checkpoint_test /
// stream_eof_test 的 gate 钉测）。同时用阴性对照保护回归面（没有终态的空流
// empty_stream_no_content 仍走重试梯子）。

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

func TestExecuteChat_AnswerlessTerminalRetriesAndSwitchesThenEnds(t *testing.T) {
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

	// 2026-12-22 新契约：首个候选 a 无答案 ⇒ 先无感切到兄弟 b（不空耗 a 的
	// 同节点重试）；b 也无答案 ⇒ 同节点重试到 MaxNodeFailures 预算耗尽后才
	// 以 answerless 专属终态结束。a 只打一次、b 打初始 + 2 次重试 = 3 次。
	mu.Lock()
	got := append([]string(nil), auth...)
	mu.Unlock()
	want := []string{"Bearer answerless-a", "Bearer answerless-b", "Bearer answerless-b", "Bearer answerless-b"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("upstream Authorization sequence = %v, want %v (sibling switch first, then same-node retries to exhaustion)", got, want)
	}
	var ex *dispatch.ExhaustedError
	if !errors.As(err, &ex) || len(ex.Attempts) != len(want) {
		t.Fatalf("ExhaustedError attempts = %+v, want %d empty_response attempts", ex, len(want))
	}
	for i, a := range ex.Attempts {
		if a.Reason != string(errorsx.KindEmptyResponse) {
			t.Errorf("attempt[%d].Reason = %q, want %q", i, a.Reason, errorsx.KindEmptyResponse)
		}
	}
	if wire := rec.Body.String(); wire != "" {
		t.Fatalf("wire must carry no uncommitted answerless terminal frames, got %q", wire)
	}
}

// TestExecuteChat_AnswerlessTerminalSwitchesToSiblingWithAnswer is the core
// no-pain failover test: the first credential reproduces the answerless stream,
// the sibling answers normally — the same request succeeds on the same
// connection and the client only ever sees the sibling's answer.
func TestExecuteChat_AnswerlessTerminalSwitchesToSiblingWithAnswer(t *testing.T) {
	var mu sync.Mutex
	var auth []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auth = append(auth, r.Header.Get("Authorization"))
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		if r.Header.Get("Authorization") == "Bearer answerless-a" {
			_, _ = fmt.Fprint(w, answerlessChatStream)
			return
		}
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"the answer\"}}]}\n\n")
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
		ClientID:       identity.ClientIdentity{IdentityHash: "answerless-switch-answer"},
		Candidates: []provider.Candidate{
			protocolCandidate(server.URL, "openai-completions", "openai", "MiniMax-M3.1-Flash", "answerless-a", 541, 5401),
			protocolCandidate(server.URL, "openai-completions", "openai", "MiniMax-M3.1-Flash", "answerless-b", 602, 6002),
		},
		Policy:                      &provider.Policy{TierFallbackMax: 4, RetryPerCredential: 0},
		DispatchAllowProviderChange: true,
	})
	if err != nil {
		t.Fatalf("Execute: %v (the sibling answer must save the request)", err)
	}
	if result == nil || result.Candidate.CredentialID != 6002 {
		t.Fatalf("result candidate = %+v, want the sibling credential 6002", result)
	}
	mu.Lock()
	got := append([]string(nil), auth...)
	mu.Unlock()
	if len(got) != 2 || got[0] != "Bearer answerless-a" || got[1] != "Bearer answerless-b" {
		t.Fatalf("upstream Authorization sequence = %v, want [Bearer answerless-a Bearer answerless-b]", got)
	}
	wire := rec.Body.String()
	if !strings.Contains(wire, "the answer") {
		t.Fatalf("wire = %q, want the sibling's assistant answer", wire)
	}
	if strings.Contains(wire, "reasoning_content") || strings.Contains(wire, "upstream_incomplete") ||
		strings.Contains(wire, "empty_response") {
		t.Fatalf("wire leaked the answerless first attempt: %q", wire)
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
