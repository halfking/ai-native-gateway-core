// Package upstream provides an HTTP client wrapper for upstream LLM provider
// calls with configurable timeouts, retry, and error classification.
package upstream

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/kaixuan/llm-gateway-go/domains/identity" //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/errorsx"
	"github.com/kaixuan/llm-gateway-go/internal/httpwrite"
	"github.com/kaixuan/llm-gateway-go/internal/inferencepath"
	"github.com/kaixuan/llm-gateway-go/internal/upstreamurl"
)

const (
	maxRetries     = 2
	retryBaseDelay = 5 * time.Second
	connectTimeout = 10 * time.Second
	// The stream executor owns the 30s first-byte product policy. The transport
	// must allow slower reasoning models to reach their headers first.
	defaultHeaderTimeout = 120 * time.Second
	maxErrorBodyBytes    = 4096
)

type ErrorKind = errorsx.ErrorKind

var (
	KindTransient    = errorsx.KindTransient
	KindTimeout      = errorsx.KindTimeout
	KindNetwork      = errorsx.KindNetwork
	KindRateLimit    = errorsx.KindRateLimit
	KindAuth         = errorsx.KindAuth
	KindQuota        = errorsx.KindQuota
	KindUpstreamDown = errorsx.KindUpstreamDown
)

type Error struct {
	Kind    ErrorKind
	Message string
	Err     error
	// 2026-06-23 P0 audit: capture upstream response body (capped at 4KB)
	// so transient/5xx errors include the vendor's actual error message
	// in _request_logs.response_preview instead of being recorded as an
	// empty preview. Without this, "error_kind=transient" rows are
	// diagnostically useless — operators cannot tell whether the cause
	// is vendor-side rate limiting, auth, or a network blip.
	Body []byte
	// StatusCode is the upstream HTTP status code when the response
	// was readable (0 for pure network errors like connection reset).
	StatusCode int
	// SyntheticStatus marks a gateway-generated status without a matching upstream reply.
	SyntheticStatus bool
	// RetryAfter is the upstream-requested wait duration parsed from
	// X-RateLimit-Reset or Retry-After response headers.
	RetryAfter time.Duration
}

// Error renders the upstream failure. The receiver is nil-checked so
// callers that pass a typed-nil *Error via the error interface (Go's
// classic nil-interface gotcha) get a deterministic string instead of
// a panic. 2026-07-20: this guard complements the defer-recover that
// routing_tracker.ClassifyResult used as a band-aid; the recover can
// be removed once this guard is in place because err.Error() never
// panics here.
func (e *Error) Error() string {
	if e == nil {
		return "<nil upstream.Error>"
	}
	// 2026-11-09: omit the Err suffix when it is unset. With a bare
	// Message ("upstream 400") and nil Err this used to render
	// "[request_rejected] upstream 400: <nil>" in every log line, hiding
	// the upstream rejection reason (Body is carried separately and most
	// log sites never read it — the 211 claude-opus-5-5 400 incident).
	if e.Err != nil {
		return fmt.Sprintf("[%s] %s: %v", e.Kind, e.Message, e.Err)
	}
	return fmt.Sprintf("[%s] %s", e.Kind, e.Message)
}

func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// UpstreamStatusCode exposes the HTTP status without conflicting with the
// existing StatusCode field.
func (e *Error) UpstreamStatusCode() int {
	if e == nil {
		return 0
	}
	return e.StatusCode
}

// UpstreamBody exposes the captured response body without conflicting with the
// existing Body field.
func (e *Error) UpstreamBody() []byte {
	if e == nil {
		return nil
	}
	return e.Body
}

// Client wraps http.Client with upstream-specific configuration.
type Client struct {
	hc         *http.Client
	maxRetries int
	baseDelay  time.Duration
	proxy      *ProxyResolver
	// egress routes providers with egress_profile='proxy' through their
	// subscription node pool (R28-P-1); nil = default transport only.
	egress EgressTransportProvider
}

// New creates a new upstream client with sensible defaults. The proxy
// behaviour is controlled by a ProxyResolver that decides per-host whether
// to use HTTP_PROXY or go direct (see NewProxyResolver).
func New() *Client {
	return NewWithRetries(maxRetries)
}

// NewWithRetries creates an upstream client with the given number of
// internal retries. The chat / anthropic path (via Executor) should pass
// 0 here so retries are owned by the routing layer (which can switch
// credentials, update health state, and skip client-bug kinds); other
// callers (e.g. embeddings) can keep the old default of 2 retries.
//
// OPT-4 (2026-07-12): previously all callers shared maxRetries=2,
// resulting in 2 (upstream) × N (per-credential) × M (candidates) up to
// 6N×M upstream dials for a single failed request. With internal retries
// = 0 the routing executor's candidate loop owns retry decisions
// entirely, which keeps the worst case at N×M (still bounded by the
// number of candidates, not by retry amplification).
func NewWithRetries(maxRetries int) *Client {
	proxy := NewProxyResolver()
	if maxRetries < 0 {
		maxRetries = 0
	}
	baseTransport := &http.Transport{
		Proxy:                 proxy.ProxyFunc(),
		IdleConnTimeout:       90 * time.Second,
		ResponseHeaderTimeout: responseHeaderTimeout(),
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
		DialContext: (&net.Dialer{
			Timeout:   connectTimeout,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		MaxIdleConns:        128,
		MaxIdleConnsPerHost: 32,
	}
	httpwrite.TrackTransport(baseTransport)
	var transport http.RoundTripper = baseTransport
	if proxy.StrictMode() {
		transport = &strictProxyTransport{base: transport, resolver: proxy}
	}
	return &Client{
		hc:         &http.Client{Transport: transport},
		maxRetries: maxRetries,
		baseDelay:  retryBaseDelay,
		proxy:      proxy,
	}
}

// strictProxyTransport enforces R28-P-2: in strict egress mode a request to
// a non-domestic host fails loudly when no healthy proxy exists, instead of
// the historical silent direct-dial fallback that violated the must-proxy
// contract for overseas providers. Domestic hosts always pass through.
type strictProxyTransport struct {
	base     http.RoundTripper
	resolver *ProxyResolver
}

func (t *strictProxyTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.resolver.StrictBlocked(req.URL.Hostname()) {
		return nil, fmt.Errorf("upstream %s requires an egress proxy but none is available (strict egress mode)", req.URL.Hostname())
	}
	return t.base.RoundTrip(req)
}

func responseHeaderTimeout() time.Duration {
	value := strings.TrimSpace(os.Getenv("LLM_GATEWAY_RESPONSE_HEADER_TIMEOUT"))
	if value == "" {
		return defaultHeaderTimeout
	}
	if seconds, err := strconv.Atoi(value); err == nil && seconds > 0 {
		return time.Duration(seconds) * time.Second
	}
	if duration, err := time.ParseDuration(value); err == nil && duration > 0 {
		return duration
	}
	return defaultHeaderTimeout
}

// ResponseHeaderTimeout exposes the direct-connection first-byte budget to
// sibling transports (egress subscription pools). The stream executor owns
// the first-byte product policy; a proxy-routed reasoning request must not
// be cut at a shorter transport ceiling (proxy factory hardcoded 30s) while
// the direct path honors this value — that mismatch produced "only
// pool-routed credentials look broken" failure portraits (2026-09-30
// round-37 audit).
func ResponseHeaderTimeout() time.Duration { return responseHeaderTimeout() }

// ProxyStatus returns a snapshot of the proxy resolver state.
func (c *Client) ProxyStatus() map[string]any {
	if c.proxy == nil {
		return map[string]any{"healthy": false, "proxy": ""}
	}
	return c.proxy.Status()
}

// Proxy returns the underlying ProxyResolver so other handlers (e.g. healthz)
// can read its state. May return nil if the client was constructed without a
// resolver.
func (c *Client) Proxy() *ProxyResolver {
	return c.proxy
}

// Stop releases the background probe goroutine.
func (c *Client) Stop() {
	if c.hc != nil {
		c.hc.CloseIdleConnections()
	}
	if c.proxy != nil {
		c.proxy.Stop()
	}
}

// Do sends an HTTP request with retry and error classification.
// It does NOT close the response body on success — caller must do that.
// On retryable errors after exhausting retries, the response body IS closed.
func (c *Client) Do(req *http.Request) (*http.Response, *Error) {
	// R28-P-1: providers marked egress_profile='proxy' ride their
	// subscription node pool instead of the default transport.
	if c.egress != nil {
		if meta, ok := EgressMetaFrom(req.Context()); ok && meta.ProviderID > 0 {
			rt, err := c.egress.TransportFor(req.Context(), meta.ProviderID)
			if err != nil {
				return nil, &Error{Kind: KindUpstreamDown, Message: "provider requires egress proxy but none is available", Err: err}
			}
			if rt != nil {
				return c.doWithRoundTripper(req, rt)
			}
		}
	}
	return c.doWithClient(req, c.hc)
}

// SetEgressProvider installs the per-request egress dispatcher (R28-P-1).
// nil disables egress routing (all traffic via the default transport).
func (c *Client) SetEgressProvider(p EgressTransportProvider) {
	c.egress = p
}

// doWithRoundTripper mirrors doWithClient's retry/error policy but dials
// through the supplied transport (subscription node pool).
func (c *Client) doWithRoundTripper(req *http.Request, rt http.RoundTripper) (*http.Response, *Error) {
	// A proxy policy may have changed between candidate selection and dial.
	if inferencepath.Local(req.Context()) {
		return nil, &Error{Kind: KindUpstreamDown, Message: errLocalTargetChanged.Error()}
	}
	return c.doWithClient(req, &http.Client{Transport: rt, Timeout: c.hc.Timeout})
}

// DoWithHTTPClient sends the request through the supplied client while keeping
// this package's retry and error-classification policy. It is used by
// identity-bound connection pools so pool health and the actual socket
// transport describe the same request.
func (c *Client) DoWithHTTPClient(req *http.Request, client *http.Client) (*http.Response, *Error) {
	if client == nil {
		return nil, &Error{Kind: KindTransient, Message: "nil upstream HTTP client"}
	}
	// R28-P-1: egress routing wins over identity pooling — a provider marked
	// egress_profile='proxy' must leave through its subscription node pool
	// even when the call site carries a pool-owned client (the must-proxy
	// contract outranks per-credential connection reuse).
	if c.egress != nil {
		if meta, ok := EgressMetaFrom(req.Context()); ok && meta.ProviderID > 0 {
			rt, err := c.egress.TransportFor(req.Context(), meta.ProviderID)
			if err != nil {
				return nil, &Error{Kind: KindUpstreamDown, Message: "provider requires egress proxy but none is available", Err: err}
			}
			if rt != nil {
				return c.doWithRoundTripper(req, rt)
			}
		}
	}
	return c.doWithClient(req, client)
}

func (c *Client) doWithClient(req *http.Request, httpClient *http.Client) (*http.Response, *Error) {
	var (
		resp *http.Response
		uErr *Error
	)
	// nextDelay carries the previous attempt's upstream-requested wait
	// (Retry-After / X-RateLimit-Reset). When the provider tells us how
	// long to wait, honouring it beats a blind exponential guess: an
	// overloaded relay that asks for 3s is answered in 3s instead of
	// 500ms-too-early or 8s-too-late. Zero means "no hint, use backoff".
	var nextDelay time.Duration
	for attempt := 0; attempt <= c.maxRetries; attempt++ {
		if attempt > 0 {
			if req.Body != nil && req.GetBody == nil {
				return nil, &Error{Kind: KindTransient, Message: "request body is not replayable"}
			}
			if req.GetBody != nil {
				body, err := req.GetBody()
				if err != nil {
					return nil, &Error{Kind: KindTransient, Message: "rewind body failed", Err: err}
				}
				req.Body = body
			}
			delay := c.baseDelay * (1 << (attempt - 1))
			if nextDelay > 0 {
				delay = nextDelay
			}
			slog.Debug("upstream retry", "attempt", attempt, "delay_ms", delay.Milliseconds())
			select {
			case <-req.Context().Done():
				return nil, &Error{Kind: KindTimeout, Message: "context cancelled", Err: req.Context().Err()}
			case <-time.After(delay):
			}
		}

		var doErr error
		var observed observedAttempt
		resp, doErr, observed = doObserved(req, httpClient)
		if doErr == nil {
			if err := nonAPIReply(resp, req); err != nil {
				return resp, err
			}
		}

		if doErr == nil && resp.StatusCode < 500 {
			return resp, nil
		}

		// 2026-08-08: capture the 5xx body BEFORE classifying. The status
		// code alone is a lossy signal — a relay that answers
		//   502 {"error":{"message":"Our servers are currently overloaded.
		//                 Please try again later."}}
		// is reporting transient load, not a dead upstream, and only the
		// body says so. Classifying status-only flattened every such 502
		// into KindUpstreamDown, so the gateway could neither distinguish
		// overload from an outage in its logs nor apply an overload-shaped
		// cooling window. captureErrorBody restores resp.Body, so the
		// diagnostic branches below and any downstream reader still see it.
		var earlyBody []byte
		bodyAvailable := false
		if doErr == nil && resp != nil {
			var complete bool
			earlyBody, complete = captureBoundedErrorBody(resp, true)
			bodyAvailable = true
			if complete && len(earlyBody) > 0 && observed.bodyObserver != nil {
				observed.bodyObserver.ObserveErrorBody(observed.handle, resp, earlyBody)
			}
		}

		kind := errorsx.ClassifyError(doErr, resp)
		if bodyAvailable && len(earlyBody) > 0 {
			kind = errorsx.ClassifyErrorWithBody(resp.StatusCode, earlyBody)
		}
		if !errorsx.IsRetryable(kind) {
			msg := ""
			var bodyBytes []byte
			statusCode := 0
			if doErr != nil {
				msg = doErr.Error()
			} else if resp != nil {
				statusCode = resp.StatusCode
				// 2026-06-23 P0: capture upstream body (4KB cap) so transient
				// errors have a diagnostic message in request_logs.
				bodyBytes = earlyBody
				msg = strings.TrimSpace(string(earlyBody))
				if msg == "" {
					msg = fmt.Sprintf("HTTP %d (empty body)", resp.StatusCode)
				}
			}
			return resp, &Error{Kind: kind, Message: msg, Err: doErr, Body: bodyBytes, StatusCode: statusCode, RetryAfter: retryAfterFromResponse(resp)}
		}
		// Retryable error — capture body from this attempt too so the
		// final "retry exhausted" Error carries the diagnostic message.
		var bodyBytes []byte
		statusCode := 0
		if resp != nil {
			statusCode = resp.StatusCode
			bodyBytes = earlyBody
		}
		// Let the provider set the pace for the next attempt, bounded by a
		// far tighter cap than clampRetryAfter's 31 days: that bound is
		// sized for a DB cooling window, and sleeping anywhere near it with
		// a client connection open would hang the request.
		nextDelay = ClampInFlightRetryAfter(retryAfterFromResponse(resp))
		if doErr != nil {
			uErr = &Error{Kind: kind, Message: doErr.Error(), Err: doErr, Body: bodyBytes, StatusCode: statusCode, RetryAfter: retryAfterFromResponse(resp)}
		} else if len(bodyBytes) > 0 {
			msg := strings.TrimSpace(string(bodyBytes))
			if msg == "" {
				msg = fmt.Sprintf("HTTP %d (empty body)", statusCode)
			}
			uErr = &Error{Kind: kind, Message: msg, Err: doErr, Body: bodyBytes, StatusCode: statusCode, RetryAfter: retryAfterFromResponse(resp)}
		} else {
			uErr = &Error{Kind: kind, Message: "retry exhausted", Err: doErr, Body: bodyBytes, StatusCode: statusCode, RetryAfter: retryAfterFromResponse(resp)}
		}
	}
	return resp, uErr
}

// maxRetryAfter caps the parsed retry delay so a malicious or buggy upstream
// cannot advertise an unbounded back-off. Thirty-one days bounds the wait while
// preserving providers' longer quota-reset windows.
const maxRetryAfter = 31 * 24 * time.Hour

// RetryAfterFromHeaders parses the provider's requested retry delay. A valid
// X-RateLimit-Reset Unix timestamp takes precedence over Retry-After. The
// latter accepts both delta-seconds and RFC 7231 HTTP-date values. Past or
// malformed values return zero; values above maxRetryAfter are clamped.
func RetryAfterFromHeaders(headers http.Header) time.Duration {
	if headers == nil {
		return 0
	}
	now := time.Now()
	if reset := strings.TrimSpace(headers.Get("X-RateLimit-Reset")); reset != "" {
		if ts, err := strconv.ParseInt(reset, 10, 64); err == nil {
			if delay := time.Unix(ts, 0).Sub(now); delay > 0 {
				return clampRetryAfter(delay)
			}
			return 0
		}
	}

	value := strings.TrimSpace(headers.Get("Retry-After"))
	if value == "" {
		return 0
	}
	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil {
		if seconds > 0 {
			return clampRetryAfter(time.Duration(seconds) * time.Second)
		}
		return 0
	}
	if resetAt, err := http.ParseTime(value); err == nil {
		if delay := resetAt.Sub(now); delay > 0 {
			return clampRetryAfter(delay)
		}
	}
	return 0
}

// maxInFlightRetryAfter bounds an upstream-requested wait that we honour
// while the caller's request is still open. maxRetryAfter (31 days) is
// sized for a credential cooling window written to the DB; reusing it for
// an in-flight sleep would let one malformed header stall a live request
// indefinitely. Ten seconds keeps a genuine overload hint useful while
// staying inside typical client timeouts.
const maxInFlightRetryAfter = 10 * time.Second

// ClampInFlightRetryAfter returns d bounded by maxInFlightRetryAfter, or
// zero when the upstream gave no usable hint (so callers fall back to
// exponential backoff). Exported because the routing executors run their
// own retry loops and must apply the same in-flight bound.
func ClampInFlightRetryAfter(d time.Duration) time.Duration {
	if d <= 0 {
		return 0
	}
	if d > maxInFlightRetryAfter {
		return maxInFlightRetryAfter
	}
	return d
}

// clampRetryAfter caps the delay to a sane upper bound so an upstream cannot
// stall the routing loop by advertising multi-month back-offs.
func clampRetryAfter(d time.Duration) time.Duration {
	if d > maxRetryAfter {
		return maxRetryAfter
	}
	return d
}

func retryAfterFromResponse(resp *http.Response) time.Duration {
	if resp == nil {
		return 0
	}
	return RetryAfterFromHeaders(resp.Header)
}

// ErrorFromResponse types a non-retryable response that Client.Do returns
// as (resp, nil) — every 4xx below 500 in the current contract. It mirrors
// doWithClient's non-retryable branch: classify via ClassifyErrorWithBody
// (status + captured body, the same lossy-signal fix as the 5xx path),
// restore the body for downstream readers, and carry Retry-After. Do is
// left untouched: rewriting its (resp, nil) early return would force every
// existing nil-check caller to handle a typed error for responses it
// already relays verbatim.
func ErrorFromResponse(resp *http.Response) *Error {
	if resp == nil {
		return nil
	}
	body := captureErrorBody(resp, true)
	kind := errorsx.ClassifyErrorWithBody(resp.StatusCode, body)
	msg := strings.TrimSpace(string(body))
	if msg == "" {
		msg = fmt.Sprintf("HTTP %d (empty body)", resp.StatusCode)
	}
	return &Error{Kind: kind, Message: msg, Body: body, StatusCode: resp.StatusCode, RetryAfter: retryAfterFromResponse(resp)}
}

// captureErrorBody consumes an error response once and restores a readable
// body so callers can still inspect or relay the response after Do returns.
func captureErrorBody(resp *http.Response, restore bool) []byte {
	body, _ := captureBoundedErrorBody(resp, restore)
	return body
}

func captureBoundedErrorBody(resp *http.Response, restore bool) ([]byte, bool) {
	if resp == nil || resp.Body == nil {
		return nil, false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
	//nolint:errcheck // best-effort close
	resp.Body.Close()
	if restore {
		resp.Body = io.NopCloser(bytes.NewReader(body))
	}
	// At the limit, a full response body needs explicit HTTP framing.
	return body, err == nil && (len(body) < maxErrorBodyBytes || resp.ContentLength == int64(len(body)))
}

// BuildUpstreamRequest creates an HTTP request to the upstream LLM provider.
func BuildUpstreamRequest(
	ctx context.Context,
	baseURL string,
	apiKey string,
	model string,
	body io.Reader,
	stream bool,
	id *identity.ClientIdentity,
) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, upstreamurl.ChatCompletionsURL(baseURL), body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)
	if stream {
		req.Header.Set("Accept", "text/event-stream")
	}
	// Rule 20 §7: X-Virtual-* headers are server-injected, delete client residue first
	virtualHeaders := []string{"X-Virtual-Client-Id", "X-Virtual-IP", "X-Virtual-MAC"}
	for _, h := range virtualHeaders {
		req.Header.Del(h)
	}
	if id != nil {
		req.Header.Set("X-Virtual-Client-Id", id.VirtualClientID)
		req.Header.Set("X-Virtual-IP", id.VirtualIP)
		req.Header.Set("X-Virtual-MAC", id.VirtualMAC)
	}
	return req, nil
}
