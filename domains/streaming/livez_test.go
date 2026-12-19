package streaming

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

type failingPinger struct{}

func (failingPinger) Ping(context.Context) error { return errors.New("down") }

type okPinger struct{}

func (okPinger) Ping(context.Context) error { return nil }

func TestLivezReadyzHealthzSeparation(t *testing.T) {
	// Even when DB and Redis are both failing, /livez MUST return 200 alive,
	// while /readyz MUST return 503 not_ready, and /healthz stays 200 with ready=false.
	h := NewHealthHandler(nil, nil, nil, failingPinger{}, failingPinger{})

	recLive := httptest.NewRecorder()
	h.ServeHTTP(recLive, httptest.NewRequest(http.MethodGet, "/livez", nil))
	if recLive.Code != http.StatusOK {
		t.Fatalf("GET /livez = %d, want 200", recLive.Code)
	}
	var liveBody map[string]any
	if err := json.Unmarshal(recLive.Body.Bytes(), &liveBody); err != nil {
		t.Fatalf("decode /livez: %v", err)
	}
	if liveBody["status"] != "alive" {
		t.Fatalf("GET /livez status = %v, want alive", liveBody["status"])
	}

	recReady := httptest.NewRecorder()
	h.ServeHTTP(recReady, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if recReady.Code != http.StatusServiceUnavailable {
		t.Fatalf("GET /readyz (deps down) = %d, want 503", recReady.Code)
	}

	recHealth := httptest.NewRecorder()
	h.ServeHTTP(recHealth, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if recHealth.Code != http.StatusOK {
		t.Fatalf("GET /healthz (deps down) = %d, want 200", recHealth.Code)
	}

	// When DB and Redis are healthy, /readyz returns 200 ready
	hOK := NewHealthHandler(nil, nil, nil, okPinger{}, okPinger{})
	recReadyOK := httptest.NewRecorder()
	hOK.ServeHTTP(recReadyOK, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if recReadyOK.Code != http.StatusOK {
		t.Fatalf("GET /readyz (deps ok) = %d, want 200", recReadyOK.Code)
	}
}
