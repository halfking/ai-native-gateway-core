package casdoor

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// ── 判据①：★ client secret 绝不出现在 URL 里 ★ ──────────────────────
//
// ★ 背景（2026-12-16 Casdoor 分支审计轮）：★ 原实现把 clientSecret 拼进
// ★ query（`?clientId=…&clientSecret=…`）⇒ ⇒ secret 进访问日志 ⇒ ⇒
// ★ 一旦日志外泄即等于凭据泄漏。
// ⇒ ⇒ 本门钉住「★ 请求 URL 里不得出现 secret ★」＋「★ 凭据走 Basic 头 ★」。
func TestClientSecretNeverAppearsInURL(t *testing.T) {
	const secret = "super-secret-value-should-not-be-in-url"

	var gotURL string
	var gotAuthHeader string
	var gotBasicUser string
	var gotBasicPass string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotURL = r.URL.String()
		gotAuthHeader = r.Header.Get("Authorization")
		gotBasicUser, gotBasicPass, _ = r.BasicAuth()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "ok",
			"msg":    "",
			"data":   []Organization{},
		})
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "llm-gateway-bff", secret)
	if _, err := c.GetOrganizations(context.Background()); err != nil {
		t.Fatalf("GetOrganizations: %v", err)
	}

	if strings.Contains(gotURL, secret) {
		t.Fatalf("★ 请求 URL 里出现了 client secret ⇒ ⇒ secret 会进访问日志 ⇒ ⇒ 门红：%s", gotURL)
	}
	if strings.Contains(gotURL, "clientSecret") {
		t.Fatalf("★ 请求 URL 里带 clientSecret 参数 ⇒ ⇒ 门红：%s", gotURL)
	}

	// 凭据必须走 Basic 头。
	if !strings.HasPrefix(gotAuthHeader, "Basic ") {
		t.Fatalf("★ Authorization 头不是 Basic（实际 %q）⇒ ⇒ 凭据没走 Basic ⇒ ⇒ 门红", gotAuthHeader)
	}
	if gotBasicUser != "llm-gateway-bff" {
		t.Errorf("★ Basic 用户名 = %q，期望 llm-gateway-bff", gotBasicUser)
	}
	if gotBasicPass != secret {
		t.Errorf("★ Basic 口令与 client_secret 不一致 ⇒ ⇒ 门红")
	}
	// Basic 头里应是 base64(clientID:secret) ⇒ 解出来必须逐字等于 secret。
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(gotAuthHeader, "Basic "))
	if err != nil {
		t.Fatalf("Basic 头不是合法 base64：%v", err)
	}
	if !strings.HasSuffix(string(raw), ":"+secret) {
		t.Fatalf("★ Basic 头载荷里没有原样 secret ⇒ ⇒ 门红：%q", string(raw))
	}
}

// ── 判据②：★ URL 只带业务参数（owner / id）★ ─────────────────────────
func TestClientURLCarriesOnlyBusinessParams(t *testing.T) {
	cases := []struct {
		name string
		call func(*Client) error
		want []string
	}{
		{
			name: "get-organizations",
			call: func(c *Client) error { _, err := c.GetOrganizations(context.Background()); return err },
			want: []string{"owner=admin"},
		},
		{
			name: "get-users",
			call: func(c *Client) error { _, err := c.GetUsers(context.Background(), "built-in"); return err },
			want: []string{"owner=built-in"},
		},
		{
			name: "get-organization",
			call: func(c *Client) error { _, err := c.GetOrganization(context.Background(), "built-in"); return err },
			want: []string{"id=built-in/0"},
		},
		{
			name: "get-user",
			call: func(c *Client) error { _, err := c.GetUser(context.Background(), "built-in", "admin"); return err },
			want: []string{"id=built-in/admin"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotURL string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotURL = r.URL.String()
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"status":"ok","msg":"","data":null}`))
			}))
			defer srv.Close()

			c := NewClient(srv.URL, "cid", "csecret")
			_ = tc.call(c)

			for _, w := range tc.want {
				if !strings.Contains(gotURL, w) {
					t.Errorf("★ URL %s 里缺业务参数 %q", gotURL, w)
				}
			}
			if strings.Contains(gotURL, "csecret") || strings.Contains(gotURL, "cid=") {
				t.Errorf("★ URL 里带了凭据参数 ⇒ ⇒ 门红：%s", gotURL)
			}
		})
	}
}

// ── 判据③：★ Casdoor 信封的非 ok 状态必须变成错误 ★ ──────────────────
func TestClientSurfacesCasdoorErrorEnvelope(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"error","msg":"unauthorized client","data":null}`))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "cid", "csecret")
	_, err := c.GetOrganizations(context.Background())
	if err == nil {
		t.Fatalf("★ Casdoor 返回 status=error 时必须报错 ⇒ ⇒ 门红（静默返回空列表 = 假绿）")
	}
	if !strings.Contains(err.Error(), "unauthorized client") {
		t.Errorf("★ 错误里丢了 Casdoor 的 msg（实际 %q）", err.Error())
	}
}

// ── 判据④：★ HTTP 非 200 必须报错 ★ ────────────────────────────────
func TestClientFailsOnNon200(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "cid", "csecret")
	if _, err := c.GetUsers(context.Background(), "built-in"); err == nil {
		t.Fatalf("★ HTTP 403 时必须报错 ⇒ ⇒ 门红")
	}
}
