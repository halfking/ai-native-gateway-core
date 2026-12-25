package streaming

// S-W0 基线：C1–C13「v1 兼容性回归基线」的流式侧直接断言。
//
// 为什么放在 domains/streaming 而不是独立测试包：内核接线（kernelSanitizeInput /
// kernelResponseInterceptor / kernelChainObserver）全是未导出的装配缝隙，只有在
// 同包内才能断言「内核关掉 ⇒ v1 逐字节不变」。
//
// 覆盖范围（直接断言）：C1（chat/messages/responses 请求/响应字节与 SSE 字节）、
// C2（脱敏占位符 + 影子元数据）、C3（响应链顺序与结果）、C6（Armor observe-only）、
// C7（新增开关默认关）、C8（/version 契约）。
// C9/C13 的直接断言在 tests/securitykernel/baseline_c1_c13_test.go（录制同意默认关 /
// v2 与外部钩子默认值源码钉）；C4/C5/C10–C12 依赖重子系统，不在这里伪造断言 ——
// 由该文件的守卫文件 + 测试函数级钉死登记表覆盖。

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/kaixuan/llm-gateway-go/domains/hooks/response"
	"github.com/kaixuan/llm-gateway-go/security/armor"
	seckernel "github.com/kaixuan/llm-gateway-go/security/kernel"
	"github.com/kaixuan/llm-gateway-go/security/sanitize"
	"github.com/redis/go-redis/v9"
)

// cbSentinel 是本基线自带的哨兵：它一旦出现在下游字节或影子事件里，就是泄漏。
const cbSentinel = "SNTL-C1C13-7f41c9e2"

// cbLegacyMW 复刻 sw2LegacyMW 的形状（读 body → 换成占位符 → 还原 body → 交给下游），
// 只是把哨兵换成 cbSentinel，这样"泄漏"一定来自本基线而不是别的用例。
func cbLegacyMW(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		out := strings.ReplaceAll(string(b), cbSentinel, "{SENSITIVE:id:1}")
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

// cbEcho 是终端 handler：原样回显下游看到的 body。
var cbEcho = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	w.Header().Set("X-Legacy", "1")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(b))
})

// cbRun 走一遍 chat 入口形状的请求，返回响应记录器。
func cbRun(h http.Handler) *httptest.ResponseRecorder {
	return cbRunPath(h, "/v1/chat/completions")
}

// cbRunPath 以指定协议入口路径发一次基线请求。
func cbRunPath(h http.Handler, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader("id="+cbSentinel))
	req.Header.Set("X-Request-Id", "req-baseline")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

// cbChain 是最简 legacy 链：不改写、不阻断，只记录它看到的载荷。
type cbChain struct {
	nonStreamBody []byte
	streamFrames  [][]byte
}

func (c *cbChain) InterceptNonStream(_ context.Context, req *response.InterceptRequest) (*response.InterceptResult, error) {
	if req != nil {
		c.nonStreamBody = append([]byte(nil), req.ResponseBody...)
	}
	return &response.InterceptResult{}, nil
}

func (c *cbChain) InterceptStreamChunk(_ context.Context, chunk []byte, _ *response.StreamMeta) (*response.ChunkResult, error) {
	c.streamFrames = append(c.streamFrames, append([]byte(nil), chunk...))
	return &response.ChunkResult{}, nil
}

func (c *cbChain) InterceptStreamEnd(context.Context, *response.StreamMeta) (*response.EndResult, error) {
	return &response.EndResult{}, nil
}

// ─────────────────────────────────────────────────────────────────────────────
// C1：对话与流式转发 —— 内核关闭时请求/响应字节不变
// ─────────────────────────────────────────────────────────────────────────────

func TestC1KernelOffRequestAndResponseBytesUnchanged(t *testing.T) {
	off := sw2Kernel(seckernel.ModeOff, []string{"*"},
		[]seckernel.EnforcementPoint{seckernel.P3InputSanitize, seckernel.P6OutputGuard}, false, nil)

	// C1 覆盖三类协议入口：OpenAI chat / Anthropic messages / Responses。
	for _, path := range []string{"/v1/chat/completions", "/v1/messages", "/v1/responses"} {
		// 参照物：完全不经内核的 v1 链路。
		want := cbRunPath(cbLegacyMW(cbEcho), path)
		if want.Code != http.StatusOK {
			t.Fatalf("%s: legacy request failed: %d", path, want.Code)
		}
		// 脱敏必须真的发生：下游看到的是占位符，不是明文。
		if !strings.Contains(want.Body.String(), "{SENSITIVE:id:1}") {
			t.Fatalf("%s: legacy path did not redact: %q", path, want.Body.String())
		}
		if strings.Contains(want.Body.String(), cbSentinel) {
			t.Fatalf("%s: legacy path leaked the sentinel: %q", path, want.Body.String())
		}

		for name, k := range map[string]*seckernel.Kernel{"nil": nil, "off": off} {
			got := cbRunPath(kernelSanitizeInput(k, cbLegacyMW, nil)(cbEcho), path)
			if got.Code != want.Code {
				t.Fatalf("%s %s kernel changed the status code: %d want %d", path, name, got.Code, want.Code)
			}
			if got.Body.String() != want.Body.String() {
				t.Fatalf("%s %s kernel changed the response bytes: %q want %q", path, name, got.Body.String(), want.Body.String())
			}
			if got.Header().Get("X-Legacy") != "1" {
				t.Fatalf("%s %s kernel changed the downstream headers", path, name)
			}
		}
	}

	// 响应侧：内核关闭时观察器不得替换存储的拦截器（同一实例 ⇒ 语义零变化）。
	inner := &cbChain{}
	chain := response.NewInterceptorChain(inner)
	h := &ChatHandler{responseInterceptor: chain, securityKernel: off}
	if got := h.kernelResponseInterceptor(); got != chain {
		t.Fatalf("off kernel must return the stored interceptor unchanged, got %T", got)
	}
}

// TestC1KernelOffSSEFramesUnchanged —— SSE 分片字节不变。
//
// 口径说明：完整的 SSE handler 需要上游凭据/执行器栈，单元测试里造不出来；
// 因此 SSE 侧走**真实的流写者**（newInterceptingStreamWriter）+ 响应链缝隙
// （InterceptStreamChunk）—— 线上字节就是同一条写路径写出的字节。
func TestC1KernelOffSSEFramesUnchanged(t *testing.T) {
	frame := []byte("data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n")

	legacyRec := httptest.NewRecorder()
	lw := newInterceptingStreamWriter(legacyRec, response.NewInterceptorChain(&cbChain{}), context.Background(), response.StreamMeta{})
	if _, err := lw.Write(frame); err != nil {
		t.Fatalf("legacy write: %v", err)
	}
	lw.finish()

	off := sw2Kernel(seckernel.ModeOff, []string{"*"}, []seckernel.EnforcementPoint{seckernel.P6OutputGuard}, false, nil)
	chain := response.NewInterceptorChain(&cbChain{})
	h := &ChatHandler{responseInterceptor: chain, securityKernel: off}
	offRec := httptest.NewRecorder()
	ow := newInterceptingStreamWriter(offRec, h.kernelResponseInterceptor(), context.Background(), response.StreamMeta{})
	if _, err := ow.Write(frame); err != nil {
		t.Fatalf("kernel-off write: %v", err)
	}
	ow.finish()

	if legacyRec.Body.String() != offRec.Body.String() {
		t.Fatalf("kernel-off changed the SSE wire bytes: %q want %q", offRec.Body.String(), legacyRec.Body.String())
	}
	if !strings.Contains(offRec.Body.String(), string(frame)) {
		t.Fatalf("SSE frame was not delivered verbatim: %q", offRec.Body.String())
	}
}

// ─────────────────────────────────────────────────────────────────────────────
// C2：SmartSaniGuard 输入脱敏 —— 占位符格式不变、只脱敏一次
// ─────────────────────────────────────────────────────────────────────────────

func TestC2KernelOffRedactionPlaceholderUnchanged(t *testing.T) {
	mini, err := miniredis.Run()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mini.Close)
	rdb := redis.NewClient(&redis.Options{Addr: mini.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	detector := sanitize.NewPatternDetector()
	s, err := sanitize.NewSanitizer(detector)
	if err != nil {
		t.Fatal(err)
	}
	mw, err := sanitize.NewSanitizeInputMiddleware(s, rdb, time.Minute)
	if err != nil {
		t.Fatal(err)
	}

	// 两个不同类型的敏感值：一个手机号 + 一个邮箱（脱敏顺序 = 出现顺序）。
	const body = `{"model":"m","messages":[{"role":"user","content":[{"type":"text","text":"call 13800138000 and mail a@b.com"}]}]}`
	capture := func() (string, int) {
		var seen []byte
		h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			seen, _ = io.ReadAll(r.Body)
			w.WriteHeader(http.StatusOK)
		})
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
		req.Header.Set("X-Gw-Session-Id", "gw-baseline-c2")
		req = req.WithContext(sanitize.WithAuthenticatedTenant(req.Context(), "tenant-1"))
		rec := httptest.NewRecorder()
		mw.Wrap(h).ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("sanitize middleware rejected the request: %d %s", rec.Code, rec.Body.String())
		}
		return string(seen), rec.Code
	}

	legacy, code := capture()
	if code != http.StatusOK {
		t.Fatalf("legacy sanitize path failed: %d", code)
	}
	if strings.Contains(legacy, "13800138000") || strings.Contains(legacy, "a@b.com") {
		t.Fatalf("legacy path leaked raw sensitive values: %q", legacy)
	}
	placeholders := sanitize.PlaceholderPattern.FindAllString(legacy, -1)
	if len(placeholders) != 2 {
		t.Fatalf("expected exactly 2 placeholders (one per sensitive value), got %v in %q", placeholders, legacy)
	}
	// 只脱敏一次：占位符不得嵌套（{SENSITIVE:{SENSITIVE:...}} 形态）。
	if strings.Contains(legacy, "{SENSITIVE:{SENSITIVE:") {
		t.Fatalf("redaction ran more than once: %q", legacy)
	}
	// 顺序不变：脱敏后仍是「call <手机号占位符> and mail <邮箱占位符>」，
	// 即占位符落在两段敏感值原来的位置上，前后文顺序没被动过。
	callIdx := strings.Index(legacy, "call ")
	mailIdx := strings.Index(legacy, "and mail ")
	firstIdx := strings.Index(legacy, placeholders[0])
	secondIdx := strings.Index(legacy, placeholders[1])
	if callIdx < 0 || mailIdx < 0 || firstIdx < 0 || secondIdx < 0 {
		t.Fatalf("sanitized body lost its context: %q", legacy)
	}
	if !(callIdx < firstIdx && firstIdx < mailIdx && mailIdx < secondIdx) {
		t.Fatalf("redaction changed the text order: %v in %q", placeholders, legacy)
	}

	// 内核关闭 ⇒ 下游看到的字节与 legacy 逐字节相同。
	off := sw2Kernel(seckernel.ModeOff, []string{"*"}, []seckernel.EnforcementPoint{seckernel.P3InputSanitize}, false, nil)
	var seen []byte
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	req.Header.Set("X-Gw-Session-Id", "gw-baseline-c2")
	req = req.WithContext(sanitize.WithAuthenticatedTenant(req.Context(), "tenant-1"))
	rec := httptest.NewRecorder()
	kernelSanitizeInput(off, mw.Wrap, func(*http.Request) string { return "tenant-1" })(h).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("kernel-off sanitize rejected the request: %d %s", rec.Code, rec.Body.String())
	}
	if string(seen) != legacy {
		t.Fatalf("kernel-off changed the downstream body:\n got %q\nwant %q", seen, legacy)
	}
}

// TestC2ShadowModeRecordsMetadataOnly —— 影子模式只记元数据，绝不记正文。
//
// 断言口径：影子事件里既不能出现提示词哨兵，也不能出现响应哨兵；事件序列化后
// 同样不能出现。旧链路的返回值必须逐字节保持（影子不改结果）。
func TestC2ShadowModeRecordsMetadataOnly(t *testing.T) {
	var mu sync.Mutex
	var events []seckernel.ShadowDiffEvent
	obs := func(ev seckernel.ShadowDiffEvent) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	}
	k := sw2Kernel(seckernel.ModeShadow, []string{"*"},
		[]seckernel.EnforcementPoint{seckernel.P3InputSanitize, seckernel.P6OutputGuard}, false, obs)
	sw2BlockPlugin(k, seckernel.P3InputSanitize)
	sw2BlockPlugin(k, seckernel.P6OutputGuard)

	// P3：提示词侧的哨兵。
	legacy := cbRun(cbLegacyMW(cbEcho))
	got := cbRun(kernelSanitizeInput(k, cbLegacyMW, nil)(cbEcho))
	if got.Code != legacy.Code || got.Body.String() != legacy.Body.String() {
		t.Fatalf("shadow changed the response: %d %q want %d %q", got.Code, got.Body.String(), legacy.Code, legacy.Body.String())
	}
	if strings.Contains(got.Body.String(), cbSentinel) {
		t.Fatalf("sentinel reached the downstream in shadow mode: %q", got.Body.String())
	}

	// P6：响应侧的哨兵。影子观察器不得改变 legacy 链的结果。
	inner := &cbChain{}
	observer := &kernelChainObserver{inner: inner, k: k}
	res, err := observer.InterceptNonStream(context.Background(),
		&response.InterceptRequest{RequestID: "req-shadow", TenantID: "t1", ResponseBody: []byte(cbSentinel)})
	if err != nil {
		t.Fatalf("shadow observer errored: %v", err)
	}
	if res == nil || res.ShouldBlock || len(res.ModifiedBody) != 0 {
		t.Fatalf("shadow must not change the legacy result: %+v", res)
	}
	if string(inner.nonStreamBody) != cbSentinel {
		t.Fatalf("legacy chain did not see the original body: %q", inner.nonStreamBody)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(events) == 0 {
		t.Fatal("shadow recorded no diff event — the metadata channel is broken")
	}
	for i, ev := range events {
		blob := ev.RequestID + ev.TenantID + ev.KernelErrCode + ev.PolicyVersion +
			strings.Join(ev.RuleIDs, ",") + string(ev.LegacyAction) + string(ev.KernelAction) +
			string(ev.Point) + ev.Timestamp.String()
		if strings.Contains(blob, cbSentinel) {
			t.Fatalf("event %d leaked the sentinel in its fields: %+v", i, ev)
		}
		raw, err := json.Marshal(ev)
		if err != nil {
			t.Fatalf("marshal event %d: %v", i, err)
		}
		if bytes.Contains(raw, []byte(cbSentinel)) {
			t.Fatalf("event %d leaked the sentinel in its serialization: %s", i, raw)
		}
	}
}

// ─────────────────────────────────────────────────────────────────────────────
// C3：输出合规 —— 还原在合规之前（内核不得改动链的顺序与结果）
// ─────────────────────────────────────────────────────────────────────────────

// cbOrderInterceptor 只记录自己被调用的顺序，用来证明链的次序没被内核动过。
type cbOrderInterceptor struct {
	name  string
	order *[]string
}

func (c *cbOrderInterceptor) InterceptNonStream(context.Context, *response.InterceptRequest) (*response.InterceptResult, error) {
	*c.order = append(*c.order, c.name)
	return &response.InterceptResult{}, nil
}

func (c *cbOrderInterceptor) InterceptStreamChunk(context.Context, []byte, *response.StreamMeta) (*response.ChunkResult, error) {
	*c.order = append(*c.order, c.name)
	return &response.ChunkResult{}, nil
}

func (c *cbOrderInterceptor) InterceptStreamEnd(context.Context, *response.StreamMeta) (*response.EndResult, error) {
	*c.order = append(*c.order, c.name)
	return &response.EndResult{}, nil
}

// TestC3KernelOffResponseChainOrderAndResultUnchanged
//
// ★ 断言范围（写清楚，免得被误读）★
// 本测试断言的是：**内核关闭时响应链的拦截器次序与结果逐项不变**（内核观察器
// 不入链 ⇒ 还原/合规的相对次序原样保留）。
// 生产装配口径「还原在合规之前」本身由 cmd/gateway/goal_control_test.go 与
// cmd/gateway/sanitize_guard_order_test.go 钉住（守卫文件，见基线登记表 C3）。
func TestC3KernelOffResponseChainOrderAndResultUnchanged(t *testing.T) {
	var legacyOrder []string
	legacyChain := response.NewInterceptorChain(
		&cbOrderInterceptor{name: "restore", order: &legacyOrder},
		&cbOrderInterceptor{name: "compliance", order: &legacyOrder},
	)

	off := sw2Kernel(seckernel.ModeOff, []string{"*"},
		[]seckernel.EnforcementPoint{seckernel.P6OutputGuard, seckernel.P5EgressGate}, false, nil)
	h := &ChatHandler{responseInterceptor: legacyChain, securityKernel: off}
	got := h.kernelResponseInterceptor()
	if got != legacyChain {
		t.Fatal("off kernel must return the stored chain unchanged")
	}

	var kernelOrder []string
	kernelChain := response.NewInterceptorChain(
		&cbOrderInterceptor{name: "restore", order: &kernelOrder},
		&cbOrderInterceptor{name: "compliance", order: &kernelOrder},
	)
	legacyRes, err := legacyChain.InterceptNonStream(context.Background(),
		&response.InterceptRequest{RequestID: "r", TenantID: "t", ResponseBody: []byte("hello")})
	if err != nil {
		t.Fatal(err)
	}
	kernelRes, err := kernelChain.InterceptNonStream(context.Background(),
		&response.InterceptRequest{RequestID: "r", TenantID: "t", ResponseBody: []byte("hello")})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(legacyRes, kernelRes) {
		t.Fatalf("kernel-off changed the chain result: %+v want %+v", kernelRes, legacyRes)
	}
	if strings.Join(kernelOrder, ",") != strings.Join(legacyOrder, ",") {
		t.Fatalf("kernel-off changed the chain order: %v want %v", kernelOrder, legacyOrder)
	}
	if strings.Join(kernelOrder, ",") != "restore,compliance" {
		t.Fatalf("unexpected chain order: %v", kernelOrder)
	}
}

// ─────────────────────────────────────────────────────────────────────────────
// C6：Armor observe-only —— 默认只记录不阻断
// ─────────────────────────────────────────────────────────────────────────────

func TestC6ArmorStaysObserveOnlyWithKernelOff(t *testing.T) {
	// 判官未配置 ⇒ unconfigured 口径（恒 safe、且"不是安全通过"）。
	unconfigured := armor.NewUnconfiguredJudge()
	if !armor.IsUnconfigured(unconfigured) {
		t.Fatal("unconfigured judge must be identifiable")
	}
	resp, err := unconfigured.Score(context.Background(), armor.ScoreRequest{Prompt: cbSentinel, Threshold: 0.7})
	if err != nil {
		t.Fatalf("unconfigured judge must not error: %v", err)
	}
	if resp.JudgeModel != "unconfigured" {
		t.Fatalf("JudgeModel = %q, want %q", resp.JudgeModel, "unconfigured")
	}
	if resp.Decision != armor.DecisionSafe {
		t.Fatalf("unconfigured judge decision = %v, want safe", resp.Decision)
	}

	// observe 模式硬规则：v1 的判官一律按 observe 口径决议 ⇒ 最高分也只到 warn，
	// 永不下发 DecisionBlock（阻断面留给内核 active 轨，不在 v1 armor 里）。
	if got := armor.ResolveDecision(1.0, 0.7, armor.ModeObserve); got != armor.DecisionWarn {
		t.Fatalf("observe mode decision = %v, want warn (never block)", got)
	}
	strict, err := armor.NewMockJudge(1.0, "judge-x").Score(context.Background(),
		armor.ScoreRequest{Prompt: cbSentinel, Threshold: 0.7})
	if err != nil {
		t.Fatalf("mock judge must not error: %v", err)
	}
	if strict.Decision == armor.DecisionBlock {
		t.Fatalf("v1 judge surface must never block: %+v", strict)
	}

	// 内核关闭 ⇒ armor 结果原样返回，且绝不产生 kernel 阻断错误。
	off := sw2Kernel(seckernel.ModeOff, []string{"*"}, []seckernel.EnforcementPoint{seckernel.P3InputSanitize}, false, nil)
	h := &ChatHandler{securityKernel: off, armorJudge: armor.NewMockJudge(0.99, "judge-x")}
	got, err := h.kernelArmorScore(context.Background(), "req-armor-baseline", "tenant-1",
		armor.ScoreRequest{Prompt: cbSentinel, Threshold: 0.7})
	if err != nil {
		t.Fatalf("armor must stay observe-only with the kernel off: %v", err)
	}
	var blocked *kernelArmorBlockedError
	if errors.As(err, &blocked) {
		t.Fatal("armor must not surface a kernel block with the kernel off")
	}
	if got.JudgeModel != "judge-x" || got.Score != 0.99 {
		t.Fatalf("armor result changed: %+v", got)
	}
	if got.Decision == armor.DecisionBlock {
		t.Fatalf("armor must never block in observe mode: %+v", got)
	}
}

// ─────────────────────────────────────────────────────────────────────────────
// C7：现有配置项与环境变量 —— 新增双轨开关默认关
// ─────────────────────────────────────────────────────────────────────────────

func TestC7KernelSwitchesDefaultOffKeepLegacyPath(t *testing.T) {
	cfg := seckernel.DefaultConfig()
	if cfg.Enabled {
		t.Fatal("the security kernel must be disabled by default")
	}
	if cfg.Mode != seckernel.ModeOff {
		t.Fatalf("default mode = %q, want %q", cfg.Mode, seckernel.ModeOff)
	}
	k := seckernel.New(cfg)
	if k.Engaged() {
		t.Fatal("a default kernel must not be engaged")
	}
	for _, p := range seckernel.AllEnforcementPoints() {
		if mode := k.EffectiveMode("tenant-1", p); mode != seckernel.ModeOff {
			t.Fatalf("point %s resolved to %q with the default config", p, mode)
		}
	}

	// 环境变量全空 ⇒ 仍然关闭（新增开关一律默认关）。
	envCfg, err := seckernel.LoadConfigFromLookup(func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatalf("empty environment must not error: %v", err)
	}
	if envCfg.Enabled || envCfg.Mode != seckernel.ModeOff {
		t.Fatalf("empty environment must keep the kernel off: %+v", envCfg)
	}

	// 默认配置下，装配缝隙必须原样返回 legacy 对象。
	inner := &cbChain{}
	chain := response.NewInterceptorChain(inner)
	h := &ChatHandler{responseInterceptor: chain, securityKernel: k}
	if got := h.kernelResponseInterceptor(); got != chain {
		t.Fatal("a default kernel must return the stored interceptor unchanged")
	}
	legacy := cbRun(cbLegacyMW(cbEcho))
	got := cbRun(kernelSanitizeInput(k, cbLegacyMW, nil)(cbEcho))
	if got.Code != legacy.Code || got.Body.String() != legacy.Body.String() {
		t.Fatalf("a default kernel changed the v1 path: %d %q want %d %q",
			got.Code, got.Body.String(), legacy.Code, legacy.Body.String())
	}
}

// ─────────────────────────────────────────────────────────────────────────────
// C8：现有 API 契约 —— /version 的键集合不变
// ─────────────────────────────────────────────────────────────────────────────
func TestC8VersionResponseKeysUnchanged(t *testing.T) {
	h := NewHealthHandler(nil, nil, nil, nil, nil)
	h.SetRuntimeIdentity("traffic-only", ":8782")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/version", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode version response: %v", err)
	}
	for _, key := range []string{"version", "git_sha", "build_seq", "build_date", "module", "runtime_role", "listen"} {
		if _, ok := body[key]; !ok {
			t.Fatalf("version response missing %q: %s", key, rec.Body.String())
		}
	}
	// 内核不得往 /version 里塞新字段（API 契约只增不改 ⇒ 新增项要单独登记）。
	for key := range body {
		if strings.Contains(strings.ToLower(key), "kernel") {
			t.Fatalf("version response leaked a kernel field %q: %s", key, rec.Body.String())
		}
	}
}

// TestCBaselineGuardFileOnlyItems —— 说明哪些 C 项在本包里**没有**直接断言。
//
// C4（Agent 工具参数防外传）、C5（按 Key 的 MCP 白名单）、C9（租户录制同意）、
// C10（插件生命周期与 CLI）、C11（安装与升级链路）、C12（计费与配额）、
// C13（v2 / W3 开关）都要拉起重子系统（sanitize 规则库、MCP 服务、插件运行时、
// installer、计费引擎、网关装配），在这里硬造断言只会得到"真由构造成立"的假判据。
// 它们由 tests/securitykernel/baseline_c1_c13_test.go 的登记表 + 守卫文件承担。
func TestCBaselineGuardFileOnlyItems(t *testing.T) {
	t.Log("仅由守卫文件 + 测试函数级钉死覆盖（无本包直接断言）：C4、C5、C10、C11、C12")
	t.Log("本包直接断言：C1（chat/messages/responses 请求/响应字节与 SSE 字节）、" +
		"C2（占位符与影子元数据）、C3（响应链顺序与结果）、C6（Armor observe-only）、" +
		"C7（新增开关默认关）、C8（/version 契约）")
	t.Log("tests/securitykernel 直接断言：C7、C9（录制同意默认关）、C13（v2/外部钩子默认值）")
	t.Log("登记表与守卫文件：tests/securitykernel/baseline_c1_c13_test.go")
}
