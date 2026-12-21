package streaming

import (
	"context"
	"testing"
)

// answerless_gate_test.go — 2026-12-22（answerless 无感切换轮）。
//
// 2026-12-20 生产取证：上游在还没有给出任何答案时先发了 usage-only 帧
// （choices:[] + usage）或 finish_reason 帧；该帧被归 FrameClassTerminal
// ⇒ isSemanticClass=true ⇒ gate 在第一个终态帧就 commit（211 日志逐字
// "committing on first semantic frame frame_class=7 buffer_len=211"）⇒
// 随后流以 answerless 结束（openai_empty_response）时被判「已提交」⇒
// 渲染 retryable=false 错误帧并禁止透明重试/候选切换。
//
// 本文件钉住修后的 gate 契约：buffered 模式下，尚未提交且尚未见到答案
// （reasoning 不算答案）时，终态帧（usage-only / finish_reason / [DONE] /
// message_stop / response.completed）只按 metadata 缓冲 —— 不推进 commit
// state、不 checkpoint、不写线路，整次尝试保持可丢弃；一旦写入答案类帧
// （content/tool_call），后续终态帧照常提交/写出；immediate 模式不变。

func TestAttemptCommitGateAnswerlessTerminalFramesStayUncommitted(t *testing.T) {
	f := &trackingFlusher{}
	var calls []CommitState
	gate := NewAttemptCommitGate(context.Background(), ProtocolOpenAIChat, NewSerializedStreamWriter(f), GateOptions{
		Mode: GateModeBuffered,
		BeforeSemanticCommit: func(_ context.Context, s CommitState) error {
			calls = append(calls, s)
			return nil
		},
	})

	role := "data: {\"id\":\"z\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\"}}],\"model\":\"m\"}\n\n"
	usage := "data: {\"id\":\"z\",\"choices\":[],\"model\":\"m\",\"usage\":{\"prompt_tokens\":1,\"completion_tokens\":0,\"total_tokens\":1}}\n\n"
	finish := "data: {\"id\":\"z\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"model\":\"m\"}\n\n"
	done := "data: [DONE]\n\n"
	for i, frame := range []string{role, usage, finish, done} {
		if err := gate.WriteFrame(frame); err != nil {
			t.Fatalf("frame[%d] WriteFrame = %v", i, err)
		}
	}
	if gate.Committed() {
		t.Fatal("answerless terminal frames must not commit the attempt")
	}
	if st := gate.State(); st >= CommitStateContent {
		t.Fatalf("state = %v, want < content (still discardable for transparent retry)", st)
	}
	if got := f.buf.String(); got != "" {
		t.Fatalf("wire must stay empty for an uncommitted answerless attempt, got %q", got)
	}
	if gate.WireDirty() {
		t.Fatal("wireDirty must stay false: no non-keepalive byte reached the client")
	}
	if len(calls) != 0 {
		t.Fatalf("checkpoint calls = %v, want none before an answer commits", calls)
	}
	if err := gate.Discard(); err != nil {
		t.Fatalf("Discard = %v, want nil (whole attempt is discardable)", err)
	}
}

func TestAttemptCommitGateAnswerlessTerminalAfterAnswerCommitsNormally(t *testing.T) {
	f := &trackingFlusher{}
	var calls []CommitState
	gate := NewAttemptCommitGate(context.Background(), ProtocolOpenAIChat, NewSerializedStreamWriter(f), GateOptions{
		Mode: GateModeBuffered,
		BeforeSemanticCommit: func(_ context.Context, s CommitState) error {
			calls = append(calls, s)
			return nil
		},
	})

	role := "data: {\"id\":\"z\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\"}}],\"model\":\"m\"}\n\n"
	content := "data: {\"id\":\"z\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"the answer\"}}],\"model\":\"m\"}\n\n"
	usage := "data: {\"id\":\"z\",\"choices\":[],\"model\":\"m\",\"usage\":{\"prompt_tokens\":1,\"completion_tokens\":2,\"total_tokens\":3}}\n\n"
	finish := "data: {\"id\":\"z\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"model\":\"m\"}\n\n"
	done := "data: [DONE]\n\n"

	for i, frame := range []string{role, content, usage, finish, done} {
		if err := gate.WriteFrame(frame); err != nil {
			t.Fatalf("frame[%d] WriteFrame = %v", i, err)
		}
	}
	if !gate.Committed() {
		t.Fatal("an answer frame must commit the attempt")
	}
	if got, want := f.buf.String(), role+content+usage+finish+done; got != want {
		t.Fatalf("wire = %q, want %q", got, want)
	}
	if len(calls) == 0 || calls[0] != CommitStateContent {
		t.Fatalf("checkpoint calls = %v, want content first", calls)
	}
	if !containsCommitState(calls, CommitStateTerminal) {
		t.Fatalf("checkpoint calls = %v, want terminal after the answer", calls)
	}
	if err := gate.Discard(); err == nil {
		t.Fatal("Discard must fail once the answer committed")
	}
}

func TestAttemptCommitGateReasoningOnlyDoesNotSetAnswer(t *testing.T) {
	f := &trackingFlusher{}
	gate := NewAttemptCommitGate(context.Background(), ProtocolOpenAIChat, NewSerializedStreamWriter(f), GateOptions{
		Mode: GateModeBuffered,
	})
	reasoning := "data: {\"id\":\"z\",\"choices\":[{\"index\":0,\"delta\":{\"reasoning_content\":\"thinking\"}}],\"model\":\"m\"}\n\n"
	usage := "data: {\"id\":\"z\",\"choices\":[],\"model\":\"m\",\"usage\":{\"prompt_tokens\":1,\"completion_tokens\":4,\"total_tokens\":5}}\n\n"
	finish := "data: {\"id\":\"z\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"length\"}],\"model\":\"m\"}\n\n"
	done := "data: [DONE]\n\n"
	for i, frame := range []string{reasoning, usage, finish, done} {
		if err := gate.WriteFrame(frame); err != nil {
			t.Fatalf("frame[%d] WriteFrame = %v", i, err)
		}
	}
	// r1207: reasoning is NOT an assistant answer — the gate must not commit.
	if gate.Committed() {
		t.Fatal("reasoning-only stream must not commit")
	}
	if st := gate.State(); st >= CommitStateContent {
		t.Fatalf("state = %v, want < content for reasoning-only", st)
	}
	if got := f.buf.String(); got != reasoning {
		t.Fatalf("wire = %q, want only the reasoning write-through (no terminal frames)", got)
	}
	if !gate.WireDirty() {
		t.Fatal("reasoning write-through must record wireDirty=true")
	}
	if err := gate.Discard(); err != nil {
		t.Fatalf("Discard = %v, want nil (r1207: reasoning-only stays discardable)", err)
	}
}

func TestAttemptCommitGateImmediateModeTerminalUnchanged(t *testing.T) {
	f := &trackingFlusher{}
	gate := NewAttemptCommitGate(context.Background(), ProtocolOpenAIChat, NewSerializedStreamWriter(f), GateOptions{
		Mode: GateModeImmediate,
	})
	usage := "data: {\"id\":\"z\",\"choices\":[],\"model\":\"m\",\"usage\":{\"prompt_tokens\":1,\"completion_tokens\":0,\"total_tokens\":1}}\n\n"
	done := "data: [DONE]\n\n"
	for i, frame := range []string{usage, done} {
		if err := gate.WriteFrame(frame); err != nil {
			t.Fatalf("frame[%d] WriteFrame = %v", i, err)
		}
	}
	if got, want := f.buf.String(), usage+done; got != want {
		t.Fatalf("immediate-mode wire = %q, want %q (byte-identical legacy behavior)", got, want)
	}
	if !gate.WireDirty() {
		t.Fatal("immediate mode writes every frame through; wireDirty must be true")
	}
}

func TestAttemptCommitGateTerminalPartialWithoutAnswerStaysDiscardable(t *testing.T) {
	tests := []struct {
		name     string
		protocol ClientProtocol
		meta     string
		partial  string
	}{
		{
			name:     "openai responses response.completed",
			protocol: ProtocolOpenAIResponses,
			meta:     "event: response.created\ndata: {\"type\":\"response.created\"}\n\n",
			partial:  "event: response.completed\ndata: {}\n\n",
		},
		{
			name:     "anthropic message_stop",
			protocol: ProtocolAnthropic,
			meta:     "event: message_start\ndata: {\"type\":\"message_start\"}\n\n",
			partial:  "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n",
		},
		{
			name:     "openai chat [DONE]",
			protocol: ProtocolOpenAIChat,
			partial:  "data: [DONE]\n\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &trackingFlusher{}
			var calls []CommitState
			gate := NewAttemptCommitGate(context.Background(), tt.protocol, NewSerializedStreamWriter(f), GateOptions{
				Mode: GateModeBuffered,
				BeforeSemanticCommit: func(_ context.Context, s CommitState) error {
					calls = append(calls, s)
					return nil
				},
			})
			if tt.meta != "" {
				if err := gate.WriteFrame(tt.meta); err != nil {
					t.Fatalf("meta WriteFrame = %v", err)
				}
			}
			if err := gate.FinishAttempt(tt.partial); err != nil {
				t.Fatalf("FinishAttempt = %v", err)
			}
			if gate.Committed() {
				t.Fatal("terminal partial without an answer must not commit")
			}
			if st := gate.State(); st >= CommitStateContent {
				t.Fatalf("state = %v, want < content", st)
			}
			if got := f.buf.String(); got != "" {
				t.Fatalf("wire = %q, want empty", got)
			}
			if len(calls) != 0 {
				t.Fatalf("checkpoint calls = %v, want none", calls)
			}
			if err := gate.Discard(); err != nil {
				t.Fatalf("Discard = %v, want nil", err)
			}
		})
	}
}
