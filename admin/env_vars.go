package admin

import (
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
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
	// 新增字段：增强运维友好度
	Impact        string   `json:"impact"`                 // 影响范围说明
	DefaultValue  string   `json:"default_value"`          // 默认值或推荐值
	Required      bool     `json:"required"`               // 是否必需
	RestartNeeded bool     `json:"restart_needed"`         // 修改后是否需要重启
	RelatedVars   []string `json:"related_vars,omitempty"` // 相关联的其他变量
	Examples      []string `json:"examples,omitempty"`     // 配置示例
	SecurityLevel string   `json:"security_level"`         // 安全级别：critical/high/medium/low
}

// EnvVarConfigFile represents a configuration file with its variables.
type EnvVarConfigFile struct {
	Path        string       `json:"path"`
	Exists      bool         `json:"exists"`
	Description string       `json:"description"`
	Variables   []EnvVarItem `json:"variables"`
	Template    string       `json:"template,omitempty"` // 配置模板
}

// EnvVarsResponse represents the complete environment variables report.
type EnvVarsResponse struct {
	Items           []EnvVarItem       `json:"items"`
	ConfigFiles     []EnvVarConfigFile `json:"config_files"`
	SecurityAudit   SecurityAuditInfo  `json:"security_audit"`
	DeploymentGuide DeploymentGuide    `json:"deployment_guide"`
	CollectedAt     time.Time          `json:"collected_at"`
}

// SecurityAuditInfo contains security-critical configuration audit.
type SecurityAuditInfo struct {
	CriticalVars    []string `json:"critical_vars"`   // 关键变量列表
	MissingVars     []string `json:"missing_vars"`    // 缺失的必需变量
	WeakConfig      []string `json:"weak_config"`     // 弱配置警告
	Recommendations []string `json:"recommendations"` // 安全建议
}

// DeploymentGuide provides deployment instructions.
type DeploymentGuide struct {
	QuickStart      string            `json:"quick_start"`       // 快速开始指南
	EnvFileTemplate string            `json:"env_file_template"` // .env 文件模板
	CommonIssues    []DeploymentIssue `json:"common_issues"`     // 常见问题
}

// DeploymentIssue describes a common deployment issue.
type DeploymentIssue struct {
	Problem  string `json:"problem"`
	Symptom  string `json:"symptom"`
	Solution string `json:"solution"`
}

// registerEnvVarsRoutes installs the environment variables inspection endpoint.
func (h *Handler) registerEnvVarsRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/admin/env-vars", h.admin(h.handleEnvVars))
	mux.HandleFunc("/api/admin/env-vars/security-audit", h.admin(h.handleEnvVarsSecurityAudit))
	mux.HandleFunc("/api/admin/env-vars/deployment-guide", h.admin(h.handleEnvVarsDeploymentGuide))
}

// handleEnvVars returns all relevant environment variables with enhanced metadata.
//
// GET /api/admin/env-vars
func (h *Handler) handleEnvVars(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}

	// Collect environment variables with enhanced metadata.
	items := collectEnvVarsEnhanced()

	// Sort by security level (critical first), then by category, then by key.
	sort.Slice(items, func(i, j int) bool {
		levelOrder := map[string]int{"critical": 0, "high": 1, "medium": 2, "low": 3}
		if levelOrder[items[i].SecurityLevel] != levelOrder[items[j].SecurityLevel] {
			return levelOrder[items[i].SecurityLevel] < levelOrder[items[j].SecurityLevel]
		}
		if items[i].Category != items[j].Category {
			return items[i].Category < items[j].Category
		}
		return items[i].Key < items[j].Key
	})

	// Collect configuration files.
	configFiles := collectConfigFiles(items)

	// Perform security audit.
	securityAudit := performSecurityAudit(items)

	// Generate deployment guide.
	deploymentGuide := generateDeploymentGuide()

	resp := EnvVarsResponse{
		Items:           items,
		ConfigFiles:     configFiles,
		SecurityAudit:   securityAudit,
		DeploymentGuide: deploymentGuide,
		CollectedAt:     time.Now().UTC(),
	}
	respPkg.WriteJSON(w, http.StatusOK, resp)
}

// handleEnvVarsSecurityAudit returns security audit for environment variables.
//
// GET /api/admin/env-vars/security-audit
func (h *Handler) handleEnvVarsSecurityAudit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}

	items := collectEnvVarsEnhanced()
	audit := performSecurityAudit(items)
	respPkg.WriteJSON(w, http.StatusOK, audit)
}

// handleEnvVarsDeploymentGuide returns deployment guide.
//
// GET /api/admin/env-vars/deployment-guide
func (h *Handler) handleEnvVarsDeploymentGuide(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}

	guide := generateDeploymentGuide()
	respPkg.WriteJSON(w, http.StatusOK, guide)
}

// collectEnvVarsEnhanced scans environment variables and returns enhanced items.
func collectEnvVarsEnhanced() []EnvVarItem {
	env := os.Environ()
	items := []EnvVarItem{}

	// Known variables with enhanced metadata.
	known := knownEnvVarsEnhanced()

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
				Key:           key,
				Category:      "other",
				Description:   "未在已知配置列表中",
				Sensitive:     isSensitiveKey(key),
				Source:        "environment",
				Impact:        "影响范围未知，请查阅文档",
				Required:      false,
				RestartNeeded: true,
				SecurityLevel: "medium",
			}
		}

		meta.Key = key
		meta.Value = maskValue(key, value, meta.Sensitive)
		meta.Source = "environment"

		items = append(items, meta)
	}

	return items
}

// knownEnvVarsEnhanced returns enhanced metadata for all documented environment variables.
func knownEnvVarsEnhanced() map[string]EnvVarItem {
	return map[string]EnvVarItem{
		// ========== Critical Infrastructure ==========
		"LLM_GATEWAY_DATABASE_URL": {
			Category:      "infrastructure",
			Description:   "PostgreSQL 数据库连接字符串",
			Sensitive:     true,
			Impact:        "【关键】所有数据持久化依赖此配置，错误配置导致服务无法启动",
			DefaultValue:  "无默认值，必须配置",
			Required:      true,
			RestartNeeded: true,
			Examples: []string{
				"postgresql://user:pass@localhost:5432/llmgw",
				"postgresql://user:pass@db.example.com:5432/llmgw?sslmode=require",
			},
			SecurityLevel: "critical",
		},
		"LLM_GATEWAY_SECRET_KEY": {
			Category:      "security",
			Description:   "JWT 签名密钥（必需）",
			Sensitive:     true,
			Impact:        "【关键】用于 JWT token 签名，改变后所有现有 token 失效，用户需重新登录",
			DefaultValue:  "无默认值，必须配置且至少32字符",
			Required:      true,
			RestartNeeded: true,
			RelatedVars:   []string{"LLM_GATEWAY_API_KEY"},
			Examples: []string{
				"$(openssl rand -base64 32)",
				"使用强随机字符串，至少32字符",
			},
			SecurityLevel: "critical",
		},
		"LLM_GATEWAY_CREDENTIAL_ENCRYPTION_KEY": {
			Category:      "security",
			Description:   "凭据加密密钥（必需）",
			Sensitive:     true,
			Impact:        "【关键】用于加密数据库中的供应商凭据，改变后现有凭据无法解密",
			DefaultValue:  "无默认值，必须配置且32字节（base64编码后44字符）",
			Required:      true,
			RestartNeeded: true,
			Examples: []string{
				"$(openssl rand -base64 32)",
			},
			SecurityLevel: "critical",
		},

		// ========== High Security ==========
		"CURSOR_HMAC_SECRET": {
			Category:      "security",
			Description:   "Cursor 请求 HMAC 验证密钥",
			Sensitive:     true,
			Impact:        "【高】用于验证 Cursor 客户端请求签名，未配置则禁用 Cursor 集成",
			DefaultValue:  "空（禁用 Cursor 验证）",
			Required:      false,
			RestartNeeded: true,
			SecurityLevel: "high",
		},
		"LLM_GATEWAY_API_KEY": {
			Category:      "security",
			Description:   "数据面 API 密钥",
			Sensitive:     true,
			Impact:        "【高】用于数据面 API 认证，改变后客户端需更新密钥",
			DefaultValue:  "空（禁用数据面 API key 认证）",
			Required:      false,
			RestartNeeded: true,
			RelatedVars:   []string{"LLM_GATEWAY_SECRET_KEY"},
			SecurityLevel: "high",
		},
		"LLM_GATEWAY_ADMIN_API_KEY": {
			Category:      "security",
			Description:   "管理面 API 密钥",
			Sensitive:     true,
			Impact:        "【高】用于管理面 API 认证（已废弃，建议使用 JWT）",
			DefaultValue:  "空",
			Required:      false,
			RestartNeeded: true,
			SecurityLevel: "high",
		},
		"LLM_GATEWAY_ADMIN_PASSWORD": {
			Category:      "authentication",
			Description:   "管理员默认密码",
			Sensitive:     true,
			Impact:        "【高】admin 用户的初始密码，首次登录后应立即修改",
			DefaultValue:  "admin（不安全，生产环境必须修改）",
			Required:      false,
			RestartNeeded: false,
			SecurityLevel: "high",
		},

		// ========== Infrastructure ==========
		"LLM_GATEWAY_REDIS_ADDR": {
			Category:      "infrastructure",
			Description:   "Redis 服务器地址",
			Sensitive:     false,
			Impact:        "【中】缓存、会话、限流依赖 Redis，未配置则使用内存模式（不支持多实例）",
			DefaultValue:  "localhost:6379",
			Required:      false,
			RestartNeeded: true,
			RelatedVars:   []string{"LLM_GATEWAY_REDIS_PASSWORD", "LLM_GATEWAY_REDIS_DB"},
			Examples: []string{
				"localhost:6379",
				"redis.example.com:6379",
			},
			SecurityLevel: "medium",
		},
		"LLM_GATEWAY_REDIS_PASSWORD": {
			Category:      "infrastructure",
			Description:   "Redis 连接密码",
			Sensitive:     true,
			Impact:        "【中】Redis 认证，错误密码导致缓存功能失效",
			DefaultValue:  "空（无密码）",
			Required:      false,
			RestartNeeded: true,
			RelatedVars:   []string{"LLM_GATEWAY_REDIS_ADDR"},
			SecurityLevel: "medium",
		},
		"LLM_GATEWAY_REDIS_DB": {
			Category:      "infrastructure",
			Description:   "Redis 数据库编号",
			Sensitive:     false,
			Impact:        "【低】Redis 数据库隔离，不同环境使用不同编号避免冲突",
			DefaultValue:  "0",
			Required:      false,
			RestartNeeded: true,
			RelatedVars:   []string{"LLM_GATEWAY_REDIS_ADDR"},
			Examples: []string{
				"0（生产）",
				"1（测试）",
				"2（开发）",
			},
			SecurityLevel: "low",
		},

		// ========== Server Configuration ==========
		"LLM_GATEWAY_LISTEN": {
			Category:      "server",
			Description:   "HTTP 监听地址（如 :8080）",
			Sensitive:     false,
			Impact:        "【中】服务监听端口，改变需同步更新 nginx/负载均衡配置",
			DefaultValue:  ":8080",
			Required:      false,
			RestartNeeded: true,
			Examples: []string{
				":8080（监听所有接口）",
				"127.0.0.1:8080（仅本机访问）",
			},
			SecurityLevel: "medium",
		},
		"LLM_GATEWAY_LOG_LEVEL": {
			Category:      "server",
			Description:   "日志级别（debug/info/warn/error）",
			Sensitive:     false,
			Impact:        "【低】日志详细程度，debug 级别会显著增加日志量",
			DefaultValue:  "info",
			Required:      false,
			RestartNeeded: false,
			Examples: []string{
				"info（生产推荐）",
				"debug（开发调试）",
				"warn（仅警告和错误）",
			},
			SecurityLevel: "low",
		},
		"LLM_GATEWAY_RUNTIME_ROLE": {
			Category:      "server",
			Description:   "运行时角色（primary/standby/worker）",
			Sensitive:     false,
			Impact:        "【中】控制后台任务执行，standby 不运行后台任务避免竞争",
			DefaultValue:  "primary",
			Required:      false,
			RestartNeeded: true,
			RelatedVars:   []string{"LLM_GATEWAY_LISTEN"},
			Examples: []string{
				"primary（主实例，运行后台任务）",
				"standby（备用实例，仅处理流量）",
			},
			SecurityLevel: "medium",
		},

		// ========== Authentication & Authorization ==========
		"LLM_GATEWAY_AUTH_MODE": {
			Category:      "authentication",
			Description:   "认证模式（native/casdoor）",
			Sensitive:     false,
			Impact:        "【高】切换认证方式，casdoor 需配置相关参数，切换后需重启",
			DefaultValue:  "native",
			Required:      false,
			RestartNeeded: true,
			RelatedVars: []string{
				"auth.casdoor.endpoint（settings_kv）",
				"auth.casdoor.client_id（settings_kv）",
			},
			Examples: []string{
				"native（本地用户表）",
				"casdoor（统一认证平台）",
			},
			SecurityLevel: "high",
		},

		// ========== Network & Proxy ==========
		"LLM_GATEWAY_TRUSTED_PROXY_CIDRS": {
			Category:      "network",
			Description:   "受信任代理 CIDR 列表",
			Sensitive:     false,
			Impact:        "【高】控制是否信任 X-Forwarded-For 头，错误配置导致 IP 伪造漏洞",
			DefaultValue:  "127.0.0.1/32,::1/128（仅本机）",
			Required:      false,
			RestartNeeded: true,
			Examples: []string{
				"10.0.0.0/8,172.16.0.0/12（内网）",
				"127.0.0.1/32（仅本机）",
			},
			SecurityLevel: "high",
		},

		// ========== Feature Flags ==========
		"LLM_GATEWAY_STREAM_RETRY_ENABLED": {
			Category:      "features",
			Description:   "启用流式重试",
			Sensitive:     false,
			Impact:        "【中】上游5xx/429时自动重试，可能延长响应时间",
			DefaultValue:  "false",
			Required:      false,
			RestartNeeded: true,
			RelatedVars: []string{
				"LLM_GATEWAY_STREAM_RETRY_MAX_RETRIES",
				"LLM_GATEWAY_STREAM_RETRY_BASE_DELAY_MS",
			},
			Examples: []string{
				"true（启用）",
				"false（禁用，默认）",
			},
			SecurityLevel: "low",
		},

		// ========== Timeouts ==========
		"LLM_GATEWAY_UPSTREAM_TIMEOUT": {
			Category:      "timeout",
			Description:   "上游请求超时（秒）",
			Sensitive:     false,
			Impact:        "【中】非流式请求总超时，过短导致长文本请求失败",
			DefaultValue:  "300（5分钟）",
			Required:      false,
			RestartNeeded: true,
			RelatedVars: []string{
				"LLM_GATEWAY_STREAM_TIMEOUT",
				"LLM_GATEWAY_FIRST_BYTE_TIMEOUT",
			},
			Examples: []string{
				"60（1分钟，快速响应场景）",
				"300（5分钟，默认）",
				"600（10分钟，长文本处理）",
			},
			SecurityLevel: "low",
		},
		"LLM_GATEWAY_STREAM_TIMEOUT": {
			Category:      "timeout",
			Description:   "流式响应总超时（秒）",
			Sensitive:     false,
			Impact:        "【中】流式请求总超时，过短导致长对话中断",
			DefaultValue:  "1800（30分钟）",
			Required:      false,
			RestartNeeded: true,
			RelatedVars: []string{
				"LLM_GATEWAY_STREAM_CHUNK_TIMEOUT",
				"LLM_GATEWAY_FIRST_BYTE_TIMEOUT",
			},
			Examples: []string{
				"600（10分钟）",
				"1800（30分钟，默认）",
				"3600（1小时，长对话场景）",
			},
			SecurityLevel: "low",
		},

		// ========== Session ==========
		"LLM_GATEWAY_SESSION_TTL_HOURS": {
			Category:      "session",
			Description:   "会话 TTL（小时）",
			Sensitive:     false,
			Impact:        "【低】会话过期时间，影响用户重新登录频率",
			DefaultValue:  "168（7天）",
			Required:      false,
			RestartNeeded: false,
			Examples: []string{
				"24（1天）",
				"168（7天，默认）",
				"720（30天）",
			},
			SecurityLevel: "low",
		},
	}
}

// collectConfigFiles generates configuration file templates.
func collectConfigFiles(items []EnvVarItem) []EnvVarConfigFile {
	files := []EnvVarConfigFile{}

	// 1. Main .env file
	mainEnvVars := []EnvVarItem{}
	for _, item := range items {
		if item.Required || item.SecurityLevel == "critical" || item.SecurityLevel == "high" {
			mainEnvVars = append(mainEnvVars, item)
		}
	}

	files = append(files, EnvVarConfigFile{
		Path:        ".env",
		Exists:      fileExists(".env"),
		Description: "主配置文件（生产环境必需）",
		Variables:   mainEnvVars,
		Template:    generateEnvTemplate(mainEnvVars),
	})

	// 2. Docker .env file
	files = append(files, EnvVarConfigFile{
		Path:        "docker.env",
		Exists:      fileExists("docker.env"),
		Description: "Docker 部署配置",
		Variables:   mainEnvVars,
		Template:    generateDockerEnvTemplate(mainEnvVars),
	})

	// 3. Systemd environment file
	files = append(files, EnvVarConfigFile{
		Path:        "/etc/systemd/system/llm-gateway.service.d/override.conf",
		Exists:      fileExists("/etc/systemd/system/llm-gateway.service.d/override.conf"),
		Description: "Systemd 服务配置",
		Variables:   mainEnvVars,
		Template:    generateSystemdTemplate(mainEnvVars),
	})

	return files
}

// performSecurityAudit performs security audit on environment variables.
func performSecurityAudit(items []EnvVarItem) SecurityAuditInfo {
	audit := SecurityAuditInfo{
		CriticalVars:    []string{},
		MissingVars:     []string{},
		WeakConfig:      []string{},
		Recommendations: []string{},
	}

	// Collect critical variables.
	for _, item := range items {
		if item.SecurityLevel == "critical" {
			audit.CriticalVars = append(audit.CriticalVars, item.Key)
		}
	}

	// Check for missing required variables.
	for _, item := range items {
		if item.Required && item.Value == "" {
			audit.MissingVars = append(audit.MissingVars, item.Key)
		}
	}

	// Check for weak configurations.
	for _, item := range items {
		if item.Key == "LLM_GATEWAY_ADMIN_PASSWORD" && (item.Value == "admin" || item.Value == "adm***") {
			audit.WeakConfig = append(audit.WeakConfig, "管理员密码使用默认值，存在安全风险")
		}
		if item.Key == "LLM_GATEWAY_SECRET_KEY" && len(item.Value) < 32 {
			audit.WeakConfig = append(audit.WeakConfig, "JWT 密钥长度不足32字符")
		}
	}

	// Generate recommendations.
	if len(audit.MissingVars) > 0 {
		audit.Recommendations = append(audit.Recommendations, "配置缺失的必需变量以确保服务正常运行")
	}
	if len(audit.WeakConfig) > 0 {
		audit.Recommendations = append(audit.Recommendations, "修复弱配置以提升安全性")
	}
	audit.Recommendations = append(audit.Recommendations, "定期轮换关键密钥（SECRET_KEY、CREDENTIAL_ENCRYPTION_KEY）")
	audit.Recommendations = append(audit.Recommendations, "使用 Redis 密码保护缓存服务")
	audit.Recommendations = append(audit.Recommendations, "限制 TRUSTED_PROXY_CIDRS 为实际代理IP范围")

	return audit
}

// generateDeploymentGuide generates deployment instructions.
func generateDeploymentGuide() DeploymentGuide {
	return DeploymentGuide{
		QuickStart: `
1. 复制 .env.example 为 .env
2. 配置必需变量（DATABASE_URL、SECRET_KEY、CREDENTIAL_ENCRYPTION_KEY）
3. 根据部署方式选择配置文件（Docker 使用 docker.env，Systemd 使用 service 配置）
4. 启动服务并验证连接
`,
		EnvFileTemplate: generateQuickStartTemplate(),
		CommonIssues: []DeploymentIssue{
			{
				Problem:  "服务无法启动",
				Symptom:  "日志显示 'database connection failed'",
				Solution: "检查 LLM_GATEWAY_DATABASE_URL 是否正确，确保数据库可达",
			},
			{
				Problem:  "所有用户 token 失效",
				Symptom:  "用户需要重新登录",
				Solution: "LLM_GATEWAY_SECRET_KEY 已改变，这是预期行为",
			},
			{
				Problem:  "Redis 连接失败",
				Symptom:  "日志显示 'redis: connection refused'",
				Solution: "检查 LLM_GATEWAY_REDIS_ADDR 和 REDIS_PASSWORD，或临时移除 Redis 配置使用内存模式",
			},
		},
	}
}

// Helper functions

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func generateEnvTemplate(vars []EnvVarItem) string {
	var b strings.Builder
	b.WriteString("# LLM Gateway 环境变量配置\n")
	b.WriteString("# 生成时间：" + time.Now().Format("2006-01-02 15:04:05") + "\n\n")

	for _, v := range vars {
		b.WriteString("# " + v.Description + "\n")
		b.WriteString("# 影响：" + v.Impact + "\n")
		if v.DefaultValue != "" {
			b.WriteString("# 默认值：" + v.DefaultValue + "\n")
		}
		if v.Required {
			b.WriteString("# 【必需】\n")
		}
		if len(v.Examples) > 0 {
			b.WriteString("# 示例：\n")
			for _, ex := range v.Examples {
				b.WriteString("#   " + v.Key + "=" + ex + "\n")
			}
		}
		b.WriteString(v.Key + "=\n\n")
	}

	return b.String()
}

func generateDockerEnvTemplate(vars []EnvVarItem) string {
	var b strings.Builder
	b.WriteString("# Docker 部署环境变量\n\n")
	for _, v := range vars {
		b.WriteString("# " + v.Description + "\n")
		b.WriteString(v.Key + "=\n")
	}
	return b.String()
}

func generateSystemdTemplate(vars []EnvVarItem) string {
	var b strings.Builder
	b.WriteString("[Service]\n")
	for _, v := range vars {
		b.WriteString("# " + v.Description + "\n")
		b.WriteString("Environment=\"" + v.Key + "=\"\n")
	}
	return b.String()
}

func generateQuickStartTemplate() string {
	return `# 最小配置（生产环境）
LLM_GATEWAY_DATABASE_URL=postgresql://user:pass@localhost:5432/llmgw
LLM_GATEWAY_SECRET_KEY=$(openssl rand -base64 32)
LLM_GATEWAY_CREDENTIAL_ENCRYPTION_KEY=$(openssl rand -base64 32)
LLM_GATEWAY_LISTEN=:8080
`
}

// Existing helper functions (unchanged)
func isKnownAuthVar(key string) bool {
	return key == "CURSOR_HMAC_SECRET"
}

func isSensitiveKey(key string) bool {
	lower := strings.ToLower(key)
	return strings.Contains(lower, "password") ||
		strings.Contains(lower, "secret") ||
		strings.Contains(lower, "key") ||
		strings.Contains(lower, "token") ||
		strings.Contains(lower, "credential")
}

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

func maskDatabaseURL(url string) string {
	if !strings.Contains(url, "://") {
		return "***"
	}

	parts := strings.SplitN(url, "://", 2)
	if len(parts) != 2 {
		return "***"
	}

	protocol := parts[0]
	rest := parts[1]

	atIdx := strings.Index(rest, "@")
	if atIdx == -1 {
		return protocol + "://" + rest
	}

	auth := rest[:atIdx]
	hostAndDB := rest[atIdx:]

	colonIdx := strings.Index(auth, ":")
	if colonIdx == -1 {
		return protocol + "://" + rest
	}

	user := auth[:colonIdx]
	return protocol + "://" + user + ":***" + hostAndDB
}
