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
// Follows Memora's proven implementation pattern (internal/casdoor/client.go).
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

// GetOrganizations fetches all organizations from Casdoor.
// API: GET /api/get-organizations?owner=admin&clientId=xxx&clientSecret=xxx
func (c *Client) GetOrganizations(ctx context.Context) ([]Organization, error) {
	apiURL := fmt.Sprintf("%s/api/get-organizations?owner=admin&clientId=%s&clientSecret=%s",
		c.endpoint,
		url.QueryEscape(c.clientID),
		url.QueryEscape(c.clientSecret))

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("execute request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	var envelope struct {
		Status string         `json:"status"`
		Msg    string         `json:"msg"`
		Data   []Organization `json:"data"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&envelope); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}

	if envelope.Status != "ok" {
		return nil, fmt.Errorf("casdoor error: %s", envelope.Msg)
	}

	return envelope.Data, nil
}

// GetOrganization fetches a single organization by name.
// API: GET /api/get-organization?id=orgName/0&clientId=xxx&clientSecret=xxx
func (c *Client) GetOrganization(ctx context.Context, orgName string) (*Organization, error) {
	apiURL := fmt.Sprintf("%s/api/get-organization?id=%s/0&clientId=%s&clientSecret=%s",
		c.endpoint,
		url.QueryEscape(orgName),
		url.QueryEscape(c.clientID),
		url.QueryEscape(c.clientSecret))

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("execute request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	var envelope struct {
		Status string        `json:"status"`
		Msg    string        `json:"msg"`
		Data   *Organization `json:"data"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&envelope); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}

	if envelope.Status != "ok" {
		return nil, fmt.Errorf("casdoor error: %s", envelope.Msg)
	}

	return envelope.Data, nil
}

// GetUsers fetches all users from a specific organization.
// API: GET /api/get-users?owner=orgName&clientId=xxx&clientSecret=xxx
func (c *Client) GetUsers(ctx context.Context, orgName string) ([]User, error) {
	apiURL := fmt.Sprintf("%s/api/get-users?owner=%s&clientId=%s&clientSecret=%s",
		c.endpoint,
		url.QueryEscape(orgName),
		url.QueryEscape(c.clientID),
		url.QueryEscape(c.clientSecret))

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("execute request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	var envelope struct {
		Status string `json:"status"`
		Msg    string `json:"msg"`
		Data   []User `json:"data"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&envelope); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}

	if envelope.Status != "ok" {
		return nil, fmt.Errorf("casdoor error: %s", envelope.Msg)
	}

	return envelope.Data, nil
}

// GetUser fetches a specific user by username and organization.
// API: GET /api/get-user?id=orgName/username&clientId=xxx&clientSecret=xxx
func (c *Client) GetUser(ctx context.Context, orgName, username string) (*User, error) {
	apiURL := fmt.Sprintf("%s/api/get-user?id=%s/%s&clientId=%s&clientSecret=%s",
		c.endpoint,
		url.QueryEscape(orgName),
		url.QueryEscape(username),
		url.QueryEscape(c.clientID),
		url.QueryEscape(c.clientSecret))

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("execute request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	var envelope struct {
		Status string `json:"status"`
		Msg    string `json:"msg"`
		Data   *User  `json:"data"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&envelope); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}

	if envelope.Status != "ok" {
		return nil, fmt.Errorf("casdoor error: %s", envelope.Msg)
	}

	return envelope.Data, nil
}
