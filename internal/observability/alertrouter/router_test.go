package alertrouter

import (
	"context"
	"encoding/json"
	"fmt"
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

// ─────────────────────────────────────────────────────────────────────────────
// 回归测试（2026-12-20 12h 审计轮）：三处告警路由缺陷
// ─────────────────────────────────────────────────────────────────────────────

// TestRouterFailedDeliveryStaysRetryable —— ★ 投递失败不得被去重窗口吞掉 ★
//
// ★ 原缺陷：activeAlerts[key] 在**投递之前**就被写入 ⇒ ⇒ 全部通道投递失败后，
// ★ 下一个 Notify 仍落在去重窗口内 ⇒ ⇒ 被判为 "dedupe" 抑制 ⇒ ⇒ 告警在整
// ★ 个去重窗口（默认 5 分钟）内**静默丢失**，运维永远收不到。
func TestRouterFailedDeliveryStaysRetryable(t *testing.T) {
	var fail atomic.Bool
	fail.Store(true)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if fail.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	r := New(Config{
		Enabled:      true,
		DedupeWindow: 5 * time.Minute,
		Channels: []ChannelConfig{
			{Name: "wh", Type: ChannelWebhook, Enabled: true, WebhookURL: srv.URL},
		},
	})
	first := r.Notify(context.Background(), Alert{Key: "retry-key", Title: "t", Severity: SeverityCritical})
	if first.Dispatched {
		t.Fatalf("setup: first delivery should have failed, got %+v", first)
	}
	before := hits.Load()
	second := r.Notify(context.Background(), Alert{Key: "retry-key", Title: "t", Severity: SeverityCritical})
	after := hits.Load()
	if after <= before {
		t.Fatalf("failed delivery must not suppress the next attempt (hits %d -> %d, suppressed=%q)",
			before, after, second.SuppressedReason)
	}
	if second.SuppressedReason == "dedupe" {
		t.Fatalf("failed delivery was suppressed as dedupe: %+v", second)
	}
	// ★ 投递成功之后，去重窗口必须照常生效（不能把去重整体修坏）。
	fail.Store(false)
	ok := r.Notify(context.Background(), Alert{Key: "retry-key", Title: "t", Severity: SeverityCritical})
	if !ok.Dispatched {
		t.Fatalf("expected success after the channel recovered, got %+v", ok)
	}
	dup := r.Notify(context.Background(), Alert{Key: "retry-key", Title: "t", Severity: SeverityCritical})
	if dup.SuppressedReason != "dedupe" {
		t.Fatalf("dedupe must still suppress within the window, got %q", dup.SuppressedReason)
	}
}

// TestRouterFailedRecoveryStaysRetryable —— ★ 恢复通知投递失败不得丢失 ★
//
// ★ 原缺陷：Resolve 路径在**投递之前**就 delete(activeAlerts, key) ⇒ ⇒ 恢复
// ★ 投递失败后活动态已被清掉 ⇒ ⇒ 重试被判为 "no_active_alert" ⇒ ⇒ 恢复通知
// ★ **永久丢失**（网关再也不会告诉运维"已恢复"）。
func TestRouterFailedRecoveryStaysRetryable(t *testing.T) {
	var fail atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	r := New(Config{
		Enabled: true,
		Channels: []ChannelConfig{
			{Name: "wh", Type: ChannelWebhook, Enabled: true, WebhookURL: srv.URL},
		},
	})
	// 1) 告警投递成功 ⇒ 进入活动态
	fire := r.Notify(context.Background(), Alert{Key: "rec-key", Title: "t", Severity: SeverityCritical})
	if !fire.Dispatched {
		t.Fatalf("setup: firing alert must be delivered, got %+v", fire)
	}
	// 2) 通道故障 ⇒ 恢复投递失败
	fail.Store(true)
	rec1 := r.Resolve(context.Background(), "rec-key", "recovered", "ok")
	if rec1.Dispatched {
		t.Fatalf("setup: recovery should have failed, got %+v", rec1)
	}
	// 3) 通道恢复 ⇒ 恢复重试必须成功
	fail.Store(false)
	rec2 := r.Resolve(context.Background(), "rec-key", "recovered", "retry")
	if !rec2.Dispatched {
		t.Fatalf("failed recovery must stay retryable, got %+v (suppressed=%q)", rec2, rec2.SuppressedReason)
	}
	// 4) 恢复成功之后活动态必须被清掉
	rec3 := r.Resolve(context.Background(), "rec-key", "recovered", "again")
	if rec3.SuppressedReason != "no_active_alert" {
		t.Fatalf("successful recovery must clear the active entry, got %q", rec3.SuppressedReason)
	}
}

// TestRouterActiveAlertsStayBounded —— ★ 活动态表不得无界增长 ★
//
// ★ 原缺陷：activeAlerts 只在 Resolve 时删除 ⇒ ⇒ 从不 Resolve 的告警键会
// ★ 永久驻留 ⇒ ⇒ 长跑进程内存无界增长。
func TestRouterActiveAlertsStayBounded(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	const cap = 50
	r := New(Config{
		Enabled:         true,
		DedupeWindow:    time.Millisecond,
		MaxActiveAlerts: cap,
		Channels: []ChannelConfig{
			{Name: "wh", Type: ChannelWebhook, Enabled: true, WebhookURL: srv.URL},
		},
	})
	for i := 0; i < cap*20; i++ {
		r.Notify(context.Background(), Alert{
			Key:      fmt.Sprintf("never-resolved-%d", i),
			Title:    "t",
			Severity: SeverityWarning,
		})
	}
	r.mu.Lock()
	n := len(r.activeAlerts)
	r.mu.Unlock()
	if n > cap {
		t.Fatalf("activeAlerts grew past its cap: %d > %d", n, cap)
	}
}

// TestRouterActiveAlertsTTLPrunesStale —— ★ 活动态必须按 TTL 老化 ★
func TestRouterActiveAlertsTTLPrunesStale(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	r := New(Config{
		Enabled:      true,
		DedupeWindow: time.Millisecond,
		ActiveTTL:    time.Minute,
		Channels: []ChannelConfig{
			{Name: "wh", Type: ChannelWebhook, Enabled: true, WebhookURL: srv.URL},
		},
	})
	r.SetClock(func() time.Time { return now })
	for i := 0; i < 20; i++ {
		r.Notify(context.Background(), Alert{
			Key:      fmt.Sprintf("stale-%d", i),
			Title:    "t",
			Severity: SeverityWarning,
		})
	}
	r.mu.Lock()
	before := len(r.activeAlerts)
	r.mu.Unlock()
	if before == 0 {
		t.Fatal("setup: expected tracked active alerts")
	}
	now = now.Add(2 * time.Hour) // past the TTL
	r.Notify(context.Background(), Alert{Key: "fresh", Title: "t", Severity: SeverityWarning})
	r.mu.Lock()
	after := len(r.activeAlerts)
	r.mu.Unlock()
	if after >= before {
		t.Fatalf("stale active alerts were not pruned: before=%d after=%d", before, after)
	}
}
