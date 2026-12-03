package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ConfigSource represents where a configuration value comes from.
type ConfigSource string

const (
	SourceEnv      ConfigSource = "env"
	SourceDatabase ConfigSource = "database"
	SourceConfig   ConfigSource = "config"
)

// SystemSetting represents a single system configuration item.
type SystemSetting struct {
	Key           string       `json:"key"`
	Value         interface{}  `json:"value"`
	Source        ConfigSource `json:"source"`
	Editable      bool         `json:"editable"`
	Description   string       `json:"description"`
	Type          string       `json:"type"` // string, int, bool, path, enum
	DefaultValue  interface{}  `json:"default_value,omitempty"`
	Required      bool         `json:"required"`
	RestartNeeded bool         `json:"restart_needed"`
	EnumValues    []string     `json:"enum_values,omitempty"`
}

// DiskSpaceInfo represents disk space information for a path.
type DiskSpaceInfo struct {
	Total       uint64  `json:"total"`
	Used        uint64  `json:"used"`
	Available   uint64  `json:"available"`
	UsedPercent float64 `json:"used_percent"`
}

// FileSystemItem represents a file or directory.
type FileSystemItem struct {
	Name     string `json:"name"`
	Type     string `json:"type"` // "file" or "dir"
	Size     int64  `json:"size"`
	ModTime  int64  `json:"mod_time"`
	Writable bool   `json:"writable"`
}

// FileSystemBrowseResponse represents the response for filesystem browsing.
type FileSystemBrowseResponse struct {
	CurrentPath string           `json:"current_path"`
	ParentPath  string           `json:"parent_path"`
	Items       []FileSystemItem `json:"items"`
	DiskSpace   DiskSpaceInfo    `json:"disk_space"`
	Writable    bool             `json:"writable"`
}

// registerSystemSettingsRoutes installs the unified system settings endpoints.
// Routes:
// - GET /api/admin/system-settings/all
// - POST /api/admin/system-settings/validate
// - PUT /api/admin/system-settings/{key}
// - GET /api/admin/fs/browse
// - POST /api/admin/fs/mkdir
func (h *Handler) registerSystemSettingsRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/admin/system-settings/all", h.admin(h.handleGetAllSettings))
	mux.HandleFunc("/api/admin/system-settings/validate", h.admin(h.handleValidateSettings))
	mux.HandleFunc("/api/admin/system-settings/", h.admin(h.handleSystemSettingRouter))
	mux.HandleFunc("/api/admin/fs/browse", h.admin(h.handleBrowseFileSystem))
	mux.HandleFunc("/api/admin/fs/mkdir", h.admin(h.handleCreateDirectory))
}

// handleGetAllSettings returns all system settings with their sources.
//
// GET /api/admin/settings/all
func (h *Handler) handleGetAllSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	ctx := r.Context()
	settingsMap := make(map[string]SystemSetting)

	// Database settings
	settingsMap["log_level"] = SystemSetting{
		Key:           "log_level",
		Value:         getEnvOrDefault("LLM_GATEWAY_LOG_LEVEL", "info"),
		Source:        getConfigSource("LLM_GATEWAY_LOG_LEVEL", SourceDatabase),
		Editable:      true,
		Description:   "日志级别：控制系统日志的详细程度",
		Type:          "enum",
		DefaultValue:  "info",
		Required:      false,
		RestartNeeded: false,
		EnumValues:    []string{"debug", "info", "warn", "error"},
	}

	settingsMap["timezone"] = SystemSetting{
		Key:           "timezone",
		Value:         getSystemTimezone(ctx, h.db),
		Source:        SourceDatabase,
		Editable:      true,
		Description:   "系统时区：影响日志时间戳、统计报表的时间显示",
		Type:          "enum",
		DefaultValue:  "Asia/Shanghai",
		Required:      true,
		RestartNeeded: false,
		EnumValues:    []string{"Asia/Shanghai", "UTC", "America/New_York", "Europe/London"},
	}

	// Environment variables (read-only)
	settingsMap["database_url"] = SystemSetting{
		Key:           "database_url",
		Value:         maskSensitive(os.Getenv("LLM_GATEWAY_DATABASE_URL")),
		Source:        SourceEnv,
		Editable:      false,
		Description:   "数据库连接URL：修改需要重启服务（配置文件或环境变量）",
		Type:          "string",
		Required:      true,
		RestartNeeded: true,
	}

	settingsMap["redis_addr"] = SystemSetting{
		Key:           "redis_addr",
		Value:         getEnvOrDefault("LLM_GATEWAY_REDIS_ADDR", "localhost:6379"),
		Source:        getConfigSource("LLM_GATEWAY_REDIS_ADDR", SourceConfig),
		Editable:      false,
		Description:   "Redis地址：用于会话状态、缓存等（配置文件或环境变量）",
		Type:          "string",
		Required:      true,
		RestartNeeded: true,
	}

	// Storage settings
	attachmentMode := getAttachmentStorageMode(ctx, h.db)
	settingsMap["attachment_storage_mode"] = SystemSetting{
		Key:           "attachment_storage_mode",
		Value:         attachmentMode,
		Source:        SourceDatabase,
		Editable:      true,
		Description:   "附件存储模式：filesystem（本地文件系统）或 oss（对象存储）",
		Type:          "enum",
		DefaultValue:  "filesystem",
		Required:      true,
		RestartNeeded: false,
		EnumValues:    []string{"filesystem", "oss"},
	}

	if attachmentMode == "filesystem" {
		settingsMap["attachment_local_path"] = SystemSetting{
			Key:           "attachment_local_path",
			Value:         getEnvOrDefault("LLM_GATEWAY_ATTACHMENT_PATH", "/tmp/attachments"),
			Source:        getConfigSource("LLM_GATEWAY_ATTACHMENT_PATH", SourceConfig),
			Editable:      true,
			Description:   "本地附件存储路径：确保有足够的磁盘空间和写权限",
			Type:          "path",
			DefaultValue:  "/tmp/attachments",
			Required:      true,
			RestartNeeded: false,
		}
	}

	// Session settings
	settingsMap["session_ttl_hours"] = SystemSetting{
		Key:           "session_ttl_hours",
		Value:         getEnvOrDefault("LLM_GATEWAY_SESSION_TTL_HOURS", "24"),
		Source:        getConfigSource("LLM_GATEWAY_SESSION_TTL_HOURS", SourceConfig),
		Editable:      true,
		Description:   "会话过期时间（小时）：超过此时间的会话将被清理",
		Type:          "int",
		DefaultValue:  24,
		Required:      false,
		RestartNeeded: false,
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"settings":     settingsMap,
		"collected_at": nowUTC(),
	})
}

// handleValidateSettings validates a configuration before applying it.
//
// POST /api/admin/settings/validate
func (h *Handler) handleValidateSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	var req struct {
		Setting string                 `json:"setting"`
		Config  map[string]interface{} `json:"config"`
	}

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}

	result := validateSetting(req.Setting, req.Config, h.db)

	writeJSON(w, http.StatusOK, result)
}

// handleBrowseFileSystem browses the filesystem and returns directory contents.
//
// GET /api/admin/fs/browse?path=/data
func (h *Handler) handleBrowseFileSystem(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	pathParam := r.URL.Query().Get("path")
	if pathParam == "" {
		pathParam = "/"
	}

	// Security: only allow browsing under certain root paths
	if !isAllowedPath(pathParam) {
		writeError(w, http.StatusForbidden, "access to this path is not allowed")
		return
	}

	items, err := browseDirectory(pathParam)
	if err != nil {
		// 2026-12-04 审计轮收口：目录路径不回显进 500 响应体（内部错误信息
		// 走结构化日志；响应体只给操作名 —— internal_error_guard 门的契约）。
		writeInternalErr(w, "failed to browse directory", err)
		return
	}

	diskSpace := getDiskSpace(pathParam)
	parentPath := filepath.Dir(pathParam)
	writable := isWritable(pathParam)

	writeJSON(w, http.StatusOK, FileSystemBrowseResponse{
		CurrentPath: pathParam,
		ParentPath:  parentPath,
		Items:       items,
		DiskSpace:   diskSpace,
		Writable:    writable,
	})
}

// Helper functions

func getEnvOrDefault(key, defaultValue string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return defaultValue
}

func getConfigSource(envKey string, fallback ConfigSource) ConfigSource {
	if os.Getenv(envKey) != "" {
		return SourceEnv
	}
	return fallback
}

func maskSensitive(value string) string {
	if len(value) <= 10 {
		return "***"
	}
	return value[:5] + "***" + value[len(value)-5:]
}

func getSystemTimezone(ctx context.Context, db interface{}) string {
	// TODO: Query from settings_kv table
	// For now, return default
	return "Asia/Shanghai"
}

func getAttachmentStorageMode(ctx context.Context, db interface{}) string {
	// TODO: Query from settings_kv table or check env
	mode := os.Getenv("LLM_GATEWAY_ATTACHMENT_STORAGE_MODE")
	if mode == "" {
		mode = "filesystem"
	}
	return mode
}

func validateSetting(setting string, config map[string]interface{}, db interface{}) map[string]interface{} {
	// Basic validation framework
	result := map[string]interface{}{
		"valid":   true,
		"message": "Validation passed",
	}

	switch setting {
	case "database":
		// TODO: Test database connection
		result["message"] = "Database connection test not implemented yet"
	case "redis":
		// TODO: Test Redis connection
		result["message"] = "Redis connection test not implemented yet"
	case "storage":
		// TODO: Test storage write permission
		result["message"] = "Storage validation not implemented yet"
	default:
		result["valid"] = false
		result["message"] = "Unknown setting: " + setting
	}

	return result
}

func browseDirectory(path string) ([]FileSystemItem, error) {
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, err
	}

	items := make([]FileSystemItem, 0, len(entries))
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			continue
		}

		itemType := "file"
		if entry.IsDir() {
			itemType = "dir"
		}

		items = append(items, FileSystemItem{
			Name:     entry.Name(),
			Type:     itemType,
			Size:     info.Size(),
			ModTime:  info.ModTime().Unix(),
			Writable: false, // TODO: Check actual write permission
		})
	}

	return items, nil
}

// getDiskSpace is implemented per-OS in system_settings_disk_unix.go
// (syscall.Statfs) and system_settings_disk_windows.go (GetDiskFreeSpaceExW),
// because syscall.Statfs does not exist on Windows and would break the whole
// build there (regression introduced upstream on 2026-12-03, commit e71811530a).

func isAllowedPath(path string) bool {
	// Security: whitelist of allowed root paths
	allowedRoots := []string{
		"/data",
		"/opt",
		"/var",
		"/tmp",
	}

	absPath, err := filepath.Abs(path)
	if err != nil {
		return false
	}

	for _, root := range allowedRoots {
		if strings.HasPrefix(absPath, root) {
			return true
		}
	}

	return false
}

func isWritable(path string) bool {
	testFile := filepath.Join(path, ".write_test")
	f, err := os.Create(testFile)
	if err != nil {
		return false
	}
	f.Close()
	os.Remove(testFile)
	return true
}

func nowUTC() string {
	return time.Now().UTC().Format(time.RFC3339)
}

// handleSettingSubrouter routes /api/admin/settings/{key} to PUT handler.
//
// PUT /api/admin/settings/{key}
// handleSystemSettingRouter routes /api/admin/system-settings/{key} requests.
//
// PUT /api/admin/system-settings/{key}
func (h *Handler) handleSystemSettingRouter(w http.ResponseWriter, r *http.Request) {
	// Extract key from path: /api/admin/system-settings/{key}
	prefix := "/api/admin/system-settings/"
	if !strings.HasPrefix(r.URL.Path, prefix) {
		writeError(w, http.StatusNotFound, "not found")
		return
	}

	key := strings.TrimPrefix(r.URL.Path, prefix)
	if key == "" {
		writeError(w, http.StatusBadRequest, "setting key required")
		return
	}

	switch r.Method {
	case http.MethodPut:
		h.handleUpdateSetting(w, r, key)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// handleUpdateSetting updates a single setting in the database.
//
// PUT /api/admin/system-settings/{key}
// Body: {"value":<any>}
func (h *Handler) handleUpdateSetting(w http.ResponseWriter, r *http.Request, key string) {
	ctx := r.Context()

	var body struct {
		Value interface{} `json:"value"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}

	// Convert value to JSON string for storage
	valueJSON, err := json.Marshal(body.Value)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalidvalue format")
		return
	}

	// Get old value for audit
	var oldValue []byte
	err = h.db.QueryRow(ctx, `
		SELECT value FROM settings_kv WHERE key = $1
	`, key).Scan(&oldValue)
	if err != nil && err.Error() != "no rows in result set" {
		writeError(w, http.StatusInternalServerError, "failed to query old value")
		return
	}

	// Determine value_type based on the value
	valueType := "string"
	switch body.Value.(type) {
	case bool:
		valueType = "boolean"
	case float64:
		valueType = "number"
	case map[string]interface{}, []interface{}:
		valueType = "object"
	}

	// Get operator info
	operatorUser := "(system)"
	if u := ctx.Value("user"); u != nil {
		if user, ok := u.(string); ok {
			operatorUser = user
		}
	}

	// Upsert setting (adapt to existing table schema)
	_, err = h.db.Exec(ctx, `
		INSERT INTO settings_kv (key, value, value_type, scope, category, updated_at, updated_by)
		VALUES ($1, $2, $3, 'platform', 'system', NOW(), $4)
		ON CONFLICT (key) DO UPDATE SET
			value = EXCLUDED.value,
			value_type = EXCLUDED.value_type,
			updated_at = EXCLUDED.updated_at,
			updated_by = EXCLUDED.updated_by,
			prev_value = settings_kv.value,
			prev_updated_at = settings_kv.updated_at
	`, key, valueJSON, valueType, operatorUser)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to save setting: "+err.Error())
		return
	}

	// Get client IP
	clientIP := r.RemoteAddr
	if forwarded := r.Header.Get("X-Forwarded-For"); forwarded != "" {
		clientIP = forwarded
	}

	// Log audit entry (adapt to existing table schema)
	_, _ = h.db.Exec(ctx, `
		INSERT INTO settings_audit (setting_key, action, old_value, new_value, operator_user, operator_role, client_ip, created_at)
		VALUES ($1, 'update', $2, $3, $4, 'admin', $5, NOW())
	`, key, oldValue, valueJSON, operatorUser, clientIP)

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"success": true,
		"message": "setting updated successfully",
		"key":     key,
		"value":   body.Value,
	})
}

// handleCreateDirectory creates a new directory.
//
// POST /api/admin/fs/mkdir
// Body: {"path": "/data/new_folder", "recursive": false}
func (h *Handler) handleCreateDirectory(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	var body struct {
		Path      string `json:"path"`
		Recursive bool   `json:"recursive"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}

	if body.Path == "" {
		writeError(w, http.StatusBadRequest, "path required")
		return
	}

	// Security check
	if !isAllowedPath(body.Path) {
		writeError(w, http.StatusForbidden, "path not allowed")
		return
	}

	// Check if path already exists
	if _, err := os.Stat(body.Path); err == nil {
		writeError(w, http.StatusConflict, "path already exists")
		return
	}

	// Create directory
	var err error
	if body.Recursive {
		err = os.MkdirAll(body.Path, 0755)
	} else {
		err = os.Mkdir(body.Path, 0755)
	}

	if err != nil {
		// 同上：目标路径不回显进 500 响应体（writeInternalErr 契约）。
		writeInternalErr(w, "failed to create directory", err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"success": true,
		"message": "directory created successfully",
		"path":    body.Path,
	})
}
