package streaming

import (
	"context"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/domains/hooks/observability/telemetry"
	"github.com/kaixuan/llm-gateway-go/domains/session"
)

type blockingProfileEmitter struct {
	called chan context.Context
	block  bool
}

func (b *blockingProfileEmitter) EmitRequestCompleted(ctx context.Context, _ *session.SessionContext, _ string, _ bool, _ int, _ int64) error {
	select {
	case b.called <- ctx:
	default:
	}
	if b.block {
		<-ctx.Done()
	}
	return nil
}

// TestEmitProfileFromLogCtxIsAsyncAndBounded pins the 2026-12-25 fix:
// emitProfileFromLogCtx used to call EmitRequestCompleted synchronously with
// context.Background() on the handler's response tail (PGPublisher runs a DB
// transaction, so pool contention could stall the handler return / chunked
// terminator for tens of seconds). It must return immediately and hand the
// emitter a deadline-bounded context.
func TestEmitProfileFromLogCtxIsAsyncAndBounded(t *testing.T) {
	emitter := &blockingProfileEmitter{called: make(chan context.Context, 1), block: true}
	logCtx := &RequestLogContext{RequestID: "req-profile-async"}
	reqLog := &telemetry.RequestLogEntry{RequestID: "req-profile-async"}

	returned := make(chan struct{})
	go func() {
		emitProfileFromLogCtx(emitter, logCtx, reqLog, true)
		close(returned)
	}()
	select {
	case <-returned:
	case <-time.After(time.Second):
		t.Fatal("emitProfileFromLogCtx blocked on the emitter")
	}

	select {
	case ctx := <-emitter.called:
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("emitter context is not bounded by a deadline")
		}
	case <-time.After(time.Second):
		t.Fatal("emitter was never called")
	}
}
