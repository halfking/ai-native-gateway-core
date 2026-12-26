package upstream

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/kaixuan/llm-gateway-go/internal/inferencepath"
)

func TestProxyRechecksLocalInferenceWhenHealthChanges(t *testing.T) {
	proxyURL, _ := url.Parse("http://127.0.0.1:8989")
	resolver := &ProxyResolver{proxyURL: proxyURL}
	selectProxy := resolver.ProxyFunc()
	target := inferencepath.Target{ProviderID: 1, Model: "m", BaseURL: "http://10.0.0.1:11434"}
	req, _ := http.NewRequestWithContext(inferencepath.Pin(context.Background(), []inferencepath.Target{target}), http.MethodPost, target.BaseURL, nil)
	if proxy, err := selectProxy(req); err != nil || proxy != nil {
		t.Fatalf("direct request blocked: proxy=%v err=%v", proxy, err)
	}
	resolver.proxyEnabled.Store(true)
	if proxy, err := selectProxy(req); proxy != nil || !errors.Is(err, errLocalTargetChanged) {
		t.Errorf("raw request could use newly healthy proxy: proxy=%v err=%v", proxy, err)
	}
	if proxy, err := selectProxy(req.WithContext(context.Background())); proxy != proxyURL || err != nil {
		t.Fatalf("ordinary proxy policy changed: proxy=%v err=%v", proxy, err)
	}
}

func TestRawInferenceNeverLeavesPinnedOrigin(t *testing.T) {
	var calls atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer other.Close()
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	}))
	defer first.Close()
	client := first.Client()
	ctx := inferencepath.Pin(context.Background(), []inferencepath.Target{{ProviderID: 1, Model: "m", BaseURL: first.URL}})
	for _, dest := range []string{first.URL, other.URL} {
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, dest, strings.NewReader("raw"))
		resp, err := DoObserved(req, client)
		if resp != nil {
			resp.Body.Close()
		}
		if err == nil || calls.Load() != 0 {
			t.Fatalf("unapproved destination reached, err=%v calls=%d", err, calls.Load())
		}
	}
	proxyURL, _ := url.Parse(other.URL)
	proxied := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL)}}
	localReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, first.URL, strings.NewReader("raw"))
	if _, err := DoObserved(localReq, proxied); err == nil || calls.Load() != 0 {
		t.Fatal("forwarded raw content to HTTP proxy")
	}
	if _, err := (&Client{}).doWithRoundTripper(localReq, proxied.Transport); err == nil || calls.Load() != 0 {
		t.Fatal("forwarded raw content to provider proxy")
	}
	req, _ := http.NewRequest(http.MethodPost, first.URL, strings.NewReader("protected"))
	resp, err := DoObserved(req, client)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if calls.Load() != 1 || client.CheckRedirect != nil {
		t.Fatal("changed shared client or external request")
	}
}
