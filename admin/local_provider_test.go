package admin

import (
	"strings"
	"testing"
)

// 2026-09-07 本地托管供应商（migration 671）辅助逻辑测试。

func TestIsLocalKind(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"local", true},
		{"Local", true},
		{" LOCAL ", true},
		{"cloud", false},
		{"", false},
		{"local-provider", false},
	}
	for _, c := range cases {
		if got := isLocalKind(c.in); got != c.want {
			t.Errorf("isLocalKind(%q) = %v, want %v", c.in, got, c.want)
		}
	}
}

func TestValidateLocalBaseURL(t *testing.T) {
	valid := []string{
		"http://127.0.0.1:11434/v1",
		"http://localhost:8080/v1",
		"http://192.168.31.28:8080/v1",
		"http://10.0.0.5:8000/v1",
		"http://172.16.0.9:8000/v1",
		"http://172.31.255.255:8000/v1",
		"http://host.docker.internal:8080/v1",
		"https://127.0.0.1:8080/v1",
		"http://[::1]:8080/v1",      // IPv6 回环
		"http://[fd00::1]:8080/v1",  // IPv6 ULA
		"http://127.8.8.8:11434/v1", // 回环段非 .0.0.1 字面值
	}
	for _, u := range valid {
		if msg := validateLocalBaseURL(u); msg != "" {
			t.Errorf("validateLocalBaseURL(%q) rejected: %s", u, msg)
		}
	}

	invalid := []string{
		"",
		"not-a-url",
		"ftp://127.0.0.1:8080",
		"https://api.openai.com/v1",    // 公网端点不允许
		"http://8.136.114.245:8080/v1", // 公网 IP 不允许
		"http://172.32.0.1:8000/v1",    // 172.32 超出私网段
		// 2026-09-07 审计：字符串前缀匹配放行伪私网主机名（SSRF 面），必须拒绝。
		"http://10.evil.com:8080/v1",
		"http://192.168.attacker.tld:8080/v1",
		"http://172.16.evil.com:8000/v1",
		"http://metadata.google.internal/v1", // 云 metadata 端点
		"http://169.254.169.254/latest",      // 云 metadata IP（链路本地不放行）
		"http://0.0.0.0:8000/v1",             // 未指定地址
	}
	for _, u := range invalid {
		if msg := validateLocalBaseURL(u); msg == "" {
			t.Errorf("validateLocalBaseURL(%q) should be rejected", u)
		}
	}
}

func TestLocalNoKeyPlaceholder(t *testing.T) {
	// 占位密钥必须非空且无空白 —— 加密链路与 Bearer 头拼装都假定单 token。
	if strings.TrimSpace(localNoKeyPlaceholder) == "" {
		t.Fatal("placeholder must not be blank")
	}
	if strings.ContainsAny(localNoKeyPlaceholder, " \t\n") {
		t.Fatal("placeholder must not contain whitespace")
	}
	if localNoKeyPlaceholder != "local-no-key" {
		t.Fatalf("placeholder changed unexpectedly: %q", localNoKeyPlaceholder)
	}
}

func TestLocalCredentialsImmutableMessage(t *testing.T) {
	if errLocalCredentialImmutable == "" {
		t.Fatal("immutable message must not be empty")
	}
	if !strings.Contains(errLocalCredentialImmutable, "cannot") {
		t.Fatal("immutable message should explain the restriction")
	}
}

func TestDefaultLocalBaseURLForCode(t *testing.T) {
	cases := map[string]string{
		// migration 671 短 code 与脚本 local-* 前缀 code 两种命名都要命中
		"ollama":           "http://127.0.0.1:11434/v1",
		"local-ollama":     "http://127.0.0.1:11434/v1",
		"mlx":              "http://127.0.0.1:8080/v1",
		"local-mlx-lm":     "http://127.0.0.1:8080/v1",
		"local-mlx-dspark": "http://127.0.0.1:8080/v1",
		"llamacpp":         "http://127.0.0.1:8082/v1",
		"local-llamacpp":   "http://127.0.0.1:8082/v1",
		"lmstudio":         "http://127.0.0.1:1234/v1",
		"local-lmstudio":   "http://127.0.0.1:1234/v1",
		"vllm":             "http://127.0.0.1:8000/v1",
		"local-vllm":       "http://127.0.0.1:8000/v1",
		"unknown":          "",
	}
	// ★ 用**显式主机**的可测内核（★ 而不是 defaultLocalBaseURLForCode ★）：
	// ★ 后者取「本部署的首选本地主机」（★ 容器内是 host.docker.internal ★）⇒
	// ★ 若把期望值写死回环、★ 这条用例就会**随 CI 是否在容器里而红绿不定** ★
	// ★ ⇒ ★ 这里钉的是「code ⇒ 端口/后缀」的映射（★ 与部署形态无关 ★）★ ★
	for code, want := range cases {
		if got := defaultLocalBaseURLForHost(code, "127.0.0.1"); got != want {
			t.Errorf("defaultLocalBaseURLForHost(%q, \"127.0.0.1\") = %q, want %q", code, got, want)
		}
	}
}

// TestDefaultLocalBaseURLForHostUsesGivenHost 钉住「主机由部署形态决定」。
//
// ★ 容器化部署下默认地址**必须**指向宿主（★ host.docker.internal ★）⇒ ★ 否则
// ★ 容器里的 127.0.0.1 指的是**容器自己** ⇒ ★ 本地供应商连不上 ★
func TestDefaultLocalBaseURLForHostUsesGivenHost(t *testing.T) {
	cases := []struct {
		code string
		host string
		want string
	}{
		{"ollama", "host.docker.internal", "http://host.docker.internal:11434/v1"},
		{"local-ollama", "host.docker.internal", "http://host.docker.internal:11434/v1"},
		{"llamacpp", "host.docker.internal", "http://host.docker.internal:8082/v1"},
		{"whisper-cpp", "host.docker.internal", "http://host.docker.internal:8081"},
		{"whisper-cpp-large", "host.docker.internal", "http://host.docker.internal:8082"},
		{"macos-say", "host.docker.internal", "http://host.docker.internal:8086/v1"},
		{"ollama", "127.0.0.1", "http://127.0.0.1:11434/v1"},
	}
	for _, tc := range cases {
		if got := defaultLocalBaseURLForHost(tc.code, tc.host); got != tc.want {
			t.Errorf("defaultLocalBaseURLForHost(%q, %q) = %q, want %q", tc.code, tc.host, got, tc.want)
		}
	}
}
