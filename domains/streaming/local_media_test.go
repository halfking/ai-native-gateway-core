package streaming

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/provider"
	"github.com/kaixuan/llm-gateway-go/ratelimit"
	"github.com/kaixuan/llm-gateway-go/security/sanitize"
	"github.com/kaixuan/llm-gateway-go/upstream"
)

func TestMediaMasksOnlyCloudBoundPrompts(t *testing.T) {
	defer ratelimit.SetRateLimitEnabled(ratelimit.IsRateLimitEnabled())
	ratelimit.EnableRateLimit()
	s, _ := sanitize.NewSanitizer(sanitize.NewPatternDetector())
	mw, err := sanitize.NewSanitizeInputMiddleware(s, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	restore, _ := sanitize.NewSanitizeRestoreInterceptor(s, nil, 0)
	for _, path := range []string{"images", "videos"} {
		for _, local := range []bool{true, false} {
			t.Run(path+map[bool]string{true: " local", false: " external"}[local], func(t *testing.T) {
				raw := make(chan bool, 1)
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					body, _ := io.ReadAll(r.Body)
					raw <- strings.Contains(string(body), "13800138000")
					w.Header().Set("Content-Type", "application/json")
					_, _ = io.WriteString(w, `{"data":[{"url":"https://example.org/img"}]}`)
				}))
				defer srv.Close()
				pool := []provider.Candidate{{ProviderID: 2, CredentialID: 3, DirectLocal: local, RawModel: "m", BaseURL: srv.URL + "/v1", APIKey: "test", Routable: true}}
				resolver := &fakeImageResolver{candidates: pool}
				client := upstream.NewWithRetries(0)
				defer client.Stop()
				image := NewImagesGenerationsHandler(resolver, client)
				video := NewVideosGenerationsHandler(resolver, client)
				verifier := &fakeTransformVerifier{}
				limiter := ratelimit.NewSlidingWindowLimiter()
				t.Cleanup(limiter.Stop)
				image.keyVerifier, video.keyVerifier = verifier, verifier
				image.rateLimiter, video.rateLimiter = limiter, limiter
				image.SetSanitizeGuard(mw.Wrap, restore)
				video.SetSanitizeGuard(mw.Wrap, restore)
				var handler http.Handler = image
				if path == "videos" {
					handler = video
				}
				w := httptest.NewRecorder()
				r := httptest.NewRequest(http.MethodPost, "/v1/"+path+"/generations", strings.NewReader(`{"model":"m","prompt":"show 13800138000"}`))
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("Authorization", "Bearer sk-media-fixture")
				handler.ServeHTTP(w, r)
				if w.Code != http.StatusOK || len(raw) != 1 || <-raw != local {
					t.Fatalf("upstream received the wrong prompt, status %d", w.Code)
				}
				if verifier.budgetChecks != 1 || w.Header().Get("X-RateLimit-Limit") == "" {
					t.Fatal("admission must publish quota headers and still check budget")
				}
				block := budgetExceededLimiter{estimatedWaitSec: 60}
				image.rateLimiter, video.rateLimiter = block, block
				blocked := httptest.NewRequest(http.MethodPost, r.URL.Path, strings.NewReader(`{"model":"m","prompt":"over quota"}`))
				ctx, cancel := context.WithTimeout(blocked.Context(), 5*time.Second)
				defer cancel()
				blocked = blocked.WithContext(ctx)
				blocked.Header = r.Header.Clone()
				w = httptest.NewRecorder()
				handler.ServeHTTP(w, blocked)
				if w.Code != http.StatusTooManyRequests || len(raw) != 0 || verifier.budgetChecks != 1 {
					t.Fatalf("quota rejection must stop before budget and upstream, status %d", w.Code)
				}
				image.rateLimiter, video.rateLimiter = limiter, limiter
				if !local {
					reject := func(http.Handler) http.Handler {
						return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) })
					}
					image.SetSanitizeGuard(reject, restore)
					video.SetSanitizeGuard(reject, restore)
					r = httptest.NewRequest(http.MethodPost, r.URL.Path, strings.NewReader(`{"model":"m","prompt":"blocked"}`))
					r.Header.Set("Content-Type", "application/json")
					r.Header.Set("Authorization", "Bearer sk-media-fixture")
					w = httptest.NewRecorder()
					handler.ServeHTTP(w, r)
					if w.Code != http.StatusForbidden || len(raw) != 0 {
						t.Fatalf("rejecting guard bypassed, status %d", w.Code)
					}
				}
			})
		}
	}
}
