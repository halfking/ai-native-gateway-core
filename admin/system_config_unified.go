package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"time"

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
	Current string                       `json:"current"`
	Source  string                       `json:"source"`
	Choices []TimezoneChoice             `json:"choices"`
	Offset  string                       `json:"offset"`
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
}

// EnvVarDisplay represents a single environment variable for display.
type EnvVarDisplay struct {
	Key         string `json:"key"`
	Value       string `json:"value"`
	Description string `json:"description"`
	Sensitive   bool   `json:"sensitive"`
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
}

// handleSystemConfigUnified returns the unified system configuration view.
//
// GET /api/admin/system-config-unified
func (h *Handler) handleSystemConfigUnified(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	if settings.Global == nil {
		writeError(w, http.StatusServiceUnavailable, "settings not initialized")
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

	writeJSON(w, http.StatusOK, resp)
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

	// Database
	categories["database"] = []EnvVarDisplay{
		{
			Key:         "LLM_GATEWAY_DATABASE_URL",
			Value:       maskSensitive(os.Getenv("LLM_GATEWAY_DATABASE_URL")),
			Description: "数据库连接URL",
			Sensitive:   true,
		},
	}

	// Redis
	categories["redis"] = []EnvVarDisplay{
		{
			Key:         "LLM_GATEWAY_REDIS_ADDR",
			Value:       getEnvOrDefault("LLM_GATEWAY_REDIS_ADDR", "localhost:6379"),
			Description: "Redis地址",
			Sensitive:   false,
		},
		{
			Key:         "LLM_GATEWAY_REDIS_PASSWORD",
			Value:       maskSensitive(os.Getenv("LLM_GATEWAY_REDIS_PASSWORD")),
			Description: "Redis密码",
			Sensitive:   true,
		},
	}

	// Storage
	categories["storage"] = []EnvVarDisplay{
		{
			Key:         "LLM_GATEWAY_ATTACHMENT_DIR",
			Value:       getEnvOrDefault("LLM_GATEWAY_ATTACHMENT_DIR", "(未设置)"),
			Description: "附件存储目录",
			Sensitive:   false,
		},
		{
			Key:         "LLM_GATEWAY_CACHE_DIR",
			Value:       getEnvOrDefault("LLM_GATEWAY_CACHE_DIR", "(未设置)"),
			Description: "缓存目录",
			Sensitive:   false,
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
		},
		{
			Key:         "LLM_GATEWAY_ENV",
			Value:       getEnvOrDefault("LLM_GATEWAY_ENV", "production"),
			Description: "运行环境",
			Sensitive:   false,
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
		},
	}

	total := 0
	for _, vars := range categories {
		total += len(vars)
	}

	return EnvVarsSection{
		Categories: categories,
		Total:      total,
	}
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
