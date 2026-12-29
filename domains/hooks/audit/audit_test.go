package audit

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/domain"           //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/domains/pipeline" //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/internal/ir"
)

var _ pipeline.Hook = (*AuditLogHook)(nil)

// ============================================================================
// 目标原有的 InMemorySink / BatchWriter / AuditLogHook 测试
// ============================================================================

// InMemorySink tests
func TestInMemorySink_WriteAndRead(t *testing.T) {
	sink := NewInMemorySink()
	events := []*Event{{RequestID: "r1"}, {RequestID: "r2"}}
	if err := sink.Write(events); err != nil {
		t.Fatalf("Write failed: %v", err)
	}
	if got := len(sink.Events()); got != 2 {
		t.Errorf("expected 2 events, got %d", got)
	}
}

func TestInMemorySink_CloseIsNoop(t *testing.T) {
	sink := NewInMemorySink()
	if err := sink.Close(); err != nil {
		t.Errorf("Close should not error: %v", err)
	}
}

func TestInMemorySink_Emit(t *testing.T) {
	sink := NewInMemorySink()
	sink.Emit(context.Background(), Event{RequestID: "r3"})
	if got := len(sink.Events()); got != 1 {
		t.Errorf("expected 1 event after Emit, got %d", got)
	}
}

// BatchWriter tests
func TestBatchWriter_Append(t *testing.T) {
	sink := NewInMemorySink()
	w := NewBatchWriter(sink, 10, 1*time.Hour)
	defer func() { _ = w.Close() }()

	w.Append(&Event{RequestID: "r1"})
	if got := w.BufferedCount(); got != 1 {
		t.Errorf("expected 1 buffered, got %d", got)
	}
}

func TestBatchWriter_FlushOnSize(t *testing.T) {
	sink := NewInMemorySink()
	w := NewBatchWriter(sink, 3, 1*time.Hour)
	defer func() { _ = w.Close() }()

	for i := 0; i < 3; i++ {
		w.Append(&Event{RequestID: "r"})
	}
	// 等后台 goroutine 处理
	time.Sleep(100 * time.Millisecond)
	if got := len(sink.Events()); got != 3 {
		t.Errorf("expected 3 flushed, got %d", got)
	}
}

func TestBatchWriter_FlushOnInterval(t *testing.T) {
	sink := NewInMemorySink()
	w := NewBatchWriter(sink, 100, 100*time.Millisecond)
	defer func() { _ = w.Close() }()

	w.Append(&Event{RequestID: "r"})
	time.Sleep(250 * time.Millisecond) // 等定时 flush
	if got := len(sink.Events()); got != 1 {
		t.Errorf("expected 1 flushed, got %d", got)
	}
}

func TestBatchWriter_CloseFlushes(t *testing.T) {
	sink := NewInMemorySink()
	w := NewBatchWriter(sink, 100, 1*time.Hour)
	w.Append(&Event{RequestID: "r1"})
	if err := w.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if got := len(sink.Events()); got != 1 {
		t.Errorf("expected 1 flushed on close, got %d", got)
	}
}

type batchTestSink struct {
	mu       sync.Mutex
	failures int
	writes   int
	events   []*Event
	closed   int
}

func (s *batchTestSink) Emit(_ context.Context, event Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, &event)
}
func (s *batchTestSink) Write(events []*Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writes++
	if s.failures > 0 {
		s.failures--
		return errors.New("transient sink failure")
	}
	s.events = append(s.events, events...)
	return nil
}
func (s *batchTestSink) Close() error    { s.mu.Lock(); s.closed++; s.mu.Unlock(); return nil }
func (s *batchTestSink) eventCount() int { s.mu.Lock(); defer s.mu.Unlock(); return len(s.events) }

func TestBatchWriter_RetriesTransientWriteFailure(t *testing.T) {
	sink := &batchTestSink{failures: 1}
	w := NewBatchWriter(sink, 1, 10*time.Millisecond)
	w.Append(&Event{RequestID: "retry"})
	deadline := time.Now().Add(time.Second)
	for sink.eventCount() != 1 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := sink.eventCount(); got != 1 {
		t.Fatalf("expected transient failure to recover, got %d events", got)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("Close failed after recovery: %v", err)
	}
}

func TestBatchWriter_PersistentFailureIsBoundedAndReported(t *testing.T) {
	sink := &batchTestSink{failures: 100000}
	w := NewBatchWriter(sink, 1, time.Millisecond)
	for i := 0; i < defaultPendingCapacity+250; i++ {
		w.Append(&Event{RequestID: "event"})
	}
	// Allow at least one failed flush, then verify the pending queue is bounded.
	time.Sleep(20 * time.Millisecond)
	if got := w.BufferedCount(); got > defaultPendingCapacity {
		t.Fatalf("pending queue exceeded bound: %d", got)
	}
	if err := w.Close(); err == nil {
		t.Fatal("expected Close to report persistent write failure/pending events")
	}
	if got := w.BufferedCount(); got > defaultPendingCapacity {
		t.Fatalf("pending queue exceeded bound after Close: %d", got)
	}
}

func TestBatchWriter_CloseIsIdempotent(t *testing.T) {
	sink := &batchTestSink{}
	w := NewBatchWriter(sink, 10, time.Hour)
	w.Append(&Event{RequestID: "once"})
	first := w.Close()
	second := w.Close()
	if first != nil || second != nil {
		t.Fatalf("expected idempotent successful Close, got %v and %v", first, second)
	}
	sink.mu.Lock()
	closed := sink.closed
	sink.mu.Unlock()
	if closed != 1 {
		t.Fatalf("expected sink Close once, got %d", closed)
	}
}

func TestBatchWriter_ConcurrentAppendFlushClose(t *testing.T) {
	sink := &batchTestSink{}
	w := NewBatchWriter(sink, 8, time.Millisecond)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				w.Append(&Event{RequestID: "concurrent"})
			}
		}()
	}
	wg.Add(1)
	go func() { defer wg.Done(); time.Sleep(2 * time.Millisecond); _ = w.Close() }()
	wg.Wait()
	if err := w.Close(); err != nil {
		t.Fatalf("second Close failed: %v", err)
	}
}

// AuditLogHook tests
func TestAuditLogHook_AllowAction(t *testing.T) {
	sink := NewInMemorySink()
	w := NewBatchWriter(sink, 10, 1*time.Hour)
	defer func() { _ = w.Close() }()
	hook := NewAuditLogHook(w)

	env := domain.NewRequestEnvelope(context.Background(), nil)
	env.Envelope = &domain.RequestEnvelope{RequestID: "req-1"}
	env.TenantID = "tenant-a"
	if err := hook.Execute(context.Background(), env); err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if got := w.BufferedCount(); got != 1 {
		t.Errorf("expected 1 buffered, got %d", got)
	}
}

func TestAuditLogHook_DenyAction(t *testing.T) {
	sink := NewInMemorySink()
	w := NewBatchWriter(sink, 100, 1*time.Hour)
	defer func() { _ = w.Close() }()
	hook := NewAuditLogHook(w)

	env := domain.NewRequestEnvelope(context.Background(), nil)
	env.Envelope = &domain.RequestEnvelope{RequestID: "req-1"}
	env.Error = &testError{msg: "blocked"}
	if err := hook.Execute(context.Background(), env); err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	_ = w.Close()
	events := sink.Events()
	if len(events) != 1 {
		t.Fatalf("expected 1 event, got %d", len(events))
	}
	if events[0].Action != "deny" {
		t.Errorf("expected action 'deny', got %q", events[0].Action)
	}
	if events[0].Error == "" {
		t.Error("expected error in event")
	}
}

func TestAuditLogHook_ModifyAction(t *testing.T) {
	sink := NewInMemorySink()
	w := NewBatchWriter(sink, 100, 1*time.Hour)
	defer func() { _ = w.Close() }()
	hook := NewAuditLogHook(w)

	env := domain.NewRequestEnvelope(context.Background(), nil)
	env.Envelope = &domain.RequestEnvelope{RequestID: "req-1"}
	env.StatusCode = 200
	if err := hook.Execute(context.Background(), env); err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	_ = w.Close()
	events := sink.Events()
	if events[0].Action != "modify" {
		t.Errorf("expected action 'modify', got %q", events[0].Action)
	}
}

type testError struct{ msg string }

func (e *testError) Error() string { return e.msg }

// ============================================================================
// 源 audit/audit_test.go 迁移过来的测试（EventBuilder / StreamCapture / Sinks）
// ============================================================================

func TestEventBuilder_Basic(t *testing.T) {
	e := NewEvent().
		ClientModel("gpt-4o").
		OutboundModel("gpt-4o-2024-08-06").
		Provider(1).
		Credential(5).
		Success(true).
		Latency(150*time.Millisecond).
		Tokens(100, 50).
		Build()

	if e.ClientModel != "gpt-4o" {
		t.Fatalf("expected gpt-4o, got %s", e.ClientModel)
	}
	if !e.Success {
		t.Fatal("expected success")
	}
	if e.LatencyMs != 150 {
		t.Fatalf("expected 150ms, got %d", e.LatencyMs)
	}
	if e.PromptTokens != 100 || e.CompletionToken != 50 {
		t.Fatalf("expected 100/50, got %d/%d", e.PromptTokens, e.CompletionToken)
	}
	if e.RequestID == "" {
		t.Fatal("expected non-empty request_id")
	}
}

func TestEventBuilder_Failure(t *testing.T) {
	e := NewEvent().
		ClientModel("test").
		Success(false).
		ErrorKind("upstream_down").
		FailureStage("upstream_call").
		Build()

	if e.Success {
		t.Fatal("expected failure")
	}
	if e.ErrorKind != "upstream_down" {
		t.Fatalf("expected upstream_down, got %s", e.ErrorKind)
	}
	if e.FailureStage != "upstream_call" {
		t.Fatalf("expected upstream_call, got %s", e.FailureStage)
	}
}

func TestStreamCapture(t *testing.T) {
	sc := NewStreamCapture()
	sc.RecordChunk([]byte("hello"))
	sc.RecordChunk([]byte("world"))
	sc.RecordDone()

	count, ttfb, done, interrupted, checksum := sc.Snapshot()
	if count != 2 {
		t.Fatalf("expected 2 chunks, got %d", count)
	}
	if ttfb < 0 {
		t.Fatal("expected non-negative ttfb")
	}
	if !done {
		t.Fatal("expected done")
	}
	if interrupted {
		t.Fatal("expected not interrupted")
	}
	if len(checksum) != 64 {
		t.Fatalf("expected 64-char checksum, got %d", len(checksum))
	}
}

func TestStreamCapture_Interrupted(t *testing.T) {
	sc := NewStreamCapture()
	sc.RecordChunk([]byte("data"))
	sc.MarkInterrupted()

	_, _, _, interrupted, _ := sc.Snapshot()
	if !interrupted {
		t.Fatal("expected interrupted")
	}
}

func TestEventBuilder_StreamMetrics(t *testing.T) {
	sc := NewStreamCapture()
	sc.RecordChunk([]byte("chunk1"))
	sc.RecordChunk([]byte("chunk2"))
	sc.RecordDone()

	e := NewEvent().
		ClientModel("test").
		Stream(true).
		StreamMetrics(sc).
		Build()

	if e.StreamChunkCount != 2 {
		t.Fatalf("expected 2 chunks, got %d", e.StreamChunkCount)
	}
	if !e.StreamDone {
		t.Fatal("expected stream_done")
	}
}

func TestEventBuilder_StreamMetricsNil(t *testing.T) {
	e := NewEvent().StreamMetrics(nil).Build()
	if e.StreamChunkCount != 0 {
		t.Fatal("expected 0 chunks for nil capture")
	}
}

func TestStreamCapture_ObservePayload(t *testing.T) {
	sc := NewStreamCapture()
	sc.ObservePayload(`{"delta":"hel"}`, "", false)
	sc.ObservePayload(`{"delta":"lo"}`, "stop", false)
	sc.ObservePayload("[DONE]", "", true)

	m := sc.SummaryAsMap()
	if m["stream_chunk_count"].(int) != 2 {
		t.Errorf("expected 2 chunks, got %v", m["stream_chunk_count"])
	}
	if m["stream_done_received"].(bool) != true {
		t.Error("expected done_received=true")
	}
	if m["stream_interrupted"].(bool) != false {
		t.Error("expected interrupted=false")
	}
	if m["upstream_finish_reason"].(string) != "stop" {
		t.Errorf("expected upstream_finish_reason=stop, got %v", m["upstream_finish_reason"])
	}
	if _, present := m["failure_detail_code"]; present {
		t.Errorf("failure_detail_code should NOT be set for a normal stop finish, got %v", m["failure_detail_code"])
	}
	if _, ok := m["stream_first_chunk_ms"]; !ok {
		t.Error("expected first_chunk_ms to be set")
	}
	if _, ok := m["response_checksum"]; !ok {
		t.Error("expected checksum to be set")
	}
}

func TestStreamCapture_ObserveUsage(t *testing.T) {
	sc := NewStreamCapture()
	pt := 100
	ct := 50
	cr := 80
	cw := 20
	sc.ObserveUsage(&pt, &ct, &cr, &cw)

	m := sc.SummaryAsMap()
	if m["prompt_tokens"].(int) != 100 {
		t.Errorf("expected prompt_tokens=100, got %v", m["prompt_tokens"])
	}
	if m["completion_tokens"].(int) != 50 {
		t.Errorf("expected completion_tokens=50, got %v", m["completion_tokens"])
	}
	if m["cache_read_tokens"].(int) != 80 {
		t.Errorf("expected cache_read_tokens=80, got %v", m["cache_read_tokens"])
	}
	if m["cache_write_tokens"].(int) != 20 {
		t.Errorf("expected cache_write_tokens=20, got %v", m["cache_write_tokens"])
	}
}

func TestStreamCapture_NetworkErrorPublishesFailureDetailCode(t *testing.T) {
	sc := NewStreamCapture()
	sc.MarkInterruptedWithReason("network_error")

	m := sc.SummaryAsMap()
	if got := m["failure_detail_code"]; got != "network_error" {
		t.Fatalf("failure_detail_code = %v, want network_error", got)
	}
}

// TestStreamCapture_EmptyResponseFamilyPublishesFailureDetailCode 钉死空响应族
// 必须进 failure_detail_code 白名单（2026-09-29 审计二十一轮）：四座桥都以
// MarkInterruptedWithReason 上报「上游 200 零内容」，白名单缺席时
// streamErrorKindForDetailCode 落兜底 stream_error 且空响应指标恒零。
func TestStreamCapture_EmptyResponseFamilyPublishesFailureDetailCode(t *testing.T) {
	for _, code := range []string{
		"anthropic_empty_response",
		"openai_empty_response",
		"empty_stream_no_content",
		"early_empty_detection",
	} {
		sc := NewStreamCapture()
		sc.MarkInterruptedWithReason(code)

		m := sc.SummaryAsMap()
		if got := m["failure_detail_code"]; got != code {
			t.Errorf("failure_detail_code = %v, want %s", got, code)
		}
	}
}

func TestStreamCapture_MarkInterruptedWithReason(t *testing.T) {
	sc := NewStreamCapture()
	sc.ObservePayload("data", "", false)
	sc.MarkInterruptedWithReason("stream_timeout")

	m := sc.SummaryAsMap()
	if m["stream_interrupted"].(bool) != true {
		t.Error("expected interrupted=true")
	}
	if m["upstream_finish_reason"].(string) != "stream_timeout" {
		t.Errorf("expected upstream_finish_reason=stream_timeout, got %v", m["upstream_finish_reason"])
	}
	if m["failure_detail_code"].(string) != "stream_timeout" {
		t.Errorf("expected reason=stream_timeout, got %v", m["failure_detail_code"])
	}
}

// TestStreamCapture_FinalFinishReason documents the getter that stream.go,
// anthropic_stream.go, responses_stream.go, and responses_bridge.go use to
// distinguish a minimax-style "EOF without [DONE] after finish_reason" from
// a true stream interruption. Without this signal, every long-context chat
// on upstreams that drop the terminal sentinel triggers survival retries
// that burn the full upstream_timeout budget.
func TestStreamCapture_FinalFinishReason(t *testing.T) {
	sc := NewStreamCapture()

	if got := sc.FinalFinishReason(); got != "" {
		t.Errorf("fresh capture: expected empty FinalFinishReason, got %q", got)
	}

	sc.ObserveChunk(&ir.StreamChunk{Type: ir.ChunkTypeDelta})
	if got := sc.FinalFinishReason(); got != "" {
		t.Errorf("after non-finish chunk: expected empty, got %q", got)
	}

	sc.ObserveChunk(&ir.StreamChunk{Type: ir.ChunkTypeDelta, FinishReason: "stop"})
	if got := sc.FinalFinishReason(); got != "stop" {
		t.Errorf("after finish_reason=stop: expected \"stop\", got %q", got)
	}

	sc.ObserveChunk(&ir.StreamChunk{Type: ir.ChunkTypeDone, FinishReason: "stop"})
	if got := sc.FinalFinishReason(); got != "stop" {
		t.Errorf("after Done chunk: expected \"stop\" preserved, got %q", got)
	}

	var nilSC *StreamCapture
	if got := nilSC.FinalFinishReason(); got != "" {
		t.Errorf("nil receiver: expected empty, got %q", got)
	}
}

// TestStreamCapture_TextContentSnapshot documents the getter that the
// failure-row writer uses to persist partial upstream text when a
// streaming request is interrupted mid-flight (eof_without_done,
// stream_timeout, client_disconnected, …). Without this getter, the
// failure row's response_body column is always NULL for streaming
// failures and post-mortem analysis loses the model output that was
// already received.
func TestStreamCapture_TextContentSnapshot(t *testing.T) {
	sc := NewStreamCapture()

	if got := sc.TextContentSnapshot(); got != "" {
		t.Errorf("fresh capture: expected empty, got %q", got)
	}
	if got := sc.PreviewSnapshot(); got != "" {
		t.Errorf("fresh capture preview: expected empty, got %q", got)
	}

	sc.ObserveChunk(&ir.StreamChunk{Type: ir.ChunkTypeDelta, Delta: &ir.StreamDelta{Content: "hello "}})
	sc.ObserveChunk(&ir.StreamChunk{Type: ir.ChunkTypeDelta, Delta: &ir.StreamDelta{Content: "world"}})
	sc.MarkInterruptedWithReason("stream_timeout")

	if got := sc.TextContentSnapshot(); got != "hello world" {
		t.Errorf("after two deltas + interrupted: expected \"hello world\", got %q", got)
	}
	if !strings.Contains(sc.PreviewSnapshot(), "hello") {
		t.Errorf("preview should contain partial wire bytes, got %q", sc.PreviewSnapshot())
	}

	var nilSC *StreamCapture
	if got := nilSC.TextContentSnapshot(); got != "" {
		t.Errorf("nil TextContentSnapshot: expected empty, got %q", got)
	}
	if got := nilSC.PreviewSnapshot(); got != "" {
		t.Errorf("nil PreviewSnapshot: expected empty, got %q", got)
	}
}

func TestStreamCapture_PreviewTruncation(t *testing.T) {
	sc := NewStreamCapture()
	longPayload := ""
	for i := 0; i < 300; i++ {
		longPayload += "x"
	}
	for i := 0; i < 10; i++ {
		sc.ObservePayload(longPayload, "", false)
	}
	m := sc.SummaryAsMap()
	preview := m["response_preview"].(string)
	if len(preview) > 2048 {
		t.Errorf("preview should be capped at 2048, got %d", len(preview))
	}
}

func TestLogSink(t *testing.T) {
	sink := &LogSink{}
	e := NewEvent().ClientModel("test").Success(true).Build()
	sink.Emit(context.Background(), e)
	// Also exercise Write + Close to satisfy the unified Sink interface.
	if err := sink.Write([]*Event{&e}); err != nil {
		t.Fatalf("Write failed: %v", err)
	}
	if err := sink.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
}

func TestJSONSink(t *testing.T) {
	sink := NewJSONSink(5)

	for i := 0; i < 10; i++ {
		sink.Emit(context.Background(), NewEvent().ClientModel("test").Build())
	}

	if sink.Count() != 5 {
		t.Fatalf("expected 5 (capped), got %d", sink.Count())
	}

	recent := sink.Recent(3)
	if len(recent) != 3 {
		t.Fatalf("expected 3 recent, got %d", len(recent))
	}

	data := sink.RecentJSON(2)
	if !strings.HasPrefix(string(data), "[") {
		t.Fatalf("expected JSON array, got %s", string(data[:20]))
	}

	var parsed []Event
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("failed to parse JSON: %v", err)
	}
	if len(parsed) != 2 {
		t.Fatalf("expected 2 parsed events, got %d", len(parsed))
	}
}

func TestMultiSink(t *testing.T) {
	s1 := NewJSONSink(100)
	s2 := NewJSONSink(100)
	multi := NewMultiSink(s1, s2)

	e := NewEvent().ClientModel("multi-test").Success(true).Build()
	multi.Emit(context.Background(), e)

	if s1.Count() != 1 || s2.Count() != 1 {
		t.Fatalf("expected 1/1, got %d/%d", s1.Count(), s2.Count())
	}
}

func TestMultiSink_Concurrent(t *testing.T) {
	sink := NewJSONSink(10000)
	multi := NewMultiSink(sink)

	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			multi.Emit(context.Background(), NewEvent().ClientModel("concurrent").Build())
		}()
	}
	wg.Wait()

	if sink.Count() != 100 {
		t.Fatalf("expected 100, got %d", sink.Count())
	}
}

func TestComputeRequestChecksum(t *testing.T) {
	cs1 := ComputeRequestChecksum("gpt-4o", []byte(`{"messages":[]}`))
	cs2 := ComputeRequestChecksum("gpt-4o", []byte(`{"messages":[]}`))
	cs3 := ComputeRequestChecksum("gpt-4o", []byte(`{"messages":[{"role":"user","content":"hi"}]}`))

	if cs1 != cs2 {
		t.Fatal("same input should produce same checksum")
	}
	if cs1 == cs3 {
		t.Fatal("different input should produce different checksum")
	}
	if len(cs1) != 64 {
		t.Fatalf("expected 64-char hex, got %d", len(cs1))
	}
}

func TestEventBuilder_RequestChecksum(t *testing.T) {
	e := NewEvent().RequestChecksum([]byte("test body")).Build()
	if len(e.RequestChecksum) != 64 {
		t.Fatalf("expected 64-char checksum, got %d chars", len(e.RequestChecksum))
	}
}

func TestEventBuilder_AllFields(t *testing.T) {
	e := NewEvent().
		RequestID("req-123").
		TenantID("tenant-1").
		ApplicationID(2).
		APIKeyID(5).
		ClientModel("claude-3.5").
		OutboundModel("claude-3-5-sonnet").
		ResolutionPath("canonical").
		CanonicalName("claude-3.5").
		IdentityHash("abc123").
		ClientProfile("cursor").
		Stream(true).
		Provider(3).
		Credential(7).
		Success(true).
		Latency(200*time.Millisecond).
		Tokens(50, 25).
		Cost(0.003).
		TransformRule("rule_1").
		Build()

	if e.RequestID != "req-123" {
		t.Fatal("request_id mismatch")
	}
	if e.TenantID != "tenant-1" {
		t.Fatal("tenant_id mismatch")
	}
	if e.ApplicationID != 2 {
		t.Fatal("application_id mismatch")
	}
	if e.APIKeyID != 5 {
		t.Fatal("api_key_id mismatch")
	}
	if e.CostUSD != 0.003 {
		t.Fatal("cost mismatch")
	}
	if e.TransformRule != "rule_1" {
		t.Fatal("transform_rule mismatch")
	}

	data, err := json.Marshal(e)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}
	var decoded Event
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if decoded.ClientModel != "claude-3.5" {
		t.Fatal("round-trip client_model mismatch")
	}
}

func TestExtractDeltaText(t *testing.T) {
	cases := []struct {
		name    string
		payload string
		want    string
	}{
		{
			name:    "content delta",
			payload: `{"choices":[{"index":0,"delta":{"content":"hello","role":"assistant"}}]}`,
			want:    "hello",
		},
		{
			name:    "role only (no content)",
			payload: `{"choices":[{"index":0,"delta":{"role":"assistant"}}]}`,
			want:    "",
		},
		{
			name:    "empty content",
			payload: `{"choices":[{"index":0,"delta":{"content":"","role":"assistant"}}]}`,
			want:    "",
		},
		{
			name:    "not data line",
			payload: `not json`,
			want:    "",
		},
		{
			name:    "no choices",
			payload: `{"model":"x"}`,
			want:    "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := extractDeltaText(tc.payload); got != tc.want {
				t.Errorf("extractDeltaText(%q) = %q, want %q", tc.payload, got, tc.want)
			}
		})
	}
}

func TestExtractDeltaToolText(t *testing.T) {
	cases := []struct {
		name    string
		payload string
		want    string
	}{
		{
			name:    "single tool call with name and args",
			payload: `{"choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"id":"call_1","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"BJ\"}"}}]}}]}`,
			want:    "[tool:get_weather] {\"city\":\"BJ\"}",
		},
		{
			name:    "tool call with args only (subsequent chunk)",
			payload: `{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"foo\""}}]}}]}`,
			want:    "\"foo\"",
		},
		{
			name:    "no tool calls",
			payload: `{"choices":[{"index":0,"delta":{"content":"hi"}}]}`,
			want:    "",
		},
		{
			name:    "empty tool_calls array",
			payload: `{"choices":[{"index":0,"delta":{"tool_calls":[]}}]}`,
			want:    "",
		},
		{
			name:    "tool call without function name",
			payload: `{"choices":[{"index":0,"delta":{"tool_calls":[{"id":"x","function":{"arguments":"{}"}}]}}]}`,
			want:    "{}",
		},
		{
			name:    "invalid json",
			payload: `{`,
			want:    "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := extractDeltaToolText(tc.payload); got != tc.want {
				t.Errorf("extractDeltaToolText(%q) = %q, want %q", tc.payload, got, tc.want)
			}
		})
	}
}

func TestStreamCapture_ToolCalls(t *testing.T) {
	sc := NewStreamCapture()
	sc.ObservePayload(
		`{"choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"id":"c1","type":"function","function":{"name":"terminal","arguments":"{\"command\":"}}]}}]}`,
		"", false)
	sc.ObservePayload(
		`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"ls\""}}]}}]}`,
		"", false)
	sc.ObservePayload("[DONE]", "", true)

	m := sc.SummaryAsMap()
	text, ok := m["stream_text_content"].(string)
	if !ok || text == "" {
		t.Fatalf("expected non-empty stream_text_content for tool_calls, got %v", m["stream_text_content"])
	}
	if !strings.Contains(text, "[tool:terminal]") {
		t.Errorf("expected tool name in textContent, got %q", text)
	}
	if !strings.Contains(text, "ls") {
		t.Errorf("expected args in textContent, got %q", text)
	}
	if m["stream_done_received"].(bool) != true {
		t.Error("expected done_received=true")
	}
}

func TestStreamCapture_LongStreamContent(t *testing.T) {
	sc := NewStreamCapture()
	chunk := strings.Repeat("a", 500)
	for i := 0; i < 400; i++ {
		sc.ObservePayload(
			`{"choices":[{"index":0,"delta":{"content":"`+chunk+`"}}]}`,
			"", false)
	}
	m := sc.SummaryAsMap()
	text := m["stream_text_content"].(string)
	if len(text) > maxTextContentBytes {
		t.Errorf("textContent should be capped at %d bytes, got %d", maxTextContentBytes, len(text))
	}
	if len(text) < 100*1024 {
		t.Errorf("expected textContent to reach >=100 KiB, got %d bytes", len(text))
	}
}

func TestStreamCapture_CapEnforced(t *testing.T) {
	sc := NewStreamCapture()
	chunk := strings.Repeat("x", 1000)
	for i := 0; i < 3000; i++ {
		sc.ObservePayload(
			`{"choices":[{"index":0,"delta":{"content":"`+chunk+`"}}]}`,
			"", false)
	}
	m := sc.SummaryAsMap()
	text := m["stream_text_content"].(string)
	if len(text) != maxTextContentBytes {
		t.Errorf("expected textContent to be capped at exactly %d bytes, got %d", maxTextContentBytes, len(text))
	}
}

func TestExtractDeltaReasoningText(t *testing.T) {
	cases := []struct {
		name    string
		payload string
		want    string
	}{
		{
			name:    "reasoning_content present",
			payload: `{"choices":[{"index":0,"delta":{"reasoning_content":"Let me think about this."}}]}`,
			want:    "Let me think about this.",
		},
		{
			name:    "no reasoning_content",
			payload: `{"choices":[{"index":0,"delta":{"content":"answer"}}]}`,
			want:    "",
		},
		{
			name:    "both content and reasoning",
			payload: `{"choices":[{"index":0,"delta":{"reasoning_content":"reasoning","content":"answer"}}]}`,
			want:    "reasoning",
		},
		{
			name:    "empty reasoning",
			payload: `{"choices":[{"index":0,"delta":{"reasoning_content":""}}]}`,
			want:    "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := extractDeltaReasoningText(tc.payload); got != tc.want {
				t.Errorf("extractDeltaReasoningText(%q) = %q, want %q", tc.payload, got, tc.want)
			}
		})
	}
}

func TestStreamCapture_ReasoningContent(t *testing.T) {
	sc := NewStreamCapture()
	sc.ObservePayload(
		`{"choices":[{"index":0,"delta":{"reasoning_content":"Step 1: I should think."}}]}`,
		"", false)
	sc.ObservePayload(
		`{"choices":[{"index":0,"delta":{"content":"The answer is 42."}}]}`,
		"", false)

	m := sc.SummaryAsMap()
	text := m["stream_text_content"].(string)
	if !strings.Contains(text, "<reasoning>") {
		t.Errorf("expected <reasoning> marker in textContent, got %q", text)
	}
	if !strings.Contains(text, "</reasoning>") {
		t.Errorf("expected </reasoning> marker in textContent, got %q", text)
	}
	if !strings.Contains(text, "Step 1: I should think.") {
		t.Errorf("expected reasoning text, got %q", text)
	}
	if !strings.Contains(text, "The answer is 42.") {
		t.Errorf("expected answer text, got %q", text)
	}
}

func TestStreamCapture_Reset(t *testing.T) {
	sc := NewStreamCapture()
	chunk := &ir.StreamChunk{
		Type: ir.ChunkTypeDelta,
		Delta: &ir.StreamDelta{ToolCalls: []ir.StreamToolCallDelta{{
			Index: 0, ID: "call_reset", Type: "function", Name: "tool", Arguments: "{}",
		}}},
	}
	sc.ObserveChunk(chunk)
	if _, ok := sc.SummaryAsMap()["tool_calls"]; !ok {
		t.Fatal("expected tool calls before reset")
	}

	sc.ObservePayload(
		`{"choices":[{"index":0,"delta":{"content":"first attempt"}}]}`,
		"", false)

	pt := 100
	ct := 50
	sc.ObserveUsage(&pt, &ct, nil, nil)
	sc.MarkInterruptedWithReason("stream_timeout")

	m := sc.SummaryAsMap()
	if m["stream_chunk_count"].(int) != 2 {
		t.Errorf("expected 2 chunks before reset, got %v", m["stream_chunk_count"])
	}
	if _, ok := m["stream_text_content"]; !ok {
		t.Error("expected textContent before reset")
	}

	sc.Reset()

	m2 := sc.SummaryAsMap()
	if m2["stream_chunk_count"].(int) != 0 {
		t.Errorf("expected 0 chunks after reset, got %v", m2["stream_chunk_count"])
	}
	if _, ok := m2["stream_text_content"]; ok {
		t.Error("expected no textContent after reset")
	}
	if m2["stream_interrupted"].(bool) != false {
		t.Error("expected interrupted=false after reset")
	}
	if m2["stream_done_received"].(bool) != false {
		t.Error("expected done_received=false after reset")
	}
	if _, ok := m2["tool_calls"]; ok {
		t.Error("expected tool_calls to be cleared after reset")
	}

	sc.ObservePayload(
		`{"choices":[{"index":0,"delta":{"content":"second attempt"}}]}`,
		"", false)
	m3 := sc.SummaryAsMap()
	text := m3["stream_text_content"].(string)
	if !strings.Contains(text, "second attempt") {
		t.Errorf("expected textContent after reset+observe, got %q", text)
	}
}

// TestStreamCapture_Reset_PreservesFinalFinish verifies that Reset()
// preserves the diagnostic terminal reason (finalFinish) across the
// executor's mid-request credential failover. Without this guarantee,
// attempt-1 first_byte_timeout followed by an attempt-2 success leaves
// the deferred client-disconnect probe with an empty
// upstream_finish_reason, so it falls back to r.Context().Err() and
// mislabels the supplier-side timeout as a client cancel.
//
// 2026-08-10 fix: Reset() now keeps finalFinish (and only clears
// chunk-counting / textContent / checksums).
func TestStreamCapture_Reset_PreservesFinalFinish(t *testing.T) {
	sc := NewStreamCapture()
	sc.MarkInterruptedWithReason("first_byte_timeout")
	if got := sc.SummaryAsMap()["upstream_finish_reason"]; got != "first_byte_timeout" {
		t.Fatalf("preflight: upstream_finish_reason must be first_byte_timeout, got %v", got)
	}

	// Mid-request credential failover: executor calls Reset() so the
	// next attempt starts with clean chunk counts / textContent /
	// checksums. Without the fix the terminal reason is wiped.
	sc.Reset()

	m := sc.SummaryAsMap()
	if got := m["upstream_finish_reason"]; got != "first_byte_timeout" {
		t.Errorf("after Reset(): upstream_finish_reason must still be first_byte_timeout, got %v", got)
	}
	// finalFinish being preserved also means failure_detail_code is
	// preserved (it is derived from finalFinish in SummaryAsMap).
	if got, ok := m["failure_detail_code"]; !ok || got != "first_byte_timeout" {
		t.Errorf("after Reset(): failure_detail_code must still be first_byte_timeout, got %v (ok=%v)", got, ok)
	}
	// And the unrelated counters ARE cleared so the next attempt's
	// metrics are not merged with the failed attempt.
	if m["stream_chunk_count"].(int) != 0 {
		t.Errorf("after Reset(): stream_chunk_count must be 0, got %v", m["stream_chunk_count"])
	}
	if _, ok := m["stream_text_content"]; ok {
		t.Errorf("after Reset(): stream_text_content must be cleared")
	}

	// A successful retry may overwrite finalFinish via ObservePayload
	// (the upstream finish_reason path). That should still work
	// normally because the underlying MarkInterruptedWithReason sets
	// `interrupted=true, finalized=true`, and the next attempt's
	// ObservePayload only writes finalFinish, not those two flags.
	sc.ObservePayload(
		`{"choices":[{"index":0,"delta":{"content":"retry success"}}]}`,
		"stop", false)
	m2 := sc.SummaryAsMap()
	if got := m2["upstream_finish_reason"]; got != "stop" {
		t.Errorf("after successful retry: upstream_finish_reason must be stop, got %v", got)
	}
	if got := m2["failure_detail_code"]; got != "first_byte_timeout" {
		t.Errorf("after successful retry: failure_detail_code must remain first_byte_timeout, got %v", got)
	}

	sc.MarkInterruptedWithReason("client_cancel")
	m3 := sc.SummaryAsMap()
	if got := m3["failure_detail_code"]; got != "first_byte_timeout" {
		t.Errorf("after later client cancel: first failure must remain first_byte_timeout, got %v", got)
	}
}

// TestStreamCapture_ResetClearsPerAttemptAccumulators pins the 2026-12-29
// (12h audit round) completion of Reset()'s per-attempt clear list:
// DiscardEvents, multimodal token counters, and banked continuation tokens.
// Without this pin, disabling the clears in Reset() leaves every existing
// test green (verified by negative control during the audit re-verification
// round), so a regression would silently merge failed-attempt data into the
// succeeding attempt's audit row again.
func TestStreamCapture_ResetClearsPerAttemptAccumulators(t *testing.T) {
	sc := NewStreamCapture()

	// Populate every per-attempt accumulator.
	reasoning, image, audio, video := 11, 22, 33, 44
	sc.ObserveMultimodalTokens(&reasoning, &image, &audio, &video)
	pt, ct := 100, 50
	sc.ObserveUsage(&pt, &ct, nil, nil)
	sc.BankCurrentUsage() // folds pt/ct into the banked continuation totals
	sc.MarkDiscarded(DiscardEvent{
		Reason: "gate", BufferBytes: 128,
		AttemptNumber: 1, ProviderID: -1, RecordedAt: time.Now(),
	})

	before := sc.SummaryAsMap()
	if before["reasoning_tokens"].(int) != 11 || before["image_tokens"].(int) != 22 {
		t.Fatalf("multimodal tokens must be observable before Reset(): %v", before)
	}
	if before["prompt_tokens"].(int) != 100 {
		t.Fatalf("banked tokens must surface via prompt_tokens before Reset(): %v", before)
	}
	if len(sc.DiscardEventsCopy()) != 1 {
		t.Fatalf("one discard event expected before Reset()")
	}

	sc.Reset()

	after := sc.SummaryAsMap()
	for _, key := range []string{"reasoning_tokens", "image_tokens", "audio_tokens", "video_tokens"} {
		if _, ok := after[key]; ok {
			t.Errorf("after Reset(): %s must be cleared (failed-attempt multimodal usage must not leak into the success row)", key)
		}
	}
	for _, key := range []string{"prompt_tokens", "completion_tokens"} {
		if _, ok := after[key]; ok {
			t.Errorf("after Reset(): %s must be cleared (banked continuation tokens must not leak across attempts)", key)
		}
	}
	if got := len(sc.DiscardEventsCopy()); got != 0 {
		t.Errorf("after Reset(): DiscardEvents must be empty, got %d events", got)
	}

	// Request-level diagnostics stay preserved (KEEP exception, pinned by
	// TestStreamCapture_Reset_PreservesFinalFinish): re-verify the boundary.
	sc.MarkInterruptedWithReason("first_byte_timeout")
	sc.Reset()
	if got := sc.SummaryAsMap()["failure_detail_code"]; got != "first_byte_timeout" {
		t.Errorf("Reset() must keep request-level failure evidence, got %v", got)
	}
}
