package main

// smart_sani_guard_assembly_test.go — SmartSaniGuard 装配降级/失败的上报口径。
//
// 背景：installSmartSaniGuard 在规则配置不可读、输入侧中间件构造失败、还原拦截器
// 构造失败三种情况下都会降级（其中后两者会整面撤下守卫）。default 画像沿用既有
// WARN＋降级行为；Bank 画像由 bankSmartSaniGuardStartupError 拒启（Q4-b ⑥）。
// 因此装配函数必须把「是否降级」如实作为第二个返回值上报，而不能只靠日志。
//
// 本文件用 installSmartSaniGuardWith 注入 builder 覆盖三条路径，不依赖 DB/Redis。

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"testing"

	secplugstreaming "github.com/kaixuan/llm-gateway-go/domains/streaming"
	"github.com/kaixuan/llm-gateway-go/security/sanitize"
	"github.com/redis/go-redis/v9"
)

type saniGuardBuilder func(*redis.Client, *sanitize.PatternDetector, *sql.DB) (func(http.Handler) http.Handler, error)

func okSaniInputBuilder(*redis.Client, *sanitize.PatternDetector, *sql.DB) (func(http.Handler) http.Handler, error) {
	return func(next http.Handler) http.Handler { return next }, nil
}

func failingSaniInputBuilder() saniGuardBuilder {
	return func(*redis.Client, *sanitize.PatternDetector, *sql.DB) (func(http.Handler) http.Handler, error) {
		return nil, errors.New("input builder boom")
	}
}

func okSaniRestoreBuilder() func(*redis.Client, *sanitize.PatternDetector) (*sanitize.SanitizeRestoreInterceptor, error) {
	return func(rc *redis.Client, d *sanitize.PatternDetector) (*sanitize.SanitizeRestoreInterceptor, error) {
		return buildSanitizeRestoreInterceptor(rc, d)
	}
}

func failingSaniRestoreBuilder() func(*redis.Client, *sanitize.PatternDetector) (*sanitize.SanitizeRestoreInterceptor, error) {
	return func(*redis.Client, *sanitize.PatternDetector) (*sanitize.SanitizeRestoreInterceptor, error) {
		return nil, errors.New("restore builder boom")
	}
}

func responseChainHasRestore(h *secplugstreaming.ChatHandler) bool {
	for _, ic := range h.ResponseInterceptorForWire().ListInterceptors() {
		if _, ok := ic.(*sanitize.SanitizeRestoreInterceptor); ok {
			return true
		}
	}
	return false
}

func TestInstallSmartSaniGuardWith_ReportsAssemblyDegradeOrFailure(t *testing.T) {
	t.Run("complete assembly → nil error and guard wired", func(t *testing.T) {
		h := &secplugstreaming.ChatHandler{}
		detector, err := installSmartSaniGuardWith(h, nil, nil, nil, nil,
			sanitize.NewPatternDetector(), nil, okSaniInputBuilder, okSaniRestoreBuilder(), nil)
		if err != nil {
			t.Fatalf("complete assembly must not report error, got %v", err)
		}
		if detector == nil {
			t.Fatal("detector must be returned")
		}
		if !responseChainHasRestore(h) {
			t.Fatal("restore interceptor missing from response chain")
		}
	})

	t.Run("pattern config fallback → error but guard still wired (default behaviour kept)", func(t *testing.T) {
		h := &secplugstreaming.ChatHandler{}
		detector, err := installSmartSaniGuardWith(h, nil, nil, nil, nil,
			sanitize.NewPatternDetector(), errors.New("sensitive pattern config unavailable (built-in fallback active)"),
			okSaniInputBuilder, okSaniRestoreBuilder(), nil)
		if err == nil || !strings.Contains(err.Error(), "sensitive pattern config unavailable") {
			t.Fatalf("expected config fallback error, got %v", err)
		}
		if detector == nil {
			t.Fatal("fallback detector must still be returned")
		}
		if !responseChainHasRestore(h) {
			t.Fatal("default fallback path must keep the guard wired")
		}
	})

	t.Run("input middleware failure → error and no media guard pair", func(t *testing.T) {
		h := &secplugstreaming.ChatHandler{}
		images := secplugstreaming.NewImagesGenerationsHandler(nil, nil)
		videos := secplugstreaming.NewVideosGenerationsHandler(nil, nil)
		detector, err := installSmartSaniGuardWith(h, images, videos, nil, nil,
			sanitize.NewPatternDetector(), nil, failingSaniInputBuilder(), okSaniRestoreBuilder(), nil)
		if err == nil || !strings.Contains(err.Error(), "input middleware init failed") {
			t.Fatalf("expected input middleware failure error, got %v", err)
		}
		if detector == nil {
			t.Fatal("detector must be returned")
		}
		if images.SanitizeGuardWired() != nil || videos.SanitizeGuardWired() != nil {
			t.Fatal("media handlers must not report a wired guard pair when input middleware failed")
		}
	})

	t.Run("restore interceptor failure → error and guard withdrawn (paired discipline)", func(t *testing.T) {
		h := &secplugstreaming.ChatHandler{}
		images := secplugstreaming.NewImagesGenerationsHandler(nil, nil)
		videos := secplugstreaming.NewVideosGenerationsHandler(nil, nil)
		detector, err := installSmartSaniGuardWith(h, images, videos, nil, nil,
			sanitize.NewPatternDetector(), nil, okSaniInputBuilder, failingSaniRestoreBuilder(), nil)
		if err == nil || !strings.Contains(err.Error(), "restore interceptor init failed") {
			t.Fatalf("expected restore failure error, got %v", err)
		}
		if detector == nil {
			t.Fatal("detector must be returned")
		}
		if responseChainHasRestore(h) {
			t.Fatal("restore interceptor must be withdrawn from response chain on restore init failure")
		}
		if images.SanitizeGuardWired() != nil || videos.SanitizeGuardWired() != nil {
			t.Fatal("media handlers must be retracted on restore init failure")
		}
	})

	t.Run("both builders fail → joined error keeps both causes", func(t *testing.T) {
		h := &secplugstreaming.ChatHandler{}
		_, err := installSmartSaniGuardWith(h, nil, nil, nil, nil,
			sanitize.NewPatternDetector(), nil, failingSaniInputBuilder(), failingSaniRestoreBuilder(), nil)
		if err == nil {
			t.Fatal("expected error")
		}
		if !strings.Contains(err.Error(), "input middleware init failed") || !strings.Contains(err.Error(), "restore interceptor init failed") {
			t.Fatalf("joined error must keep both causes, got %v", err)
		}
	})

	t.Run("sanitize rule manager failure → error reported and Bank gate refuses", func(t *testing.T) {
		h := &secplugstreaming.ChatHandler{}
		failRules := func(*secplugstreaming.ChatHandler, *sanitize.PatternDetector, *sql.DB, *redis.Client) error {
			return errors.New("sanitize rules baseline invalid")
		}
		detector, err := installSmartSaniGuardWith(h, nil, nil, nil, nil,
			sanitize.NewPatternDetector(), nil, okSaniInputBuilder, okSaniRestoreBuilder(), failRules)
		if err == nil || !strings.Contains(err.Error(), "sanitize rules manager init failed") ||
			!strings.Contains(err.Error(), "sanitize rules baseline invalid") {
			t.Fatalf("expected wrapped rule manager failure, got %v", err)
		}
		if detector == nil {
			t.Fatal("detector must be returned")
		}
		if !responseChainHasRestore(h) {
			t.Fatal("rule-manager failure alone must keep the rest of the guard assembled (default behaviour)")
		}
		bankLookup := func(k string) (string, bool) {
			if k == "LLM_GATEWAY_BANK_SECURITY_PROFILE" {
				return "true", true
			}
			return "", false
		}
		if bankErr := bankSmartSaniGuardStartupError(bankLookup, err); bankErr == nil ||
			!strings.Contains(bankErr.Error(), "sanitize rules baseline invalid") {
			t.Fatalf("Bank profile must refuse startup on rule manager failure, got %v", bankErr)
		}
	})

	t.Run("rule manager failure + restore failure → joined error keeps both causes", func(t *testing.T) {
		h := &secplugstreaming.ChatHandler{}
		failRules := func(*secplugstreaming.ChatHandler, *sanitize.PatternDetector, *sql.DB, *redis.Client) error {
			return errors.New("sanitize rules baseline invalid")
		}
		_, err := installSmartSaniGuardWith(h, nil, nil, nil, nil,
			sanitize.NewPatternDetector(), nil, okSaniInputBuilder, failingSaniRestoreBuilder(), failRules)
		if err == nil || !strings.Contains(err.Error(), "sanitize rules baseline invalid") ||
			!strings.Contains(err.Error(), "restore interceptor init failed") {
			t.Fatalf("joined error must keep rule manager and restore causes, got %v", err)
		}
	})

	t.Run("valid block output action env → no error and guard wired", func(t *testing.T) {
		t.Setenv("LLM_GATEWAY_SANITIZE_OUTPUT_ACTION", " Block ")
		h := &secplugstreaming.ChatHandler{}
		detector, err := installSmartSaniGuardWith(h, nil, nil, nil, nil,
			sanitize.NewPatternDetector(), nil, okSaniInputBuilder, okSaniRestoreBuilder(), nil)
		if err != nil {
			t.Fatalf("valid block output action must not report error, got %v", err)
		}
		if detector == nil {
			t.Fatal("detector must be returned")
		}
		if !responseChainHasRestore(h) {
			t.Fatal("restore interceptor missing from response chain")
		}
	})

	t.Run("invalid output action env → error reported, mask fallback kept, Bank gate refuses", func(t *testing.T) {
		t.Setenv("LLM_GATEWAY_SANITIZE_OUTPUT_ACTION", "deny")
		h := &secplugstreaming.ChatHandler{}
		detector, err := installSmartSaniGuardWith(h, nil, nil, nil, nil,
			sanitize.NewPatternDetector(), nil, okSaniInputBuilder, okSaniRestoreBuilder(), nil)
		if err == nil || !strings.Contains(err.Error(), "LLM_GATEWAY_SANITIZE_OUTPUT_ACTION") {
			t.Fatalf("expected output action env error, got %v", err)
		}
		if detector == nil {
			t.Fatal("detector must be returned")
		}
		if !responseChainHasRestore(h) {
			t.Fatal("invalid output action must keep the guard assembled with mask fallback (default behaviour)")
		}
		bankLookup := func(k string) (string, bool) {
			if k == "LLM_GATEWAY_BANK_SECURITY_PROFILE" {
				return "true", true
			}
			return "", false
		}
		if bankErr := bankSmartSaniGuardStartupError(bankLookup, err); bankErr == nil ||
			!strings.Contains(bankErr.Error(), "LLM_GATEWAY_SANITIZE_OUTPUT_ACTION") {
			t.Fatalf("Bank profile must refuse startup on invalid output action env, got %v", bankErr)
		}
	})
}

// parseSanitizeOutputAction：空 ⇒ mask；"block"（大小写不敏感）⇒ block；
// 其余值 ⇒ mask 回落 + 错误（default 保留回落语义，Bank 经既有 ⑥ 闸拒启）。
func TestParseSanitizeOutputAction(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		want    sanitize.OutputSensitiveAction
		wantErr bool
	}{
		{name: "empty → mask", raw: "", want: sanitize.OutputMask},
		{name: "whitespace → mask", raw: "  ", want: sanitize.OutputMask},
		{name: "block → block", raw: "block", want: sanitize.OutputBlock},
		{name: "trim + case-insensitive block → block", raw: " Block ", want: sanitize.OutputBlock},
		{name: "unknown → mask + error", raw: "deny", want: sanitize.OutputMask, wantErr: true},
		{name: "explicit mask → mask + error (not accepted)", raw: "mask", want: sanitize.OutputMask, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseSanitizeOutputAction(tc.raw)
			if tc.wantErr {
				if err == nil || !strings.Contains(err.Error(), "LLM_GATEWAY_SANITIZE_OUTPUT_ACTION") {
					t.Fatalf("expected error mentioning env var, got %v", err)
				}
			} else if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("action = %v, want %v", got, tc.want)
			}
		})
	}
}

// 规则配置不可读时 loadSanitizePatternDetector 必须同时返回能用的内置 fallback
// 检测器与「已降级」错误（default 用前者、Bank 因后者拒启）。
func TestLoadSanitizePatternDetector_ConfigMissingReportsDegrade(t *testing.T) {
	detector, err := loadSanitizePatternDetector("configs/definitely-missing-sensitive_patterns.yaml")
	if err == nil || !strings.Contains(err.Error(), "sensitive pattern config") {
		t.Fatalf("expected config-unavailable error, got %v", err)
	}
	if detector == nil {
		t.Fatal("fallback detector must still be returned (default profile keeps legacy behaviour)")
	}
}
