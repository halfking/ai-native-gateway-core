package kernel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestDefaultConfigAllOff(t *testing.T) {
	cfg, err := LoadConfigFromLookup(func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Enabled {
		t.Fatalf("expected Enabled=false by default")
	}
	if cfg.Mode != ModeOff {
		t.Fatalf("expected Mode=%q, got %q", ModeOff, cfg.Mode)
	}
	if cfg.BankProfileEnabled {
		t.Fatalf("expected BankProfileEnabled=false by default")
	}
	for _, p := range AllEnforcementPoints() {
		if m := cfg.EffectiveMode("any-tenant", p); m != ModeOff {
			t.Fatalf("expected EffectiveMode=off for %s, got %s", p, m)
		}
	}
	if prof := cfg.ProfileForTenant("any-tenant"); prof != ProfileDefault {
		t.Fatalf("expected ProfileDefault, got %s", prof)
	}
}

func TestLoadConfigFromLookup(t *testing.T) {
	env := map[string]string{
		"LLM_GATEWAY_SECURITY_KERNEL_ENABLED":              "true",
		"LLM_GATEWAY_SECURITY_KERNEL_MODE":                 "shadow",
		"LLM_GATEWAY_SECURITY_KERNEL_TENANTS":              "tenant-a, tenant-b",
		"LLM_GATEWAY_SECURITY_KERNEL_POINTS":               "P3,p6",
		"LLM_GATEWAY_SECURITY_KERNEL_POINT_P5":             "true",
		"LLM_GATEWAY_BANK_SECURITY_PROFILE":                "false",
		"LLM_GATEWAY_BANK_SECURITY_TENANTS":                "tenant-b",
		"LLM_GATEWAY_SECURITY_KERNEL_ALLOW_LOCAL_FALLBACK": "true",
		"LLM_GATEWAY_SECURITY_KERNEL_LOCAL_MODEL":          "local-qwen-bank",
		"LLM_GATEWAY_SECURITY_KERNEL_POLICY_VERSION":       "v2026.12.19",
	}
	cfg, err := LoadConfigFromLookup(func(k string) (string, bool) {
		v, ok := env[k]
		return v, ok
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.EffectiveMode("tenant-a", P3InputSanitize) != ModeShadow {
		t.Fatalf("expected shadow for tenant-a/P3")
	}
	if cfg.EffectiveMode("tenant-a", P5EgressGate) != ModeShadow {
		t.Fatalf("expected shadow for tenant-a/P5")
	}
	if cfg.EffectiveMode("tenant-a", P4PolicyDecide) != ModeOff {
		t.Fatalf("expected off for tenant-a/P4 (not enabled)")
	}
	if cfg.EffectiveMode("tenant-c", P3InputSanitize) != ModeOff {
		t.Fatalf("expected off for tenant-c (not in allowlist)")
	}
	if cfg.ProfileForTenant("tenant-a") != ProfileDefault {
		t.Fatalf("expected default profile for tenant-a")
	}
	if cfg.ProfileForTenant("tenant-b") != ProfileBank {
		t.Fatalf("expected bank profile for tenant-b")
	}

	// Invalid mode must fail closed with error.
	_, err = LoadConfigFromLookup(func(k string) (string, bool) {
		if k == "LLM_GATEWAY_SECURITY_KERNEL_MODE" {
			return "invalid-mode", true
		}
		return "", false
	})
	if err == nil {
		t.Fatalf("expected error on invalid mode")
	}
}

func TestModeOffByteIdenticalPassthrough(t *testing.T) {
	k := New(DefaultConfig())
	var kernelCalled atomic.Int32
	err := k.RegisterBuiltin(P6OutputGuard, PluginRef{
		PluginID:      "builtin.output",
		Version:       "1.0.0",
		SecurityClass: true,
		DataAccess:    DataAccessPlaintext,
		TrustDomain:   TrustDomainInProcess,
		Healthy:       true,
	}, func(ctx context.Context, snap *RequestSnapshot, req EvalRequest) (Verdict, error) {
		kernelCalled.Add(1)
		return Verdict{Point: P6OutputGuard, Action: ActionBlock}, nil
	})
	if err != nil {
		t.Fatalf("register builtin failed: %v", err)
	}

	const legacyPayload = "exact-legacy-bytes-你好世界-12345"

	// ★ 这里直接用生产真正调用的原语 Execute（而不是已删除的适配器）：
	// off 模式下 Execute 必须逐字返回 legacy 结果，且**一次都不调用**内核求值器。
	out, verdict, err := Execute(k, context.Background(), nil, EvalRequest{
		Meta:    RequestMeta{RequestID: "req-off-1", TenantID: "tenant-a"},
		Point:   P6OutputGuard,
		Payload: legacyPayload,
	}, func(context.Context) (string, Verdict, error) {
		return legacyPayload + "::legacy", Verdict{
			Point:    P6OutputGuard,
			Action:   ActionRedact,
			Modified: true,
		}, nil
	}, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out != legacyPayload+"::legacy" {
		t.Fatalf("expected exact legacy output, got %q", out)
	}
	if verdict.Action != ActionRedact || !verdict.Modified {
		t.Fatalf("unexpected verdict: %+v", verdict)
	}
	if kernelCalled.Load() != 0 {
		t.Fatalf("expected kernel evaluator never called in off mode, got %d", kernelCalled.Load())
	}
}

func TestModeShadowDiffCountZeroPlaintextAndExactLegacyReturn(t *testing.T) {
	const secretPlaintext = "SECRET_CUSTOMER_ID_622202199001018888"

	var mu sync.Mutex
	var events []ShadowDiffEvent

	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.Mode = ModeShadow
	cfg.Tenants = map[string]bool{"tenant-shadow": true}
	cfg.EnabledPoints = map[EnforcementPoint]bool{P6OutputGuard: true, P3InputSanitize: true}
	cfg.PolicyVersion = "v2026.12.19-shadow"

	k := New(cfg, WithDiffObserver(func(ev ShadowDiffEvent) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	}))

	// Kernel returns ActionBlock while legacy returns ActionAllow -> must record diff
	// but still return exact legacy output and never leak secretPlaintext in event.
	if err := k.RegisterBuiltin(P6OutputGuard, PluginRef{
		PluginID:      "builtin.output.strict",
		Version:       "1.0.0",
		SecurityClass: true,
		DataAccess:    DataAccessPlaintext,
		TrustDomain:   TrustDomainInProcess,
		Healthy:       true,
	}, func(ctx context.Context, snap *RequestSnapshot, req EvalRequest) (Verdict, error) {
		return Verdict{
			Point:    P6OutputGuard,
			Action:   ActionBlock,
			RuleIDs:  []string{"rule.pii.id_card"},
			Severity: "high",
			Reason:   "matched_pii_rule",
		}, nil
	}); err != nil {
		t.Fatalf("register failed: %v", err)
	}

	// Register a panicking evaluator at P3 to prove shadow mode never disrupts legacy.
	if err := k.RegisterBuiltin(P3InputSanitize, PluginRef{
		PluginID:      "builtin.input.panic",
		Version:       "1.0.0",
		SecurityClass: true,
		DataAccess:    DataAccessPlaintext,
		TrustDomain:   TrustDomainInProcess,
		Healthy:       true,
	}, func(ctx context.Context, snap *RequestSnapshot, req EvalRequest) (Verdict, error) {
		panic("simulated kernel bug")
	}); err != nil {
		t.Fatalf("register P3 failed: %v", err)
	}

	// ★ 生产真正调用的原语：Execute（响应链）与 ObserveLegacy（输入/armor 轨）。
	meta := RequestMeta{RequestID: "req-shadow-1", TenantID: "tenant-shadow"}
	out, verdict, err := Execute(k, context.Background(), nil, EvalRequest{
		Meta:    meta,
		Point:   P6OutputGuard,
		Payload: secretPlaintext,
	}, func(context.Context) (string, Verdict, error) {
		return secretPlaintext, Verdict{Point: P6OutputGuard, Action: ActionAllow}, nil
	}, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out != secretPlaintext {
		t.Fatalf("shadow mode must return exact legacy output, got %q", out)
	}
	if verdict.Action != ActionAllow {
		t.Fatalf("shadow mode must return exact legacy verdict, got %+v", verdict)
	}

	// P3 上装一个会 panic 的求值器：shadow 轨必须吞掉 panic、把它记成差异事件，
	// 并且**不把 panic 变成请求链路上的错误**。
	//
	// ★ ObserveLegacy 在 shadow 轨返回的是**内核裁决**（供差异比对），
	//   调用方仍按 legacy 行为走 —— 所以这里断言「panic 被收敛成
	//   kernel_shadow_panic 裁决 + legacy 裁决原样不变」。
	legacyP3 := Verdict{Point: P3InputSanitize, Action: ActionAlertOnly, Reason: "legacy_armor_observe"}
	mode, av := k.ObserveLegacy(context.Background(), nil, meta, P3InputSanitize, legacyP3, 0)
	if mode != ModeShadow {
		t.Fatalf("expected shadow mode, got %s", mode)
	}
	if av.Action != ActionBlock || av.Reason != "kernel_shadow_panic" {
		t.Fatalf("shadow panic must be contained as a kernel verdict, got %+v", av)
	}
	if legacyP3.Action != ActionAlertOnly || legacyP3.Reason != "legacy_armor_observe" {
		t.Fatalf("shadow must leave the legacy verdict untouched, got %+v", legacyP3)
	}

	metrics := k.Metrics()
	if metrics.ShadowEvaluations != 2 || metrics.ShadowDiffCount != 2 || metrics.ShadowKernelErrors != 1 {
		t.Fatalf("unexpected shadow metrics: %+v", metrics)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(events) != 2 {
		t.Fatalf("expected 2 diff events, got %d", len(events))
	}
	rawJSON, err := json.Marshal(events)
	if err != nil {
		t.Fatalf("marshal diff events: %v", err)
	}
	if strings.Contains(string(rawJSON), secretPlaintext) {
		t.Fatalf("shadow diff event leaked plaintext content: %s", string(rawJSON))
	}
	if events[0].LegacyAction != ActionAllow || events[0].KernelAction != ActionBlock {
		t.Fatalf("unexpected event[0]: %+v", events[0])
	}
	if events[1].KernelErrCode != "kernel_panic" {
		t.Fatalf("expected kernel_panic err code, got %+v", events[1])
	}
}

func TestModeActiveTenantAndPointCanary(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.Mode = ModeActive
	cfg.Tenants = map[string]bool{"tenant-canary": true}
	cfg.EnabledPoints = map[EnforcementPoint]bool{P5EgressGate: true}

	k := New(cfg)
	if err := k.RegisterBuiltin(P5EgressGate, PluginRef{
		PluginID:      "builtin.egress",
		Version:       "1.0.0",
		SecurityClass: true,
		DataAccess:    DataAccessMetadata,
		TrustDomain:   TrustDomainInProcess,
		Healthy:       true,
	}, func(ctx context.Context, snap *RequestSnapshot, req EvalRequest) (Verdict, error) {
		return Verdict{Point: P5EgressGate, Action: ActionBlock, Reason: "blocked_by_kernel"}, nil
	}); err != nil {
		t.Fatalf("register failed: %v", err)
	}

	// 1. Canary tenant + enabled point P5 -> blocked by kernel.
	allowed, v, err := Execute(k, context.Background(), nil, EvalRequest{
		Meta:  RequestMeta{TenantID: "tenant-canary"},
		Point: P5EgressGate,
	}, func(context.Context) (bool, Verdict, error) {
		return true, Verdict{Point: P5EgressGate, Action: ActionAllow, Reason: "legacy_allow"}, nil
	}, func(_ context.Context, verdict Verdict) (bool, error) {
		return verdict.Action != ActionBlock, nil
	})
	if err != nil || allowed || v.Action != ActionBlock {
		t.Fatalf("expected canary tenant P5 block, got allowed=%v v=%+v err=%v", allowed, v, err)
	}

	// 2. Non-canary tenant + P5 -> passthrough to legacy allow.
	allowed, v, err = Execute(k, context.Background(), nil, EvalRequest{
		Meta:  RequestMeta{TenantID: "tenant-other"},
		Point: P5EgressGate,
	}, func(context.Context) (bool, Verdict, error) {
		return true, Verdict{Point: P5EgressGate, Action: ActionAllow, Reason: "legacy_allow"}, nil
	}, func(_ context.Context, verdict Verdict) (bool, error) {
		return verdict.Action != ActionBlock, nil
	})
	if err != nil || !allowed || v.Action != ActionAllow {
		t.Fatalf("expected non-canary tenant passthrough allow, got allowed=%v v=%+v err=%v", allowed, v, err)
	}

	// 3. Canary tenant + disabled point P4 -> passthrough to legacy allow.
	allowed, v, err = Execute(k, context.Background(), nil, EvalRequest{
		Meta:  RequestMeta{TenantID: "tenant-canary"},
		Point: P4PolicyDecide,
	}, func(context.Context) (bool, Verdict, error) {
		return true, Verdict{Point: P4PolicyDecide, Action: ActionAllow, Reason: "legacy_mcp_allow"}, nil
	}, func(_ context.Context, verdict Verdict) (bool, error) {
		return verdict.Action != ActionBlock, nil
	})
	if err != nil || !allowed || v.Action != ActionAllow {
		t.Fatalf("expected disabled point P4 passthrough allow, got allowed=%v v=%+v err=%v", allowed, v, err)
	}
}

func TestBankProfilePEPAwareHandleFailure(t *testing.T) {
	extPlugin := PluginRef{
		PluginID:      "kx.dlp.sidecar",
		Version:       "1.2.0",
		SecurityClass: true,
		Builtin:       false,
		DataAccess:    DataAccessRedacted,
		TrustDomain:   TrustDomainSameHost,
		Healthy:       true,
	}
	builtinPlugin := &PluginRef{
		PluginID:      "builtin.sani",
		Version:       "1.0.0",
		SecurityClass: true,
		Builtin:       true,
		DataAccess:    DataAccessPlaintext,
		TrustDomain:   TrustDomainInProcess,
		Healthy:       true,
	}

	// Mandatory block points in Bank Profile: P0, P1, P6, P7 must ALWAYS block
	// even when AllowLocalFallback=true and OutputGuardHealthy=true.
	for _, pt := range []EnforcementPoint{P0Auth, P1Profile, P6OutputGuard, P7Restore} {
		dec := HandleFailure(pt, ProfileBank, extPlugin, builtinPlugin, FailureOptions{
			AllowLocalFallback: true,
			LocalApprovedModel: "local-qwen-bank",
			OutputGuardHealthy: true,
			Err:                context.DeadlineExceeded,
		})
		if dec.Action != ActionBlock || dec.FallbackToBuiltin {
			t.Fatalf("Bank %s failure must force ActionBlock without builtin fallback, got %+v", pt, dec)
		}
	}

	// P2-P5 in Bank Profile: route_local ONLY when AllowLocalFallback && LocalApprovedModel != "" && OutputGuardHealthy.
	for _, pt := range []EnforcementPoint{P2Classify, P3InputSanitize, P4PolicyDecide, P5EgressGate} {
		decRoute := HandleFailure(pt, ProfileBank, extPlugin, builtinPlugin, FailureOptions{
			AllowLocalFallback: true,
			LocalApprovedModel: "local-qwen-bank",
			OutputGuardHealthy: true,
			Err:                context.DeadlineExceeded,
		})
		if decRoute.Action != ActionRouteLocal || decRoute.TargetModel != "local-qwen-bank" || decRoute.FallbackToBuiltin {
			t.Fatalf("Bank %s with healthy P6 & local fallback should route_local, got %+v", pt, decRoute)
		}

		// When P6 OutputGuard is unhealthy, P2-P5 MUST NOT route_local -> ActionBlock!
		decUnhealthy := HandleFailure(pt, ProfileBank, extPlugin, builtinPlugin, FailureOptions{
			AllowLocalFallback: true,
			LocalApprovedModel: "local-qwen-bank",
			OutputGuardHealthy: false,
			Err:                context.DeadlineExceeded,
		})
		if decUnhealthy.Action != ActionBlock || decUnhealthy.FallbackToBuiltin {
			t.Fatalf("Bank %s with unhealthy P6 must force ActionBlock, got %+v", pt, decUnhealthy)
		}

		// When AllowLocalFallback is false -> ActionBlock!
		decNoFallback := HandleFailure(pt, ProfileBank, extPlugin, builtinPlugin, FailureOptions{
			AllowLocalFallback: false,
			LocalApprovedModel: "local-qwen-bank",
			OutputGuardHealthy: true,
			Err:                context.DeadlineExceeded,
		})
		if decNoFallback.Action != ActionBlock || decNoFallback.FallbackToBuiltin {
			t.Fatalf("Bank %s without local fallback must force ActionBlock, got %+v", pt, decNoFallback)
		}
	}

	// Default profile: external plugin failure falls back to builtin.
	decDefault := HandleFailure(P3InputSanitize, ProfileDefault, extPlugin, builtinPlugin, FailureOptions{
		Err: errors.New("ipc timeout"),
	})
	if !decDefault.FallbackToBuiltin {
		t.Fatalf("Default profile external failure should fallback to builtin, got %+v", decDefault)
	}
}

func TestValidatePluginAccessAndEgress(t *testing.T) {
	if err := ValidatePluginAccess(PluginRef{
		PluginID:              "bad.egress.plugin",
		DataAccess:            DataAccessPlaintext,
		RequiresNetworkEgress: true,
		TrustDomain:           TrustDomainInProcess,
		Healthy:               true,
	}); err == nil {
		t.Fatalf("expected error for network-egress plugin requesting original_text")
	}

	if err := ValidatePluginAccess(PluginRef{
		PluginID:    "bad.sidecar.plugin",
		DataAccess:  DataAccessPlaintext,
		TrustDomain: TrustDomainExternal,
		Healthy:     true,
	}); err == nil {
		t.Fatalf("expected error for external sidecar plugin requesting original_text")
	}

	vRoute := EvaluateEgress(ProfileBank, DataTierHighSensitive, ResidencyOverseas, "local-qwen-bank")
	if vRoute.Action != ActionRouteLocal || vRoute.TargetModel != "local-qwen-bank" {
		t.Fatalf("expected bank high-sensitive overseas to route_local, got %+v", vRoute)
	}

	vBlock := EvaluateEgress(ProfileBank, DataTierSensitive, ResidencyUnknown, "")
	if vBlock.Action != ActionBlock {
		t.Fatalf("expected bank sensitive unknown residency without local model to block, got %+v", vBlock)
	}
}

func TestRequestSnapshotPinningConcurrency(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.Mode = ModeActive
	cfg.Tenants = map[string]bool{"*": true}
	cfg.EnabledPoints = map[EnforcementPoint]bool{P3InputSanitize: true, P6OutputGuard: true}
	cfg.BankProfileEnabled = true
	cfg.AllowLocalFallback = true
	cfg.LocalApprovedModel = "local-qwen-bank"
	cfg.PolicyVersion = "v1"

	k := New(cfg)
	if err := k.RegisterBuiltin(P3InputSanitize, PluginRef{
		PluginID:      "builtin.sani",
		Version:       "1.0.0",
		SecurityClass: true,
		DataAccess:    DataAccessPlaintext,
		TrustDomain:   TrustDomainInProcess,
		Healthy:       true,
	}, func(ctx context.Context, snap *RequestSnapshot, req EvalRequest) (Verdict, error) {
		return Verdict{Point: P3InputSanitize, Action: ActionAllow, PolicyVersion: snap.PolicyVersion}, nil
	}); err != nil {
		t.Fatalf("register builtin P3: %v", err)
	}

	// Pin a snapshot before hot upgrade.
	pinned := k.PinRequest(RequestMeta{RequestID: "sse-long-1", TenantID: "bank-t1"})
	if pinned.PolicyVersion != "v1" {
		t.Fatalf("expected pinned PolicyVersion=v1, got %s", pinned.PolicyVersion)
	}
	if p3, ok := pinned.PluginFor(P3InputSanitize); !ok || p3.PluginID != "builtin.sani" || p3.Version != "1.0.0" {
		t.Fatalf("expected pinned builtin.sani@1.0.0, got %+v (ok=%v)", p3, ok)
	}

	// Concurrently mutate policy version, config, health, and external plugin while
	// 32 goroutines evaluate pinned and newly-pinned requests.
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 2; i <= 20; i++ {
			k.UpdatePolicyVersion(fmt.Sprintf("v%d", i))
			k.SetOutputGuardHealthy(i%2 == 0)
			_ = k.RegisterExternal(P3InputSanitize, PluginRef{
				PluginID:      "ext.dlp",
				Version:       fmt.Sprintf("2.0.%d", i),
				SecurityClass: true,
				DataAccess:    DataAccessRedacted,
				TrustDomain:   TrustDomainSameHost,
				Healthy:       true,
			}, func(ctx context.Context, snap *RequestSnapshot, req EvalRequest) (Verdict, error) {
				return Verdict{Point: P3InputSanitize, Action: ActionAllow, PolicyVersion: snap.PolicyVersion}, nil
			})
		}
	}()

	for g := 0; g < 32; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				// Pinned snapshot must keep its original P1 version immutable.
				v, err := k.Evaluate(context.Background(), pinned, EvalRequest{
					Meta:  RequestMeta{RequestID: "sse-long-1", TenantID: "bank-t1"},
					Point: P3InputSanitize,
				}, nil)
				if err != nil || v.PolicyVersion != "v1" {
					t.Errorf("pinned request drifted: v=%+v err=%v", v, err)
					return
				}
				// Fresh request pins whatever version is current at P1.
				fresh := k.PinRequest(RequestMeta{RequestID: fmt.Sprintf("req-%d-%d", id, j), TenantID: "bank-t1"})
				if fresh.Profile != ProfileBank || fresh.PolicyVersion == "" {
					t.Errorf("invalid fresh snapshot: %+v", fresh)
					return
				}
			}
		}(g)
	}
	wg.Wait()
}

// ── 12 小时审计轮新增：超时护栏 / panic 护栏 / 模式判定无深拷贝 / route-local 取值面 ──

// TestEvalTimeoutBoundsSlowPlugin —— 影子模式下慢插件不得拖垮主链路：
// ① 仍然逐字返回 legacy 结果；② 超时被记为 kernel_timeout；③ 耗时被上界约束。
func TestEvalTimeoutBoundsSlowPlugin(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.Mode = ModeShadow
	cfg.Tenants = map[string]bool{"*": true}
	cfg.EnabledPoints = map[EnforcementPoint]bool{P6OutputGuard: true}
	cfg.EvalTimeout = 50 * time.Millisecond

	var events []ShadowDiffEvent
	k := New(cfg, WithDiffObserver(func(ev ShadowDiffEvent) { events = append(events, ev) }))
	if err := k.RegisterBuiltin(P6OutputGuard, PluginRef{
		PluginID:      "builtin.slow",
		Version:       "1.0.0",
		SecurityClass: true,
		DataAccess:    DataAccessPlaintext,
		TrustDomain:   TrustDomainInProcess,
		Healthy:       true,
	}, func(ctx context.Context, snap *RequestSnapshot, req EvalRequest) (Verdict, error) {
		<-ctx.Done() // 遵守 ctx 的慢插件
		return Verdict{}, ctx.Err()
	}); err != nil {
		t.Fatalf("register builtin failed: %v", err)
	}

	legacyText := "legacy-out"

	start := time.Now()
	out, verdict, err := Execute(k, context.Background(), nil, EvalRequest{
		Meta:    RequestMeta{RequestID: "req-timeout-1", TenantID: "tenant-a"},
		Point:   P6OutputGuard,
		Payload: "payload",
	}, func(context.Context) (string, Verdict, error) {
		return legacyText, Verdict{Point: P6OutputGuard, Action: ActionAllow}, nil
	}, nil)
	elapsed := time.Since(start)

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out != legacyText || verdict.Action != ActionAllow {
		t.Fatalf("shadow mode must return the exact legacy result, got out=%q verdict=%+v", out, verdict)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("evaluation bound not applied: elapsed=%v", elapsed)
	}
	if len(events) != 1 {
		t.Fatalf("expected exactly one shadow diff event, got %d", len(events))
	}
	if events[0].KernelErrCode != "kernel_timeout" {
		t.Fatalf("expected kernel_timeout error code, got %q", events[0].KernelErrCode)
	}
	if m := k.Metrics(); m.ShadowKernelErrors != 1 {
		t.Fatalf("expected shadowKernelErrors=1, got %d", m.ShadowKernelErrors)
	}
}

// TestActiveModePluginPanicFailsClosed —— Active 轨的插件 panic 不得逃逸进请求链路，
// 且必须按 PEP-aware 规则仲裁（银行画像 ⇒ 阻断）。
func TestActiveModePluginPanicFailsClosed(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.Mode = ModeActive
	cfg.Tenants = map[string]bool{"*": true}
	cfg.EnabledPoints = map[EnforcementPoint]bool{P3InputSanitize: true}
	cfg.BankProfileEnabled = true
	cfg.EvalTimeout = time.Second

	k := New(cfg)
	if err := k.RegisterBuiltin(P3InputSanitize, PluginRef{
		PluginID:      "builtin.panic",
		Version:       "1.0.0",
		SecurityClass: true,
		DataAccess:    DataAccessPlaintext,
		TrustDomain:   TrustDomainInProcess,
		Healthy:       true,
	}, func(ctx context.Context, snap *RequestSnapshot, req EvalRequest) (Verdict, error) {
		panic("plugin boom")
	}); err != nil {
		t.Fatalf("register builtin failed: %v", err)
	}

	snap := k.PinRequest(RequestMeta{RequestID: "req-panic-1", TenantID: "bank-t1"})
	verdict, err := k.Evaluate(context.Background(), snap, EvalRequest{
		Meta:  RequestMeta{RequestID: "req-panic-1", TenantID: "bank-t1"},
		Point: P3InputSanitize,
	}, nil)
	if err != nil {
		t.Fatalf("panic must not surface as an error: %v", err)
	}
	if verdict.Action != ActionBlock {
		t.Fatalf("expected fail-closed block under bank profile, got %+v", verdict)
	}
	if verdict.Reason != "kernel_active_panic" {
		t.Fatalf("expected reason kernel_active_panic, got %q", verdict.Reason)
	}
}

// TestEffectiveModeDoesNotCloneConfig —— 每请求的模式判定不得走 Config() 深拷贝路径。
func TestEffectiveModeDoesNotCloneConfig(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.Mode = ModeShadow
	cfg.Tenants = map[string]bool{"tenant-a": true}
	cfg.EnabledPoints = map[EnforcementPoint]bool{P3InputSanitize: true}

	k := New(cfg)
	if m := k.EffectiveMode("tenant-a", P3InputSanitize); m != ModeShadow {
		t.Fatalf("expected shadow, got %s", m)
	}
	if m := k.EffectiveMode("tenant-b", P3InputSanitize); m != ModeOff {
		t.Fatalf("expected off for non-allowlisted tenant, got %s", m)
	}

	updated := cfg.Clone()
	updated.Mode = ModeActive
	k.UpdateConfig(updated)
	if m := k.EffectiveMode("tenant-a", P3InputSanitize); m != ModeActive {
		t.Fatalf("expected active after UpdateConfig, got %s", m)
	}
}

// TestRouteLocalModelHeaderIsReadable —— route-local 决策必须有一个明确的取值面，
// 否则下游无从消费（决策会被静默丢弃）。
//
// ★ 本包只**定义**这个 header 契约；真正写入 header 的是生产接线
// （domains/streaming/security_kernel_wire.go 的 kernelSanitizeInput），
// 因此「写入 → 下游读到」的端到端断言放在 streaming 包
// （security_kernel_routelocal_test.go），这里守的是取值面本身。
func TestRouteLocalModelHeaderIsReadable(t *testing.T) {
	if RouteLocalModelHeader == "" {
		t.Fatal("route-local header name must not be empty")
	}
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	if got := RouteLocalModelFromRequest(r); got != "" {
		t.Fatalf("expected empty route-local model before the kernel sets it, got %q", got)
	}
	r.Header.Set(RouteLocalModelHeader, "local-qwen-bank")
	if got := RouteLocalModelFromRequest(r); got != "local-qwen-bank" {
		t.Fatalf("expected the route-local model to be readable, got %q", got)
	}
	if got := RouteLocalModelFromRequest(nil); got != "" {
		t.Fatalf("expected empty route-local model for a nil request, got %q", got)
	}
}
