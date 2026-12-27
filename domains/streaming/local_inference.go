package streaming

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/kaixuan/llm-gateway-go/domains/identity"
	"github.com/kaixuan/llm-gateway-go/internal/inferencepath"
	"github.com/kaixuan/llm-gateway-go/provider"
	seckernel "github.com/kaixuan/llm-gateway-go/security/kernel"
)

func (c *RequestLogContext) localInference() bool {
	return c != nil && c.Request != nil && inferencepath.Local(c.Request.Context())
}

// Classify only after authentication. The actual dispatch rechecks the pinned
// destinations, since routing, availability and endpoint selection can change.
func (h *ChatHandler) inferenceContext(r *http.Request, body []byte, archivedModel string) context.Context {
	ctx := r.Context()
	if h.provider == nil || !h.provider.Enabled() || inferencepath.Local(ctx) || DurableRequested(r, true) {
		return ctx
	}
	key := VerifiedKeyInfoFromContext(ctx)
	tid := tenant(key)
	if seckernel.RequestSnapshotFromContext(ctx).ProfileOf() == seckernel.ProfileBank || h.securityKernel.ProfileForTenant(tid) == seckernel.ProfileBank {
		return ctx
	}
	model := archivedModel
	if m, _, ok := extractGeminiPath(r.URL.Path); ok {
		model = normalizeIngressModel(m)
	} else if body != nil {
		var envelope struct{ Model string }
		if json.Unmarshal(body, &envelope) != nil {
			return ctx
		}
		model = normalizeIngressModel(envelope.Model)
	}
	if model == "" || model == autoRequestMagic || strings.HasPrefix(model, "auto/") {
		return ctx
	}
	id := identity.BuildIdentityFromRequest(r, tid, appID(key), apiKeyIDPtr(key), clientProfileFromKey(key))
	profile := id.Fingerprint.ClientProfile
	var pool []provider.Candidate
	var err error
	if body == nil {
		// An oversized archive has not been reduced yet. Require all modalities
		// to be local rather than trusting the partial JSON prefix.
		pool, _, err = h.provider.GetCandidates(ctx, model, profile, tid)
	} else {
		pool, _, _, err = resolveCandidatesForRequest(ctx, h.provider, model, profile, tid, body)
	}
	if err != nil {
		return ctx
	}
	// Hard pins cannot fall back to other credentials. Only a verified system
	// probe or an admin-authorized preference may narrow a mixed pool early.
	if pin := h.dispatchPin(r, body); pin != nil && (internalKeyRequest(key) || parsePinCredentialHeader(r) == nil) {
		var pinned []provider.Candidate
		for _, candidate := range pool {
			if candidate.CredentialID == *pin {
				pinned = append(pinned, candidate)
			}
		}
		pool = pinned
	}
	return provider.PinLocalInference(ctx, pool)
}

// Direct protocol handlers can also be mounted without LargeIngress.
func (h *ChatHandler) serveModelInput(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
	if _, archived := LargeRequestArchive(r.Context()); !archived {
		var authorized bool
		r, authorized = h.prepareSanitizeRequest(r)
		if !authorized {
			next(w, r) // The protocol handler owns authentication errors.
			return
		}
		if h.provider != nil && r.Body != nil && r.ContentLength <= maxBodySize && generationPath(r) {
			body, err := io.ReadAll(io.LimitReader(r.Body, maxBodySize+1))
			_ = r.Body.Close()
			if err != nil {
				writeErrorJSON(w, http.StatusBadRequest, "", "request body could not be read", "invalid_request", "request_read_failed")
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
			if len(body) <= maxBodySize {
				r = r.WithContext(h.inferenceContext(r, body, ""))
			}
		}
	}
	if h.sanitizeInputMiddleware == nil || inferencepath.Local(r.Context()) {
		next(w, r)
		return
	}
	kernelSanitizeInput(h.securityKernel, h.sanitizeInputMiddleware, chatTenantFromRequest)(next).ServeHTTP(w, r)
}

// Report the admission decision, never infer it from the eventual provider.
func arrivalDetail(r *http.Request) map[string]string {
	detail := map[string]string{
		"client_protocol": clientProtocolFromPath(r.URL.Path),
		"method":          r.Method,
	}
	if inferencepath.Local(r.Context()) {
		detail["local_inference"] = "true"
	}
	return detail
}
