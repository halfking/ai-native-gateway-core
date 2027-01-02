package executors

import (
	"log/slog"
	"net/http"

	"github.com/kaixuan/llm-gateway-go/disguise"
)

// resolvedDisguiseProfile 记录本次尝试 body 改写阶段解析到的 disguise profile，
// 供随后的出站头剥离复用（同一请求只解析一次 profile YAML）。
//
// 并发口径（代码阅读结论，非 race 实测证据）：ExecParams 在单次尝试内串行
// 使用；并发/异步分支在进入前复制 params 值（ExecuteAttempt 的
// attemptParams、dispatch 的 paramsCopy、sync_no_candidate 回退的 subParams）；
// 其余 goroutine 点（gemini 流桥、context_summarize 异步更新、
// responses_stream_bridge、nodehealth flash-blip confirm、sticky_load
// observe/refresh）均未捕获 params。全包 -race 默认未开启 disguise（env 未设），
// 未覆盖该字段写入路径 ⇒ 不能把全包 race 结果当作并发证据。
type resolvedDisguiseProfile struct {
	name    string
	profile disguise.Profile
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
// 命中时把解析结果缓存在 params 上，供 applyDisguiseHeaders 复用（不再读 YAML）。
func applyDisguiseProfile(params *ExecParams, bodyBytes []byte) []byte {
	name, profile, ok := resolveDisguiseProfile(params, bodyBytes)
	if !ok {
		if params != nil {
			params.resolvedDisguise = nil
		}
		return bodyBytes
	}
	if params != nil {
		params.resolvedDisguise = &resolvedDisguiseProfile{name: name, profile: profile}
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
// 解析结果优先复用 applyDisguiseProfile 缓存的 profile（profile 名来自 params，
// 同一次尝试内不变），仅用最终出站 body 重新评估 ShouldApply；body 在两次
// 之间被重试改写（如 paramguard/zcode/repair）不会造成二次 YAML 读取。
// 无缓存时按当前 body 解析一次。返回被剥离的 header 名。
func applyDisguiseHeaders(params *ExecParams, bodyBytes []byte, headers http.Header) []string {
	if params == nil || headers == nil || len(bodyBytes) == 0 {
		return nil
	}
	name := ""
	var profile disguise.Profile
	ok := false
	if r := params.resolvedDisguise; r != nil {
		if disguise.IsEnabled() && disguise.ShouldApply(bodyBytes) {
			name, profile, ok = r.name, r.profile, true
		}
	} else if n, p, found := resolveDisguiseProfile(params, bodyBytes); found {
		name, profile, ok = n, p, true
		params.resolvedDisguise = &resolvedDisguiseProfile{name: n, profile: p}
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
