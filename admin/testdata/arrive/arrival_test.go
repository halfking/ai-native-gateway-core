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
	lock  sync.Mutex
	seen  map[string]bool
	ready chan struct{}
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
	candidate := provider.Candidate{ProviderID: 1, DirectLocal: true, BaseURL: "http://127.0.0.1:1", RawModel: model}
	if model != "local" {
		candidate = provider.Candidate{ProviderID: 2, BaseURL: "https://external.invalid", RawModel: model}
	}
	return []provider.Candidate{candidate}, provider.DefaultPolicy(), nil
}

func TestConcurrentArrivalRendering(t *testing.T) {
	dist := os.Getenv("ARRIVE_DIST")
	if !filepath.IsAbs(dist) {
		t.Fatal("build the test page first and set ARRIVE_DIST")
	}
	if _, err := os.Stat(filepath.Join(dist, "index.html")); err != nil {
		t.Fatal(err)
	}
	client := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
	defer client.Close()
	emitter := liveactions.NewEmitter(client, 32)
	defer emitter.Close()
	hub := admin.NewLiveStreamSSEHub(nil, admin.LiveStreamConfig{RedisClient: client, ActionPollInterval: 50 * time.Millisecond})
	go hub.Run()
	defer hub.Stop()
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
	mux := http.NewServeMux()
	mux.HandleFunc("/api/admin/live-stream", func(writer http.ResponseWriter, req *http.Request) {
		hub.HandleLiveStream(writer, admin.SetAuthContext(req, &admin.AuthContext{Role: "super_admin"}))
	})
	mux.Handle("/v1/chat/completions", chat)
	mux.Handle("/", http.FileServer(http.Dir(dist)))
	server := httptest.NewServer(mux)
	defer server.Close()
	defer server.CloseClientConnections()
	cmd := exec.Command("bash", "browser.sh", server.URL, t.TempDir())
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
	if emitter.DroppedTotal() != 0 || emitter.RedisFailuresTotal() != 0 {
		t.Fatal("event delivery error")
	}
}
