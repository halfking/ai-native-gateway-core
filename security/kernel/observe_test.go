package kernel

import (
	"context"
	"testing"
)

func TestObserveLegacyModes(t *testing.T) {
	legacy := Verdict{Point: P3InputSanitize, Action: ActionAllow}
	if m, v := (*Kernel)(nil).ObserveLegacy(context.Background(), nil, RequestMeta{}, P3InputSanitize, legacy, 0); m != ModeOff || v.Action != ActionAllow {
		t.Fatal("nil kernel must be off")
	}
	if New(DefaultConfig()).Engaged() {
		t.Fatal("default config must not be engaged")
	}
	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.Mode = ModeShadow
	cfg.Tenants = map[string]bool{"t": true}
	cfg.EnabledPoints = map[EnforcementPoint]bool{P3InputSanitize: true}
	var evs []ShadowDiffEvent
	k := New(cfg, WithDiffObserver(func(e ShadowDiffEvent) { evs = append(evs, e) }))
	_ = k.RegisterBuiltin(P3InputSanitize, PluginRef{PluginID: "b", Version: "1", DataAccess: DataAccessMetadata, TrustDomain: TrustDomainInProcess, Healthy: true},
		func(context.Context, *RequestSnapshot, EvalRequest) (Verdict, error) {
			return Verdict{Action: ActionBlock}, nil
		})
	m, v := k.ObserveLegacy(context.Background(), nil, RequestMeta{TenantID: "t", RequestID: "r"}, P3InputSanitize, legacy, 0)
	if m != ModeShadow || v.Action != ActionBlock || len(evs) != 1 {
		t.Fatalf("shadow observe: %v %+v %+v", m, v, evs)
	}
	if m, _ := k.ObserveLegacy(context.Background(), nil, RequestMeta{TenantID: "other"}, P3InputSanitize, legacy, 0); m != ModeOff {
		t.Fatal("tenant outside allowlist must be off")
	}
}
