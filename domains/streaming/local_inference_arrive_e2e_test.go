// Package streaming tests the complete HTTP→SSE pipeline for local inference arrive events.
// This test validates the end-to-end flow from HTTP request to Redis event storage,
// covering small requests, large requests, mixed pools, and Bank profile scenarios.
package streaming

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/kaixuan/llm-gateway-go/internal/inferencepath"
	"github.com/kaixuan/llm-gateway-go/internal/largebody"
	"github.com/kaixuan/llm-gateway-go/internal/liveactions"
	"github.com/kaixuan/llm-gateway-go/provider"
	seckernel "github.com/kaixuan/llm-gateway-go/security/kernel"
	"github.com/redis/go-redis/v9"
)

// TestArriveEventLocalInferenceE2E verifies the complete HTTP→arrive event pipeline.
// This is the MISSING integration test identified in the code review.
func TestArriveEventLocalInferenceE2E(t *testing.T) {
	liveactions.ResetSeqForTest()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	emitter := liveactions.NewEmitter(rdb, 100)
	t.Cleanup(func() { emitter.Close() })

	store, err := largebody.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	localModel := provider.Candidate{
		ProviderID:  1,
		DirectLocal: true,
		BaseURL:     "http://localhost:11434",
		RawModel:    "llama3",
	}
	cloudModel := provider.Candidate{
		ProviderID:  2,
		DirectLocal: false,
		BaseURL:     "https://api.openai.com",
		RawModel:    "gpt-4",
	}

	scenarios := []struct {
		name          string
		body          string
		pool          []provider.Candidate
		useLargeBody  bool
		bankProfile   bool
		wantLocalFlag bool
		description   string
	}{
		{
			name:          "small_local_only",
			body:          `{"model":"llama3","messages":[{"role":"user","content":"hi"}]}`,
			pool:          []provider.Candidate{localModel},
			wantLocalFlag: true,
			description:   "Small request with local-only pool should Pin and mark arrive event",
		},
		{
			name:          "small_cloud_only",
			body:          `{"model":"gpt-4","messages":[{"role":"user","content":"hi"}]}`,
			pool:          []provider.Candidate{cloudModel},
			wantLocalFlag: false,
			description:   "Small request with cloud-only pool should NOT Pin",
		},
		{
			name:          "small_mixed_pool",
			body:          `{"model":"llama3","messages":[{"role":"user","content":"hi"}]}`,
			pool:          []provider.Candidate{localModel, cloudModel},
			wantLocalFlag: false,
			description:   "Mixed pool: AllLocalInference=false, should NOT Pin (design limit)",
		},
		{
			name:          "large_local_only",
			body:          makeLargeRequestBody("llama3"),
			pool:          []provider.Candidate{localModel},
			useLargeBody:  true,
			wantLocalFlag: true,
			description:   "Large request via LargeIngress should Pin and mark arrive event",
		},
		{
			name:          "bank_profile_local",
			body:          `{"model":"llama3","messages":[{"role":"user","content":"hi"}]}`,
			pool:          []provider.Candidate{localModel},
			bankProfile:   true,
			wantLocalFlag: false,
			description:   "Bank profile exemption: should NOT Pin even for local model",
		},
	}

	for _, tc := range scenarios {
		t.Run(tc.name, func(t *testing.T) {
			mr.FlushAll()
			liveactions.ResetSeqForTest()

			// Setup handler with mocked provider
			h := NewChatHandler(nil, nil, nil, nil, nil, nil)
			h.SetExecutor(nil, testProviderResolver{candidates: tc.pool}, nil)
			h.SetLiveActions(emitter)

			r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(tc.body))
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("X-Request-Id", "test-"+tc.name)

			if tc.bankProfile {
				r = r.WithContext(seckernel.WithRequestSnapshot(r.Context(),
					&seckernel.RequestSnapshot{Profile: seckernel.ProfileBank}))
			}

			w := httptest.NewRecorder()

			if tc.useLargeBody {
				// Route through LargeIngress middleware.
				//
				// ★ ContextBytes 留空 ⇒ 走生产同款默认值（5 MiB）★
				// （NewLargeIngress 里 cfg.ContextBytes<=0 时置 5<<20）。
				// ★ 原先这里写死 16384（16 KiB）★ ⇒ 生产语义完全对不上：
				// 16 KiB 预算下，连一条 512 KiB 的历史消息都裁不动 ⇒
				// 缩减必然失败 ⇒ ingress 回 422 ⇒ 用例红在「no events in
				// Redis」，测的根本不是本地推理标记，而是预算配置。
				ingress := NewLargeIngress(h, store, LargeIngressConfig{})
				next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					// Verify context state before serveHTTPInner
					gotLocal := inferencepath.Local(r.Context())
					if gotLocal != tc.wantLocalFlag {
						t.Errorf("context local=%v, want %v (before serveHTTPInner)", gotLocal, tc.wantLocalFlag)
					}
					h.serveHTTPInner(w, r)
				})
				ingress.Wrap(next).ServeHTTP(w, r)
			} else {
				// Normal path: ServeHTTP → serveModelInput → serveHTTPInner
				h.ServeHTTP(w, r)
			}

			// Wait for async event to be written to Redis
			waitForRedisEvent(t, rdb, 500*time.Millisecond)

			// Read and verify arrive event from Redis
			events, err := rdb.LRange(context.Background(), liveactions.RedisKey, 0, -1).Result()
			if err != nil {
				t.Fatalf("failed to read events from Redis: %v", err)
			}

			arriveEvent := findArriveEvent(t, events)
			if arriveEvent == nil {
				t.Fatalf("arrive event not found in Redis (got %d events)", len(events))
			}

			// Verify local_inference flag
			gotLocalFlag := arriveEvent.Detail["local_inference"] == "true"
			if gotLocalFlag != tc.wantLocalFlag {
				t.Errorf("arrive event local_inference=%v, want %v\n"+
					"  Description: %s\n"+
					"  Detail: %+v",
					gotLocalFlag, tc.wantLocalFlag, tc.description, arriveEvent.Detail)
			}

			// Log success
			t.Logf("✓ %s: local_inference=%v (expected=%v) - %s",
				tc.name, gotLocalFlag, tc.wantLocalFlag, tc.description)
		})
	}
}

// TestArriveEventClientHeaderCannotForgePinStatus verifies security boundary:
// client-supplied headers must not influence the local_inference flag.
func TestArriveEventClientHeaderCannotForgePinStatus(t *testing.T) {
	liveactions.ResetSeqForTest()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	emitter := liveactions.NewEmitter(rdb, 100)
	t.Cleanup(func() { emitter.Close() })

	cloudModel := provider.Candidate{
		ProviderID:  2,
		DirectLocal: false,
		BaseURL:     "https://api.openai.com",
		RawModel:    "gpt-4",
	}

	h := NewChatHandler(nil, nil, nil, nil, nil, nil)
	h.SetExecutor(nil, testProviderResolver{candidates: []provider.Candidate{cloudModel}}, nil)
	h.SetLiveActions(emitter)

	body := `{"model":"gpt-4","messages":[{"role":"user","content":"hi"}]}`
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Request-Id", "test-forge")
	// Attempt to forge local inference via header
	r.Header.Set("X-Local-Inference", "true")
	r.Header.Set("X-Inference-Path", "local")

	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)

	waitForRedisEvent(t, rdb, 500*time.Millisecond)

	events, err := rdb.LRange(context.Background(), liveactions.RedisKey, 0, -1).Result()
	if err != nil {
		t.Fatalf("failed to read events: %v", err)
	}

	arriveEvent := findArriveEvent(t, events)
	if arriveEvent == nil {
		t.Fatal("arrive event not found")
	}

	// Must NOT have local_inference flag (cloud model, forged headers ignored)
	if arriveEvent.Detail["local_inference"] == "true" {
		t.Errorf("SECURITY ISSUE: client header forged local_inference flag\n"+
			"  Headers sent: X-Local-Inference=true, X-Inference-Path=local\n"+
			"  arrive event Detail: %+v", arriveEvent.Detail)
	}

	t.Log("✓ Client header forgery blocked: local_inference flag not set")
}

// TestArriveEventConcurrentRequestsIsolation verifies that concurrent requests
// with different inference paths do not pollute each other's context.
func TestArriveEventConcurrentRequestsIsolation(t *testing.T) {
	liveactions.ResetSeqForTest()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	emitter := liveactions.NewEmitter(rdb, 100)
	t.Cleanup(func() { emitter.Close() })

	localModel := provider.Candidate{
		ProviderID:  1,
		DirectLocal: true,
		BaseURL:     "http://localhost:11434",
		RawModel:    "llama3",
	}
	cloudModel := provider.Candidate{
		ProviderID:  2,
		DirectLocal: false,
		BaseURL:     "https://api.openai.com",
		RawModel:    "gpt-4",
	}

	// Send 10 local and 10 cloud requests concurrently.
	//
	// ★ 每个 goroutine 必须用自己的 ChatHandler ★：SetExecutor 会写 handler
	// 的 provider 字段 ⇒ 共用同一个 handler 时，20 个 goroutine 并发写同一个
	// 字段 ⇒ 数据竞争 ⇒ local/cloud 的候选池互相串台 ⇒ arrive 事件的
	// local_inference 标记随机错位（本用例最初就是这样红的：`-race` 直接报
	// `SetExecutor` 的 DATA RACE）。⇒ 改成每 goroutine 一个 handler，
	// 只有 emitter 是共享的（Emitter 内部用 sync.Map/atomic ⇒ 线程安全）。
	done := make(chan string, 20)
	for i := 0; i < 10; i++ {
		// Local request
		go func(id string) {
			h := NewChatHandler(nil, nil, nil, nil, nil, nil)
			h.SetLiveActions(emitter)
			h.SetExecutor(nil, testProviderResolver{candidates: []provider.Candidate{localModel}}, nil)
			body := `{"model":"llama3","messages":[{"role":"user","content":"hi"}]}`
			r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
			r.Header.Set("X-Request-Id", id)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			done <- id
		}("local-" + string(rune('a'+i)))

		// Cloud request
		go func(id string) {
			h := NewChatHandler(nil, nil, nil, nil, nil, nil)
			h.SetLiveActions(emitter)
			h.SetExecutor(nil, testProviderResolver{candidates: []provider.Candidate{cloudModel}}, nil)
			body := `{"model":"gpt-4","messages":[{"role":"user","content":"hi"}]}`
			r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
			r.Header.Set("X-Request-Id", id)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			done <- id
		}("cloud-" + string(rune('a'+i)))
	}

	// Wait for all requests to complete
	for i := 0; i < 20; i++ {
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("timeout waiting for concurrent requests")
		}
	}

	// Wait for events to be written
	time.Sleep(500 * time.Millisecond)

	events, err := rdb.LRange(context.Background(), liveactions.RedisKey, 0, -1).Result()
	if err != nil {
		t.Fatalf("failed to read events: %v", err)
	}

	// Verify each arrive event has correct local_inference flag
	localCount, cloudCount := 0, 0
	for _, evStr := range events {
		var ev liveactions.ActionEvent
		if err := json.Unmarshal([]byte(evStr), &ev); err != nil {
			continue
		}
		if ev.Action != liveactions.ActionArrive {
			continue
		}

		hasLocalFlag := ev.Detail["local_inference"] == "true"
		isLocalReq := strings.HasPrefix(ev.RequestID, "local-")
		isCloudReq := strings.HasPrefix(ev.RequestID, "cloud-")

		if isLocalReq {
			localCount++
			if !hasLocalFlag {
				t.Errorf("local request %s missing local_inference flag", ev.RequestID)
			}
		} else if isCloudReq {
			cloudCount++
			if hasLocalFlag {
				t.Errorf("cloud request %s has unexpected local_inference flag", ev.RequestID)
			}
		}
	}

	if localCount != 10 || cloudCount != 10 {
		t.Errorf("expected 10 local + 10 cloud arrive events, got %d local + %d cloud",
			localCount, cloudCount)
	}

	t.Logf("✓ Concurrent isolation verified: %d local (flagged) + %d cloud (unflagged)",
		localCount, cloudCount)
}

// --- Helper functions ---

// testProviderResolver implements the minimal providerResolver interface for testing.
type testProviderResolver struct {
	candidates []provider.Candidate
}

func (r testProviderResolver) Enabled() bool                           { return true }
func (r testProviderResolver) ModelKnown(context.Context, string) bool { return true }
func (r testProviderResolver) ModelModalityMismatch(context.Context, string, string, string, string) (*provider.ModalityMismatch, error) {
	return nil, nil
}
func (r testProviderResolver) GetCandidates(context.Context, string, string, string) ([]provider.Candidate, *provider.Policy, error) {
	return r.candidates, provider.DefaultPolicy(), nil
}
func (r testProviderResolver) GetCandidatesByModality(ctx context.Context, model, profile, tenant, _ string) ([]provider.Candidate, *provider.Policy, error) {
	return r.GetCandidates(ctx, model, profile, tenant)
}

// makeLargeRequestBody creates a request body exceeding maxBodySize (10MB).
//
// ★ 体形必须是「多条历史消息 ＋ 一条小的最新任务」★，不是「一条超大消息」★：
// ingress 的缩减层（sessioncontext.Reduce）只裁**历史**，**受保护部分**
// （system prompt ＋ 最新用户任务 ＋ 其活跃工具链）必须整体留在预算内 ⇒
// 若把 11MB 全塞进**一条**用户消息，那条消息就是「最新用户任务」＝受保护 ⇒
// 无论预算设多大都装不下 ⇒ ingress 按合同回 422
// （single_message_too_large / context_budget_exceeded）⇒ 请求**根本到不了**
// handler ⇒ 自然也没有 arrive 事件可断言（实测：老体形下本用例红在
// 「no events in Redis」）。
//
// ⇒ 改成 24 条 512KiB 历史消息 ＋ 1 条小的最新任务：总量 ~12.5MB（照样
// 走 LargeIngress 归档路径），但受保护部分很小 ⇒ 缩减成功 ⇒ 请求到达
// handler ⇒ arrive 事件照常发射 ⇒ 本用例断言的是它真正要断言的东西
// （本地推理经大请求路径后 arrive 事件仍带 local_inference 标记）。
func makeLargeRequestBody(model string) string {
	msgs := make([]string, 0, 25)
	for i := 0; i < 24; i++ {
		msgs = append(msgs, `{"role":"user","content":"`+strings.Repeat("x", 512*1024)+`"}`)
	}
	msgs = append(msgs, `{"role":"user","content":"latest task"}`)
	return `{"model":"` + model + `","messages":[` + strings.Join(msgs, ",") + `]}`
}

// waitForRedisEvent waits for at least one event to appear in Redis.
func waitForRedisEvent(t *testing.T, rdb *redis.Client, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		n, err := rdb.LLen(context.Background(), liveactions.RedisKey).Result()
		if err == nil && n > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Logf("warning: no events in Redis after %v", timeout)
}

// findArriveEvent extracts the first ActionArrive event from Redis event list.
func findArriveEvent(t *testing.T, events []string) *liveactions.ActionEvent {
	t.Helper()
	for _, evStr := range events {
		var ev liveactions.ActionEvent
		if err := json.Unmarshal([]byte(evStr), &ev); err != nil {
			t.Logf("warning: failed to unmarshal event: %v", err)
			continue
		}
		if ev.Action == liveactions.ActionArrive {
			return &ev
		}
	}
	return nil
}
