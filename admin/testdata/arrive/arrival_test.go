package arrive_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/kaixuan/llm-gateway-go/admin"
	"github.com/kaixuan/llm-gateway-go/domains/streaming"
	"github.com/kaixuan/llm-gateway-go/internal/liveactions"
	"github.com/kaixuan/llm-gateway-go/provider"
	"github.com/redis/go-redis/v9"
)

type auditResolver struct {
	routes map[string][]provider.Candidate
	lock   sync.Mutex
	seen   map[string]bool
	ready  chan struct{}
}

func (*auditResolver) Enabled() bool                           { return true }
func (*auditResolver) ModelKnown(context.Context, string) bool { return true }
func (*auditResolver) ModelModalityMismatch(context.Context, string, string, string, string) (*provider.ModalityMismatch, error) {
	return nil, nil
}
func (pool *auditResolver) GetCandidates(ctx context.Context, model, profile, tenant string) ([]provider.Candidate, *provider.Policy, error) {
	return pool.GetCandidatesByModality(ctx, model, profile, tenant, "")
}
func (pool *auditResolver) GetCandidatesByModality(ctx context.Context, model, profile, tenant, modality string) ([]provider.Candidate, *provider.Policy, error) {
	pool.lock.Lock()
	if !pool.seen[model] {
		pool.seen[model] = true
		if pool.seen["local"] && pool.seen["external"] {
			close(pool.ready)
		}
	}
	pool.lock.Unlock()
	select {
	case <-pool.ready:
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	case <-time.After(8 * time.Second):
		return nil, nil, fmt.Errorf("no overlap")
	}
	if pool.routes != nil {
		return append([]provider.Candidate(nil), pool.routes[model]...), &provider.Policy{TierFallbackMax: 4}, nil
	}
	candidate := provider.Candidate{ProviderID: 1, DirectLocal: true, BaseURL: "http://127.0.0.1:1", RawModel: model}
	if model != "local" {
		candidate = provider.Candidate{ProviderID: 2, BaseURL: "https://external.invalid", RawModel: model}
	}
	return []provider.Candidate{candidate}, provider.DefaultPolicy(), nil
}

func TestConcurrentArrivalRendering(t *testing.T) {
	runArrival(t, "ARRIVE_DIST", "")
}

func TestLivePageReplay(t *testing.T) {
	runArrival(t, "LIVE_DIST", "/live")
}

func TestLiveDispatchReplay(t *testing.T) {
	runArrival(t, "LIVE_DIST", "/live?dispatch=1")
}

func runArrival(t *testing.T, key, path string) {
	t.Helper()
	dist := os.Getenv(key)
	if !filepath.IsAbs(dist) {
		t.Fatal("build the test page first and set " + key)
	}
	if _, err := os.Stat(filepath.Join(dist, "index.html")); err != nil {
		t.Fatal(err)
	}
	client := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
	t.Cleanup(func() { _ = client.Close() })
	// These serial browser cases reuse fixed IDs, including ingress-only requests.
	liveactions.ResetSeqForTest()
	emitter := liveactions.NewEmitter(client, 32)
	t.Cleanup(func() {
		emitter.Close()
		if emitter.DroppedTotal() != 0 || emitter.RedisFailuresTotal() != 0 {
			t.Error("event delivery error")
		}
	})
	hub := admin.NewLiveStreamSSEHub(nil, admin.LiveStreamConfig{RedisClient: client, ActionPollInterval: 50 * time.Millisecond})
	go hub.Run()
	t.Cleanup(hub.Stop)
	chat := streaming.NewChatHandler(nil, nil, nil, nil, nil, nil)
	pool := &auditResolver{seen: map[string]bool{}, ready: make(chan struct{})}
	chat.SetExecutor(nil, pool, nil)
	chat.SetLiveActions(emitter)
	chat.SetSanitizeInputMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(writer http.ResponseWriter, req *http.Request) {
			writer.Header().Set("X-Test-Sanitizer", "called")
			next.ServeHTTP(writer, req)
		})
	})
	dispatching := path == "/live?dispatch=1"
	if dispatching {
		setupDispatch(t, chat, pool, emitter, hub)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/admin/live-stream", func(writer http.ResponseWriter, req *http.Request) {
		hub.HandleLiveStream(writer, admin.SetAuthContext(req, &admin.AuthContext{Role: "super_admin"}))
	})
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		chat.ServeHTTP(w, r)
		if path == "" || dispatching {
			return
		}
		// Supply the telemetry card only. The handler emits the real arrival independently.
		id := r.Header.Get("X-Request-Id")
		model := map[string]string{"req-a": "local", "req-b": "external"}[id]
		hub.Publish(admin.LiveRequest{Type: "request", RequestID: id, Model: model, CanonicalName: model,
			Ts: time.Now().UTC().Format(time.RFC3339Nano), TenantID: "default", ClientProfile: "browser",
			ProviderCode: "loopback", Status: "failure"})
	})
	mux.HandleFunc("/live", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, filepath.Join(dist, "index.html"))
	})
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/system/bootstrap/status" {
			fmt.Fprint(w, `{"activated":true}`)
			return
		}
		if r.URL.Path == "/api/auth/me" {
			fmt.Fprint(w, `{"user":{"id":1,"username":"fixture","role":"super_admin"}}`)
			return
		}
		fmt.Fprint(w, `{}`)
	})
	mux.Handle("/", http.FileServer(http.Dir(dist)))
	server := httptest.NewServer(mux)
	defer server.Close()
	defer server.CloseClientConnections()
	cmd := exec.Command("bash", "browser.sh", server.URL+path, t.TempDir())
	output, err := cmd.CombinedOutput()
	t.Log(string(output))
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-pool.ready:
	default:
		t.Fatal("missing concurrent overlap")
	}
}
