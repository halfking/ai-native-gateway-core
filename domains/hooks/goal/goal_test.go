package goal

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/kaixuan/llm-gateway-go/autoroute"
	"github.com/kaixuan/llm-gateway-go/domains/hooks/response"
	"github.com/kaixuan/llm-gateway-go/internal/inferencepath"
)

func TestLocalInferenceRejectsAuxiliaryGoalCalls(t *testing.T) {
	ctx := inferencepath.Pin(context.Background(), []inferencepath.Target{{BaseURL: "http://localhost"}})
	caller := NewChatLLMCaller(autoroute.HTTPLlmCallerConfig{})
	if _, err := caller.CallLLM(ctx, "", nil); err == nil || err.Error() != "goal: local inference cannot use an auxiliary model" {
		t.Fatalf("no local boundary on the goal model: %v", err)
	}
}

// fakeStore is an in-memory GoalStore for testing the hook state machine
// without a database. It implements the AtomicAutoContinue CAS faithfully so
// the continue-budget tests reflect real concurrency behaviour.
type fakeStore struct {
	mu                sync.Mutex
	sessions          map[string]*Session
	autoContinueCount map[string]int
	atomicWonCalls    int
	atomicLostCalls   int
	auditUpdated      bool
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		sessions:          make(map[string]*Session),
		autoContinueCount: make(map[string]int),
	}
}

func (s *fakeStore) seed(sess *Session) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessions[sess.SessionID] = sess
}

func (s *fakeStore) GetSession(_ context.Context, tenantID, sessionID string) (*Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sess, ok := s.sessions[sessionID]; ok && sess.TenantID == tenantID {
		cp := *sess
		return &cp, nil
	}
	return nil, nil
}

func (s *fakeStore) CreateSession(_ context.Context, sess *Session) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessions[sess.SessionID] = sess
	return nil
}

func (s *fakeStore) UpdateSessionState(_ context.Context, tenantID, sessionID string, state State) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sess, ok := s.sessions[sessionID]; ok && sess.TenantID == tenantID {
		sess.State = state
	}
	return nil
}

// CompareAndSetState mirrors PGStore's WHERE state = ANY($4) guard. Terminal
// states (completed/failed) are sticky: once set, the CAS no-ops. An empty
// allowedFrom behaves like a never-transition CAS.
func (s *fakeStore) CompareAndSetState(_ context.Context, tenantID, sessionID string, allowedFrom []State, target State) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.sessions[sessionID]
	if !ok || sess.TenantID != tenantID {
		return false, nil
	}
	if len(allowedFrom) == 0 {
		return false, nil
	}
	for _, st := range allowedFrom {
		if sess.State == st {
			sess.State = target
			return true, nil
		}
	}
	return false, nil
}

func (s *fakeStore) IncrementAutoContinueCount(_ context.Context, tenantID, sessionID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sess, ok := s.sessions[sessionID]; ok && sess.TenantID == tenantID {
		s.autoContinueCount[sessionID]++
		sess.AutoContinueCount++
	}
	return nil
}

func (s *fakeStore) IncrementDecisionCount(context.Context, string, string) error { return nil }

// RecordResponse mirrors PGStore: bump repeat_count when the hash matches the
// stored one, else reset to 1. Tracks the last hash in-memory.
func (s *fakeStore) RecordResponse(_ context.Context, tenantID, sessionID, responseHash string, resetOnProgress bool) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.sessions[sessionID]
	if !ok || sess.TenantID != tenantID {
		return 0, errors.New("session not found")
	}
	if sess.LastResponseHash == responseHash {
		sess.RepeatCount++
	} else if resetOnProgress {
		sess.RepeatCount = 1
	} else {
		sess.RepeatCount++
	}
	sess.LastResponseHash = responseHash
	return sess.RepeatCount, nil
}

// AtomicModelSwitch mirrors PGStore: bump model_switch_count under maxAllowed,
// reset auto_continue_count, record the new model.
func (s *fakeStore) AtomicModelSwitch(_ context.Context, tenantID, sessionID, newModel string, maxAllowed int) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.sessions[sessionID]
	if !ok || sess.TenantID != tenantID {
		return false, errors.New("session not found")
	}
	if maxAllowed > 0 && sess.ModelSwitchCount >= maxAllowed {
		return false, nil
	}
	sess.ModelSwitchCount++
	sess.AutoContinueCount = 0
	sess.CurrentModel = newModel
	return true, nil
}

func (s *fakeStore) UpdateSessionAudit(_ context.Context, tenantID, sessionID string, auditResult []byte) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sess, ok := s.sessions[sessionID]; ok && sess.TenantID == tenantID && len(sess.AuditResult) == 0 {
		sess.AuditResult = auditResult
		s.auditUpdated = true
		return true, nil
	}
	return false, nil
}

// AtomicAutoContinue mirrors PGStore's WHERE auto_continue_count < $2 guard.
func (s *fakeStore) AtomicAutoContinue(_ context.Context, tenantID, sessionID string, maxAllowed int) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sess, ok := s.sessions[sessionID]; !ok || sess.TenantID != tenantID {
		return false, errors.New("session not found")
	}
	cur := s.autoContinueCount[sessionID]
	if cur >= maxAllowed {
		s.atomicLostCalls++
		return false, nil
	}
	s.autoContinueCount[sessionID] = cur + 1
	if sess, ok := s.sessions[sessionID]; ok {
		sess.AutoContinueCount = cur + 1
	}
	s.atomicWonCalls++
	return true, nil
}

func (s *fakeStore) ClaimContinueAttempt(_ context.Context, tenantID, sessionID string, maxAllowed int) (int, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sess, ok := s.sessions[sessionID]; !ok || sess.TenantID != tenantID {
		return 0, false, errors.New("session not found")
	} else if sess.ContinueAttempt >= maxAllowed {
		return 0, false, nil
	} else {
		sess.ContinueAttempt++
		return sess.ContinueAttempt, true, nil
	}
}

func (s *fakeStore) RecordSubAgents(_ context.Context, tenantID, sessionID string, total, completed, pending int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sess, ok := s.sessions[sessionID]; ok && sess.TenantID == tenantID {
		sess.SubAgentsTotal, sess.SubAgentsCompleted, sess.SubAgentsPending = total, completed, pending
	}
	return nil
}

func (s *fakeStore) RecordLastCompletionJudgement(_ context.Context, tenantID, sessionID, judgement string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sess, ok := s.sessions[sessionID]; ok && sess.TenantID == tenantID {
		sess.LastCompletionJudgement = judgement
	}
	return nil
}

// messages it was called with.
type stubLLMCaller struct {
	mu        sync.Mutex
	responses []string
	idx       int
	calls     []stubCall
}

type stubCall struct {
	Model    string
	Messages []map[string]string
}

func (c *stubLLMCaller) CallLLM(_ context.Context, model string, messages []map[string]string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, stubCall{Model: model, Messages: messages})
	if c.idx >= len(c.responses) {
		return "", errors.New("stub: no more canned responses")
	}
	resp := c.responses[c.idx]
	c.idx++
	return resp, nil
}

// newTestHook builds a ModeHook wired with fakes and the keyword detection
// mode so activation + completion don't depend on an LLM endpoint. Tests that
// need to flip a specific config flag (e.g. disable model switching) can just
// mutate hook.config after construction.
func newTestHook(t *testing.T, store GoalStore, llm LLMCaller) *ModeHook {
	t.Helper()
	cfg := ModeConfig{
		Enabled:                true,
		DetectionMode:          ModeKeyword,
		AutoContinueOnPause:    true,
		MaxAutoContinueCount:   3,
		SettingsGetter:         nil, // falls back to config defaults
		UseAutorouteForAudit:   false,
		ModelSwitchOnLoop:      true,
		MaxModelSwitchCount:    2,
		FallbackModels:         []string{"gpt-4o", "claude-3-5-sonnet"},
		RepeatDetectionEnabled: true,
		RepeatThreshold:        3,
		CompletionConfidence:   DefaultCompletionConfidence,
	}
	return &ModeHook{
		config:    cfg,
		db:        store,
		llmCaller: llm,
		detector:  NewCompletionDetector(store, llm),
		history:   NoopHistoryStore(),
	}
}

// ── InterceptNonStream: stop-but-incomplete triggers a continue follow-up ──

func TestInterceptNonStream_StopButIncomplete_InjectsContinue(t *testing.T) {
	store := newFakeStore()
	store.seed(&Session{SessionID: "s1", TenantID: "t1", State: StateActive})

	hook := newTestHook(t, store, nil) // no LLM caller -> keyword-only completion detection

	// finish_reason="stop", content is work-in-progress (no completion keyword),
	// so shouldAutoContinue should fire and inject a "请继续" follow-up.
	body := `{"choices":[{"message":{"role":"assistant","content":"I'm still working on step 2 of the refactor."},"finish_reason":"stop"}]}`
	req := &response.InterceptRequest{
		SessionID:    "s1",
		TenantID:     "t1",
		ResponseBody: []byte(body),
		FinishReason: "stop",
	}

	res, err := hook.InterceptNonStream(context.Background(), req)
	if err != nil {
		t.Fatalf("InterceptNonStream error: %v", err)
	}
	if res == nil {
		t.Fatal("expected a continue follow-up, got nil result")
	}
	if res.Action != "goal_continue" {
		t.Fatalf("Action = %q, want goal_continue", res.Action)
	}
	if len(res.InjectFollowUp) == 0 {
		t.Fatal("InjectFollowUp is empty")
	}
	// The continue budget should have been consumed exactly once.
	if got := store.autoContinueCount["s1"]; got != 1 {
		t.Fatalf("autoContinueCount = %d, want 1", got)
	}
}

func TestInterceptNonStream_ClientCapabilityReturnsContinueSignal(t *testing.T) {
	store := newFakeStore()
	store.seed(&Session{SessionID: "signal-continue", TenantID: "t1", State: StateActive})
	hook := newTestHook(t, store, nil)
	hook.config.ClientSignalEnabled = true
	hook.config.ClientSignalMode = "auto"

	res, err := hook.InterceptNonStream(context.Background(), &response.InterceptRequest{
		SessionID: "signal-continue", TenantID: "t1", FinishReason: "stop",
		ResponseBody:        []byte(`{"choices":[{"message":{"role":"assistant","content":"still working"},"finish_reason":"stop"}]}`),
		ClientSignalAllowed: true,
	})
	if err != nil {
		t.Fatalf("InterceptNonStream error: %v", err)
	}
	if res == nil || res.ClientSignalKind != "gw-continue" {
		t.Fatalf("result=%+v, want gw-continue", res)
	}
	if len(res.InjectFollowUp) != 0 {
		t.Fatalf("signal response must not retain legacy follow-up: %s", res.InjectFollowUp)
	}
	if res.ClientSignalAttempts != 1 {
		t.Fatalf("attempt=%d, want 1", res.ClientSignalAttempts)
	}
}

func TestInterceptNonStream_ClientCapabilityReturnsHandoffSignal(t *testing.T) {
	store := newFakeStore()
	store.seed(&Session{SessionID: "signal-handoff", TenantID: "t1", State: StateActive, ContinueAttempt: 2})
	hook := newTestHook(t, store, nil)
	hook.config.ClientSignalEnabled = true
	hook.config.ClientSignalMode = "auto"
	hook.config.HandoffSignalThresholdTokens = 100

	res, err := hook.InterceptNonStream(context.Background(), &response.InterceptRequest{
		SessionID: "signal-handoff", TenantID: "t1", FinishReason: "stop", TokensUsed: 100,
		ResponseBody:         []byte(`{"choices":[{"message":{"role":"assistant","content":"still working"},"finish_reason":"stop"}]}`),
		ClientSignalAllowed:  true,
		HandoffSignalAllowed: true,
	})
	if err != nil {
		t.Fatalf("InterceptNonStream error: %v", err)
	}
	if res == nil || res.ClientSignalKind != "gw-handoff" {
		t.Fatalf("result=%+v, want gw-handoff", res)
	}
	if res.ClientSignalAttempts != 2 {
		t.Fatalf("handoff must not consume continue budget, attempt=%d", res.ClientSignalAttempts)
	}
	if got := store.sessions["signal-handoff"].ContinueAttempt; got != 2 {
		t.Fatalf("handoff changed continue attempt to %d", got)
	}
}

func TestInterceptNonStream_ClientCapabilityReturnsHandoffOnly(t *testing.T) {
	store := newFakeStore()
	store.seed(&Session{SessionID: "signal-handoff-only", TenantID: "t1", State: StateActive})
	hook := newTestHook(t, store, nil)
	hook.config.ClientSignalEnabled = true
	hook.config.ClientSignalMode = "auto"
	hook.config.HandoffSignalThresholdTokens = 100

	res, err := hook.InterceptNonStream(context.Background(), &response.InterceptRequest{
		SessionID: "signal-handoff-only", TenantID: "t1", FinishReason: "stop", TokensUsed: 100,
		ResponseBody:         []byte(`{"choices":[{"message":{"role":"assistant","content":"still working"},"finish_reason":"stop"}]}`),
		ClientSignalAllowed:  false,
		HandoffSignalAllowed: true,
	})
	if err != nil {
		t.Fatalf("InterceptNonStream error: %v", err)
	}
	if res == nil || res.ClientSignalKind != "gw-handoff" {
		t.Fatalf("result=%+v, want gw-handoff", res)
	}
}

func TestCompletionDetector_PendingSubAgentsBlocksCompletion(t *testing.T) {
	store := newFakeStore()
	detector := NewCompletionDetector(store, nil)
	req := &response.InterceptRequest{
		SessionID: "pending", TenantID: "t1",
		ResponseBody: []byte(`{"choices":[{"message":{"role":"assistant","content":"任务完成，所有文件都已成功重构。"},"finish_reason":"stop"}]}`),
	}
	completed, confidence, reason := detector.IsCompletedWithSubAgents(context.Background(), req, DefaultCompletionConfidence, 1)
	if completed || confidence != 0 || reason != "subagent:pending" {
		t.Fatalf("completed=%t confidence=%v reason=%q, want pending gate", completed, confidence, reason)
	}
}

// ── InterceptNonStream: completed task does NOT continue ────────────────────

func TestInterceptNonStream_Completed_NoContinue(t *testing.T) {
	store := newFakeStore()
	store.seed(&Session{SessionID: "s2", TenantID: "t1", State: StateActive})

	hook := newTestHook(t, store, nil)

	// Keyword "任务完成" + "成功" -> completion detector returns true, so no
	// continue should be injected.
	body := `{"choices":[{"message":{"role":"assistant","content":"任务完成，所有文件都已成功重构。"},"finish_reason":"stop"}]}`
	req := &response.InterceptRequest{
		SessionID:    "s2",
		TenantID:     "t1",
		ResponseBody: []byte(body),
		FinishReason: "stop",
	}

	res, _ := hook.InterceptNonStream(context.Background(), req)
	// With UseAudit=false the hook returns nil after marking
	// completed — definitely no continue.
	if res != nil && res.Action == "goal_continue" {
		t.Fatalf("did not expect a continue for a completed task, got action=%q", res.Action)
	}
	// Session should be marked completed.
	sess, _ := store.GetSession(context.Background(), "t1", "s2")
	if sess.State != StateCompleted {
		t.Fatalf("session state = %q, want completed", sess.State)
	}
}

func TestInterceptNonStream_Completed_AuditEnablementIndependentOfAutoroute(t *testing.T) {
	store := newFakeStore()
	store.seed(&Session{SessionID: "s-audit", TenantID: "t1", State: StateActive})
	hook := newTestHook(t, store, nil)
	hook.config.UseAudit = true
	hook.config.UseAutorouteForAudit = false
	hook.config.FallbackAuditModel = "audit-model"

	body := `{"choices":[{"message":{"role":"assistant","content":"任务完成，所有文件都已成功重构。"},"finish_reason":"stop"}]}`
	res, err := hook.InterceptNonStream(context.Background(), &response.InterceptRequest{
		SessionID: "s-audit", TenantID: "t1", ResponseBody: []byte(body), FinishReason: "stop",
	})
	if err != nil {
		t.Fatalf("InterceptNonStream error: %v", err)
	}
	if res == nil || res.Action != "audit" {
		t.Fatalf("result=%+v, want audit action", res)
	}
	if !strings.Contains(string(res.InjectFollowUp), `"model":"audit-model"`) {
		t.Fatalf("audit follow-up must use fallback model when autoroute is off: %s", res.InjectFollowUp)
	}
}

func TestInterceptStreamEnd_Completed_UseAuditGate(t *testing.T) {
	body := []byte(`{"choices":[{"message":{"role":"assistant","content":"任务完成，所有文件都已成功重构。"},"finish_reason":"stop"}]}`)
	for _, enabled := range []bool{false, true} {
		t.Run(strconv.FormatBool(enabled), func(t *testing.T) {
			store := newFakeStore()
			store.seed(&Session{SessionID: "s-stream", TenantID: "t1", State: StateActive})
			hook := newTestHook(t, store, nil)
			hook.config.UseAudit = enabled
			hook.config.UseAutorouteForAudit = false
			hook.config.FallbackAuditModel = "audit-model"

			res, err := hook.InterceptStreamEnd(context.Background(), &response.StreamMeta{
				SessionID: "s-stream", TenantID: "t1", ResponseBody: body, FinishReason: "stop",
			})
			if err != nil {
				t.Fatalf("InterceptStreamEnd error: %v", err)
			}
			if enabled && (res == nil || res.Action != "audit") {
				t.Fatalf("result=%+v, want audit action", res)
			}
			if !enabled && res != nil {
				t.Fatalf("result=%+v, want nil when audit is disabled", res)
			}
		})
	}
}

// ── Continue budget exhaustion: no follow-up past MaxAutoContinueCount ──────

// Continue budget exhausted with model switching DISABLED → no follow-up
// (the "give up" path). When switching IS enabled, a model rotation happens
// instead — that's covered by TestInterceptNonStream_BudgetExhausted_SwitchesModel.
func TestInterceptNonStream_ContinueBudgetExhausted(t *testing.T) {
	store := newFakeStore()
	store.seed(&Session{SessionID: "s3", TenantID: "t1", State: StateActive, AutoContinueCount: 3})

	hook := newTestHook(t, store, nil)
	hook.config.ModelSwitchOnLoop = false // isolate the no-switch give-up path

	body := `{"choices":[{"message":{"role":"assistant","content":"still going..."},"finish_reason":"length"}]}`
	req := &response.InterceptRequest{
		SessionID:    "s3",
		TenantID:     "t1",
		ResponseBody: []byte(body),
		FinishReason: "length",
	}

	if res, _ := hook.InterceptNonStream(context.Background(), req); res != nil {
		t.Fatalf("expected no follow-up when budget exhausted (switch disabled), got action=%q", res.Action)
	}
}

// ── tool_calls finish_reason does NOT auto-continue (client drives tools) ───

func TestInterceptNonStream_ToolCallsFinish_NoContinue(t *testing.T) {
	store := newFakeStore()
	store.seed(&Session{SessionID: "s4", TenantID: "t1", State: StateActive})

	hook := newTestHook(t, store, nil)

	body := `{"choices":[{"message":{"role":"assistant","content":"calling a tool now"},"finish_reason":"tool_calls"}]}`
	req := &response.InterceptRequest{
		SessionID:    "s4",
		TenantID:     "t1",
		ResponseBody: []byte(body),
		FinishReason: "tool_calls",
	}

	if res, _ := hook.InterceptNonStream(context.Background(), req); res != nil {
		t.Fatalf("expected no continue for tool_calls finish_reason, got action=%q", res.Action)
	}
}

// ── Advisory tool_calls signal (会话优化v4/18 §4) ──────────────────────────
//
// Path 1.5: when goal.client_signal_on_tool_calls is on and the client
// declared the continue capability, a goal turn that ends with
// finish_reason=tool_calls emits a budget-free advisory gw-continue (no
// hint) telling the client the goal is still open.

func TestInterceptNonStream_ToolCalls_AdvisorySignal_WhenEnabled(t *testing.T) {
	store := newFakeStore()
	store.seed(&Session{SessionID: "adv-1", TenantID: "t1", State: StateActive, ContinueAttempt: 1})
	hook := newTestHook(t, store, nil)
	hook.config.ClientSignalOnToolCalls = true
	hook.config.ClientSignalEnabled = true
	hook.config.ClientSignalMode = "auto"

	res, err := hook.InterceptNonStream(context.Background(), &response.InterceptRequest{
		SessionID: "adv-1", TenantID: "t1", FinishReason: "tool_calls", TokensUsed: 9000, ContextWindow: 128000,
		ResponseBody:        []byte(`{"choices":[{"message":{"role":"assistant","content":"calling a tool now"},"finish_reason":"tool_calls"}]}`),
		ClientSignalAllowed: true,
	})
	if err != nil {
		t.Fatalf("InterceptNonStream error: %v", err)
	}
	if res == nil || res.ClientSignalKind != "gw-continue" {
		t.Fatalf("result=%+v, want advisory gw-continue", res)
	}
	if len(res.InjectFollowUp) != 0 {
		t.Fatalf("advisory signal must not trigger the legacy self-call: %s", res.InjectFollowUp)
	}

	var payload map[string]interface{}
	if err := json.Unmarshal(res.ClientSignalPayload, &payload); err != nil {
		t.Fatalf("payload not JSON: %v", err)
	}
	if payload["advisory"] != true {
		t.Fatalf("advisory flag = %v, want true", payload["advisory"])
	}
	if payload["finish_reason"] != "tool_calls" {
		t.Fatalf("finish_reason = %v, want tool_calls", payload["finish_reason"])
	}
	if _, hasHint := payload["hint"]; hasHint {
		t.Fatal("advisory payload must NOT carry a hint (client decides its own continuation)")
	}
	if payload["attempt"] != float64(1) {
		t.Fatalf("attempt = %v, want echoed current value 1", payload["attempt"])
	}
	// Budget-free: neither the continue budget nor the client-signal claim may move.
	if got := store.autoContinueCount["adv-1"]; got != 0 {
		t.Fatalf("advisory signal consumed AtomicAutoContinue budget (%d), want 0", got)
	}
	if store.atomicWonCalls != 0 {
		t.Fatalf("atomicWonCalls = %d, want 0 (no ClaimContinueAttempt)", store.atomicWonCalls)
	}
	if sess, _ := store.GetSession(context.Background(), "t1", "adv-1"); sess.ContinueAttempt != 1 {
		t.Fatalf("ContinueAttempt moved to %d, want unchanged 1", sess.ContinueAttempt)
	}
}

func TestInterceptNonStream_ToolCalls_NoAdvisorySignal_WhenDisabled(t *testing.T) {
	store := newFakeStore()
	store.seed(&Session{SessionID: "adv-2", TenantID: "t1", State: StateActive})
	hook := newTestHook(t, store, nil)
	// ClientSignalOnToolCalls defaults to false; capability is declared but
	// the tenant never opted in.
	res, _ := hook.InterceptNonStream(context.Background(), &response.InterceptRequest{
		SessionID: "adv-2", TenantID: "t1", FinishReason: "tool_calls",
		ResponseBody:        []byte(`{"choices":[{"message":{"role":"assistant","content":"calling a tool now"},"finish_reason":"tool_calls"}]}`),
		ClientSignalAllowed: true,
	})
	if res != nil {
		t.Fatalf("opt-out tenant must keep the historical nil behaviour, got %+v", res)
	}
}

func TestInterceptNonStream_ToolCalls_NoAdvisorySignal_WithoutCapability(t *testing.T) {
	store := newFakeStore()
	store.seed(&Session{SessionID: "adv-3", TenantID: "t1", State: StateActive})
	hook := newTestHook(t, store, nil)
	hook.config.ClientSignalOnToolCalls = true

	// Legacy client: no X-Gw-Capabilities → no signal, and critically no
	// self-call either (the gateway cannot execute the model's tools).
	res, _ := hook.InterceptNonStream(context.Background(), &response.InterceptRequest{
		SessionID: "adv-3", TenantID: "t1", FinishReason: "tool_calls",
		ResponseBody: []byte(`{"choices":[{"message":{"role":"assistant","content":"calling a tool now"},"finish_reason":"tool_calls"}]}`),
	})
	if res != nil {
		t.Fatalf("legacy client must get no advisory signal, got %+v", res)
	}
}

func TestInterceptNonStream_ToolCalls_NoAdvisorySignal_SubAgentsPending(t *testing.T) {
	store := newFakeStore()
	store.seed(&Session{SessionID: "adv-4", TenantID: "t1", State: StateActive, SubAgentsPending: 1})
	hook := newTestHook(t, store, nil)
	hook.config.ClientSignalOnToolCalls = true

	res, _ := hook.InterceptNonStream(context.Background(), &response.InterceptRequest{
		SessionID: "adv-4", TenantID: "t1", FinishReason: "tool_calls",
		ResponseBody:        []byte(`{"choices":[{"message":{"role":"assistant","content":"calling a tool now"},"finish_reason":"tool_calls"}]}`),
		ClientSignalAllowed: true,
	})
	if res != nil {
		t.Fatalf("pending sub-agents mean work is still in flight; want nil, got %+v", res)
	}
}

func TestInterceptNonStream_ToolCalls_NoAdvisorySignal_AfterGiveUp(t *testing.T) {
	store := newFakeStore()
	store.seed(&Session{SessionID: "adv-5", TenantID: "t1", State: StateActive, AutoContinueCount: 3})
	hook := newTestHook(t, store, nil)
	hook.config.ClientSignalOnToolCalls = true
	hook.config.ModelSwitchOnLoop = false // budget exhausted + no switch ⇒ giveUp

	res, _ := hook.InterceptNonStream(context.Background(), &response.InterceptRequest{
		SessionID: "adv-5", TenantID: "t1", FinishReason: "tool_calls",
		ResponseBody:        []byte(`{"choices":[{"message":{"role":"assistant","content":"calling a tool now"},"finish_reason":"tool_calls"}]}`),
		ClientSignalAllowed: true,
	})
	if res != nil {
		t.Fatalf("give-up sessions must not receive advisory frames, got %+v", res)
	}
}

// R34 (2026-09-17): client_signal_mode=handoff suppresses the advisory frame,
// mirroring the regular gw-continue gate (advisory is a continue-flavoured
// signal; a handoff-only tenant must not receive it mid tool loop).
func TestInterceptNonStream_ToolCalls_NoAdvisorySignal_HandoffMode(t *testing.T) {
	store := newFakeStore()
	store.seed(&Session{SessionID: "adv-6", TenantID: "t1", State: StateActive})
	hook := newTestHook(t, store, nil)
	hook.config.ClientSignalOnToolCalls = true
	hook.config.ClientSignalMode = "handoff"

	res, _ := hook.InterceptNonStream(context.Background(), &response.InterceptRequest{
		SessionID: "adv-6", TenantID: "t1", FinishReason: "tool_calls",
		ResponseBody:        []byte(`{"choices":[{"message":{"role":"assistant","content":"calling a tool now"},"finish_reason":"tool_calls"}]}`),
		ClientSignalAllowed: true,
	})
	if res != nil {
		t.Fatalf("handoff-only mode must suppress the advisory frame, got %+v", res)
	}
}

// R34 (2026-09-17): when the loop detector wants a model rotation on a
// tool_calls turn (budget exhausted, switch available), the rotation must take
// precedence over the advisory frame. Without this ordering, a session whose
// every turn ends in tool_calls would emit advisories forever while
// AtomicModelSwitch never runs — starving the switch_budget_exhausted give-up.
func TestInterceptNonStream_ToolCalls_ModelSwitch_PrecedesAdvisory(t *testing.T) {
	store := newFakeStore()
	store.seed(&Session{SessionID: "adv-7", TenantID: "t1", State: StateActive, AutoContinueCount: 3})
	hook := newTestHook(t, store, nil) // ModelSwitchOnLoop=true, FallbackModels set, MaxAutoContinueCount=3
	hook.config.ClientSignalOnToolCalls = true

	res, _ := hook.InterceptNonStream(context.Background(), &response.InterceptRequest{
		SessionID: "adv-7", TenantID: "t1", FinishReason: "tool_calls",
		ResponseBody:        []byte(`{"choices":[{"message":{"role":"assistant","content":"calling a tool now"},"finish_reason":"tool_calls"}]}`),
		ClientSignalAllowed: true,
	})
	if res == nil {
		t.Fatal("budget exhausted + switch available must rotate, got nil")
	}
	if res.ClientSignalKind != "" {
		t.Fatalf("advisory frame must yield to model rotation, got ClientSignalKind=%q", res.ClientSignalKind)
	}
	if res.Action != "goal_model_switch" || len(res.InjectFollowUp) == 0 {
		t.Fatalf("want goal_model_switch follow-up, got action=%q inject=%d bytes", res.Action, len(res.InjectFollowUp))
	}
	sess, _ := store.GetSession(context.Background(), "t1", "adv-7")
	if sess.ModelSwitchCount == 0 {
		t.Fatal("AtomicModelSwitch must actually run when rotation preempts the advisory")
	}
}

// ── Concurrent continues: only one wins the CAS, exactly one follow-up ─────
//
// This exercises the AtomicAutoContinue guard that prevents two concurrent
// requests from each injecting a continue for the same session.
func TestAtomicAutoContinue_OnlyOneWins(t *testing.T) {
	store := newFakeStore()
	store.seed(&Session{SessionID: "s5", TenantID: "t1", State: StateActive})

	const max = 3
	var wg sync.WaitGroup
	var wins int
	var mu sync.Mutex
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			won, _ := store.AtomicAutoContinue(context.Background(), "t1", "s5", max)
			if won {
				mu.Lock()
				wins++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	// Only `max` callers can win (count goes 0->1->2->3, the 4th and 5th lose).
	if wins != max {
		t.Fatalf("concurrent wins = %d, want %d", wins, max)
	}
	if store.atomicLostCalls != 5-max {
		t.Fatalf("lost calls = %d, want %d", store.atomicLostCalls, 5-max)
	}
}

// ── chatLLMCaller request body shape ────────────────────────────────────────

func TestChatLLMCaller_UnconfiguredEndpoint_Errors(t *testing.T) {
	// Zero-value config: endpoint empty. ApplyHTTPLlmCallerDefaults fills
	// timeout/model/client but leaves Endpoint blank, so CallLLM should error.
	cfg := autoroute.HTTPLlmCallerConfig{}
	ApplyHTTPLlmCallerDefaults(&cfg)
	c := NewChatLLMCaller(cfg)
	_, err := c.CallLLM(context.Background(), "auto", []map[string]string{{"role": "user", "content": "hi"}})
	if err == nil {
		t.Fatal("expected error when endpoint unconfigured")
	}
}

// ── HistoryStore parsing helpers ────────────────────────────────────────────

func TestParseRequestMessages(t *testing.T) {
	msgs := parseRequestMessages(`{"messages":[{"role":"user","content":"hello"},{"role":"assistant","content":"hi"}]}`)
	if len(msgs) != 2 {
		t.Fatalf("len = %d, want 2", len(msgs))
	}
	if msgs[0].Role != "user" || msgs[0].Content != "hello" {
		t.Errorf("msg[0] = %+v", msgs[0])
	}
}

func TestParseRequestMessages_Empty(t *testing.T) {
	if got := parseRequestMessages(""); got != nil {
		t.Errorf("expected nil for empty input, got %v", got)
	}
	if got := parseRequestMessages("not json"); got != nil {
		t.Errorf("expected nil for invalid json, got %v", got)
	}
}

func TestParseAssistantReply(t *testing.T) {
	am := parseAssistantReply(`{"choices":[{"message":{"role":"assistant","content":"done"}}]}`)
	if am == nil || am.Content != "done" {
		t.Fatalf("unexpected reply: %+v", am)
	}
	if parseAssistantReply(`{"choices":[]}`) != nil {
		t.Fatal("expected nil for empty choices")
	}
	if parseAssistantReply("") != nil {
		t.Fatal("expected nil for empty body")
	}
}

func TestTruncate(t *testing.T) {
	short := "abc"
	if got := truncate(short, 10); got != short {
		t.Errorf("short string should be unchanged, got %q", got)
	}
	long := "abcdefghij"
	got := truncate(long, 5)
	if len([]rune(got)) <= 5 && !containsRune(got, '…') {
		// truncated output should be shorter and carry the ellipsis marker
		t.Errorf("expected truncation marker, got %q", got)
	}
}

func containsRune(s string, r rune) bool {
	for _, c := range s {
		if c == r {
			return true
		}
	}
	return false
}

func TestFormatHistoryForPrompt(t *testing.T) {
	if got := FormatHistoryForPrompt(nil); got != "(no prior history available)" {
		t.Errorf("empty history = %q", got)
	}
	out := FormatHistoryForPrompt([]HistoryMessage{{Role: "user", Content: "hi"}})
	if out != "user: hi\n\n" {
		t.Errorf("format = %q", out)
	}
}

// ── NoopHistoryStore ────────────────────────────────────────────────────────

func TestNoopHistoryStore(t *testing.T) {
	msgs, err := NoopHistoryStore().FetchBySession(context.Background(), "s", "t", 5)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if msgs != nil {
		t.Fatalf("expected nil msgs, got %v", msgs)
	}
}

// ── Loop detection & model switching ────────────────────────────────────────

// Budget exhausted + model switching enabled → the follow-up should target a
// fallback model and the continue budget should be reset.
func TestInterceptNonStream_BudgetExhausted_SwitchesModel(t *testing.T) {
	store := newFakeStore()
	store.seed(&Session{
		SessionID:         "ms1",
		TenantID:          "t1",
		State:             StateActive,
		AutoContinueCount: 3, // == MaxAutoContinueCount (3)
		CurrentModel:      "gpt-4o",
	})

	hook := newTestHook(t, store, nil)

	body := `{"choices":[{"message":{"role":"assistant","content":"still working on step 5"},"finish_reason":"stop"}]}`
	req := &response.InterceptRequest{
		SessionID: "ms1", TenantID: "t1",
		ResponseBody: []byte(body), FinishReason: "stop",
	}

	res, _ := hook.InterceptNonStream(context.Background(), req)
	if res == nil {
		t.Fatal("expected a model-switched continue follow-up, got nil")
	}
	if res.Action != "goal_model_switch" {
		t.Fatalf("Action = %q, want goal_model_switch", res.Action)
	}
	// The follow-up body should target a different model (claude-3-5-sonnet,
	// the first fallback that differs from gpt-4o).
	var parsed struct {
		Model string `json:"model"`
	}
	if err := jsonParse(res.InjectFollowUp, &parsed); err != nil {
		t.Fatalf("parse follow-up: %v", err)
	}
	if parsed.Model == "gpt-4o" {
		t.Fatalf("model not switched, still %q", parsed.Model)
	}

	sess, _ := store.GetSession(context.Background(), "t1", "ms1")
	if sess.ModelSwitchCount != 1 {
		t.Fatalf("ModelSwitchCount = %d, want 1", sess.ModelSwitchCount)
	}
	// After the audit fix the model-switch rotation does NOT consume a continue
	// slot (AtomicModelSwitch reset the count to 0; the follow-up is built
	// directly rather than via tryAtomicContinue). So the count stays 0 and the
	// new model gets the full max budget for its subsequent turns.
	if sess.AutoContinueCount != 0 {
		t.Fatalf("AutoContinueCount = %d, want 0 (rotation should not consume budget)", sess.AutoContinueCount)
	}
	if sess.CurrentModel == "gpt-4o" {
		t.Fatalf("CurrentModel not updated, still gpt-4o")
	}
}

// Repeated responses (RepeatCount >= threshold) → model switch even when budget
// remains, because repetition is the clearest stuck-model signal.
func TestInterceptNonStream_RepeatedResponse_SwitchesModel(t *testing.T) {
	store := newFakeStore()
	store.seed(&Session{
		SessionID:    "ms2",
		TenantID:     "t1",
		State:        StateActive,
		CurrentModel: "gpt-4o",
	})
	// Simulate the model already having produced the same reply twice
	// (repeat_count=2). One more identical response hits the threshold (3).
	store.sessions["ms2"].RepeatCount = 2
	store.sessions["ms2"].LastResponseHash = hashResponse([]byte(`{"choices":[{"message":{"role":"assistant","content":"same reply"}}]}`))

	hook := newTestHook(t, store, nil)

	body := `{"choices":[{"message":{"role":"assistant","content":"same reply"},"finish_reason":"stop"}]}`
	req := &response.InterceptRequest{
		SessionID: "ms2", TenantID: "t1",
		ResponseBody: []byte(body), FinishReason: "stop",
	}

	res, _ := hook.InterceptNonStream(context.Background(), req)
	if res == nil {
		t.Fatal("expected a model-switch follow-up on repeated response")
	}
	sess, _ := store.GetSession(context.Background(), "t1", "ms2")
	if sess.ModelSwitchCount != 1 {
		t.Fatalf("ModelSwitchCount = %d, want 1", sess.ModelSwitchCount)
	}
}

// When model switching is disabled, a budget-exhausted session gives up rather
// than looping forever on the same model.
func TestInterceptNonStream_SwitchDisabled_GivesUp(t *testing.T) {
	store := newFakeStore()
	store.seed(&Session{
		SessionID:         "ms3",
		TenantID:          "t1",
		State:             StateActive,
		AutoContinueCount: 3,
		CurrentModel:      "gpt-4o",
	})

	hook := newTestHook(t, store, nil)
	hook.config.ModelSwitchOnLoop = false // disable switching for this case

	body := `{"choices":[{"message":{"role":"assistant","content":"stuck"},"finish_reason":"stop"}]}`
	req := &response.InterceptRequest{
		SessionID: "ms3", TenantID: "t1",
		ResponseBody: []byte(body), FinishReason: "stop",
	}

	if res, _ := hook.InterceptNonStream(context.Background(), req); res != nil {
		t.Fatalf("expected no follow-up when switching disabled and budget exhausted, got action=%q", res.Action)
	}
}

// Switch budget exhausted → give up even though fallback models are configured.
func TestInterceptNonStream_SwitchBudgetExhausted_GivesUp(t *testing.T) {
	store := newFakeStore()
	store.seed(&Session{
		SessionID:         "ms4",
		TenantID:          "t1",
		State:             StateActive,
		AutoContinueCount: 3,
		ModelSwitchCount:  2, // == MaxModelSwitchCount (2)
		CurrentModel:      "gpt-4o",
	})

	hook := newTestHook(t, store, nil) // MaxModelSwitchCount=2

	body := `{"choices":[{"message":{"role":"assistant","content":"still stuck"},"finish_reason":"stop"}]}`
	req := &response.InterceptRequest{
		SessionID: "ms4", TenantID: "t1",
		ResponseBody: []byte(body), FinishReason: "stop",
	}

	if res, _ := hook.InterceptNonStream(context.Background(), req); res != nil {
		t.Fatalf("expected give-up when switch budget exhausted, got action=%q", res.Action)
	}
}

// pickNextModel should skip the currently-used model.
func TestPickNextModel_SkipsCurrent(t *testing.T) {
	hook := &ModeHook{
		config: ModeConfig{FallbackModels: []string{"gpt-4o", "claude-3-5-sonnet", "gemini-pro"}},
	}
	cases := []struct {
		current string
		want    string
	}{
		{"gpt-4o", "claude-3-5-sonnet"},
		{"claude-3-5-sonnet", "gpt-4o"},
		{"gemini-pro", "gpt-4o"},
		{"unknown-model", "gpt-4o"},
	}
	for _, c := range cases {
		sess := &Session{CurrentModel: c.current}
		if got := hook.pickNextModel(sess); got != c.want {
			t.Errorf("pickNextModel(current=%q) = %q, want %q", c.current, got, c.want)
		}
	}
}

// pickNextModel with no configured list falls back to "auto" (autoroute).
func TestPickNextModel_EmptyListFallsBackToAuto(t *testing.T) {
	hook := &ModeHook{config: ModeConfig{}}
	if got := hook.pickNextModel(&Session{CurrentModel: "gpt-4o"}); got != "auto" {
		t.Fatalf("expected auto fallback, got %q", got)
	}
}

// hashResponse is stable for identical content and differs for distinct content.
func TestHashResponse_StableAndDistinct(t *testing.T) {
	a := `{"choices":[{"message":{"role":"assistant","content":"hello"}}]}`
	b := `{"choices":[{"message":{"role":"assistant","content":"world"}}]}`
	h1 := hashResponse([]byte(a))
	h2 := hashResponse([]byte(a))
	h3 := hashResponse([]byte(b))
	if h1 != h2 {
		t.Fatal("identical content should hash identically")
	}
	if h1 == h3 {
		t.Fatal("distinct content should hash differently")
	}
}

// RecordResponse increments repeat_count on identical hash, resets on new.
func TestRecordResponse_RepeatTracking(t *testing.T) {
	store := newFakeStore()
	store.seed(&Session{SessionID: "rr1", TenantID: "t1", State: StateActive})

	ctx := context.Background()
	n, _ := store.RecordResponse(ctx, "t1", "rr1", "hashA", true)
	if n != 1 {
		t.Fatalf("first response repeat_count = %d, want 1", n)
	}
	n, _ = store.RecordResponse(ctx, "t1", "rr1", "hashA", true)
	if n != 2 {
		t.Fatalf("identical response repeat_count = %d, want 2", n)
	}
	n, _ = store.RecordResponse(ctx, "t1", "rr1", "hashB", true)
	if n != 1 {
		t.Fatalf("new response should reset repeat_count to 1, got %d", n)
	}
}

// jsonParse is a tiny test helper wrapping json.Unmarshal.
func jsonParse(data []byte, v any) error {
	return json.Unmarshal(data, v)
}

// ── Per-tenant completion-threshold isolation ──────────────────────────────
//
// The CompletionDetector is a singleton on ModeHook, which is shared across
// all tenants on ChatHandler. Previously the threshold lived on the detector
// as a shared atomic.Uint64 and each interception wrote its tenant's value
// before reading — which meant one tenant could observe another tenant's
// threshold in checkWithLLM. After the fix the threshold is a per-request
// argument; this test exercises the same load pattern concurrently and
// asserts each tenant's LLM verdict honours its own threshold.
//
// The test wires the LLM caller to return a fixed confidence=0.85 verdict.
// Tenant A sets minConfidence=0.9 (verdict below threshold → NOT completed);
// Tenant B sets minConfidence=0.6 (verdict above threshold → completed). The
// body deliberately contains no completion keywords so only the LLM strategy
// runs — the threshold argument is what makes the two tenants differ. The
// same detector serves both goroutines, and after N concurrent invocations
// each tenant's outcome must match its own threshold — never the other one.
// Run with -race to catch any shared-mutable-state regressions.
func TestCompletionDetector_PerTenantThreshold_NoCrossContamination(t *testing.T) {
	const totalRounds = 200
	// Body without any completion keyword, so the LLM strategy is the only
	// strategy that can return completed.
	body := []byte(`{"choices":[{"message":{"role":"assistant","content":"refactor step 7 of 12 in progress"}}]}`)

	llm := &stubLLMCaller{}
	// Stub returns confidence 0.85 — sits between A's 0.9 and B's 0.6 so the
	// thresholds can be distinguished.
	for i := 0; i < totalRounds*2; i++ {
		llm.responses = append(llm.responses, `{"completed":true,"confidence":0.85,"reason":"llm_verdict"}`)
	}

	detector := NewCompletionDetector(newFakeStore(), llm)

	tenantA := func() (completed, notCompleted int) {
		for i := 0; i < totalRounds; i++ {
			done, _, _ := detector.IsCompleted(context.Background(), &response.InterceptRequest{
				SessionID: "a", TenantID: "ta", ResponseBody: body,
			}, 0.9)
			if done {
				completed++
			} else {
				notCompleted++
			}
		}
		return
	}
	tenantB := func() (completed, notCompleted int) {
		for i := 0; i < totalRounds; i++ {
			done, _, _ := detector.IsCompleted(context.Background(), &response.InterceptRequest{
				SessionID: "b", TenantID: "tb", ResponseBody: body,
			}, 0.6)
			if done {
				completed++
			} else {
				notCompleted++
			}
		}
		return
	}

	var wg sync.WaitGroup
	var aDone, aMiss, bDone, bMiss int
	wg.Add(2)
	go func() {
		defer wg.Done()
		aDone, aMiss = tenantA()
	}()
	go func() {
		defer wg.Done()
		bDone, bMiss = tenantB()
	}()
	wg.Wait()

	if aDone != 0 {
		t.Errorf("tenant A should NEVER see completed (threshold 0.9 > verdict 0.85); got %d completions", aDone)
	}
	if aMiss != totalRounds {
		t.Errorf("tenant A should see %d NOT-completed, got %d", totalRounds, aMiss)
	}
	if bDone != totalRounds {
		t.Errorf("tenant B should ALWAYS see completed (threshold 0.6 <= verdict 0.85); got %d/%d", bDone, totalRounds)
	}
	if bMiss != 0 {
		t.Errorf("tenant B should see 0 NOT-completed, got %d", bMiss)
	}
}

// end-to-end check that the per-request threshold reaches the detector through
// the full InterceptNonStream path. Tenant A's LLM verdict (confidence 0.85)
// passes tenant B's 0.6 threshold (completed) and fails tenant A's 0.9
// threshold (NOT completed → continue follow-up injected). The body must not
// contain completion keywords so the LLM strategy is the sole arbiter.
func TestInterceptNonStream_PerTenantCompletionThreshold(t *testing.T) {
	body := []byte(`{"choices":[{"message":{"role":"assistant","content":"step 7 of 12 in progress, almost there"},"finish_reason":"stop"}]}`)

	// Tenant A: threshold 0.9 → LLM verdict 0.85 must NOT trigger completion.
	storeA := newFakeStore()
	storeA.seed(&Session{SessionID: "sa", TenantID: "tA", State: StateActive})
	llmA := &stubLLMCaller{responses: []string{`{"completed":true,"confidence":0.85,"reason":"r"}`}}
	hookA := newTestHook(t, storeA, llmA)
	hookA.config.CompletionConfidence = 0.9
	resA, _ := hookA.InterceptNonStream(context.Background(), &response.InterceptRequest{
		SessionID: "sa", TenantID: "tA", ResponseBody: body, FinishReason: "stop",
	})
	if resA == nil || resA.Action != "goal_continue" {
		t.Fatalf("tenant A should inject a continue follow-up (LLM verdict 0.85 < threshold 0.9); got action=%v", resA)
	}
	sessA, _ := storeA.GetSession(context.Background(), "tA", "sa")
	if sessA.State == StateCompleted {
		t.Fatalf("tenant A session must NOT be completed; got %q", sessA.State)
	}

	// Tenant B: threshold 0.6 → LLM verdict 0.85 SHOULD trigger completion.
	storeB := newFakeStore()
	storeB.seed(&Session{SessionID: "sb", TenantID: "tB", State: StateActive})
	llmB := &stubLLMCaller{responses: []string{`{"completed":true,"confidence":0.85,"reason":"r"}`}}
	hookB := newTestHook(t, storeB, llmB)
	hookB.config.CompletionConfidence = 0.6
	hookB.config.UseAudit = false // don't inject audit follow-up — we only assert state
	hookB.InterceptNonStream(context.Background(), &response.InterceptRequest{
		SessionID: "sb", TenantID: "tB", ResponseBody: body, FinishReason: "stop",
	})
	sessB, _ := storeB.GetSession(context.Background(), "tB", "sb")
	if sessB.State != StateCompleted {
		t.Fatalf("tenant B session should be completed (verdict 0.85 >= threshold 0.6); got %q", sessB.State)
	}
}

// ── CompareAndSetState terminal-state preservation ─────────────────────────
//
// PGStore.CompareAndSetState mirrors the WHERE state = ANY($4) guard. These
// tests exercise the in-memory fakeStore equivalent so the hook's terminal-
// write contract is unit-tested without PG.
func TestCompareAndSetState_TerminalBlocksDowngrade(t *testing.T) {
	store := newFakeStore()
	store.seed(&Session{SessionID: "cs1", TenantID: "t1", State: StateCompleted})

	// Failed write must NOT downgrade completed.
	won, err := store.CompareAndSetState(context.Background(), "t1", "cs1",
		[]State{StateActive, StateRetrying, StatePaused}, StateFailed)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if won {
		t.Fatal("CAS must NOT win when current state is terminal (completed)")
	}
	sess, _ := store.GetSession(context.Background(), "t1", "cs1")
	if sess.State != StateCompleted {
		t.Fatalf("state must remain completed, got %q", sess.State)
	}
}

func TestCompareAndSetState_TerminalBlocksUpgrade(t *testing.T) {
	store := newFakeStore()
	store.seed(&Session{SessionID: "cs2", TenantID: "t1", State: StateFailed})

	// A late completion verdict must NOT overwrite failed.
	won, _ := store.CompareAndSetState(context.Background(), "t1", "cs2",
		[]State{StateActive, StateRetrying, StatePaused}, StateCompleted)
	if won {
		t.Fatal("CAS must NOT win when current state is terminal (failed)")
	}
	sess, _ := store.GetSession(context.Background(), "t1", "cs2")
	if sess.State != StateFailed {
		t.Fatalf("state must remain failed, got %q", sess.State)
	}
}

func TestCompareAndSetState_EmptyAllowed_Noop(t *testing.T) {
	store := newFakeStore()
	store.seed(&Session{SessionID: "cs3", TenantID: "t1", State: StateActive})
	won, _ := store.CompareAndSetState(context.Background(), "t1", "cs3", nil, StateFailed)
	if won {
		t.Fatal("empty allowedFrom must never transition")
	}
}

func TestCompareAndSetState_NonExistentSession_Noop(t *testing.T) {
	store := newFakeStore()
	won, _ := store.CompareAndSetState(context.Background(), "t1", "missing",
		[]State{StateActive}, StateCompleted)
	if won {
		t.Fatal("non-existent session must not match CAS")
	}
}

func TestCompareAndSetState_HappyPath(t *testing.T) {
	store := newFakeStore()
	store.seed(&Session{SessionID: "cs4", TenantID: "t1", State: StateActive})
	won, err := store.CompareAndSetState(context.Background(), "t1", "cs4",
		[]State{StateActive, StateRetrying, StatePaused}, StateCompleted)
	if err != nil || !won {
		t.Fatalf("happy-path CAS should win: won=%v err=%v", won, err)
	}
	sess, _ := store.GetSession(context.Background(), "t1", "cs4")
	if sess.State != StateCompleted {
		t.Fatalf("state should be completed, got %q", sess.State)
	}
}

// Concurrent CAS race: N goroutines try to flip an active session to
// completed/failed simultaneously. Exactly one writer wins per attempt, and
// once a terminal state is set, all subsequent attempts no-op.
func TestCompareAndSetState_ConcurrentRace(t *testing.T) {
	store := newFakeStore()
	store.seed(&Session{SessionID: "cs5", TenantID: "t1", State: StateActive})

	const writers = 32
	var wg sync.WaitGroup
	var completedWins, failedWins int
	var mu sync.Mutex
	for i := 0; i < writers; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			target := StateCompleted
			if i%2 == 0 {
				target = StateFailed
			}
			won, _ := store.CompareAndSetState(context.Background(), "t1", "cs5",
				[]State{StateActive, StateRetrying, StatePaused, ""}, target)
			if won {
				mu.Lock()
				if target == StateCompleted {
					completedWins++
				} else {
					failedWins++
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	totalWins := completedWins + failedWins
	if totalWins != 1 {
		t.Fatalf("exactly one writer should win, got %d (completed=%d failed=%d)",
			totalWins, completedWins, failedWins)
	}
	sess, _ := store.GetSession(context.Background(), "t1", "cs5")
	if sess.State != StateCompleted && sess.State != StateFailed {
		t.Fatalf("final state must be terminal, got %q", sess.State)
	}
}

// ── Preset-driven budget exhaustion (Finding 8) ───────────────────────────────
//
// The cost_mode presets (balanced/aggressive) drive MaxAutoContinueCount,
// MaxModelSwitchCount, etc. through GetPreset. These integration tests prove
// that the loop detector's budgetExhausted branch actually fires — and a
// model-switch follow-up is emitted — when a session is seeded at the
// preset's continue budget and the hook runs with those preset-driven values.
//
// We do NOT hardcode MaxAutoContinueCount:3 — we read it from the preset, seed
// the session's AutoContinueCount to exactly that value, and assert the switch.

// modeConfigFromPreset builds a ModeConfig from a cost-mode preset, mirroring
// how buildGoalConfig wires preset values into the hook at boot.
func modeConfigFromPreset(preset ModePreset) ModeConfig {
	return ModeConfig{
		Enabled:              true,
		DetectionMode:        ModeKeyword,
		AutoContinueOnPause:  preset.AutoContinue,
		MaxAutoContinueCount: preset.MaxContinueCount,
		ModelSwitchOnLoop:    preset.LoopDetectionEnabled,
		MaxModelSwitchCount:  preset.MaxModelSwitch,
		RepeatThreshold:      preset.LoopThreshold,
		CompletionConfidence: preset.CompletionConfidence,
		FallbackModels:       []string{"gpt-4o", "claude-3-5-sonnet"},
		// MaxFollowUpDepth is left at zero (engine default) — this test
		// exercises the hook directly, not the follow-up engine, so the
		// boot-time invariant lifting that value is irrelevant here.
	}
}

func TestIntercept_BudgetExhausted_UnderBalancedPreset(t *testing.T) {
	preset := GetPreset("balanced")
	store := newFakeStore()
	store.seed(&Session{
		SessionID:         "bp1",
		TenantID:          "t1",
		State:             StateActive,
		AutoContinueCount: preset.MaxContinueCount, // budget exhausted per preset
		CurrentModel:      "gpt-4o",
	})

	hook := &ModeHook{
		config:    modeConfigFromPreset(preset),
		db:        store,
		llmCaller: nil, // keyword-only completion detection
		detector:  NewCompletionDetector(store, nil),
		history:   NoopHistoryStore(),
	}

	body := `{"choices":[{"message":{"role":"assistant","content":"still working on step 5"},"finish_reason":"stop"}]}`
	req := &response.InterceptRequest{
		SessionID: "bp1", TenantID: "t1",
		ResponseBody: []byte(body), FinishReason: "stop",
	}

	res, _ := hook.InterceptNonStream(context.Background(), req)
	if res == nil {
		t.Fatal("expected a model-switched continue follow-up under balanced preset, got nil")
	}
	if res.Action != "goal_model_switch" {
		t.Fatalf("Action = %q, want goal_model_switch", res.Action)
	}

	var parsed struct {
		Model string `json:"model"`
	}
	if err := jsonParse(res.InjectFollowUp, &parsed); err != nil {
		t.Fatalf("parse follow-up: %v", err)
	}
	if parsed.Model == "gpt-4o" {
		t.Fatalf("model not switched, still %q", parsed.Model)
	}

	sess, _ := store.GetSession(context.Background(), "t1", "bp1")
	if sess.ModelSwitchCount != 1 {
		t.Fatalf("ModelSwitchCount = %d, want 1", sess.ModelSwitchCount)
	}
	if sess.AutoContinueCount != 0 {
		t.Fatalf("AutoContinueCount = %d, want 0 (rotation should not consume budget)", sess.AutoContinueCount)
	}
	if sess.CurrentModel == "gpt-4o" {
		t.Fatalf("CurrentModel not updated, still gpt-4o")
	}
}

func TestIntercept_BudgetExhausted_UnderAggressivePreset(t *testing.T) {
	preset := GetPreset("aggressive")
	store := newFakeStore()
	store.seed(&Session{
		SessionID:         "ap1",
		TenantID:          "t1",
		State:             StateActive,
		AutoContinueCount: preset.MaxContinueCount, // budget exhausted per preset
		CurrentModel:      "gpt-4o",
	})

	hook := &ModeHook{
		config:    modeConfigFromPreset(preset),
		db:        store,
		llmCaller: nil, // keyword-only completion detection
		detector:  NewCompletionDetector(store, nil),
		history:   NoopHistoryStore(),
	}
	// Aggressive preset enables audit; disable it so the budget-exhausted
	// model-switch path is the one that fires (not the audit path).
	hook.config.UseAudit = false

	body := `{"choices":[{"message":{"role":"assistant","content":"still working on step 9"},"finish_reason":"stop"}]}`
	req := &response.InterceptRequest{
		SessionID: "ap1", TenantID: "t1",
		ResponseBody: []byte(body), FinishReason: "stop",
	}

	res, _ := hook.InterceptNonStream(context.Background(), req)
	if res == nil {
		t.Fatal("expected a model-switched continue follow-up under aggressive preset, got nil")
	}
	if res.Action != "goal_model_switch" {
		t.Fatalf("Action = %q, want goal_model_switch", res.Action)
	}

	var parsed struct {
		Model string `json:"model"`
	}
	if err := jsonParse(res.InjectFollowUp, &parsed); err != nil {
		t.Fatalf("parse follow-up: %v", err)
	}
	if parsed.Model == "gpt-4o" {
		t.Fatalf("model not switched, still %q", parsed.Model)
	}

	sess, _ := store.GetSession(context.Background(), "t1", "ap1")
	if sess.ModelSwitchCount != 1 {
		t.Fatalf("ModelSwitchCount = %d, want 1", sess.ModelSwitchCount)
	}
	if sess.AutoContinueCount != 0 {
		t.Fatalf("AutoContinueCount = %d, want 0 (rotation should not consume budget)", sess.AutoContinueCount)
	}
	if sess.CurrentModel == "gpt-4o" {
		t.Fatalf("CurrentModel not updated, still gpt-4o")
	}
}
