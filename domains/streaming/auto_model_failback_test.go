package streaming

// auto_model_failback_test.go — L461／第 330 轮「路由记忆与回切」轮的
// **模型级**记忆与回切覆盖：
//
//   · T-B-07：会话因原模型不可用而降级后，原模型恢复 ⇒ auto 自动切回；
//   · T-B-08：auto 请求**不得**清空会话记忆（旧口径把 auto 当成
//     「客户端换了模型」，每次都删记忆 ⇒ 模型级记忆在 auto 流量上失效）；
//   · T-B-09：显式模型请求不被静默换模型（口径边界：换模型只在 auto 生效）。
//
// 依赖：miniredis（会话记忆的 Redis 面）+ autoroute 的 stub 决策器
// （沿用 auto_route_e2e_test.go 的 e2eStubIndex / e2eStubClassifier）。

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/alicebob/miniredis/v2"

	"github.com/kaixuan/llm-gateway-go/autoroute"
	"github.com/kaixuan/llm-gateway-go/domains/session"
)

// newTestSessionPreference 起一个 miniredis 支撑的会话记忆存储。
func newTestSessionPreference(t *testing.T) *session.SessionPreference {
	t.Helper()
	mr := miniredis.RunT(t)
	return session.NewSessionPreference(session.NewRedisClient(mr.Addr(), "", 0))
}

// TestAutoModelFailback_SwitchesBackToOriginalModel —— T-B-07。
//
// 场景：会话此前因原模型 "claude-sonnet-4.5" 不可用而降级到别的模型；
// 现在原模型恢复（它重新出现在决策候选里）⇒ 请求必须切回原模型，且
// 降级记忆被清除。
func TestAutoModelFailback_SwitchesBackToOriginalModel(t *testing.T) {
	pref := newTestSessionPreference(t)
	const sessionID = "sess-failback"
	if err := pref.MarkDegraded(context.Background(), sessionID, "claude-sonnet-4.5", "deepseek-v4-flash", "no_node"); err != nil {
		t.Fatalf("mark degraded: %v", err)
	}

	ch := &ChatHandler{}
	ch.SetAutoRoute(newE2EDecider())
	ch.sessionPref = pref

	reqBody := &chatRequestBody{Model: autoRequestMagic, Messages: []byte(`[{"role":"user","content":"write a function"}]`)}
	rawBody := []byte(`{"model":"auto","messages":[{"role":"user","content":"write a function"}]}`)
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	req.Header.Set("X-Gw-Session-Id", sessionID)

	newBody, wire, shouldFail := ch.maybeResolveAuto(reqBody, rawBody, req, 7)
	if shouldFail {
		t.Fatal("failback path must not set shouldFail")
	}
	if wire == nil {
		t.Fatal("expected non-nil wire decision")
	}
	if wire.ChosenModel != "claude-sonnet-4.5" {
		t.Fatalf("chosen model = %q, want the original model claude-sonnet-4.5", wire.ChosenModel)
	}
	if reqBody.Model != "claude-sonnet-4.5" {
		t.Fatalf("reqBody.Model = %q, want the original model", reqBody.Model)
	}
	if len(newBody) == 0 {
		t.Fatal("expected a rewritten body")
	}

	// 降级记忆必须被清除（已经切回 ⇒ 不再是降级态）。
	if deg, ok := pref.GetDegraded(context.Background(), sessionID); ok {
		t.Fatalf("degrade record must be cleared after the failback, got %+v", deg)
	}
}

// TestAutoModelFailback_StaysOnFallbackWhileOriginalUnavailable —— T-B-07
// 的另一半：原模型**仍然不可用**时不得切回（否则请求会被送到一个没有
// 可用节点的模型上）。
func TestAutoModelFailback_StaysOnFallbackWhileOriginalUnavailable(t *testing.T) {
	pref := newTestSessionPreference(t)
	const sessionID = "sess-still-down"
	if err := pref.MarkDegraded(context.Background(), sessionID, "model-that-is-down", "claude-sonnet-4.5", "no_node"); err != nil {
		t.Fatalf("mark degraded: %v", err)
	}

	ch := &ChatHandler{}
	ch.SetAutoRoute(newE2EDecider())
	ch.sessionPref = pref

	reqBody := &chatRequestBody{Model: autoRequestMagic, Messages: []byte(`[{"role":"user","content":"write a function"}]`)}
	rawBody := []byte(`{"model":"auto","messages":[{"role":"user","content":"write a function"}]}`)
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	req.Header.Set("X-Gw-Session-Id", sessionID)

	_, wire, shouldFail := ch.maybeResolveAuto(reqBody, rawBody, req, 7)
	if shouldFail {
		t.Fatal("failback path must not set shouldFail")
	}
	if wire.ChosenModel != "claude-sonnet-4.5" {
		t.Fatalf("chosen model = %q, want the routable model claude-sonnet-4.5", wire.ChosenModel)
	}

	// 原模型仍不可用 ⇒ 降级记忆必须保留（下次再检查）。
	if _, ok := pref.GetDegraded(context.Background(), sessionID); !ok {
		t.Fatal("degrade record must be kept while the original model is still unavailable")
	}
}

// TestAutoModelFailback_ClearsDegradeWhenOriginalChosen —— 原模型本身又被
// 选中了 ⇒ 降级结束，记忆清除（避免留下过期的降级标记）。
func TestAutoModelFailback_ClearsDegradeWhenOriginalChosen(t *testing.T) {
	pref := newTestSessionPreference(t)
	const sessionID = "sess-original-chosen"
	if err := pref.MarkDegraded(context.Background(), sessionID, "claude-sonnet-4.5", "deepseek-v4-flash", "no_node"); err != nil {
		t.Fatalf("mark degraded: %v", err)
	}

	ch := &ChatHandler{}
	ch.SetAutoRoute(newE2EDecider())
	ch.sessionPref = pref

	reqBody := &chatRequestBody{Model: autoRequestMagic, Messages: []byte(`[{"role":"user","content":"write a function"}]`)}
	rawBody := []byte(`{"model":"auto","messages":[{"role":"user","content":"write a function"}]}`)
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	req.Header.Set("X-Gw-Session-Id", sessionID)

	if _, _, shouldFail := ch.maybeResolveAuto(reqBody, rawBody, req, 7); shouldFail {
		t.Fatal("failback path must not set shouldFail")
	}
	if _, ok := pref.GetDegraded(context.Background(), sessionID); ok {
		t.Fatal("degrade record must be cleared once the original model is selected again")
	}
}

// TestDetectAndHandleModelSwitch_AutoRequestKeepsMemory —— T-B-08。
//
// auto 请求的 clientModel 是字面量 "auto"，库里存的是具体模型 ⇒ 旧逻辑
// 每次 auto 请求都判定「客户端换模型」并删掉会话记忆 ⇒ 模型级/节点级记忆
// 在 auto 流量上根本没机会生效。
//
// 负控锚点：删掉 session_routing.go 里 `clientModel == autoRequestMagic`
// 的早退分支 ⇒ 本用例变红。
func TestDetectAndHandleModelSwitch_AutoRequestKeepsMemory(t *testing.T) {
	pref := newTestSessionPreference(t)
	const sessionID = "sess-auto-keeps"
	if err := pref.Set(context.Background(), sessionID, 42, "claude-sonnet-4.5"); err != nil {
		t.Fatalf("set pref: %v", err)
	}

	modelChanged, prev := detectAndHandleModelSwitch(context.Background(), pref, sessionID, autoRequestMagic)
	if modelChanged {
		t.Fatalf("auto request must not be treated as a client model switch (prev=%q)", prev)
	}

	val, found := pref.Get(context.Background(), sessionID)
	if !found || val == nil {
		t.Fatal("auto request must not clear the session memory")
	}
	if val.Model != "claude-sonnet-4.5" || val.CredentialID != 42 {
		t.Fatalf("session memory must be intact, got %+v", val)
	}
}

// TestDetectAndHandleModelSwitch_ExplicitSwitchStillClears —— 口径边界：
// 客户端**真的**换了模型（非 auto）时，仍然要清空会话记忆（旧行为保留）。
func TestDetectAndHandleModelSwitch_ExplicitSwitchStillClears(t *testing.T) {
	pref := newTestSessionPreference(t)
	const sessionID = "sess-explicit-switch"
	if err := pref.Set(context.Background(), sessionID, 42, "claude-sonnet-4.5"); err != nil {
		t.Fatalf("set pref: %v", err)
	}

	modelChanged, prev := detectAndHandleModelSwitch(context.Background(), pref, sessionID, "gpt-4o")
	if !modelChanged || prev != "claude-sonnet-4.5" {
		t.Fatalf("explicit model switch must be detected, got changed=%v prev=%q", modelChanged, prev)
	}
	if _, found := pref.Get(context.Background(), sessionID); found {
		t.Fatal("explicit model switch must clear the session memory")
	}
}

// TestAutoModelRoutable_UsesBothCandidateViews —— 回切判据的两个数据源都要
// 认：宽梯子（ReselectCandidates）与本次打分候选（CandidatesTopN）。
func TestAutoModelRoutable_UsesBothCandidateViews(t *testing.T) {
	decision := &autoroute.Decision{
		ChosenModel:        "chosen-model",
		ReselectCandidates: []string{"wide-ladder-model"},
		CandidatesTopN: []autoroute.ScoredCandidate{{
			Candidate: autoroute.Candidate{CanonicalName: "scored-model"},
		}},
	}
	if !autoModelRoutable(decision, "chosen-model") {
		t.Fatal("the chosen model is routable by definition")
	}
	if !autoModelRoutable(decision, "wide-ladder-model") {
		t.Fatal("a model on the reselect ladder is routable")
	}
	if !autoModelRoutable(decision, "scored-model") {
		t.Fatal("a model in the scored candidates is routable")
	}
	if autoModelRoutable(decision, "unknown-model") {
		t.Fatal("an unknown model must not be treated as routable")
	}
	if autoModelRoutable(nil, "chosen-model") {
		t.Fatal("a nil decision must not report a routable model")
	}
}

// TestApplyModelFailback_SwitchesOnlyWhenOriginalIsRoutable —— 回切判定的
// 纯函数口径：只有「原模型当前可路由」时才切回。
func TestApplyModelFailback_SwitchesOnlyWhenOriginalIsRoutable(t *testing.T) {
	t.Run("switches when routable", func(t *testing.T) {
		decision := &autoroute.Decision{
			ChosenModel:        "fallback-model",
			ChosenCredentialID: 42,
			ChosenRawModel:     "fallback-raw",
			CandidatesTopN: []autoroute.ScoredCandidate{{
				Candidate: autoroute.Candidate{CanonicalName: "original-model"},
			}},
		}
		if !applyModelFailback(decision, &session.RouteDegrade{OriginModel: "original-model"}, true) {
			t.Fatal("expected the decision to switch back to the original model")
		}
		if decision.ChosenModel != "original-model" {
			t.Fatalf("chosen model = %q, want original-model", decision.ChosenModel)
		}
		if decision.ChosenCredentialID != 0 || decision.ChosenRawModel != "" {
			t.Fatalf("stale credential fields must be cleared, got %d/%q",
				decision.ChosenCredentialID, decision.ChosenRawModel)
		}
	})

	t.Run("keeps fallback when original is not routable", func(t *testing.T) {
		decision := &autoroute.Decision{ChosenModel: "fallback-model"}
		if applyModelFailback(decision, &session.RouteDegrade{OriginModel: "still-down"}, false) {
			t.Fatal("must not switch back while the original model is unavailable")
		}
		if decision.ChosenModel != "fallback-model" {
			t.Fatalf("chosen model = %q, want fallback-model", decision.ChosenModel)
		}
	})

	t.Run("no-op without a degrade record", func(t *testing.T) {
		decision := &autoroute.Decision{ChosenModel: "fallback-model"}
		if applyModelFailback(decision, nil, true) {
			t.Fatal("a nil degrade record must be a no-op")
		}
	})
}

// newTwoCandidateE2EDecider 装一个有两个候选模型的决策器：winner 与
// runner-up 都在决策候选面里（⇒ 两个都「当前可路由」）。
func newTwoCandidateE2EDecider() *autoroute.Decider {
	cls := &e2eStubClassifier{out: &autoroute.Classification{
		Primary: autoroute.TaskCode, Confidence: 0.95, Classifier: "heuristic", Reason: "code keyword",
	}}
	idx := &e2eStubIndex{cands: []autoroute.ScoredCandidate{
		{
			Candidate: autoroute.Candidate{
				CanonicalName: "model-winner",
				RawModel:      "model-winner",
				CredentialID:  42,
			},
			Breakdown: autoroute.ScoringBreakdown{Composite: 95, MatchScore: 90, PriceScore: 70},
		},
		{
			Candidate: autoroute.Candidate{
				CanonicalName: "model-runner-up",
				RawModel:      "model-runner-up",
				CredentialID:  43,
			},
			Breakdown: autoroute.ScoringBreakdown{Composite: 60, MatchScore: 55, PriceScore: 70},
		},
	}}
	return autoroute.NewDecider(cls, nil, idx, nil)
}

// TestAutoModelFailback_SwitchesToRestoredOriginal —— T-B-07 的核心断言
// （自校准）：先跑一次**没有**降级记忆的 auto 请求，拿到决策器本来的
// 选择 W；再把「原模型 O（仍在候选面里 ⇒ 已恢复）」写进降级记忆 ⇒ 第二次
// 请求必须切回 O（而不是继续用 W）。
//
// 负控锚点：applyModelFailback 恒返回 false ⇒ 第二次请求仍选 W ⇒ 变红。
func TestAutoModelFailback_SwitchesToRestoredOriginal(t *testing.T) {
	pref := newTestSessionPreference(t)
	const sessionID = "sess-restored"

	ch := &ChatHandler{}
	decider := newTwoCandidateE2EDecider()
	// 探针：模拟「model-runner-up 已恢复可路由」（生产里由实时索引给出，
	// 这里用 seam 注入，避免测试依赖 DB 索引）。
	decider.ModelRoutableChecker = func(_ context.Context, name string) bool {
		return name == "model-runner-up"
	}
	ch.SetAutoRoute(decider)
	ch.sessionPref = pref

	body := func() (*chatRequestBody, []byte, *http.Request) {
		reqBody := &chatRequestBody{Model: autoRequestMagic, Messages: []byte(`[{"role":"user","content":"write a function"}]`)}
		rawBody := []byte(`{"model":"auto","messages":[{"role":"user","content":"write a function"}]}`)
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		req.Header.Set("X-Gw-Session-Id", sessionID)
		return reqBody, rawBody, req
	}

	// 第一次：没有降级记忆 ⇒ 决策器自由选择。
	reqBody, rawBody, req := body()
	_, wire, shouldFail := ch.maybeResolveAuto(reqBody, rawBody, req, 7)
	if shouldFail || wire == nil {
		t.Fatalf("expected a decision, got shouldFail=%v wire=%v", shouldFail, wire)
	}
	rawChoice := wire.ChosenModel
	if rawChoice != "model-winner" {
		t.Fatalf("decider raw choice = %q, want model-winner (test fixture assumption)", rawChoice)
	}

	// 第二次：会话此前因 model-runner-up 不可用而降级；现在它已回到候选面。
	if err := pref.MarkDegraded(context.Background(), sessionID, "model-runner-up", rawChoice, "no_node"); err != nil {
		t.Fatalf("mark degraded: %v", err)
	}
	reqBody, rawBody, req = body()
	_, wire, shouldFail = ch.maybeResolveAuto(reqBody, rawBody, req, 7)
	if shouldFail || wire == nil {
		t.Fatalf("expected a decision, got shouldFail=%v wire=%v", shouldFail, wire)
	}
	if wire.ChosenModel != "model-runner-up" {
		t.Fatalf("chosen model = %q, want the restored original model-runner-up", wire.ChosenModel)
	}
	if reqBody.Model != "model-runner-up" {
		t.Fatalf("reqBody.Model = %q, want model-runner-up", reqBody.Model)
	}
	if _, ok := pref.GetDegraded(context.Background(), sessionID); ok {
		t.Fatal("degrade record must be cleared after the switch back")
	}
}

// newSingleCandidateE2EDecider 装一个「只会选中某个模型」的决策器
// （用于构造「决策落在**第三个模型**上」这一形态）。
func newSingleCandidateE2EDecider(model string) *autoroute.Decider {
	cls := &e2eStubClassifier{out: &autoroute.Classification{
		Primary: autoroute.TaskCode, Confidence: 0.95, Classifier: "heuristic", Reason: "code keyword",
	}}
	idx := &e2eStubIndex{cands: []autoroute.ScoredCandidate{{
		Candidate: autoroute.Candidate{
			CanonicalName: model,
			RawModel:      model,
			CredentialID:  77,
		},
		Breakdown: autoroute.ScoringBreakdown{Composite: 90, MatchScore: 85, PriceScore: 70},
	}}}
	return autoroute.NewDecider(cls, nil, idx, nil)
}

// TestAutoModelFailback_ThirdModelDoesNotForceSwitchBack —— 回切**守卫**
// （L461 补记 · 顾问复审发现）。
//
// 场景：会话从 model-original 降级到 model-fallback；此刻决策器**自行**
// 选了第三个模型 model-third（那是它对本次请求的当场判断）。
//
// 期望：不得强制切回 model-original（那会覆盖决策器的判断，把会话钉到
// 一个与本次请求不匹配的模型上）；但**保留**降级记忆（原模型仍值得记住，
// 后续再降级时由 dispatch 续写 origin 链）。
//
// 负控锚点：删掉 auto_route.go 里的「只在降级目标模型上才回切」这道守卫
// ⇒ 本用例变红（会被强制切到 model-original）。
func TestAutoModelFailback_ThirdModelDoesNotForceSwitchBack(t *testing.T) {
	pref := newTestSessionPreference(t)
	const sessionID = "sess-third-model"
	if err := pref.MarkDegraded(context.Background(), sessionID, "model-original", "model-fallback", "no_node"); err != nil {
		t.Fatalf("mark degraded: %v", err)
	}

	ch := &ChatHandler{}
	decider := newSingleCandidateE2EDecider("model-third")
	// 原模型「已恢复」（探针恒真）⇒ 若没有守卫，就一定会被强制切回。
	decider.ModelRoutableChecker = func(_ context.Context, _ string) bool { return true }
	ch.SetAutoRoute(decider)
	ch.sessionPref = pref

	reqBody := &chatRequestBody{Model: autoRequestMagic, Messages: []byte(`[{"role":"user","content":"write a function"}]`)}
	rawBody := []byte(`{"model":"auto","messages":[{"role":"user","content":"write a function"}]}`)
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	req.Header.Set("X-Gw-Session-Id", sessionID)

	_, wire, shouldFail := ch.maybeResolveAuto(reqBody, rawBody, req, 7)
	if shouldFail {
		t.Fatal("failback path must not set shouldFail")
	}
	if wire.ChosenModel != "model-third" {
		t.Fatalf("chosen model = %q, want the decider's own choice model-third (the failback must not override it)", wire.ChosenModel)
	}
	if _, ok := pref.GetDegraded(context.Background(), sessionID); !ok {
		t.Fatal("the degrade record must be kept (the original model is still worth remembering)")
	}
}

// TestAutoModelFailback_NonChatProtocols —— 2026-12-28 批判式审计修正：
// /v1/messages 与 /v1/responses 的 auto 路径同样必须执行模型级回切。
// 旧实现只在 ChatHandler.maybeResolveAuto 接线，另外两种协议即使原模型
// 恢复也永远留在 fallback 模型上。
func TestAutoModelFailback_NonChatProtocols(t *testing.T) {
	enableAutoOnAllProtocols(t)

	t.Run("messages", func(t *testing.T) {
		pref := newTestSessionPreference(t)
		const sessionID = "sess-messages-failback"
		if err := pref.MarkDegraded(context.Background(), sessionID, "model-original", "claude-sonnet-4.5", "no_node"); err != nil {
			t.Fatalf("mark degraded: %v", err)
		}
		ch := &ChatHandler{}
		decider := newE2EDecider() // raw winner = claude-sonnet-4.5 (the recorded fallback)
		decider.ModelRoutableChecker = func(_ context.Context, name string) bool {
			return name == "model-original"
		}
		ch.SetAutoRoute(decider)
		ch.sessionPref = pref
		h := &MessagesHandler{chatHandler: ch}

		rb := &messagesRequestBody{Model: autoRequestMagic, Messages: []byte(`[{"role":"user","content":"write a function"}]`)}
		rawBody := []byte(`{"model":"auto","messages":[{"role":"user","content":"write a function"}]}`)
		req := httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		req.Header.Set("X-Gw-Session-Id", sessionID)

		_, wire, shouldFail := h.maybeResolveAutoForMessages(rb, rawBody, req, 7)
		if shouldFail || wire == nil {
			t.Fatalf("expected a decision, shouldFail=%v wire=%v", shouldFail, wire)
		}
		if wire.ChosenModel != "model-original" || rb.Model != "model-original" {
			t.Fatalf("messages auto failback did not happen: wire=%q body=%q", wire.ChosenModel, rb.Model)
		}
		if _, ok := pref.GetDegraded(context.Background(), sessionID); ok {
			t.Fatal("messages failback must clear the degrade record")
		}
	})

	t.Run("responses", func(t *testing.T) {
		pref := newTestSessionPreference(t)
		const sessionID = "sess-responses-failback"
		if err := pref.MarkDegraded(context.Background(), sessionID, "model-original", "claude-sonnet-4.5", "no_node"); err != nil {
			t.Fatalf("mark degraded: %v", err)
		}
		ch := &ChatHandler{}
		decider := newE2EDecider()
		decider.ModelRoutableChecker = func(_ context.Context, name string) bool {
			return name == "model-original"
		}
		ch.SetAutoRoute(decider)
		ch.sessionPref = pref
		h := &ResponsesHandler{chatHandler: ch}

		rb := &responsesRequestBody{Model: autoRequestMagic, Input: []byte(`"write a function"`)}
		rawBody := []byte(`{"model":"auto","input":"write a function"}`)
		req := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		req.Header.Set("X-Gw-Session-Id", sessionID)

		_, wire, shouldFail := h.maybeResolveAutoForResponses(rb, rawBody, req, 7)
		if shouldFail || wire == nil {
			t.Fatalf("expected a decision, shouldFail=%v wire=%v", shouldFail, wire)
		}
		if wire.ChosenModel != "model-original" || rb.Model != "model-original" {
			t.Fatalf("responses auto failback did not happen: wire=%q body=%q", wire.ChosenModel, rb.Model)
		}
		if _, ok := pref.GetDegraded(context.Background(), sessionID); ok {
			t.Fatal("responses failback must clear the degrade record")
		}
	})
}

// TestAutoModelFailback_CrossRequestDegradeRecorded —— 2026-12-28 审计修正：
// 当原模型在决策前就被可用性过滤剔除，auto 下一轮会直接改选 B（同请求内
// 没有 dispatch 换模）⇒ 旧实现不会写降级记忆，A 恢复后无法回切。现在必须
// 依据「上一次成功模型 ≠ 本次决策，且上一次模型当前不可路由」落账。
//
// 对照：上一次模型仍可路由（普通任务/评分切换）时不得制造降级记忆。
func TestAutoModelFailback_CrossRequestDegradeRecorded(t *testing.T) {
	pref := newTestSessionPreference(t)
	const sessionID = "sess-cross-request"
	if err := pref.Set(context.Background(), sessionID, 42, "model-original"); err != nil {
		t.Fatalf("seed pref: %v", err)
	}

	ch := &ChatHandler{}
	decider := newE2EDecider() // chosen = claude-sonnet-4.5
	decider.ModelRoutableChecker = func(_ context.Context, name string) bool {
		return name != "model-original" // original model is down
	}
	ch.SetAutoRoute(decider)
	ch.sessionPref = pref

	reqBody := &chatRequestBody{Model: autoRequestMagic, Messages: []byte(`[{"role":"user","content":"write a function"}]`)}
	rawBody := []byte(`{"model":"auto","messages":[{"role":"user","content":"write a function"}]}`)
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	req.Header.Set("X-Gw-Session-Id", sessionID)

	_, wire, shouldFail := ch.maybeResolveAuto(reqBody, rawBody, req, 7)
	if shouldFail || wire == nil {
		t.Fatalf("expected a decision, shouldFail=%v wire=%v", shouldFail, wire)
	}
	if wire.ChosenModel != "claude-sonnet-4.5" {
		t.Fatalf("chosen model = %q, want fallback claude-sonnet-4.5", wire.ChosenModel)
	}
	deg, ok := pref.GetDegraded(context.Background(), sessionID)
	if !ok {
		t.Fatal("an availability-driven cross-request model switch must be recorded as degraded")
	}
	if deg.OriginModel != "model-original" || deg.FallbackModel != "claude-sonnet-4.5" {
		t.Fatalf("degrade record = %+v, want origin=model-original fallback=claude-sonnet-4.5", deg)
	}

	// Negative control: previous model still routable => ordinary task/score
	// switch, must NOT create degrade memory.
	const healthySession = "sess-cross-request-healthy"
	if err := pref.Set(context.Background(), healthySession, 42, "model-other-available"); err != nil {
		t.Fatalf("seed pref: %v", err)
	}
	decider.ModelRoutableChecker = func(_ context.Context, _ string) bool { return true }
	reqBody2 := &chatRequestBody{Model: autoRequestMagic, Messages: []byte(`[{"role":"user","content":"write a function"}]`)}
	req2 := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	req2.Header.Set("X-Gw-Session-Id", healthySession)
	if _, _, shouldFail := ch.maybeResolveAuto(reqBody2, rawBody, req2, 7); shouldFail {
		t.Fatal("healthy re-decision must not fail")
	}
	if _, ok := pref.GetDegraded(context.Background(), healthySession); ok {
		t.Fatal("a re-decision away from a still-routable model must not be treated as degradation")
	}
}

// TestAutoModelFailback_ThirdModelAdvancesFallbackWhenFallbackDead —— 审计修正：
// 降级链 A → B 之后决策器改选 C，若 B 也已不可路由，则 fallback 应前移为 C
// 且 origin 仍保留 A，避免记录永远停在已死的 B 上导致回切失效。
func TestAutoModelFailback_ThirdModelAdvancesFallbackWhenFallbackDead(t *testing.T) {
	pref := newTestSessionPreference(t)
	const sessionID = "sess-third-advance"
	if err := pref.MarkDegraded(context.Background(), sessionID, "model-original", "model-fallback", "no_node"); err != nil {
		t.Fatalf("mark degraded: %v", err)
	}
	ch := &ChatHandler{}
	decider := newSingleCandidateE2EDecider("model-third")
	decider.ModelRoutableChecker = func(_ context.Context, name string) bool {
		return name == "model-third" // both A and B are down
	}
	ch.SetAutoRoute(decider)
	ch.sessionPref = pref

	reqBody := &chatRequestBody{Model: autoRequestMagic, Messages: []byte(`[{"role":"user","content":"write a function"}]`)}
	rawBody := []byte(`{"model":"auto","messages":[{"role":"user","content":"write a function"}]}`)
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	req.Header.Set("X-Gw-Session-Id", sessionID)

	_, wire, shouldFail := ch.maybeResolveAuto(reqBody, rawBody, req, 7)
	if shouldFail || wire == nil {
		t.Fatalf("expected a decision, shouldFail=%v wire=%v", shouldFail, wire)
	}
	if wire.ChosenModel != "model-third" {
		t.Fatalf("chosen model = %q, want decider's third model", wire.ChosenModel)
	}
	deg, ok := pref.GetDegraded(context.Background(), sessionID)
	if !ok {
		t.Fatal("degrade record must be kept")
	}
	if deg.OriginModel != "model-original" || deg.FallbackModel != "model-third" {
		t.Fatalf("degrade record = %+v, want origin=model-original fallback=model-third", deg)
	}
}
