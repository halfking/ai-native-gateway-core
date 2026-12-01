package analysis

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestOpenAIClientCompleteWithConfig(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Model          string              `json:"model"`
			Messages       []map[string]string `json:"messages"`
			MaxTokens      int                 `json:"max_tokens"`
			Temperature    float64             `json:"temperature"`
			ResponseFormat struct {
				Type string `json:"type"`
			} `json:"response_format"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Fatal(err)
		}
		if request.Model != "summary-fast" || request.MaxTokens != 500 || request.Temperature != 0.3 || request.ResponseFormat.Type != "json_object" {
			t.Fatalf("request = %+v", request)
		}
		if len(request.Messages) != 2 || request.Messages[0]["role"] != "system" {
			t.Fatalf("messages = %+v", request.Messages)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{
			map[string]any{"message": map[string]any{"content": "done"}},
		}})
	}))
	defer server.Close()

	client := NewOpenAIClientWithNetworkPolicy(server.URL, "test-key", time.Second, true)
	result, err := client.CompleteWithConfig(t.Context(), "prompt", CompletionRequest{
		Model:        "summary-fast",
		MaxTokens:    500,
		Temperature:  0.3,
		SystemPrompt: "system",
	})
	if err != nil || result != "done" {
		t.Fatalf("result = %q, err = %v", result, err)
	}
}

func TestOpenAIClientEmbedBatchRestoresIndexOrder(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/embeddings" {
			t.Fatalf("path = %q", r.URL.Path)
		}
		var request struct {
			Model      string   `json:"model"`
			Input      []string `json:"input"`
			Dimensions int      `json:"dimensions"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Fatal(err)
		}
		if request.Model != "embedding-fast" || request.Dimensions != 1024 || len(request.Input) != 2 {
			t.Fatalf("request = %+v", request)
		}
		first := make([]float32, 1024)
		second := make([]float32, 1024)
		first[0] = 1
		second[0] = 2
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{
			map[string]any{"index": 1, "embedding": second},
			map[string]any{"index": 0, "embedding": first},
		}})
	}))
	defer server.Close()

	client := NewOpenAIClientWithNetworkPolicy(server.URL, "test-key", time.Second, true)
	vectors, err := client.EmbedBatch(t.Context(), "embedding-fast", []string{"one", "two"})
	if err != nil {
		t.Fatal(err)
	}
	if vectors[0][0] != 1 || vectors[1][0] != 2 {
		t.Fatalf("vectors returned out of order: %v %v", vectors[0][0], vectors[1][0])
	}
}

func TestOpenAIClientRejectsWrongDimensions(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{
			map[string]any{"index": 0, "embedding": []float32{1, 2}},
		}})
	}))
	defer server.Close()

	client := NewOpenAIClientWithNetworkPolicy(server.URL, "test-key", time.Second, true)
	if _, err := client.Embed(t.Context(), "embedding-fast", "text"); err == nil {
		t.Fatal("expected dimensions error")
	}
}

func TestParseVectorText(t *testing.T) {
	vector, err := parseVectorText("[0.1, -0.2,3]")
	if err != nil {
		t.Fatal(err)
	}
	if len(vector) != 3 || vector[0] != float32(0.1) || vector[1] != float32(-0.2) || vector[2] != 3 {
		t.Fatalf("vector = %v", vector)
	}
}

// stubFallbackKeyProvider 测试用备选 key 提供者（可登记被拒）。
type stubFallbackKeyProvider struct {
	key      string
	rejected []string
}

func (s *stubFallbackKeyProvider) FallbackAnalysisKey() string { return s.key }

func (s *stubFallbackKeyProvider) MarkFallbackRejected(key string) {
	s.rejected = append(s.rejected, key)
}

// authStubServer 返回固定状态码的分析端点桩；seens 记录每次请求用的 Bearer key。
func authStubServer(t *testing.T, status int, seen *[]string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		*seen = append(*seen, key)
		if len(*seen) <= 1 && status != http.StatusOK {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":"denied"}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{
			map[string]any{"message": map[string]any{"content": "done"}},
		}})
	}))
}

// ★ 2026-12-01（211 会话摘要 401 事故轮）回退机制门与负控。
// 主 key 401 ⇒ 换备选重试成功 ⇒ 粘性切换（后续调用不再用主 key）。
func TestOpenAIClientFallbackOnPrimary401StickySwitch(t *testing.T) {
	var seen []string
	server := authStubServer(t, http.StatusUnauthorized, &seen)
	defer server.Close()

	fb := &stubFallbackKeyProvider{key: "db-key"}
	client := NewOpenAIClientWithNetworkPolicy(server.URL, "env-key", time.Second, true)
	client.SetFallbackKeyProvider(fb)

	for i := 0; i < 2; i++ {
		result, err := client.Complete(t.Context(), "summary-fast", "p")
		if err != nil || result != "done" {
			t.Fatalf("call %d: result = %q, err = %v", i, result, err)
		}
	}
	if len(seen) != 3 || seen[0] != "env-key" || seen[1] != "db-key" || seen[2] != "db-key" {
		t.Fatalf("key sequence = %v, want [env-key db-key db-key] (sticky switch)", seen)
	}
}

// 负控：主 key 正常 200 ⇒ 不回退（不是「见 401 处理器就切」）。
func TestOpenAIClientNoFallbackWhenPrimaryOK(t *testing.T) {
	var seen []string
	server := authStubServer(t, http.StatusOK, &seen)
	defer server.Close()

	fb := &stubFallbackKeyProvider{key: "db-key"}
	client := NewOpenAIClientWithNetworkPolicy(server.URL, "env-key", time.Second, true)
	client.SetFallbackKeyProvider(fb)

	if _, err := client.Complete(t.Context(), "summary-fast", "p"); err != nil {
		t.Fatalf("err = %v", err)
	}
	if len(seen) != 1 || seen[0] != "env-key" {
		t.Fatalf("key sequence = %v, want single env-key (no fallback)", seen)
	}
}

// 负控：5xx 不触发回退（那不是 key 的问题）。
func TestOpenAIClientNoFallbackOn5xx(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer server.Close()

	fb := &stubFallbackKeyProvider{key: "db-key"}
	client := NewOpenAIClientWithNetworkPolicy(server.URL, "env-key", time.Second, true)
	client.SetFallbackKeyProvider(fb)

	if _, err := client.Complete(t.Context(), "summary-fast", "p"); err == nil {
		t.Fatal("expected 502 error")
	}
	if len(fb.rejected) != 0 {
		t.Fatalf("fallback must not fire on 5xx; rejected = %v", fb.rejected)
	}
}

// 负控：无 provider / 无备选 key ⇒ 原样返回主错误（不 panic、不空转重试）。
func TestOpenAIClientNoProviderKeepsOriginalError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()

	client := NewOpenAIClientWithNetworkPolicy(server.URL, "env-key", time.Second, true)
	client.SetFallbackKeyProvider(nil) // 显式关闭
	if _, err := client.Complete(t.Context(), "summary-fast", "p"); err == nil {
		t.Fatal("expected 401 error")
	}
	client2 := NewOpenAIClientWithNetworkPolicy(server.URL, "env-key", time.Second, true)
	client2.SetFallbackKeyProvider(&stubFallbackKeyProvider{key: ""})
	if _, err := client2.Complete(t.Context(), "summary-fast", "p"); err == nil {
		t.Fatal("expected 401 error with empty fallback key")
	}
}

// 备选也被拒 ⇒ 回主 key 态 + 登记坏备选（防同一条坏 key 反复回退）。
func TestOpenAIClientFallbackRejectedUnsticks(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()

	fb := &stubFallbackKeyProvider{key: "bad-db-key"}
	client := NewOpenAIClientWithNetworkPolicy(server.URL, "env-key", time.Second, true)
	client.SetFallbackKeyProvider(fb)

	_, err := client.Complete(t.Context(), "summary-fast", "p")
	if err == nil || !strings.Contains(err.Error(), "primary and fallback") {
		t.Fatalf("err = %v, want combined primary+fallback error", err)
	}
	if len(fb.rejected) != 1 || fb.rejected[0] != "bad-db-key" {
		t.Fatalf("rejected = %v, want [bad-db-key]", fb.rejected)
	}
	if calls != 2 {
		t.Fatalf("calls = %d, want 2 (primary then fallback)", calls)
	}
}
