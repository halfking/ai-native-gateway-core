package admin

import (
	"fmt"
	"net/http"
	"strings"

	pluginruntime "github.com/kaixuan/llm-gateway-go/plugin-runtime"
)

// PluginManagementHandler 处理插件管理 API 请求。
// 对接 plugin-runtime 架构，提供插件列表、详情、激活/停用等功能。
type PluginManagementHandler struct {
	registry       *pluginruntime.Registry
	supervisor     *pluginruntime.Supervisor
	pluginsYMLPath string
}

// NewPluginManagementHandler 创建插件管理 handler。
// pluginsYMLPath: plugins.yml 文件路径（用于激活/停用时修改配置）
func NewPluginManagementHandler(registry *pluginruntime.Registry, supervisor *pluginruntime.Supervisor, pluginsYMLPath string) *PluginManagementHandler {
	return &PluginManagementHandler{
		registry:       registry,
		supervisor:     supervisor,
		pluginsYMLPath: pluginsYMLPath,
	}
}

// PluginInfo 是插件详情的响应格式（对齐前端 TypeScript 类型）。
type PluginInfo struct {
	PluginID     string            `json:"plugin_id"`
	DisplayName  string            `json:"display_name"`
	Version      string            `json:"version"`
	Status       string            `json:"status"` // available, disabled, error
	Enabled      bool              `json:"enabled"`
	Essential    bool              `json:"essential"`
	Dependencies []string          `json:"dependencies"`
	Capabilities []string          `json:"capabilities"`
	Metadata     PluginMetadata    `json:"metadata"`
}

// PluginMetadata 是插件元数据（从 Manifest 提取的关键信息）。
type PluginMetadata struct {
	BuildSeq  int    `json:"build_seq"`
	Channel   string `json:"channel"`
	API       string `json:"api"`
}

// RemoteNavEntry 是插件导航菜单条目（对齐前端类型）。
type RemoteNavEntry struct {
	PluginID      string `json:"plugin_id"`
	PluginVersion string `json:"plugin_version"`
	PagePath      string `json:"page_path"`
	PageType      string `json:"page_type"` // settings, data
	NavGroup      string `json:"nav_group"`
	LabelKey      string `json:"label_key"`
	Icon          string `json:"icon,omitempty"`
	Super         bool   `json:"super"`
	PlatformOps   bool   `json:"platform_ops"`
	TenantOnly    bool   `json:"tenant_only"`
	Order         int    `json:"order"`
	RouteURL      string `json:"route_url"`
}

// HandleListPlugins 处理 GET /api/v1/plugins
// 返回所有插件列表（带筛选）。
func (h *PluginManagementHandler) HandleListPlugins(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	if h.registry == nil {
		writeError(w, http.StatusServiceUnavailable, "plugin registry not available")
		return
	}

	// 解析查询参数
	enabledFilter := r.URL.Query().Get("enabled")
	statusFilter := r.URL.Query().Get("status")

	// 从 registry 获取所有插件状态
	snapshot := h.registry.Snapshot()

	var plugins []PluginInfo
	for _, st := range snapshot {
		// 应用 enabled 过滤
		if enabledFilter != "" {
			wantEnabled := enabledFilter == "true"
			if (st.Status == "ready") != wantEnabled {
				continue
			}
		}

		// 应用 status 过滤
		if statusFilter != "" && st.Status != statusFilter {
			continue
		}

		// 从 Supervisor 获取完整 Manifest
		var manifest *pluginruntime.Manifest
		if h.supervisor != nil {
			manifest = h.supervisor.ManifestOf(st.PluginID)
		}

		// 构造 PluginInfo，从 Manifest 读取完整数据
		info := PluginInfo{
			PluginID: st.PluginID,
			Version:  st.PluginVersion,
			Status:   st.Status,
			Enabled:  st.Status == "ready",
		}

		// 从 Manifest 读取元数据（如果可用）
		if manifest != nil {
			info.DisplayName = manifest.DisplayName
			if info.DisplayName == "" {
				info.DisplayName = manifest.PluginID // fallback
			}
			info.Essential = manifest.Essential
			info.Dependencies = manifest.Requires // 服务依赖
			info.Capabilities = manifest.Capabilities
			info.Metadata = PluginMetadata{
				BuildSeq: manifest.BuildSeq,
				Channel:  manifest.Channel,
				API:      manifest.EffectiveAPI(),
			}
		} else {
			// Manifest 不可用时的默认值
			info.DisplayName = st.PluginID
			info.Essential = false
			info.Dependencies = []string{}
			info.Capabilities = []string{}
			info.Metadata = PluginMetadata{
				BuildSeq: 0,
				Channel:  "",
				API:      "",
			}
		}

		plugins = append(plugins, info)
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"plugins": plugins,
		"total":   len(plugins),
	})
}

// HandleGetPlugin 处理 GET /api/v1/plugins/:id
// 返回单个插件详情。
func (h *PluginManagementHandler) HandleGetPlugin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	if h.registry == nil {
		writeError(w, http.StatusServiceUnavailable, "plugin registry not available")
		return
	}

	// 从 URL 路径提取 plugin ID
	// /api/v1/plugins/:id
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v1/plugins/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		writeError(w, http.StatusBadRequest, "plugin ID required")
		return
	}
	pluginID := parts[0]

	// 从 registry 查找插件
	snapshot := h.registry.Snapshot()
	for _, st := range snapshot {
		if st.PluginID == pluginID {
			// 从 Supervisor 获取完整 Manifest
			var manifest *pluginruntime.Manifest
			if h.supervisor != nil {
				manifest = h.supervisor.ManifestOf(st.PluginID)
			}

			// 构造 PluginInfo，从 Manifest 读取完整数据
			plugin := PluginInfo{
				PluginID: st.PluginID,
				Version:  st.PluginVersion,
				Status:   st.Status,
				Enabled:  st.Status == "ready",
			}

			// 从 Manifest 读取元数据（如果可用）
			if manifest != nil {
				plugin.DisplayName = manifest.DisplayName
				if plugin.DisplayName == "" {
					plugin.DisplayName = manifest.PluginID // fallback
				}
				plugin.Essential = manifest.Essential
				plugin.Dependencies = manifest.Requires // 服务依赖
				plugin.Capabilities = manifest.Capabilities
				plugin.Metadata = PluginMetadata{
					BuildSeq: manifest.BuildSeq,
					Channel:  manifest.Channel,
					API:      manifest.EffectiveAPI(),
				}
			} else {
				// Manifest 不可用时的默认值
				plugin.DisplayName = st.PluginID
				plugin.Essential = false
				plugin.Dependencies = []string{}
				plugin.Capabilities = []string{}
				plugin.Metadata = PluginMetadata{
					BuildSeq: 0,
					Channel:  "",
					API:      "",
				}
			}

			writeJSON(w, http.StatusOK, plugin)
			return
		}
	}

	writeError(w, http.StatusNotFound, fmt.Sprintf("plugin %q not found", pluginID))
}

// HandleActivatePlugin 处理 POST /api/v1/plugins/:id/activate
// 激活插件（修改 plugins.yml，实际生效需要 reconcile 触发）。
func (h *PluginManagementHandler) HandleActivatePlugin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	if h.registry == nil {
		writeError(w, http.StatusServiceUnavailable, "plugin registry not available")
		return
	}

	// 从 URL 路径提取 plugin ID
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v1/plugins/"), "/")
	if len(parts) < 2 || parts[0] == "" {
		writeError(w, http.StatusBadRequest, "plugin ID required")
		return
	}
	pluginID := parts[0]

	// 1. 检查插件是否存在
	snapshot := h.registry.Snapshot()
	var found bool
	var alreadyEnabled bool
	for _, st := range snapshot {
		if st.PluginID == pluginID {
			found = true
			alreadyEnabled = (st.Status == "ready")
			break
		}
	}

	if !found {
		writeError(w, http.StatusNotFound, fmt.Sprintf("plugin %q not found", pluginID))
		return
	}

	// 2. 检查是否已启用
	if alreadyEnabled {
		writeError(w, http.StatusConflict, fmt.Sprintf("plugin %q is already enabled", pluginID))
		return
	}

	// 3. 加载 plugins.yml
	pluginsFile, exists, err := pluginruntime.LoadPluginsFile(h.pluginsYMLPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("failed to load plugins.yml: %v", err))
		return
	}
	if !exists {
		// 文件不存在，创建空配置
		pluginsFile = pluginruntime.PluginsFile{
			Preset:  "",
			Plugins: []pluginruntime.PluginsRow{},
		}
	}

	// 4. 修改或添加插件配置（enabled = true）
	enabledTrue := true
	pluginFound := false
	for i := range pluginsFile.Plugins {
		if pluginsFile.Plugins[i].ID == pluginID {
			pluginsFile.Plugins[i].Enabled = &enabledTrue
			pluginFound = true
			break
		}
	}
	if !pluginFound {
		// 插件不在配置中，新增一行
		pluginsFile.Plugins = append(pluginsFile.Plugins, pluginruntime.PluginsRow{
			ID:      pluginID,
			Enabled: &enabledTrue,
			Config:  nil,
		})
	}

	// 5. 保存 plugins.yml
	if err := pluginruntime.SavePluginsFile(h.pluginsYMLPath, pluginsFile); err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("failed to save plugins.yml: %v", err))
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"success": true,
		"message": fmt.Sprintf("plugin %q activated successfully (reconcile required to take effect)", pluginID),
	})
}

// HandleDeactivatePlugin 处理 POST /api/v1/plugins/:id/deactivate
// 停用插件（修改 plugins.yml，实际生效需要 reconcile 触发）。
// Essential 插件禁止停用（红线）。
func (h *PluginManagementHandler) HandleDeactivatePlugin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	if h.registry == nil {
		writeError(w, http.StatusServiceUnavailable, "plugin registry not available")
		return
	}

	// 从 URL 路径提取 plugin ID
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v1/plugins/"), "/")
	if len(parts) < 2 || parts[0] == "" {
		writeError(w, http.StatusBadRequest, "plugin ID required")
		return
	}
	pluginID := parts[0]

	// 1. 检查插件是否存在
	snapshot := h.registry.Snapshot()
	var found bool
	var alreadyDisabled bool
	for _, st := range snapshot {
		if st.PluginID == pluginID {
			found = true
			alreadyDisabled = (st.Status != "ready")
			break
		}
	}

	if !found {
		writeError(w, http.StatusNotFound, fmt.Sprintf("plugin %q not found", pluginID))
		return
	}

	// 2. 检查是否已停用
	if alreadyDisabled {
		writeError(w, http.StatusConflict, fmt.Sprintf("plugin %q is already disabled", pluginID))
		return
	}

	// 3. Essential 保护（红线）
	if h.supervisor != nil {
		manifest := h.supervisor.ManifestOf(pluginID)
		if manifest != nil && manifest.Essential {
			writeError(w, http.StatusForbidden, fmt.Sprintf("cannot deactivate essential plugin %q", pluginID))
			return
		}
	}

	// 4. 加载 plugins.yml
	pluginsFile, exists, err := pluginruntime.LoadPluginsFile(h.pluginsYMLPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("failed to load plugins.yml: %v", err))
		return
	}
	if !exists {
		// 文件不存在，创建空配置
		pluginsFile = pluginruntime.PluginsFile{
			Preset:  "",
			Plugins: []pluginruntime.PluginsRow{},
		}
	}

	// 5. 修改或添加插件配置（enabled = false）
	enabledFalse := false
	pluginFound := false
	for i := range pluginsFile.Plugins {
		if pluginsFile.Plugins[i].ID == pluginID {
			pluginsFile.Plugins[i].Enabled = &enabledFalse
			pluginFound = true
			break
		}
	}
	if !pluginFound {
		// 插件不在配置中，新增一行
		pluginsFile.Plugins = append(pluginsFile.Plugins, pluginruntime.PluginsRow{
			ID:      pluginID,
			Enabled: &enabledFalse,
			Config:  nil,
		})
	}

	// 6. 保存 plugins.yml
	if err := pluginruntime.SavePluginsFile(h.pluginsYMLPath, pluginsFile); err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("failed to save plugins.yml: %v", err))
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"success": true,
		"message": fmt.Sprintf("plugin %q deactivated successfully (reconcile required to take effect)", pluginID),
	})
}

// HandlePluginNav 处理 GET /api/v1/plugins/nav
// 返回插件导航菜单（RemoteNavEntry 格式）。
func (h *PluginManagementHandler) HandlePluginNav(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	if h.registry == nil {
		writeError(w, http.StatusServiceUnavailable, "plugin registry not available")
		return
	}

	// 从查询参数获取角色信息（可选）
	isSuper := r.URL.Query().Get("super") == "true"
	isPlatformOps := r.URL.Query().Get("platform_ops") == "true"
	isTenantOnly := r.URL.Query().Get("tenant_only") == "true"

	// 构造 ViewerOpts
	opts := pluginruntime.ViewerOpts{
		IsSuper:        isSuper,
		IsPlatformOps:  isPlatformOps,
		IsTenantPortal: isTenantOnly,
	}

	// 从 registry 获取导航条目（已按角色过滤）
	navEntries := h.registry.NavEntries(opts)

	// 转换为 RemoteNavEntry 格式
	var entries []RemoteNavEntry
	for _, entry := range navEntries {
		entries = append(entries, RemoteNavEntry{
			PluginID:      entry.PluginID,
			PluginVersion: entry.PluginVersion,
			PagePath:      entry.PagePath,
			PageType:      entry.PageType,
			NavGroup:      entry.NavGroup,
			LabelKey:      entry.LabelKey,
			Icon:          "", // TODO: 从 Manifest 读取
			Super:         entry.Super,
			PlatformOps:   entry.PlatformOps,
			TenantOnly:    entry.TenantOnly,
			Order:         entry.Order,
			RouteURL:      entry.RouteURL,
		})
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"nav_entries": entries,
		"total":       len(entries),
	})
}

// RegisterPluginRoutes 注册插件管理路由到 mux。
func (h *PluginManagementHandler) RegisterPluginRoutes(mux *http.ServeMux, adminWrap func(http.HandlerFunc) http.HandlerFunc) {
	// GET /api/v1/plugins - 插件列表
	mux.HandleFunc("/api/v1/plugins", adminWrap(h.HandleListPlugins))

	// GET /api/v1/plugins/nav - 导航菜单（必须在 :id 路由之前）
	mux.HandleFunc("/api/v1/plugins/nav", adminWrap(h.HandlePluginNav))

	// 以下路由处理带 :id 的请求（通过路径前缀匹配）
	// 注意：Go 1.22+ ServeMux 支持路径模式，但这里用传统方式兼容
	mux.HandleFunc("/api/v1/plugins/", func(w http.ResponseWriter, r *http.Request) {
		// 应用 admin 中间件
		handler := adminWrap(func(w http.ResponseWriter, r *http.Request) {
			path := r.URL.Path

			// GET /api/v1/plugins/:id
			if r.Method == http.MethodGet && !strings.HasSuffix(path, "/activate") && !strings.HasSuffix(path, "/deactivate") {
				h.HandleGetPlugin(w, r)
				return
			}

			// POST /api/v1/plugins/:id/activate
			if strings.HasSuffix(path, "/activate") {
				h.HandleActivatePlugin(w, r)
				return
			}

			// POST /api/v1/plugins/:id/deactivate
			if strings.HasSuffix(path, "/deactivate") {
				h.HandleDeactivatePlugin(w, r)
				return
			}

			writeError(w, http.StatusNotFound, "endpoint not found")
		})

		handler(w, r)
	})
}
