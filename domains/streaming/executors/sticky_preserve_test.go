package executors

import (
	"testing"

	"github.com/kaixuan/llm-gateway-go/domains/identity"
	"github.com/kaixuan/llm-gateway-go/errorsx"
	"github.com/kaixuan/llm-gateway-go/provider"
	"github.com/kaixuan/llm-gateway-go/ratelimit"
)

// TestStickyPreserveBindingDecision 钉住「会话记忆原节点」的决策矩阵
// （2026-09-19 会话保持；2026-12-22 路由可靠性轮按「原节点恢复后自动切回」
// 原则收口：瞬时失败 / 致命失败 / 被过滤未尝试 一律保持绑定）。
func TestStickyPreserveBindingDecision(t *testing.T) {
	stickyID := 100
	tests := []struct {
		name   string
		dctx   *dispatchCtx
		served int
		want   bool
	}{
		{name: "nil dctx does not preserve", dctx: nil, served: 200, want: false},
		{name: "no sticky pin does not preserve", dctx: &dispatchCtx{}, served: 200, want: false},
		{name: "same credential refreshes normally", dctx: &dispatchCtx{stickyCredID: &stickyID, stickyFailed: true, stickyFailKind: errorsx.KindTimeout}, served: 100, want: false},
		{name: "sticky never attempted (filtered) preserves", dctx: &dispatchCtx{stickyCredID: &stickyID}, served: 200, want: true},
		{name: "transient timeout preserves", dctx: &dispatchCtx{stickyCredID: &stickyID, stickyFailed: true, stickyFailKind: errorsx.KindTimeout}, served: 200, want: true},
		{name: "rate limit preserves", dctx: &dispatchCtx{stickyCredID: &stickyID, stickyFailed: true, stickyFailKind: errorsx.KindRateLimit}, served: 200, want: true},
		{name: "concurrent preserves", dctx: &dispatchCtx{stickyCredID: &stickyID, stickyFailed: true, stickyFailKind: errorsx.KindConcurrent}, served: 200, want: true},
		{name: "network preserves", dctx: &dispatchCtx{stickyCredID: &stickyID, stickyFailed: true, stickyFailKind: errorsx.KindNetwork}, served: 200, want: true},
		{name: "upstream down preserves", dctx: &dispatchCtx{stickyCredID: &stickyID, stickyFailed: true, stickyFailKind: errorsx.KindUpstreamDown}, served: 200, want: true},
		{name: "auth fatal preserves for switch-back", dctx: &dispatchCtx{stickyCredID: &stickyID, stickyFailed: true, stickyFailKind: errorsx.KindAuth}, served: 200, want: true},
		{name: "quota fatal preserves for switch-back", dctx: &dispatchCtx{stickyCredID: &stickyID, stickyFailed: true, stickyFailKind: errorsx.KindQuota}, served: 200, want: true},
		{name: "quota periodic preserves for switch-back", dctx: &dispatchCtx{stickyCredID: &stickyID, stickyFailed: true, stickyFailKind: errorsx.KindQuotaPeriodic}, served: 200, want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := stickyPreserveBinding(tt.dctx, tt.served); got != tt.want {
				t.Fatalf("stickyPreserveBinding() = %v, want %v", got, tt.want)
			}
		})
	}
}

func newStickyPreserveFixture(t *testing.T) (*Executor, *StickyCache, *StickyLoadTracker, *ExecParams) {
	t.Helper()
	ratelimit.EnableRateLimit()
	t.Cleanup(func() { ratelimit.EnableRateLimit() })

	sticky := NewStickyCache()
	t.Cleanup(sticky.Close)
	tracker := NewStickyLoadTracker()
	t.Cleanup(tracker.Close)

	router := &Router{Sticky: sticky, StickyLoad: tracker}
	e := &Executor{Router: router}

	appID, keyID := 1, 2
	params := &ExecParams{
		TenantID:  "t1",
		AppID:     &appID,
		ApiKeyID:  &keyID,
		ClientID:  identity.ClientIdentity{Fingerprint: identity.ClientFingerprint{ClientProfile: "default"}},
		SessionID: "sess1",
		Model:     "gpt-x",
		RequestID: "req1",
	}
	return e, sticky, tracker, params
}

// TestRecordStickySuccessTransientFailoverKeepsBinding: sticky 节点瞬时失败
// 后由其他节点服务 → 会话绑定保持在原节点，会话计数仍归属原节点。
func TestRecordStickySuccessTransientFailoverKeepsBinding(t *testing.T) {
	e, sticky, tracker, params := newStickyPreserveFixture(t)

	// 会话先绑定在 100。
	e.recordStickySuccess(params, 100, nil)

	// 本请求 sticky=100 尝试失败（超时），failover 到 200 成功。
	stickyID := 100
	dctx := &dispatchCtx{
		stickyCredID:   &stickyID,
		stickyFailed:   true,
		stickyFailKind: errorsx.KindTimeout,
	}
	e.recordStickySuccess(params, 200, dctx)

	res := sticky.GetMultiLevel("t1", params.AppID, params.ApiKeyID, "default", "sess1", "gpt-x")
	if !res.Found || res.CredentialID != 100 {
		t.Fatalf("binding should stay on credential 100 after transient failover, got %+v", res)
	}
	if got := tracker.Info(100).Sessions; got != 1 {
		t.Fatalf("session count should stay on 100, got %d", got)
	}
	if got := tracker.Info(200).Sessions; got != 0 {
		t.Fatalf("served-but-unbound node must not absorb the session count, got %d", got)
	}
	if tracker.Info(200).LastActivityMs == 0 {
		t.Fatal("served node activity should still be recorded")
	}
}

// TestRecordStickySuccessFatalFailoverKeepsBinding: 严重错误（auth/quota）
// 后 failover 成功 → 会话绑定仍记忆在原节点（可恢复后自动切回）。
func TestRecordStickySuccessFatalFailoverKeepsBinding(t *testing.T) {
	e, sticky, tracker, params := newStickyPreserveFixture(t)

	e.recordStickySuccess(params, 100, nil)

	stickyID := 100
	dctx := &dispatchCtx{
		stickyCredID:   &stickyID,
		stickyFailed:   true,
		stickyFailKind: errorsx.KindAuth,
	}
	e.recordStickySuccess(params, 200, dctx)

	res := sticky.GetMultiLevel("t1", params.AppID, params.ApiKeyID, "default", "sess1", "gpt-x")
	if !res.Found || res.CredentialID != 100 {
		t.Fatalf("binding should stay on credential 100 after fatal failover, got %+v", res)
	}
	if got := tracker.Info(100).Sessions; got != 1 {
		t.Fatalf("session count should stay on 100, got %d", got)
	}
	if got := tracker.Info(200).Sessions; got != 0 {
		t.Fatalf("served-but-unbound node must not absorb the session count, got %d", got)
	}
	if tracker.Info(200).LastActivityMs == 0 {
		t.Fatal("served node activity should still be recorded")
	}
}

// TestRecordStickySuccessFilteredStickyNodeKeepsBinding: sticky 节点被
// 可用性过滤（冷却/熔断/额度耗尽），从未被尝试 → 会话仍记忆在原节点。
func TestRecordStickySuccessFilteredStickyNodeKeepsBinding(t *testing.T) {
	e, sticky, tracker, params := newStickyPreserveFixture(t)

	e.recordStickySuccess(params, 100, nil)

	stickyID := 100
	dctx := &dispatchCtx{stickyCredID: &stickyID} // stickyFailed=false
	e.recordStickySuccess(params, 200, dctx)

	res := sticky.GetMultiLevel("t1", params.AppID, params.ApiKeyID, "default", "sess1", "gpt-x")
	if !res.Found || res.CredentialID != 100 {
		t.Fatalf("binding should stay on credential 100 when it is filtered, got %+v", res)
	}
	if got := tracker.Info(100).Sessions; got != 1 {
		t.Fatalf("session count should stay on 100, got %d", got)
	}
	if tracker.Info(200).LastActivityMs == 0 {
		t.Fatal("served node activity should still be recorded")
	}
}

// TestStickySwitchBackAfterOriginalNodeRecovers 钉住「原节点恢复后自动切回」
// 的完整序列：
//  1. 会话绑定原节点 100；
//  2. 原节点因致命/过滤失败，请求由兄弟节点 200 成功服务，绑定仍记忆 100；
//  3. 原节点恢复可用重新进入候选池 → prioritizeSticky 把 100 置顶；
//  4. 下一请求命中 100 成功 → 绑定刷新在原节点，会话计数回到原节点。
func TestStickySwitchBackAfterOriginalNodeRecovers(t *testing.T) {
	cases := []struct {
		name string
		dctx func(stickyID *int) *dispatchCtx
	}{
		{
			name: "fatal quota failover then recovered",
			dctx: func(stickyID *int) *dispatchCtx {
				return &dispatchCtx{stickyCredID: stickyID, stickyFailed: true, stickyFailKind: errorsx.KindQuotaPeriodic}
			},
		},
		{
			name: "filtered during cooldown then recovered",
			dctx: func(stickyID *int) *dispatchCtx {
				return &dispatchCtx{stickyCredID: stickyID}
			},
		},
		{
			name: "transient concurrent failover then recovered",
			dctx: func(stickyID *int) *dispatchCtx {
				return &dispatchCtx{stickyCredID: stickyID, stickyFailed: true, stickyFailKind: errorsx.KindConcurrent}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e, sticky, tracker, params := newStickyPreserveFixture(t)
			e.recordStickySuccess(params, 100, nil)

			stickyID := 100
			e.recordStickySuccess(params, 200, tc.dctx(&stickyID))

			// 原节点仍不在候选池时：优先置顶保持原样（无 100 候选）。
			downPool := []provider.Candidate{{CredentialID: 200}, {CredentialID: 300}}
			if got := prioritizeSticky(downPool, 100); len(got) == 0 || got[0].CredentialID != 200 {
				t.Fatalf("while original is unavailable, priority must stay on available pool, got %+v", got)
			}

			// 原节点恢复可用重新进入候选池：sticky 置顶 → 自动切回。
			upPool := []provider.Candidate{{CredentialID: 200}, {CredentialID: 100}, {CredentialID: 300}}
			ordered := prioritizeSticky(upPool, 100)
			if ordered[0].CredentialID != 100 {
				t.Fatalf("recovered original node must be prioritized first, got %+v", ordered)
			}

			// 切回请求在原节点成功：正常刷新绑定，不迁移。
			e.recordStickySuccess(params, ordered[0].CredentialID, &dispatchCtx{stickyCredID: &stickyID})

			res := sticky.GetMultiLevel("t1", params.AppID, params.ApiKeyID, "default", "sess1", "gpt-x")
			if !res.Found || res.CredentialID != 100 {
				t.Fatalf("binding must be on original credential 100 after switch-back, got %+v", res)
			}
			if got := tracker.Info(100).Sessions; got != 1 {
				t.Fatalf("session count must return to 100, got %d", got)
			}
		})
	}
}

// TestRecordStickySuccessNormalPathObservesSession: 正常成功（无迁移）
// 刷新绑定并把会话计入滑窗。
func TestRecordStickySuccessNormalPathObservesSession(t *testing.T) {
	e, sticky, tracker, params := newStickyPreserveFixture(t)

	e.recordStickySuccess(params, 100, nil)

	res := sticky.GetMultiLevel("t1", params.AppID, params.ApiKeyID, "default", "sess1", "gpt-x")
	if !res.Found || res.CredentialID != 100 {
		t.Fatalf("binding should be on 100, got %+v", res)
	}
	if got := tracker.Info(100).Sessions; got != 1 {
		t.Fatalf("session should be observed on binding write, got %d", got)
	}
}
