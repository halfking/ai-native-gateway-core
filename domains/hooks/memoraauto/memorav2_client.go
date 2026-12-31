package memoraauto

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// SessionIngester abstracts session ingest writers (kxmemory / Memora v2 / fakes).
type SessionIngester interface {
	IngestSession(ctx context.Context, req *SessionIngestRequest) (*SessionIngestResponse, error)
}

var (
	_ SessionIngester = (*KxmemoryClient)(nil)
	_ SessionIngester = (*MemoraV2Client)(nil)
)

const (
	memoraV2DefaultIssuer   = "memora"
	memoraV2DefaultAudience = "memora-api"
	memoraV2DefaultTenant   = "default"
	memoraV2DefaultActor    = "local-ops"
	memoraV2TokenTTL        = 10 * time.Minute
)

// MemoraV2Client writes idle-session triggers to Memora v2 memories/ingest.
//
// Contract mirrors internal/prompt-optimizer/memora (stdlib HMAC JWT).
// This path records an idle-trigger breadcrumb (session_summary), not a full LLM summary.
type MemoraV2Client struct {
	baseURL    string
	secret     string
	issuer     string
	audience   string
	tenantID   string
	actorID    string
	projectID  string
	httpClient *http.Client

	tokenMu  sync.Mutex
	token    string
	tokenExp time.Time
}

func NewMemoraV2Client(cfg MemoraV2Config, timeout time.Duration) (*MemoraV2Client, error) {
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		return nil, fmt.Errorf("memora_v2: base_url is required")
	}
	if strings.TrimSpace(cfg.JWTSecret) == "" {
		return nil, fmt.Errorf("memora_v2: jwt_secret is required")
	}
	if strings.TrimSpace(cfg.ProjectID) == "" {
		return nil, fmt.Errorf("memora_v2: project_id is required")
	}
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	issuer := strings.TrimSpace(cfg.Issuer)
	if issuer == "" {
		issuer = memoraV2DefaultIssuer
	}
	audience := strings.TrimSpace(cfg.Audience)
	if audience == "" {
		audience = memoraV2DefaultAudience
	}
	tenant := strings.TrimSpace(cfg.TenantID)
	if tenant == "" {
		tenant = memoraV2DefaultTenant
	}
	actor := strings.TrimSpace(cfg.ActorID)
	if actor == "" {
		actor = memoraV2DefaultActor
	}
	return &MemoraV2Client{
		baseURL:    base,
		secret:     cfg.JWTSecret,
		issuer:     issuer,
		audience:   audience,
		tenantID:   tenant,
		actorID:    actor,
		projectID:  strings.TrimSpace(cfg.ProjectID),
		httpClient: &http.Client{Timeout: timeout},
	}, nil
}

type memoraV2IngestBody struct {
	ProjectID    string               `json:"project_id"`
	SourceSystem string               `json:"source_system"`
	Items        []memoraV2IngestItem `json:"items"`
}

type memoraV2IngestItem struct {
	SourceType     string         `json:"source_type"`
	SourceID       string         `json:"source_id"`
	ContentPreview string         `json:"content_preview"`
	Tags           []string       `json:"tags,omitempty"`
	Metadata       map[string]any `json:"metadata,omitempty"`
}

type memoraV2Envelope struct {
	OK    bool            `json:"ok"`
	Data  json.RawMessage `json:"data"`
	Error *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func (c *MemoraV2Client) IngestSession(ctx context.Context, req *SessionIngestRequest) (*SessionIngestResponse, error) {
	if req == nil {
		return nil, fmt.Errorf("request is nil")
	}
	if req.SessionKey == "" {
		return nil, fmt.Errorf("session_key is required")
	}
	tenant := req.TenantID
	if tenant == "" {
		tenant = c.tenantID
	}

	preview := fmt.Sprintf(
		"llm-gateway memoraauto idle trigger: session=%s task=%s tenant=%s",
		req.SessionKey, req.TaskID, tenant,
	)
	meta := map[string]any{
		"session_key": req.SessionKey,
		"task_id":     req.TaskID,
		"tenant_id":   tenant,
		"source":      "memoraauto",
		"kind":        "idle_trigger",
	}
	for k, v := range req.Metadata {
		meta[k] = v
	}

	body := memoraV2IngestBody{
		ProjectID:    c.projectID,
		SourceSystem: "llm-gateway-memoraauto",
		Items: []memoraV2IngestItem{{
			SourceType:     "session_summary",
			SourceID:       req.SessionKey,
			ContentPreview: preview,
			Tags:           []string{"memoraauto", "idle_trigger"},
			Metadata:       meta,
		}},
	}

	idem := "memoraauto-idle-" + req.SessionKey
	corr := idem
	if req.TaskID != "" {
		idem = idem + "-" + req.TaskID
	}

	var env memoraV2Envelope
	if err := c.do(ctx, http.MethodPost, "/api/v2/memories/ingest", body, map[string]string{
		"Idempotency-Key":  idem,
		"X-Correlation-ID": corr,
	}, &env); err != nil {
		return nil, err
	}
	if env.Error != nil {
		return &SessionIngestResponse{Success: false, Message: env.Error.Message}, fmt.Errorf("memora_v2 error %s: %s", env.Error.Code, env.Error.Message)
	}
	return &SessionIngestResponse{Success: true, Message: "ingested", JobID: idem}, nil
}

func (c *MemoraV2Client) do(ctx context.Context, method, path string, body any, headers map[string]string, out *memoraV2Envelope) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("marshal: %w", err)
	}
	httpReq, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("X-Project-ID", c.projectID)
	token, err := c.serviceToken(time.Now().UTC())
	if err != nil {
		return err
	}
	httpReq.Header.Set("Authorization", "Bearer "+token)
	for k, v := range headers {
		httpReq.Header.Set(k, v)
	}

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("read response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("http error %d: %s", resp.StatusCode, string(respBody))
	}
	if err := json.Unmarshal(respBody, out); err != nil {
		return fmt.Errorf("unmarshal response: %w", err)
	}
	return nil
}

func (c *MemoraV2Client) serviceToken(now time.Time) (string, error) {
	c.tokenMu.Lock()
	defer c.tokenMu.Unlock()
	if c.token != "" && now.Before(c.tokenExp.Add(-30*time.Second)) {
		return c.token, nil
	}
	header := base64.RawURLEncoding.EncodeToString([]byte("{\"alg\":\"HS256\",\"typ\":\"JWT\"}"))
	claims := map[string]any{
		"iss":        c.issuer,
		"aud":        c.audience,
		"sub":        "llm-gateway-memoraauto",
		"tenant_id":  c.tenantID,
		"actor_id":   c.actorID,
		"actor_type": "service",
		"scope":      "memory.read memory.write",
		"exp":        now.Add(memoraV2TokenTTL).Unix(),
		"iat":        now.Unix(),
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", fmt.Errorf("marshal claims: %w", err)
	}
	payloadPart := base64.RawURLEncoding.EncodeToString(payload)
	signing := header + "." + payloadPart
	mac := hmac.New(sha256.New, []byte(c.secret))
	_, _ = mac.Write([]byte(signing))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	token := signing + "." + sig
	c.token = token
	c.tokenExp = now.Add(memoraV2TokenTTL)
	return token, nil
}

// disabledIngester 在显式选择 memora_v2 但配置不完整时使用。
// 不回落到 kxmemory，避免把会话写到操作者没有选择的旧接口。
type disabledIngester struct {
	reason error
}

func (d disabledIngester) IngestSession(context.Context, *SessionIngestRequest) (*SessionIngestResponse, error) {
	if d.reason == nil {
		return nil, fmt.Errorf("memoraauto: memora_v2 ingest disabled")
	}
	return nil, fmt.Errorf("memoraauto: memora_v2 ingest disabled: %w", d.reason)
}
