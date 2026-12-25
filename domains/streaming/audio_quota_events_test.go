package streaming

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/domains/authentication"
	"github.com/kaixuan/llm-gateway-go/domains/hooks/observability/telemetry"
	"github.com/kaixuan/llm-gateway-go/maas"
	"github.com/kaixuan/llm-gateway-go/middleware"
	"github.com/stretchr/testify/require"
)

type rejectAudioQuota struct{ audioTieredBalanceGate }

func (rejectAudioQuota) PreCheckOrgAndUserForOwnerWithRequest(context.Context, string, string, string, int64) (*maas.BillingDecision, error) {
	return &maas.BillingDecision{Policy: "block", Reason: "period quota exceeded"}, nil
}

// Retain the real shutdown path: an immediate Stop must flush even the
// final partial batch of standalone quota events.
func observeAudioUsage(t *testing.T, svc *AudioService) *embeddingUsageSink {
	t.Helper()
	client := telemetry.NewClient()
	t.Cleanup(client.Stop)
	sink := &embeddingUsageSink{}
	client.SetRequestLogSink(sink)
	svc.SetTelemetry(client)
	return sink
}

func TestAudioQuotaEventsNoPayload(t *testing.T) {
	owner := "ada"
	key := &authentication.KeyInfo{ID: 7, TenantID: "sample", OwnerUser: &owner}
	s := &AudioService{keyVerifier: &stubKeyVerifier{info: key}}
	sink := observeAudioUsage(t, s)
	s.SetMaas(&stubAudioMaas{enabled: true})
	s.tieredBalanceGate = rejectAudioQuota{}
	var ids []string
	for _, success := range []bool{false, true} {
		r := httptest.NewRequest(http.MethodPost, "/v1/audio/transcriptions", strings.NewReader("private payload"))
		r.Header.Set("Authorization", "Bearer test-key")
		r.Header.Set("X-Request-Id", "untrusted")
		w := httptest.NewRecorder()
		middleware.NewRequestIDMiddleware().Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id := middleware.ServerRequestID(r.Context())
			ids = append(ids, id)
			if !success {
				_, ok := s.authenticate(w, r, id)
				require.False(t, ok)
				return
			}
			seconds := 3.0
			s.chargeTranscription(r.Context(), key, id, "asr", &seconds)
		})).ServeHTTP(w, r)
		if !success {
			require.Equal(t, http.StatusPaymentRequired, w.Code)
		}
	}
	s.telemetry.Stop()
	entries := sink.entries
	require.Len(t, entries, 2)
	for i, entry := range entries {
		require.Equal(t, ids[i], entry.RequestID)
		require.NotEqual(t, "untrusted", entry.RequestID)
		require.Equal(t, telemetry.RequestLogStandaloneUsage, entry.Op)
		require.Equal(t, "sample", entry.TenantID)
		require.Equal(t, 7, *entry.APIKeyID)
		require.Equal(t, "ada", *entry.APIKeyOwnerUser)
		require.Nil(t, entry.RequestBody)
		require.Nil(t, entry.ResponseBody)
	}
	denied, success := entries[0], entries[1]
	require.False(t, denied.Success)
	require.Equal(t, "billing_insufficient_balance", *denied.ErrorKind)
	require.Equal(t, http.StatusPaymentRequired, *denied.ClientStatusCode)
	require.Zero(t, *denied.CreditsCharged)
	require.True(t, success.Success)
	require.Equal(t, int64(4), *success.CreditsCharged)
	require.Equal(t, "asr", *success.ClientModel)
}

func TestMultipartASRBillingRequiresSuccessfulTerminal(t *testing.T) {
	const done = "data: {\"type\":\"transcript.text.done\",\"text\":\"ok\",\"duration\":7,\"usage\":{\"type\":\"duration\",\"seconds\":3.25}}\n\n"
	const failure = "event: error\ndata: {\"error\":\"failure\"}\n\n"
	for _, tc := range []struct {
		name, body string
		stream     bool
		status     int
		outcome    string
		seconds    float64
	}{
		{"json measured", `{"text":"ok","duration":8.25}`, false, 200, "success", 8.25},
		{"json measured and billed", `{"text":"ok","duration":8,"usage":{"type":"duration","seconds":4.625}}`, false, 200, "success", 4.625},
		{"json no duration", `{"text":""}`, false, 200, "success", 1},
		{"json error", `{"text":"invalid","error":{"message":"private"}}`, false, 502, "failure", 0},
		{"json missing text", `{"duration":20}`, false, 502, "failure", 0},
		{"json malformed", `{"text":`, false, 502, "failure", 0},
		{"stream billed", done, true, 200, "success", 3.25},
		{"stream failure", failure, true, 200, "failure", 0},
		{"stream error after done", done + failure, true, 200, "failure", 0},
		{"stream no terminal", "data: [DONE]\n\n", true, 200, "unknown", 0},
		{"stream malformed terminal", "event: transcript.text.done\ndata: {\n\n", true, 200, "unknown", 0},
	} {
		for _, observe := range []bool{false, true} {
			name := tc.name
			if observe {
				name += "/observed"
			}
			t.Run(name, func(t *testing.T) {
				svc := newTestAudioService(t, "zhipu", func(w http.ResponseWriter, r *http.Request) {
					if tc.stream {
						w.Header().Set("Content-Type", "text/event-stream")
					} else {
						w.Header().Set("Content-Type", "application/json")
					}
					_, _ = w.Write([]byte(tc.body))
				})
				svc.keyVerifier = &stubKeyVerifier{info: &authentication.KeyInfo{TenantID: "sample", ID: 7}}
				charger := &stubAudioMaas{enabled: true}
				svc.SetMaas(charger)
				var h http.Handler = NewAudioTranscriptionsHandler(svc)
				wal := &memoryModalityWAL{}
				var sink *embeddingUsageSink
				if observe {
					svc.SetAttemptRecorder(newMemoryAttemptStore())
					h = ObserveModalityIngress(h, wal, nil)
					sink = observeAudioUsage(t, svc)
				}
				req := httptest.NewRequest(http.MethodPost, "/v1/audio/transcriptions", nil)
				req.Header.Set("Authorization", "Bearer test-key")
				fields := map[string]string{}
				if tc.stream {
					fields["stream"] = "true"
				}
				buildTranscriptionsMultipartBodyWithFields(t, req, tinyWAVForTest(), "test.wav", "mimo-v2.5-asr", fields)
				w := httptest.NewRecorder()
				middleware.NewRequestIDMiddleware().Wrap(h).ServeHTTP(w, req)
				require.Equal(t, tc.status, w.Code, w.Body.String())
				if tc.stream {
					require.Contains(t, w.Body.String(), tc.body)
				}
				if tc.seconds > 0 {
					require.Equal(t, 1, charger.calls)
				} else {
					require.Zero(t, charger.calls)
				}
				require.Equal(t, tc.seconds, charger.last.AudioSeconds)
				if observe {
					svc.telemetry.Stop()
					entries := sink.entries
					require.Len(t, wal.updates, 1)
					require.Equal(t, tc.outcome, wal.updates[0].Status)
					require.Len(t, entries, 1)
					require.Equal(t, tc.seconds > 0, entries[0].Success)
					require.Equal(t, tc.status, *entries[0].ClientStatusCode)
					if tc.seconds == 0 {
						require.Zero(t, *entries[0].CreditsCharged)
					}
				}
			})
		}
	}
}
