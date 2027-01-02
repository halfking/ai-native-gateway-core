package main

// casdoor_directory_sync.go —— Casdoor 目录同步 worker（体系一：Casdoor 权威 + 本地镜像）。
//
// ── 2026-12-17（Casdoor 统一决策轮）──────────────────────────────────────
//
// ★ 为什么要后台 worker：★ Casdoor 是本机认证与权限的权威源，但统计分析在本地 PG
//   （usage_facts JOIN users 是内连接）。登录路径只在**登录当下**惰性物化 users 行
//   ⇒ 没登录过的 Casdoor 用户在本机没有行 ⇒ 管理台列表与统计口径缺人。
//   ⇒ 由本 worker 周期把 Casdoor 目录（组织 / 用户）**全量、幂等**地镜像进本地表。
//
// ★ 及时：启动即跑一轮 + 每 60s 重跑（`CASDOOR_DIRECTORY_SYNC_INTERVAL` 可调，下限 10s）。
// ★ 不丢：整轮完整才做「缺席停用」；拉取/写失败记 failure 并整轮标 incomplete，
//   下一拍重来（全量幂等，无游标可丢）。
// ★ 不越权：未处于 Casdoor 模式（三个 provider 都是 native）时静默跳过。

import (
	"context"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kaixuan/llm-gateway-go/pkg/authplugin"
	casdoorprovider "github.com/kaixuan/llm-gateway-go/pkg/authplugin/casdoor"
)

const (
	defaultCasdoorDirectorySyncInterval = 60 * time.Second
	minCasdoorDirectorySyncInterval     = 10 * time.Second
	casdoorDirectorySyncTimeout         = 2 * time.Minute
)

// casdoorDirectorySyncInterval 读 `CASDOOR_DIRECTORY_SYNC_INTERVAL`（Go duration 字面量）。
// 缺失或非法 / 过小 ⇒ 回落默认 60s（并在非法时留日志）。
func casdoorDirectorySyncInterval() time.Duration {
	raw := strings.TrimSpace(os.Getenv("CASDOOR_DIRECTORY_SYNC_INTERVAL"))
	if raw == "" {
		return defaultCasdoorDirectorySyncInterval
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d < minCasdoorDirectorySyncInterval {
		slog.Warn("invalid CASDOOR_DIRECTORY_SYNC_INTERVAL; falling back to default",
			"raw", raw, "default", defaultCasdoorDirectorySyncInterval.String(),
			"min", minCasdoorDirectorySyncInterval.String())
		return defaultCasdoorDirectorySyncInterval
	}
	return d
}

// casdoorDirectorySyncEnabled 判定是否处于「Casdoor 权威」模式且连接参数齐全。
//
// ★ 口径：任一 provider 选中 casdoor 即算（与登录/用户/租户管理任一面走 Casdoor
// 时本地目录都需要完整）；三个都 native 时不同步。
func casdoorDirectorySyncEnabled(cfg *authplugin.PluginConfig) bool {
	if cfg == nil || cfg.Casdoor == nil {
		return false
	}
	c := cfg.Casdoor
	if c.Endpoint == "" || c.ClientID == "" || c.ClientSecret == "" {
		return false
	}
	return cfg.AuthProvider == "casdoor" || cfg.UserManager == "casdoor" || cfg.TenantManager == "casdoor"
}

// casdoorDirectorySyncOnce 保证全进程只起一个同步 worker：两处装配点
// （主装配块与 Phase 4 兜底块）都可能调用 startCasdoorDirectorySync。
var casdoorDirectorySyncOnce sync.Once

// startCasdoorDirectorySync 启动后台目录同步 worker（启动即跑一轮，之后按间隔重跑）。
//
// ★ 每个周期重新读 registry.Config() ⇒ plugin-config PUT 热切换 provider 或换取
//
//	新凭据后，下一拍自动跟上（无需重启）。
func startCasdoorDirectorySync(db *pgxpool.Pool, registry *authplugin.Registry) {
	if db == nil || registry == nil {
		return
	}
	casdoorDirectorySyncOnce.Do(func() {
		interval := casdoorDirectorySyncInterval()
		go func() {
			slog.Info("casdoor directory sync worker started",
				"interval", interval.String(), "timeout", casdoorDirectorySyncTimeout.String())
			runCasdoorDirectorySyncCycle(db, registry)
			ticker := time.NewTicker(interval)
			defer ticker.Stop()
			for range ticker.C {
				runCasdoorDirectorySyncCycle(db, registry)
			}
		}()
	})
}

// runCasdoorDirectorySyncCycle 跑一轮同步；未启用 Casdoor 模式时静默跳过。
func runCasdoorDirectorySyncCycle(db *pgxpool.Pool, registry *authplugin.Registry) {
	cfg := registry.Config()
	if !casdoorDirectorySyncEnabled(cfg) {
		return
	}
	source := casdoorprovider.NewDirectoryHTTPSource(cfg.Casdoor.Endpoint, cfg.Casdoor.ClientID, cfg.Casdoor.ClientSecret)
	syncer := casdoorprovider.NewDirectorySyncer(db, source)
	// 组织映射（与登录路径同一配置与判据）：启用时，同步新建的本地镜像行按规则写
	// org_id（既有行不覆盖）；未启用 ⇒ orgMapper=nil，新建行 org_id 由 1004B 触发器
	// 分配租户默认组织（默认行为不变）。
	if cfg.Casdoor.OrgMappingEnabled && cfg.Casdoor.OrgMappingSource != "" && cfg.Casdoor.OrgMappingSource != "disabled" {
		syncer.SetOrgMapper(casdoorprovider.NewOrgMapper(db, &casdoorprovider.OrgMapperConfig{
			Enabled:  true,
			Source:   casdoorprovider.OrgMappingSource(cfg.Casdoor.OrgMappingSource),
			FailOpen: cfg.Casdoor.OrgMappingFailOpen,
		}))
	}
	ctx, cancel := context.WithTimeout(context.Background(), casdoorDirectorySyncTimeout)
	defer cancel()
	rep, err := syncer.SyncOnce(ctx)
	if err != nil {
		slog.Warn("casdoor directory sync failed; will retry next cycle", "error", err)
		return
	}
	slog.Info("casdoor directory sync done",
		"orgs", rep.Organizations,
		"users_seen", rep.UsersSeen,
		"users_created", rep.UsersCreated,
		"users_updated", rep.UsersUpdated,
		"users_disabled", rep.UsersDisabled,
		"conflicts", rep.Conflicts,
		"failures", rep.Failures,
		"complete", rep.Complete,
		"duration_ms", rep.Duration.Milliseconds())
}
