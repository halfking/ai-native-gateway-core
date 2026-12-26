package streaming

import (
	"bytes"
	"io"
	"net/http"

	"github.com/kaixuan/llm-gateway-go/internal/inferencepath"
	"github.com/kaixuan/llm-gateway-go/provider"
	seckernel "github.com/kaixuan/llm-gateway-go/security/kernel"
	"github.com/kaixuan/llm-gateway-go/security/sanitize"
)

// Images and videos resolve a fixed pool once. Keep the tenant binding and
// placeholder map from the middleware for the whole response, including retries.
// A nil request means that the middleware already wrote a rejection.
func prepareMediaInput(w http.ResponseWriter, r *http.Request, body []byte, tenant string, pool []provider.Candidate,
	k *seckernel.Kernel, mw func(http.Handler) http.Handler, limit int) (*http.Request, []byte) {
	r = attachKernelSnapshotForTenant(r, k, tenant)
	if k.ProfileForTenant(tenant) != seckernel.ProfileBank && seckernel.RequestSnapshotFromContext(r.Context()).ProfileOf() != seckernel.ProfileBank {
		r = r.WithContext(provider.PinLocalInference(r.Context(), pool))
	}
	if mw == nil || inferencepath.Local(r.Context()) {
		return r, body
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	r = r.WithContext(sanitize.WithAuthenticatedTenant(r.Context(), tenant))
	var accepted *http.Request
	var sanitized []byte
	next := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		data, err := io.ReadAll(io.LimitReader(req.Body, int64(limit)+1))
		if err != nil || len(data) > limit {
			writeErrorJSON(w, http.StatusRequestEntityTooLarge, w.Header().Get("X-Request-Id"), "invalid media request size", "invalid_request_error", "request_too_large")
			return
		}
		accepted, sanitized = req, data
	})
	kernelSanitizeInput(k, mw, func(*http.Request) string { return tenant })(next).ServeHTTP(w, r)
	return accepted, sanitized
}
