package streaming

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/kaixuan/llm-gateway-go/domains/hooks/response"
	"github.com/kaixuan/llm-gateway-go/security/armor"
	seckernel "github.com/kaixuan/llm-gateway-go/security/kernel"
)

const sw2Secret = "SECRET_ID_622202199001018888"

func sw2Kernel(mode seckernel.Mode, tenants []string, points []seckernel.EnforcementPoint, bank bool, obs seckernel.DiffObserver) *seckernel.Kernel {
	cfg := seckernel.DefaultConfig()
	cfg.Enabled = mode != seckernel.ModeOff
	cfg.Mode = mode
	cfg.Tenants = map[string]bool{}
	for _, t := range tenants {
		cfg.Tenants[t] = true
	}
	cfg.EnabledPoints = map[seckernel.EnforcementPoint]bool{}
	for _, p := range points {
		cfg.EnabledPoints[p] = true
	}
	cfg.BankProfileEnabled = bank
	var opts []seckernel.Option
	if obs != nil {
		opts = append(opts, seckernel.WithDiffObserver(obs))
	}
	return seckernel.New(cfg, opts...)
}

func sw2BlockPlugin(k *seckernel.Kernel, p seckernel.EnforcementPoint) {
	_ = k.RegisterBuiltin(p, seckernel.PluginRef{
		PluginID: "test.block." + string(p), Version: "1", SecurityClass: true,
		DataAccess: seckernel.DataAccessMetadata, TrustDomain: seckernel.TrustDomainInProcess, Healthy: true,
	}, func(context.Context, *seckernel.RequestSnapshot, seckernel.EvalRequest) (seckernel.Verdict, error) {
		return seckernel.Verdict{Point: p, Action: seckernel.ActionBlock, Reason: "test_block"}, nil
	})
}

// sw2LegacyMW mimics input redaction: replaces the secret, restores the
// redacted body into r.Body and forwards to next.
//
// ★ It must mirror the production SmartSaniGuard middleware, which restores
// ★ the (possibly redacted) body into r.Body before calling next — the
// ★ shadow-mode body comparison observes the body exactly at that boundary.
func sw2LegacyMW(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		out := strings.ReplaceAll(string(b), sw2Secret, "{SENSITIVE:id:1}")
		r.Body = io.NopCloser(strings.NewReader(out))
		r.ContentLength = int64(len(out))
		if next != nil {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("X-Legacy", "1")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(out))
	})
}

// sw2Echo is the terminal handler: echoes the (possibly redacted) body.
var sw2Echo = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	w.Header().Set("X-Legacy", "1")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(b))
})

func sw2Run(h http.Handler) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader("id="+sw2Secret))
	req.Header.Set("X-Request-Id", "req-sw2")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func TestSW2InputNilAndOffMatchLegacy(t *testing.T) {
	want := sw2Run(sw2LegacyMW(sw2Echo))
	off := sw2Kernel(seckernel.ModeOff, []string{"*"}, []seckernel.EnforcementPoint{seckernel.P3InputSanitize}, false, nil)
	for name, k := range map[string]*seckernel.Kernel{"nil": nil, "off": off} {
		got := sw2Run(kernelSanitizeInput(k, sw2LegacyMW, nil)(sw2Echo))
		if got.Code != want.Code || got.Body.String() != want.Body.String() || got.Header().Get("X-Legacy") != "1" {
			t.Fatalf("%s kernel changed legacy response: %d %q", name, got.Code, got.Body.String())
		}
	}
	h := &ChatHandler{}
	if h.kernelResponseInterceptor() != nil {
		t.Fatal("nil interceptor must stay nil")
	}
}

func TestSW2InputShadowKeepsResponseAndNoPlaintext(t *testing.T) {
	var mu sync.Mutex
	var events []seckernel.ShadowDiffEvent
	k := sw2Kernel(seckernel.ModeShadow, []string{"*"}, []seckernel.EnforcementPoint{seckernel.P3InputSanitize}, false, func(ev seckernel.ShadowDiffEvent) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	})
	sw2BlockPlugin(k, seckernel.P3InputSanitize)
	want := sw2Run(sw2LegacyMW(sw2Echo))
	got := sw2Run(kernelSanitizeInput(k, sw2LegacyMW, nil)(sw2Echo))
	if got.Code != want.Code || got.Body.String() != want.Body.String() {
		t.Fatalf("shadow changed response: %d %q vs %d %q", got.Code, got.Body.String(), want.Code, want.Body.String())
	}
	if k.Metrics().ShadowEvaluations != 1 {
		t.Fatalf("expected 1 shadow evaluation, got %+v", k.Metrics())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(events) != 1 || events[0].KernelAction != seckernel.ActionBlock || events[0].LegacyAction != seckernel.ActionRedact {
		t.Fatalf("unexpected diff events: %+v", events)
	}
	for _, ev := range events {
		blob := ev.RequestID + ev.TenantID + ev.KernelErrCode + ev.PolicyVersion + strings.Join(ev.RuleIDs, ",") + string(ev.LegacyAction) + string(ev.KernelAction)
		if strings.Contains(blob, sw2Secret) || strings.Contains(blob, "622202") {
			t.Fatalf("diff event leaked plaintext: %+v", ev)
		}
	}
}

func TestSW2InputActiveTenantAndBankFailClosed(t *testing.T) {
	k := sw2Kernel(seckernel.ModeActive, []string{"tenant-canary"}, []seckernel.EnforcementPoint{seckernel.P3InputSanitize}, true, nil)
	tenant := "tenant-canary"
	mw := kernelSanitizeInput(k, sw2LegacyMW, func(*http.Request) string { return tenant })
	got := sw2Run(mw(sw2Echo))
	if got.Code != http.StatusForbidden || !strings.Contains(got.Body.String(), "security_policy_blocked") {
		t.Fatalf("bank active should block canary tenant, got %d %q", got.Code, got.Body.String())
	}
	if strings.Contains(got.Body.String(), sw2Secret) {
		t.Fatal("block body leaked plaintext")
	}
	tenant = "tenant-other"
	got = sw2Run(mw(sw2Echo))
	if got.Code != http.StatusOK || got.Header().Get("X-Legacy") != "1" {
		t.Fatalf("non-canary tenant must stay on legacy path, got %d", got.Code)
	}
	k2 := sw2Kernel(seckernel.ModeActive, []string{"*"}, []seckernel.EnforcementPoint{seckernel.P6OutputGuard}, true, nil)
	got = sw2Run(kernelSanitizeInput(k2, sw2LegacyMW, nil)(sw2Echo))
	if got.Code != http.StatusOK {
		t.Fatalf("disabled point must stay on legacy path, got %d", got.Code)
	}
}

type sw2Chain struct {
	block bool
	rule  string
}

func (c *sw2Chain) InterceptNonStream(context.Context, *response.InterceptRequest) (*response.InterceptResult, error) {
	res := &response.InterceptResult{ShouldBlock: c.block}
	if c.rule != "" {
		res.Metadata = map[string]interface{}{"policy_rule": c.rule}
	}
	return res, nil
}
func (c *sw2Chain) InterceptStreamChunk(context.Context, []byte, *response.StreamMeta) (*response.ChunkResult, error) {
	return &response.ChunkResult{ShouldBlock: c.block}, nil
}
func (c *sw2Chain) InterceptStreamEnd(context.Context, *response.StreamMeta) (*response.EndResult, error) {
	return &response.EndResult{Action: "legacy_end"}, nil
}
func (c *sw2Chain) FailClosedOnNonStreamError() bool { return true }

type sw2FlushChain struct{ sw2Chain }

func (c *sw2FlushChain) FlushStreamPending(context.Context, *response.StreamMeta) ([]byte, error) {
	c.block = true
	return []byte("pending-frame"), nil
}

func TestSW2ResponseChainNilOffAndShadow(t *testing.T) {
	inner := &sw2Chain{}
	h := &ChatHandler{responseInterceptor: inner}
	if h.kernelResponseInterceptor() != inner {
		t.Fatal("nil kernel must return stored interceptor unchanged")
	}
	h.securityKernel = sw2Kernel(seckernel.ModeOff, []string{"*"}, []seckernel.EnforcementPoint{seckernel.P6OutputGuard}, false, nil)
	if h.kernelResponseInterceptor() != inner {
		t.Fatal("off kernel must return stored interceptor unchanged")
	}

	var events []seckernel.ShadowDiffEvent
	k := sw2Kernel(seckernel.ModeShadow, []string{"*"}, []seckernel.EnforcementPoint{seckernel.P6OutputGuard}, false, func(ev seckernel.ShadowDiffEvent) { events = append(events, ev) })
	sw2BlockPlugin(k, seckernel.P6OutputGuard)
	h.securityKernel = k
	obs := h.kernelResponseInterceptor()
	res, err := obs.InterceptNonStream(context.Background(), &response.InterceptRequest{RequestID: "r1", TenantID: "t1", ResponseBody: []byte(sw2Secret)})
	if err != nil || res.ShouldBlock {
		t.Fatalf("shadow must not block: %+v %v", res, err)
	}
	if len(events) != 1 || events[0].Point != seckernel.P6OutputGuard {
		t.Fatalf("expected one P6 diff, got %+v", events)
	}
	if strings.Contains(strings.Join(events[0].RuleIDs, ",")+events[0].RequestID, sw2Secret) {
		t.Fatal("diff leaked plaintext")
	}
	if !obs.(interface{ FailClosedOnNonStreamError() bool }).FailClosedOnNonStreamError() {
		t.Fatal("fail-closed marker lost")
	}
	end, _ := obs.InterceptStreamEnd(context.Background(), &response.StreamMeta{})
	if end.Action != "legacy_end" {
		t.Fatal("stream end must delegate")
	}
}

func TestSW2ResponseChainFlushForwarding(t *testing.T) {
	k := sw2Kernel(seckernel.ModeShadow, []string{"*"}, []seckernel.EnforcementPoint{seckernel.P6OutputGuard}, false, nil)
	fc := &sw2FlushChain{}
	p, err := (&kernelChainObserver{inner: fc, k: k}).FlushStreamPending(context.Background(), &response.StreamMeta{})
	if err != nil || !fc.block || !bytes.Equal(p, []byte("pending-frame")) {
		t.Fatalf("flush not forwarded: %q %v", p, err)
	}
	p, err = (&kernelChainObserver{inner: &sw2Chain{}, k: k}).FlushStreamPending(context.Background(), &response.StreamMeta{})
	if err != nil || p != nil {
		t.Fatalf("non-flushing inner must yield nil,nil: %q %v", p, err)
	}
}

func TestSW2ResponseChainActiveBankBlocks(t *testing.T) {
	k := sw2Kernel(seckernel.ModeActive, []string{"bank-t"}, []seckernel.EnforcementPoint{seckernel.P6OutputGuard, seckernel.P5EgressGate}, true, nil)
	o := &kernelChainObserver{inner: &sw2Chain{}, k: k}
	res, _ := o.InterceptNonStream(context.Background(), &response.InterceptRequest{TenantID: "bank-t"})
	if !res.ShouldBlock {
		t.Fatal("bank active with no plugin must fail closed at P6")
	}
	res, _ = o.InterceptNonStream(context.Background(), &response.InterceptRequest{TenantID: "other"})
	if res.ShouldBlock {
		t.Fatal("tenant outside allowlist must keep legacy result")
	}
	ch, _ := o.InterceptStreamChunk(context.Background(), []byte("x"), &response.StreamMeta{TenantID: "bank-t"})
	if !ch.ShouldBlock {
		t.Fatal("bank active must block stream chunk")
	}
	kd := sw2Kernel(seckernel.ModeActive, []string{"*"}, []seckernel.EnforcementPoint{seckernel.P6OutputGuard}, false, nil)
	res, _ = (&kernelChainObserver{inner: &sw2Chain{}, k: kd}).InterceptNonStream(context.Background(), &response.InterceptRequest{TenantID: "x"})
	if res.ShouldBlock {
		t.Fatal("default profile active with no plugin must keep legacy allow")
	}
}

// ─────────────────────────────────────────────────────────────────────────────
// 回归测试（2026-12-20 12h 审计轮）：shadow 模式 Modify 误报
// ─────────────────────────────────────────────────────────────────────────────

// sw2PassthroughMW 不改写请求体（原样透传给下游）—— 生产 SmartSaniGuard 在
// 没有命中任何敏感词时就是这个行为。
func sw2PassthroughMW(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(b))
		r.ContentLength = int64(len(b))
		next.ServeHTTP(w, r)
	})
}

// sw2DrainDownstream 模拟生产下游：读走 body 且**不还原**
// （domains/streaming/request_meta.go 的 readRequestBody 就是这个语义）。
func sw2DrainDownstream(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	_, _ = w.Write([]byte("ok:" + string(b)))
}

// TestSW2InputShadowNoFalsePositiveOnUnchangedBody —— ★ shadow 不得把"下游读走
// 了 body"误报成"legacy 改写了 body" ★
//
// ★ 原缺陷：改写判定用的是 legacy.ServeHTTP **返回之后**再读一次 body，而此时
// ★ 下游已经把 body 读空（readRequestBody 不还原）⇒ ⇒ before≠after 恒成立
// ⇒ ⇒ **每个请求**都被记成 ActionRedact ⇒ ⇒ shadow diff 信号 100% 误报。
func TestSW2InputShadowNoFalsePositiveOnUnchangedBody(t *testing.T) {
	var mu sync.Mutex
	var events []seckernel.ShadowDiffEvent
	k := sw2Kernel(seckernel.ModeShadow, []string{"*"}, []seckernel.EnforcementPoint{seckernel.P3InputSanitize}, false, func(ev seckernel.ShadowDiffEvent) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	})
	h := kernelSanitizeInput(k, sw2PassthroughMW, nil)(http.HandlerFunc(sw2DrainDownstream))
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader("plain-no-secret"))
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if rr.Body.String() != "ok:plain-no-secret" {
		t.Fatalf("shadow must not alter the response, got %q", rr.Body.String())
	}
	mu.Lock()
	defer mu.Unlock()
	for _, ev := range events {
		if ev.LegacyAction == seckernel.ActionRedact {
			t.Fatalf("shadow reported a false Modify diff for an unchanged body: %+v", ev)
		}
	}
	if k.Metrics().ShadowDiffCount != 0 {
		t.Fatalf("shadow recorded %d diffs for an unchanged body", k.Metrics().ShadowDiffCount)
	}
}

// TestSW2InputShadowStillDetectsRealRedaction —— ★ 真改写仍必须被识别为 Modify ★
func TestSW2InputShadowStillDetectsRealRedaction(t *testing.T) {
	var mu sync.Mutex
	var events []seckernel.ShadowDiffEvent
	k := sw2Kernel(seckernel.ModeShadow, []string{"*"}, []seckernel.EnforcementPoint{seckernel.P3InputSanitize}, false, func(ev seckernel.ShadowDiffEvent) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	})
	h := kernelSanitizeInput(k, sw2LegacyMW, nil)(http.HandlerFunc(sw2DrainDownstream))
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader("id="+sw2Secret))
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if !strings.Contains(rr.Body.String(), "{SENSITIVE:id:1}") {
		t.Fatalf("expected the redacted body to reach the downstream, got %q", rr.Body.String())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(events) != 1 || events[0].LegacyAction != seckernel.ActionRedact || !events[0].LegacyModified {
		t.Fatalf("a real redaction must be reported as a Modify diff, got %+v", events)
	}
}

func TestSW2ArmorActiveBlockSurfacesError(t *testing.T) {
	k := sw2Kernel(seckernel.ModeActive, []string{"tenant-bank"}, []seckernel.EnforcementPoint{seckernel.P3InputSanitize}, true, nil)
	sw2BlockPlugin(k, seckernel.P3InputSanitize)
	h := &ChatHandler{securityKernel: k, armorJudge: armor.Noop()}
	_, err := h.kernelArmorScore(context.Background(), "req-armor-1", "tenant-bank", armor.ScoreRequest{Prompt: "hello"})
	if err == nil {
		t.Fatal("expected active kernel block to surface as error")
	}
	var blockErr *kernelArmorBlockedError
	if !errors.As(err, &blockErr) {
		t.Fatalf("expected *kernelArmorBlockedError, got %T: %v", err, err)
	}
	if blockErr.verdict.Point != seckernel.P3InputSanitize {
		t.Fatalf("unexpected block verdict: %+v", blockErr.verdict)
	}
	// Shadow mode must keep the legacy judge result unchanged.
	ks := sw2Kernel(seckernel.ModeShadow, []string{"tenant-bank"}, []seckernel.EnforcementPoint{seckernel.P3InputSanitize}, false, nil)
	sw2BlockPlugin(ks, seckernel.P3InputSanitize)
	hs := &ChatHandler{securityKernel: ks, armorJudge: armor.Noop()}
	if _, err := hs.kernelArmorScore(context.Background(), "req-armor-2", "tenant-bank", armor.ScoreRequest{Prompt: "hello"}); err != nil {
		t.Fatalf("shadow must not alter armor result: %v", err)
	}
}

func TestSW2StreamEndIsObservedAndDeniedFollowUpStripped(t *testing.T) {
	var mu sync.Mutex
	var events []seckernel.ShadowDiffEvent
	k := sw2Kernel(seckernel.ModeShadow, []string{"*"}, []seckernel.EnforcementPoint{seckernel.P6OutputGuard}, false, func(ev seckernel.ShadowDiffEvent) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	})
	sw2BlockPlugin(k, seckernel.P6OutputGuard)
	o := &kernelChainObserver{inner: &sw2Chain{}, k: k}
	end, err := o.InterceptStreamEnd(context.Background(), &response.StreamMeta{RequestID: "req-end-1", TenantID: "t1"})
	if err != nil || end == nil || end.Action != "legacy_end" {
		t.Fatalf("shadow must delegate stream end result: end=%+v err=%v", end, err)
	}
	mu.Lock()
	got := len(events)
	mu.Unlock()
	if got != 1 || events[0].Point != seckernel.P6OutputGuard || events[0].KernelAction != seckernel.ActionBlock {
		t.Fatalf("expected one P6 stream-end observation, got %+v", events)
	}

	// Active bank denial strips the follow-up injection.
	ka := sw2Kernel(seckernel.ModeActive, []string{"bank-t"}, []seckernel.EnforcementPoint{seckernel.P6OutputGuard}, true, nil)
	sw2BlockPlugin(ka, seckernel.P6OutputGuard)
	oa := &kernelChainObserver{inner: &sw2EndFollowUpChain{}, k: ka}
	end, err = oa.InterceptStreamEnd(context.Background(), &response.StreamMeta{RequestID: "req-end-2", TenantID: "bank-t"})
	if err != nil {
		t.Fatal(err)
	}
	if len(end.InjectFollowUp) != 0 || end.Action != "security_kernel_blocked" {
		t.Fatalf("expected follow-up stripped on active deny, got %+v", end)
	}
}

type sw2EndFollowUpChain struct{ sw2Chain }

func (c *sw2EndFollowUpChain) InterceptStreamEnd(context.Context, *response.StreamMeta) (*response.EndResult, error) {
	return &response.EndResult{InjectFollowUp: []byte("follow-up"), Action: "goal_continue"}, nil
}

func TestSW2InputMiddlewareAttachesPinnedSnapshot(t *testing.T) {
	k := sw2Kernel(seckernel.ModeShadow, []string{"*"}, []seckernel.EnforcementPoint{seckernel.P3InputSanitize}, false, nil)
	sw2BlockPlugin(k, seckernel.P3InputSanitize)
	var sawSnap bool
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawSnap = seckernel.RequestSnapshotFromContext(r.Context()) != nil
		w.WriteHeader(http.StatusOK)
	})
	mw := kernelSanitizeInput(k, sw2LegacyMW, nil)
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader("id="+sw2Secret))
	rr := httptest.NewRecorder()
	mw(next).ServeHTTP(rr, req)
	if !sawSnap {
		t.Fatal("downstream request context must carry the pinned kernel snapshot")
	}
}

type sw2ErrJudge struct{}

func (sw2ErrJudge) Score(context.Context, armor.ScoreRequest) (armor.ScoreResponse, error) {
	return armor.ScoreResponse{}, errors.New("judge timeout")
}

type sw2LegacyMirror struct{}

func (sw2LegacyMirror) eval(_ context.Context, _ *seckernel.RequestSnapshot, req seckernel.EvalRequest) (seckernel.Verdict, error) {
	if req.Legacy != nil {
		return *req.Legacy, nil
	}
	return seckernel.Verdict{Point: req.Point, Action: seckernel.ActionAllow}, nil
}

func TestSW2ArmorJudgeErrorStaysObserveOnly(t *testing.T) {
	k := sw2Kernel(seckernel.ModeActive, []string{"bank-t"}, []seckernel.EnforcementPoint{seckernel.P3InputSanitize}, true, nil)
	if err := k.RegisterBuiltin(seckernel.P3InputSanitize, seckernel.PluginRef{
		PluginID: "builtin.test.mirror", Version: "1", SecurityClass: true, Healthy: true,
		DataAccess: seckernel.DataAccessPlaintext, TrustDomain: seckernel.TrustDomainInProcess,
	}, sw2LegacyMirror{}.eval); err != nil {
		t.Fatal(err)
	}
	h := &ChatHandler{securityKernel: k, armorJudge: sw2ErrJudge{}}
	_, err := h.kernelArmorScore(context.Background(), "req-armor-err", "bank-t", armor.ScoreRequest{Prompt: "hello"})
	if err == nil {
		t.Fatal("expected legacy judge error to be returned")
	}
	var blockErr *kernelArmorBlockedError
	if errors.As(err, &blockErr) {
		t.Fatalf("judge transport error must stay observe-only, got kernel block: %v", err)
	}
}

func TestSW2PrepareSanitizeRequestAttachesKernelSnapshot(t *testing.T) {
	k := sw2Kernel(seckernel.ModeShadow, []string{"default"}, []seckernel.EnforcementPoint{seckernel.P3InputSanitize}, false, nil)
	h := &ChatHandler{securityKernel: k}
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"x"}`))
	r, ok := h.prepareSanitizeRequest(req)
	if !ok {
		t.Fatal("no-verifier mode should authorize the request")
	}
	snap := seckernel.RequestSnapshotFromContext(r.Context())
	if snap == nil || snap.TenantID != "default" {
		t.Fatalf("expected pinned snapshot for default tenant, got %+v", snap)
	}
}

func TestSW2PinnedSnapshotReusedByArmorAndStreamEnd(t *testing.T) {
	var mu sync.Mutex
	var events []seckernel.ShadowDiffEvent
	k := sw2Kernel(seckernel.ModeShadow, []string{"*"},
		[]seckernel.EnforcementPoint{seckernel.P3InputSanitize, seckernel.P6OutputGuard}, false,
		func(ev seckernel.ShadowDiffEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		})
	k.UpdatePolicyVersion("v1")
	sw2BlockPlugin(k, seckernel.P3InputSanitize)
	sw2BlockPlugin(k, seckernel.P6OutputGuard)
	snap := k.PinRequest(seckernel.RequestMeta{RequestID: "r-pin", TenantID: "t1"})
	ctx := seckernel.WithRequestSnapshot(context.Background(), snap)
	k.UpdatePolicyVersion("v2")

	h := &ChatHandler{securityKernel: k, armorJudge: armor.Noop()}
	if _, err := h.kernelArmorScore(ctx, "r-pin", "t1", armor.ScoreRequest{Prompt: "hello"}); err != nil {
		t.Fatalf("shadow armor must not error: %v", err)
	}
	o := &kernelChainObserver{inner: &sw2Chain{}, k: k}
	if _, err := o.InterceptStreamEnd(ctx, &response.StreamMeta{RequestID: "r-pin", TenantID: "t1"}); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(events) != 2 {
		t.Fatalf("expected 2 shadow diff events (armor + stream end), got %+v", events)
	}
	for i, ev := range events {
		if ev.PolicyVersion != "v1" {
			t.Fatalf("event %d drifted to policy %q, want pinned v1", i, ev.PolicyVersion)
		}
	}
}
