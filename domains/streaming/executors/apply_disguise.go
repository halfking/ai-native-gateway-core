package executors

import (
	"crypto/sha256"
	"log/slog"
	"net/http"

	"github.com/kaixuan/llm-gateway-go/disguise"
)

// resolvedDisguiseProfile 记录某次 body 改写阶段命中的 disguise profile
// （含解析时 body 的 sha256），使随后的出站头剥离复用同一份解析结果，
// 不在热路径对同一请求重复读取/解析 profile YAML。
type resolvedDisguiseProfile struct {
	name    string
	profile disguise.Profile
	bodySum [32]byte
}

// resolveDisguiseProfile 是 body 改写与出站头剥离共用的 profile 解析：
// 触发条件（总开关 + ShouldApply(body) + profile 名来源 + 文件存在）与既有
// applyDisguiseProfile 完全一致，未放宽。
func resolveDisguiseProfile(params *ExecParams, bodyBytes []byte) (string, disguise.Profile, bool) {
	if params == nil || len(bodyBytes) == 0 {
		return "", disguise.Profile{}, false
	}
	if !disguise.IsEnabled() || !disguise.ShouldApply(bodyBytes) {
		return "", disguise.Profile{}, false
	}
	profileName := ""
	if params.Transform != nil && params.Transform.DisguiseProfileID != "" {
		profileName = params.Transform.DisguiseProfileID
	} else if params.ClientID.Fingerprint.ClientProfile != "" {
		profileName = params.ClientID.Fingerprint.ClientProfile
	}
	if profileName == "" {
		return "", disguise.Profile{}, false
	}
	profile, ok := disguise.LoadProfiles("")[profileName]
	if !ok {
		return "", disguise.Profile{}, false
	}
	return profileName, profile, true
}

// applyDisguiseProfile applies named disguise profiles when enabled.
// Anthropic/Gemini bodies usually lack OpenAI metadata and remain unchanged,
// while env-block regex normalization can still take effect.
//
// 命中时把解析结果按 body 摘要缓存在 params 上，供 applyDisguiseHeaders 复用。
func applyDisguiseProfile(params *ExecParams, bodyBytes []byte) []byte {
	name, profile, ok := resolveDisguiseProfile(params, bodyBytes)
	if !ok {
		if params != nil {
			params.resolvedDisguise = nil
		}
		return bodyBytes
	}
	if params != nil {
		params.resolvedDisguise = &resolvedDisguiseProfile{
			name:    name,
			profile: profile,
			bodySum: sha256.Sum256(bodyBytes),
		}
	}
	applicationID := 0
	if params.AppID != nil {
		applicationID = *params.AppID
	}
	out, _ := disguise.Apply(bodyBytes, nil, &profile, params.TenantID, applicationID)
	slog.Debug("disguise layer applied", "profile", name)
	return out
}

// applyDisguiseHeaders 把命中的 profile 的 billing_header_strip /
// extra_strip_headers 施加到真实出站请求头（在注入头/指纹头之后、
// sanitize hop 标记之前调用）。
//
// 解析结果优先复用 applyDisguiseProfile 在同一次尝试里缓存的 profile：
// body 摘要一致 ⇒ 零额外 YAML 读取；body 在两次之间被重试改写 ⇒ 按当前
// body 重新解析一次（与 body 版触发条件一致）。返回被剥离的 header 名。
func applyDisguiseHeaders(params *ExecParams, bodyBytes []byte, headers http.Header) []string {
	if params == nil || headers == nil || len(bodyBytes) == 0 {
		return nil
	}
	sum := sha256.Sum256(bodyBytes)
	name := ""
	var profile disguise.Profile
	ok := false
	if r := params.resolvedDisguise; r != nil && r.bodySum == sum {
		name, profile, ok = r.name, r.profile, true
	} else {
		name, profile, ok = resolveDisguiseProfile(params, bodyBytes)
		if ok {
			params.resolvedDisguise = &resolvedDisguiseProfile{name: name, profile: profile, bodySum: sum}
		} else {
			params.resolvedDisguise = nil
		}
	}
	if !ok {
		return nil
	}
	removed := disguise.StripHTTPHeaders(headers, &profile)
	if len(removed) > 0 {
		slog.Debug("disguise headers stripped", "profile", name, "removed", removed)
	}
	return removed
}
