package main

import (
	"fmt"
	"log/slog"
	"net/http"
	"path/filepath"
	"sync"

	"github.com/kaixuan/llm-gateway-go/plugin-runtime"
)

// pluginSettingsSaver implements pluginruntime.SettingsSaver: settings PUT
// writes the plugins.yml row and re-reconciles (W2.4 settings save path).
type pluginSettingsSaver struct {
	byID       func(pluginID string) *pluginruntime.Manifest
	manifests  []*pluginruntime.Manifest
	pluginsDir string
}

// pluginSettingsMu 串行化 plugins.yml 的「读-改-写」全序列与
// lastPluginReconciler 的访问。
//
// ★ 2026-11-30 12h 审计轮 D-5/D-9 收口：
//
//	D-5 原实现无任何互斥 ⇒ 两个并发 PUT 都 load、都 mutate、都 save ⇒
//	    ① 各自基于**自己那份读到的旧快照**写回 ⇒ 后写者用陈旧快照覆盖前者
//	    （并发写不同插件 ⇒ 丢更新）；② 临时文件 inode 互踩已在
//	    SavePluginsFile 侧改为唯一临时名修掉，但**内容**级的交错仍靠这把锁。
//	D-9 lastPluginReconciler 是**无同步的包级指针**：启动时写、HTTP handler
//	    goroutine 读/写 ⇒ 一旦 D-1 把路由挂上即成 data race（-race 下必红）。
//
// ★ 锁的粒度：覆盖 load→mutate→save 全序列（不是只包住 save）⇒ 读到的快照
//
//	与写出的内容之间没有别的写者插入。
var pluginSettingsMu sync.Mutex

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
	// D-5/D-9：整个读-改-写 + reconciler 访问在同一把锁内（读到的快照与写出的
	// 内容之间不允许别的写者插入）。
	pluginSettingsMu.Lock()
	defer pluginSettingsMu.Unlock()
	ymlPath := pluginruntime.ResolvePluginsYMLPath(s.pluginsDir)
	// ★ 2026-12-12 12h 审计轮 D-6（并发锁控制 / 丢更新）：
	//   文件的「读-改-写」改由 pluginruntime.UpdatePluginsFile 承担 ——
	//   它用的是 **pluginruntime.PluginsYMLMu**，与 admin 插件管理 handler 的
	//   activate/deactivate（同一轮新增）**共用同一把锁**。
	//   此前本路径用 cmd/gateway 私有的 pluginSettingsMu，而 admin 路径**完全无锁**
	//   ⇒ 两把锁互不可见 ⇒ 两个写者各读各的旧快照再写回 ⇒ 并发改不同插件时
	//   后写者用陈旧快照覆盖前者（丢更新）。
	//   ★ pluginSettingsMu 的职责收窄为「reconciler 指针互斥」（D-9），
	//   文件互斥下沉到数据的家（plugin-runtime）。
	f, err := pluginruntime.UpdatePluginsFile(ymlPath, func(f *pluginruntime.PluginsFile) error {
		pluginruntime.UpsertPluginConfig(f, pluginID, okConfig)
		return nil
	})
	if err != nil {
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
		cs := pluginruntime.ComposeDesired(s.manifests, *f)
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
	// 复用同一个 Reconciler 实例：Reconciler 内部维护每个插件的运行态
	// （LifeActive/LifeOff/...）。activate/deactivate 写盘后会再次调用本函数，
	// 若每次新建实例，新实例认为插件从未 Active ⇒ Reconcile(on=false) 不会
	// 调用 Driver.Dispose ⇒ 进程仍在运行但期望态已是停用（E2E 实测缺陷）。
	// D-9：包级指针的读/写侧都纳入 pluginSettingsMu（与 settings-save handler
	// 同锁）⇒ 消除 data race。
	pluginSettingsMu.Lock()
	rt := lastPluginReconciler
	created := rt == nil
	if created {
		driver := pluginruntime.SupervisorDriver{
			Sup:   sup,
			Ready: waitForPluginReady,
		}
		rt = pluginruntime.NewReconciler(manifests, driver)
		lastPluginReconciler = rt
	}
	pluginSettingsMu.Unlock()
	cs := pluginruntime.ComposeDesired(manifests, f)
	on, cfg := pluginruntime.DesiredMaps(cs)
	if created && sup != nil {
		// First yml-driven reconcile after legacy start-all (plugins.yml absent
		// at startup): a fresh Reconciler starts in LifeOff for every plugin, so
		// it will not Dispose processes that are actually running. Stop the
		// undesired ones explicitly; desired running ones are adopted by
		// SupervisorDriver.Apply (already-running → run readiness check).
		for _, m := range manifests {
			if m == nil || on[m.PluginID] {
				continue
			}
			if sup.SocketPathOf(m.PluginID) != "" {
				if err := sup.Stop(m.PluginID); err != nil {
					slog.Warn("plugin stop during first reconcile failed", "plugin", m.PluginID, "error", err)
				}
			}
		}
	}
	rt.Reconcile(on, cfg)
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
