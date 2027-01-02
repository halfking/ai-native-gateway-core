package executors

import (
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/domains/transformation"
)

const disguiseHeadersTestYAML = `profiles:
  strip:
    billing_header_strip: true
    extra_strip_headers:
      - x-custom-telemetry
  plain:
    device_id_normalize: true
`

func writeDisguiseProfiles(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "disguise.yaml")
	if err := os.WriteFile(path, []byte(disguiseHeadersTestYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func disguiseStripParams(profile string) *ExecParams {
	params := &ExecParams{TenantID: "tenant-a"}
	params.Transform = &transformation.TransformResult{DisguiseProfileID: profile}
	return params
}

func TestApplyDisguiseHeadersStripsOutboundHeaders(t *testing.T) {
	path := writeDisguiseProfiles(t)
	t.Setenv("LLM_GATEWAY_ENABLE_DISGUISE", "true")
	t.Setenv("LLM_GATEWAY_DISGUISE_PROFILES_PATH", path)

	body := []byte(`{"model":"m","messages":[{"role":"user","content":"<env>linux</env>"}]}`)
	params := disguiseStripParams("strip")
	out := applyDisguiseProfile(params, body)

	// 删除 profile 文件后再做出站头剥离：仍能剥离 ⇒ 证明复用 body 阶段
	// 已解析的 profile（同一次尝试只读一次 YAML）。
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	// 直接写 map：http.Header.Add 会把键规范化，无法构造「非规范小写键」。
	headers := http.Header{
		"X-Anthropic-Billing-Header": {"bill"},
		"x-stainless-os":             {"darwin", "second"}, // 非规范小写键：Del 会漏删
		"X-Custom-Telemetry":         {"t"},
		"Authorization":              {"Bearer secret"},
		"X-Request-Id":               {"req-1"},
	}

	removed := applyDisguiseHeaders(params, out, headers)
	want := []string{"X-Anthropic-Billing-Header", "X-Custom-Telemetry", "x-stainless-os"}
	if !reflect.DeepEqual(removed, want) {
		t.Fatalf("被剥离头 = %v，期望 %v", removed, want)
	}
	for _, k := range want {
		if _, ok := headers[k]; ok {
			t.Fatalf("头 %q 仍存在", k)
		}
	}
	if headers.Get("Authorization") != "Bearer secret" || headers.Get("X-Request-Id") != "req-1" {
		t.Fatalf("无关头被误删：%v", headers)
	}
	if len(headers) != 2 {
		t.Fatalf("剩余头数量不对：%v", headers)
	}
}

func TestApplyDisguiseHeadersResolvesWhenNoBodyPhaseCache(t *testing.T) {
	path := writeDisguiseProfiles(t)
	t.Setenv("LLM_GATEWAY_ENABLE_DISGUISE", "true")
	t.Setenv("LLM_GATEWAY_DISGUISE_PROFILES_PATH", path)

	body := []byte(`{"messages":[{"role":"user","content":"<env>x</env>"}]}`)
	params := disguiseStripParams("strip")
	headers := http.Header{"X-Anthropic-Billing-Header": {"b"}, "Authorization": {"Bearer x"}}
	removed := applyDisguiseHeaders(params, body, headers)
	if !reflect.DeepEqual(removed, []string{"X-Anthropic-Billing-Header"}) {
		t.Fatalf("无 body 阶段缓存时应自行解析并剥离，实际 %v", removed)
	}
	if params.resolvedDisguise == nil {
		t.Fatal("自行解析后应写入缓存供后续复用")
	}

	// 缺失 profile 文件且无缓存 ⇒ 不剥离（fail-open，与 body 版一致）。
	params2 := disguiseStripParams("strip")
	_ = os.Remove(path)
	h2 := http.Header{"X-Anthropic-Billing-Header": {"b"}}
	if got := applyDisguiseHeaders(params2, body, h2); got != nil || h2.Get("X-Anthropic-Billing-Header") != "b" {
		t.Fatalf("profile 缺失不应剥离，removed=%v headers=%v", got, h2)
	}
}

func TestApplyDisguiseHeadersRespectsGates(t *testing.T) {
	path := writeDisguiseProfiles(t)
	bodyEnv := []byte(`{"messages":[{"role":"user","content":"<env>x</env>"}]}`)

	t.Run("disabled switch", func(t *testing.T) {
		t.Setenv("LLM_GATEWAY_ENABLE_DISGUISE", "false")
		t.Setenv("LLM_GATEWAY_DISGUISE_PROFILES_PATH", path)
		params := disguiseStripParams("strip")
		applyDisguiseProfile(params, bodyEnv)
		h := http.Header{"X-Anthropic-Billing-Header": {"b"}}
		if got := applyDisguiseHeaders(params, bodyEnv, h); got != nil {
			t.Fatalf("总开关关闭不应剥离：%v", got)
		}
	})

	t.Run("body without metadata or env tag", func(t *testing.T) {
		t.Setenv("LLM_GATEWAY_ENABLE_DISGUISE", "true")
		t.Setenv("LLM_GATEWAY_DISGUISE_PROFILES_PATH", path)
		body := []byte(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`)
		params := disguiseStripParams("strip")
		applyDisguiseProfile(params, body)
		h := http.Header{"X-Anthropic-Billing-Header": {"b"}}
		if got := applyDisguiseHeaders(params, body, h); got != nil || h.Get("X-Anthropic-Billing-Header") != "b" {
			t.Fatalf("body 不满足 ShouldApply 时不应剥离：%v %v", got, h)
		}
	})

	t.Run("profile without billing_header_strip", func(t *testing.T) {
		t.Setenv("LLM_GATEWAY_ENABLE_DISGUISE", "true")
		t.Setenv("LLM_GATEWAY_DISGUISE_PROFILES_PATH", path)
		body := []byte(`{"metadata":{"user_id":"u"}}`)
		params := disguiseStripParams("plain")
		out := applyDisguiseProfile(params, body)
		h := http.Header{"X-Anthropic-Billing-Header": {"b"}}
		if got := applyDisguiseHeaders(params, out, h); got != nil || h.Get("X-Anthropic-Billing-Header") != "b" {
			t.Fatalf("profile 未开启 billing_header_strip 不应剥离：%v %v", got, h)
		}
	})

	t.Run("profile selected via ClientID fallback", func(t *testing.T) {
		t.Setenv("LLM_GATEWAY_ENABLE_DISGUISE", "true")
		t.Setenv("LLM_GATEWAY_DISGUISE_PROFILES_PATH", path)
		params := &ExecParams{TenantID: "tenant-a"}
		params.ClientID.Fingerprint.ClientProfile = "strip"
		applyDisguiseProfile(params, bodyEnv)
		h := http.Header{"x-stainless-lang": {"js"}}
		if got := applyDisguiseHeaders(params, bodyEnv, h); len(got) != 1 {
			t.Fatalf("ClientID 回退 profile 应生效，实际 %v", got)
		}
	})
}

func TestApplyDisguiseHeadersReusesCachedProfileAcrossBodyRewrites(t *testing.T) {
	path := writeDisguiseProfiles(t)
	t.Setenv("LLM_GATEWAY_ENABLE_DISGUISE", "true")
	t.Setenv("LLM_GATEWAY_DISGUISE_PROFILES_PATH", path)

	body1 := []byte(`{"messages":[{"role":"user","content":"<env>one</env>"}]}`)
	// 下游变换（paramguard/zcode/repair）改写后的最终 body：仍满足 ShouldApply。
	body2 := []byte(`{"messages":[{"role":"user","content":"<env>two</env>"}],"stream":true}`)
	params := disguiseStripParams("strip")
	applyDisguiseProfile(params, body1)

	// profile 文件删除后：body 被改写仍应复用 body 阶段缓存的 profile（单次
	// YAML 解析，不按 body 摘要失效）。
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	h2 := http.Header{"X-Anthropic-Billing-Header": {"b"}, "Authorization": {"Bearer x"}}
	if got := applyDisguiseHeaders(params, body2, h2); len(got) != 1 {
		t.Fatalf("最终 body 改写后应复用缓存 profile 剥离，实际 %v", got)
	}
	if h2.Get("Authorization") != "Bearer x" {
		t.Fatal("无关头被误删")
	}

	// 最终 body 不再满足 ShouldApply ⇒ 即使有缓存也不剥离。
	h3 := http.Header{"X-Anthropic-Billing-Header": {"b"}}
	body3 := []byte(`{"messages":[{"role":"user","content":"hi"}],"stream":true}`)
	if got := applyDisguiseHeaders(params, body3, h3); got != nil || h3.Get("X-Anthropic-Billing-Header") != "b" {
		t.Fatalf("最终 body 不满足 ShouldApply 时不应剥离：%v %v", got, h3)
	}
}

func TestApplyDisguiseHeadersNilSafety(t *testing.T) {
	if got := applyDisguiseHeaders(nil, []byte(`<env>`), http.Header{"X-Anthropic-Billing-Header": {"b"}}); got != nil {
		t.Fatalf("nil params 应返回 nil，实际 %v", got)
	}
	if got := applyDisguiseHeaders(&ExecParams{}, []byte(`<env>`), nil); got != nil {
		t.Fatalf("nil headers 应返回 nil，实际 %v", got)
	}
	if got := applyDisguiseHeaders(&ExecParams{}, nil, http.Header{"X-Anthropic-Billing-Header": {"b"}}); got != nil {
		t.Fatalf("空 body 应返回 nil，实际 %v", got)
	}
}

// TestDisguiseHeaderStripWiredInAllExecutors 是源码合同门：头部剥离必须在
// 三个 executor 的真实出站请求上接线（在 zcode 指纹头之后、sanitize hop 标记
// 之前），否则 body 侧单测绿、出站头却永远不剥。
func TestDisguiseHeaderStripWiredInAllExecutors(t *testing.T) {
	files := []string{"executor_chat.go", "executor_anthropic.go", "executor_gemini.go"}
	const (
		bodyAnchor   = "applyDisguiseProfile(params,"
		fpAnchor     = "applyZCodeFingerprintHeaders(req, params, cand)"
		headerAnchor = "applyDisguiseHeaders(params, bodyBytes, req.Header)"
		hopAnchor    = "sanitize.SanitizeHopForOutbound("
	)
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("read %s: %v", f, err)
		}
		src := string(raw)
		if !strings.Contains(src, bodyAnchor) {
			t.Errorf("%s 缺少 body 侧 applyDisguiseProfile 调用", f)
		}
		fi := strings.Index(src, fpAnchor)
		hi := strings.Index(src, headerAnchor)
		hopi := strings.Index(src, hopAnchor)
		if fi < 0 || hi < 0 || hopi < 0 {
			t.Errorf("%s 缺少接线片段（fp=%d header=%d hop=%d）", f, fi, hi, hopi)
			continue
		}
		if !(fi < hi) {
			t.Errorf("%s: applyDisguiseHeaders 必须在 applyZCodeFingerprintHeaders 之后（fp=%d header=%d）", f, fi, hi)
		}
		if !(hi < hopi) {
			t.Errorf("%s: applyDisguiseHeaders 必须在 SanitizeHopForOutbound 之前（header=%d hop=%d）", f, hi, hopi)
		}
		if strings.Count(src, headerAnchor) != 1 {
			t.Errorf("%s: applyDisguiseHeaders 调用次数应为 1，实际 %d", f, strings.Count(src, headerAnchor))
		}
	}
}
