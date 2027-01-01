package memoraauto

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func silentLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError}))
}

func TestDefaultConfigBackendIsKxmemory(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.ResolvedBackend() != BackendKxmemory {
		t.Fatalf("backend = %q, want %q", cfg.ResolvedBackend(), BackendKxmemory)
	}
}

func TestNewMemoraV2ClientRequiresFields(t *testing.T) {
	_, err := NewMemoraV2Client(MemoraV2Config{}, time.Second)
	if err == nil {
		t.Fatal("expected error for empty config")
	}
	_, err = NewMemoraV2Client(MemoraV2Config{BaseURL: "http://x", JWTSecret: "s"}, time.Second)
	if err == nil || !strings.Contains(err.Error(), "project_id") {
		t.Fatalf("expected project_id error, got %v", err)
	}
}

func TestMemoraV2ClientIngestSession(t *testing.T) {
	var gotPath, gotAuth, gotProject, gotIdem string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		gotProject = r.Header.Get("X-Project-ID")
		gotIdem = r.Header.Get("Idempotency-Key")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{\"ok\":true,\"data\":{\"accepted\":1}}"))
	}))
	defer srv.Close()

	client, err := NewMemoraV2Client(MemoraV2Config{
		BaseURL:   srv.URL,
		JWTSecret: "test-secret",
		ProjectID: "proj-1",
		TenantID:  "tenant-a",
	}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.IngestSession(context.Background(), &SessionIngestRequest{
		SessionKey: "sess-1",
		TaskID:     "task-9",
		TenantID:   "tenant-a",
		Metadata:   map[string]interface{}{"request_count": 4},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !resp.Success {
		t.Fatalf("success=false: %+v", resp)
	}
	if gotPath != "/api/v2/memories/ingest" {
		t.Fatalf("path = %q", gotPath)
	}
	if !strings.HasPrefix(gotAuth, "Bearer ") {
		t.Fatalf("missing bearer auth: %q", gotAuth)
	}
	if gotProject != "proj-1" {
		t.Fatalf("X-Project-ID = %q", gotProject)
	}
	if !strings.Contains(gotIdem, "sess-1") {
		t.Fatalf("idempotency key = %q", gotIdem)
	}
	items, _ := gotBody["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("items = %#v", gotBody["items"])
	}
}

func TestBuildIngesterDisablesBadV2Config(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Backend = BackendMemoraV2
	ing := buildIngester(cfg, silentLogger())
	if _, ok := ing.(disabledIngester); !ok {
		t.Fatalf("want disabled ingester, got %T", ing)
	}
	if _, err := ing.IngestSession(context.Background(), &SessionIngestRequest{}); err == nil {
		t.Fatal("disabled ingester should reject ingest")
	}
}

func TestBuildIngesterSelectsV2(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Backend = BackendMemoraV2
	cfg.MemoraV2 = MemoraV2Config{
		BaseURL:   "http://127.0.0.1:9",
		JWTSecret: "secret",
		ProjectID: "p",
	}
	ing := buildIngester(cfg, silentLogger())
	if _, ok := ing.(*MemoraV2Client); !ok {
		t.Fatalf("want MemoraV2Client, got %T", ing)
	}
}

// TestMemoraV2ClientIngestSessionReservedMetadataNotOverridden pins P3-4:
// caller metadata must not override gateway-reserved metadata keys.
func TestMemoraV2ClientIngestSessionReservedMetadataNotOverridden(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"data":{"accepted":1}}`))
	}))
	defer srv.Close()
	client, err := NewMemoraV2Client(MemoraV2Config{
		BaseURL:   srv.URL,
		JWTSecret: "test-secret",
		ProjectID: "proj-1",
		TenantID:  "tenant-a",
	}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.IngestSession(context.Background(), &SessionIngestRequest{
		SessionKey: "sess-1",
		TaskID:     "task-9",
		TenantID:   "tenant-a",
		Metadata: map[string]interface{}{
			"tenant_id":     "evil",
			"session_key":   "evil",
			"task_id":       "evil",
			"source":        "evil",
			"kind":          "evil",
			"request_count": 4,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	items, _ := gotBody["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("items = %#v", gotBody["items"])
	}
	item, _ := items[0].(map[string]any)
	meta, _ := item["metadata"].(map[string]any)
	want := map[string]string{
		"tenant_id":   "tenant-a",
		"session_key": "sess-1",
		"task_id":     "task-9",
		"source":      "memoraauto",
		"kind":        "idle_trigger",
	}
	for k, v := range want {
		if meta[k] != v {
			t.Fatalf("reserved metadata[%s] = %v, want %q (full=%#v)", k, meta[k], v, meta)
		}
	}
	if meta["request_count"] == nil {
		t.Fatalf("caller metadata dropped: %#v", meta)
	}
}

type panicIngester struct{ started chan struct{} }

func (p *panicIngester) IngestSession(context.Context, *SessionIngestRequest) (*SessionIngestResponse, error) {
	close(p.started)
	panic("boom")
}

// TestStartIngestAsyncRecoversPanic pins P3-5: a panic inside the background
// ingest goroutine must be recovered (an escaping panic would crash this test
// process, which is exactly the production failure mode being prevented).
func TestStartIngestAsyncRecoversPanic(t *testing.T) {
	pi := &panicIngester{started: make(chan struct{})}
	h := &MemoraAutoHook{
		config:       DefaultConfig(),
		idleDetector: NewIdleDetector(time.Hour, 3),
		ingester:     pi,
		retryManager: NewRetryManager(1, time.Millisecond),
		logger:       silentLogger(),
	}
	h.startIngestAsync(&SessionStats{SessionKey: "sess-panic", TaskID: "t", TenantID: "tenant-a"})
	select {
	case <-pi.started:
	case <-time.After(2 * time.Second):
		t.Fatal("ingester was not invoked")
	}
	time.Sleep(50 * time.Millisecond)
}
