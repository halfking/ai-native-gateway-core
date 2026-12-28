package admin

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/kaixuan/llm-gateway-go/domains/streaming"
	"github.com/kaixuan/llm-gateway-go/internal/largebody"
	"github.com/kaixuan/llm-gateway-go/internal/liveactions"
	"github.com/kaixuan/llm-gateway-go/provider"
	"github.com/kaixuan/llm-gateway-go/security/kernel"
	"github.com/redis/go-redis/v9"
)

type arrivePool []provider.Candidate

func (arrivePool) Enabled() bool                           { return true }
func (arrivePool) ModelKnown(context.Context, string) bool { return true }
func (arrivePool) ModelModalityMismatch(context.Context, string, string, string, string) (*provider.ModalityMismatch, error) {
	return nil, nil
}
func (pool arrivePool) GetCandidates(context.Context, string, string, string) ([]provider.Candidate, *provider.Policy, error) {
	return pool, provider.DefaultPolicy(), nil
}
func (pool arrivePool) GetCandidatesByModality(ctx context.Context, model, profile, tenant, _ string) ([]provider.Candidate, *provider.Policy, error) {
	return pool.GetCandidates(ctx, model, profile, tenant)
}

func TestLiveArriveHTTPToSSE(t *testing.T) {
	local := provider.Candidate{ProviderID: 1, DirectLocal: true, BaseURL: "http://127.0.0.1:1", RawModel: "m"}
	external := provider.Candidate{ProviderID: 2, BaseURL: "https://external.invalid", RawModel: "m"}
	for _, test := range []struct {
		name                string
		pool                arrivePool
		large, bank, bypass bool
	}{
		{"local", arrivePool{local}, false, false, true},
		{"external", arrivePool{external}, false, false, false},
		{"mixed", arrivePool{local, external}, false, false, false},
		{"large_local", arrivePool{local}, true, false, true},
		{"large_mixed", arrivePool{external, local}, true, false, false},
		{"bank", arrivePool{local}, false, true, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
			defer client.Close()
			emitter := liveactions.NewEmitter(client, 32)
			defer emitter.Close()
			hub := NewLiveStreamSSEHub(nil, LiveStreamConfig{RedisClient: client, ActionPollInterval: 25 * time.Millisecond})
			go hub.Run()
			defer hub.Stop()

			store, err := largebody.NewStore(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			chat := streaming.NewChatHandler(nil, nil, nil, nil, nil, nil)
			chat.SetExecutor(nil, test.pool, nil)
			chat.SetLiveActions(emitter)
			chat.SetSanitizeInputMiddleware(func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
					writer.Header().Set("X-Test-Sanitizer", "called")
					next.ServeHTTP(writer, request)
				})
			})
			var ingress http.Handler = chat
			history := ""
			if test.large {
				ingress = streaming.NewLargeIngress(chat, store, streaming.LargeIngressConfig{ContextBytes: 16384}).Wrap(chat)
				history = strings.Repeat(`{"role":"user","content":"old request"},{"role":"assistant","content":"old answer"},`, 4000)
			}
			mux := http.NewServeMux()
			mux.HandleFunc("/api/admin/live-stream", func(writer http.ResponseWriter, request *http.Request) {
				hub.HandleLiveStream(writer, SetAuthContext(request, &AuthContext{Role: "super_admin"}))
			})
			mux.HandleFunc("/v1/chat/completions", func(writer http.ResponseWriter, request *http.Request) {
				if test.bank {
					request = request.WithContext(kernel.WithRequestSnapshot(request.Context(), &kernel.RequestSnapshot{Profile: kernel.ProfileBank}))
				}
				ingress.ServeHTTP(writer, request)
			})
			server := httptest.NewServer(mux)
			defer server.Close()
			httpClient := server.Client()
			httpClient.Timeout = 10 * time.Second
			stream, err := httpClient.Get(server.URL + "/api/admin/live-stream")
			if err != nil {
				t.Fatal(err)
			}
			defer stream.Body.Close()
			if stream.StatusCode != 200 || !strings.HasPrefix(stream.Header.Get("Content-Type"), "text/event-stream") {
				t.Fatalf("SSE response %s %v", stream.Status, stream.Header)
			}
			id := "arrive-" + test.name
			body := `{"messages":[` + history + `{"role":"user","content":"private-sentinel"}],"model":"m"}`
			post, err := http.NewRequest(http.MethodPost, server.URL+"/v1/chat/completions", strings.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			post.Header.Set("Content-Type", "application/json")
			post.Header.Set("X-Request-Id", id)
			post.Header.Set("X-Local-Inference", "true")
			response, err := httpClient.Do(post)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			data, err := io.ReadAll(response.Body)
			if err != nil || response.StatusCode != 503 || !strings.Contains(string(data), "executor_unavailable") {
				t.Fatalf("expected disabled executor, got %s %s %v", response.Status, data, err)
			}
			if test.large && response.Header.Get("X-Gw-Archive-Id") == "" {
				t.Fatal("missing archive")
			}
			if called := response.Header.Get("X-Test-Sanitizer") == "called"; called == test.bypass {
				t.Fatalf("sanitizer called=%v", called)
			}
			checkArriveFrame(t, stream.Body, id, test.bypass)
		})
	}
}

func checkArriveFrame(t *testing.T, stream io.Reader, id string, bypass bool) {
	t.Helper()
	scanner := bufio.NewScanner(stream)
	scanner.Buffer(make([]byte, 4096), 2<<20)
	for scanner.Scan() {
		data, ok := strings.CutPrefix(scanner.Text(), "data:")
		if !ok {
			continue
		}
		var frame struct {
			Type   string
			Action json.RawMessage
		}
		if err := json.Unmarshal([]byte(data), &frame); err != nil {
			t.Fatal(err)
		}
		if frame.Type != "request_lifecycle" {
			continue
		}
		if strings.Contains(data, "private-sentinel") {
			t.Fatal("prompt in lifecycle frame")
		}
		raw := frame.Action
		if len(raw) > 0 && raw[0] == '{' {
			raw = []byte(fmt.Sprintf("[%s]", raw))
		}
		var actions []map[string]any
		if err := json.Unmarshal(raw, &actions); err != nil {
			t.Fatal(err)
		}
		for _, action := range actions {
			if action["request_id"] != id || action["action"] != "arrive" {
				continue
			}
			flag, present := action["local_inference"]
			if present != bypass || (present && flag != "true") || action["method"] != "POST" {
				t.Fatalf("unexpected arrival %v", action)
			}
			return
		}
	}
	t.Fatalf("missing arrive for %s: %v", id, scanner.Err())
}
