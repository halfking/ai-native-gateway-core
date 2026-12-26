package streaming

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/provider"
	seckernel "github.com/kaixuan/llm-gateway-go/security/kernel"
	"github.com/kaixuan/llm-gateway-go/security/sanitize"
	"github.com/kaixuan/llm-gateway-go/upstream"
)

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
