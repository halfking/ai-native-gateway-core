package kernel

import (
	"net"
	"net/url"
	"os"
	"strings"
)

// TrustedJudgeHostsEnvKey 是判官/模型端点「同信任域」的显式白名单环境变量。
//
// 取值：逗号分隔的主机名、IP 字面量或 CIDR（例如
// "judge.internal.corp,10.8.0.0/16"）。空白项被忽略。
//
// 语义（T-06，2026-12-25）：Bank Profile 下 Armor 判官与 PI LLM 判官只允许
// 指向同信任域端点；「同信任域」= loopback + 私有/内网地址 + 显式白名单。
// 该 env 只是在自动判定之外补一行内自建域名（如内网 DNS 名）的显式授权，
// 缺省为空 ⇒ 只认 loopback 与私有地址字面量。
const TrustedJudgeHostsEnvKey = "LLM_GATEWAY_TRUSTED_JUDGE_HOSTS"

// TrustedJudgeHostsFromEnv 解析 LLM_GATEWAY_TRUSTED_JUDGE_HOSTS。
func TrustedJudgeHostsFromEnv() []string {
	return parseTrustedJudgeHosts(os.Getenv(TrustedJudgeHostsEnvKey))
}

func parseTrustedJudgeHosts(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if s := strings.ToLower(strings.TrimSpace(p)); s != "" {
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// IsSameTrustDomainEndpoint 判断一个判官/模型端点 URL 是否属于同信任域。
//
// 判定顺序：
//  1. 解析 URL 必须成功且为 http/https、带 host；
//  2. host 命中显式白名单（精确主机名、IP 字面量，或 CIDR 内的 IP）⇒ 同域；
//  3. localhost / *.localhost ⇒ 同域；
//  4. IP 字面量属于 loopback 或私有地址（RFC1918 / IPv6 ULA）⇒ 同域；
//  5. 主机名是单标签内网名或 .local/.internal/.lan/.corp/.intranet/.home.arpa
//     后缀 ⇒ 同域；
//  6. 其余（公网域名/IP）⇒ 不同域。
//
// 解析失败/空端点一律按「不同域」处理（fail-closed：Bank 下宁可不接判官）。
func IsSameTrustDomainEndpoint(rawURL string, allowlist []string) bool {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return false
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" {
		return false
	}

	ip := net.ParseIP(host)
	for _, entry := range allowlist {
		e := strings.ToLower(strings.TrimSpace(entry))
		if e == "" {
			continue
		}
		if strings.Contains(e, "/") {
			if ip != nil {
				if _, cidr, err := net.ParseCIDR(e); err == nil && cidr.Contains(ip) {
					return true
				}
			}
			continue
		}
		if e == host {
			return true
		}
		if eIP := net.ParseIP(e); eIP != nil && ip != nil && eIP.Equal(ip) {
			return true
		}
	}

	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	if ip != nil {
		return ip.IsLoopback() || ip.IsPrivate()
	}
	if !strings.Contains(host, ".") {
		// 单标签主机名：仅内网 DNS 可达，不可能是公网域名。
		return true
	}
	for _, suffix := range []string{".local", ".internal", ".lan", ".corp", ".intranet", ".home.arpa"} {
		if strings.HasSuffix(host, suffix) {
			return true
		}
	}
	return false
}
