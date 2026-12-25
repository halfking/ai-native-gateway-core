package kernel

import "testing"

func TestIsSameTrustDomainEndpoint(t *testing.T) {
	cases := []struct {
		name      string
		url       string
		allowlist []string
		want      bool
	}{
		{"loopback v4", "http://127.0.0.1:8781/v1", nil, true},
		{"loopback v6", "http://[::1]:8781/v1", nil, true},
		{"localhost", "http://localhost:11434/v1", nil, true},
		{"localhost subdomain", "https://judge.localhost/v1", nil, true},
		{"rfc1918 10/8", "http://10.0.1.5:8000/v1", nil, true},
		{"rfc1918 172.16/12", "http://172.20.3.4/v1", nil, true},
		{"rfc1918 192.168/16", "https://192.168.1.9/v1", nil, true},
		{"ula ipv6", "http://[fd00::1]:8000/v1", nil, true},
		{"single label intranet", "http://judge:8000/v1", nil, true},
		{"dot internal", "https://llm.internal.corp/v1", nil, true},
		{"dot local", "http://judge.local/v1", nil, true},
		{"public domain", "https://api.openai.com/v1", nil, false},
		{"public ip", "https://8.8.8.8/v1", nil, false},
		{"allowlist host exact", "https://judge.bank.example/v1", []string{"judge.bank.example"}, true},
		{"allowlist host case-insensitive", "https://JUDGE.BANK.EXAMPLE/v1", []string{"judge.bank.example"}, true},
		{"allowlist host does not match suffix", "https://evil-judge.bank.example/v1", []string{"judge.bank.example"}, false},
		{"allowlist ip literal", "https://203.0.113.7/v1", []string{"203.0.113.7"}, true},
		{"allowlist cidr", "https://203.0.113.7/v1", []string{"203.0.113.0/24"}, true},
		{"allowlist cidr miss", "https://203.0.114.7/v1", []string{"203.0.113.0/24"}, false},
		{"empty url", "", nil, false},
		{"malformed url", "://not-a-url", nil, false},
		{"unsupported scheme", "ftp://127.0.0.1/v1", nil, false},
		{"missing host", "https:///v1", nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsSameTrustDomainEndpoint(tc.url, tc.allowlist); got != tc.want {
				t.Fatalf("IsSameTrustDomainEndpoint(%q, %v) = %v, want %v", tc.url, tc.allowlist, got, tc.want)
			}
		})
	}
}

func TestParseTrustedJudgeHosts(t *testing.T) {
	got := parseTrustedJudgeHosts(" Judge.Internal.Corp , 10.0.0.0/8 ,, ")
	if len(got) != 2 || got[0] != "judge.internal.corp" || got[1] != "10.0.0.0/8" {
		t.Fatalf("parseTrustedJudgeHosts = %v", got)
	}
	if got := parseTrustedJudgeHosts("  , "); got != nil {
		t.Fatalf("blank value should yield nil, got %v", got)
	}
}
