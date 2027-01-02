package disguise

import (
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func TestStripHTTPHeaders(t *testing.T) {
	t.Run("nil inputs", func(t *testing.T) {
		p := &Profile{BillingHeaderStrip: true}
		if got := StripHTTPHeaders(nil, p); got != nil {
			t.Fatalf("nil headers 应返回 nil，实际 %v", got)
		}
		h := http.Header{"X-Anthropic-Billing-Header": {"a"}}
		if got := StripHTTPHeaders(h, nil); got != nil {
			t.Fatalf("nil profile 应返回 nil，实际 %v", got)
		}
		if h.Get("X-Anthropic-Billing-Header") != "a" {
			t.Fatal("nil profile 不应修改 headers")
		}
	})

	t.Run("switch off", func(t *testing.T) {
		h := http.Header{
			"X-Anthropic-Billing-Header": {"a"},
			"x-stainless-os":             {"darwin"},
		}
		if got := StripHTTPHeaders(h, &Profile{BillingHeaderStrip: false, ExtraStripHeaders: []string{"x-stainless-os"}}); got != nil {
			t.Fatalf("未开启 strip 不应剥离，实际移除 %v", got)
		}
		if len(h) != 2 {
			t.Fatalf("headers 不应被修改：%v", h)
		}
	})

	t.Run("strips canonical and non-canonical lowercase keys", func(t *testing.T) {
		h := http.Header{
			"X-Anthropic-Billing-Header":  {"billing"},
			"x-anthropic-billing-header":  {"billing-lower"},
			"x-stainless-os":              {"darwin"},
			"X-Stainless-Arch":            {"arm64"},
			"X-Stainless-Runtime-Version": {"v20"},
			"Content-Type":                {"application/json"},
			"Authorization":               {"Bearer secret"},
			"X-Request-Id":                {"req-1"},
		}
		removed := StripHTTPHeaders(h, &Profile{BillingHeaderStrip: true})
		want := []string{
			"X-Anthropic-Billing-Header",
			"X-Stainless-Arch",
			"X-Stainless-Runtime-Version",
			"x-anthropic-billing-header",
			"x-stainless-os",
		}
		if !reflect.DeepEqual(removed, want) {
			t.Fatalf("被移除键 = %v，期望 %v", removed, want)
		}
		for _, k := range want {
			if _, ok := h[k]; ok {
				t.Fatalf("头 %q 未被删除（http.Header.Del 规范化键名的坑）", k)
			}
		}
		if h.Get("Content-Type") != "application/json" || h.Get("Authorization") != "Bearer secret" || h.Get("X-Request-Id") != "req-1" {
			t.Fatalf("无关头被误删：%v", h)
		}
	})

	t.Run("prefix match and multi-value removal", func(t *testing.T) {
		h := http.Header{}
		h.Add("x-stainless-runtime", "node")
		h.Add("x-stainless-runtime", "bun")
		h.Add("X-Stainless-Package-Version-Extra", "9.9")
		h.Add("x-request-id", "keep")
		removed := StripHTTPHeaders(h, &Profile{BillingHeaderStrip: true})
		if len(removed) != 2 || len(h) != 1 || h.Get("x-request-id") != "keep" {
			t.Fatalf("前缀匹配/多值删除不对：removed=%v headers=%v", removed, h)
		}
		if _, ok := h["x-stainless-runtime"]; ok {
			t.Fatal("多值头未被完整删除")
		}
	})

	t.Run("extra_strip_headers", func(t *testing.T) {
		h := http.Header{
			"X-Custom-Telemetry":         {"1"},
			"X-Custom-Telemetry-Sub":     {"2"},
			"X-Custom-Other":             {"3"},
			"X-Anthropic-Billing-Header": {"x"},
		}
		removed := StripHTTPHeaders(h, &Profile{
			BillingHeaderStrip: true,
			ExtraStripHeaders:  []string{"x-custom-telemetry"},
		})
		want := []string{"X-Anthropic-Billing-Header", "X-Custom-Telemetry", "X-Custom-Telemetry-Sub"}
		if !reflect.DeepEqual(removed, want) {
			t.Fatalf("被移除键 = %v，期望 %v", removed, want)
		}
		if h.Get("X-Custom-Other") != "3" {
			t.Fatal("无关头被误删")
		}
	})

	t.Run("empty or whitespace extra patterns are ignored", func(t *testing.T) {
		h := http.Header{
			"Authorization":      {"Bearer secret"},
			"x-api-key":          {"sk-1"},
			"X-Custom-Telemetry": {"t"},
			"X-Stainless-Os":     {"darwin"},
		}
		removed := StripHTTPHeaders(h, &Profile{
			BillingHeaderStrip: true,
			ExtraStripHeaders:  []string{"", "   ", "x-custom-telemetry"},
		})
		want := []string{"X-Custom-Telemetry", "X-Stainless-Os"}
		if !reflect.DeepEqual(removed, want) {
			t.Fatalf("空/空白 extra 模式不应扩大剥离范围：removed=%v 期望 %v", removed, want)
		}
		if h.Get("Authorization") != "Bearer secret" || len(h["x-api-key"]) != 1 || h["x-api-key"][0] != "sk-1" {
			t.Fatalf("空模式删掉了鉴权头：%v", h)
		}

		// 只配空/空白 extra 且不碰 billing 头 ⇒ 什么都不删。
		h2 := http.Header{"Authorization": {"Bearer secret"}}
		if got := StripHTTPHeaders(h2, &Profile{BillingHeaderStrip: true, ExtraStripHeaders: []string{"", "  "}}); got != nil || len(h2) != 1 {
			t.Fatalf("只有空模式不应删除任何头：removed=%v headers=%v", got, h2)
		}
	})

	t.Run("no match returns nil", func(t *testing.T) {
		h := http.Header{"Authorization": {"Bearer x"}}
		if got := StripHTTPHeaders(h, &Profile{BillingHeaderStrip: true}); got != nil {
			t.Fatalf("无匹配应返回 nil，实际 %v", got)
		}
		if len(h) != 1 {
			t.Fatalf("headers 不应改变：%v", h)
		}
	})

	// 与 map 版 Apply 的匹配语义对齐：同一组头在两种入口下得到同一保留集。
	t.Run("parity with Apply map strip", func(t *testing.T) {
		prof := &Profile{
			BillingHeaderStrip: true,
			ExtraStripHeaders:  []string{"x-custom-telemetry"},
		}
		in := map[string]string{
			"X-Anthropic-Billing-Header": "a",
			"x-stainless-os":             "darwin",
			"X-Custom-Telemetry":         "t",
			"Authorization":              "Bearer x",
			"X-Request-Id":               "r",
		}
		_, keptMap := Apply([]byte(`{}`), in, prof, "t", 0)
		h := http.Header{}
		for k, v := range in {
			h[k] = []string{v}
		}
		StripHTTPHeaders(h, prof)
		if len(keptMap) != len(h) {
			t.Fatalf("两种入口保留数量不一致：map=%v http=%v", keptMap, h)
		}
		for k := range keptMap {
			if _, ok := h[k]; !ok {
				t.Fatalf("map 保留的键 %q 被 http 版删除（%s）", k, strings.Join(keysOf(h), ","))
			}
		}
	})
}

func keysOf(h http.Header) []string {
	out := make([]string, 0, len(h))
	for k := range h {
		out = append(out, k)
	}
	return out
}

// Apply（map 版 billingStrip）必须与 StripHTTPHeaders 同口径跳过空/空白 extra 模式：
// 否则一个空串会因 HasPrefix(lower,"") 恒真而删光全部 headers。
func TestApplyBillingStripIgnoresBlankExtraPatterns(t *testing.T) {
	in := map[string]string{
		"Authorization":      "Bearer secret",
		"x-api-key":          "sk-1",
		"X-Custom-Telemetry": "t",
		"X-Stainless-Os":     "darwin",
		"X-Request-Id":       "r",
	}
	prof := &Profile{
		BillingHeaderStrip: true,
		ExtraStripHeaders:  []string{"", "   ", "x-custom-telemetry"},
	}
	_, kept := Apply([]byte(`{}`), in, prof, "t", 0)
	if got, ok := kept["Authorization"]; !ok || got != "Bearer secret" {
		t.Fatalf("Authorization 被空 extra 模式误删或改写：kept=%v", kept)
	}
	if _, ok := kept["x-api-key"]; !ok {
		t.Fatalf("x-api-key 被空 extra 模式误删：kept=%v", kept)
	}
	if _, ok := kept["X-Request-Id"]; !ok {
		t.Fatalf("无关头 X-Request-Id 被误删：kept=%v", kept)
	}
	if _, ok := kept["X-Custom-Telemetry"]; ok {
		t.Fatalf("显式 extra 模式应命中 X-Custom-Telemetry：kept=%v", kept)
	}
	if _, ok := kept["X-Stainless-Os"]; ok {
		t.Fatalf("内置 billing 模式应命中 X-Stainless-Os：kept=%v", kept)
	}
}
