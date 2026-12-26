package streaming

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/kaixuan/llm-gateway-go/domains/hooks/response"
	"github.com/kaixuan/llm-gateway-go/internal/inferencepath"
	"github.com/kaixuan/llm-gateway-go/security/armor"
	seckernel "github.com/kaixuan/llm-gateway-go/security/kernel"
)

// S-W2 wiring of the dual-track security kernel into the real v1 request path.
//
// Enforcement point mapping used by this wiring:
//   - P3 InputSanitize: SmartSaniGuard input middleware (chat / messages /
//     responses / images / videos entries)
//   - P3 InputSanitize: Armor observe-only judge (same input stage)
//   - P5 EgressGate: tool-argument egress guard outcome, recognised from the
//     response chain block metadata (policy_rule contains "egress")
//   - P6 OutputGuard: response interceptor chain outcome (non-stream, stream
//     chunks, stream end flush)
//   - P7 Restore: not separately wired in S-W2 (restore runs inside the response chain and is observed only as part of the P6 outcome)
//
// Invariants:
//   - kernel == nil or kernel not engaged (default): every helper returns the
//     legacy object / value unchanged.
//   - shadow: legacy result is returned byte-for-byte; only metadata diffs are
//     recorded (request/tenant id, point, actions, rule ids, latency, version).
//   - active: only matched tenant + point; ActionBlock is enforced; an
//     ActionRouteLocal that no v1 consumer can honour is enforced as block when
//     the pinned profile is bank (never silently continue to the original
//     upstream), and left as legacy otherwise.

// SetSecurityKernel attaches the process security kernel to the chat handler.
// Passing nil keeps the handler on the pure v1 path.
func (h *ChatHandler) SetSecurityKernel(k *seckernel.Kernel) {
	if h == nil {
		return
	}
	h.securityKernel = k
}

// SetSecurityKernel attaches the kernel to the images generations handler.
func (h *ImagesGenerationsHandler) SetSecurityKernel(k *seckernel.Kernel) {
	if h == nil {
		return
	}
	h.securityKernel = k
}

// SetSecurityKernel attaches the kernel to the videos generations handler.
func (h *VideosGenerationsHandler) SetSecurityKernel(k *seckernel.Kernel) {
	if h == nil {
		return
	}
	h.securityKernel = k
}

func kernelEngaged(k *seckernel.Kernel) bool { return k != nil && k.Engaged() }

func kernelRequestMeta(r *http.Request, tenantID string) seckernel.RequestMeta {
	meta := seckernel.RequestMeta{TenantID: tenantID}
	if r != nil {
		meta.RequestID = r.Header.Get("X-Request-Id")
		meta.Stream = strings.Contains(r.Header.Get("Accept"), "text/event-stream")
	}
	return meta
}

func chatTenantFromRequest(r *http.Request) string {
	if r == nil {
		return ""
	}
	if info := VerifiedKeyInfoFromContext(r.Context()); info != nil {
		return info.TenantID
	}
	return ""
}

// attachKernelSnapshotForTenant pins the kernel snapshot once after the caller
// identity resolves so the input middleware, armor judge and response
// interceptor chain all reuse the same P1 profile/policy/plugin bindings
// (including across a long-lived SSE stream). It is a no-op when the kernel is
// not engaged, a snapshot is already present, or the tenant is unknown.
func attachKernelSnapshotForTenant(r *http.Request, k *seckernel.Kernel, tenantID string) *http.Request {
	if r == nil || !kernelEngaged(k) || seckernel.RequestSnapshotFromContext(r.Context()) != nil {
		return r
	}
	if tenantID == "" {
		return r
	}
	snap := k.PinRequest(kernelRequestMeta(r, tenantID))
	return r.WithContext(seckernel.WithRequestSnapshot(r.Context(), snap))
}

// attachKernelSnapshot is the key-info variant used where the request already
// carries verified key identity in its context.
func attachKernelSnapshot(r *http.Request, k *seckernel.Kernel) *http.Request {
	if r == nil {
		return r
	}
	return attachKernelSnapshotForTenant(r, k, chatTenantFromRequest(r))
}

// kernelTenantOrDefault mirrors the handler's tenant convention: keyed
// requests use the verified tenant, while static-key / no-verifier mode falls
// back to the fixed "default" tenant.
func kernelTenantOrDefault(verifiedTenant string) string {
	if t := strings.TrimSpace(verifiedTenant); t != "" {
		return t
	}
	return "default"
}

// kernelArmorBlockedError carries an active-mode kernel denial from the Armor
// observe stage to the chat handler, which turns it into an HTTP 403.
type kernelArmorBlockedError struct {
	verdict seckernel.Verdict
}

func (e *kernelArmorBlockedError) Error() string {
	return "security kernel blocked request at " + string(e.verdict.Point)
}

// writeKernelBlock writes the structured security denial used by active mode.
func writeKernelBlock(w http.ResponseWriter, v seckernel.Verdict) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusForbidden)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]any{
			"type":           "security_policy_blocked",
			"point":          string(v.Point),
			"reason":         v.Reason,
			"policy_version": v.PolicyVersion,
		},
	})
}

// activeDenies reports whether an active verdict must stop the request.
func activeDenies(k *seckernel.Kernel, snap *seckernel.RequestSnapshot, v seckernel.Verdict) bool {
	if v.Action == seckernel.ActionBlock {
		return true
	}
	if v.Action == seckernel.ActionRouteLocal {
		// No v1 consumer honours RouteLocalModelHeader yet (audit F2), so a
		// bank-profile reroute that cannot be enforced must fail closed.
		return snap.ProfileOf() == seckernel.ProfileBank
	}
	return false
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	if s.status == 0 {
		s.status = code
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Write(b []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	return s.ResponseWriter.Write(b)
}

func (s *statusRecorder) Flush() {
	if f, ok := s.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (s *statusRecorder) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// maxKernelCompareBody bounds the request body size that the shadow-mode
// comparison buffers in memory. Larger bodies are still passed through
// untouched, but their contents are not compared (the comparison is then
// reported as "not observed" rather than "not modified").
const maxKernelCompareBody = 100_000_000

// readAndRestoreBody reads the request body and restores it for the next
// reader, so the downstream handler still sees the full body.
//
// The second return value is false when the body could not be compared
// safely: it is larger than maxKernelCompareBody, or the read failed. In
// that case the body is left intact for the downstream reader.
func readAndRestoreBody(r *http.Request) ([]byte, bool) {
	if r == nil || r.Body == nil {
		return nil, true
	}
	// ContentLength is -1 for chunked requests; those are read in full.
	if r.ContentLength > maxKernelCompareBody {
		return nil, false
	}
	b, err := io.ReadAll(r.Body)
	_ = r.Body.Close()
	r.Body = io.NopCloser(bytes.NewReader(b))
	if err != nil {
		return b, false
	}
	return b, true
}

// kernelSanitizeInput wraps the SmartSaniGuard input middleware for P3.
// Returns mw itself when the kernel is not engaged.
func kernelSanitizeInput(k *seckernel.Kernel, mw func(http.Handler) http.Handler, tenantOf func(*http.Request) string) func(http.Handler) http.Handler {
	if mw == nil || !kernelEngaged(k) {
		return mw
	}
	return func(next http.Handler) http.Handler {
		legacy := mw(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			tenant := ""
			if tenantOf != nil {
				tenant = tenantOf(r)
			}
			meta := kernelRequestMeta(r, tenant)
			mode := k.EffectiveMode(meta.TenantID, seckernel.P3InputSanitize)
			if mode == seckernel.ModeOff {
				legacy.ServeHTTP(w, r)
				return
			}
			snap := seckernel.RequestSnapshotFromContext(r.Context())
			if snap == nil {
				snap = k.PinRequest(meta)
			}
			r = r.WithContext(seckernel.WithRequestSnapshot(r.Context(), snap))
			if mode == seckernel.ModeActive {
				_, v := k.ObserveLegacy(r.Context(), snap, meta, seckernel.P3InputSanitize,
					seckernel.Verdict{Point: seckernel.P3InputSanitize, Action: seckernel.ActionAllow}, 0)
				if activeDenies(k, snap, v) {
					writeKernelBlock(w, v)
					return
				}
				if v.Action == seckernel.ActionRouteLocal && v.TargetModel != "" {
					r.Header.Set(seckernel.RouteLocalModelHeader, v.TargetModel)
				}
				legacy.ServeHTTP(w, r)
				return
			}

			// Shadow: run legacy first, derive its decision without logging content.
			//
			// ★★ The body comparison observes the request body at TWO points:
			//   - "before": as it reached the kernel wrapper (pre-legacy).
			//   - "after":  as the legacy middleware handed it DOWN to the next
			//     handler (post-redaction, pre-drain).
			// ★★ Observing "after" only after legacy.ServeHTTP returned would
			// compare against a body the downstream handler had ALREADY DRAINED
			// (readRequestBody does not restore it) ⇒ ⇒ every request would
			// look like "modify" ⇒ ⇒ the shadow diff signal would be 100%
			// false positives and would drown every real divergence.
			before, beforeOK := readAndRestoreBody(r)
			beforeSum := sha256.Sum256(before)
			before = nil
			capture := &shadowBodyCapture{}
			*r = *r.WithContext(context.WithValue(r.Context(), shadowBodyCaptureCtxKey{}, capture))
			rec := &statusRecorder{ResponseWriter: w}
			start := time.Now()
			mw(probeShadowBody(next)).ServeHTTP(rec, r)
			elapsed := time.Since(start)
			lv := seckernel.Verdict{Point: seckernel.P3InputSanitize, Action: seckernel.ActionAllow}
			switch {
			case rec.status >= 400:
				lv.Action = seckernel.ActionBlock
			case beforeOK && capture.ok && beforeSum != capture.sum:
				lv.Action = seckernel.ActionRedact
				lv.Modified = true
			}
			_, _ = k.ObserveLegacy(r.Context(), snap, meta, seckernel.P3InputSanitize, lv, elapsed)
		})
	}
}

// shadowBodyCaptureCtxKey carries the per-request body capture between the
// kernel wrapper and the probe that sits on the middleware→downstream
// boundary.
type shadowBodyCaptureCtxKey struct{}

// shadowBodyCapture holds the request body digest observed at the
// middleware→downstream boundary.
type shadowBodyCapture struct {
	sum [sha256.Size]byte
	ok  bool
}

// probeShadowBody returns a handler that digests the request body exactly as
// the legacy middleware hands it down, then restores it and forwards to next.
//
// It must sit on the middleware→downstream boundary: the downstream handler
// drains r.Body without restoring it, so the body can only be observed here.
func probeShadowBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capture, _ := r.Context().Value(shadowBodyCaptureCtxKey{}).(*shadowBodyCapture)
		if capture != nil {
			body, ok := readAndRestoreBody(r)
			capture.sum = sha256.Sum256(body)
			capture.ok = ok
			body = nil
		}
		next.ServeHTTP(w, r)
	})
}

// kernelArmorScore runs the Armor judge (observe-only in v1) and applies the
// dual-track kernel at P3. In shadow/off mode the returned (response, error) is
// exactly the legacy judge result; in active mode a kernel denial is returned
// as *kernelArmorBlockedError so the caller can stop the request with 403.
// A judge transport error stays an observe-only alert (matching v1), so a
// transient judge outage is logged by the caller instead of becoming a 403.
func (h *ChatHandler) kernelArmorScore(ctx context.Context, requestID, tenantID string, req armor.ScoreRequest) (armor.ScoreResponse, error) {
	resp, err := h.armorJudge.Score(ctx, req)
	k := h.securityKernel
	if !kernelEngaged(k) {
		return resp, err
	}
	meta := seckernel.RequestMeta{RequestID: requestID, TenantID: tenantID}
	lv := seckernel.Verdict{Point: seckernel.P3InputSanitize, Action: seckernel.ActionAlertOnly, Reason: "legacy_armor_observe"}
	if err != nil {
		lv.Action = seckernel.ActionAlertOnly
		lv.Reason = "legacy_armor_error"
	} else if resp.Decision == armor.DecisionSafe {
		lv.Action = seckernel.ActionAllow
	}
	snap := seckernel.RequestSnapshotFromContext(ctx)
	if snap == nil {
		snap = k.PinRequest(meta)
	}
	mode, v := k.ObserveLegacy(ctx, snap, meta, seckernel.P3InputSanitize, lv, 0)
	if mode == seckernel.ModeActive && activeDenies(k, snap, v) {
		return resp, &kernelArmorBlockedError{verdict: v}
	}
	return resp, err
}

// kernelResponseInterceptor returns the interceptor to invoke. When the kernel
// is not engaged it returns the stored interceptor unchanged (same dynamic type).
func (h *ChatHandler) kernelResponseInterceptor() ResponseInterceptor {
	if h == nil || h.responseInterceptor == nil || !kernelEngaged(h.securityKernel) {
		if h == nil {
			return nil
		}
		return h.responseInterceptor
	}
	return &kernelChainObserver{inner: h.responseInterceptor, k: h.securityKernel}
}

type kernelChainObserver struct {
	inner ResponseInterceptor
	k     *seckernel.Kernel
}

func responseMeta(requestID, tenantID string, stream bool) seckernel.RequestMeta {
	return seckernel.RequestMeta{RequestID: requestID, TenantID: tenantID, Stream: stream}
}

func ruleIDsFrom(meta map[string]interface{}) []string {
	if meta == nil {
		return nil
	}
	if rule, ok := meta["policy_rule"].(string); ok && rule != "" {
		return []string{rule}
	}
	return nil
}

func isEgressRule(rules []string) bool {
	for _, r := range rules {
		if strings.Contains(strings.ToLower(r), "egress") {
			return true
		}
	}
	return false
}

// observeChain records P6 (and P5 when the block is a tool egress rule).
// Returns true when active mode requires blocking the response.
func (o *kernelChainObserver) observeChain(ctx context.Context, meta seckernel.RequestMeta, blocked, modified bool, rules []string, failed bool) bool {
	if inferencepath.Local(ctx) {
		return false
	}
	lv := seckernel.Verdict{Point: seckernel.P6OutputGuard, Action: seckernel.ActionAllow, Modified: modified, RuleIDs: rules}
	switch {
	case blocked || failed:
		lv.Action = seckernel.ActionBlock
	case modified:
		lv.Action = seckernel.ActionRedact
	}
	snap := seckernel.RequestSnapshotFromContext(ctx)
	if snap == nil {
		snap = o.k.PinRequest(meta)
	}
	deny := false
	if mode, v := o.k.ObserveLegacy(ctx, snap, meta, seckernel.P6OutputGuard, lv, 0); mode == seckernel.ModeActive && activeDenies(o.k, snap, v) {
		deny = true
	}
	if isEgressRule(rules) {
		ev := seckernel.Verdict{Point: seckernel.P5EgressGate, Action: seckernel.ActionBlock, RuleIDs: rules}
		if mode, v := o.k.ObserveLegacy(ctx, snap, meta, seckernel.P5EgressGate, ev, 0); mode == seckernel.ModeActive && activeDenies(o.k, snap, v) {
			deny = true
		}
	}
	return deny
}

func (o *kernelChainObserver) InterceptNonStream(ctx context.Context, req *response.InterceptRequest) (*response.InterceptResult, error) {
	res, err := o.inner.InterceptNonStream(ctx, req)
	meta := seckernel.RequestMeta{Stream: false}
	blocked, modified := false, false
	var rules []string
	if req != nil {
		meta = responseMeta(req.RequestID, req.TenantID, false)
	}
	if res != nil {
		blocked = res.ShouldBlock
		modified = !blocked && len(res.ModifiedBody) > 0
		rules = ruleIDsFrom(res.Metadata)
	}
	if o.observeChain(ctx, meta, blocked, modified, rules, err != nil) && err == nil {
		if res == nil {
			res = &response.InterceptResult{}
		}
		res.ShouldBlock = true
		res.ModifiedBody = nil
	}
	return res, err
}

func (o *kernelChainObserver) InterceptStreamChunk(ctx context.Context, chunk []byte, meta *response.StreamMeta) (*response.ChunkResult, error) {
	res, err := o.inner.InterceptStreamChunk(ctx, chunk, meta)
	m := seckernel.RequestMeta{Stream: true}
	if meta != nil {
		m = responseMeta(meta.RequestID, meta.TenantID, true)
	}
	blocked, modified := false, false
	var rules []string
	if res != nil {
		blocked = res.ShouldBlock
		modified = !blocked && len(res.ModifiedChunk) > 0
		rules = ruleIDsFrom(res.Metadata)
	}
	if o.observeChain(ctx, m, blocked, modified, rules, err != nil) && err == nil {
		if res == nil {
			res = &response.ChunkResult{}
		}
		res.ShouldBlock = true
		res.ModifiedChunk = nil
		res.SuppressChunk = false
	}
	return res, err
}

func (o *kernelChainObserver) InterceptStreamEnd(ctx context.Context, meta *response.StreamMeta) (*response.EndResult, error) {
	res, err := o.inner.InterceptStreamEnd(ctx, meta)
	m := seckernel.RequestMeta{Stream: true}
	if meta != nil {
		m = responseMeta(meta.RequestID, meta.TenantID, true)
	}
	modified := false
	var rules []string
	if res != nil {
		modified = len(res.InjectFollowUp) > 0 || len(res.Metadata) > 0
		rules = ruleIDsFrom(res.Metadata)
	}
	if o.observeChain(ctx, m, false, modified, rules, err != nil) && err == nil {
		if res == nil {
			res = &response.EndResult{}
		}
		res.InjectFollowUp = nil
		res.ClientSignalKind = ""
		res.ClientSignalPayload = nil
		res.Action = "security_kernel_blocked"
	}
	return res, err
}

func (o *kernelChainObserver) FailClosedOnNonStreamError() bool {
	if fc, ok := o.inner.(interface{ FailClosedOnNonStreamError() bool }); ok {
		return fc.FailClosedOnNonStreamError()
	}
	if fc, ok := o.inner.(interface{ FailClosed() bool }); ok {
		return fc.FailClosed()
	}
	return false
}

// FlushStreamPending forwards the optional pending-frame flush. The stream
// writer only calls it when the chain implements StreamPendingFlusher; this
// wrapper implements it and reproduces the inner behaviour: a non-flushing
// inner yields no pending bytes and no error, exactly like the skipped call.
func (o *kernelChainObserver) FlushStreamPending(ctx context.Context, meta *response.StreamMeta) ([]byte, error) {
	f, ok := o.inner.(response.StreamPendingFlusher)
	if !ok {
		return nil, nil
	}
	pending, err := f.FlushStreamPending(ctx, meta)
	m := seckernel.RequestMeta{Stream: true}
	if meta != nil {
		m = responseMeta(meta.RequestID, meta.TenantID, true)
	}
	if o.observeChain(ctx, m, false, len(pending) > 0, nil, err != nil) && err == nil {
		return nil, errKernelStreamBlocked
	}
	return pending, err
}

var errKernelStreamBlocked = errors.New("security kernel blocked stream output")
