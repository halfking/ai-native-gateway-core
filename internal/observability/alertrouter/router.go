// Package alertrouter implements a lightweight, default-OFF external alert
// router for llm-gateway-go (Wave 2 D94 P0-1).
//
// Supported channels: Feishu, WeCom, DingTalk, Email, and generic Webhook.
// Features: fingerprint deduplication, silence windows, recovery notifications,
// and Prometheus delivery counters.
//
// Default behavior: Enabled=false (complete no-op, zero outbound network calls).
package alertrouter

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/smtp"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// ChannelType identifies an external alert delivery target.
type ChannelType string

const (
	ChannelFeishu   ChannelType = "feishu"
	ChannelWeCom    ChannelType = "wecom"
	ChannelDingTalk ChannelType = "dingtalk"
	ChannelEmail    ChannelType = "email"
	ChannelWebhook  ChannelType = "webhook"
)

// Severity levels for routed alerts.
const (
	SeverityInfo     = "info"
	SeverityWarning  = "warning"
	SeverityCritical = "critical"
)

// ChannelConfig configures a single outbound alert destination.
type ChannelConfig struct {
	Name       string            `json:"name"`
	Type       ChannelType       `json:"type"`
	Enabled    bool              `json:"enabled"`
	WebhookURL string            `json:"webhook_url,omitempty"`
	Headers    map[string]string `json:"headers,omitempty"`

	// Optional SMTP fields for ChannelEmail (when WebhookURL is empty).
	SMTPHost string   `json:"smtp_host,omitempty"`
	SMTPPort int      `json:"smtp_port,omitempty"`
	SMTPUser string   `json:"smtp_user,omitempty"`
	SMTPPass string   `json:"smtp_pass,omitempty"`
	From     string   `json:"from,omitempty"`
	To       []string `json:"to,omitempty"`
}

// SilenceRule mutes matching alerts while Start <= now <= End.
type SilenceRule struct {
	Name      string    `json:"name,omitempty"`
	KeyPrefix string    `json:"key_prefix,omitempty"`
	Severity  string    `json:"severity,omitempty"`
	Start     time.Time `json:"start"`
	End       time.Time `json:"end"`
}

// Matches reports whether the silence rule applies to alert at time now.
func (s SilenceRule) Matches(a Alert, now time.Time) bool {
	if !s.Start.IsZero() && now.Before(s.Start) {
		return false
	}
	if !s.End.IsZero() && now.After(s.End) {
		return false
	}
	if s.KeyPrefix != "" && !strings.HasPrefix(a.Key, s.KeyPrefix) {
		return false
	}
	if s.Severity != "" && !strings.EqualFold(a.Severity, s.Severity) {
		return false
	}
	return true
}

// Config configures the Alert Router. Zero value is disabled (default OFF).
type Config struct {
	Enabled      bool            `json:"enabled"`
	DedupeWindow time.Duration   `json:"dedupe_window"`
	HTTPTimeout  time.Duration   `json:"http_timeout"`
	Channels     []ChannelConfig `json:"channels"`
	Silences     []SilenceRule   `json:"silences,omitempty"`
}

// Alert represents a single operational alert or recovery event.
type Alert struct {
	Key      string            `json:"key"`
	Title    string            `json:"title"`
	Message  string            `json:"message"`
	Severity string            `json:"severity"`
	Source   string            `json:"source,omitempty"`
	Labels   map[string]string `json:"labels,omitempty"`
	FiredAt  time.Time         `json:"fired_at,omitempty"`
	Resolved bool              `json:"resolved,omitempty"`
}

// ChannelResult records the delivery outcome for one channel.
type ChannelResult struct {
	Channel string `json:"channel"`
	Type    string `json:"type"`
	Sent    bool   `json:"sent"`
	Error   string `json:"error,omitempty"`
}

// DispatchResult summarizes a Notify/Resolve call.
type DispatchResult struct {
	Dispatched       bool            `json:"dispatched"`
	SuppressedReason string          `json:"suppressed_reason,omitempty"`
	Results          []ChannelResult `json:"results,omitempty"`
}

// EmailSender allows injecting a custom email sender in tests.
type EmailSender func(ctx context.Context, ch ChannelConfig, subject, body string) error

var (
	alertDispatchedTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "llmgw_alert_router_dispatched_total",
			Help: "Total external alert deliveries attempted by the gateway alert router.",
		},
		[]string{"channel", "status"},
	)
	alertSuppressedTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "llmgw_alert_router_suppressed_total",
			Help: "Total alerts suppressed by the gateway alert router (disabled, dedupe, silenced, no_active_alert).",
		},
		[]string{"reason"},
	)
)

// Router dispatches alerts to configured external channels with dedupe,
// silence windows, and recovery notifications.
type Router struct {
	mu           sync.Mutex
	cfg          Config
	client       *http.Client
	now          func() time.Time
	emailSender  EmailSender
	activeAlerts map[string]time.Time
}

// New constructs a Router. When cfg.Enabled is false (the default), all
// Notify/Resolve calls are zero-cost no-ops.
func New(cfg Config) *Router {
	if cfg.DedupeWindow <= 0 {
		cfg.DedupeWindow = 5 * time.Minute
	}
	if cfg.HTTPTimeout <= 0 {
		cfg.HTTPTimeout = 5 * time.Second
	}
	return &Router{
		cfg:          cfg,
		client:       &http.Client{Timeout: cfg.HTTPTimeout},
		now:          time.Now,
		emailSender:  defaultSMTPSender,
		activeAlerts: make(map[string]time.Time),
	}
}

// ConfigFromEnv builds a Router Config from environment variables.
// Enabled defaults to false unless LLM_GATEWAY_ALERT_ROUTER_ENABLED is truthy.
func ConfigFromEnv() Config {
	cfg := Config{
		Enabled:      parseBoolEnv("LLM_GATEWAY_ALERT_ROUTER_ENABLED"),
		DedupeWindow: 5 * time.Minute,
		HTTPTimeout:  5 * time.Second,
	}
	if raw := strings.TrimSpace(os.Getenv("LLM_GATEWAY_ALERT_DEDUPE_WINDOW")); raw != "" {
		if d, err := time.ParseDuration(raw); err == nil && d > 0 {
			cfg.DedupeWindow = d
		}
	}
	if u := strings.TrimSpace(os.Getenv("LLM_GATEWAY_ALERT_FEISHU_WEBHOOK")); u != "" {
		cfg.Channels = append(cfg.Channels, ChannelConfig{Name: "feishu", Type: ChannelFeishu, Enabled: true, WebhookURL: u})
	}
	if u := strings.TrimSpace(os.Getenv("LLM_GATEWAY_ALERT_WECOM_WEBHOOK")); u != "" {
		cfg.Channels = append(cfg.Channels, ChannelConfig{Name: "wecom", Type: ChannelWeCom, Enabled: true, WebhookURL: u})
	}
	if u := strings.TrimSpace(os.Getenv("LLM_GATEWAY_ALERT_DINGTALK_WEBHOOK")); u != "" {
		cfg.Channels = append(cfg.Channels, ChannelConfig{Name: "dingtalk", Type: ChannelDingTalk, Enabled: true, WebhookURL: u})
	}
	if u := strings.TrimSpace(os.Getenv("LLM_GATEWAY_ALERT_WEBHOOK_URL")); u != "" {
		cfg.Channels = append(cfg.Channels, ChannelConfig{Name: "webhook", Type: ChannelWebhook, Enabled: true, WebhookURL: u})
	}
	if host := strings.TrimSpace(os.Getenv("LLM_GATEWAY_ALERT_SMTP_HOST")); host != "" {
		port := 587
		if p, err := strconv.Atoi(strings.TrimSpace(os.Getenv("LLM_GATEWAY_ALERT_SMTP_PORT"))); err == nil && p > 0 {
			port = p
		}
		var to []string
		for _, addr := range strings.Split(os.Getenv("LLM_GATEWAY_ALERT_EMAIL_TO"), ",") {
			if s := strings.TrimSpace(addr); s != "" {
				to = append(to, s)
			}
		}
		if len(to) > 0 {
			cfg.Channels = append(cfg.Channels, ChannelConfig{
				Name:     "email",
				Type:     ChannelEmail,
				Enabled:  true,
				SMTPHost: host,
				SMTPPort: port,
				SMTPUser: strings.TrimSpace(os.Getenv("LLM_GATEWAY_ALERT_SMTP_USER")),
				SMTPPass: os.Getenv("LLM_GATEWAY_ALERT_SMTP_PASS"),
				From:     strings.TrimSpace(os.Getenv("LLM_GATEWAY_ALERT_EMAIL_FROM")),
				To:       to,
			})
		}
	}
	if raw := strings.TrimSpace(os.Getenv("LLM_GATEWAY_ALERT_SILENCE_UNTIL")); raw != "" {
		if t, err := time.Parse(time.RFC3339, raw); err == nil {
			cfg.Silences = append(cfg.Silences, SilenceRule{Name: "env-silence", End: t})
		}
	}
	return cfg
}

// Enabled reports whether external routing is active with at least one enabled channel.
func (r *Router) Enabled() bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.cfg.Enabled {
		return false
	}
	for _, ch := range r.cfg.Channels {
		if ch.Enabled {
			return true
		}
	}
	return false
}

// SetClock overrides the time source (for deterministic tests).
func (r *Router) SetClock(fn func() time.Time) {
	if r == nil || fn == nil {
		return
	}
	r.mu.Lock()
	r.now = fn
	r.mu.Unlock()
}

// SetEmailSender overrides SMTP delivery (for tests).
func (r *Router) SetEmailSender(fn EmailSender) {
	if r == nil || fn == nil {
		return
	}
	r.mu.Lock()
	r.emailSender = fn
	r.mu.Unlock()
}

// AddSilence adds a runtime silence rule.
func (r *Router) AddSilence(rule SilenceRule) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.cfg.Silences = append(r.cfg.Silences, rule)
	r.mu.Unlock()
}

// Notify evaluates dedupe/silence rules and dispatches an alert (or recovery
// notification when alert.Resolved is true) to all enabled channels.
func (r *Router) Notify(ctx context.Context, alert Alert) DispatchResult {
	if r == nil {
		return DispatchResult{SuppressedReason: "disabled"}
	}

	r.mu.Lock()
	if !r.cfg.Enabled {
		r.mu.Unlock()
		return DispatchResult{SuppressedReason: "disabled"}
	}
	now := r.now()
	if alert.FiredAt.IsZero() {
		alert.FiredAt = now
	}
	if alert.Severity == "" {
		alert.Severity = SeverityWarning
	}
	key := strings.TrimSpace(alert.Key)
	if key == "" {
		key = alert.Source + ":" + alert.Title
	}
	alert.Key = key

	var channels []ChannelConfig
	for _, ch := range r.cfg.Channels {
		if ch.Enabled {
			channels = append(channels, ch)
		}
	}
	if len(channels) == 0 {
		r.mu.Unlock()
		alertSuppressedTotal.WithLabelValues("no_channels").Inc()
		return DispatchResult{SuppressedReason: "no_channels"}
	}

	if alert.Resolved {
		if _, wasActive := r.activeAlerts[key]; !wasActive {
			r.mu.Unlock()
			alertSuppressedTotal.WithLabelValues("no_active_alert").Inc()
			return DispatchResult{SuppressedReason: "no_active_alert"}
		}
		delete(r.activeAlerts, key)
	} else {
		for _, rule := range r.cfg.Silences {
			if rule.Matches(alert, now) {
				r.mu.Unlock()
				alertSuppressedTotal.WithLabelValues("silenced").Inc()
				return DispatchResult{SuppressedReason: "silenced"}
			}
		}
		if lastSent, exists := r.activeAlerts[key]; exists && now.Sub(lastSent) < r.cfg.DedupeWindow {
			r.mu.Unlock()
			alertSuppressedTotal.WithLabelValues("dedupe").Inc()
			return DispatchResult{SuppressedReason: "dedupe"}
		}
		r.activeAlerts[key] = now
	}
	emailSender := r.emailSender
	client := r.client
	r.mu.Unlock()

	results := make([]ChannelResult, 0, len(channels))
	anySent := false
	for _, ch := range channels {
		err := sendChannel(ctx, client, emailSender, ch, alert)
		cr := ChannelResult{
			Channel: ch.Name,
			Type:    string(ch.Type),
			Sent:    err == nil,
		}
		if err != nil {
			cr.Error = err.Error()
			alertDispatchedTotal.WithLabelValues(string(ch.Type), "error").Inc()
		} else {
			anySent = true
			alertDispatchedTotal.WithLabelValues(string(ch.Type), "ok").Inc()
		}
		results = append(results, cr)
	}

	return DispatchResult{
		Dispatched: anySent,
		Results:    results,
	}
}

// Resolve sends a recovery notification if the alert key is currently active.
func (r *Router) Resolve(ctx context.Context, key, title, message string) DispatchResult {
	return r.Notify(ctx, Alert{
		Key:      key,
		Title:    title,
		Message:  message,
		Severity: SeverityInfo,
		Resolved: true,
	})
}

func formatAlertText(a Alert) string {
	prefix := fmt.Sprintf("[%s]", strings.ToUpper(a.Severity))
	if a.Resolved {
		prefix = "[RESOLVED]"
	}
	var b strings.Builder
	b.WriteString(prefix)
	b.WriteString(" ")
	b.WriteString(a.Title)
	if a.Message != "" {
		b.WriteString("\n")
		b.WriteString(a.Message)
	}
	if a.Source != "" {
		b.WriteString("\nsource=")
		b.WriteString(a.Source)
	}
	if a.Key != "" {
		b.WriteString(" key=")
		b.WriteString(a.Key)
	}
	return b.String()
}

func sendChannel(ctx context.Context, client *http.Client, emailSender EmailSender, ch ChannelConfig, a Alert) error {
	switch ch.Type {
	case ChannelFeishu:
		payload := map[string]any{
			"msg_type": "text",
			"content":  map[string]string{"text": formatAlertText(a)},
		}
		return postJSON(ctx, client, ch.WebhookURL, ch.Headers, payload)
	case ChannelWeCom:
		payload := map[string]any{
			"msgtype": "text",
			"text":    map[string]string{"content": formatAlertText(a)},
		}
		return postJSON(ctx, client, ch.WebhookURL, ch.Headers, payload)
	case ChannelDingTalk:
		payload := map[string]any{
			"msgtype": "text",
			"text":    map[string]string{"content": formatAlertText(a)},
		}
		return postJSON(ctx, client, ch.WebhookURL, ch.Headers, payload)
	case ChannelWebhook:
		return postJSON(ctx, client, ch.WebhookURL, ch.Headers, a)
	case ChannelEmail:
		if ch.WebhookURL != "" {
			return postJSON(ctx, client, ch.WebhookURL, ch.Headers, map[string]any{
				"subject": formatEmailSubject(a),
				"body":    formatAlertText(a),
				"to":      ch.To,
			})
		}
		if emailSender == nil {
			return errors.New("email sender not configured")
		}
		return emailSender(ctx, ch, formatEmailSubject(a), formatAlertText(a))
	default:
		return fmt.Errorf("unsupported alert channel type: %s", ch.Type)
	}
}

func formatEmailSubject(a Alert) string {
	if a.Resolved {
		return "[RESOLVED] " + a.Title
	}
	return fmt.Sprintf("[%s] %s", strings.ToUpper(a.Severity), a.Title)
}

func postJSON(ctx context.Context, client *http.Client, url string, headers map[string]string, payload any) error {
	if strings.TrimSpace(url) == "" {
		return errors.New("webhook_url is empty")
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("webhook returned HTTP %d", resp.StatusCode)
	}
	return nil
}

func defaultSMTPSender(_ context.Context, ch ChannelConfig, subject, body string) error {
	if ch.SMTPHost == "" || len(ch.To) == 0 {
		return errors.New("smtp_host and to recipients are required")
	}
	port := ch.SMTPPort
	if port <= 0 {
		port = 587
	}
	from := ch.From
	if from == "" {
		from = ch.SMTPUser
	}
	addr := fmt.Sprintf("%s:%d", ch.SMTPHost, port)
	var auth smtp.Auth
	if ch.SMTPUser != "" {
		auth = smtp.PlainAuth("", ch.SMTPUser, ch.SMTPPass, ch.SMTPHost)
	}
	msg := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\n%s",
		from, strings.Join(ch.To, ","), subject, body)
	return smtp.SendMail(addr, auth, from, ch.To, []byte(msg))
}

func parseBoolEnv(name string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}
