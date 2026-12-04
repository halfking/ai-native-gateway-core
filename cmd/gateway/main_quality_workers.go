// Quality metrics background workers extracted from main() as Phase 5
// micro-extraction Round 4.
//
// Both workers are pure side-effect launches: they start a long-running
// goroutine or log that the worker is disabled. Neither returns a value, so
// callers keep no handle — the workers run until process exit.
package main

import (
	"context"
	"log/slog"
	"os"
	"time"

	"github.com/kaixuan/llm-gateway-go/db"
	"github.com/kaixuan/llm-gateway-go/internal/quality"
)

// startQualityCollector starts the quality metrics collector when the DB is
// available and QUALITY_COLLECTOR_ENABLED is unset or "true".
//
// Parameters:
//   - dbConn: database connection (nil-safe; nil or disabled skips the collector)
//
// Design notes:
//   - The collector owns its own goroutine; errors are logged, not propagated.
//   - Intervals are fixed (1 minute / 1 hour) with a 30s per-run timeout.
func startQualityCollector(dbConn *db.DB) {
	if dbConn != nil && dbConn.Enabled() {
		qualityCollectorEnabled := os.Getenv("QUALITY_COLLECTOR_ENABLED")
		if qualityCollectorEnabled == "" || qualityCollectorEnabled == "true" {
			slog.Info("启动质量指标采集器")
			qualityCollector := quality.New(
				dbConn.Stdlib(),
				quality.WithMinuteInterval(1*time.Minute),
				quality.WithHourInterval(1*time.Hour),
				quality.WithTimeout(30*time.Second),
			)
			go func() {
				if err := qualityCollector.Start(context.Background()); err != nil {
					slog.Error("质量采集器退出", "error", err)
				}
			}()
		} else {
			slog.Info("质量指标采集器已禁用", "QUALITY_COLLECTOR_ENABLED", qualityCollectorEnabled)
		}
	}
}

// startProfileUpdater starts the quality profile updater when it was built and
// PROFILE_UPDATER_ENABLED is unset or "true".
//
// Parameters:
//   - profileUpdater: profile updater (nil-safe; nil skips the worker)
func startProfileUpdater(profileUpdater *quality.ProfileUpdater) {
	if profileUpdater != nil {
		profileUpdaterEnabled := os.Getenv("PROFILE_UPDATER_ENABLED")
		if profileUpdaterEnabled == "" || profileUpdaterEnabled == "true" {
			slog.Info("启动质量画像更新器")

			go func() {
				if err := profileUpdater.Start(context.Background()); err != nil {
					slog.Error("质量画像更新器退出", "error", err)
				}
			}()
		} else {
			slog.Info("质量画像更新器已禁用", "PROFILE_UPDATER_ENABLED", profileUpdaterEnabled)
		}
	}
}
