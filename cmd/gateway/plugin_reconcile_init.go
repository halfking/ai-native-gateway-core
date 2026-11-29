package main

import (
	"fmt"
	"log/slog"
	"net/http"
	"path/filepath"

	"github.com/kaixuan/llm-gateway-go/plugin-runtime"
)

// pluginSettingsSaver implements pluginruntime.SettingsSaver: settings PUT
// writes the plugins.yml row and re-reconciles (W2.4 settings save path).
type pluginSettingsSaver struct {
	byID       func(pluginID string) *pluginruntime.Manifest
	manifests  []*pluginruntime.Manifest
	pluginsDir string
}

func (s *pluginSettingsSaver) SaveAndReconcile(pluginID string, config map[string]any) (int, string) {
	m := s.byID(pluginID)
	if m == nil {
		return http.StatusNotFound, "plugin not found: " + pluginID
	}
	schema := m.EffectiveSettingsSchema()
	if schema == nil {
		return http.StatusBadRequest, "plugin has no settings schema: " + pluginID
	}
	okConfig, err := schema.Validate(config)
	if err != nil {
		return http.StatusBadRequest, "config rejected by schema: " + err.Error()
	}
	ymlPath := pluginruntime.ResolvePluginsYMLPath(s.pluginsDir)
	f, _, err := pluginruntime.LoadPluginsFile(ymlPath)
	if err != nil {
		return http.StatusInternalServerError, fmt.Sprintf("plugins.yml load failed: %v", err)
	}
	pluginruntime.UpsertPluginConfig(&f, pluginID, okConfig)
	if err := pluginruntime.SavePluginsFile(ymlPath, f); err != nil {
		return http.StatusInternalServerError, fmt.Sprintf("plugins.yml write failed: %v", err)
	}
	// 复用现有 reconciler 在位状态（Active 插件不重启，仅配置刷新）；legacy
	// 无 yml 形态（reconciler 尚不存在）以当前 sup 兜底重建并接管。
	rt := lastPluginReconciler
	if rt == nil {
		if sup := currentPluginSupervisor(); sup != nil {
			driver := pluginruntime.SupervisorDriver{Sup: sup, Ready: waitForPluginReady}
			rt = pluginruntime.NewReconciler(s.manifests, driver)
			lastPluginReconciler = rt
		}
	}
	if rt != nil {
		cs := pluginruntime.ComposeDesired(s.manifests, f)
		on, cfg := pluginruntime.DesiredMaps(cs)
		rt.Reconcile(on, cfg)
	}
	slog.Info("plugin settings saved", "plugin", pluginID, "keys", len(okConfig), "path", ymlPath)
	// Active 插件不被 reconcile 重启（reconcile.go 跳过 Active re-apply）——
	// 新配置在下一次插件重启/重挂时生效，保存本身零中断。
	return http.StatusOK, "saved (applies on next plugin restart)"
}

// currentPluginSupervisor returns the supervisor created at startup (nil in
// controller mode, where the controller owns reconciliation instead).
var currentPluginSupervisorFn func() *pluginruntime.Supervisor

func currentPluginSupervisor() *pluginruntime.Supervisor {
	if currentPluginSupervisorFn == nil {
		return nil
	}
	return currentPluginSupervisorFn()
}

// lastPluginReconciler remembers the reconciler created by the most recent
// reconcilePluginsFromYML call, so the settings save handler can re-reconcile
// without re-plumbing the return value through ScanAndStartPlugins*.
var lastPluginReconciler *pluginruntime.Reconciler

// reconcilePluginsFromYML applies plugins.yml desired state through Reconciler.
// When plugins.yml is absent, callers keep the legacy ScanAndStartPlugins path
// (all discovered manifests started). When present, Reconcile is the SSOT:
// reverse Dispose on off, pending on unmet Requires, failed isolation.
func reconcilePluginsFromYML(
	sup *pluginruntime.Supervisor,
	reg *pluginruntime.Registry,
	manifests []*pluginruntime.Manifest,
	pluginsDir string,
) *pluginruntime.Reconciler {
	ymlPath := pluginruntime.DefaultPluginsYMLPath(pluginsDir)
	// Also accept plugins.yml inside the plugins dir (operator convenience).
	alt := filepath.Join(pluginsDir, "plugins.yml")
	f, there, err := pluginruntime.LoadPluginsFile(ymlPath)
	if err != nil {
		slog.Warn("plugins.yml load failed; falling back to legacy start-all", "path", ymlPath, "error", err)
		return nil
	}
	if !there {
		f2, there2, err2 := pluginruntime.LoadPluginsFile(alt)
		if err2 != nil {
			slog.Warn("plugins.yml load failed; falling back to legacy start-all", "path", alt, "error", err2)
			return nil
		}
		if there2 {
			f, there, ymlPath = f2, true, alt
		}
	}
	if !there {
		return nil
	}
	driver := pluginruntime.SupervisorDriver{
		Sup:   sup,
		Ready: waitForPluginReady,
	}
	rt := pluginruntime.NewReconciler(manifests, driver)
	cs := pluginruntime.ComposeDesired(manifests, f)
	on, cfg := pluginruntime.DesiredMaps(cs)
	rt.Reconcile(on, cfg)
	lastPluginReconciler = rt
	for _, st := range rt.Statuses() {
		switch st.State {
		case pluginruntime.LifeActive:
			reg.SetPluginStatus(st.ID, "ready")
		case pluginruntime.LifeFailed:
			reg.SetPluginStatus(st.ID, "failed")
		case pluginruntime.LifePending:
			reg.SetPluginStatus(st.ID, "pending")
		case pluginruntime.LifeOff, pluginruntime.LifeDisposed:
			reg.SetPluginStatus(st.ID, "stopped")
		}
		if st.Why != "" {
			slog.Info("plugin lifecycle", "plugin", st.ID, "state", st.State, "why", st.Why)
		}
	}
	slog.Info("plugins reconciled from plugins.yml", "path", ymlPath, "count", len(cs))
	return rt
}
