package admin

import (
	"net/http"
	"os"
	"sort"
	"strings"
	"time"
)

// EnvVarItem represents one environment variable with metadata.
type EnvVarItem struct {
	Key         string `json:"key"`
	Value       string `json:"value"`
	Category    string `json:"category"`
	Description string `json:"description"`
	Sensitive   bool   `json:"sensitive"`
	Source      string `json:"source"`
}

// registerEnvVarsRoutes installs the environment variables inspection endpoint.
func (h *Handler) registerEnvVarsRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/admin/env-vars", h.admin(h.handleEnvVars))
}

// handleEnvVars returns all relevant environment variables with masking for sensitive values.
//
// GET /api/admin/env-vars
func (h *Handler) handleEnvVars(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	// Collect environment variables with the LLM_GATEWAY_ prefix.
	items := collectEnvVars()

	// Sort by category then key for stable display order.
	sort.Slice(items, func(i, j int) bool {
		if items[i].Category != items[j].Category {
			return items[i].Category < items[j].Category
		}
		return items[i].Key < items[j].Key
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"items":              items,
		"config_file_path":   getConfigFilePath(),
		"config_file_exists": configFileExists(),
		"collected_at":       time.Now().UTC(),
	})
}

// collectEnvVars scans environment variables and returns structured items.
func collectEnvVars() []EnvVarItem {
	env := os.Environ()
	items := []EnvVarItem{}

	// Known variables with metadata.
	known := knownEnvVars()

	for _, pair := range env {
		idx := strings.Index(pair, "=")
		if idx == -1 {
			continue
		}
		key := pair[:idx]
		value := pair[idx+1:]

		// Only include LLM_GATEWAY_* and known auth-related vars.
		if !strings.HasPrefix(key, "LLM_GATEWAY_") && !isKnownAuthVar(key) {
			continue
		}

		meta, ok := known[key]
		if !ok {
			// Unknown LLM_GATEWAY_ var: use generic metadata.
			meta = EnvVarItem{
				Key:         key,
				Category:    "other",
				Description: "未在已知配置列表中",
				Sensitive:   isSensitiveKey(key),
				Source:      "environment",
			}
		}

		meta.Key = key
		meta.Value = maskValue(key, value, meta.Sensitive)
		meta.Source = "environment"

		items = append(items, meta)
	}

	return items
}

// knownEnvVars returns metadata for all documented environment variables.
func knownEnvVars() map[string]EnvVarItem {
	return map[string]EnvVarItem{
		// Infrastructure
		"LLM_GATEWAY_DATABASE_URL": {
			Category:    "infrastructure",
			Description: "PostgreSQL 数据库连接字符串",
			Sensitive:   true,
		},
		"LLM_GATEWAY_REDIS_ADDR": {
			Category:    "infrastructure",
			Description: "Redis 服务器地址",
			Sensitive:   false,
		},
		"LLM_GATEWAY_REDIS_PASSWORD": {
			Category:    "infrastructure",
			Description: "Redis 连接密码",
			Sensitive:   true,
		},
		"LLM_GATEWAY_REDIS_DB": {
			Category:    "infrastructure",
			Description: "Redis 数据库编号",
			Sensitive:   false,
		},

		// Security
		"LLM_GATEWAY_SECRET_KEY": {
			Category:    "security",
			Description: "JWT 签名密钥（必需）",
			Sensitive:   true,
		},
		"LLM_GATEWAY_CREDENTIAL_ENCRYPTION_KEY": {
			Category:    "security",
			Description: "凭据加密密钥（必需）",
			Sensitive:   true,
		},
		"CURSOR_HMAC_SECRET": {
			Category:    "security",
			Description: "Cursor 请求 HMAC 验证密钥",
			Sensitive:   true,
		},
		"LLM_GATEWAY_API_KEY": {
			Category:    "security",
			Description: "数据面 API 密钥",
			Sensitive:   true,
		},
		"LLM_GATEWAY_ADMIN_API_KEY": {
			Category:    "security",
			Description: "管理面 API 密钥",
			Sensitive:   true,
		},

		// Server
		"LLM_GATEWAY_LISTEN": {
			Category:    "server",
			Description: "HTTP 监听地址（如 :8080）",
			Sensitive:   false,
		},
		"LLM_GATEWAY_LOG_LEVEL": {
			Category:    "server",
			Description: "日志级别（debug/info/warn/error）",
			Sensitive:   false,
		},
		"LLM_GATEWAY_RUNTIME_ROLE": {
			Category:    "server",
			Description: "运行时角色（primary/standby/worker）",
			Sensitive:   false,
		},
		"LLM_GATEWAY_CORS_ORIGINS": {
			Category:    "server",
			Description: "CORS 允许的源（逗号分隔）",
			Sensitive:   false,
		},
		"LLM_GATEWAY_STATIC_DIR": {
			Category:    "server",
			Description: "静态文件目录路径",
			Sensitive:   false,
		},

		// Logging
		"LLM_GATEWAY_LOG_FILE": {
			Category:    "logging",
			Description: "日志文件路径（空=stderr）",
			Sensitive:   false,
		},
		"LLM_GATEWAY_LOG_MAX_SIZE_MB": {
			Category:    "logging",
			Description: "日志文件最大大小（MB）",
			Sensitive:   false,
		},
		"LLM_GATEWAY_LOG_MAX_BACKUPS": {
			Category:    "logging",
			Description: "保留的日志备份数量",
			Sensitive:   false,
		},
		"LLM_GATEWAY_LOG_MAX_AGE_DAYS": {
			Category:    "logging",
			Description: "日志文件保留天数",
			Sensitive:   false,
		},
		"LLM_GATEWAY_LOG_COMPRESS": {
			Category:    "logging",
			Description: "是否压缩旧日志（true/false）",
			Sensitive:   false,
		},

		// Upstream
		"LLM_GATEWAY_PYTHON_ENDPOINT": {
			Category:    "upstream",
			Description: "Python 服务端点",
			Sensitive:   false,
		},
		"LLM_GATEWAY_UPSTREAM": {
			Category:    "upstream",
			Description: "上游服务 URL",
			Sensitive:   false,
		},
		"LLM_GATEWAY_DEFAULT_PROVIDER": {
			Category:    "upstream",
			Description: "默认供应商 ID",
			Sensitive:   false,
		},
		"LLM_GATEWAY_DEFAULT_CREDENTIAL": {
			Category:    "upstream",
			Description: "默认凭据 ID",
			Sensitive:   false,
		},

		// Timeouts
		"LLM_GATEWAY_UPSTREAM_TIMEOUT": {
			Category:    "timeout",
			Description: "上游请求超时（秒）",
			Sensitive:   false,
		},
		"LLM_GATEWAY_STREAM_TIMEOUT": {
			Category:    "timeout",
			Description: "流式响应总超时（秒）",
			Sensitive:   false,
		},
		"LLM_GATEWAY_STREAM_CHUNK_TIMEOUT": {
			Category:    "timeout",
			Description: "流式响应块间隔超时（秒）",
			Sensitive:   false,
		},
		"LLM_GATEWAY_FIRST_BYTE_TIMEOUT": {
			Category:    "timeout",
			Description: "首字节超时（秒）",
			Sensitive:   false,
		},
		"LLM_GATEWAY_KEEPALIVE_INTERVAL": {
			Category:    "timeout",
			Description: "保活间隔（秒）",
			Sensitive:   false,
		},

		// Session
		"LLM_GATEWAY_SESSION_TTL_HOURS": {
			Category:    "session",
			Description: "会话 TTL（小时）",
			Sensitive:   false,
		},
		"LLM_GATEWAY_PENDING_TTL_SECONDS": {
			Category:    "session",
			Description: "待定状态 TTL（秒）",
			Sensitive:   false,
		},

		// Authentication
		"LLM_GATEWAY_AUTH_MODE": {
			Category:    "authentication",
			Description: "认证模式（native/casdoor）",
			Sensitive:   false,
		},
		"LLM_GATEWAY_ADMIN_PASSWORD": {
			Category:    "authentication",
			Description: "管理员默认密码",
			Sensitive:   true,
		},

		// Config
		"LLM_GATEWAY_CONFIG_FILE": {
			Category:    "config",
			Description: "配置文件路径",
			Sensitive:   false,
		},

		// Proxy
		"LLM_GATEWAY_TRUSTED_PROXY_CIDRS": {
			Category:    "network",
			Description: "受信任代理 CIDR 列表",
			Sensitive:   false,
		},

		// Features
		"LLM_GATEWAY_STREAM_RETRY_ENABLED": {
			Category:    "features",
			Description: "启用流式重试",
			Sensitive:   false,
		},
		"LLM_GATEWAY_REQUEST_SURVIVAL_ENABLED": {
			Category:    "features",
			Description: "启用请求存活协调",
			Sensitive:   false,
		},
		"LLM_GATEWAY_REQUEST_SURVIVAL_DURABLE_ENABLED": {
			Category:    "features",
			Description: "启用持久化任务接管",
			Sensitive:   false,
		},
	}
}

// isKnownAuthVar checks if a key is a known non-LLM_GATEWAY auth variable.
func isKnownAuthVar(key string) bool {
	return key == "CURSOR_HMAC_SECRET"
}

// isSensitiveKey heuristically determines if a key name suggests sensitive content.
func isSensitiveKey(key string) bool {
	lower := strings.ToLower(key)
	return strings.Contains(lower, "password") ||
		strings.Contains(lower, "secret") ||
		strings.Contains(lower, "key") ||
		strings.Contains(lower, "token") ||
		strings.Contains(lower, "credential")
}

// maskValue masks sensitive values for display.
func maskValue(key, value string, sensitive bool) string {
	if !sensitive || value == "" {
		return value
	}

	// Special handling for DATABASE_URL.
	if strings.HasSuffix(key, "DATABASE_URL") {
		return maskDatabaseURL(value)
	}

	// Generic masking: show first 3 and last 3 characters.
	if len(value) <= 10 {
		return "***"
	}
	return value[:3] + "***" + value[len(value)-3:]
}

// maskDatabaseURL masks the password in a PostgreSQL connection string.
func maskDatabaseURL(url string) string {
	// postgresql://user:password@host:port/database
	if !strings.Contains(url, "://") {
		return "***"
	}

	parts := strings.SplitN(url, "://", 2)
	if len(parts) != 2 {
		return "***"
	}

	protocol := parts[0]
	rest := parts[1]

	// Find @ to separate auth from host.
	atIdx := strings.Index(rest, "@")
	if atIdx == -1 {
		// No auth part.
		return protocol + "://" + rest
	}

	auth := rest[:atIdx]
	hostAndDB := rest[atIdx:]

	// Mask password in auth part (user:password).
	colonIdx := strings.Index(auth, ":")
	if colonIdx == -1 {
		// No password.
		return protocol + "://" + rest
	}

	user := auth[:colonIdx]
	return protocol + "://" + user + ":***" + hostAndDB
}

// getConfigFilePath returns the config file path (from env or default).
func getConfigFilePath() string {
	if p := os.Getenv("LLM_GATEWAY_CONFIG_FILE"); p != "" {
		return p
	}
	return "./config.yml"
}

// configFileExists checks if the config file exists.
func configFileExists() bool {
	path := getConfigFilePath()
	_, err := os.Stat(path)
	return err == nil
}
