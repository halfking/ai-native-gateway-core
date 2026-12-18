// Package admin — log_management.go
//
// 2026-07-02: 日志文件统一管理端点。
//
// 让运维在"数据生命周期 → 日志管理"页面中：
//   - 查看/修改日志轮转配置（max_size_mb / max_backups / max_age_days / compress）
//     修改后通过 logging.Reconfigure() 热加载，即时生效（路径除外）
//   - 查看日志目录占用（文件数、总大小、磁盘占比）
//   - 列出所有日志文件（当前 + 轮转备份 + 归档）
//   - 分层保留：归档（超 N 天打包移到 archive/）→ 删除（超 M 天的归档）
//
// 端点：
//   GET  /api/admin/logs/config          读取轮转配置 + 生效状态
//   PUT  /api/admin/logs/config          更新轮转配置（热加载）
//   GET  /api/admin/logs/files           列出日志文件
//   GET  /api/admin/logs/stats           日志目录占用统计
//   POST /api/admin/logs/archive         归档超期日志（preview/execute）
//   POST /api/admin/logs/cleanup         删除超期日志（preview/execute）
//   GET  /api/admin/logs/archive/list    列出已归档文件

package admin

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/kaixuan/llm-gateway-go/internal/logging"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"github.com/kaixuan/llm-gateway-go/settings"
)

// LogConfigResponse 日志轮转配置 + 生效状态
type LogConfigResponse struct {
	// 轮转参数
	MaxSizeMB   int  `json:"max_size_mb"`
	MaxBackups  int  `json:"max_backups"`
	MaxAgeDays  int  `json:"max_age_days"`
	Compress    bool `json:"compress"`
	ArchiveDays int  `json:"archive_days"` // 归档天数
	DeleteDays  int  `json:"delete_days"`  // 删除天数

	// 文件日志控制
	FilePath         string `json:"file_path"`          // DB/环境变量 解析后的实际生效路径
	FilePathOverride string `json:"file_path_override"` // DB 覆盖值（空=未设置）
	FilePathEnv      string `json:"file_path_env"`      // 环境变量 LLM_GATEWAY_LOG_FILE
	Enabled          bool   `json:"enabled"`            // 文件日志是否启用
	EnabledSource    string `json:"enabled_source"`     // "db" | "env" | "default"

	// 运行时状态
	LogFile       string `json:"log_file"`       // 当前日志文件路径
	LogDir        string `json:"log_dir"`        // 日志目录
	HotReloadable bool   `json:"hot_reloadable"` // 配置是否热加载生效
	ConfigSource  string `json:"config_source"`  // "db" | "env" | "default"
}

// LogStatsResponse 日志目录占用统计
type LogStatsResponse struct {
	LogDir         string     `json:"log_dir"`
	Exists         bool       `json:"exists"`
	TotalFiles     int        `json:"total_files"`
	TotalSizeBytes int64      `json:"total_size_bytes"`
	TotalSizeHuman string     `json:"total_size_human"`
	ArchiveFiles   int        `json:"archive_files"` // archive/ 子目录文件数
	ArchiveSize    int64      `json:"archive_size"`  // archive/ 大小
	OldestMtime    *time.Time `json:"oldest_mtime"`
	NewestMtime    *time.Time `json:"newest_mtime"`
	DiskUsagePct   float64    `json:"disk_usage_pct"` // 日志占所在磁盘的%
}

// LogFilesListResponse 日志文件列表
type LogFilesListResponse struct {
	Files []LogFileInfoExt `json:"files"`
	Total int              `json:"total"`
	Dir   string           `json:"dir"`
}

// LogFileInfoExt 扩展 logging.LogFileInfo，增加人类可读字段
type LogFileInfoExt struct {
	logging.LogFileInfo
	SizeHuman string `json:"size_human"`
}

// LogArchiveRequest 归档请求
type LogArchiveRequest struct {
	OlderThanDays int  `json:"older_than_days"` // 归档 N 天前的文件
	DryRun        bool `json:"dry_run"`         // 预览模式
}

// LogCleanupRequest 删除请求
type LogCleanupRequest struct {
	OlderThanDays int    `json:"older_than_days"` // 删除 N 天前的文件
	DryRun        bool   `json:"dry_run"`
	Scope         string `json:"scope"` // "all" | "archives" | "backups"
}

// LogOpResponse 归档/删除操作结果
type LogOpResponse struct {
	DryRun          bool     `json:"dry_run"`
	FilesAffected   int      `json:"files_affected"`
	BytesFreed      int64    `json:"bytes_freed"`
	BytesFreedHuman string   `json:"bytes_freed_human"`
	AffectedPaths   []string `json:"affected_paths,omitempty"`
	ArchiveFile     string   `json:"archive_file,omitempty"` // 归档产生的 tar.gz
	Error           string   `json:"error,omitempty"`
}

// ── 配置 ──────────────────────────────────────────────────────────

// handleLogConfig GET/PUT /api/admin/logs/config
func (h *Handler) handleLogConfig(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		h.logConfigGet(w, r)
	case http.MethodPut:
		h.logConfigPut(w, r)
	default:
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
	}
}

func (h *Handler) logConfigGet(w http.ResponseWriter, r *http.Request) {
	cur := logging.ActiveConfig()
	resp := LogConfigResponse{
		MaxSizeMB:     cur.MaxSizeMB,
		MaxBackups:    cur.MaxBackups,
		MaxAgeDays:    cur.MaxAgeDays,
		Compress:      cur.Compress,
		LogFile:       cur.File,
		FilePath:      cur.File,
		FilePathEnv:   os.Getenv("LLM_GATEWAY_LOG_FILE"),
		Enabled:       cur.File != "",
		EnabledSource: "env",
		HotReloadable: cur.File != "",
		ConfigSource:  "default",
		ArchiveDays:   7,
		DeleteDays:    30,
	}
	if cur.File != "" {
		resp.LogDir = filepath.Dir(cur.File)
	}

	// 读 settings 覆盖值（轮转参数）
	if v, src := readIntSetting("log.max_size_mb"); src != "" && v > 0 {
		resp.MaxSizeMB = v
		resp.ConfigSource = src
	}
	if v, _ := readIntSetting("log.max_backups"); v >= 0 {
		resp.MaxBackups = v
	}
	if v, _ := readIntSetting("log.max_age_days"); v >= 0 {
		resp.MaxAgeDays = v
	}
	if b, _ := readBoolSetting("log.compress"); b {
		resp.Compress = true
	} else if _, src := readBoolSetting("log.compress"); src == "db" {
		resp.Compress = false
	}
	if v, _ := readIntSetting("log.archive_days"); v > 0 {
		resp.ArchiveDays = v
	}
	if v, _ := readIntSetting("log.delete_days"); v > 0 {
		resp.DeleteDays = v
	}

	// 文件日志路径与启用：DB 覆盖 > env
	override := readStringSetting("log.file_path")
	resp.FilePathOverride = override
	if override != "" {
		resp.FilePath = override
	}
	if b, src := readBoolSetting("log.enabled"); src == "db" {
		resp.Enabled = b
		resp.EnabledSource = src
	}

	respPkg.WriteJSON(w, http.StatusOK, resp)
}

func (h *Handler) logConfigPut(w http.ResponseWriter, r *http.Request) {
	store, ok := h.dbSettingsStore()
	if !ok {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "settings store unavailable", nil)
		return
	}

	var req struct {
		MaxSizeMB   *int    `json:"max_size_mb,omitempty"`
		MaxBackups  *int    `json:"max_backups,omitempty"`
		MaxAgeDays  *int    `json:"max_age_days,omitempty"`
		Compress    *bool   `json:"compress,omitempty"`
		ArchiveDays *int    `json:"archive_days,omitempty"`
		DeleteDays  *int    `json:"archive_delete_days,omitempty"`
		FilePath    *string `json:"file_path,omitempty"` // 设置后启用文件日志；空串=清空 DB 覆盖
		Enabled     *bool   `json:"enabled,omitempty"`   // 显式启用/禁用
	}
	if err := readJSONRequired(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid JSON: "+err.Error(), nil)
		return
	}

	user, role, _ := authIdentity(r)
	setInt := func(key string, v *int, min, max int) {
		if v == nil {
			return
		}
		if *v < min || *v > max {
			return
		}
		if _, err := store.Set(settings.ScopePlatform, key, *v); err == nil {
			auditSettingChange(user, role, key, fmt.Sprintf("%d", *v))
		}
	}
	setInt("log.max_size_mb", req.MaxSizeMB, 1, 1000)
	setInt("log.max_backups", req.MaxBackups, 0, 100)
	setInt("log.max_age_days", req.MaxAgeDays, 0, 365)
	setInt("log.archive_days", req.ArchiveDays, 1, 365)
	setInt("log.delete_days", req.DeleteDays, 7, 3650)

	if req.Compress != nil {
		if _, err := store.Set(settings.ScopePlatform, "log.compress", *req.Compress); err == nil {
			auditSettingChange(user, role, "log.compress", fmt.Sprintf("%v", *req.Compress))
		}
	}
	if req.FilePath != nil {
		if _, err := store.Set(settings.ScopePlatform, "log.file_path", *req.FilePath); err == nil {
			auditSettingChange(user, role, "log.file_path", *req.FilePath)
		}
	}
	if req.Enabled != nil {
		if _, err := store.Set(settings.ScopePlatform, "log.enabled", *req.Enabled); err == nil {
			auditSettingChange(user, role, "log.enabled", fmt.Sprintf("%v", *req.Enabled))
		}
	}

	// 决定是否需要 ReInit 重建 logger
	needReInit := req.FilePath != nil || req.Enabled != nil

	// 通用：组装最新 newCfg（轮转参数）
	newCfg := logging.ActiveConfig()
	if v, _ := readIntSetting("log.max_size_mb"); v > 0 {
		newCfg.MaxSizeMB = v
	}
	if v, _ := readIntSetting("log.max_backups"); v >= 0 {
		newCfg.MaxBackups = v
	}
	if v, _ := readIntSetting("log.max_age_days"); v >= 0 {
		newCfg.MaxAgeDays = v
	}
	if b, _ := readBoolSetting("log.compress"); b {
		newCfg.Compress = true
	} else if _, src := readBoolSetting("log.compress"); src == "db" {
		newCfg.Compress = false
	}

	if needReInit {
		// 重新计算有效 File：
		//   enabled=false (DB) → 关闭
		//   enabled=true (DB) + file_path 覆盖 → 用覆盖
		//   enabled=true (DB) + file_path 空 → 用 env
		//   enabled 未设置 → 用 env（保持兼容）
		enabledDB, enabledSrc := readBoolSetting("log.enabled")
		if enabledDB == false && enabledSrc == "db" {
			newCfg.File = ""
		} else if override := readStringSetting("log.file_path"); override != "" {
			newCfg.File = override
		} else {
			newCfg.File = os.Getenv("LLM_GATEWAY_LOG_FILE")
		}
		if err := logging.ReInit(newCfg); err != nil {
			slog.Warn("logs: ReInit failed", "error", err, "file", newCfg.File)
		}
	} else {
		// 仅轮转参数：热加载现有 logger
		if err := logging.Reconfigure(newCfg); err != nil {
			slog.Warn("logs: reconfigure failed", "error", err)
		}
	}

	// 配置变更可能改变日志目录：文件列表/统计缓存立即失效。
	h.responseReadCache().deletePrefix("log-admin|")
	// 返回更新后配置
	h.logConfigGet(w, r)
}

// ── 文件列表与统计 ────────────────────────────────────────────────

// handleLogFiles GET /api/admin/logs/files
func (h *Handler) handleLogFiles(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	// 15s 结果缓存：目录枚举与文件元数据在短窗口内复用（归档/清理/配置写后失效）。
	resp, err := computeCached(r.Context(), h.responseReadCache(), "log-admin|files", 15*time.Second, func(_ context.Context) (LogFilesListResponse, error) {
		files, err := logging.ListFiles()
		if err != nil {
			return LogFilesListResponse{}, err
		}
		out := make([]LogFileInfoExt, 0, len(files))
		for _, f := range files {
			out = append(out, LogFileInfoExt{LogFileInfo: f, SizeHuman: humanBytes(f.SizeBytes)})
		}
		dir := ""
		if cur := logging.ActiveConfig(); cur.File != "" {
			dir = filepath.Dir(cur.File)
		}
		return LogFilesListResponse{Files: out, Total: len(out), Dir: dir}, nil
	})
	if err != nil {
		writeInternalErr(w, "list log files", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, resp)
}

// handleLogStats GET /api/admin/logs/stats
func (h *Handler) handleLogStats(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	cur := logging.ActiveConfig()
	resp := LogStatsResponse{}
	if cur.File == "" {
		respPkg.WriteJSON(w, http.StatusOK, resp)
		return
	}
	dir := filepath.Dir(cur.File)
	// 15s 结果缓存：filepath.Walk + diskUsageAt 是本地磁盘 IO，短窗口内复用。
	cacheKey := "log-admin|stats|" + dir
	resp, err := computeCached(r.Context(), h.responseReadCache(), cacheKey, 15*time.Second, func(_ context.Context) (LogStatsResponse, error) {
		out := LogStatsResponse{LogDir: dir, Exists: dirExists(dir)}
		if !out.Exists {
			return out, nil
		}
		// 主目录统计（排除 archive/）
		var oldest, newest *time.Time
		_ = filepath.Walk(dir, func(p string, fi os.FileInfo, err error) error {
			if err != nil {
				return nil
			}
			if fi.IsDir() {
				// session-archive 是会话归档的独立存储（生产可达上万子目录），
				// 不属于活跃日志主目录；不进入子树，避免统计接口在慢盘/高负载下
				// 被 filepath.Walk 拖到分钟级超时。
				if p != dir && fi.Name() == "session-archive" {
					return filepath.SkipDir
				}
				return nil
			}
			// 跳过 archive 子目录
			if strings.Contains(p, string(filepath.Separator)+"archive"+string(filepath.Separator)) ||
				filepath.Base(filepath.Dir(p)) == "archive" {
				out.ArchiveFiles++
				out.ArchiveSize += fi.Size()
				return nil
			}
			out.TotalFiles++
			out.TotalSizeBytes += fi.Size()
			mt := fi.ModTime()
			if oldest == nil || mt.Before(*oldest) {
				oldest = &mt
			}
			if newest == nil || mt.After(*newest) {
				newest = &mt
			}
			return nil
		})
		out.TotalSizeHuman = humanBytes(out.TotalSizeBytes)
		out.OldestMtime = oldest
		out.NewestMtime = newest

		// 磁盘占比
		if pct, _, _, _, err := diskUsageAt(dir); err == nil {
			out.DiskUsagePct = pct
		}
		return out, nil
	})
	if err != nil {
		writeInternalErr(w, "log stats", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, resp)
}

// ── 归档与删除 ────────────────────────────────────────────────────

// handleLogArchive POST /api/admin/logs/archive
// 分层保留 - 温层：把超 N 天的日志打包移到 archive/ 子目录
func (h *Handler) handleLogArchive(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	var req LogArchiveRequest
	if err := readJSONRequired(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid JSON: "+err.Error(), nil)
		return
	}
	if req.OlderThanDays <= 0 {
		req.OlderThanDays = 7
	}

	cur := logging.ActiveConfig()
	if cur.File == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "file logging is not enabled", nil)
		return
	}
	dir := filepath.Dir(cur.File)
	currentName := filepath.Base(cur.File)
	cutoff := time.Now().AddDate(0, 0, -req.OlderThanDays)

	// 收集待归档文件（排除当前文件和已有归档）
	type candidate struct {
		path string
		info os.FileInfo
	}
	var candidates []candidate
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if name == currentName {
			continue // 不归档当前活动日志
		}
		if !strings.HasSuffix(name, ".log") && !strings.HasSuffix(name, ".log.gz") && !strings.HasSuffix(name, ".gz") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if info.ModTime().Before(cutoff) {
			candidates = append(candidates, candidate{path: filepath.Join(dir, name), info: info})
		}
	}

	resp := LogOpResponse{DryRun: req.DryRun}
	for _, c := range candidates {
		resp.FilesAffected++
		resp.BytesFreed += c.info.Size()
		if req.DryRun {
			resp.AffectedPaths = append(resp.AffectedPaths, c.path)
		}
	}
	resp.BytesFreedHuman = humanBytes(resp.BytesFreed)

	if !req.DryRun && len(candidates) > 0 {
		// 创建 archive 子目录
		archiveDir := filepath.Join(dir, "archive")
		if err := os.MkdirAll(archiveDir, 0o755); err != nil {
			resp.Error = "create archive dir: " + err.Error()
			respPkg.WriteJSON(w, http.StatusOK, resp)
			return
		}
		// 打包为 tar.gz
		archiveName := fmt.Sprintf("logs-%s.tar.gz", time.Now().Format("20060102-150405"))
		archivePath := filepath.Join(archiveDir, archiveName)
		paths := make([]string, len(candidates))
		for i, c := range candidates {
			paths[i] = c.path
		}
		if err := createTarGzFromPaths(archivePath, paths); err != nil {
			resp.Error = "create archive: " + err.Error()
			respPkg.WriteJSON(w, http.StatusOK, resp)
			return
		}
		// 删除原文件
		for _, c := range candidates {
			_ = os.Remove(c.path)
		}
		resp.ArchiveFile = archivePath
		h.responseReadCache().deletePrefix("log-admin|")
		slog.Info("logs: archived",
			"files", len(candidates), "archive", archivePath,
			"bytes", resp.BytesFreed)
	}

	respPkg.WriteJSON(w, http.StatusOK, resp)
}

// handleLogCleanup POST /api/admin/logs/cleanup
// 分层保留 - 冷层：删除超 N 天的文件
func (h *Handler) handleLogCleanup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	var req LogCleanupRequest
	if err := readJSONRequired(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid JSON: "+err.Error(), nil)
		return
	}
	if req.OlderThanDays <= 0 {
		req.OlderThanDays = 30
	}
	if req.Scope == "" {
		req.Scope = "all"
	}

	cur := logging.ActiveConfig()
	if cur.File == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "file logging is not enabled", nil)
		return
	}
	dir := filepath.Dir(cur.File)
	currentName := filepath.Base(cur.File)
	cutoff := time.Now().AddDate(0, 0, -req.OlderThanDays)

	resp := LogOpResponse{DryRun: req.DryRun}

	// 收集待删除文件
	type candidate struct {
		path string
		info os.FileInfo
	}
	var candidates []candidate

	if req.Scope == "all" || req.Scope == "backups" {
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			name := e.Name()
			if name == currentName {
				continue // 永不删除当前活动日志
			}
			info, err := e.Info()
			if err != nil {
				continue
			}
			if info.ModTime().Before(cutoff) {
				candidates = append(candidates, candidate{path: filepath.Join(dir, name), info: info})
			}
		}
	}

	if req.Scope == "all" || req.Scope == "archives" {
		archiveDir := filepath.Join(dir, "archive")
		if entries, err := os.ReadDir(archiveDir); err == nil {
			for _, e := range entries {
				if e.IsDir() {
					continue
				}
				info, err := e.Info()
				if err != nil {
					continue
				}
				if info.ModTime().Before(cutoff) {
					candidates = append(candidates, candidate{path: filepath.Join(archiveDir, e.Name()), info: info})
				}
			}
		}
	}

	for _, c := range candidates {
		resp.FilesAffected++
		resp.BytesFreed += c.info.Size()
		if req.DryRun {
			resp.AffectedPaths = append(resp.AffectedPaths, c.path)
		}
	}
	resp.BytesFreedHuman = humanBytes(resp.BytesFreed)

	if !req.DryRun {
		for _, c := range candidates {
			_ = os.Remove(c.path)
		}
		h.responseReadCache().deletePrefix("log-admin|")
		slog.Info("logs: cleanup executed",
			"files", len(candidates), "bytes", resp.BytesFreed, "scope", req.Scope)
	}

	respPkg.WriteJSON(w, http.StatusOK, resp)
}

// handleLogArchiveList GET /api/admin/logs/archive/list
func (h *Handler) handleLogArchiveList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	cur := logging.ActiveConfig()
	if cur.File == "" {
		respPkg.WriteJSON(w, http.StatusOK, map[string]any{"archives": []any{}, "total": 0})
		return
	}
	archiveDir := filepath.Join(filepath.Dir(cur.File), "archive")
	entries, err := os.ReadDir(archiveDir)
	if err != nil {
		respPkg.WriteJSON(w, http.StatusOK, map[string]any{"archives": []any{}, "total": 0, "dir": archiveDir, "exists": false})
		return
	}

	type archiveItem struct {
		Name      string    `json:"name"`
		SizeBytes int64     `json:"size_bytes"`
		SizeHuman string    `json:"size_human"`
		ModTime   time.Time `json:"mod_time"`
	}
	items := make([]archiveItem, 0)
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		items = append(items, archiveItem{
			Name:      e.Name(),
			SizeBytes: info.Size(),
			SizeHuman: humanBytes(info.Size()),
			ModTime:   info.ModTime(),
		})
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].ModTime.After(items[j].ModTime)
	})
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"archives": items,
		"total":    len(items),
		"dir":      archiveDir,
		"exists":   true,
	})
}

// ── helpers ───────────────────────────────────────────────────────

// dirExists 检查目录是否存在
func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// createTarGzFromPaths 把多个文件路径打包成一个 tar.gz
func createTarGzFromPaths(dest string, paths []string) error {
	f, err := os.Create(dest)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	gw := gzip.NewWriter(f)
	defer func() { _ = gw.Close() }()
	tw := tar.NewWriter(gw)
	defer func() { _ = tw.Close() }()

	for _, path := range paths {
		// 路径清洗：防止路径遍历攻击
		cleanPath := filepath.Clean(path)
		if strings.Contains(cleanPath, "..") {
			continue // 跳过包含 .. 的路径
		}

		fi, err := os.Stat(cleanPath)
		if err != nil {
			continue
		}
		hdr, err := tar.FileInfoHeader(fi, "")
		if err != nil {
			continue
		}
		// 使用清洗后的基础名称
		hdr.Name = filepath.Base(cleanPath)
		if err := tw.WriteHeader(hdr); err != nil {
			continue
		}
		src, err := os.Open(cleanPath)
		if err != nil {
			continue
		}
		_, copyErr := io.Copy(tw, src)
		closeErr := src.Close()
		if copyErr != nil || closeErr != nil {
			continue
		}
	}
	return nil
}
