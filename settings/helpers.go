package settings

import (
	"encoding/json"
	"log/slog"
)

// Helpers for reading platform-scoped settings with hot-reload support.
//
// Every Get* call goes through Global.EffectiveValue(), which reads from
// DB (settings_kv) → env → default. Because Global is backed by a live
// DB connection and the DB is updated atomically, every call sees the
// latest committed value — no caching layer to invalidate.
//
// IMPORTANT (2026-09-17 audit): these helpers are pinned by hot-reload
// tests (e.g. domains/hooks/compression session_cache_ttl_test.go) that
// mutate the backend store and expect the very next call to observe the
// new value, and tests freely swap settings.Global. Do NOT add caching
// here; use the opt-in CachedPlatformBool/String/Float family in
// ttl_cache.go at call sites whose tests permit a ≤5s reload window.
//
// Pattern (matches session_audit/config.go, outputcompliance/interceptor.go):
//
//	if settings.Global != nil {
//	    sp := settings.Global.Spec("probe.hot_retention_hours")
//	    if sp != nil {
//	        raw, _, err := settings.Global.EffectiveValue(sp.Scope, key, "")
//	        if err == nil && len(raw) > 0 {
//	            var v int
//	            if json.Unmarshal(raw, &v) == nil { ... }
//	        }
//	    }
//	}
//
// These helpers wrap that boilerplate so call sites stay short.

// GetPlatformInt reads a platform-scoped integer setting.
// Returns fallback if Global is nil, key is unknown, or value is malformed.
func GetPlatformInt(key string, fallback int) int {
	return getPlatformInt(key, fallback)
}

// GetPlatformBool reads a platform-scoped boolean setting.
func GetPlatformBool(key string, fallback bool) bool {
	return getPlatformBool(key, fallback)
}

// GetPlatformString reads a platform-scoped string setting.
func GetPlatformString(key, fallback string) string {
	return getPlatformString(key, fallback)
}

// GetPlatformFloat reads a platform-scoped float setting.
func GetPlatformFloat(key string, fallback float64) float64 {
	return getPlatformFloat(key, fallback)
}

// GetPlatformDuration reads a platform-scoped duration setting (stored as seconds).
func GetPlatformDuration(key string, fallbackSeconds int64) int64 {
	return int64(getPlatformInt(key, int(fallbackSeconds)))
}

func getPlatformInt(key string, fallback int) int {
	if Global == nil {
		return fallback
	}
	sp := Global.Spec(key)
	if sp == nil {
		return fallback
	}
	raw, _, err := Global.EffectiveValue(sp.Scope, key, "")
	if err != nil || len(raw) == 0 {
		return fallback
	}
	var v int
	if err := json.Unmarshal(raw, &v); err != nil {
		slog.Warn("settings: int unmarshal failed", "key", key, "error", err)
		return fallback
	}
	return v
}

// GetPlatformBoolWithReadStatus 读取平台级布尔开关，并**报告后端读是否失败**。
//
// 返回 (value, backendReadFailed)：
//
//   - value：开关值（读失败或读不到时返回 fallback，★ 与 getPlatformBool 同口径 ★）
//   - backendReadFailed：★ **后端（DB / env）读失败** ★ ⇒ true
//
// ★ 为什么要它（2026-12-18 审计轮 P1-2）：
//
//	EffectiveValue 原来把 DB 后端的读错误**吞掉**、静默回落到 env→default
//	⇒ ⇒ 「**读失败**」与「**读都没读**」对调用方完全不可区分 ⇒
//	⇒ 读失败时**没有任何信号** ⇒ 对财务开关尤其危险：
//	   「读到 false」会被读成「运营把它关了」，而真相是「DB 抖动读不到」。
//
//	⇒ 本函数把后端读错误**原样带出来**，让调用方能显式降级 + 计数 + 告警。
//	⇒ 行为**不改变**（value 的口径与 getPlatformBool 一致）⇒ 既有调用方零影响。
func GetPlatformBoolWithReadStatus(key string, fallback bool) (bool, bool) {
	if Global == nil {
		return fallback, false
	}
	sp := Global.Spec(key)
	if sp == nil {
		return fallback, false
	}
	res := Global.ResolveValue(sp.Scope, key, "")
	if res.Err != nil {
		return fallback, false
	}
	if res.BackendErr != nil {
		slog.Warn("settings: backend read failed, falling back to default",
			"key", key, "source", res.Source, "error", res.BackendErr)
		return fallback, true
	}
	if len(res.Value) == 0 {
		return fallback, false
	}
	var v bool
	if err := json.Unmarshal(res.Value, &v); err != nil {
		slog.Warn("settings: bool unmarshal failed", "key", key, "error", err)
		return fallback, false
	}
	return v, false
}

func getPlatformBool(key string, fallback bool) bool {
	if Global == nil {
		return fallback
	}
	sp := Global.Spec(key)
	if sp == nil {
		return fallback
	}
	raw, _, err := Global.EffectiveValue(sp.Scope, key, "")
	if err != nil || len(raw) == 0 {
		return fallback
	}
	var v bool
	if err := json.Unmarshal(raw, &v); err != nil {
		slog.Warn("settings: bool unmarshal failed", "key", key, "error", err)
		return fallback
	}
	return v
}

func getPlatformString(key, fallback string) string {
	if Global == nil {
		return fallback
	}
	sp := Global.Spec(key)
	if sp == nil {
		return fallback
	}
	raw, _, err := Global.EffectiveValue(sp.Scope, key, "")
	if err != nil || len(raw) == 0 {
		return fallback
	}
	var v string
	if err := json.Unmarshal(raw, &v); err != nil {
		slog.Warn("settings: string unmarshal failed", "key", key, "error", err)
		return fallback
	}
	return v
}

func getPlatformFloat(key string, fallback float64) float64 {
	if Global == nil {
		return fallback
	}
	sp := Global.Spec(key)
	if sp == nil {
		return fallback
	}
	raw, _, err := Global.EffectiveValue(sp.Scope, key, "")
	if err != nil || len(raw) == 0 {
		return fallback
	}
	var v float64
	if err := json.Unmarshal(raw, &v); err != nil {
		slog.Warn("settings: float unmarshal failed", "key", key, "error", err)
		return fallback
	}
	return v
}
