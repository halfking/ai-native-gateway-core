package analysis

import (
	"strings"
	"testing"
)

// 2026-12-20（211 日志取证轮）：analysis 上游错误**必须带响应体摘要**。
//
// ★ 211 在役 24h 内 151 次「analysis upstream HTTP 400」全部不可诊断：
//
//	旧实现 authStatusError(status) 丢弃 responseBody，
//	既看不出是参数被拒（response_format / max_tokens / 模型名），
//	也看不出是配额还是协议问题。
//	本轮真机复现时同一 payload 有时 200、有时 400
//	⇒ 恰恰说明「没有响应体」让间歇性参数错误无法定位。
//
// ★ 既有契约必须保持：前缀「analysis upstream HTTP %d」不变，
//	isAuthStatus 仍能识别 401/403。

func TestAuthStatusErrorKeepsPrefixAndCarriesBody(t *testing.T) {
	tests := []struct {
		name       string
		status     int
		body       string
		wantPrefix string
		wantBody   string
	}{
		{
			name:       "400 参数被拒必须带上游原文",
			status:     400,
			body:       `{"error":{"message":"response_format is not supported for this model"}}`,
			wantPrefix: "analysis upstream HTTP 400",
			wantBody:   "response_format is not supported",
		},
		{
			name:       "401 仍带 (auth) 标记",
			status:     401,
			body:       `{"error":"invalid api key"}`,
			wantPrefix: "analysis upstream HTTP 401 (auth)",
			wantBody:   "invalid api key",
		},
		{
			name:       "403 仍带 (auth) 标记",
			status:     403,
			body:       `{"detail":"Authorization failed"}`,
			wantPrefix: "analysis upstream HTTP 403 (auth)",
			wantBody:   "Authorization failed",
		},
		{
			name:       "空响应体退回既有形态",
			status:     503,
			body:       "",
			wantPrefix: "analysis upstream HTTP 503",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := authStatusError(tt.status, []byte(tt.body))
			if err == nil {
				t.Fatal("authStatusError 必须返回非 nil 错误")
			}
			msg := err.Error()
			if !strings.Contains(msg, tt.wantPrefix) {
				t.Fatalf("既有契约前缀丢失：got=%q want 前缀=%q", msg, tt.wantPrefix)
			}
			if tt.wantBody != "" && !strings.Contains(msg, tt.wantBody) {
				t.Fatalf("上游响应体摘要丢失：got=%q want 含=%q", msg, tt.wantBody)
			}
		})
	}
}

func TestAuthStatusErrorCollapsesMultilineAndBoundsLength(t *testing.T) {
	body := "<html>\n  <body>\n    <h1>502 Bad Gateway</h1>\n  </body>\n</html>\n" +
		strings.Repeat("x", 4096)
	msg := authStatusError(502, []byte(body)).Error()

	if strings.ContainsAny(msg, "\n\r\t") {
		t.Fatalf("错误串必须是单行（避免上游错误页灌爆日志）：got=%q", msg)
	}
	if len(msg) > maxAnalysisErrorBodyExcerpt+128 {
		t.Fatalf("错误串未按上限截断：len=%d", len(msg))
	}
	if !strings.Contains(msg, "502 Bad Gateway") {
		t.Fatalf("摘要应保留可读正文：got=%q", msg)
	}
}

func TestIsAuthStatusStillRecognizesAuthFailures(t *testing.T) {
	for _, status := range []int{401, 403} {
		err := authStatusError(status, []byte(`{"detail":"nope"}`))
		if !isAuthStatus(err) {
			t.Fatalf("带响应体后 isAuthStatus 失效（status=%d）：%v", status, err)
		}
	}
	if isAuthStatus(authStatusError(400, []byte(`{"detail":"bad param"}`))) {
		t.Fatal("400 不得被误判为认证面失败（否则会触发备选 key 重试）")
	}
}
