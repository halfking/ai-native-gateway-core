package telemetry

import (
	"sync"
	"time"
)

// Bound memory independently of tenant, model, request volume and provider text.
// Keep only the five most recent distinct failures per known kind.
type failureWindow struct {
	ids     [5]string
	times   [5]time.Time
	alerted time.Time
}

type failureBursts struct {
	mu      sync.Mutex
	windows map[string]*failureWindow
}

var gatewayFailures failureBursts

func (b *failureBursts) observe(e *RequestLogEntry, now time.Time) bool {
	if e.Success || e.ErrorKind == nil || e.RequestID == "" || len(e.RequestID) > 128 ||
		(e.RequestStatus != nil && *e.RequestStatus != RequestStatusFailure) {
		return false
	}
	kind := *e.ErrorKind
	switch kind {
	case "empty_response", "stream_error", "stream_timeout", "stream_read_error", "eof_without_done",
		"output_policy_blocked", "context_budget_exceeded", "request_processing_timeout", "no_candidate",
		"provider_circuit_open", "transient", "upstream_quota_permanent", "conversion_error":
	default:
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.windows == nil {
		b.windows = make(map[string]*failureWindow)
	}
	w := b.windows[kind]
	if w == nil {
		w = new(failureWindow)
		b.windows[kind] = w
	}
	const window = 5 * time.Minute
	for i, id := range w.ids {
		if id == e.RequestID && now.Sub(w.times[i]) < window {
			return false
		}
	}
	copy(w.ids[1:], w.ids[:])
	copy(w.times[1:], w.times[:])
	w.ids[0], w.times[0] = e.RequestID, now
	oldest := w.times[len(w.times)-1]
	if oldest.IsZero() || now.Sub(oldest) >= window || now.Sub(w.alerted) < window {
		return false
	}
	w.alerted = now
	return true
}
