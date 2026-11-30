package autoupdate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Rollback 回滚器（恢复备份 + 清理）
type Rollback struct {
	binPath   string
	backupDir string
	dataDir   string
	envFile   string // 主机配置文件（回滚时还原其备份；默认 <dataDir>/.env）
	// versionFile 是版本元数据的覆盖路径（LLM_GATEWAY_VERSION_FILE）。
	//
	// ★ 2026-12-01 审计轮补（P1）：★ 回滚器此前**完全不认识**这个覆盖路径 ⇒
	// ★ 蓝绿/canary 形态下手动回滚 ⇒ 旧二进制被恢复，但 slots/<port>/version.json
	// ★ 仍是**新版本** ⇒ 网关运行时**优先读它**（cmd/gateway/version.go 的路径优先级）
	// ★ ⇒ 对外报新版本、实际跑旧二进制 ⇒ ★★ **版本身份漂移原样复现** ★★
	// ★ ⇒ ★ 这正是 L208 要消除的那个漂移（Checker 拿错误基线问远端 ⇒ 远端答
	// ★ 「已是最新」⇒ 节点停在旧二进制且不再被提醒）★★
	versionFile  string
	serviceName  string // 可选：回滚后重启的 systemd 服务名
	healthURL    string // 可选：默认 http://localhost:8781/healthz
	startWait    time.Duration
	healthClient *http.Client
}

// NewRollback 创建回滚器
func NewRollback(binPath, backupDir, dataDir string) *Rollback {
	return &Rollback{
		binPath:      binPath,
		backupDir:    backupDir,
		dataDir:      dataDir,
		envFile:      filepath.Join(dataDir, ".env"),
		healthURL:    "http://localhost:8781/healthz",
		startWait:    5 * time.Second,
		healthClient: &http.Client{Timeout: 10 * time.Second},
	}
}

// SetServiceName enables a systemctl restart of the named service after
// the rollback. Pass an empty string to skip the restart step.
// SetVersionFile 设置版本元数据的覆盖路径（LLM_GATEWAY_VERSION_FILE 的值）。
//
// ★ 与 Installer.SetVersionFile 对称：★ 安装器写它、回滚器也写它 ⇒
// ★ 二者共同保证「网关读到的版本 == 实际在跑的二进制」★
// ★ （★ 2026-12-01 审计轮补：★ 此前只有安装器写、回滚器不写 ⇒ 回滚后漂移 ★）
func (r *Rollback) SetVersionFile(path string) {
	r.versionFile = strings.TrimSpace(path)
}

func (r *Rollback) SetServiceName(name string) {
	r.serviceName = strings.TrimSpace(name)
}

// SetEnvFile 覆盖主机配置文件路径（与 Installer.SetEnvFile 对应）。
func (r *Rollback) SetEnvFile(path string) {
	if p := strings.TrimSpace(path); p != "" {
		r.envFile = p
	}
}

// SetHealthURL overrides the post-rollback health-check endpoint. The
// default targets /healthz on port 8781 to match the gateway's default
// listen address; pass the listener address your deployment exposes.
func (r *Rollback) SetHealthURL(url string) {
	if url = strings.TrimSpace(url); url != "" {
		r.healthURL = url
	}
}

// RollbackResult 回滚结果
type RollbackResult struct {
	Success      bool
	RestoredFrom string
	Version      string
	Error        string
	DurationMs   int64
}

// Rollback 回滚到上一个版本
func (r *Rollback) Rollback(ctx context.Context, targetVersion string) (*RollbackResult, error) {
	start := time.Now()
	result := &RollbackResult{
		Version: targetVersion,
	}

	// 1. 查找备份文件
	backupPath, err := r.findBackup(targetVersion)
	if err != nil {
		result.Error = fmt.Sprintf("find backup: %v", err)
		return result, err
	}
	result.RestoredFrom = backupPath

	// 2. 验证备份文件
	if err := r.verifyBackup(backupPath); err != nil {
		result.Error = fmt.Sprintf("verify backup: %v", err)
		return result, err
	}

	// 3. 恢复二进制文件
	if err := r.restoreBinary(backupPath); err != nil {
		result.Error = fmt.Sprintf("restore binary: %v", err)
		return result, err
	}

	// 3.5 还原主机配置备份（升级配置合同的回退侧：回滚到旧版本 ⇒ 配置也回到
	// 备份时的原值）。找不到配置备份时跳过——旧行为（配置未被动过）不受影响。
	if err := r.restoreEnvBackup(); err != nil {
		result.Error = fmt.Sprintf("restore env backup: %v", err)
		result.DurationMs = time.Since(start).Milliseconds()
		return result, fmt.Errorf("restore env backup after rollback: %w", err)
	}

	// 4. 更新版本元数据（version.json 真源 + VERSION 兼容文件）
	if err := r.writeRollbackVersionFiles(targetVersion); err != nil {
		result.Error = fmt.Sprintf("write version files: %v", err)
		result.DurationMs = time.Since(start).Milliseconds()
		return result, fmt.Errorf("write version files after rollback: %w", err)
	}

	// 5. 重启服务（可选 — 与 install 对称）
	if r.serviceName != "" {
		if err := r.restartService(ctx); err != nil {
			result.Error = fmt.Sprintf("rollback succeeded but service restart failed: %v", err)
			result.Success = false
			result.DurationMs = time.Since(start).Milliseconds()
			return result, fmt.Errorf("service restart failed after rollback: %w", err)
		}
	}

	// 6. 健康检查：验证回滚后的服务可用
	//
	// ★ 2026-11-30 12h 审计轮 D-10 收口：健康检查**不再绑在请求 context 上**。
	//   原实现把 c.Request().Context() 一路传下来 ⇒ 客户端在 5s startWait
	//   期间断开 ⇒ ctx 被取消 ⇒ healthCheck 返回 ctx.Err() ⇒ 回滚被判失败
	//   （HTTP 500「rollback failed」），**尽管回滚与排队重启都已成功**。
	//   此处用 context.WithoutCancel 派生一个不受客户端取消影响的 ctx
	//   （保留原有 deadline）。
	//
	// ★ D-2（移交 owner，本轮只做「不误判」这半边）：该检查与它要验证的重启
	//   仍存在时序竞态 —— restartService 立即返回（重启排到 +1s），healthCheck
	//   睡 5s 后打网关自己的 listener；而单元收到 SIGTERM 即刻关 listener
	//   （TimeoutStopSec=45s）⇒ t+5s 旧进程通常仍在排空 ⇒ 连接被拒 ⇒ 仍会
	//   误判失败。彻底修法需 owner 选定形态（等瞬态单元完成读其退出码 /
	//   把检查搬进瞬态单元 / 查新 MainPID），本轮不擅自选定。
	healthCtx := context.WithoutCancel(ctx)
	if err := r.healthCheck(healthCtx); err != nil {
		result.Error = fmt.Sprintf("rollback succeeded but health check failed: %v", err)
		result.Success = false
		result.DurationMs = time.Since(start).Milliseconds()
		return result, fmt.Errorf("health check failed after rollback: %w", err)
	}

	result.Success = true
	result.DurationMs = time.Since(start).Milliseconds()
	return result, nil
}

// findBackup 查找备份文件（最新的匹配版本）
func (r *Rollback) findBackup(version string) (string, error) {
	entries, err := os.ReadDir(r.backupDir)
	if err != nil {
		return "", fmt.Errorf("read backup dir: %w", err)
	}

	// 查找匹配版本的最新备份
	var latestBackup string
	var latestTime time.Time

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}

		// 检查文件名是否包含目标版本
		name := entry.Name()
		if !contains(name, version) {
			continue
		}

		info, err := entry.Info()
		if err != nil {
			continue
		}

		if info.ModTime().After(latestTime) {
			latestTime = info.ModTime()
			latestBackup = filepath.Join(r.backupDir, name)
		}
	}

	if latestBackup == "" {
		return "", fmt.Errorf("no backup found for version %s", version)
	}

	return latestBackup, nil
}

// verifyBackup 验证备份文件
func (r *Rollback) verifyBackup(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("stat: %w", err)
	}

	if info.Size() < 1024 {
		return fmt.Errorf("backup file too small: %d bytes", info.Size())
	}

	return nil
}

// restoreBinary 恢复二进制文件
func (r *Rollback) restoreBinary(backupPath string) error {
	// 复制备份到临时文件
	tmpPath := r.binPath + ".rollback"
	if err := r.copyFile(backupPath, tmpPath); err != nil {
		return fmt.Errorf("copy backup: %w", err)
	}

	// 设置可执行权限
	if err := os.Chmod(tmpPath, 0755); err != nil {
		return fmt.Errorf("chmod: %w", err)
	}

	// 原子替换
	if err := os.Rename(tmpPath, r.binPath); err != nil {
		return fmt.Errorf("rename: %w", err)
	}

	return nil
}

// restoreEnvBackup 把 backupDir 里最新的 env 备份（<env名>_<时间戳> 形态，
// 与二进制备份同目录同命名风格）还原到配置文件路径。二进制已回到旧版本，
// 配置若被强制更新过也必须一起回去，否则旧二进制读新配置可能起不来。
func (r *Rollback) restoreEnvBackup() error {
	envFile := r.envFile
	if strings.TrimSpace(envFile) == "" {
		return nil
	}
	entries, err := os.ReadDir(r.backupDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read backup dir: %w", err)
	}
	base := filepath.Base(envFile) + "_"
	var latest string
	var latestTime time.Time
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), base) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if info.ModTime().After(latestTime) {
			latestTime = info.ModTime()
			latest = filepath.Join(r.backupDir, entry.Name())
		}
	}
	if latest == "" {
		return nil
	}
	tmp := envFile + ".rollback"
	if err := r.copyFile(latest, tmp); err != nil {
		return fmt.Errorf("copy env backup: %w", err)
	}
	if err := os.Chmod(tmp, 0o640); err != nil {
		return fmt.Errorf("chmod env backup: %w", err)
	}
	if err := os.Rename(tmp, envFile); err != nil {
		return fmt.Errorf("replace env file: %w", err)
	}
	return nil
}

// writeRollbackVersionFiles 把版本元数据重写成 targetVersion。
//
// ★ 必须写 version.json（网关运行时的版本真源，见 cmd/gateway/version.go 与
// installer.go 步骤 5 的版本身份漂移注释）。此前手动回滚只还原 VERSION：
// 二进制回到旧版、version.json 仍报新版号 ⇒ Checker 拿错误基线去问远端 ⇒
// 「已是最新」⇒ 节点永远停在旧二进制上且再也不会被提醒。
//
// 手动回滚没有 installer 那样的旧元数据快照（备份目录只存二进制），所以按
// 现有 version.json 合成：version 与被恢复的二进制对齐，其余字段尽量保留。
func (r *Rollback) writeRollbackVersionFiles(targetVersion string) error {
	jsonPath := filepath.Join(r.dataDir, "version.json")
	info := map[string]any{
		"version":    targetVersion,
		"git_tag":    "v" + strings.TrimPrefix(targetVersion, "v"),
		"git_sha":    "unknown",
		"build_seq":  0,
		"build_date": time.Now().UTC().Format("20060102"),
		"module":     "llm-gateway-go",
	}
	if raw, err := os.ReadFile(jsonPath); err == nil {
		var existing map[string]any
		if err := json.Unmarshal(raw, &existing); err == nil {
			for key := range info {
				if key == "version" {
					continue
				}
				if v, ok := existing[key]; ok {
					info[key] = v
				}
			}
		}
	}
	encoded, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		encoded = []byte(`{"version": "` + targetVersion + `"}`)
	}
	if err := os.WriteFile(jsonPath, append(encoded, '\n'), 0644); err != nil {
		return err
	}
	versionFile := filepath.Join(r.dataDir, "VERSION")
	if err := os.WriteFile(versionFile, []byte(targetVersion+"\n"), 0644); err != nil {
		return err
	}
	// ★ 覆盖路径（LLM_GATEWAY_VERSION_FILE）必须同步写（★ 2026-12-01 审计轮补 ★）：
	// ★ 网关运行时**优先读它** ⇒ 回滚后若不写它 ⇒ 「报了新版本、跑着旧二进制」★★
	if p := strings.TrimSpace(r.versionFile); p != "" && p != jsonPath {
		if err := os.WriteFile(p, append(encoded, '\n'), 0644); err != nil {
			return err
		}
	}
	return nil
}

// copyFile 复制文件
func (r *Rollback) copyFile(src, dst string) error {
	srcFile, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = srcFile.Close() }()

	dstFile, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer func() { _ = dstFile.Close() }()

	if _, err := srcFile.WriteTo(dstFile); err != nil {
		return err
	}

	// 复制权限
	srcInfo, err := os.Stat(src)
	if err != nil {
		return err
	}
	return os.Chmod(dst, srcInfo.Mode())
}

// ListBackups 列出所有备份
func (r *Rollback) ListBackups() ([]BackupInfo, error) {
	entries, err := os.ReadDir(r.backupDir)
	if err != nil {
		return nil, err
	}

	var backups []BackupInfo
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}

		info, err := entry.Info()
		if err != nil {
			continue
		}

		backups = append(backups, BackupInfo{
			Path:    filepath.Join(r.backupDir, entry.Name()),
			Name:    entry.Name(),
			Size:    info.Size(),
			ModTime: info.ModTime(),
		})
	}

	return backups, nil
}

// BackupInfo 备份信息
type BackupInfo struct {
	Path    string
	Name    string
	Size    int64
	ModTime time.Time
}

// contains 检查字符串是否包含子串（P0 修复：使用标准库）
func contains(s, substr string) bool {
	return strings.Contains(s, substr)
}

// healthCheck 健康检查（P1 修复：回滚后验证服务可用）。
//
// The endpoint defaults to http://<gateway>/healthz — the gateway's
// configured health probe. Override via SetHealthURL when the deployment
// uses a reverse proxy or a different listen address.
func (r *Rollback) healthCheck(ctx context.Context) error {
	healthURL := r.healthURL
	if healthURL == "" {
		healthURL = "http://localhost:8781/healthz"
	}

	// 给服务启动时间（默认 5 秒，可被 startWait 覆盖）
	if r.startWait > 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(r.startWait):
		}
	}

	req, err := http.NewRequestWithContext(ctx, "GET", healthURL, nil)
	if err != nil {
		return fmt.Errorf("create health check request: %w", err)
	}

	client := r.healthClient
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("health check request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("health check returned status %d", resp.StatusCode)
	}

	return nil
}

// restartService restarts the configured systemd unit (if any).
//
// ★ 与 installer.restartService 同款自重启语义（2026-11-30）：进程内调
// `systemctl restart <自身unit>` 必被 systemd SIGTERM（整个 cgroup 一起杀），
// 命令以 signal: terminated 失败 ⇒ 回滚收尾永远报 restart failed。改用
// systemd-run 瞬态单元延迟 1 秒重启（独立 cgroup 排队），命令即刻成功返回。
// 无 systemd-run 时退回直连 + is-active 验证（外部重启场景不受影响）。
func (r *Rollback) restartService(ctx context.Context) error {
	if r.serviceName == "" {
		return errors.New("service name not configured")
	}
	// ★ 2026-11-30 12h 审计轮 D-3 收口：与 installer 同款的前置单元存在性校验。
	if err := r.verifyServiceUnitExists(ctx, r.serviceName); err != nil {
		return err
	}
	// ★ D-15：--collect 让失败后跑完的瞬态单元被卸载（不堆 failed run-*.service）。
	runCmd := exec.CommandContext(ctx, "systemd-run", "--on-active=1", "--quiet", "--collect",
		"systemctl", "restart", r.serviceName)
	output, err := runCmd.CombinedOutput()
	if err != nil {
		// ★ D-8：补日志（安装侧同款分支有 slog.Warn，回滚侧此前**无任何日志**
		//   ⇒ 运维只拿到裸错误串，不知道延迟路径已被放弃、退回了自杀路径）。
		// ★ D-7：回退触发收窄为「systemd-run 不存在」；其它失败是真故障，
		//   不得静默退回 `systemctl restart <自身unit>`（必被 SIGTERM 整个 cgroup）。
		if !errors.Is(err, exec.ErrNotFound) {
			return fmt.Errorf("systemd-run deferred restart failed for %s: %w, output: %s",
				r.serviceName, err, string(output))
		}
		slog.Warn("rollback: systemd-run not available, falling back to direct restart",
			"service", r.serviceName, "err", err, "output", string(output))
		cmd := exec.CommandContext(ctx, "systemctl", "restart", r.serviceName)
		output, err = cmd.CombinedOutput()
		if err != nil {
			return fmt.Errorf("systemctl restart %s failed: %w, output: %s", r.serviceName, err, string(output))
		}
		time.Sleep(3 * time.Second)
		statusCmd := exec.CommandContext(ctx, "systemctl", "is-active", r.serviceName)
		statusOutput, err := statusCmd.CombinedOutput()
		if err != nil || string(statusOutput) != "active\n" {
			return fmt.Errorf("service %s not active after restart: %s", r.serviceName, string(statusOutput))
		}
	}
	return nil
}

// verifyServiceUnitExists 前置校验 systemd 单元已装载（D-3，与 installer 同款）。
//
// ★ 用 `systemctl show -p LoadState`（不是 is-active）：is-active 问的是
//
//	「当前是否运行」，而待重启的单元此刻本就可能 inactive ⇒ 不能用它判存在性。
func (r *Rollback) verifyServiceUnitExists(ctx context.Context, serviceName string) error {
	cmd := exec.CommandContext(ctx, "systemctl", "show", "-p", "LoadState", "--value", serviceName)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("cannot verify systemd unit %s: %w, output: %s",
			serviceName, err, string(output))
	}
	state := strings.TrimSpace(string(output))
	if state != "loaded" {
		return fmt.Errorf("systemd unit %s is not loaded (LoadState=%q) — refusing to report a restart that cannot happen",
			serviceName, state)
	}
	return nil
}
