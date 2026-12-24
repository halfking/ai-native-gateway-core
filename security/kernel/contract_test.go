package kernel

import (
	"context"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway/sdk/secplug"
)

func TestValidatePluginAccessSharesSecplugBoundary(t *testing.T) {
	cases := []struct {
		name string
		ref  PluginRef
		ok   bool
	}{
		{"none access allowed with egress", PluginRef{PluginID: "p", DataAccess: DataAccessNone, TrustDomain: TrustDomainExternal, RequiresNetworkEgress: true}, true},
		{"metadata allowed with egress", PluginRef{PluginID: "p", DataAccess: DataAccessMetadata, TrustDomain: TrustDomainExternal, RequiresNetworkEgress: true}, true},
		{"plaintext with egress rejected", PluginRef{PluginID: "p", DataAccess: DataAccessPlaintext, TrustDomain: TrustDomainInProcess, RequiresNetworkEgress: true}, false},
		{"plaintext on external rejected", PluginRef{PluginID: "p", DataAccess: DataAccessPlaintext, TrustDomain: TrustDomainExternal}, false},
		{"plaintext on internal_net rejected", PluginRef{PluginID: "p", DataAccess: DataAccessPlaintext, TrustDomain: TrustDomainInternalNet}, false},
		{"plaintext same_host allowed", PluginRef{PluginID: "p", DataAccess: DataAccessPlaintext, TrustDomain: TrustDomainSameHost}, true},
		{"unknown data_access rejected", PluginRef{PluginID: "p", DataAccess: DataAccess("original_text"), TrustDomain: TrustDomainInProcess}, false},
		{"unknown trust_domain rejected", PluginRef{PluginID: "p", DataAccess: DataAccessMetadata, TrustDomain: TrustDomain("external_sidecar")}, false},
		{"missing plugin id rejected", PluginRef{DataAccess: DataAccessMetadata, TrustDomain: TrustDomainInProcess}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidatePluginAccess(tc.ref)
			if tc.ok && err != nil {
				t.Fatalf("expected ok, got %v", err)
			}
			if !tc.ok && err == nil {
				t.Fatalf("expected error")
			}
		})
	}
}

func TestHandleFailureMatchesSecplugDecision(t *testing.T) {
	ext := PluginRef{PluginID: "kx.dlp", SecurityClass: true, DataAccess: DataAccessRedacted, TrustDomain: TrustDomainSameHost, Healthy: true, SignatureVerified: true}
	bi := PluginRef{PluginID: "builtin.sani", Builtin: true, SecurityClass: true, DataAccess: DataAccessPlaintext, TrustDomain: TrustDomainInProcess, Healthy: true}
	biReg := bi.secplugRegistration()
	extReg := ext.secplugRegistration()

	cases := []FailureOptions{
		{AllowLocalFallback: true, LocalApprovedModel: "local-qwen", OutputGuardHealthy: true},
		{AllowLocalFallback: true, LocalApprovedModel: "", OutputGuardHealthy: true},
		{AllowLocalFallback: false, LocalApprovedModel: "local-qwen", OutputGuardHealthy: true},
		{AllowLocalFallback: true, LocalApprovedModel: "local-qwen", OutputGuardHealthy: false},
	}
	for _, pt := range []EnforcementPoint{P0Auth, P1Profile, P2Classify, P3InputSanitize, P4PolicyDecide, P5EgressGate, P6OutputGuard, P7Restore} {
		for _, opts := range cases {
			got := HandleFailure(pt, ProfileBank, ext, &bi, opts)
			want := secplug.DecideFailure(ProfileBank, pt, extReg, &biReg, secplug.FailurePolicyOptions{
				RouteLocalOnFailure:          opts.AllowLocalFallback,
				AllowUnredactedLocalFallback: opts.AllowLocalFallback && opts.LocalApprovedModel != "",
				OutputGuardHealthy:           opts.OutputGuardHealthy,
			})
			if got.Action != Action(want.Action) || got.FallbackToBuiltin != want.FallbackToBuiltin {
				t.Fatalf("point=%s opts=%+v: kernel=%+v secplug=%+v", pt, opts, got, want)
			}
			if got.Action == ActionRouteLocal && got.TargetModel != opts.LocalApprovedModel {
				t.Fatalf("route_local target mismatch: %+v", got)
			}
		}
	}
}

func TestRouteLocalGateOnDirectVerdict(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.Mode = ModeActive
	cfg.Tenants = map[string]bool{"*": true}
	cfg.EnabledPoints = map[EnforcementPoint]bool{P3InputSanitize: true, P6OutputGuard: true}

	k := New(cfg)
	if err := k.RegisterBuiltin(P3InputSanitize, PluginRef{
		PluginID: "builtin.route", Version: "1", SecurityClass: true, Healthy: true,
		DataAccess: DataAccessPlaintext, TrustDomain: TrustDomainInProcess,
	}, func(context.Context, *RequestSnapshot, EvalRequest) (Verdict, error) {
		return Verdict{Point: P3InputSanitize, Action: ActionRouteLocal, TargetModel: "plugin-chosen"}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := k.RegisterBuiltin(P6OutputGuard, PluginRef{
		PluginID: "builtin.route.p6", Version: "1", SecurityClass: true, Healthy: true,
		DataAccess: DataAccessPlaintext, TrustDomain: TrustDomainInProcess,
	}, func(context.Context, *RequestSnapshot, EvalRequest) (Verdict, error) {
		return Verdict{Point: P6OutputGuard, Action: ActionRouteLocal, TargetModel: "plugin-chosen"}, nil
	}); err != nil {
		t.Fatal(err)
	}

	// Preconditions missing -> route_local is downgraded to fail-closed block.
	v, _ := k.Evaluate(context.Background(), nil, EvalRequest{Meta: RequestMeta{TenantID: "t"}, Point: P3InputSanitize}, nil)
	if v.Action != ActionBlock {
		t.Fatalf("expected route_local without preconditions to block, got %+v", v)
	}

	// P6 never permits route_local even when preconditions hold.
	okCfg := cfg.Clone()
	okCfg.AllowLocalFallback = true
	okCfg.LocalApprovedModel = "local-qwen-bank"
	k.UpdateConfig(okCfg)
	v, _ = k.Evaluate(context.Background(), nil, EvalRequest{Meta: RequestMeta{TenantID: "t"}, Point: P6OutputGuard}, nil)
	if v.Action != ActionBlock {
		t.Fatalf("expected P6 route_local to block, got %+v", v)
	}
	v, _ = k.Evaluate(context.Background(), nil, EvalRequest{Meta: RequestMeta{TenantID: "t"}, Point: P3InputSanitize}, nil)
	if v.Action != ActionRouteLocal || v.TargetModel != "plugin-chosen" {
		t.Fatalf("expected route_local with explicit target, got %+v", v)
	}
}

func TestRegisterExternalSignatureAndPriorityGates(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.Mode = ModeActive
	cfg.BankProfileEnabled = true
	cfg.Tenants = map[string]bool{"*": true}
	cfg.EnabledPoints = map[EnforcementPoint]bool{P3InputSanitize: true}
	k := New(cfg)

	eval := func(context.Context, *RequestSnapshot, EvalRequest) (Verdict, error) {
		return Verdict{Point: P3InputSanitize, Action: ActionAllow}, nil
	}
	base := PluginRef{
		PluginID: "ext.a", Version: "1", SecurityClass: true, Healthy: true, SignatureVerified: true,
		DataAccess: DataAccessRedacted, TrustDomain: TrustDomainSameHost, Priority: 10,
	}
	if err := k.RegisterExternal(P3InputSanitize, base, eval); err != nil {
		t.Fatalf("register signed external: %v", err)
	}
	unsigned := base
	unsigned.PluginID = "ext.unsigned"
	unsigned.SignatureVerified = false
	if err := k.RegisterExternal(P3InputSanitize, unsigned, eval); err == nil {
		t.Fatal("expected unsigned external to be rejected under bank profile")
	}
	lower := base
	lower.PluginID = "ext.lower"
	lower.Priority = 20
	if err := k.RegisterExternal(P3InputSanitize, lower, eval); err == nil || !strings.Contains(err.Error(), "priority") {
		t.Fatalf("expected lower-priority override rejection, got %v", err)
	}
	higher := base
	higher.PluginID = "ext.higher"
	higher.Priority = 5
	if err := k.RegisterExternal(P3InputSanitize, higher, eval); err != nil {
		t.Fatalf("higher priority override should succeed: %v", err)
	}
}

func TestRegisterExternalPriorityGateAgainstBuiltin(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.Mode = ModeActive
	cfg.Tenants = map[string]bool{"*": true}
	cfg.EnabledPoints = map[EnforcementPoint]bool{P3InputSanitize: true}
	k := New(cfg)

	eval := func(context.Context, *RequestSnapshot, EvalRequest) (Verdict, error) {
		return Verdict{Point: P3InputSanitize, Action: ActionAllow}, nil
	}
	if err := k.RegisterBuiltin(P3InputSanitize, PluginRef{
		PluginID: "builtin.default", Version: "1", SecurityClass: true, Healthy: true,
		DataAccess: DataAccessPlaintext, TrustDomain: TrustDomainInProcess, Priority: 100,
	}, eval); err != nil {
		t.Fatal(err)
	}
	lower := PluginRef{
		PluginID: "ext.lower.than.builtin", Version: "1", SecurityClass: true, Healthy: true,
		DataAccess: DataAccessRedacted, TrustDomain: TrustDomainSameHost, Priority: 200,
	}
	if err := k.RegisterExternal(P3InputSanitize, lower, eval); err == nil || !strings.Contains(err.Error(), "priority") {
		t.Fatalf("expected lower-priority override of builtin to be rejected, got %v", err)
	}
	higher := lower
	higher.PluginID = "ext.higher.than.builtin"
	higher.Priority = 50
	if err := k.RegisterExternal(P3InputSanitize, higher, eval); err != nil {
		t.Fatalf("higher-priority override of builtin should succeed: %v", err)
	}
}

func TestDefaultProfileFailureMatchesSecplug(t *testing.T) {
	ext := PluginRef{PluginID: "kx.dlp", SecurityClass: true, DataAccess: DataAccessRedacted, TrustDomain: TrustDomainSameHost, Healthy: true, SignatureVerified: true}
	bi := PluginRef{PluginID: "builtin.sani", Builtin: true, SecurityClass: true, DataAccess: DataAccessPlaintext, TrustDomain: TrustDomainInProcess, Healthy: true}

	// Healthy builtin fallback keeps the historical observe/alert_only action.
	got := HandleFailure(P3InputSanitize, ProfileDefault, ext, &bi, FailureOptions{})
	if !got.FallbackToBuiltin || got.Action != ActionAlertOnly {
		t.Fatalf("expected default fallback alert_only, got %+v", got)
	}
	// An unhealthy builtin must not be used as a fallback: fail closed.
	unhealthy := bi
	unhealthy.Healthy = false
	got = HandleFailure(P3InputSanitize, ProfileDefault, ext, &unhealthy, FailureOptions{})
	if got.FallbackToBuiltin || got.Action != ActionBlock {
		t.Fatalf("expected unhealthy builtin to fail closed, got %+v", got)
	}
}

func TestUnhealthyExternalFallsBackToBuiltinDefaultProfile(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.Mode = ModeActive
	cfg.Tenants = map[string]bool{"*": true}
	cfg.EnabledPoints = map[EnforcementPoint]bool{P3InputSanitize: true}
	k := New(cfg)
	if err := k.RegisterBuiltin(P3InputSanitize, PluginRef{
		PluginID: "builtin.ok", Version: "1", SecurityClass: true, Healthy: true,
		DataAccess: DataAccessPlaintext, TrustDomain: TrustDomainInProcess,
	}, func(context.Context, *RequestSnapshot, EvalRequest) (Verdict, error) {
		return Verdict{Point: P3InputSanitize, Action: ActionAllow, Reason: "builtin_ran"}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := k.RegisterExternal(P3InputSanitize, PluginRef{
		PluginID: "ext.unhealthy", Version: "1", SecurityClass: true, Healthy: false,
		DataAccess: DataAccessRedacted, TrustDomain: TrustDomainSameHost,
	}, func(context.Context, *RequestSnapshot, EvalRequest) (Verdict, error) {
		return Verdict{Point: P3InputSanitize, Action: ActionBlock, Reason: "external_ran"}, nil
	}); err != nil {
		t.Fatal(err)
	}
	v, _ := k.Evaluate(context.Background(), nil, EvalRequest{Meta: RequestMeta{TenantID: "t"}, Point: P3InputSanitize}, nil)
	if v.Action != ActionAllow || v.Reason != "builtin_ran" {
		t.Fatalf("expected unhealthy external to fall back to healthy builtin, got %+v", v)
	}
}

func TestRequestSnapshotReusedFromContext(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.Mode = ModeShadow
	cfg.Tenants = map[string]bool{"*": true}
	cfg.EnabledPoints = map[EnforcementPoint]bool{P3InputSanitize: true}
	cfg.PolicyVersion = "v1"
	var events []ShadowDiffEvent
	k := New(cfg, WithDiffObserver(func(ev ShadowDiffEvent) { events = append(events, ev) }))
	if err := k.RegisterBuiltin(P3InputSanitize, PluginRef{
		PluginID: "builtin.block", Version: "1", SecurityClass: true, Healthy: true,
		DataAccess: DataAccessPlaintext, TrustDomain: TrustDomainInProcess,
	}, func(context.Context, *RequestSnapshot, EvalRequest) (Verdict, error) {
		return Verdict{Point: P3InputSanitize, Action: ActionBlock}, nil
	}); err != nil {
		t.Fatal(err)
	}
	snap := k.PinRequest(RequestMeta{RequestID: "r1", TenantID: "t"})
	ctx := WithRequestSnapshot(context.Background(), snap)
	k.UpdatePolicyVersion("v2")
	meta := RequestMeta{RequestID: "r1", TenantID: "t"}
	_, _ = k.ObserveLegacy(ctx, nil, meta, P3InputSanitize, Verdict{Point: P3InputSanitize, Action: ActionAllow}, 0)
	_, _ = k.ObserveLegacy(ctx, nil, meta, P3InputSanitize, Verdict{Point: P3InputSanitize, Action: ActionAllow}, 0)
	if len(events) != 2 {
		t.Fatalf("expected 2 events, got %d", len(events))
	}
	for i, ev := range events {
		if ev.PolicyVersion != "v1" {
			t.Fatalf("event %d drifted to policy version %q, want pinned v1", i, ev.PolicyVersion)
		}
	}
}

func TestEligibilityErrorIsNotRoutedLocal(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.Mode = ModeActive
	cfg.Tenants = map[string]bool{"*": true}
	cfg.EnabledPoints = map[EnforcementPoint]bool{P3InputSanitize: true}
	cfg.BankProfileEnabled = true
	cfg.AllowLocalFallback = true
	cfg.LocalApprovedModel = "local-qwen-bank"
	cfg.BankProfileTenants = map[string]bool{}
	k := New(cfg)
	// Registration gate rejects unsigned under bank, so simulate a plugin that
	// becomes unhealthy after registration: it must block, never route_local.
	if err := k.RegisterExternal(P3InputSanitize, PluginRef{
		PluginID: "ext.vanish", Version: "1", SecurityClass: true, Healthy: true, SignatureVerified: true,
		DataAccess: DataAccessRedacted, TrustDomain: TrustDomainSameHost,
	}, func(context.Context, *RequestSnapshot, EvalRequest) (Verdict, error) {
		return Verdict{Point: P3InputSanitize, Action: ActionAllow}, nil
	}); err != nil {
		t.Fatal(err)
	}
	k.SetOutputGuardHealthy(true)
	// Mark binding unhealthy directly under lock to emulate health probe flip.
	k.mu.Lock()
	b := k.externals[P3InputSanitize]
	b.ref.Healthy = false
	k.externals[P3InputSanitize] = b
	k.mu.Unlock()
	v, _ := k.Evaluate(context.Background(), nil, EvalRequest{Meta: RequestMeta{TenantID: "t"}, Point: P3InputSanitize}, nil)
	if v.Action != ActionBlock {
		t.Fatalf("expected ineligible bank plugin to block (not route_local), got %+v", v)
	}
}
