package pluginruntime

import (
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"sync"

	"gopkg.in/yaml.v3"
)

// PluginsYMLMu 串行化 plugins.yml 的「读-改-写」全序列。
//
// ★ 2026-12-12 12h 审计轮 D-6（并发锁控制）：
// ★ plugins.yml 是**多个写者**共享的一份文件：
// ★   ① `cmd/gateway/plugin_reconcile_init.go` 的 settings-save handler
// ★      （此前用**包内私有**的 pluginSettingsMu 串行化）；
// ★   ② `admin.PluginManagementHandler` 的 activate/deactivate
// ★      （2026-12-11 新增，**完全没有锁**）。
// ★ 两把锁互不可见 ⇒ 两个写者各自 load→mutate→save ⇒ **丢更新**
// ★ （A 改插件 x、B 改插件 y，A 的写回覆盖 B 的改动）。
// ★ ⇒ 把锁**下沉到本包**（数据的家），让所有写者共用一把。
//
// ★ 粒度：覆盖 load→mutate→save **全序列**（不是只包住 save）
// ★ ⇒ 读到的快照与写出的内容之间不允许别的写者插入。
var PluginsYMLMu sync.Mutex

// UpdatePluginsFile 在**全局锁**内完成 plugins.yml 的「读-改-写」全序列。
//
// mutate 收到的是读到的快照；它就地修改即可。返回写出的文件内容。
//
// ★ 为什么不让调用方自己拿锁：锁必须覆盖 load→mutate→save 三步，
// ★ 若调用方只锁住 save，前面两步仍会交错 ⇒ 丢更新。
// ★ 本函数把这三步封在一把锁里，调用方无法漏。
func UpdatePluginsFile(path string, mutate func(f *PluginsFile) error) (*PluginsFile, error) {
	PluginsYMLMu.Lock()
	defer PluginsYMLMu.Unlock()

	f, exists, err := LoadPluginsFile(path)
	if err != nil {
		return nil, err
	}
	if !exists {
		f = PluginsFile{Plugins: []PluginsRow{}}
	}
	if mutate != nil {
		if err := mutate(&f); err != nil {
			return nil, err
		}
	}
	if err := SavePluginsFile(path, f); err != nil {
		return nil, err
	}
	return &f, nil
}

// plugins.yml is the desired-state SSOT for which plugins are on and each
// one's config (magpie semantics). Path is beside the plugins install dir
// unless overridden.
//
//	preset: all          # or essentials
//	plugins:
//	  - id: hello
//	    enabled: true
//	    config: {}

const (
	PresetEssentials = "essentials"
	PresetAll        = "all"
)

// PluginsFile is plugins.yml as written.
type PluginsFile struct {
	Preset  string       `yaml:"preset,omitempty"`
	Plugins []PluginsRow `yaml:"plugins,omitempty"`
}

// PluginsRow is the operator's say about one plugin.
type PluginsRow struct {
	ID      string         `yaml:"id"`
	Enabled *bool          `yaml:"enabled,omitempty"`
	Config  map[string]any `yaml:"config,omitempty"`
}

// DefaultPluginsYMLPath returns <pluginsDir>/../plugins.yml (sibling of install root).
func DefaultPluginsYMLPath(pluginsDir string) string {
	return filepath.Join(filepath.Dir(pluginsDir), "plugins.yml")
}

// LoadPluginsFile reads path. Missing file → (empty, false, nil).
func LoadPluginsFile(path string) (PluginsFile, bool, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return PluginsFile{}, false, nil
	}
	if err != nil {
		return PluginsFile{}, true, err
	}
	var f PluginsFile
	if err := yaml.Unmarshal(b, &f); err != nil {
		return PluginsFile{}, true, fmt.Errorf("%s doesn't parse: %w", path, err)
	}
	switch f.Preset {
	case "", PresetAll, PresetEssentials:
	default:
		return PluginsFile{}, true, fmt.Errorf("%s: no preset %q (essentials or all)", path, f.Preset)
	}
	return f, true, nil
}

// ComposedPlugin is one plugin after Defaults ⊕ preset ⊕ user rows.
type ComposedPlugin struct {
	ID      string         `json:"id"`
	Enabled bool           `json:"enabled"`
	Config  map[string]any `json:"config,omitempty"`
}

// ComposeDesired layers file over manifests. Missing file / empty preset ⇒ all on.
func ComposeDesired(ms []*Manifest, f PluginsFile) []ComposedPlugin {
	rows := map[string]PluginsRow{}
	for _, r := range f.Plugins {
		rows[r.ID] = r
	}
	out := make([]ComposedPlugin, 0, len(ms))
	for _, m := range ms {
		if m == nil {
			continue
		}
		c := ComposedPlugin{ID: m.PluginID, Enabled: true, Config: map[string]any{}}
		for k, v := range m.Defaults {
			c.Config[k] = v
		}
		if f.Preset == PresetEssentials && !m.Essential {
			c.Enabled = false
		}
		if r, ok := rows[m.PluginID]; ok {
			if r.Enabled != nil {
				c.Enabled = *r.Enabled
			}
			for k, v := range r.Config {
				if s := m.EffectiveSettingsSchema(); s != nil {
					okMap, err := s.Validate(map[string]any{k: v})
					if err != nil {
						slog.Warn("plugins.yml setting refused", "plugin", m.PluginID, "key", k, "error", err)
						continue
					}
					v = okMap[k]
				}
				c.Config[k] = mergeAny(c.Config[k], v)
			}
		}
		if len(c.Config) == 0 {
			c.Config = nil
		}
		out = append(out, c)
	}
	return out
}

func mergeAny(under, over any) any {
	u, ok1 := under.(map[string]any)
	o, ok2 := over.(map[string]any)
	if !ok1 || !ok2 {
		return over
	}
	out := maps.Clone(u)
	for k, v := range o {
		out[k] = mergeAny(out[k], v)
	}
	return out
}

// DesiredMaps splits ComposeDesired into Reconcile's on/config maps.
func DesiredMaps(cs []ComposedPlugin) (map[string]bool, map[string]map[string]any) {
	on := map[string]bool{}
	cfg := map[string]map[string]any{}
	for _, c := range cs {
		on[c.ID] = c.Enabled
		if c.Config != nil {
			cfg[c.ID] = c.Config
		}
	}
	return on, cfg
}

// SavePluginsFile writes plugins.yml atomically (tmp + rename).
// Caller must have loaded and mutated the file (LoadPluginsFile → mutate → save);
// a missing file is created fresh.
//
// ★ 2026-11-30 12h 审计轮 D-4/D-5/D-11 三项收口：
//
//	D-4 **保留模式位**：原实现用固定 0o644 新建临时文件后 rename ⇒ 原 inode 的
//	    模式被丢弃（运维设的 0600/0640 被静默放宽到 0644&^umask）、属主也因
//	    rename 换 inode 而变。现先 stat 目标取其模式位（不存在则用 0644 兜底），
//	    写完再显式 chmod 抵御 umask 干扰。
//	D-5 **唯一临时文件名**：原实现用固定的 path+".tmp" ⇒ 两个并发写者会写同一
//	    inode、交错 rename ⇒ 目标文件可能变成对方的半截字节（YAML 损坏）。
//	    现用 os.CreateTemp 在**同目录**生成唯一名（同目录 ⇒ 同文件系统 ⇒ rename
//	    仍原子）。
//	D-11 **每条退出路径都清理临时文件**：原实现只在 rename 失败时清理，写失败
//	    （ENOSPC 等）时留下半截 plugins.yml.tmp 逐步堆积。
func SavePluginsFile(path string, f PluginsFile) error {
	b, err := yaml.Marshal(&f)
	if err != nil {
		return fmt.Errorf("plugins.yml marshal: %w", err)
	}
	// D-4：沿用目标文件的模式位（文件不存在时用 0644 兜底）。
	mode := os.FileMode(0o644)
	if fi, statErr := os.Stat(path); statErr == nil {
		mode = fi.Mode().Perm()
	}
	// D-5：同目录唯一临时名（保证 rename 原子且不与并发写者互踩）。
	dir := filepath.Dir(path)
	tmpFile, err := os.CreateTemp(dir, ".plugins.yml-*.tmp")
	if err != nil {
		return fmt.Errorf("plugins.yml create tmp: %w", err)
	}
	tmp := tmpFile.Name()
	// D-11：无论从哪条路径退出（含 panic），临时文件都不留残留。
	defer func() { _ = os.Remove(tmp) }()
	if _, err := tmpFile.Write(b); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("plugins.yml write tmp: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("plugins.yml close tmp: %w", err)
	}
	// D-4：显式 chmod，抵御 umask（os.WriteFile/CreateTemp 的 perm 只在创建时
	// 受 umask 影响，这里落到最终权限上）。
	if err := os.Chmod(tmp, mode); err != nil {
		return fmt.Errorf("plugins.yml chmod tmp: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("plugins.yml rename: %w", err)
	}
	return nil
}

// UpsertPluginConfig sets one plugin's config row in f, preserving preset and
// other rows. Rows carry explicit config keys only (Config is the operator's
// override; effective values are Defaults ⊕ preset ⊕ row at ComposeDesired).
func UpsertPluginConfig(f *PluginsFile, id string, config map[string]any) {
	for i := range f.Plugins {
		if f.Plugins[i].ID == id {
			f.Plugins[i].Config = config
			return
		}
	}
	f.Plugins = append(f.Plugins, PluginsRow{ID: id, Config: config})
}

// ResolvePluginsYMLPath mirrors reconcilePluginsFromYML's discovery: beside the
// plugins dir first, then inside it. Returns the winning path (either may not
// exist yet — creation lands on SavePluginsFile's caller).
func ResolvePluginsYMLPath(pluginsDir string) string {
	beside := DefaultPluginsYMLPath(pluginsDir)
	if _, err := os.Lstat(beside); err == nil {
		return beside
	}
	inside := filepath.Join(pluginsDir, "plugins.yml")
	if _, err := os.Lstat(inside); err == nil {
		return inside
	}
	return beside
}
