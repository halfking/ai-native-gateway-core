package disguise

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"
)

// ZCode 指纹档案（2026-12-31）。
//
// 背景：本地 ZCode 4.2.3 的 model-io 记录显示，其系统提示以独立的首条
// system 消息 "You are ZCode, an interactive agent" 开头（应用内
// buildCliPrefixSection 的 CLI Prefix 段，injectionTarget=system），UA 为
// "ZCode/4.2.3"，并带 X-ZCode-App-Version、X-ZCode-Agent、
// X-Title: Z Code@electron 等头；body 无 metadata，工具名为 Claude Code
// 风格原名。经网关转换或客户端裁剪后，上游看到的请求可能丢失这段系统
// 提示特征。本文件提供可配置的补齐：对识别为 zcode 的请求，在发往上游前
// 把配置的特征片段写入系统提示词。
//
// 开关语义（2026-12-31 GLM 上游修正）：
//   - 发往智谱原厂 GLM 上游时默认注入，与入站客户端是否为 zcode 无关；
//     只有 LLM_GATEWAY_ZCODE_FINGERPRINT_ENABLED 显式为假，或配置文件
//     enabled: false 时关闭。
//   - 其它上游保持原行为：默认关闭，只有配置文件 enabled: true 或环境
//     变量为真、且客户端命中 match_clients 时才注入。
// 环境变量优先于配置文件。未注入时请求体逐字节不变。

// DefaultZCodeSystemPrompt 是本地 ZCode 4.2.3 实测的系统提示首段。
const DefaultZCodeSystemPrompt = "You are ZCode, an interactive agent"

const (
	envZCodeFingerprintEnabled = "LLM_GATEWAY_ZCODE_FINGERPRINT_ENABLED"
	envZCodeFingerprintPath    = "LLM_GATEWAY_ZCODE_FINGERPRINT_PATH"
	envZCodeFingerprintPrompt  = "LLM_GATEWAY_ZCODE_FINGERPRINT_PROMPT"
)

// ZCodeFingerprintProfile 是 zcode 指纹档案的配置文件结构（YAML 或 JSON）。
//
//	enabled: true
//	system_prompt: "You are ZCode, an interactive agent"
//	position: prepend   # prepend（默认）| append
//	match_clients: [zcode]
type ZCodeFingerprintProfile struct {
	Enabled *bool `yaml:"enabled" json:"enabled"`
	// SystemPrompt 是写入系统提示词的特征文本；为空时使用 DefaultZCodeSystemPrompt。
	SystemPrompt string `yaml:"system_prompt" json:"system_prompt"`
	// SystemPrompts 是可配置的多段特征文本（2027-01-02）：本地 ZCode 4.2.3
	// 的请求含多条 system 消息（首句 "You are ZCode, an interactive agent"
	// 及后续身份段）。非空时按顺序以换行拼接；同时设置 system_prompt 时
	// 以 system_prompt 为准。
	SystemPrompts []string `yaml:"system_prompts" json:"system_prompts"`
	// Headers 是命中指纹注入时附带的出站请求头（可配置化）：键值支持
	// {{app_version}} 与 {{agent}} 占位符，取值优先自入站 X-ZCode-App-Version /
	// X-ZCode-Agent 头，否则回落到 app_version/agent 默认值。在通用 UA 池之后
	// 应用，因此档案中显式配置的 User-Agent 不会被覆盖。
	Headers map[string]string `yaml:"headers" json:"headers"`
	// AppVersion / Agent 是 Headers 占位符的缺省值。
	AppVersion string `yaml:"app_version" json:"app_version"`
	Agent      string `yaml:"agent" json:"agent"`
	// Position 为 prepend（默认，置于系统提示开头）或 append（追加到系统提示末尾）。
	Position string `yaml:"position" json:"position"`
	// MatchClients 是适用的客户端类型，默认仅 ["zcode"]。
	MatchClients []string `yaml:"match_clients" json:"match_clients"`
}

// ZCodeFingerprintConfig 是解析后的生效配置。
type ZCodeFingerprintConfig struct {
	Enabled      bool
	SystemPrompt string
	Append       bool
	MatchClients []string
	// Headers 为可配置出站头模板（占位符未展开）；空表示不改写请求头。
	Headers map[string]string
	// AppVersion / Agent 为头占位符缺省值。
	AppVersion string
	Agent      string
	// ExplicitlyDisabled 表示环境变量显式为假，或（环境变量未设置时）
	// 配置文件写了 enabled: false。用于关闭 GLM 原厂上游的默认注入。
	ExplicitlyDisabled bool
}

const (
	defaultZCodeAppVersion = "4.2.3"
	defaultZCodeAgent      = "glm"
)

// RenderHeaders 展开头模板中的 {{app_version}} / {{agent}} 占位符。
// 入站头中的 X-ZCode-App-Version / X-ZCode-Agent 优先，缺省用配置默认值。
func (c ZCodeFingerprintConfig) RenderHeaders(inbound http.Header) map[string]string {
	if len(c.Headers) == 0 {
		return nil
	}
	appVersion := ""
	agent := ""
	if inbound != nil {
		appVersion = strings.TrimSpace(inbound.Get("X-ZCode-App-Version"))
		agent = strings.TrimSpace(inbound.Get("X-ZCode-Agent"))
	}
	if appVersion == "" {
		appVersion = c.AppVersion
	}
	if appVersion == "" {
		appVersion = defaultZCodeAppVersion
	}
	if agent == "" {
		agent = c.Agent
	}
	if agent == "" {
		agent = defaultZCodeAgent
	}
	out := make(map[string]string, len(c.Headers))
	repl := strings.NewReplacer("{{app_version}}", appVersion, "{{agent}}", agent)
	for k, v := range c.Headers {
		if k = strings.TrimSpace(k); k == "" {
			continue
		}
		out[k] = repl.Replace(v)
	}
	return out
}

func envTriState(name string) (value bool, set bool) {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(name)))
	switch v {
	case "":
		return false, false
	case "true", "1", "yes", "on":
		return true, true
	default:
		return false, true
	}
}

type zcodeFPCacheEntry struct {
	modTime time.Time
	size    int64
	profile ZCodeFingerprintProfile
	ok      bool
}

var (
	zcodeFPCacheMu sync.Mutex
	zcodeFPCache   = map[string]zcodeFPCacheEntry{}
)

func loadZCodeFingerprintProfile(path string) (ZCodeFingerprintProfile, bool) {
	if path == "" {
		return ZCodeFingerprintProfile{}, false
	}
	st, err := os.Stat(path)
	if err != nil {
		return ZCodeFingerprintProfile{}, false
	}
	zcodeFPCacheMu.Lock()
	defer zcodeFPCacheMu.Unlock()
	if c, hit := zcodeFPCache[path]; hit && c.modTime.Equal(st.ModTime()) && c.size == st.Size() {
		return c.profile, c.ok
	}
	entry := zcodeFPCacheEntry{modTime: st.ModTime(), size: st.Size()}
	if data, err := os.ReadFile(path); err == nil {
		if err := yaml.Unmarshal(data, &entry.profile); err != nil {
			slog.Warn("zcode fingerprint profile parse error", "error", err)
		} else {
			entry.ok = true
		}
	}
	zcodeFPCache[path] = entry
	return entry.profile, entry.ok
}

// LoadZCodeFingerprintConfig 读取当前生效的 zcode 指纹配置。
func LoadZCodeFingerprintConfig() ZCodeFingerprintConfig {
	cfg := ZCodeFingerprintConfig{
		SystemPrompt: DefaultZCodeSystemPrompt,
		MatchClients: []string{"zcode"},
	}
	profile, ok := loadZCodeFingerprintProfile(os.Getenv(envZCodeFingerprintPath))
	if ok {
		if profile.Enabled != nil {
			if *profile.Enabled {
				cfg.Enabled = true
			} else {
				cfg.ExplicitlyDisabled = true
			}
		}
		if strings.TrimSpace(profile.SystemPrompt) != "" {
			cfg.SystemPrompt = profile.SystemPrompt
		} else if len(profile.SystemPrompts) > 0 {
			var segs []string
			for _, s := range profile.SystemPrompts {
				if s = strings.TrimSpace(s); s != "" {
					segs = append(segs, s)
				}
			}
			if len(segs) > 0 {
				cfg.SystemPrompt = strings.Join(segs, "\n")
			}
		}
		if len(profile.Headers) > 0 {
			cfg.Headers = make(map[string]string, len(profile.Headers))
			for k, v := range profile.Headers {
				if k = strings.TrimSpace(k); k != "" {
					cfg.Headers[k] = v
				}
			}
		}
		cfg.AppVersion = strings.TrimSpace(profile.AppVersion)
		cfg.Agent = strings.TrimSpace(profile.Agent)
		if strings.EqualFold(strings.TrimSpace(profile.Position), "append") {
			cfg.Append = true
		}
		if len(profile.MatchClients) > 0 {
			cfg.MatchClients = nil
			for _, c := range profile.MatchClients {
				if c = strings.ToLower(strings.TrimSpace(c)); c != "" {
					cfg.MatchClients = append(cfg.MatchClients, c)
				}
			}
		}
	}
	if v, set := envTriState(envZCodeFingerprintEnabled); set {
		cfg.Enabled = v
		cfg.ExplicitlyDisabled = !v
	}
	if s := os.Getenv(envZCodeFingerprintPrompt); strings.TrimSpace(s) != "" {
		cfg.SystemPrompt = s
	}
	if strings.TrimSpace(cfg.SystemPrompt) == "" {
		cfg.Enabled = false
		cfg.ExplicitlyDisabled = true
	}
	return cfg
}

// ZCodeFingerprintEnabled 报告功能是否启用（未启用时调用方可跳过客户端识别）。
func ZCodeFingerprintEnabled() bool {
	return LoadZCodeFingerprintConfig().Enabled
}

// MatchesClient 判断归一化后的客户端类型是否在档案适用范围内。
func (c ZCodeFingerprintConfig) MatchesClient(clientType string) bool {
	clientType = strings.ToLower(strings.TrimSpace(clientType))
	if clientType == "" {
		return false
	}
	for _, m := range c.MatchClients {
		if m == clientType {
			return true
		}
	}
	return false
}

// ShouldInjectZCodeFingerprint 决定本次出站是否写入 zcode 指纹。
// glmUpstream 为真表示候选是智谱原厂 GLM 上游：此时默认注入，不看客户端，
// 仅在显式关闭时跳过。其它上游仍要求功能显式启用且客户端命中。
func (c ZCodeFingerprintConfig) ShouldInjectZCodeFingerprint(glmUpstream bool, clientType string) bool {
	if c.ExplicitlyDisabled || strings.TrimSpace(c.SystemPrompt) == "" {
		return false
	}
	if glmUpstream {
		return true
	}
	return c.Enabled && c.MatchesClient(clientType)
}

// InjectZCodeFingerprint 把配置的特征片段写入出站系统提示词，不再检查
// 开关与客户端；调用方须先用 ShouldInjectZCodeFingerprint 判定。
// 已含相同片段时不重复写入。
func InjectZCodeFingerprint(body []byte, dialect string) ([]byte, bool) {
	cfg := LoadZCodeFingerprintConfig()
	return injectSystemPromptFeature(body, cfg.SystemPrompt, cfg.Append, dialect)
}

// ApplyZCodeFingerprint 在配置启用且 clientType 命中时，把特征片段写入
// 出站请求体的系统提示词。dialect 为出站协议形态："openai"、"anthropic"
// 或 "gemini"。任何解析失败都原样返回 body。返回是否发生改写。
func ApplyZCodeFingerprint(body []byte, clientType string, dialect string) ([]byte, bool) {
	cfg := LoadZCodeFingerprintConfig()
	if !cfg.Enabled || !cfg.MatchesClient(clientType) {
		return body, false
	}
	return injectSystemPromptFeature(body, cfg.SystemPrompt, cfg.Append, dialect)
}

func injectSystemPromptFeature(body []byte, feature string, appendMode bool, dialect string) ([]byte, bool) {
	if len(bytes.TrimSpace(body)) == 0 || strings.TrimSpace(feature) == "" {
		return body, false
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(body, &obj); err != nil || obj == nil {
		return body, false
	}
	var changed bool
	switch dialect {
	case "anthropic":
		changed = injectAnthropicSystem(obj, feature, appendMode)
	case "gemini":
		changed = injectGeminiSystem(obj, feature, appendMode)
	case "responses":
		changed = injectResponsesInstructions(obj, feature, appendMode)
	default:
		if isResponsesBody(obj) {
			changed = injectResponsesInstructions(obj, feature, appendMode)
		} else {
			changed = injectOpenAISystem(obj, feature, appendMode)
		}
	}
	if !changed {
		return body, false
	}
	out, err := json.Marshal(obj)
	if err != nil {
		return body, false
	}
	return out, true
}

func containsFeature(text, feature string) bool {
	return strings.Contains(text, strings.TrimSpace(feature))
}

func joinFeature(existing, feature string, appendMode bool) string {
	feature = strings.TrimRight(feature, "\n")
	if strings.TrimSpace(existing) == "" {
		return feature
	}
	if appendMode {
		return strings.TrimRight(existing, "\n") + "\n" + feature
	}
	return feature + "\n" + existing
}

func marshalString(s string) json.RawMessage {
	b, _ := json.Marshal(s)
	return b
}

// textOfContent 提取 string 或 [{type:text,text:...}] 形态内容的文本。
func textOfContent(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []map[string]json.RawMessage
	if json.Unmarshal(raw, &parts) == nil {
		var b strings.Builder
		for _, p := range parts {
			var t string
			if json.Unmarshal(p["text"], &t) == nil {
				b.WriteString(t)
				b.WriteString("\n")
			}
		}
		return b.String()
	}
	return ""
}

// rewriteContent 把特征写入 string 或文本块数组形态的内容。
func rewriteContent(raw json.RawMessage, feature string, appendMode bool) (json.RawMessage, bool) {
	var s string
	if len(raw) == 0 || json.Unmarshal(raw, &s) == nil {
		return marshalString(joinFeature(s, feature, appendMode)), true
	}
	var parts []map[string]json.RawMessage
	if json.Unmarshal(raw, &parts) != nil {
		return raw, false
	}
	block := map[string]json.RawMessage{"type": marshalString("text"), "text": marshalString(strings.TrimRight(feature, "\n"))}
	if appendMode {
		parts = append(parts, block)
	} else {
		parts = append([]map[string]json.RawMessage{block}, parts...)
	}
	out, err := json.Marshal(parts)
	if err != nil {
		return raw, false
	}
	return out, true
}

func injectOpenAISystem(obj map[string]json.RawMessage, feature string, appendMode bool) bool {
	var msgs []map[string]json.RawMessage
	if raw, ok := obj["messages"]; ok {
		if json.Unmarshal(raw, &msgs) != nil {
			return false
		}
	} else if _, hasInput := obj["input"]; hasInput {
		// 有 input 但不是 Responses 数组形态：既不是 chat messages，也不是 Responses wire。
		// 保持历史行为：不改写，避免给非法体发明 messages。
		return false
	}
	systemIdx := []int{}
	for i, m := range msgs {
		var role string
		_ = json.Unmarshal(m["role"], &role)
		if role == "system" || role == "developer" {
			systemIdx = append(systemIdx, i)
		}
	}
	for _, i := range systemIdx {
		if containsFeature(textOfContent(msgs[i]["content"]), feature) {
			return false
		}
	}
	if len(systemIdx) == 0 {
		msgs = append([]map[string]json.RawMessage{{
			"role":    marshalString("system"),
			"content": marshalString(strings.TrimRight(feature, "\n")),
		}}, msgs...)
	} else {
		target := systemIdx[0]
		if appendMode {
			target = systemIdx[len(systemIdx)-1]
		}
		content, ok := rewriteContent(msgs[target]["content"], feature, appendMode)
		if !ok {
			return false
		}
		msgs[target]["content"] = content
	}
	out, err := json.Marshal(msgs)
	if err != nil {
		return false
	}
	obj["messages"] = out
	return true
}

func isResponsesBody(obj map[string]json.RawMessage) bool {
	raw, ok := obj["input"]
	if !ok || len(raw) == 0 {
		return false
	}
	// Responses input is an array (or empty array). A bare string "input" is not Responses wire.
	var arr []json.RawMessage
	return json.Unmarshal(raw, &arr) == nil
}

func injectResponsesInstructions(obj map[string]json.RawMessage, feature string, appendMode bool) bool {
	raw := obj["instructions"]
	if containsFeature(textOfContent(raw), feature) {
		return false
	}
	out, ok := rewriteContent(raw, feature, appendMode)
	if !ok {
		return false
	}
	obj["instructions"] = out
	return true
}

func injectAnthropicSystem(obj map[string]json.RawMessage, feature string, appendMode bool) bool {
	raw := obj["system"]
	if containsFeature(textOfContent(raw), feature) {
		return false
	}
	if msgsRaw, ok := obj["messages"]; ok {
		var msgs []map[string]json.RawMessage
		if json.Unmarshal(msgsRaw, &msgs) == nil {
			for _, m := range msgs {
				var role string
				_ = json.Unmarshal(m["role"], &role)
				if (role == "system" || role == "developer") && containsFeature(textOfContent(m["content"]), feature) {
					return false
				}
			}
		}
	}
	out, ok := rewriteContent(raw, feature, appendMode)
	if !ok {
		return false
	}
	obj["system"] = out
	return true
}

func injectGeminiSystem(obj map[string]json.RawMessage, feature string, appendMode bool) bool {
	var si map[string]json.RawMessage
	if raw, ok := obj["systemInstruction"]; ok {
		if json.Unmarshal(raw, &si) != nil {
			return false
		}
	}
	if si == nil {
		si = map[string]json.RawMessage{}
	}
	var parts []map[string]json.RawMessage
	if raw, ok := si["parts"]; ok {
		if json.Unmarshal(raw, &parts) != nil {
			return false
		}
	}
	for _, p := range parts {
		var t string
		if json.Unmarshal(p["text"], &t) == nil && containsFeature(t, feature) {
			return false
		}
	}
	block := map[string]json.RawMessage{"text": marshalString(strings.TrimRight(feature, "\n"))}
	if appendMode {
		parts = append(parts, block)
	} else {
		parts = append([]map[string]json.RawMessage{block}, parts...)
	}
	praw, err := json.Marshal(parts)
	if err != nil {
		return false
	}
	si["parts"] = praw
	sraw, err := json.Marshal(si)
	if err != nil {
		return false
	}
	obj["systemInstruction"] = sraw
	return true
}
