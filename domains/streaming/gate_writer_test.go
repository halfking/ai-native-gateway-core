package streaming

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// SR-W1 Phase 0B (doc 18 §9.3): with the gate in immediate mode the wire
// bytes must be identical to the legacy path — only commit-state tracking is
// added. These tests pin that guarantee at the component level and end-to-end
// through the real bridges.

func newImmediateGateWriter(protocol ClientProtocol) (*GateWriter, *AttemptCommitGate, *trackingFlusher) {
	f := &trackingFlusher{}
	gate := NewAttemptCommitGate(context.Background(), protocol, NewSerializedStreamWriter(f), GateOptions{Mode: GateModeImmediate})
	return NewGateWriter(gate), gate, f
}

func TestGateWriterImmediateModeByteIdentityWithSplitWrites(t *testing.T) {
	frames := []string{
		"event: message_start\ndata: {\"message\":{}}\n\n",
		"event: content_block_delta\ndata: {\"delta\":{\"type\":\"text_delta\",\"text\":\"hello\"}}\n\n",
		"event: message_delta\ndata: {\"delta\":{\"stop_reason\":\"end_turn\"}}\n\n",
		"event: message_stop\ndata: {}\n\n",
	}
	var legacy strings.Builder
	for _, fr := range frames {
		legacy.WriteString(fr)
	}

	gw, gate, f := newImmediateGateWriter(ProtocolAnthropic)
	// Feed one byte at a time to prove frames split across Write calls are
	// reassembled and emitted in order.
	raw := legacy.String()
	for i := 0; i < len(raw); i++ {
		n, err := gw.Write([]byte(raw[i : i+1]))
		require.NoError(t, err)
		require.Equal(t, 1, n)
	}
	require.NoError(t, gw.Finish())

	assert.Equal(t, legacy.String(), f.buf.String(), "wire bytes must be byte-identical in immediate mode")
	assert.Equal(t, CommitStateTerminal, gate.State(), "gate should track terminal state")
}

func TestGateWriterPendingPartialFrameHeldUntilFinish(t *testing.T) {
	gw, _, f := newImmediateGateWriter(ProtocolOpenAIChat)
	_, err := gw.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"x\"}}]}\n\n"))
	require.NoError(t, err)
	// A partial frame with no terminator yet.
	_, err = gw.Write([]byte("data: {\"choices\""))
	require.NoError(t, err)
	require.Equal(t, "data: {\"choices\":[{\"delta\":{\"content\":\"x\"}}]}\n\n", f.buf.String(),
		"partial frame must not reach the wire before it completes")
	// Bridge Flush calls must not dump the unclassified partial frame.
	gw.Flush()
	require.Equal(t, "data: {\"choices\":[{\"delta\":{\"content\":\"x\"}}]}\n\n", f.buf.String(),
		"Flush must not bypass the gate with pending partial frames")
	// Attempt end: Finish passes the trailing partial frame through unchanged.
	require.NoError(t, gw.Finish())
	assert.Equal(t,
		"data: {\"choices\":[{\"delta\":{\"content\":\"x\"}}]}\n\ndata: {\"choices\"",
		f.buf.String(), "Finish must pass the trailing partial frame through unchanged")
}

// TestGateWriterFinishRoutesThroughGate pins the A-P2-5 hardening: Finish
// must not bypass the gate. In buffered mode the trailing partial frame
// stays in the attempt-local buffer (flushed on Commit, dropped on Discard);
// a discarded attempt refuses trailing bytes instead of writing them to the
// wire.
func TestGateWriterFinishRoutesThroughGate(t *testing.T) {
	f := &trackingFlusher{}
	gate := NewAttemptCommitGate(context.Background(), ProtocolOpenAIChat, NewSerializedStreamWriter(f), GateOptions{Mode: GateModeBuffered})
	gw := NewGateWriter(gate)
	_, err := gw.Write([]byte("data: {\"choices\":[{\"delta\":{\"role\":\"assistant\"}}]}\n\n"))
	require.NoError(t, err)
	_, err = gw.Write([]byte("data: {\"partial\""))
	require.NoError(t, err)
	require.NoError(t, gw.Finish())
	assert.Equal(t, 0, f.buf.Len(), "uncommitted partial must not reach the wire at Finish")
	require.NoError(t, gate.Discard())
	assert.Equal(t, 0, f.buf.Len(), "discarded partial must never reach the wire")

	// A discarded attempt is dead: Finish refuses further trailing bytes.
	_, err = gw.Write([]byte("data: more\n\n"))
	assert.ErrorIs(t, err, ErrAttemptDiscarded)
	assert.ErrorIs(t, gw.Finish(), ErrAttemptDiscarded)
	assert.Equal(t, 0, f.buf.Len())
}

// TestGateWriterFinishPartialFlushesOnCommit complements the discard case:
// the buffered partial frame survives in the attempt buffer and flushes in
// order when the attempt commits.
func TestGateWriterFinishPartialFlushesOnCommit(t *testing.T) {
	f := &trackingFlusher{}
	gate := NewAttemptCommitGate(context.Background(), ProtocolOpenAIChat, NewSerializedStreamWriter(f), GateOptions{Mode: GateModeBuffered})
	gw := NewGateWriter(gate)
	_, err := gw.Write([]byte("data: {\"partial\""))
	require.NoError(t, err)
	require.NoError(t, gw.Finish())
	require.NoError(t, gate.Commit())
	assert.Equal(t, "data: {\"partial\"", f.buf.String())
}

func upstreamSSEServer(t *testing.T, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestGateWriterEndToEndAnthropicPassthroughByteIdentity runs the real
// Anthropic passthrough bridge twice — once into a plain writer (legacy) and
// once through a GateWriter in immediate mode — and requires identical
// bytes plus correct commit-state tracking.
func TestGateWriterEndToEndAnthropicPassthroughByteIdentity(t *testing.T) {
	body := strings.Join([]string{
		"event: message_start\n",
		"data: {\"type\":\"message_start\",\"message\":{\"usage\":{\"output_tokens\":1}}}\n",
		"\n",
		"event: content_block_delta\n",
		"data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"hi\"}}\n",
		"\n",
		"event: message_stop\n",
		"data: {\"type\":\"message_stop\"}\n",
		"\n",
	}, "")
	srv := upstreamSSEServer(t, body)

	// Legacy path.
	resp1, err := http.Get(srv.URL)
	require.NoError(t, err)
	legacy := newBridgeWriter()
	pc1 := newBridgePendingCapturer(1024)
	out1 := StreamAnthropicPassthrough(context.Background(), legacy, resp1, "claude-x", "claude-x", "req-1", nil, pc1)
	require.False(t, out1.Interrupted)

	// Gated path (Phase 0B immediate mode).
	resp2, err := http.Get(srv.URL)
	require.NoError(t, err)
	gw, gate, f := newImmediateGateWriter(ProtocolAnthropic)
	pc2 := newBridgePendingCapturer(1024)
	out2 := StreamAnthropicPassthrough(context.Background(), gw, resp2, "claude-x", "claude-x", "req-1", nil, pc2)
	require.False(t, out2.Interrupted)

	assert.Equal(t, legacy.buf.String(), f.buf.String(),
		"Anthropic passthrough bytes must be identical with the Phase 0B gate")
	assert.Equal(t, CommitStateTerminal, gate.State())
}

// TestGateWriterEndToEndAnthropicToOpenAIByteIdentity runs the
// Anthropic→OpenAI conversion bridge through a GateWriter in immediate mode
// and requires byte-identical output vs the legacy writer.
func TestGateWriterEndToEndAnthropicToOpenAIByteIdentity(t *testing.T) {
	body := strings.Join([]string{
		"event: message_start\n",
		"data: {\"type\":\"message_start\",\"message\":{\"id\":\"m1\",\"model\":\"claude-x\",\"role\":\"assistant\",\"usage\":{\"input_tokens\":3,\"output_tokens\":0}}}\n",
		"\n",
		"event: content_block_delta\n",
		"data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"hey\"}}\n",
		"\n",
		"event: message_delta\n",
		"data: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":2}}\n",
		"\n",
		"event: message_stop\n",
		"data: {\"type\":\"message_stop\"}\n",
		"\n",
	}, "")
	srv := upstreamSSEServer(t, body)

	// ★ 两次 bridge 调用各自取自己的时间戳 ⇒ 可能跨秒 ⇒ 线上字节里的
	//   "created" 字段会不同 ⇒ 逐字比对是一条**假失败**（flake）。
	//   2026-12-05 合入（源自 codex/audit-stream-split 的 ba5c5060）：
	//   判据改成「除 created 之外的字节必须逐字相同」，并顺带钉住
	//   created 必须落在本次运行的 [startedAt, endedAt] 窗口内、
	//   且同一条流的所有 chunk 共享同一个 created。
	startedAt := time.Now().Unix()

	// Legacy path.
	resp1, err := http.Get(srv.URL)
	require.NoError(t, err)
	legacy := httptest.NewRecorder()
	out1 := StreamAnthropicSSEToOpenAI(context.Background(), legacy, resp1, "claude-x", "claude-x", "req-1", nil, nil)
	require.False(t, out1.Interrupted)

	// Gated path.
	resp2, err := http.Get(srv.URL)
	require.NoError(t, err)
	gw, gate, f := newImmediateGateWriter(ProtocolOpenAIChat)
	out2 := StreamAnthropicSSEToOpenAI(context.Background(), gw, resp2, "claude-x", "claude-x", "req-1", nil, nil)
	require.False(t, out2.Interrupted)

	endedAt := time.Now().Unix()
	// Each bridge call owns its timestamp and can start in a different second.
	createdField := regexp.MustCompile(`"created":([0-9]+),"id":`)
	normalizeCreated := func(wire string) string {
		fields := createdField.FindAllStringSubmatch(wire, -1)
		require.NotEmpty(t, fields)
		created, err := strconv.ParseInt(fields[0][1], 10, 64)
		require.NoError(t, err)
		require.GreaterOrEqual(t, created, startedAt)
		require.LessOrEqual(t, created, endedAt)
		for _, field := range fields {
			require.Equal(t, fields[0][1], field[1], "all chunks of one stream share its created timestamp")
		}
		return createdField.ReplaceAllString(wire, `"created":0,"id":`)
	}
	assert.Equal(t, normalizeCreated(legacy.Body.String()), normalizeCreated(f.buf.String()),
		"OpenAI-chat bridge bytes outside the per-stream timestamp must match in immediate mode")
	assert.Equal(t, CommitStateTerminal, gate.State())
}

// SR-07 wiring precondition: when the SurvivalCoordinator already gated the
// writer (per-attempt buffered gate), a bridge's wrapAttemptWriter call must
// REUSE that gate instead of stacking a second one — double gating would
// buffer frames twice and split commit ownership.
func TestWrapAttemptWriterReusesPreGatedWriter(t *testing.T) {
	restore := setAttemptGateForTest(true, GateModeBuffered)
	defer restore()

	inner := &trackingFlusher{}
	sw := NewSerializedStreamWriter(inner)
	gate := NewAttemptCommitGate(context.Background(), ProtocolAnthropic, sw, GateOptions{Mode: GateModeBuffered})
	gw := NewGateWriterWithResponse(gate, nil)

	w2, gate2 := wrapAttemptWriter(context.Background(), gw, ProtocolAnthropic)
	if w2 != gw {
		t.Fatal("already-gated writer must pass through unchanged")
	}
	if gate2 != gate {
		t.Fatal("bridge must reuse the coordinator's gate, not create a second one")
	}
}

// 2026-09-23 (154 build 2234 field evidence): StreamChat…WithVendor wraps the
// (already survival-gated) writer in a connection-monitor decorator BEFORE
// calling wrapAttemptWriter. The reuse fast-path type assert missed behind
// that wrapper, the bridge stacked a SECOND gate, and the §11.6
// TerminalRendered latch landed on the throwaway gate while
// SurvivalCoordinator.renderTerminal consulted the coordinator's own —
// result: two terminal frames + two [DONE] on one wire (20/20 committed
// minimax-m3 breaks). The unwrap loop must see through standard
// Unwrap()-convention decorators.
func TestWrapAttemptWriterReusesPreGatedWriterBehindMonitor(t *testing.T) {
	restore := setAttemptGateForTest(true, GateModeBuffered)
	defer restore()

	inner := &trackingFlusher{}
	sw := NewSerializedStreamWriter(inner)
	gate := NewAttemptCommitGate(context.Background(), ProtocolAnthropic, sw, GateOptions{Mode: GateModeBuffered})
	gw := NewGateWriterWithResponse(gate, nil)

	ctx, monitor := NewConnectionMonitor(context.Background(), httptest.NewRecorder())
	defer monitor.Stop()
	mw := &monitoredResponseWriter{delegate: gw, monitor: monitor}

	w2, gate2 := wrapAttemptWriter(ctx, mw, ProtocolAnthropic)
	if w2 != http.ResponseWriter(mw) {
		t.Fatal("outer writer (with monitor) must be returned so monitoring stays in the write path")
	}
	if gate2 != gate {
		t.Fatal("bridge must reuse the coordinator's gate through the monitor wrapper, not create a second one")
	}
}

// 2026-09-23 批判式复审（b0c77269d 自审）：unwrap 循环在「链上没有
// GateWriter」时把 w 留在了最内层裸 writer 上，新建的 gate 会包住裸
// writer——StreamChat…WithVendor 的非 survival 聊天流（本地/245 主路径）
// 的连接监控装饰层被静默旁路。锁定：not-found 分支必须把装饰链保留在
// 新 gate 的写路径上。
func TestWrapAttemptWriterKeepsDecorationWhenNoGateWriter(t *testing.T) {
	restore := setAttemptGateForTest(true, GateModeBuffered)
	defer restore()

	inner := httptest.NewRecorder()
	ctx, monitor := NewConnectionMonitor(context.Background(), inner)
	defer monitor.Stop()
	mw := &monitoredResponseWriter{delegate: inner, monitor: monitor}

	w2, gate2 := wrapAttemptWriter(ctx, mw, ProtocolAnthropic)
	if gate2 == nil {
		t.Fatal("wrapAttemptWriter must return a gate when enabled")
	}
	gw2, ok := w2.(*GateWriter)
	if !ok {
		t.Fatalf("expected a fresh GateWriter, got %T", w2)
	}
	if gw2.delegate != http.ResponseWriter(mw) {
		t.Fatal("new gate must wrap the OUTER decorated writer — unwrapping to the inner writer bypasses the connection monitor")
	}
}
