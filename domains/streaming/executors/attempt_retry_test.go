package executors

import (
	"context"
	"github.com/kaixuan/llm-gateway-go/domains/reconciliation"
	"net/http/httptest"
	"testing"
)

type delayedIntent struct {
	reconciliation.AttemptStore
	calls      int
	dispatched bool
	t          *testing.T
}

func (s *delayedIntent) Prepare(ctx context.Context, a reconciliation.Attempt) error {
	s.calls++
	if a.ID != "same" || ctx.Err() != nil || s.dispatched {
		s.t.Fatal("retry changed identity, expired or late")
	}
	if s.calls == 1 {
		return context.DeadlineExceeded
	}
	return nil
}
func (s *delayedIntent) MarkDispatched(_ context.Context, id string) error {
	if id != "same" || s.calls != 2 {
		s.t.Fatal("dispatch without recovered intent")
	}
	s.dispatched = true
	return nil
}
func TestDelayedIntentBeforeDispatch(t *testing.T) {
	s := &delayedIntent{t: t}
	b := providerAttemptBatch{store: s, initial: reconciliation.Attempt{ID: "same"}}
	b.BeforeAttempt(httptest.NewRequest("POST", "/", nil))
	if !s.dispatched || b.count.Load() != 1 {
		t.Fatal("expected a single upstream attempt")
	}
}
