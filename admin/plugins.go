package admin

import (
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	pluginruntime "github.com/kaixuan/llm-gateway-go/plugin-runtime"
)

// PluginManagementHandler 处理插件管理 API 请求。
// 对接 plugin-runtime 架构，提供插件列表、详情、激活/停用等功能。
type PluginManagementHandler struct {
	registry   *pluginruntime.Registry
	supervisor *pluginruntime.Supervisor
	pluginsDir string

	// reconcile 可选钩子：写完 plugins.yml 后立即重算并应用期望态。
	//
	// ★ 2026-12-12 12h 审计轮 D-8（流程闭环）：
	// ★ 此前 activate/deactivate 只**写** plugins.yml，而 reconcilePluginsFromYML
	// ★ **只在进程启动时调用一次**（cmd/gateway/plugin_supervisor_init.go）
	// ★ ⇒ 写盘后的期望态要等到**下次进程重启**才被应用
	// ★ ⇒ 用户点「停用」后插件仍在跑 ⇒ 操作看起来"没生效"（闭环断裂）。
	// ★ 现由调用方（cmd/gateway）注入 reconcile 钩子 ⇒ 写盘即生效。
	reconcile func() error

	// desiredChange 可选钩子：期望态变化后回调，把「运维的 say」同步给
	// 运行期的健康检查豁免门（cmd/gateway 的 pluginDisabledGate）。
	//
	// ★ 2026-12-12 12h 审计轮 D-20（流程闭环 / 数据来源与去处）：
	// ★ activate/deactivate 改走本 handler 后，pluginapi 的**运行期停用覆盖层**
	// ★ 不再被写 ⇒ `pluginDisabledGate` 恒 false ⇒ HealthLoop 会复活管理员
	// ★ 手动停用的插件（D-S1 保护回归）⇒ 期望态的写入方必须把变更同步过去。
	desiredChange func(pluginID string, enabled bool)
}

// SetReconcile 注入「按 plugins.yml 重算并应用期望态」的钩子。
// 未注入时 activate/deactivate 仍会写盘，但期望态要等下次 reconcile 才生效
// （响应里的 message 会如实说明）。
func (h *PluginManagementHandler) SetReconcile(fn func() error) {
	h.reconcile = fn
}

// SetDesiredChangeHook 注入「期望态变化通知」钩子。
func (h *PluginManagementHandler) SetDesiredChangeHook(fn func(pluginID string, enabled bool)) {
	h.desiredChange = fn
}

// notifyDesiredChange 把期望态变化通知出去（enabled=true ⇒ 该插件不再被豁免）。
func (h *PluginManagementHandler) notifyDesiredChange(pluginID string, enabled bool) {
	if h.desiredChange == nil {
		return
	}
	h.desiredChange(pluginID, enabled)
}

// NewPluginManagementHandler 创建插件管理 handler。
// pluginsDir: 插件根目录（用于解析 plugins.yml 的真实落盘位置）。
//
// ★ 2026-12-12 12h 审计轮 D-5（数据来源与去处）：
// ★ 此前本 handler 直接持有一个**构造期算死**的 plugins.yml 路径，
// ★ 而加载器（reconcilePluginsFromYML / ResolvePluginsYMLPath）的规则是
// ★ 「先看 pluginsDir 的**同级** plugins.yml，没有再看 pluginsDir **里面**的那份」。
// ★ ⇒ 若运维把文件放在 pluginsDir 里面，本 handler 会**另写一份到同级**，
// ★ 而加载器此后优先读同级那份 ⇒ **运维的 inside 那份配置被静默忽略**
// ★ （表现＝「保存成功但不生效」）。
// ★ ⇒ 现只收 pluginsDir，**每次读写都按加载器同一套规则解析路径**。
func NewPluginManagementHandler(registry *pluginruntime.Registry, supervisor *pluginruntime.Supervisor, pluginsDir string) *PluginManagementHandler {
	return &PluginManagementHandler{
		registry:   registry,
		supervisor: supervisor,
		pluginsDir: pluginsDir,
	}
}

// ymlPath 按**加载器同一套规则**解析 plugins.yml 的落盘位置。
func (h *PluginManagementHandler) ymlPath() string {
	return pluginruntime.ResolvePluginsYMLPath(h.pluginsDir)
}

// PluginInfo 是插件详情的响应格式（对齐前端 TypeScript 类型）。
type PluginInfo struct {
	PluginID     string         `json:"plugin_id"`
	DisplayName  string         `json:"display_name"`
	Version      string         `json:"version"`
	Status       string         `json:"status"` // available | disabled | error
	Enabled      bool           `json:"enabled"`
	Essential    bool           `json:"essential"`
	Dependencies []string       `json:"dependencies"`
	Capabilities []string       `json:"capabilities"`
	Metadata     PluginMetadata `json:"metadata"`
}

// PluginMetadata 是插件元数据（从 Manifest 提取的关键信息）。
type PluginMetadata struct {
	BuildSeq    int    `json:"build_seq"`
	Channel     string `json:"channel"`
	API         string `json:"api"`
	Author      string `json:"author,omitempty"`
	Description string `json:"description,omitempty"`
	Homepage    string `json:"homepage,omitempty"`
}

// pluginListResponse 是插件列表的响应信封。
//
// ★ 2026-12-12 12h 审计轮 D-3（契约闭环）：
// ★ 前端 `web/src/api/plugins.ts` 读的是 `data.success` / `data.data`，
// ★ 而本 handler 此前直接吐 `{"plugins": [...], "total": N}`
// ★ ⇒ 前端 `if (!data.success) throw` 恒成立 ⇒ **插件管理页 100% 报错**。
// ★ 现按前端既有契约（也是 pluginapi 旧契约）回信封：
// ★ `{success, data, total}`；错误路径走 `writePluginError`（同样是字符串 error）。
type pluginListResponse struct {
	Success bool         `json:"success"`
	Data    []PluginInfo `json:"data"`
	Total   int          `json:"total"`
	Error   string       `json:"error,omitempty"`
}

// writePluginError 回**前端可读**的错误信封。
//
// ★ admin 包通用的 `writeError` 吐的是 `{"error": {"detail": ...}}`（对象），
// ★ 而前端 `new Error(data.error || '...')` 期望 `error` 是**字符串**
// ★ ⇒ 对象会被 `||` 判为真 ⇒ `new Error(object)` ⇒ 页面显示 "[object Object]"。
// ★ 故本 handler 族统一走这个字符串 error 的信封。
func writePluginError(w http.ResponseWriter, status int, msg string) {
	respPkg.WriteJSON(w, status, pluginListResponse{
		Success: false,
		Data:    []PluginInfo{},
		Error:   msg,
	})
}

// pluginStatusFor 把 registry 的运行时状态映射成前端约定的三态。
//
// ★ 2026-12-12 12h 审计轮 D-4（状态词表对齐）：
// ★ registry 的原始状态是 `discovered|starting|ready|degraded|failed|stopped`，
// ★ 前端 `plugin.types.ts` 声明的是 `'available' | 'disabled' | 'error'`，
// ★ 且 `PluginHealth.vue` 按 `status === 'error'` 统计错误数
// ★ ⇒ 词表不对齐 ⇒ **错误插件永远统计不到**、标签也落到 default 分支。
// ★ 映射：
// ★   ready                → available（正常运行）
// ★   degraded / failed    → error（起不来或探针失败）
// ★   其余（discovered / starting / stopped）→ disabled（尚未就绪或已停）
func pluginStatusFor(runtimeStatus string) string {
	switch runtimeStatus {
	case "ready":
		return "available"
	case "degraded", "failed":
		return "error"
	default:
		return "disabled"
	}
}

// desiredState 解析**运维的意图**（plugins.yml）与运行期状态的关系。
//
// ★ 2026-12-12 12h 审计轮 D-7（流程闭环 / 数据来源与去处）：
// ★ activate/deactivate 写的是 plugins.yml（**期望态**），
// ★ 而 list/get 此前只读 registry 的**运行期**状态
// ★ ⇒ 两侧是**两个不同的数据来源** ⇒ 闭环断裂：
// ★   ① 用户点「停用」⇒ 写 plugins.yml(enabled=false) ⇒ 返回"成功（需 reconcile 生效）"
// ★      ⇒ 但 registry 状态仍是 ready ⇒ 刷新列表**又显示"已启用"**
// ★      ⇒ 开关弹回原位 ⇒ 操作看起来"没生效"；
// ★   ② 更硬的一条：停用后再点「启用」⇒ 冲突检查按**运行期**状态判"已启用"
// ★      ⇒ 恒 409 ⇒ **在 reconcile 跑之前，用户再也点不回来**。
// ★ ⇒ 现统一以 plugins.yml 的期望态为准（与 reconciler 的 ComposeDesired 同源），
// ★ 运行期状态只用来区分 available / error。
type desiredState struct {
	// on 是「运维希望它开着」的插件集合（来自 plugins.yml + manifest 集合）。
	on map[string]bool
	// known 是出现在期望态计算里的插件集合。
	known map[string]bool
}

// loadDesiredState 读 plugins.yml 并按 reconciler 同一套规则算出期望态。
//
// ★ 读失败**不阻断**列表：降级为「没有期望态信息」，由调用方回落到运行期推断。
func (h *PluginManagementHandler) loadDesiredState(manifests []*pluginruntime.Manifest) desiredState {
	st := desiredState{on: map[string]bool{}, known: map[string]bool{}}
	f, exists, err := pluginruntime.LoadPluginsFile(h.ymlPath())
	if err != nil || !exists {
		return st
	}
	// ① 运维在 plugins.yml 里**显式写下的行**。
	//    即便该插件当前没有 manifest（没被 registry 收录）也算数 ——
	//    否则「写了但列表里读不出来」又是一个静默失效点。
	for _, r := range f.Plugins {
		if r.Enabled == nil {
			continue
		}
		st.on[r.ID] = *r.Enabled
		st.known[r.ID] = true
	}
	// ② reconciler 的合成期望态（preset ⊕ manifest defaults ⊕ 行）。
	//    与 ① 对同一插件的取值一致（ComposeDesired 也以行为准），
	//    差别只在 preset=essentials 时把非 essential 插件置 false。
	composed := pluginruntime.ComposeDesired(manifests, f)
	on, _ := pluginruntime.DesiredMaps(composed)
	for id, enabled := range on {
		st.on[id] = enabled
		st.known[id] = true
	}
	return st
}

// desiredEnabledOf 返回期望态里某插件的显式开关。
// ok=false 表示期望态里没有它（plugins.yml 读失败 / 没有相关行 / 没有 manifest）
// ⇒ 调用方据此回落到运行期推断，而不是把它当成"false"。
func (d desiredState) desiredEnabledOf(pluginID string) (enabled, ok bool) {
	v, ok := d.on[pluginID]
	return v, ok
}

// resolveEnabled 判定某插件「运维是否要它开着」。
//
// ★ 期望态里有它 ⇒ 以运维的 say 为准（哪怕运行期还没 reconcile 生效）。
// ★ 期望态里没有它（plugins.yml 没写 / 读失败 / 该插件没有 manifest）
//
//	⇒ 回落到**默认开着**（true），而不是"运行期 ready 才算开着"。
//	★ 理由：reconciler 的默认语义就是「没有 plugins.yml ⇒ 全开」
//	  （ComposeDesired 的默认值 Enabled=true；reconcilePluginsFromYML 在
//	  读不到文件时走 legacy start-all）。
//	★ 若这里回落成 `runtimeStatus == "ready"`，就会把
//	  「起不来的插件（failed/degraded）」判成"没启用"
//	  ⇒ 前端开关显示为关、状态标签也只能落到 disabled
//	  ⇒ **起不来的插件永远显示不出 error**（PluginHealth 按 status==='error'
//	  统计错误数，恒为 0）。
func (d desiredState) resolveEnabled(pluginID, runtimeStatus string) bool {
	if enabled, ok := d.on[pluginID]; ok {
		return enabled
	}
	return true
}

// viewFor 由运行期状态 + 期望态合成一条前端可用的 PluginInfo。
func (h *PluginManagementHandler) viewFor(st pluginruntime.PluginState, manifest *pluginruntime.Manifest, d desiredState) PluginInfo {
	enabled := d.resolveEnabled(st.PluginID, st.Status)

	status := pluginStatusFor(st.Status)
	if !enabled {
		// ★ 运维已停用 ⇒ 状态以运维的 say 为准（与 pluginapi 旧的
		// applyRuntimeState 覆盖层同语义：停用优先于运行期 ready）。
		status = "disabled"
	}

	info := PluginInfo{
		PluginID:     st.PluginID,
		Version:      st.PluginVersion,
		Status:       status,
		Enabled:      enabled,
		Dependencies: []string{},
		Capabilities: []string{},
		Metadata:     PluginMetadata{},
	}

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
	}

	return info
}

// manifestsOf 取出 registry 里各插件的 Manifest（可能为 nil）。
func (h *PluginManagementHandler) manifestsOf(snapshot []pluginruntime.PluginState) []*pluginruntime.Manifest {
	out := make([]*pluginruntime.Manifest, 0, len(snapshot))
	for _, st := range snapshot {
		if h.supervisor == nil {
			out = append(out, nil)
			continue
		}
		out = append(out, h.supervisor.ManifestOf(st.PluginID))
	}
	return out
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
		writePluginError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	if h.registry == nil {
		writePluginError(w, http.StatusServiceUnavailable, "plugin registry not available")
		return
	}

	// 解析查询参数
	enabledFilter := r.URL.Query().Get("enabled")
	statusFilter := r.URL.Query().Get("status")

	// 从 registry 获取所有插件状态
	snapshot := h.registry.Snapshot()

	// ★ D-7：期望态（plugins.yml）与运行态（registry）合成为一条视图。
	manifests := h.manifestsOf(snapshot)
	desired := h.loadDesiredState(manifests)

	plugins := make([]PluginInfo, 0, len(snapshot))
	for i, st := range snapshot {
		info := h.viewFor(st, manifests[i], desired)

		// 应用 enabled 过滤（按**合成后**的 enabled，与列表里显示的一致）
		if enabledFilter != "" {
			wantEnabled := enabledFilter == "true"
			if info.Enabled != wantEnabled {
				continue
			}
		}

		// 应用 status 过滤（按合成后的三态词表）
		if statusFilter != "" && info.Status != statusFilter {
			continue
		}

		plugins = append(plugins, info)
	}
	respPkg.WriteJSON(w, http.StatusOK, pluginListResponse{
		Success: true,
		Data:    plugins,
		Total:   len(plugins),
	})
}

// pluginGetResponse 是单个插件详情的响应信封。
//
// ★ 前端 `getPlugin()` 读 `data.success` / `data.data`
// ★ ⇒ 与列表同一套信封（此前本 handler 直吐裸 plugin 对象 ⇒ data.data 为 undefined）。
type pluginGetResponse struct {
	Success bool        `json:"success"`
	Data    *PluginInfo `json:"data"`
	Error   string      `json:"error,omitempty"`
}

// pluginActionResponse 是 activate/deactivate 的响应信封。
//
// ★ 前端 `PluginActionResponse` 读 `data.success` / `data.error`。
// ★ `warning` 用于「写盘成功但期望态重算失败」这类**部分成功**的情况：
// ★ 此时期望态已持久化，下次 reconcile 仍会生效 ⇒ 不能报失败，
// ★ 但也不能谎称"已生效" ⇒ 如实把 warning 带给前端。
type pluginActionResponse struct {
	Success bool   `json:"success"`
	Message string `json:"message,omitempty"`
	Warning string `json:"warning,omitempty"`
	Error   string `json:"error,omitempty"`
}

// HandleGetPlugin 处理 GET /api/v1/plugins/:id
// 返回单个插件详情。
func (h *PluginManagementHandler) HandleGetPlugin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writePluginError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	if h.registry == nil {
		writePluginError(w, http.StatusServiceUnavailable, "plugin registry not available")
		return
	}

	// 从 URL 路径提取 plugin ID
	// /api/v1/plugins/:id
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v1/plugins/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		writePluginError(w, http.StatusBadRequest, "plugin ID required")
		return
	}
	pluginID := parts[0]

	// 从 registry 查找插件
	snapshot := h.registry.Snapshot()
	manifests := h.manifestsOf(snapshot)
	desired := h.loadDesiredState(manifests)
	for i, st := range snapshot {
		if st.PluginID != pluginID {
			continue
		}
		// ★ 与列表走**同一套合成逻辑**（期望态 + 状态词表），
		// ★ 否则详情页与列表页会对同一插件给出两个不同的 enabled/status。
		info := h.viewFor(st, manifests[i], desired)
		respPkg.WriteJSON(w, http.StatusOK, pluginGetResponse{Success: true, Data: &info})
		return
	}

	writePluginError(w, http.StatusNotFound, fmt.Sprintf("plugin %q not found", pluginID))
}

// setPluginEnabledInYML 在 plugins.yml 里把某插件的 enabled 写成指定值。
//
// ★ D-6（并发锁控制）：整个「读-改-写」序列封在
// ★ pluginruntime.UpdatePluginsFile 内（那把锁覆盖 load→mutate→save）
// ★ ⇒ 与 settings-save handler 共用同一把锁 ⇒ 两个写者不会互相覆盖。
// ★ ★ 此前本 handler 自己 load→mutate→save 且**完全没有锁**，
// ★   而 settings-save 用的是 cmd/gateway 里的 pluginSettingsMu
// ★   ⇒ 两把锁互不可见 ⇒ 并发写不同插件时后者用陈旧快照覆盖前者（丢更新）。
func setPluginEnabledInYML(ymlPath, pluginID string, enabled bool) error {
	_, err := pluginruntime.UpdatePluginsFile(ymlPath, func(f *pluginruntime.PluginsFile) error {
		for i := range f.Plugins {
			if f.Plugins[i].ID == pluginID {
				f.Plugins[i].Enabled = &enabled
				return nil
			}
		}
		// 插件不在配置中，新增一行
		f.Plugins = append(f.Plugins, pluginruntime.PluginsRow{
			ID:      pluginID,
			Enabled: &enabled,
			Config:  nil,
		})
		return nil
	})
	return err
}

// applyDesiredState 在写盘后立刻把期望态应用到运行期（流程闭环）。
// 返回非 nil 表示重算失败（期望态**已持久化**，下次 reconcile 仍会生效）。
func (h *PluginManagementHandler) applyDesiredState() error {
	if h.reconcile == nil {
		return nil
	}
	return h.reconcile()
}

// HandleActivatePlugin 处理 POST /api/v1/plugins/:id/activate
// 激活插件（修改 plugins.yml，并立即 reconcile 使其生效）。
func (h *PluginManagementHandler) HandleActivatePlugin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writePluginError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	if h.registry == nil {
		writePluginError(w, http.StatusServiceUnavailable, "plugin registry not available")
		return
	}

	// 从 URL 路径提取 plugin ID
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v1/plugins/"), "/")
	if len(parts) < 2 || parts[0] == "" {
		writePluginError(w, http.StatusBadRequest, "plugin ID required")
		return
	}
	pluginID := parts[0]

	// 1. 检查插件是否存在
	snapshot := h.registry.Snapshot()
	manifests := h.manifestsOf(snapshot)
	found := false
	for _, st := range snapshot {
		if st.PluginID == pluginID {
			found = true
			break
		}
	}
	if !found {
		writePluginError(w, http.StatusNotFound, fmt.Sprintf("plugin %q not found", pluginID))
		return
	}

	// 2. 检查是否已启用。
	//
	// ★ D-7（流程闭环 / 数据来源与去处）：判据必须是**期望态**（plugins.yml），
	// ★ 而不是运行期状态（registry）。
	// ★ 此前按运行期状态判 ⇒ 停用后（写 enabled=false）运行期仍是 ready
	// ★ ⇒ 再点「启用」恒 409 ⇒ 用户在 reconcile 跑之前再也点不回来。
	desired := h.loadDesiredState(manifests)
	if already, ok := desired.desiredEnabledOf(pluginID); ok && already {
		writePluginError(w, http.StatusConflict, fmt.Sprintf("plugin %q is already enabled", pluginID))
		return
	}

	// 3. 写 plugins.yml（enabled = true）
	//
	// ★ 2026-12-12：不用 fmt.Sprintf 把 err.Error() 拼进响应体 ——
	// ★ admin 包的 internal_error 守卫禁这条路径（admin/internal_error_guard_test.go）
	// ★ ⇒ 真实错误只进 slog，客户端只见固定 op 文案。
	if err := setPluginEnabledInYML(h.ymlPath(), pluginID, true); err != nil {
		// ★ 写路径 helper（★ 不是 writeInternalErrStr）：★ 判据是「err 来自写调用还是读调用」
		//   （★ 见 admin/internal_error.go 的 W-4 分类口径）★ ⇒ 写 plugins.yml 失败属**写** ⇒
		//   落 500（★ 不承诺可重试）★ 而不是读路径的 503（★ 503 在本仓约定里＝可安全重试
		//   ⇒ 对一个「写期望态」的端点说可重试 ⇒ 会诱导客户端重复写）。
		writeInternalWriteErrStr(w, "failed to save plugins.yml", err)
		return
	}

	// 4. 立即 reconcile ⇒ 写盘即生效（否则要等下次进程重启）。
	//
	// ★ D-20：期望态变化同步给运行期豁免门（pluginDisabledGate）——
	// ★ 启用后该插件**不再**受「管理性停用」豁免。
	h.notifyDesiredChange(pluginID, true)
	resp := pluginActionResponse{
		Success: true,
		Message: fmt.Sprintf("plugin %q activated successfully", pluginID),
	}
	if err := h.applyDesiredState(); err != nil {
		// 期望态已持久化 ⇒ 不报失败；但要如实说明"尚未应用到运行期"。
		// ★ 真实错误只进 slog（客户端不得拿到 err.Error() ⇒ 内部信息外泄）。
		slog.Error("plugin desired state apply failed", "plugin", pluginID, "err", err)
		resp.Warning = "desired state saved but apply failed; it applies on the next reconcile"
		resp.Message = fmt.Sprintf("plugin %q activated (desired state saved; applies on next reconcile)", pluginID)
	}
	respPkg.WriteJSON(w, http.StatusOK, resp)
}

// HandleDeactivatePlugin 处理 POST /api/v1/plugins/:id/deactivate
// 停用插件（修改 plugins.yml，并立即 reconcile 使其生效）。
// Essential 插件禁止停用（红线）。
func (h *PluginManagementHandler) HandleDeactivatePlugin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writePluginError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	if h.registry == nil {
		writePluginError(w, http.StatusServiceUnavailable, "plugin registry not available")
		return
	}

	// 从 URL 路径提取 plugin ID
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v1/plugins/"), "/")
	if len(parts) < 2 || parts[0] == "" {
		writePluginError(w, http.StatusBadRequest, "plugin ID required")
		return
	}
	pluginID := parts[0]

	// 1. 检查插件是否存在
	snapshot := h.registry.Snapshot()
	manifests := h.manifestsOf(snapshot)
	found := false
	for _, st := range snapshot {
		if st.PluginID == pluginID {
			found = true
			break
		}
	}
	if !found {
		writePluginError(w, http.StatusNotFound, fmt.Sprintf("plugin %q not found", pluginID))
		return
	}

	// 2. 检查是否已停用（判据＝期望态，理由同 activate）。
	desired := h.loadDesiredState(manifests)
	if already, ok := desired.desiredEnabledOf(pluginID); ok && !already {
		writePluginError(w, http.StatusConflict, fmt.Sprintf("plugin %q is already disabled", pluginID))
		return
	}

	// 3. Essential 保护（红线）
	if h.supervisor != nil {
		manifest := h.supervisor.ManifestOf(pluginID)
		if manifest != nil && manifest.Essential {
			writePluginError(w, http.StatusForbidden, fmt.Sprintf("cannot deactivate essential plugin %q", pluginID))
			return
		}
	}

	// 4. 写 plugins.yml（enabled = false）
	//
	// ★ 同上：真实错误只进 slog，不进响应体。
	if err := setPluginEnabledInYML(h.ymlPath(), pluginID, false); err != nil {
		// ★ 同上：写路径 helper（★ 写期望态失败 ⇒ 500，不承诺可重试）。
		writeInternalWriteErrStr(w, "failed to save plugins.yml", err)
		return
	}

	// 5. 立即 reconcile ⇒ 写盘即生效。
	//
	// ★ D-20：停用必须同步给运行期豁免门（pluginDisabledGate）——
	// ★ 否则 HealthLoop 的 ShouldCheck 恒放行 ⇒ **管理员手动停用的插件会被复活**
	// ★ （D-S1 保护回归）。
	h.notifyDesiredChange(pluginID, false)
	resp := pluginActionResponse{
		Success: true,
		Message: fmt.Sprintf("plugin %q deactivated successfully", pluginID),
	}
	if err := h.applyDesiredState(); err != nil {
		// ★ 同上：真实错误只进 slog。
		slog.Error("plugin desired state apply failed", "plugin", pluginID, "err", err)
		resp.Warning = "desired state saved but apply failed; it applies on the next reconcile"
		resp.Message = fmt.Sprintf("plugin %q deactivated (desired state saved; applies on next reconcile)", pluginID)
	}
	respPkg.WriteJSON(w, http.StatusOK, resp)
}

// pluginNavResponse 是插件导航菜单的响应信封。
//
// ★ 前端 `fetchPluginNav()` 读 `data.success` / `data.data`
// ★ ⇒ 必须有 `data` 数组字段（此前本 handler 吐 {nav_entries,total}
// ★   ⇒ data 为 undefined ⇒ usePluginNav 恒空 ⇒ 插件菜单永远不出现）。
type pluginNavResponse struct {
	Success bool             `json:"success"`
	Data    []RemoteNavEntry `json:"data"`
	Total   int              `json:"total"`
	Error   string           `json:"error,omitempty"`
}

// HandlePluginNav 处理 GET /api/v1/plugins/nav
// 返回插件导航菜单（RemoteNavEntry 格式）。
func (h *PluginManagementHandler) HandlePluginNav(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writePluginError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	if h.registry == nil {
		writePluginError(w, http.StatusServiceUnavailable, "plugin registry not available")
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
	entries := make([]RemoteNavEntry, 0, len(navEntries))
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
	respPkg.

		// ★ 前端 `fetchPluginNav()` 读 `data.success` / `data.data`
		// ★ ⇒ 与其它插件端点同一套信封（此前吐 {nav_entries,total} ⇒ 恒空菜单）。
		WriteJSON(w, http.StatusOK, pluginNavResponse{
			Success: true,
			Data:    entries,
			Total:   len(entries),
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

			writePluginError(w, http.StatusNotFound, "endpoint not found")
		})

		handler(w, r)
	})
}
