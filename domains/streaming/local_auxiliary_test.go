package streaming

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/kaixuan/llm-gateway-go/domains/streaming/executors"
	"github.com/kaixuan/llm-gateway-go/provider"
	seckernel "github.com/kaixuan/llm-gateway-go/security/kernel"
	"github.com/kaixuan/llm-gateway-go/security/sanitize"
	"github.com/kaixuan/llm-gateway-go/upstream"
)

func TestLocalEmbeddingExhaustionOmitsUpstreamEcho(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "test-private-echo", http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	c := provider.Candidate{ProviderID: 1, CredentialID: 1, DirectLocal: true, Routable: true,
		APIKey: "fixture", RawModel: "m", BaseURL: srv.URL}
	client := upstream.NewWithRetries(0)
	defer client.Stop()
	h := NewEmbeddingsHandler(&fakeAudioResolver{candidates: []provider.Candidate{c}}, client)
	db := &fakeCandidateFailureDB{}
	h.SetFailureLogger(executors.NewCandidateFailureWriter(db))
	r := httptest.NewRequest("POST", "/v1/embeddings", strings.NewReader(`{"model":"m","input":"test-private-echo"}`))
	w := httptest.NewRecorder()
	logs, restore := captureLogs(t)
	defer restore()
	h.ServeHTTP(w, r)
	rows := db.candidateRows()
	if evidence, err := json.Marshal(rows); err != nil || len(rows) != 1 || strings.Contains(string(evidence), "test-private-echo") {
		t.Error("expected one embedding failure without upstream text")
	}
	if w.Code < 400 || !strings.Contains(logs.String(), "embedding candidates exhausted") || strings.Contains(logs.String(), "test-private-echo") {
		t.Error("expected an exhaustion diagnostic without upstream text")
	}
}

func TestEmbeddingUsesOnlyAttemptedPool(t *testing.T) {
	const raw = "13800138000"
	seen := make(chan string, 12)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		seen <- string(body)
		if r.Header.Get("Authorization") == "Bearer retry" {
			http.Error(w, "retry", http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, `{"data":[{"embedding":[1]}]}`)
	}))
	defer srv.Close()
	local := provider.Candidate{ProviderID: 1, CredentialID: 1, DirectLocal: true, Routable: true,
		APIKey: "local", RawModel: "m", BaseURL: srv.URL}
	cloud := provider.Candidate{ProviderID: 2, CredentialID: 2, APIKey: "cloud", RawModel: "m", BaseURL: srv.URL}
	client := upstream.NewWithRetries(0)
	defer client.Stop()
	for _, tc := range []struct {
		name   string
		modify func(*provider.Candidate)
		retry  bool
	}{
		{"unavailable", func(*provider.Candidate) {}, false},
		{"no key", func(c *provider.Candidate) { c.Routable = true; c.APIKey = "" }, false},
		{"unsupported protocol", func(c *provider.Candidate) { c.Routable = true; c.Protocol = "anthropic-messages" }, false},
		{"half open", func(c *provider.Candidate) { c.HalfOpen = true }, true},
		{"available", func(c *provider.Candidate) { c.Routable = true }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := []provider.Candidate{local, cloud}
			tc.modify(&pool[1])
			attempts := 1
			if tc.retry {
				pool[0].APIKey = "retry"
				attempts++
			}
			h := NewEmbeddingsHandler(&fakeAudioResolver{candidates: pool}, client)
			r := httptest.NewRequest("POST", "/v1/embeddings", strings.NewReader(`{"Model":"stale:cloud","model":"m","input":"call 13800138000","Input":"shadow 13800138000"}`))
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != 200 || len(seen) != attempts || pool[1].ProviderID != 2 {
				t.Fatalf("status=%d attempts=%d", w.Code, len(seen))
			}
			for i := range attempts {
				body := <-seen
				if strings.Contains(body, raw) == tc.retry || !strings.Contains(body, "call") ||
					strings.Contains(body, "shadow") || strings.Contains(body, "stale:cloud") {
					t.Errorf("wrong input protection at attempt %d", i+1)
				}
			}
		})
	}
}

func TestLocalInferenceAuxiliaryCannotWidenInheritedScope(t *testing.T) {
	for _, tc := range []struct {
		name, model string
		credential  int
	}{
		{"different credential", "m", 2},
		{"different local model", "other", 1},
		{"delegated model", "m:cloud", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkInheritedAuxiliaryScope(t, tc.credential, tc.model)
		})
	}
}

func checkInheritedAuxiliaryScope(t *testing.T, credential int, model string) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer srv.Close()
	// Multiple offers can share a local gateway. A matching HTTP origin
	// alone is not authority to switch to another credential or model.
	c := provider.Candidate{ProviderID: 1, CredentialID: 1, DirectLocal: true, Routable: true,
		APIKey: "fixture", RawModel: "m", BaseURL: srv.URL}
	ctx := provider.PinLocalInference(context.Background(), []provider.Candidate{c})
	c.CredentialID, c.RawModel = credential, model
	pool := []provider.Candidate{c}
	client := upstream.NewWithRetries(0)
	defer client.Stop()
	resolver := &fakeAudioResolver{candidates: pool}
	svc := NewAudioService(resolver, client)
	if _, err := svc.Synthesize(ctx, SynthesizeRequest{Model: "m", Input: "call"}); err == nil {
		t.Error("speech accepted a changed destination")
	}
	if _, err := svc.Transcribe(ctx, TranscribeRequest{Model: "m", Prompt: "call", Filename: "t.wav", File: []byte("wave")}, nil); err == nil {
		t.Error("transcription accepted a changed destination")
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/v1/embeddings", strings.NewReader(`{"model":"m","input":"call"}`))
	NewEmbeddingsHandler(resolver, client).ServeHTTP(w, r.WithContext(ctx))
	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("embedding: %d", w.Code)
	}
	images := NewImagesGenerationsHandler(&fakeImageResolver{candidates: pool}, client)
	videos := NewVideosGenerationsHandler(&fakeImageResolver{candidates: pool}, client)
	for _, name := range []string{"images", "videos"} {
		serve, noProvider := images.serveMediaInner, http.StatusServiceUnavailable
		if name == "videos" {
			serve, noProvider = videos.serveMediaInner, http.StatusNotImplemented
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/v1/"+name+"/generations", strings.NewReader(`{"model":"m","prompt":"call"}`))
		serve(w, r.WithContext(ctx), nil)
		if w.Code != noProvider || !strings.Contains(w.Body.String(), "no_provider") {
			t.Errorf("%s: expected no provider (%d), got %d", name, noProvider, w.Code)
		}
	}
	if calls.Load() != 0 {
		t.Errorf("changed destination received %d requests", calls.Load())
	}
}

type rejectingInferenceDetector struct{}

func (rejectingInferenceDetector) Name() string { return "reject" }
func (rejectingInferenceDetector) Detect(context.Context, string) ([]sanitize.SensitiveFragment, error) {
	return nil, sanitize.ErrRuleBlocked
}

func TestAuxiliaryInferenceRejectsBeforeExternalDispatch(t *testing.T) {
	c := provider.Candidate{BaseURL: "http://localhost", Routable: true, APIKey: "fixture", RawModel: "m", CredentialID: 1}
	resolver := &fakeAudioResolver{candidates: []provider.Candidate{c}}
	s, err := sanitize.NewSanitizer(rejectingInferenceDetector{})
	if err != nil {
		t.Fatal(err)
	}
	client := upstream.NewWithRetries(0)
	defer client.Stop()
	emb := NewEmbeddingsHandler(resolver, client)
	svc := NewAudioService(resolver, client)
	emb.inputGuard.sanitizer, svc.inputGuard.sanitizer = s, s
	for _, input := range []string{`"call"`, `["call"]`} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/v1/embeddings", strings.NewReader(`{"model":"m","input":`+input+`}`))
		emb.ServeHTTP(w, r)
		if w.Code != 400 {
			t.Errorf("expected input rejection, got %d", w.Code)
		}
	}
	if _, err := svc.Synthesize(context.Background(), SynthesizeRequest{Model: "m", Input: "call"}); err == nil || !strings.Contains(err.Error(), "speech input rejected") {
		t.Fatalf("speech guard: %v", err)
	}
	if _, err := svc.Transcribe(context.Background(), TranscribeRequest{Model: "m", Prompt: "call", File: []byte("wave"), Filename: "demo.wav"}, nil); err == nil || !strings.Contains(err.Error(), "transcription prompt rejected") {
		t.Fatalf("ASR guard: %v", err)
	}
}

func TestAuxiliaryInferenceTextBoundary(t *testing.T) {
	const secret = "13800138000"
	for _, local := range []bool{false, true} {
		t.Run(map[bool]string{true: "local", false: "cloud"}[local], func(t *testing.T) {
			seen := make(chan string, 6)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				data, _ := io.ReadAll(r.Body)
				seen <- string(data)
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/v1/embeddings":
					_, _ = io.WriteString(w, `{"data":[{"embedding":[1]}]}`)
				case "/audio/speech":
					w.Header().Set("Content-Type", "audio/wav")
					_, _ = io.WriteString(w, "wave")
				case "/audio/transcriptions":
					_, _ = io.WriteString(w, `{"text":"ok"}`)
				default:
					t.Errorf("unexpected route %s", r.URL.Path)
				}
			}))
			defer srv.Close()
			cand := provider.Candidate{ProviderID: 1, CredentialID: 2, DirectLocal: local, BaseURL: srv.URL, RawModel: "m", APIKey: "test", Routable: true}
			resolver := &fakeAudioResolver{candidates: []provider.Candidate{cand}}
			client := upstream.NewWithRetries(0)
			defer client.Stop()
			emb := NewEmbeddingsHandler(resolver, client)
			svc := NewAudioService(resolver, client)
			check := func(flow string) {
				t.Helper()
				if len(seen) != 1 {
					t.Fatalf("%s: got %d calls", flow, len(seen))
				}
				body := <-seen
				if strings.Contains(body, secret) != local || !strings.Contains(body, "call") {
					t.Errorf("%s: unexpected text boundary", flow)
				}
			}
			for _, input := range []string{`"call 13800138000"`, `["safe","call 13800138000"]`, `[7,8,9]`} {
				r := httptest.NewRequest("POST", "/v1/embeddings", strings.NewReader(`{"model":"m","input":`+input+`}`))
				w := httptest.NewRecorder()
				emb.ServeHTTP(w, r)
				if w.Code != 200 {
					t.Fatalf("embeddings: %d %s", w.Code, w.Body)
				}
				if input == "[7,8,9]" {
					if len(seen) != 1 || !strings.Contains(<-seen, input) {
						t.Fatal("changed token sequence")
					}
					continue
				}
				check("embeddings")
			}
			if _, err := svc.Synthesize(context.Background(), SynthesizeRequest{Model: "m", Input: "call " + secret}); err != nil {
				t.Fatal(err)
			}
			check("speech")
			if _, err := svc.Transcribe(context.Background(), TranscribeRequest{Model: "m", Prompt: "call " + secret, File: []byte("wave"), Filename: "demo.wav"}, nil); err != nil {
				t.Fatal(err)
			}
			check("transcription")
		})
	}
}

func TestAuxiliaryInferenceBankAndInvalidBatches(t *testing.T) {
	emb := NewEmbeddingsHandler(nil, nil)
	svc := NewAudioService(nil, nil)
	WireAuxiliaryInput(emb, svc, nil, nil)
	ctx := seckernel.WithRequestSnapshot(context.Background(), &seckernel.RequestSnapshot{Profile: seckernel.ProfileBank})
	pool := []provider.Candidate{{DirectLocal: true, BaseURL: "http://localhost:11434", RawModel: "m"}}
	ctx = emb.inputGuard.prepare(ctx, "bank", pool)
	guarded, err := emb.inputGuard.embedding(ctx, []byte(`"call 13800138000"`))
	if err != nil || strings.Contains(string(guarded), "13800138000") {
		t.Fatal("strict tenant lost the input guard")
	}
	if _, err := emb.inputGuard.embedding(ctx, []byte(`[123, "call 13800138000"]`)); err == nil {
		t.Fatal("unsupported input reached provider")
	}
	rows := `[[1,2],[3,4]]`
	if data, err := emb.inputGuard.embedding(ctx, []byte(rows)); err != nil || string(data) != rows {
		t.Fatal("token arrays changed")
	}
	voice := SynthesizeRequest{Input: "hi", Voice: "call 13800138000"}
	design := []provider.Candidate{{CatalogCode: "xiaomi", RawModel: "tts-voicedesign"}}
	if err := svc.inputGuard.speech(ctx, &voice, design); err != nil || strings.Contains(voice.Voice, "13800138000") {
		t.Fatal("voice-design prompt unprotected")
	}
}
