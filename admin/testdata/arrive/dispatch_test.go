package arrive_test

import (
	"context"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/admin"
	"github.com/kaixuan/llm-gateway-go/domains/credential"
	"github.com/kaixuan/llm-gateway-go/domains/dispatch"
	"github.com/kaixuan/llm-gateway-go/domains/hooks/observability/telemetry"
	"github.com/kaixuan/llm-gateway-go/domains/streaming"
	"github.com/kaixuan/llm-gateway-go/domains/streaming/executors"
	"github.com/kaixuan/llm-gateway-go/internal/liveactions"
	"github.com/kaixuan/llm-gateway-go/pool"
	"github.com/kaixuan/llm-gateway-go/provider"
)

type liveSink struct{ hub *admin.LiveStreamSSEHub }

func (s liveSink) PersistRequestLog(ctx context.Context, e *telemetry.RequestLogEntry) error {
	if !e.Success || e.ClientModel == nil || e.CredentialID == nil {
		return nil
	}
	model := *e.ClientModel
	card := s.hub.LiveRequestFromTelemetry(ctx, e.RequestID, time.Now(), e.TenantID,
		model, model, 0, model, "loopback", "success", e.Success, e.ErrorKind,
		e.LatencyMs, e.PromptTokens, e.CompletionTokens, nil, e.CostUSD, e.FailureStage,
		"browser", "web", "openai-completions", e)
	card.CredentialID = *e.CredentialID
	s.hub.Publish(card)
	return nil
}

func setupDispatch(t *testing.T, chat *streaming.ChatHandler, resolver *auditResolver, emitter *liveactions.Emitter, hub *admin.LiveStreamSSEHub) {
	entered, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	url := loopbackUpstream(t, entered, release)
	var workers sync.WaitGroup
	candidate := func(model, key string, id, tier int) provider.Candidate {
		one, wait := 1, 15000
		return provider.Candidate{ProviderID: 11, CredentialID: id, APIKey: key, BaseURL: url, DirectLocal: model != "external",
			Protocol: "openai-completions", CatalogCode: "openai", RawModel: model, StandardizedName: model, Tier: tier, Weight: 100,
			ConcurrencyMode: "concurrency", ConcurrencyLimit: &one, MaxQueueWaitMS: &wait,
			BillingMode: "token_plan", Routable: true, LifecycleStatus: "active", AvailabilityState: "ready", QuotaState: "ok", CircuitState: "closed"}
	}
	resolver.routes = map[string][]provider.Candidate{
		"local":    {candidate("local", "first", 101, 1), candidate("local", "backup", 102, 2)},
		"external": {candidate("external", "cloud", 201, 1)},
	}
	limiter := credential.NewLimiter()
	t.Cleanup(limiter.Stop)
	sticky := executors.NewStickyCache()
	t.Cleanup(sticky.Close)
	pools := pool.NewPoolManager(nil)
	t.Cleanup(pools.CloseAll)
	t.Cleanup(pools.Stop)
	exec := executors.NewExecutor(executors.NewRouter(sticky, limiter), credential.NewManager(),
		limiter, pools, nil, streaming.NewNormalizer().NormalizeChunk, nil, nil)
	exec.Provider = resolver
	exec.SetLiveActions(emitter)
	pipeline := exec.NewDispatchPipeline(nil)
	cfg := dispatch.DefaultConfig()
	cfg.RetryPerCredential = 0
	pipeline.Reload(cfg)
	pipeline.SetLiveActions(emitter)
	pipeline.Start()
	t.Cleanup(pipeline.Stop)
	exec.SetDispatchPipeline(pipeline)
	chat.SetExecutor(exec, resolver, nil)
	tc := telemetry.NewClient()
	tc.SetRequestLogSink(liveSink{hub})
	t.Cleanup(tc.Stop)
	chat.SetTelemetry(tc)
	// Occupy credential 101 until both the registry and the governor confirm contention.
	t.Cleanup(func() {
		unblock()
		workers.Wait()
		if snap := pipeline.LifecycleSnapshot(); snap.Completed != 3 || snap.Unfinished != 0 {
			t.Errorf("unfinished registry: %+v", snap)
		}
		if err := pipeline.ForEachCredSnapshot(func(s dispatch.GovernorSnapshot) error {
			if s.Used != 0 || s.QueueDepth != 0 {
				t.Errorf("slot not drained: %+v", s)
			}
			return nil
		}); err != nil {
			t.Error(err)
		}
	})
	workers.Add(2)
	go func() {
		defer workers.Done()
		select {
		case <-resolver.ready:
		case <-release:
			return
		}
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			_, creds := pipeline.Snapshot()
			for _, c := range creds {
				if c.Credential == 101 && c.Depth == 1 {
					var saturated bool
					if err := pipeline.ForEachCredSnapshot(func(s dispatch.GovernorSnapshot) error {
						if s.Limit == 1 && s.Used == 1 && s.QueueDepth == 1 {
							saturated = true
						}
						return nil
					}); err != nil {
						t.Error(err)
					}
					var waiting, busy bool
					for _, entry := range pipeline.LifecycleSnapshot().Entries {
						if entry.RequestID == "req-a" && entry.State == dispatch.LifecyclePending && entry.StartedAt == nil {
							waiting = true
						}
						if entry.RequestID == "holder" && entry.State == dispatch.LifecycleInFlight {
							busy = true
						}
					}
					if !saturated || !waiting || !busy {
						continue
					}
					t.Log("req-a pending on 101, holder in flight, used=1 limit=1 depth=1")
					unblock()
					return
				}
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Error("no queue")
		unblock()
	}()
	go func() {
		defer workers.Done()
		req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader("{}"))
		candidates := []provider.Candidate{candidate("hold", "first", 101, 1)}
		req = req.WithContext(provider.PinLocalInference(req.Context(), candidates))
		result, err := exec.Execute(&executors.ExecParams{
			W: httptest.NewRecorder(), R: req, RequestID: "holder", Model: "hold",
			ClientModel: "hold", ClientProtocol: "openai-completions",
			BodyBytes: []byte(`{"model":"hold","messages":[]}`), Candidates: candidates, Policy: provider.DefaultPolicy(),
		})
		if err != nil {
			t.Errorf("holder: %v", err)
		}
		if result != nil && result.Response != nil {
			result.Response.Body.Close()
		}
	}()
	select {
	case <-entered:
	case <-time.After(8 * time.Second):
		t.Fatal("holder missing")
	}
}
