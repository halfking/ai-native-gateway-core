package kernel

import (
	"context"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway/sdk/secplug"
)

func mappingManifest() *secplug.SecurityManifest {
	return &secplug.SecurityManifest{
		SchemaVersion:                   1,
		PluginID:                        "dlp-sidecar",
		CapabilityID:                    "sec.redactor.default",
		OverridesBuiltin:                true,
		SecurityClass:                   true,
		Kind:                            secplug.KindRedactor,
		Points:                          []EnforcementPoint{P3InputSanitize},
		DataAccess:                      secplug.DataAccessPlaintext,
		TrustDomain:                     secplug.TrustDomainSameHost,
		NetworkEgress:                   []string{},
		TimeoutMS:                       300,
		FailurePolicy:                   secplug.FailureFallbackBuiltin,
		BankProfileFailurePolicy:        secplug.FailureClosed,
		DefaultProfileFallbackToBuiltin: true,
	}
}

// TestPluginRefFromSecurityManifest —— 清单 → 内核绑定的映射必须逐字保真：
// 任何有安全含义的字段都不能在映射里被丢掉或改写。
func TestPluginRefFromSecurityManifest(t *testing.T) {
	sec := mappingManifest()
	ref, err := PluginRefFromSecurityManifest(sec, PluginRefOptions{
		Version:           "1.2.3",
		SignatureVerified: true,
		Healthy:           true,
		Priority:          DefaultExternalPluginPriority,
		Profile:           ProfileDefault,
	})
	if err != nil {
		t.Fatalf("mapping failed: %v", err)
	}
	if ref.PluginID != "dlp-sidecar" || ref.CapabilityID != "sec.redactor.default" {
		t.Fatalf("identity not carried over: %+v", ref)
	}
	if ref.Version != "1.2.3" || !ref.SecurityClass || ref.Builtin {
		t.Fatalf("runtime facts not carried over: %+v", ref)
	}
	if ref.DataAccess != DataAccessPlaintext || ref.TrustDomain != TrustDomainSameHost {
		t.Fatalf("data boundary not carried over: %+v", ref)
	}
	if ref.RequiresNetworkEgress {
		t.Fatalf("empty network_egress must not imply egress: %+v", ref)
	}
	if !ref.OverridesBuiltin {
		t.Fatalf("overrides_builtin not carried over: %+v", ref)
	}
	if ref.Kind != secplug.KindRedactor {
		t.Fatalf("kind not carried over: %+v", ref)
	}
	if len(ref.Points) != 1 || ref.Points[0] != P3InputSanitize {
		t.Fatalf("points not carried over: %+v", ref)
	}
	if !ref.SignatureVerified || !ref.Healthy {
		t.Fatalf("signature/health not carried over: %+v", ref)
	}
	// default profile 用 failure_policy。
	if ref.FailurePolicy != secplug.FailureFallbackBuiltin {
		t.Fatalf("expected default-profile failure policy, got %q", ref.FailurePolicy)
	}
}

func TestPluginRefFromSecurityManifestBankUsesBankFailurePolicy(t *testing.T) {
	sec := mappingManifest()
	ref, err := PluginRefFromSecurityManifest(sec, PluginRefOptions{Profile: ProfileBank})
	if err != nil {
		t.Fatalf("mapping failed: %v", err)
	}
	if ref.FailurePolicy != secplug.FailureClosed {
		t.Fatalf("expected bank failure policy, got %q", ref.FailurePolicy)
	}
}

func TestPluginRefFromSecurityManifestRejectsInvalid(t *testing.T) {
	if _, err := PluginRefFromSecurityManifest(nil, PluginRefOptions{}); err == nil {
		t.Fatal("expected an error for a nil manifest")
	}

	badKind := mappingManifest()
	badKind.Kind = "not_a_kind"
	if _, err := PluginRefFromSecurityManifest(badKind, PluginRefOptions{}); err == nil ||
		!strings.Contains(err.Error(), "invalid kind") {
		t.Fatalf("expected invalid-kind rejection, got %v", err)
	}

	// 明文 + 出网必须被拒（与运行时注册同一个边界门禁）。
	badBoundary := mappingManifest()
	badBoundary.NetworkEgress = []string{"https://dlp.example.com"}
	if _, err := PluginRefFromSecurityManifest(badBoundary, PluginRefOptions{}); err == nil ||
		!strings.Contains(err.Error(), "plaintext data_access is forbidden") {
		t.Fatalf("expected plaintext+egress rejection, got %v", err)
	}

	// 明文 + 不可信域必须被拒。
	badTrust := mappingManifest()
	badTrust.TrustDomain = secplug.TrustDomainExternal
	if _, err := PluginRefFromSecurityManifest(badTrust, PluginRefOptions{}); err == nil ||
		!strings.Contains(err.Error(), "trust_domain") {
		t.Fatalf("expected untrusted-domain rejection, got %v", err)
	}
}

// TestRegisterExternalManifestGates —— 外置注册桥接的门禁：
// ① Bank 下未验签不得注册；② 未声明 overrides_builtin 不得接管内置；
// ③ 优先级低于内置不得接管；④ 正常外置插件可以接管并被选中。
func TestRegisterExternalManifestGates(t *testing.T) {
	newKernel := func(bank bool) *Kernel {
		cfg := DefaultConfig()
		cfg.Enabled = true
		cfg.Mode = ModeActive
		cfg.Tenants = map[string]bool{"*": true}
		cfg.EnabledPoints = map[EnforcementPoint]bool{P3InputSanitize: true}
		cfg.BankProfileEnabled = bank
		k := New(cfg)
		if err := k.RegisterBuiltin(P3InputSanitize, PluginRef{
			PluginID:          "builtin.sanitize.smart-sani-guard",
			CapabilityID:      "sec.redactor.default",
			Version:           "v1",
			SecurityClass:     true,
			DataAccess:        DataAccessPlaintext,
			TrustDomain:       TrustDomainInProcess,
			Healthy:           true,
			SignatureVerified: true,
			Priority:          100,
		}, legacyAllowEvaluator); err != nil {
			t.Fatalf("register builtin: %v", err)
		}
		return k
	}

	t.Run("bank profile rejects an unverified external plugin", func(t *testing.T) {
		k := newKernel(true)
		sec := mappingManifest()
		_, err := k.RegisterExternalManifest(sec, PluginRefOptions{
			Healthy:           true,
			Priority:          DefaultExternalPluginPriority,
			SignatureVerified: false,
		}, legacyAllowEvaluator)
		if err == nil || !strings.Contains(err.Error(), "verified signature") {
			t.Fatalf("expected unverified-signature rejection, got %v", err)
		}
	})

	t.Run("without overrides_builtin the builtin keeps the point", func(t *testing.T) {
		k := newKernel(false)
		sec := mappingManifest()
		sec.OverridesBuiltin = false
		points, err := k.RegisterExternalManifest(sec, PluginRefOptions{
			Healthy:           true,
			SignatureVerified: true,
			Priority:          DefaultExternalPluginPriority,
		}, legacyAllowEvaluator)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(points) != 0 {
			t.Fatalf("expected the external plugin to be skipped, got %v", points)
		}
		if _, ok := k.BuiltinFor(P3InputSanitize); !ok {
			t.Fatal("the builtin plugin must keep the point")
		}
	})

	t.Run("a lower-priority external plugin may not override the builtin", func(t *testing.T) {
		k := newKernel(false)
		sec := mappingManifest()
		_, err := k.RegisterExternalManifest(sec, PluginRefOptions{
			Healthy:           true,
			SignatureVerified: true,
			Priority:          200, // 数值更大 ⇒ 优先级更低
		}, legacyAllowEvaluator)
		if err == nil || !strings.Contains(err.Error(), "priority") {
			t.Fatalf("expected a priority rejection, got %v", err)
		}
	})

	t.Run("a declared override takes over the point", func(t *testing.T) {
		k := newKernel(false)
		sec := mappingManifest()
		points, err := k.RegisterExternalManifest(sec, PluginRefOptions{
			Healthy:           true,
			SignatureVerified: true,
			Priority:          DefaultExternalPluginPriority,
		}, legacyAllowEvaluator)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(points) != 1 || points[0] != P3InputSanitize {
			t.Fatalf("expected P3 to be registered, got %v", points)
		}
		snap := k.PinRequest(RequestMeta{RequestID: "r1", TenantID: "t1"})
		ref, ok := snap.PluginFor(P3InputSanitize)
		if !ok || ref.PluginID != "dlp-sidecar" || ref.Builtin {
			t.Fatalf("expected the external plugin to be pinned, got %+v (ok=%v)", ref, ok)
		}
	})

	t.Run("a plugin without enforcement points registers nothing", func(t *testing.T) {
		k := newKernel(false)
		sec := mappingManifest()
		sec.Kind = secplug.KindSessionService
		sec.Points = nil
		points, err := k.RegisterExternalManifest(sec, PluginRefOptions{
			Healthy:           true,
			SignatureVerified: true,
		}, legacyAllowEvaluator)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(points) != 0 {
			t.Fatalf("expected no registered point, got %v", points)
		}
	})
}

func legacyAllowEvaluator(_ context.Context, _ *RequestSnapshot, req EvalRequest) (Verdict, error) {
	return Verdict{Point: req.Point, Action: ActionAllow}, nil
}
