package promptinjection

// llm_client_gateway_test.go — 分析用的网关 LLM 客户端钉测（2026-11-26）。
//
// 钉两件事（都是 211 首批真实分析的实测结论）：
//  1. 输出额度：4000 时约三分之一的回答在额度处被截断（分析模型带推理，推理 token 也
//     计入输出额度）⇒ 额度是 analyzerMaxTokens，且请求体里发的就是它。
//  2. 结束原因按**提示词**记、能被分析端读到——此前分析端留了一个「可选扩展」接口，
//     生产客户端却从未实现 ⇒ 211 上所有分析的 finish_reason 都是空的。

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func newGatewayClientForTest(t *testing.T, handler http.HandlerFunc) *GatewayLLMClient {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	c := NewGatewayLLMClient("glm-5.3-flash", "/chat/completions", "test-key", srv.URL)
	c.SetTimeout(10 * time.Second)
	return c
}

func TestGatewayLLMClient_SendsAnalyzerMaxTokens(t *testing.T) {
	var (
		got          map[string]any
		markerHeader string
	)
	c := newGatewayClientForTest(t, func(w http.ResponseWriter, r *http.Request) {
		markerHeader = r.Header.Get("X-Llmgw-Pi-Analyzer")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &got)
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"{\"root_cause\":\"x\"}"},"finish_reason":"stop"}],"usage":{"total_tokens":12}}`)
	})
	content, tokens, err := c.Analyze(context.Background(), "prompt")
	if err != nil || content == "" || tokens != 12 {
		t.Fatalf("Analyze = (%q, %d, %v)", content, tokens, err)
	}
	if got["max_tokens"] != float64(analyzerMaxTokens) {
		t.Errorf("请求体的输出额度应为 analyzerMaxTokens=%d，实得 %v", analyzerMaxTokens, got["max_tokens"])
	}
	if analyzerMaxTokens < 6000 || analyzerMaxTokens > 8000 {
		t.Errorf("输出额度应在 6000–8000 之间（211 实测 4000 时约 1/3 的回答被截断；越大单次生成越久），实得 %d", analyzerMaxTokens)
	}
	if got["temperature"] != 0.3 || got["model"] != "glm-5.3-flash" {
		t.Errorf("温度 / 模型不该被这次改动碰到：%v / %v", got["temperature"], got["model"])
	}
	if markerHeader == "" {
		t.Errorf("内部标记头 X-Llmgw-Pi-Analyzer 丢了")
	}
}

func TestGatewayLLMClient_RecordsFinishReasonPerPrompt(t *testing.T) {
	c := newGatewayClientForTest(t, func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		finish := "stop"
		if strings.Contains(req.Messages[0].Content, "long-one") {
			finish = "length"
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"ok"},"finish_reason":"`+finish+`"}],"usage":{"total_tokens":1}}`)
	})
	if _, _, err := c.Analyze(context.Background(), "analyse the long-one"); err != nil {
		t.Fatal(err)
	}
	if got := c.FinishReasonForCall("analyse the long-one"); got != "length" {
		t.Errorf("按提示词读结束原因应为 length，得 %q", got)
	}
	if got := c.FinishReasonForCall("never sent"); got != "" {
		t.Errorf("没发过的提示词不应有结束原因，得 %q", got)
	}
	// 另一个提示词各有各的值（并发的两次分析不串台）。
	if _, _, err := c.Analyze(context.Background(), "analyse another"); err != nil {
		t.Fatal(err)
	}
	if c.FinishReasonForCall("analyse the long-one") != "length" || c.FinishReasonForCall("analyse another") != "stop" {
		t.Errorf("两次调用的结束原因串台了：%q / %q",
			c.FinishReasonForCall("analyse the long-one"), c.FinishReasonForCall("analyse another"))
	}
}

// TestFinishReasonStore_IsBounded：结束原因存储**必须有界**。
//
// ★★ **为什么（2026-11-26 12h 审计轮 D-C-3）**：★★ 原实现是一个 `sync.Map`，
// **只写不删**（全文件 1 处 Store、**0** 处 Delete）⇒ 键是**逐次不同**的提示词
// 哈希（提示词含本次取证的摘要 ⇒ 每次分析都不同）⇒ ⇒ **每条分析新增一条
// 永不留存的记录** ⇒ ⇒ 长生命周期进程内**无上界增长**（只有进程重启才释放）。
//
// ⇒ ★ 三个判据：
//
//	① **同键重复写入就地更新、不占新槽位**（★ 「最近一次」这个语义靠它保住 ★）；
//	② 写入超过容量 ⇒ **最老的被淘汰**、**最新的还在**；
//	③ **条目总数不超容量**（★ 这条才是「有界」本身 ★）。
func TestFinishReasonStore_IsBounded(t *testing.T) {
	var s finishReasonStore

	// ① 同键更新：就地改值、且不占用新槽位。
	s.store("k1", "stop")
	s.store("k1", "length")
	if v, ok := s.load("k1"); !ok || v != "length" {
		t.Fatalf("同键更新后读到 %q（存在=%v），期望 length", v, ok)
	}
	if len(s.order) != 1 {
		t.Fatalf("同键更新不应占用新槽位：槽位数 = %d，期望 1", len(s.order))
	}

	// ② 写满容量 + 1 ⇒ 最老的被淘汰、最新的还在。
	for i := 0; i < finishReasonStoreCap+1; i++ {
		s.store(fmt.Sprintf("k%d", i), "stop")
	}
	if _, ok := s.load("k1"); ok {
		t.Errorf("最老的条目没有被淘汰 ⇒ 仍然无界")
	}
	last := fmt.Sprintf("k%d", finishReasonStoreCap)
	if v, ok := s.load(last); !ok || v != "stop" {
		t.Errorf("最新的条目被误淘汰：读到 %q（存在=%v）", v, ok)
	}

	// ③ 条目总数不超容量（★ 有界本身 ★）。
	if len(s.vals) > finishReasonStoreCap {
		t.Fatalf("存储条目数 %d 超过容量 %d ⇒ 无上界", len(s.vals), finishReasonStoreCap)
	}
	if len(s.order) > finishReasonStoreCap {
		t.Fatalf("槽位序长度 %d 超过容量 %d ⇒ 顺序链也会无界增长", len(s.order), finishReasonStoreCap)
	}
}

// finishReasonStub 是带「按提示词报结束原因」扩展的桩客户端。
type finishReasonStub struct {
	response string
	finish   string
}

func (s *finishReasonStub) Analyze(context.Context, string) (string, int, error) {
	return s.response, 1, nil
}

func (s *finishReasonStub) FinishReasonForCall(string) string { return s.finish }

// 没有扩展的桩：分析端只能靠输出形态推断。
type plainStub struct{ response string }

func (s *plainStub) Analyze(context.Context, string) (string, int, error) { return s.response, 1, nil }

const truncatedAnalysis = `{"root_cause":"上游流被掐断","error_category":"upstream_interrupted","confidence":0.8,
	"suggested_fix":"重试","fix_plan":{"summary":"重试即可","manual_steps":[{"step":1,"title":"重试","kind":"client","risk":"low"},{"step":2,"title":"核对"`

const completeAnalysis = `{"root_cause":"上游流被掐断","error_category":"upstream_interrupted","confidence":0.8,
	"suggested_fix":"重试","fix_plan":{"summary":"重试即可","manual_steps":[{"step":1,"title":"重试","kind":"client","risk":"low"}]}}`

func TestNoteFinishReason_RecordedOrInferredHonestly(t *testing.T) {
	diag := func(r *AnalysisResult) map[string]any {
		t.Helper()
		pd, _ := r.AnalysisDetails["parse_diagnostics"].(map[string]any)
		if pd == nil {
			t.Fatalf("没有 parse_diagnostics: %#v", r.AnalysisDetails)
		}
		return pd
	}

	// ① 客户端报了 length ⇒ 原话记录。
	ea := &ErrorAnalyzer{llmClient: &finishReasonStub{response: truncatedAnalysis, finish: "Length"}}
	res, _ := parseAnalysisResponse(truncatedAnalysis)
	ea.noteFinishReason(res, "p")
	if pd := diag(res); pd["finish_reason"] != "length" || pd["finish_reason_source"] != nil {
		t.Errorf("客户端原话应照记、不标推断：%v", pd)
	}

	// ② 客户端没报、解析器看出被截断 ⇒ 记 length 并**标明是推断的**。
	ea = &ErrorAnalyzer{llmClient: &plainStub{response: truncatedAnalysis}}
	res, _ = parseAnalysisResponse(truncatedAnalysis)
	ea.noteFinishReason(res, "p")
	pd := diag(res)
	if pd["finish_reason"] != "length" || pd["finish_reason_source"] != "inferred_from_truncated_output" {
		t.Errorf("截断且无客户端读数 ⇒ 应记 length 并标推断：%v", pd)
	}

	// ③ 完整输出、客户端没报 ⇒ 不编造结束原因。
	ea = &ErrorAnalyzer{llmClient: &plainStub{response: completeAnalysis}}
	res, _ = parseAnalysisResponse(completeAnalysis)
	ea.noteFinishReason(res, "p")
	if pd := diag(res); pd["finish_reason"] != nil {
		t.Errorf("完整输出且无客户端读数时不该编造结束原因：%v", pd)
	}

	// ④ 客户端说 stop、但输出确实不完整 ⇒ 两个事实都留着（不拿 stop 盖掉 truncated）。
	ea = &ErrorAnalyzer{llmClient: &finishReasonStub{response: truncatedAnalysis, finish: "stop"}}
	res, _ = parseAnalysisResponse(truncatedAnalysis)
	ea.noteFinishReason(res, "p")
	if pd := diag(res); pd["finish_reason"] != "stop" || pd["truncated"] != true {
		t.Errorf("客户端说 stop 而输出不完整 ⇒ 两个事实都留：%v", pd)
	}
}

// 生产客户端必须真的实现了那个可选扩展（此前它从未实现 ⇒ 读数恒空）。
func TestGatewayLLMClient_ImplementsFinishReasonExtension(t *testing.T) {
	var _ finishReasonForCaller = (*GatewayLLMClient)(nil)
}

// ── 2026-12-01 分析 key 回退（211 生产事故轮）──────────────────────────
// 场景：env 主 key 被端点拒（401/403）⇒ 换 FallbackKeyProvider 的备选 key 重试；
// 成功 ⇒ 粘性切换；备选也被拒 ⇒ 双双报错并解除粘性；非认证失败不触发回退。

type stubFallbackProvider struct {
	key      string
	calls    int
	rejected []string
}

func (s *stubFallbackProvider) FallbackAnalysisKey() string {
	s.calls++
	return s.key
}

func (s *stubFallbackProvider) MarkFallbackRejected(key string) {
	s.rejected = append(s.rejected, key)
}

const okAnalysisBody = `{"choices":[{"message":{"content":"{\"root_cause\":\"ok\"}"},"finish_reason":"stop"}],"usage":{"total_tokens":7}}`

// 腿①：主 key 401 ⇒ 回退成功，且请求用的是备选 key；第二次调用直接走备选（粘性）。
func TestGatewayLLMClient_FallbackOn401AndSticky(t *testing.T) {
	var authHeaders []string
	handler := func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		authHeaders = append(authHeaders, auth)
		if auth == "Bearer primary-key" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":{"code":"authentication_required"}}`)
			return
		}
		_, _ = io.WriteString(w, okAnalysisBody)
	}
	srv := httptest.NewServer(http.HandlerFunc(handler))
	t.Cleanup(srv.Close)
	c := NewGatewayLLMClient("glm-5.3-flash", "/chat/completions", "primary-key", srv.URL)
	c.SetTimeout(10 * time.Second)
	p := &stubFallbackProvider{key: "fallback-key"}
	c.SetFallbackKeyProvider(p)

	if _, _, err := c.Analyze(context.Background(), "p1"); err != nil {
		t.Fatalf("第一次（回退后）不应报错：%v", err)
	}
	if _, _, err := c.Analyze(context.Background(), "p2"); err != nil {
		t.Fatalf("第二次（粘性备选）不应报错：%v", err)
	}
	if len(authHeaders) != 3 { // p1: primary(401)+fallback(200)，p2: fallback(200)
		t.Fatalf("请求数应为 3（主401+备200+粘性200），实得 %d：%v", len(authHeaders), authHeaders)
	}
	if authHeaders[0] != "Bearer primary-key" || authHeaders[1] != "Bearer fallback-key" || authHeaders[2] != "Bearer fallback-key" {
		t.Fatalf("key 切换序列不对：%v", authHeaders)
	}
	// 粘性态下仍会向 provider 取 key 值（客户端只存「用哪个」不存备选明文），
	// 但不会再发主 key 的 401 请求（请求数 3 已经证明了这一点）。
	if p.calls < 1 {
		t.Fatalf("provider 至少应被调用一次，实调 %d 次", p.calls)
	}
}

// 腿②：备选也被拒 ⇒ 双错报出、粘性解除、MarkFallbackRejected 被回调。
func TestGatewayLLMClient_FallbackAlsoRejected(t *testing.T) {
	handler := func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":{"code":"authentication_required"}}`)
	}
	c := newGatewayClientForTest(t, handler)
	p := &stubFallbackProvider{key: "fallback-key"}
	c.SetFallbackKeyProvider(p)

	_, _, err := c.Analyze(context.Background(), "p")
	if err == nil || !strings.Contains(err.Error(), "primary and fallback") {
		t.Fatalf("双 key 皆拒 ⇒ 应报双错，实得：%v", err)
	}
	if len(p.rejected) != 1 || p.rejected[0] != "fallback-key" {
		t.Fatalf("MarkFallbackRejected 应被回调一次，实得：%v", p.rejected)
	}
	// （粘性解除后的选择顺序由腿①与腿⑤共同钉住：粘性态被清掉 ⇒ 下次从主 key 重新起步。）
}

// 腿③：非认证失败（500/网络）不触发回退——provider 不应被调用。
func TestGatewayLLMClient_NoFallbackOnServerError(t *testing.T) {
	handler := func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"error":"boom"}`)
	}
	c := newGatewayClientForTest(t, handler)
	p := &stubFallbackProvider{key: "fallback-key"}
	c.SetFallbackKeyProvider(p)

	_, _, err := c.Analyze(context.Background(), "p")
	if err == nil || !strings.Contains(err.Error(), "status 500") {
		t.Fatalf("应报 500，实得：%v", err)
	}
	if p.calls != 0 {
		t.Fatalf("500 不该触发回退（provider 被调了 %d 次）", p.calls)
	}
}

// 腿④：provider 返回空串 ⇒ 跳过回退、原样返回主错误。
func TestGatewayLLMClient_EmptyFallbackSkips(t *testing.T) {
	handler := func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"error":{"code":"forbidden"}}`)
	}
	c := newGatewayClientForTest(t, handler)
	p := &stubFallbackProvider{key: ""}
	c.SetFallbackKeyProvider(p)

	_, _, err := c.Analyze(context.Background(), "p")
	if err == nil || !strings.Contains(err.Error(), "status 403") {
		t.Fatalf("应保留主错误（403），实得：%v", err)
	}
}

// 腿⑤：主 key 未配置但备选可用 ⇒ 直接用备选（不报「key not configured」）。
func TestGatewayLLMClient_PrimaryMissingUsesFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fallback-key" {
			t.Errorf("应直接用备选 key，实得 %q", r.Header.Get("Authorization"))
		}
		_, _ = io.WriteString(w, okAnalysisBody)
	}))
	t.Cleanup(srv.Close)
	c := NewGatewayLLMClient("glm-5.3-flash", "/chat/completions", "", srv.URL)
	c.SetFallbackKeyProvider(&stubFallbackProvider{key: "fallback-key"})
	if _, _, err := c.Analyze(context.Background(), "p"); err != nil {
		t.Fatalf("主缺备在 ⇒ 应成功：%v", err)
	}
}

// 负控：摘掉回退（不注入 provider）⇒ 401 原样返回（旧行为，证明回退逻辑是真加的）。
func TestGatewayLLMClient_NegativeControl_NoProviderKeepsOldBehavior(t *testing.T) {
	handler := func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":{"code":"authentication_required"}}`)
	}
	c := newGatewayClientForTest(t, handler)
	_, _, err := c.Analyze(context.Background(), "p")
	if err == nil || !strings.Contains(err.Error(), "status 401") {
		t.Fatalf("无 provider 时 401 应原样返回，实得：%v", err)
	}
}
