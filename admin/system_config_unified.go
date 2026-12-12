package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"sort"
	"time"

	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"github.com/kaixuan/llm-gateway-go/settings"
)

// SystemConfigUnifiedResponse represents the unified system configuration view.
type SystemConfigUnifiedResponse struct {
	Timezone    TimezoneConfig    `json:"timezone"`
	EnvVars     EnvVarsSection    `json:"env_vars"`
	AuthConfig  AuthConfigSection `json:"auth_config"`
	CollectedAt string            `json:"collected_at"`
}

// TimezoneConfig represents timezone configuration.
type TimezoneConfig struct {
	Current string           `json:"current"`
	Source  string           `json:"source"`
	Choices []TimezoneChoice `json:"choices"`
	Offset  string           `json:"offset"`
}

// TimezoneChoice represents a timezone option.
type TimezoneChoice struct {
	Name  string `json:"name"`
	Label string `json:"label"`
}

// EnvVarsSection represents environment variables section.
type EnvVarsSection struct {
	Categories map[string][]EnvVarDisplay `json:"categories"`
	Total      int                        `json:"total"`
	// Sensitive 是**敏感环境变量的动作清单**（2026-12-05 敏感值治理轮）。
	//
	// ★ 为什么单独一份而不是把敏感项混在 categories 里：
	// ★ categories 是「按主题分的全量视图」（含非敏感项）；
	// ★ 而敏感项需要**一套专属动作**（查看明文 / 直改原文件）⇒ 单独成段，
	// ★ 让管理台能给它们挂按钮，而不用给每个分类都挂一遍。
	//
	// ★ 与 categories 不重复：已在 categories 里出现过的键不重复列入。
	Sensitive []EnvVarDisplay `json:"sensitive"`
	// EnvSource 是**本部署形态**的整体落点信息（容器/宿主、托管方、能不能直改）。
	EnvSource *EnvSourceInfo `json:"env_source"`
}

// EnvVarDisplay represents a single environment variable for display.
type EnvVarDisplay struct {
	Key         string `json:"key"`
	Value       string `json:"value"`
	Description string `json:"description"`
	Sensitive   bool   `json:"sensitive"`
	// Set 表示该变量在**本进程环境里真的被设置过**（区别于「有默认值」）。
	Set bool `json:"set"`
	// Source 是该变量的**真实配置落点**（文件路径 + 行号 + 托管方 + 可否直改）。
	Source *EnvSourceInfo `json:"source,omitempty"`
}

// AuthConfigSection represents authentication configuration section.
type AuthConfigSection struct {
	Mode    string            `json:"mode"`
	Native  NativeAuthStatus  `json:"native"`
	Casdoor CasdoorAuthConfig `json:"casdoor"`
}

// registerSystemConfigUnifiedRoutes installs the unified system config endpoint.
func (h *Handler) registerSystemConfigUnifiedRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/admin/system-config-unified", h.superAdmin(h.handleSystemConfigUnified))
	// ★ 敏感 env 的两个动作端点（2026-12-05 敏感值治理轮）：
	// ★ reveal = 看明文（super-only ＋ 审计 ＋ no-store）；
	// ★ write  = 改原环境文件（两段式 confirm_token ＋ 原子写 ＋ 先备份）。
	h.registerSystemConfigEnvRoutes(mux)
}

// handleSystemConfigUnified returns the unified system configuration view.
//
// GET /api/admin/system-config-unified
func (h *Handler) handleSystemConfigUnified(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}

	if settings.Global == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "settings not initialized", nil)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	resp := SystemConfigUnifiedResponse{
		Timezone:    h.getTimezoneConfig(),
		EnvVars:     h.getEnvVarsSection(),
		AuthConfig:  h.getAuthConfigSection(ctx),
		CollectedAt: nowUTC(),
	}

	respPkg.WriteJSON(w, http.StatusOK, resp)
}

// getTimezoneConfig retrieves current timezone configuration.
func (h *Handler) getTimezoneConfig() TimezoneConfig {
	cfg := TimezoneConfig{
		Current: settings.DefaultSystemTimezone,
		Source:  "default",
		Choices: commonTimezoneChoices(),
		Offset:  "+08:00",
	}

	if settings.Global != nil {
		raw, source, err := settings.Global.EffectiveValue(settings.ScopePlatform, settings.SystemTimezoneKey, "")
		if err == nil {
			var tz string
			if json.Unmarshal(raw, &tz) == nil && tz != "" {
				cfg.Current = tz
				cfg.Source = source
			}
		}
	}

	// Get current offset
	loc, err := time.LoadLocation(cfg.Current)
	if err == nil {
		_, offset := time.Now().In(loc).Zone()
		sign := "+"
		if offset < 0 {
			sign = "-"
			offset = -offset
		}
		hours := offset / 3600
		minutes := (offset % 3600) / 60
		cfg.Offset = sign
		if hours < 10 {
			cfg.Offset += "0"
		}
		cfg.Offset += string(rune('0' + hours/10))
		cfg.Offset += string(rune('0' + hours%10))
		cfg.Offset += ":"
		if minutes < 10 {
			cfg.Offset += "0"
		}
		cfg.Offset += string(rune('0' + minutes/10))
		cfg.Offset += string(rune('0' + minutes%10))
	}

	return cfg
}

// commonTimezoneChoices returns a curated list of common timezones.
func commonTimezoneChoices() []TimezoneChoice {
	return []TimezoneChoice{
		{Name: "Asia/Shanghai", Label: "中国标准时间 (UTC+08:00)"},
		{Name: "Asia/Hong_Kong", Label: "香港时间 (UTC+08:00)"},
		{Name: "Asia/Taipei", Label: "台北时间 (UTC+08:00)"},
		{Name: "Asia/Tokyo", Label: "东京时间 (UTC+09:00)"},
		{Name: "Asia/Seoul", Label: "首尔时间 (UTC+09:00)"},
		{Name: "Asia/Singapore", Label: "新加坡时间 (UTC+08:00)"},
		{Name: "Asia/Bangkok", Label: "曼谷时间 (UTC+07:00)"},
		{Name: "Asia/Dubai", Label: "迪拜时间 (UTC+04:00)"},
		{Name: "Europe/London", Label: "伦敦时间 (UTC+00:00)"},
		{Name: "Europe/Paris", Label: "巴黎时间 (UTC+01:00)"},
		{Name: "Europe/Berlin", Label: "柏林时间 (UTC+01:00)"},
		{Name: "Europe/Moscow", Label: "莫斯科时间 (UTC+03:00)"},
		{Name: "America/New_York", Label: "纽约时间 (UTC-05:00)"},
		{Name: "America/Chicago", Label: "芝加哥时间 (UTC-06:00)"},
		{Name: "America/Los_Angeles", Label: "洛杉矶时间 (UTC-08:00)"},
		{Name: "America/Toronto", Label: "多伦多时间 (UTC-05:00)"},
		{Name: "Pacific/Auckland", Label: "奥克兰时间 (UTC+12:00)"},
		{Name: "Australia/Sydney", Label: "悉尼时间 (UTC+10:00)"},
		{Name: "UTC", Label: "协调世界时 (UTC+00:00)"},
	}
}

// getEnvVarsSection retrieves environment variables organized by category.
func (h *Handler) getEnvVarsSection() EnvVarsSection {
	categories := make(map[string][]EnvVarDisplay)

	// ★ 一次性探测本部署的 env 落点（真实文件 + 行号 + 托管方 + 可否直改）。
	// ★ 逐键再探测一次会把同一份文件读 N 次 ⇒ 这里只探一次，逐键只查索引。
	resolver := envSourceResolverFactory()

	// Database
	categories["database"] = []EnvVarDisplay{
		{
			Key:         "LLM_GATEWAY_DATABASE_URL",
			Value:       maskSensitive(os.Getenv("LLM_GATEWAY_DATABASE_URL")),
			Description: "数据库连接URL",
			Sensitive:   true,
			Set:         envIsSet("LLM_GATEWAY_DATABASE_URL"),
			Source:      envSourcePtr(resolver, "LLM_GATEWAY_DATABASE_URL"),
		},
	}

	// Redis
	categories["redis"] = []EnvVarDisplay{
		{
			Key:         "LLM_GATEWAY_REDIS_ADDR",
			Value:       getEnvOrDefault("LLM_GATEWAY_REDIS_ADDR", "localhost:6379"),
			Description: "Redis地址",
			Sensitive:   false,
			Set:         envIsSet("LLM_GATEWAY_REDIS_ADDR"),
			Source:      envSourcePtr(resolver, "LLM_GATEWAY_REDIS_ADDR"),
		},
		{
			Key:         "LLM_GATEWAY_REDIS_PASSWORD",
			Value:       maskSensitive(os.Getenv("LLM_GATEWAY_REDIS_PASSWORD")),
			Description: "Redis密码",
			Sensitive:   true,
			Set:         envIsSet("LLM_GATEWAY_REDIS_PASSWORD"),
			Source:      envSourcePtr(resolver, "LLM_GATEWAY_REDIS_PASSWORD"),
		},
	}

	// Storage
	categories["storage"] = []EnvVarDisplay{
		{
			Key:         "LLM_GATEWAY_ATTACHMENT_DIR",
			Value:       getEnvOrDefault("LLM_GATEWAY_ATTACHMENT_DIR", "(未设置)"),
			Description: "附件存储目录",
			Sensitive:   false,
			Set:         envIsSet("LLM_GATEWAY_ATTACHMENT_DIR"),
			Source:      envSourcePtr(resolver, "LLM_GATEWAY_ATTACHMENT_DIR"),
		},
		{
			Key:         "LLM_GATEWAY_CACHE_DIR",
			Value:       getEnvOrDefault("LLM_GATEWAY_CACHE_DIR", "(未设置)"),
			Description: "缓存目录",
			Sensitive:   false,
			Set:         envIsSet("LLM_GATEWAY_CACHE_DIR"),
			Source:      envSourcePtr(resolver, "LLM_GATEWAY_CACHE_DIR"),
		},
	}

	// Server
	//
	// ★★ 2026-12-04 两周审计轮订正：★ 原先这里展示的是 `LLM_GATEWAY_PORT`
	// ★★   （★ 默认值写死 "8080" ★）⇒ ⇒ 而**网关根本不读这个变量**：
	// ★★   `config/config.go#Listen` 的唯一事实源是 `LLM_GATEWAY_LISTEN`
	// ★★   （★ 默认 ":8781" ★）⇒ ⇒ 而 `admin/env_vars.go` 的变量目录里
	// ★★   登记的也正是 `LLM_GATEWAY_LISTEN` ★ ⇒ ⇒ 所以旧形态是
	// ★★   **「展示了一个不生效的变量、且默认端口还写错了」**（★ 8781 vs 8080 ★）。
	// ★★ ⇒ ⇒ 改成展示真实事实源 `LLM_GATEWAY_LISTEN`，★ 默认值与 config 对齐。
	//
	// ★★ 为什么**不能**把 `LLM_GATEWAY_PORT` 登记进 envs.samples：★ 那等于
	// ★★ **给一个死变量发通行证** ⇒ ⇒ 而 `scripts/deploy-kaixuan1.sh` 恰好
	// ★★ 还在写它（★ `LLM_GATEWAY_PORT=${LISTEN_PORT}` ★）⇒ ⇒ 那是**另一个
	// ★★ 待修的口径问题**（★ 见审计档 §遗留项 ★），★ 但**本处**要先把
	// ★★ 管理台显示的事实源摆正。
	categories["server"] = []EnvVarDisplay{
		{
			Key:         "LLM_GATEWAY_LISTEN",
			Value:       getEnvOrDefault("LLM_GATEWAY_LISTEN", ":8781"),
			Description: "HTTP 监听地址（形如 :8781）",
			Sensitive:   false,
			Set:         envIsSet("LLM_GATEWAY_LISTEN"),
			Source:      envSourcePtr(resolver, "LLM_GATEWAY_LISTEN"),
		},
		{
			Key:         "LLM_GATEWAY_ENV",
			Value:       getEnvOrDefault("LLM_GATEWAY_ENV", "production"),
			Description: "运行环境",
			Sensitive:   false,
			Set:         envIsSet("LLM_GATEWAY_ENV"),
			Source:      envSourcePtr(resolver, "LLM_GATEWAY_ENV"),
		},
	}

	// Auth
	authMode := getEnvOrDefault("LLM_GATEWAY_AUTH_MODE", "native")
	categories["auth"] = []EnvVarDisplay{
		{
			Key:         "LLM_GATEWAY_AUTH_MODE",
			Value:       authMode,
			Description: "认证模式",
			Sensitive:   false,
			Set:         envIsSet("LLM_GATEWAY_AUTH_MODE"),
			Source:      envSourcePtr(resolver, "LLM_GATEWAY_AUTH_MODE"),
		},
	}

	total := 0
	for _, vars := range categories {
		total += len(vars)
	}

	envSource := resolver.sourceFor("")
	envSource.Deployment = string(resolver.shape)

	return EnvVarsSection{
		Categories: categories,
		Total:      total,
		Sensitive:  sensitiveEnvDisplays(resolver, categories),
		EnvSource:  &envSource,
	}
}

// envIsSet 判定环境变量是否真的被设置过（区别于「有默认值」）。
func envIsSet(key string) bool {
	_, ok := os.LookupEnv(key)
	return ok
}

// envSourcePtr 取某个 KEY 的落点信息（指针形态，便于 JSON 里省略空值）。
func envSourcePtr(resolver *envSourceResolver, key string) *EnvSourceInfo {
	if resolver == nil {
		return nil
	}
	info := resolver.sourceFor(key)
	return &info
}

// sensitiveEnvDisplays 列出**本部署实际配置过**的敏感环境变量。
//
// ★ 入选口径（三条同时成立）：
//
//	① 登记册（knownEnvVarsEnhanced）把它标成 sensitive；
//	② 它在**本进程环境里被设置过**，或**出现在本部署的 env 文件里**；
//	③ 它**没有**在 categories 里出现过（避免同一个键显示两遍）。
//
// ★ 第②条很重要：登记册里有几十个敏感键，但绝大多数**这台机器根本没配**
// ★ （例如只在某个供应商集成里用到的键）⇒ 全列出来只是噪音。
func sensitiveEnvDisplays(resolver *envSourceResolver, categories map[string][]EnvVarDisplay) []EnvVarDisplay {
	listed := map[string]bool{}
	for _, vars := range categories {
		for _, v := range vars {
			listed[v.Key] = true
		}
	}
	out := []EnvVarDisplay{}
	for key, meta := range knownEnvVarsEnhanced() {
		if !meta.Sensitive || listed[key] {
			continue
		}
		_, set := os.LookupEnv(key)
		inRuntime := false
		inSSOT := false
		if resolver != nil {
			if n, ok := resolver.runtimeIndex[key]; ok && n > 0 {
				inRuntime = true
			}
			if n, ok := resolver.ssotIndex[key]; ok && n > 0 {
				inSSOT = true
			}
		}
		if !set && !inRuntime && !inSSOT {
			continue
		}
		out = append(out, EnvVarDisplay{
			Key:         key,
			Value:       maskSensitive(os.Getenv(key)),
			Description: meta.Description,
			Sensitive:   true,
			Set:         set,
			Source:      envSourcePtr(resolver, key),
		})
	}
	// 稳定排序：map 迭代顺序随机 ⇒ 不排序会让页面每次刷新顺序都变。
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// getAuthConfigSection retrieves authentication configuration.
func (h *Handler) getAuthConfigSection(ctx context.Context) AuthConfigSection {
	cfg := AuthConfigSection{
		Mode: "native",
		Native: NativeAuthStatus{
			Enabled:   true,
			UserCount: 0,
		},
		Casdoor: CasdoorAuthConfig{
			Configured: false,
		},
	}

	if settings.Global == nil {
		return cfg
	}

	// Get current auth mode
	modeRaw, _, err := settings.Global.EffectiveValue(settings.ScopePlatform, "auth.mode", "")
	if err == nil {
		var mode string
		if json.Unmarshal(modeRaw, &mode) == nil {
			cfg.Mode = mode
		}
	}

	// Get native auth user count
	if h.db != nil {
		row := h.db.QueryRow(ctx, `SELECT COUNT(*) FROM users`)
		_ = row.Scan(&cfg.Native.UserCount)
	}

	// Get Casdoor configuration
	cfg.Casdoor = h.getCasdoorConfig()

	return cfg
}
