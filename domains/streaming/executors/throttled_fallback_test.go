package executors

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/domains/dispatch"
	"github.com/kaixuan/llm-gateway-go/errorsx"
	"github.com/kaixuan/llm-gateway-go/provider"
)

// throttled_fallback_test.go —— L3/L4：路由空集节流兜底（设计 D-3）与
// thinking 通道桥接（设计 D-4）。

func rlqCand(id int, routable bool) provider.Candidate {
	return provider.Candidate{
		ProviderID:   id,
		CredentialID: id,
		RawModel:     "m",
		Routable:     routable,
		Tier:         1,
		BillingMode:  "token",
	}
}

// T-3.1..T-3.4: pure fallback selection rules.
func TestThrottledFallbackRefsPure(t *testing.T) {
	qr := dispatch.NewQueuedRequest("rf-pure", "default", "m", httptest.NewRequest("POST", "/", nil).Context(), nil)
	qr.TriedCredentials[9] = struct{}{}

	cands := []provider.Candidate{
		rlqCand(1, true),  // throttled → offered
		rlqCand(2, true),  // not throttled → skipped
		rlqCand(3, false), // DB gate (not routable) → skipped
		rlqCand(9, true),  // already tried → skipped
		rlqCand(4, true),  // throttled → offered, order preserved
	}
	isThrottled := func(id int) bool {
		switch id {
		case 1, 4, 9:
			return true
		default:
			return false
		}
	}

	refs := throttledFallbackRefs(cands, qr, nil, isThrottled)
	if got := refCredentialIDs(refs); !equalIDs(got, []int{1, 4}) {
		t.Fatalf("refs = %v, want [1 4] (throttled+allowed+untried, order kept)", got)
	}

	// No throttled candidate → nil (true no-route stays no-route).
	if refs := throttledFallbackRefs(cands, qr, nil, func(int) bool { return false }); refs != nil {
		t.Fatalf("refs = %v, want nil when nothing is throttled", refCredentialIDs(refs))
	}
	// Probe pin present → fallback disabled.
	pin := 1
	if refs := throttledFallbackRefs(cands, qr, &pin, isThrottled); refs != nil {
		t.Fatalf("refs = %v, want nil when pin is set", refCredentialIDs(refs))
	}
	// Nil predicate → disabled.
	if refs := throttledFallbackRefs(cands, qr, nil, nil); refs != nil {
		t.Fatalf("refs = %v, want nil with nil isThrottled", refCredentialIDs(refs))
	}
}

func newRLQRoutingExecutor(t *testing.T, sm *stateProviderStub) *Executor {
	t.Helper()
	lim := newLimiterForTest()
	t.Cleanup(lim.Stop)
	e := &Executor{
		Circuit:         newCircuitManagerForTest(),
		Limiter:         lim,
		Router:          &Router{StateManager: sm},
		UpstreamTimeout: 5 * time.Second,
		StreamTimeout:   10 * time.Second,
	}
	wireDispatchPipelineForTest(t, e)
	return e
}

// T-3.1 (call site): when the Router filters every candidate out (runtime
// state) but one of them is inside the process-local throttle window, the
// empty route offers that throttled candidate to the dispatcher instead of
// failing no-route. Without the throttle window the same setup stays empty.
func TestDispatchRouteOffersThrottledCandidateWhenRouteEmpty(t *testing.T) {
	sm := newstateProviderStub().
		set(1, "glm-5.3-flash", errorsx.KindAuth).
		set(2, "glm-5.3-flash", errorsx.KindAuth).
		set(3, "glm-5.3-flash", errorsx.KindAuth)
	e := newRLQRoutingExecutor(t, sm)

	cands := []provider.Candidate{
		fpFailoverCandidate(1, "sk-1"),
		fpFailoverCandidate(2, "sk-2"),
		fpFailoverCandidate(3, "sk-3"),
	}
	params := fpFailoverParams(cands)
	ctx := t.Context()
	dctx := &dispatchCtx{
		params:       params,
		candidates:   cands,
		byModel:      mapCandidatesByModel(cands),
		initialModel: "glm-5.3-flash",
		holder:       "caller",
		tTotal:       time.Now(),
	}
	qr := dispatch.NewQueuedRequest("rf-route", "default", "glm-5.3-flash", ctx, dctx)

	// Control: no throttle window → route stays empty (no-route preserved).
	refs, err := e.dispatchRoute(ctx, qr)
	if err != nil {
		t.Fatalf("dispatchRoute(control): %v", err)
	}
	if len(refs) != 0 {
		t.Fatalf("control refs = %v, want empty (no throttle window)", refCredentialIDs(refs))
	}

	// Open the shared throttle window on credential 1 only.
	e.dispatchPipeline.ThrottleRegistry().Throttle(1, 4, 0)
	refs, err = e.dispatchRoute(ctx, qr)
	if err != nil {
		t.Fatalf("dispatchRoute(throttled): %v", err)
	}
	if got := refCredentialIDs(refs); !equalIDs(got, []int{1}) {
		t.Fatalf("throttled fallback refs = %v, want [1]", got)
	}
}

// T-3.5: a non-empty normal route is never extended by the throttled
// fallback (fallback only fills the empty-route hole).
func TestDispatchRouteNonEmptyRouteIsNotExtendedByFallback(t *testing.T) {
	sm := newstateProviderStub().
		set(2, "glm-5.3-flash", errorsx.KindAuth).
		set(3, "glm-5.3-flash", errorsx.KindAuth)
	e := newRLQRoutingExecutor(t, sm)

	cands := []provider.Candidate{
		fpFailoverCandidate(1, "sk-1"), // healthy (router picks it)
		fpFailoverCandidate(2, "sk-2"), // runtime-filtered + throttled
		fpFailoverCandidate(3, "sk-3"), // runtime-filtered, not throttled
	}
	params := fpFailoverParams(cands)
	ctx := t.Context()
	dctx := &dispatchCtx{
		params:       params,
		candidates:   cands,
		byModel:      mapCandidatesByModel(cands),
		initialModel: "glm-5.3-flash",
		holder:       "caller",
		tTotal:       time.Now(),
	}
	qr := dispatch.NewQueuedRequest("rf-route-nonempty", "default", "glm-5.3-flash", ctx, dctx)
	e.dispatchPipeline.ThrottleRegistry().Throttle(2, 4, 0)

	refs, err := e.dispatchRoute(ctx, qr)
	if err != nil {
		t.Fatalf("dispatchRoute: %v", err)
	}
	if got := refCredentialIDs(refs); !equalIDs(got, []int{1}) {
		t.Fatalf("refs = %v, want [1] (fallback must not extend a non-empty route)", got)
	}
}

// L4: queued/retry notices ride the streaming OnNodeJump (thinking) bridge.
func TestBridgeDispatchNoticeQueuedRoutesToThinking(t *testing.T) {
	var got []string
	params := &ExecParams{
		IsStream:          true,
		PreStreamPrepared: true,
		OnNodeJump: func(msg string) {
			got = append(got, msg)
		},
	}
	bridge := bridgeDispatchNotice(params)
	bridge(dispatch.DispatchNotice{
		Kind:    dispatch.NoticeKindQueued,
		Message: "上游供应商限流，正在排队等待（约 5s 后重试，第 1/24 次限流排队）…",
	})
	bridge(dispatch.DispatchNotice{
		Kind:    dispatch.NoticeKindRetry,
		Message: "上游供应商限流等待结束，正在重新尝试…",
	})
	if len(got) != 2 {
		t.Fatalf("OnNodeJump calls = %d, want 2", len(got))
	}
	if !strings.Contains(got[0], "限流") || !strings.Contains(got[1], "限流等待结束") {
		t.Fatalf("thinking messages = %v, want rate-limit queued/resume copy", got)
	}
}
