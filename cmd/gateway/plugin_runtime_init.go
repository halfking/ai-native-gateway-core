package main

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"

	"github.com/kaixuan/llm-gateway-go/admin"
	"github.com/kaixuan/llm-gateway-go/plugin-runtime"
	"github.com/kaixuan/llm-gateway-go/plugin-runtime/remediation"

	_ "github.com/kaixuan/llm-gateway-go/plugins/all"
)

// ScanPlugins 扫描 pluginsDir 下的插件 manifest，校验后把 pages 写入 registry，
// 并返回所有已扫描到的 manifest。进程的启动由 ScanAndStartPlugins 在 P4 接入。
//
// 支持两种布局（P12）：
//  1. 版化安装（Installer 产物）：<id>/current/plugin-manifest.json，其中 current
//     是指向 <id>/<version> 的符号链接。
//  2. 旧版扁平布局（P0–P8 手动安装）：<id>/plugin-manifest.json。
//
// 优先读取 current/ 版本；若不存在则回退扁平布局，保证已有部署不会被破坏。
func ScanPlugins(pluginsDir string, reg *pluginruntime.Registry) ([]*pluginruntime.Manifest, error) {
	manifests, _, err := scanPluginsWithReport(pluginsDir, reg)
	return manifests, err
}

// pluginScanReport 记录目录扫描期的装配事实（Q4-b T-07 启动拒启闸用）。
// Candidates 是发现 plugin-manifest.json 的候选插件数（含随后加载/校验失败的）。
type pluginScanReport struct {
	Candidates int
}

// scanPluginsWithReport 与 ScanPlugins 同源，额外返回扫描报告。
func scanPluginsWithReport(pluginsDir string, reg *pluginruntime.Registry) ([]*pluginruntime.Manifest, pluginScanReport, error) {
	var report pluginScanReport
	entries, err := os.ReadDir(pluginsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, report, nil
		}
		return nil, report, fmt.Errorf("read plugins dir: %w", err)
	}
	var manifests []*pluginruntime.Manifest
	for _, e := range entries {
		// ★ 2026-12-26（12h 修订审计轮 G-1，P1）★：**符号链接目录也必须计入候选**。
		//
		//	修复前：`e.IsDir()` 对**符号链接**返回 false（`DirEntry` 报的是
		//	链接自身的类型，不是它指向的目标）⇒ 指向真实插件目录的符号链接
		//	被**整体跳过** ⇒ 启动扫描**看不到**它。
		//
		//	★ 为什么这是安全缺陷：controller 的加载路径
		//	  （`plugin-runtime/controller/manifests.go`）用
		//	  `filepath.Join(dir,id)` ＋ `EvalSymlinks` ⇒ **能**解析同一
		//	  符号链接目录 ⇒ **两套发现口径不一致** ⇒
		//	  Bank 画像 + 缺 `LLM_GATEWAY_PLUGIN_SIGNING_PUBKEY` 时，
		//	  T-07「有候选清单却没装配签名门禁 ⇒ 拒绝启动」**被绕过**
		//	  （实测：符号链接目录 ⇒ 候选数 0 ⇒ 网关照常启动）。
		//
		//	修法：符号链接条目用 `os.Stat`（**跟随**链接）判定真实类型，
		//	  与 controller 的 `EvalSymlinks` 口径对齐 ⇒ 候选计数不再漏。
		//	  ★ 边界：插件本身仍会被 `plugin-runtime/manifest.go` 的验签
		//	    拒载 ⇒ 不会执行未签名代码；被修复的是「拒启」这一层。
		isDir := e.IsDir()
		if !isDir && e.Type()&os.ModeSymlink != 0 {
			// 跟随符号链接判定真实类型（`os.Stat` 跟随，`Lstat` 不跟随）。
			if info, statErr := os.Stat(filepath.Join(pluginsDir, e.Name())); statErr == nil {
				isDir = info.IsDir()
			}
		}
		if !isDir {
			continue
		}
		pluginDir := filepath.Join(pluginsDir, e.Name())
		// P12: 优先 <id>/current/plugin-manifest.json（版化安装），
		// 回退 <id>/plugin-manifest.json（P0–P8 扁平布局）。
		manifestPath := filepath.Join(pluginDir, "current", "plugin-manifest.json")
		if _, err := os.Stat(manifestPath); err != nil {
			manifestPath = filepath.Join(pluginDir, "plugin-manifest.json")
			if _, err := os.Stat(manifestPath); err != nil {
				continue
			}
		}
		m, err := pluginruntime.LoadManifest(manifestPath)
		if err != nil {
			// ★ 清单**存在但无效** ⇒ 仍算「候选」⇒ 缺签名公钥时照样拒启
			//   （口径：只要目录里有清单，就不能用「没装插件」绕过 T-07）。
			report.Candidates++
			fmt.Fprintf(os.Stderr, "plugin %s manifest invalid: %v\n", e.Name(), err)
			continue
		}
		if remediation.IsPluginID(m.PluginID) {
			// ★ remediation 插件由**配置管理的 controller** 拥有
			//   （`plugin-runtime/controller`），不属于启动扫描的装配面
			//   ⇒ 不计入启动候选（否则「只装 remediation 插件」的部署会被
			//   误判成「有候选却缺签名公钥」⇒ 过度拒启）。
			continue // the background pilot is owned by the configuration-managed controller
		}
		report.Candidates++
		reg.SetPlugin(&pluginruntime.PluginState{
			PluginID: m.PluginID, PluginVersion: m.PluginVersion, Status: "discovered",
		})
		if err := reg.SetBindings(m.PluginID, m.Bindings, pluginruntime.BindingValidationOptions{}); err != nil {
			fmt.Fprintf(os.Stderr, "plugin %s bindings invalid: %v\n", e.Name(), err)
			reg.SetPluginStatus(m.PluginID, "failed")
			continue
		}
		reg.SetNav(m.PluginID, m.PluginVersion, m.Pages)
		manifests = append(manifests, m)
	}
	return manifests, report, nil
}

// wirePluginAuthExtractor bridges admin.AuthContext → plugin-runtime AuthExtractor.
// Super = super_admin or admin_key (legacy). PlatformOps = Super AND default tenant.
// TenantPortal = non-default tenant. Called once at startup after admin middleware is ready.
func wirePluginAuthExtractor() {
	pluginruntime.SetAuthExtractor(func(r *http.Request) (pluginruntime.AuthInfo, bool) {
		auth := admin.GetAuthContext(r)
		if auth == nil {
			return pluginruntime.AuthInfo{}, false
		}
		super := auth.Role == "super_admin" || auth.Role == "admin_key"
		return pluginruntime.AuthInfo{
			Super:        super,
			PlatformOps:  super && auth.TenantID == "default",
			TenantPortal: auth.TenantID != "default",
		}, true
	})
}
