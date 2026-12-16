package casdoor

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Client is a Casdoor HTTP client without external SDK dependencies.
//
// ★ 2026-12-16（Casdoor 分支审计轮）★ **凭据传递形态的收口**：
// 原实现把 clientSecret 拼进 URL query（`?clientId=…&clientSecret=…`）⇒
// ⇒ secret 会进 nginx / 网关 / 代理的访问日志 ⇒ ⇒ 一旦日志外泄即等于凭据泄漏。
// ⇒ ⇒ 现改为 **HTTP Basic**（`req.SetBasicAuth(clientID, clientSecret)`）⇒
// ⇒ ★ 与仓内既有 provider（pkg/authplugin/casdoor/approval_provider.go:588）
// ★ 与官方 SDK（casdoorsdk/util.go:129 `req.SetBasicAuth`）**同形态** ⇒
// ⇒ ★ secret 不再出现在 URL 里 ⇒ 不进任何访问日志。
type Client struct {
	endpoint     string
	clientID     string
	clientSecret string
	httpClient   *http.Client
}

// Organization represents a Casdoor organization structure.
type Organization struct {
	Owner       string   `json:"owner"`
	Name        string   `json:"name"`
	CreatedTime string   `json:"createdTime"`
	DisplayName string   `json:"displayName"`
	WebsiteURL  string   `json:"websiteUrl"`
	Tags        []string `json:"tags"`
}

// User represents a Casdoor user structure.
type User struct {
	Owner       string `json:"owner"`
	Name        string `json:"name"`
	CreatedTime string `json:"createdTime"`
	UpdatedTime string `json:"updatedTime"`
	DisplayName string `json:"displayName"`
	Email       string `json:"email"`
	Phone       string `json:"phone"`
	IsAdmin     bool   `json:"isAdmin"`
	IsForbidden bool   `json:"isForbidden"`
}

// NewClient creates a new Casdoor client.
func NewClient(endpoint, clientID, clientSecret string) *Client {
	return &Client{
		endpoint:     strings.TrimRight(endpoint, "/"),
		clientID:     clientID,
		clientSecret: clientSecret,
		httpClient:   &http.Client{Timeout: 15 * time.Second},
	}
}

// SetHTTPClient replaces the underlying HTTP client.
//
// ★ 只给测试用（httptest server）—— 生产路径走 NewClient 的默认 15s 超时客户端。
func (c *Client) SetHTTPClient(hc *http.Client) {
	if hc != nil {
		c.httpClient = hc
	}
}

// doGet 统一发一次 GET 并解析 Casdoor 的 {status,msg,data} 信封。
//
// ★ 凭据走 Basic头（★ 不进 URL ⇒ 不进访问日志 ★）。
func (c *Client) doGet(ctx context.Context, apiURL string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	if c.clientID != "" || c.clientSecret != "" {
		req.SetBasicAuth(c.clientID, c.clientSecret)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("execute request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	var envelope struct {
		Status string          `json:"status"`
		Msg    string          `json:"msg"`
		Data   json.RawMessage `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&envelope); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	if envelope.Status != "ok" {
		return fmt.Errorf("casdoor error: %s", envelope.Msg)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(envelope.Data, out); err != nil {
		return fmt.Errorf("decode data: %w", err)
	}
	return nil
}

// GetOrganizations fetches all organizations from Casdoor.
// API: GET /api/get-organizations?owner=admin（凭据走 Basic 头）
func (c *Client) GetOrganizations(ctx context.Context) ([]Organization, error) {
	apiURL := fmt.Sprintf("%s/api/get-organizations?owner=admin", c.endpoint)

	var orgs []Organization
	if err := c.doGet(ctx, apiURL, &orgs); err != nil {
		return nil, err
	}
	return orgs, nil
}

// GetOrganization fetches a single organization by name.
// API: GET /api/get-organization?id=<orgName>/0（凭据走 Basic 头）
//
// ★ 2026-12-16（Casdoor 分支审计轮）★ **id 形态按仓内实测口径**：
// 仓内两处已在真机验过的同口径实现 ——
// ① admin/plugin_config_casdoor_probe.go:129（探针端点）
// ② admin/auth_config.go（分支提交 07864eeb33 的修正：Casdoor v2.63 无
//
//	GET /api/get-app、client 凭据可访问的组织探活通道是
//	/api/get-organization?id=<org>/0）
//
// ⇒ ⇒ 本实现与它们**保持一致**（★ 不改成 SDK 的 `admin/<name>` 形态 ——
// ★ 那是 casdoorsdk 的 owner/name 约定、★ 与本仓实测口径不同 ★）。
func (c *Client) GetOrganization(ctx context.Context, orgName string) (*Organization, error) {
	apiURL := fmt.Sprintf("%s/api/get-organization?id=%s/0", c.endpoint, url.QueryEscape(orgName))

	var org Organization
	if err := c.doGet(ctx, apiURL, &org); err != nil {
		return nil, err
	}
	return &org, nil
}

// GetUsers fetches all users from a specific organization.
// API: GET /api/get-users?owner=orgName（凭据走 Basic 头）
func (c *Client) GetUsers(ctx context.Context, orgName string) ([]User, error) {
	apiURL := fmt.Sprintf("%s/api/get-users?owner=%s", c.endpoint, url.QueryEscape(orgName))

	var users []User
	if err := c.doGet(ctx, apiURL, &users); err != nil {
		return nil, err
	}
	return users, nil
}

// GetUser fetches a specific user by username and organization.
// API: GET /api/get-user?id=orgName/username（凭据走 Basic 头）
func (c *Client) GetUser(ctx context.Context, orgName, username string) (*User, error) {
	apiURL := fmt.Sprintf("%s/api/get-user?id=%s/%s", c.endpoint,
		url.QueryEscape(orgName), url.QueryEscape(username))

	var user User
	if err := c.doGet(ctx, apiURL, &user); err != nil {
		return nil, err
	}
	return &user, nil
}
