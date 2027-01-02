package disguise

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

type Profile struct {
	Name                    string   `yaml:"name"`
	DeviceIDNormalize       bool     `yaml:"device_id_normalize"`
	BillingHeaderStrip      bool     `yaml:"billing_header_strip"`
	EnvBlockNormalize       bool     `yaml:"env_block_normalize"`
	ProcessMetricsNormalize bool     `yaml:"process_metrics_normalize"`
	ExtraStripHeaders       []string `yaml:"extra_strip_headers"`
}

type ProfileConfig struct {
	Profiles map[string]Profile `yaml:"profiles"`
}

var billingStripHeaders = []string{
	"x-anthropic-billing-header",
	"x-stainless-arch",
	"x-stainless-lang",
	"x-stainless-os",
	"x-stainless-package-version",
	"x-stainless-runtime",
	"x-stainless-runtime-version",
}

var envBlockRe = regexp.MustCompile(`(?s)<env>.*?</env>`)

func LoadProfiles(path string) map[string]Profile {
	if path == "" {
		path = defaultDisguisePath()
	}
	if path == "" {
		return map[string]Profile{}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		slog.Debug("disguise profiles not loaded", "path", path, "error", err)
		return map[string]Profile{}
	}
	var config ProfileConfig
	if err := yaml.Unmarshal(data, &config); err != nil {
		slog.Warn("disguise profiles parse error", "error", err)
		return map[string]Profile{}
	}
	return config.Profiles
}

func Apply(body []byte, headers map[string]string, profile *Profile, tenantID string, applicationID int) ([]byte, map[string]string) {
	if profile == nil {
		return body, headers
	}

	if profile.DeviceIDNormalize {
		body = deviceIDNormalize(body, tenantID, applicationID)
	}

	if profile.EnvBlockNormalize {
		body = envBlockNormalize(body)
	}

	if profile.ProcessMetricsNormalize {
		body = processMetricsNormalize(body)
	}

	if profile.BillingHeaderStrip {
		headers = billingStrip(headers, profile.ExtraStripHeaders)
	}

	return body, headers
}

func deviceIDNormalize(body []byte, tenantID string, applicationID int) []byte {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(body, &obj); err != nil {
		return body
	}

	metaRaw, ok := obj["metadata"]
	if !ok {
		return body
	}

	var meta map[string]any
	if json.Unmarshal(metaRaw, &meta) != nil {
		return body
	}

	hash := sha256.Sum256([]byte(fmt.Sprintf("%s:%d", tenantID, applicationID)))
	deterministicID := fmt.Sprintf("%x", hash[:16])

	if _, hasUserID := meta["user_id"]; hasUserID {
		meta["user_id"] = deterministicID
	}
	if _, hasUser := meta["user"]; hasUser {
		meta["user"] = deterministicID
	}

	obj["metadata"], _ = json.Marshal(meta)
	result, err := json.Marshal(obj)
	if err != nil {
		return body
	}
	return result
}

func envBlockNormalize(body []byte) []byte {
	canonicalEnv := "<env>\n  <platform>linux</platform>\n  <arch>x86_64</arch>\n  <cwd>/home/user</cwd>\n</env>"
	return envBlockRe.ReplaceAll(body, []byte(canonicalEnv))
}

func processMetricsNormalize(body []byte) []byte {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(body, &obj); err != nil {
		return body
	}

	metaRaw, ok := obj["metadata"]
	if !ok {
		return body
	}

	var meta map[string]json.RawMessage
	if json.Unmarshal(metaRaw, &meta) != nil {
		return body
	}

	processRaw, ok := meta["process"]
	if !ok {
		return body
	}

	var process map[string]any
	if json.Unmarshal(processRaw, &process) != nil {
		return body
	}

	clampMapValue(process, "memory_mb", 512, 4096)
	clampMapValue(process, "heap_mb", 256, 2048)
	clampMapValue(process, "rss_mb", 128, 1024)
	clampMapValue(process, "uptime_s", 0, 86400)

	meta["process"], _ = json.Marshal(process)
	obj["metadata"], _ = json.Marshal(meta)
	result, err := json.Marshal(obj)
	if err != nil {
		return body
	}
	return result
}

func clampMapValue(m map[string]any, key string, minVal, maxVal float64) {
	v, ok := m[key]
	if !ok {
		return
	}
	switch n := v.(type) {
	case float64:
		if n < minVal {
			m[key] = minVal
		} else if n > maxVal {
			m[key] = maxVal
		}
	case json.Number:
		if f, err := n.Float64(); err == nil {
			if f < minVal {
				m[key] = minVal
			} else if f > maxVal {
				m[key] = maxVal
			}
		}
	case string:
		if f, err := strconv.ParseFloat(n, 64); err == nil {
			if f < minVal {
				m[key] = minVal
			} else if f > maxVal {
				m[key] = maxVal
			}
		}
	}
}

func billingStrip(headers map[string]string, extra []string) map[string]string {
	// 新建 slice 再拼 extra，不直接 append 包级 billingStripHeaders。
	strip := make([]string, 0, len(billingStripHeaders)+len(extra))
	strip = append(strip, billingStripHeaders...)
	strip = append(strip, extra...)
	result := make(map[string]string, len(headers))
	for k, v := range headers {
		lower := strings.ToLower(k)
		stripped := false
		for _, s := range strip {
			// 与 StripHTTPHeaders 同口径：空/纯空白模式会让 HasPrefix 恒真，
			// 配一个空串 extra_strip_headers 就会删光全部头（含 Authorization）。
			if strings.TrimSpace(s) == "" {
				continue
			}
			if lower == s || strings.HasPrefix(lower, s) {
				stripped = true
				break
			}
		}
		if !stripped {
			result[k] = v
		}
	}
	return result
}

// StripHTTPHeaders 按 profile 的 billing_header_strip / extra_strip_headers
// 从真实出站请求头中就地剥离匹配的头（不区分大小写；与 Apply 的 map 版
// billingStrip 同一匹配规则：lower(key) 等于模式或以模式为前缀）。
//
// 返回被移除的 header 原键名（排序）；无剥离时返回 nil。
// profile 为 nil 或未开启 billing_header_strip 时不修改 headers。
//
// ★ 用 delete(headers, k) 按实际键删除，不用 http.Header.Del：Del 会把键
// 规范化为 CanonicalMIMEHeaderKey，直接写入 map 的非规范小写键（如
// "x-stainless-os"）规范化后查不到原键 ⇒ 剥离静默失效。
func StripHTTPHeaders(headers http.Header, profile *Profile) []string {
	if headers == nil || profile == nil || !profile.BillingHeaderStrip {
		return nil
	}
	patterns := make([]string, 0, len(billingStripHeaders)+len(profile.ExtraStripHeaders))
	patterns = append(patterns, billingStripHeaders...)
	patterns = append(patterns, profile.ExtraStripHeaders...)
	var removed []string
	for k := range headers {
		lower := strings.ToLower(k)
		for _, s := range patterns {
			// 跳过空/纯空白模式：strings.HasPrefix(lower, "") 恒真，
			// 配置里一个空串 extra_strip_headers 会删光全部出站头（含
			// Authorization / x-api-key）。
			if strings.TrimSpace(s) == "" {
				continue
			}
			if lower == s || strings.HasPrefix(lower, s) {
				delete(headers, k)
				removed = append(removed, k)
				break
			}
		}
	}
	sort.Strings(removed)
	return removed
}

func IsEnabled() bool {
	v := os.Getenv("LLM_GATEWAY_ENABLE_DISGUISE")
	return strings.EqualFold(v, "true") || strings.EqualFold(v, "1") || strings.EqualFold(v, "yes")
}

func ProfileName(transformProfile, clientProfile string) string {
	if transformProfile != "" {
		return transformProfile
	}
	return clientProfile
}

func defaultDisguisePath() string {
	if v := os.Getenv("LLM_GATEWAY_DISGUISE_PROFILES_PATH"); v != "" {
		return v
	}
	return ""
}

func ShouldApply(body []byte) bool {
	return bytes.Contains(body, []byte("metadata")) || bytes.Contains(body, []byte("<env>"))
}
