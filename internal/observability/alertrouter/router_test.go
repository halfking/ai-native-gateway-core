package alertrouter

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestRouterDefaultOffIsNoOp(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	r := New(Config{
		Enabled: false,
		Channels: []ChannelConfig{
			{Name: "wh", Type: ChannelWebhook, Enabled: true, WebhookURL: srv.URL},
		},
	})
	if r.Enabled() {
		t.Fatal("expected router to be disabled by default")
	}
	res := r.Notify(context.Background(), Alert{Key: "k1", Title: "test", Severity: SeverityCritical})
	if res.Dispatched || res.SuppressedReason != "disabled" {
		t.Fatalf("unexpected result: %+v", res)
	}
	if hits.Load() != 0 {
		t.Fatalf("expected 0 HTTP calls when disabled, got %d", hits.Load())
	}
}

func TestRouterAllChannelsDedupeSilenceAndRecovery(t *testing.T) {
	var feishuBody, wecomBody, dingtalkBody, webhookBody map[string]any
	mkServer := func(dst *map[string]any) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var m map[string]any
			if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			*dst = m
			w.WriteHeader(http.StatusOK)
		}))
	}
	sFeishu := mkServer(&feishuBody)
	defer sFeishu.Close()
	sWeCom := mkServer(&wecomBody)
	defer sWeCom.Close()
	sDingTalk := mkServer(&dingtalkBody)
	defer sDingTalk.Close()
	sWebhook := mkServer(&webhookBody)
	defer sWebhook.Close()

	var emailSubject string
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)

	r := New(Config{
		Enabled:      true,
		DedupeWindow: 5 * time.Minute,
		Channels: []ChannelConfig{
			{Name: "feishu", Type: ChannelFeishu, Enabled: true, WebhookURL: sFeishu.URL},
			{Name: "wecom", Type: ChannelWeCom, Enabled: true, WebhookURL: sWeCom.URL},
			{Name: "dingtalk", Type: ChannelDingTalk, Enabled: true, WebhookURL: sDingTalk.URL},
			{Name: "webhook", Type: ChannelWebhook, Enabled: true, WebhookURL: sWebhook.URL},
			{Name: "email", Type: ChannelEmail, Enabled: true, To: []string{"ops@example.com"}},
		},
	})
	r.SetClock(func() time.Time { return now })
	r.SetEmailSender(func(_ context.Context, _ ChannelConfig, subject, _ string) error {
		emailSubject = subject
		return nil
	})

	// 1. First alert dispatches to all 5 channels
	res := r.Notify(context.Background(), Alert{
		Key:      "upstream:5xx",
		Title:    "Upstream 5xx spike",
		Message:  "provider openai returned 502",
		Severity: SeverityCritical,
		Source:   "gateway",
	})
	if !res.Dispatched || len(res.Results) != 5 {
		t.Fatalf("expected 5 channel deliveries, got %+v", res)
	}
	if feishuBody["msg_type"] != "text" || wecomBody["msgtype"] != "text" || dingtalkBody["msgtype"] != "text" {
		t.Fatalf("unexpected channel payloads: feishu=%v wecom=%v dingtalk=%v", feishuBody, wecomBody, dingtalkBody)
	}
	if webhookBody["key"] != "upstream:5xx" {
		t.Fatalf("unexpected webhook payload: %v", webhookBody)
	}
	if emailSubject != "[CRITICAL] Upstream 5xx spike" {
		t.Fatalf("unexpected email subject: %q", emailSubject)
	}

	// 2. Duplicate within 5m is suppressed
	now = now.Add(2 * time.Minute)
	dup := r.Notify(context.Background(), Alert{Key: "upstream:5xx", Title: "Upstream 5xx spike", Severity: SeverityCritical})
	if dup.Dispatched || dup.SuppressedReason != "dedupe" {
		t.Fatalf("expected dedupe suppression, got %+v", dup)
	}

	// 3. Recovery notification clears active state and notifies
	rec := r.Resolve(context.Background(), "upstream:5xx", "Upstream 5xx recovered", "back to normal")
	if !rec.Dispatched || emailSubject != "[RESOLVED] Upstream 5xx recovered" {
		t.Fatalf("expected recovery dispatch, got %+v subject=%q", rec, emailSubject)
	}

	// 4. Second resolve on non-active key is suppressed
	rec2 := r.Resolve(context.Background(), "upstream:5xx", "Upstream 5xx recovered", "still normal")
	if rec2.Dispatched || rec2.SuppressedReason != "no_active_alert" {
		t.Fatalf("expected no_active_alert suppression, got %+v", rec2)
	}

	// 5. Silence window suppresses matching alert
	r.AddSilence(SilenceRule{
		Name:      "maintenance",
		KeyPrefix: "db:",
		Start:     now.Add(-time.Minute),
		End:       now.Add(10 * time.Minute),
	})
	sil := r.Notify(context.Background(), Alert{Key: "db:latency", Title: "DB slow", Severity: SeverityWarning})
	if sil.Dispatched || sil.SuppressedReason != "silenced" {
		t.Fatalf("expected silence suppression, got %+v", sil)
	}
}
