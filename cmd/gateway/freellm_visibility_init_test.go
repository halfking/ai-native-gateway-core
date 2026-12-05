package main

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

// TestLogFreeLLMLanding_ExplicitEnvWins 守住显式 env 最高优先级。
func TestLogFreeLLMLanding_ExplicitEnvWins(t *testing.T) {
	t.Setenv("LLM_GATEWAY_SITE_DOMAIN", "kxpms.cn")
	t.Setenv("FREELLMAPI_PUBLIC_URL", "https://freellm.example.org")

	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, nil))
	slog.SetDefault(logger)

	logFreeLLMLanding()

	out := buf.String()
	if !strings.Contains(out, "https://freellm.example.org") {
		t.Fatalf("want explicit URL, got: %s", out)
	}
	if !strings.Contains(out, "explicit FREELLMAPI_PUBLIC_URL") {
		t.Fatalf("want source=explicit, got: %s", out)
	}
	if strings.Contains(out, "kxpms.cn") {
		t.Fatalf("derived site domain must not appear when explicit env is set, got: %s", out)
	}
}

// TestLogFreeLLMLanding_DerivedFromSiteDomain 守住站点域派生（第二优先级）。
func TestLogFreeLLMLanding_DerivedFromSiteDomain(t *testing.T) {
	t.Setenv("LLM_GATEWAY_SITE_DOMAIN", "itestu.cn")
	t.Setenv("FREELLMAPI_PUBLIC_URL", "")

	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, nil))
	slog.SetDefault(logger)

	logFreeLLMLanding()

	out := buf.String()
	if !strings.Contains(out, "https://freellm.itestu.cn") {
		t.Fatalf("want derived URL, got: %s", out)
	}
	if !strings.Contains(out, "derived from LLM_GATEWAY_SITE_DOMAIN=itestu.cn") {
		t.Fatalf("want source=derived, got: %s", out)
	}
}

// TestLogFreeLLMLanding_NotConfiguredWarning 守住「两级都空 ⇒ WARN」。
func TestLogFreeLLMLanding_NotConfiguredWarning(t *testing.T) {
	t.Setenv("LLM_GATEWAY_SITE_DOMAIN", "")
	t.Setenv("FREELLMAPI_PUBLIC_URL", "")

	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn}))
	slog.SetDefault(logger)

	logFreeLLMLanding()

	out := buf.String()
	if !strings.Contains(out, "WARN") {
		t.Fatalf("want WARN level, got: %s", out)
	}
	if !strings.Contains(out, "not configured") {
		t.Fatalf("want 'not configured' message, got: %s", out)
	}
	if !strings.Contains(out, "FreeLLM entry will fail closed") {
		t.Fatalf("want fail-closed hint, got: %s", out)
	}
}

// TestLogFreeLLMLanding_EmptyExplicitEnvFallsBackToSiteDomain 守住「显式 env
// 为空串 ⇒ 回落到站点域派生」（不是「显式空串覆盖一切」）。
func TestLogFreeLLMLanding_EmptyExplicitEnvFallsBackToSiteDomain(t *testing.T) {
	t.Setenv("LLM_GATEWAY_SITE_DOMAIN", "kxpms.cn")
	t.Setenv("FREELLMAPI_PUBLIC_URL", "   ") // 空白串

	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, nil))
	slog.SetDefault(logger)

	logFreeLLMLanding()

	out := buf.String()
	if !strings.Contains(out, "https://freellm.kxpms.cn") {
		t.Fatalf("want derived URL when explicit is whitespace, got: %s", out)
	}
	if !strings.Contains(out, "derived from LLM_GATEWAY_SITE_DOMAIN=kxpms.cn") {
		t.Fatalf("want source=derived, got: %s", out)
	}
}
