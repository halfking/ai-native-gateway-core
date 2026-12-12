package admin

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"github.com/kaixuan/llm-gateway-go/settings"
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
	Type          string       `json:"type"` // enum, string, int, float, bool, url, duration
	DefaultValue  interface{}  `json:"default_value,omitempty"`
	Required      bool         `json:"required"`
	RestartNeeded bool         `json:"restart_needed"`
	EnumValues    []string     `json:"enum_values,omitempty"`

	// ★ 2026-12-04 审计轮新增：分组与运维元数据（取自 settings.Spec）。
	Category    string `json:"category,omitempty"`
	EnvName     string `json:"env_name,omitempty"`
	Unit        string `json:"unit,omitempty"`
	DangerLevel string `json:"danger_level,omitempty"`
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
	Type     string `json:"type"` // "file", "dir" or "symlink"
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
// - GET  /api/admin/system-settings/all
// - POST /api/admin/system-settings/validate
// - PUT  /api/admin/system-settings/{key}
// - GET  /api/admin/fs/browse?path=…
// - POST /api/admin/fs/mkdir
func (h *Handler) registerSystemSettingsRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/admin/system-settings/all", h.admin(h.handleGetAllSettings))
	mux.HandleFunc("/api/admin/system-settings/validate", h.admin(h.handleValidateSettings))
	mux.HandleFunc("/api/admin/system-settings/", h.admin(h.handleSystemSettingRouter))
	mux.HandleFunc("/api/admin/fs/browse", h.admin(h.handleBrowseFileSystem))
	mux.HandleFunc("/api/admin/fs/mkdir", h.admin(h.handleCreateDirectory))
}

// bootstrapEnvSettings are process-bootstrap values that live only in the
// environment / config file (the database connection itself must stay there —
// it is what lets one image serve several environments). They are surfaced
// read-only so operators can see what is actually deployed.
//
// ★ 2026-12-04 审计轮：这两个键**不是** settings 注册表里的键，因此不可写，
// 也不参与 validate（validate 只认注册表键）。
func bootstrapEnvSettings() []SystemSetting {
	return []SystemSetting{
		{
			Key:           "database_url",
			Value:         maskSensitive(os.Getenv("LLM_GATEWAY_DATABASE_URL")),
			Source:        getConfigSource("LLM_GATEWAY_DATABASE_URL", SourceConfig),
			Editable:      false,
			Description:   "数据库连接URL：仅环境变量/配置文件，修改需重启（它是多环境部署的锚点，不入库）",
			Type:          "string",
			Required:      true,
			RestartNeeded: true,
			Category:      "bootstrap",
			EnvName:       "LLM_GATEWAY_DATABASE_URL",
			DangerLevel:   "dangerous",
		},
		{
			Key:           "redis_addr",
			Value:         getEnvOrDefault("LLM_GATEWAY_REDIS_ADDR", "localhost:6379"),
			Source:        getConfigSource("LLM_GATEWAY_REDIS_ADDR", SourceConfig),
			Editable:      false,
			Description:   "Redis地址：会话状态与缓存，仅环境变量/配置文件，修改需重启",
			Type:          "string",
			Required:      true,
			RestartNeeded: true,
			Category:      "bootstrap",
			EnvName:       "LLM_GATEWAY_REDIS_ADDR",
			DangerLevel:   "dangerous",
		},
	}
}

// handleGetAllSettings returns every platform-scoped setting with its real
// source (database > env > default), plus the read-only bootstrap env values.
//
// GET /api/admin/system-settings/all
//
// ★ 2026-12-04 审计轮（根因修复）：本端点此前**硬编码 7 个键**，其中
// timezone / attachment_storage_mode 标称 source=database，但取值来自
// 「永远返回 Asia/Shanghai」的桩函数与 env —— 即读面从不读库。与此同时
// PUT 端点把任意键写进 settings_kv，而运行时没有任何代码读那些键
// （写面与读面脱节 = 死写）。现改为遍历 settings 注册表：
//   - 取值与来源由 settings.Global.EffectiveValue 给出（它就是运行时读面）；
//   - 只暴露 platform 作用域键（tenant 键由 /api/admin/settings 承载）。
func (h *Handler) handleGetAllSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	if settings.Global == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "settings registry not initialised", nil)
		return
	}

	out := make(map[string]SystemSetting)
	for _, sp := range settings.Global.AllSpecs() {
		if sp.Scope != settings.ScopePlatform {
			continue
		}
		raw, source, err := settings.Global.EffectiveValue(settings.ScopePlatform, sp.Key, "")
		if err != nil {
			// 取不到就**不谎报**：省略该键并落服务端日志（响应体不回显驱动错误）。
			// 这类错误只会来自后端缺失/读失败，伪造一个 default 值会掩盖故障。
			slog.Warn("system-settings: setting unavailable, omitted from response",
				"key", sp.Key, "err", err)
			continue
		}
		var val interface{}
		if len(raw) > 0 {
			if json.Unmarshal(raw, &val) != nil {
				val = string(raw)
			}
		}
		out[sp.Key] = SystemSetting{
			Key:           sp.Key,
			Value:         val,
			Source:        mapSettingSource(source),
			Editable:      true,
			Description:   sp.Description,
			Type:          string(sp.Type),
			DefaultValue:  sp.Default,
			Required:      false, // 注册表无「必填」概念，如实置 false
			RestartNeeded: !sp.HotReload,
			EnumValues:    sp.Options,
			Category:      string(sp.Category),
			EnvName:       sp.EnvName,
			Unit:          sp.Unit,
			DangerLevel:   dangerLevelName(sp.DangerLevel),
		}
	}

	for _, s := range bootstrapEnvSettings() {
		out[s.Key] = s
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"settings":     out,
		"collected_at": nowUTC(),
	})
}

// mapSettingSource maps the registry's source token to the wire vocabulary
// the admin UI already speaks.
func mapSettingSource(source string) ConfigSource {
	switch source {
	case "db":
		return SourceDatabase
	case "env":
		return SourceEnv
	default:
		return SourceConfig
	}
}

// dangerLevelName renders settings.DangerLevel as a stable wire token.
//
// ★ settings.DangerLevel 是 **int** 类型（Safe=0…Breaking=3）；直接
// string(...) 会得到一个乱码 rune（go vet 已拦下），故显式映射。
func dangerLevelName(l settings.DangerLevel) string {
	switch l {
	case settings.Safe:
		return "safe"
	case settings.Warning:
		return "warning"
	case settings.Dangerous:
		return "dangerous"
	case settings.Breaking:
		return "breaking"
	default:
		return ""
	}
}

// handleValidateSettings validates one setting value against its registered
// spec, without writing anything.
//
// POST /api/admin/system-settings/validate
// Body: {"setting":"<key>","config":{"<key>":<value>}}
//
// ★ 2026-12-04 审计轮（根因修复）：本端点此前只认 "database"/"redis"/
// "storage" 三个**不存在的键**，对前端真实发来的键一律返回
// valid=false「Unknown setting」。而前端保存流程是「先 validate，通过才
// 保存」⇒ **UI 的保存路径被永久堵死**（直连 API 能写，界面永远写不了）。
// 现改为按注册表 spec 真实校验。
func (h *Handler) handleValidateSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	if settings.Global == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "settings registry not initialised", nil)
		return
	}

	var req struct {
		Setting string                 `json:"setting"`
		Config  map[string]interface{} `json:"config"`
	}
	// ★ 不回显解码错误原文（internal_error_guard 的意图是内部错误文本不达客户端；
	// 该处在 400 上回显 err.Error()，而守卫门只扫 500 ⇒ 属门的盲区，本次一并收口）。
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid JSON body", nil)
		return
	}

	sp := settings.Global.Spec(req.Setting)
	if sp == nil {
		respPkg.WriteJSON(w, http.StatusOK, map[string]interface{}{
			"valid":   false,
			"message": "unknown setting: " + req.Setting,
		})
		return
	}
	val, ok := req.Config[req.Setting]
	if !ok {
		respPkg.WriteJSON(w, http.StatusOK, map[string]interface{}{
			"valid":   false,
			"message": "config missing value for " + req.Setting,
		})
		return
	}
	if err := sp.Validate(val); err != nil {
		respPkg.
			// 校验类文案是给操作者看的（4xx 语义），不含驱动内部串。
			WriteJSON(w, http.StatusOK, map[string]interface{}{
				"valid":   false,
				"message": err.Error(),
			})
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"valid":   true,
		"message": "validation passed",
	})
}

// handleBrowseFileSystem browses the filesystem and returns directory contents.
//
// GET /api/admin/fs/browse?path=/data
func (h *Handler) handleBrowseFileSystem(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}

	pathParam := r.URL.Query().Get("path")
	if pathParam == "" {
		pathParam = "/"
	}

	// Security: resolve symlinks, then require the resolved path to stay
	// inside a whitelisted root.
	resolved, ok := resolveAllowedPath(pathParam)
	if !ok {
		respPkg.WriteJSONError(w, http.StatusForbidden, "access to this path is not allowed", nil)
		return
	}

	items, err := browseDirectory(resolved)
	if err != nil {
		// 目录路径不回显进 500 响应体（内部错误走结构化日志）。
		writeInternalErr(w, "failed to browse directory", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, FileSystemBrowseResponse{
		CurrentPath: resolved,
		ParentPath:  filepath.Dir(resolved),
		Items:       items,
		DiskSpace:   getDiskSpace(resolved),
		Writable:    pathWritable(resolved),
	})
}

// ── helpers ────────────────────────────────────────────────────────────────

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

// maskSensitive never returns any plaintext of a secret.
//
// ★ 2026-12-04 审计轮：旧实现返回 value[:5]+"***"+value[len-5:]，对 12 位
// 的密钥会泄露 10/12 个字符。现只给「是否已设置」+（长度足够时）长度提示。
func maskSensitive(value string) string {
	if value == "" {
		return "(未设置)"
	}
	if len(value) < 8 {
		return "***（已设置）"
	}
	return fmt.Sprintf("***（已设置，长度 %d）", len(value))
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

		// ★ 符号链接单独标型：它指向的目标可能不在白名单内，UI 不应把它
		// 当成可进入的目录（进入也由 resolveAllowedPath 再拦一次）。
		itemType := "file"
		switch {
		case entry.Type()&os.ModeSymlink != 0:
			itemType = "symlink"
		case entry.IsDir():
			itemType = "dir"
		}

		items = append(items, FileSystemItem{
			Name:     entry.Name(),
			Type:     itemType,
			Size:     info.Size(),
			ModTime:  info.ModTime().Unix(),
			Writable: pathWritable(filepath.Join(path, entry.Name())),
		})
	}

	return items, nil
}

// getDiskSpace is implemented per-OS in system_settings_disk_unix.go
// (syscall.Statfs) and system_settings_disk_windows.go (GetDiskFreeSpaceExW),
// because syscall.Statfs does not exist on Windows and would break the whole
// build there (regression introduced upstream on 2026-12-03, commit e71811530a).

// allowedBrowseRoots is the whitelist for filesystem browsing / mkdir.
var allowedBrowseRoots = []string{"/data", "/opt", "/var", "/tmp"}

// allowedRootsResolved mirrors allowedBrowseRoots **after symlink resolution**.
//
// ★ 为什么需要：解析符号链接后，路径可能不再以原始 root 为前缀。macOS 上
// /tmp → /private/tmp、/var → /private/var，若只拿原始 root 比对，
// 合法的 /tmp/x 会被解析成 /private/tmp/x 然后被**误拒**。
// ⇒ 白名单根自身也要解析一次，两个形态都接受。
// ★ 安全性不退化：只追加「root 自身解析结果」，不追加 root 内部任意符号链接
// 的目标 ⇒ /tmp/evil -> /etc 仍然解析成 /etc 并被拒。
var allowedRootsResolved = func() []string {
	out := make([]string, 0, len(allowedBrowseRoots)*2)
	for _, root := range allowedBrowseRoots {
		out = append(out, root)
		if resolved, err := filepath.EvalSymlinks(root); err == nil && resolved != root {
			out = append(out, resolved)
		}
	}
	return out
}()

// resolveAllowedPath validates that path — **after symlink resolution** —
// stays inside one of the whitelisted roots, and returns the resolved path.
//
// ★ 2026-12-04 审计轮（P0 安全修复）：旧 isAllowedPath 有两类绕过：
//  1. 前缀匹配无边界：strings.HasPrefix("/tmpfoo","/tmp") 为真，
//     ⇒ /tmpfoo、/varfoo、/opt-evil 这类**白名单外**路径全部放行；
//  2. 不解析符号链接：/tmp 是全局可写目录，任何进程都能建
//     /tmp/evil -> /etc，然后管理员浏览 /tmp/evil 就读到了 /etc
//     ⇒ 白名单形同虚设。
//
// 现要求：abs 化 → 解析符号链接 → 必须等于某个 root 或位于 root/ 之下。
// 目标尚不存在时（mkdir 场景），解析「最深的存在祖先」再拼回尾部，
// 防止通过符号链接父目录把新目录建到白名单外。
func resolveAllowedPath(path string) (string, bool) {
	if path == "" {
		return "", false
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", false
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved, withinAllowedRoot(resolved)
	}
	return resolveAllowedNonexistent(abs)
}

// withinAllowedRoot enforces a **boundary-aware** prefix check.
func withinAllowedRoot(p string) bool {
	for _, root := range allowedRootsResolved {
		if p == root || strings.HasPrefix(p, root+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// resolveAllowedNonexistent handles paths that do not exist yet by resolving
// the deepest existing ancestor (through symlinks) and re-appending the tail.
func resolveAllowedNonexistent(abs string) (string, bool) {
	cur := abs
	var tail []string
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", false // 一路到根都没有可解析的祖先
		}
		tail = append([]string{filepath.Base(cur)}, tail...)
		cur = parent
		if _, err := os.Lstat(cur); err == nil {
			break
		}
	}
	resolvedAncestor, err := filepath.EvalSymlinks(cur)
	if err != nil {
		return "", false
	}
	full := filepath.Join(append([]string{resolvedAncestor}, tail...)...)
	return full, withinAllowedRoot(full)
}

func nowUTC() string {
	return time.Now().UTC().Format(time.RFC3339)
}

// handleSystemSettingRouter routes /api/admin/system-settings/{key} requests.
//
// PUT /api/admin/system-settings/{key}
func (h *Handler) handleSystemSettingRouter(w http.ResponseWriter, r *http.Request) {
	prefix := "/api/admin/system-settings/"
	if !strings.HasPrefix(r.URL.Path, prefix) {
		respPkg.WriteJSONError(w, http.StatusNotFound, "not found", nil)
		return
	}

	key := strings.TrimPrefix(r.URL.Path, prefix)
	if key == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "setting key required", nil)
		return
	}

	switch r.Method {
	case http.MethodPut:
		h.handleUpdateSetting(w, r, key)
	default:
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
	}
}

// handleUpdateSetting updates one registered platform setting through the
// canonical settings store, so the write is actually read back by the runtime.
//
// PUT /api/admin/system-settings/{key}
// Body: {"value":<any>}
//
// ★ 2026-12-04 审计轮（根因修复）：旧实现直接 INSERT settings_kv，绕过
// spec 校验与运行时副作用：
//   - 任意键可写（test.key 这类**无人消费的死键**就是这么做出来的）；
//   - 不校验 enum/类型（attachment_storage_mode 标称枚举，实际收 "banana"）；
//   - 不调 applyRuntimeSetting ⇒ 带副作用的键写了不生效（新的死写）；
//   - 审计 operator_user 恒为 "(system)"：它读 ctx.Value("user")（字符串键），
//     而仓内认证中间件用的是私有键 authContextKey{} + *AuthContext ⇒ 永远取不到；
//   - client_ip 裸信 X-Forwarded-For（可伪造），未走 authIdentity。
func (h *Handler) handleUpdateSetting(w http.ResponseWriter, r *http.Request, key string) {
	// 平台级设置 + 文件系统操作：写操作只允许 super_admin / admin_key。
	if RequireSuperAdminForWrite(w, r) {
		return
	}
	if settings.Global == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "settings registry not initialised", nil)
		return
	}

	sp := settings.Global.Spec(key)
	if sp == nil {
		respPkg.
			// 不接受未注册键 ⇒ 从根上消灭「写进去没人读」的死配置。
			WriteJSONError(w, http.StatusBadRequest, "unknown setting: "+key, nil)
		return
	}
	if sp.Scope != settings.ScopePlatform {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "not a platform-scoped setting: "+key, nil)
		return
	}

	var body struct {
		Value interface{} `json:"value"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid JSON body", nil)
		return
	}
	if err := sp.Validate(body.Value); err != nil {
		respPkg.WriteJSONError(w, http.StatusUnprocessableEntity, "invalid value: "+err.Error(), nil)
		return
	}

	store, ok := h.dbSettingsStore()
	if !ok {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "settings store unavailable", nil)
		return
	}

	ctx := r.Context()
	oldVal, err := store.Set(settings.ScopePlatform, key, body.Value)
	if err != nil {
		writeInternalWriteErr(w, "failed to save setting", err)
		return
	}

	newRaw, mErr := json.Marshal(body.Value)
	if mErr != nil {
		writeInternalErr(w, "failed to encode setting", mErr)
		return
	}
	// ★ 与 /api/admin/settings 的 PUT 同构：写后立刻热应用运行时副作用，
	// 否则 ratelimit / dispatch / 附件公开 URL 这类键会「写成功但不生效」。
	applyRuntimeSetting(key, json.RawMessage(newRaw))
	if key == settings.SystemTimezoneKey {
		settings.ResetSystemTimezoneCacheForAdminWrite()
	}

	user, role, ip := authIdentity(r)
	settings.WriteAudit(ctx, h.db, settings.AuditEntry{
		SettingKey:   key,
		Action:       "update",
		OldValue:     json.RawMessage(oldVal),
		NewValue:     json.RawMessage(newRaw),
		OperatorUser: user,
		OperatorRole: role,
		ClientIP:     ip,
	})
	respPkg.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"success": true,
		"message": "setting updated successfully",
		"key":     key,
		"value":   body.Value,
	})
}

// handleCreateDirectory creates a new directory under a whitelisted root.
//
// POST /api/admin/fs/mkdir
// Body: {"path": "/data/new_folder", "recursive": false}
func (h *Handler) handleCreateDirectory(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	if RequireSuperAdminForWrite(w, r) {
		return
	}

	var body struct {
		Path      string `json:"path"`
		Recursive bool   `json:"recursive"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid JSON body", nil)
		return
	}
	if body.Path == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "path required", nil)
		return
	}

	// Security: 解析符号链接后仍须落在白名单根内（含「父目录是符号链接」的情形）。
	resolved, ok := resolveAllowedPath(body.Path)
	if !ok {
		respPkg.WriteJSONError(w, http.StatusForbidden, "path not allowed", nil)
		return
	}

	if _, err := os.Stat(resolved); err == nil {
		respPkg.WriteJSONError(w, http.StatusConflict, "path already exists", nil)
		return
	}

	var err error
	if body.Recursive {
		err = os.MkdirAll(resolved, 0o755)
	} else {
		err = os.Mkdir(resolved, 0o755)
	}
	if err != nil {
		writeInternalWriteErr(w, "failed to create directory", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"success": true,
		"message": "directory created successfully",
		"path":    resolved,
	})
}
