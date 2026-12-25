package sessionv2mirror

import (
	"context"
	"sync"
	"sync/atomic"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/kaixuan/llm-gateway-go/domains/hooks/observability/telemetry"
	"github.com/kaixuan/llm-gateway-go/domains/session/v2"
	"github.com/kaixuan/llm-gateway-go/settings"
)

// mirrorBacklogCap is the bounded capacity of the in-process backlog.
// Spec §12 GAP 2: Session V2 mirror failures had no replay queue, so a
// sustained V2 outage during the cutover window silently dropped rows
// with only a slog.Warn + monotonic counter to surface it. The backlog
// keeps the last mirrorBacklogCap failed entries in-process so an
// operator (or a future background replayer) can drain them. It is NOT
// persisted to disk — dbdegradation.RingBuffer already covers the WAL
// fallback path; this backlog is the observability/replay surface for
// the session-v2 mirror specifically.
const mirrorBacklogCap = 10000

// V2Writer is the minimal write surface PersistHook depends on.
// *v2.SessionWriterV2 satisfies it; declaring it as an interface lets
// unit tests inject a failing writer without constructing a real
// SessionWriterV2 (whose Write needs live DB sub-writers).
type V2Writer interface {
	Write(ctx context.Context, req *v2.ProcessedRequest) error
}

// BacklogItem is one failed mirror entry held in the backlog. It
// captures the request id + the converted ProcessedRequest so a future
// replayer can retry without re-parsing the telemetry entry.
type BacklogItem struct {
	RequestID string
	Req       *v2.ProcessedRequest
	// Entry is retained for diagnostics (the raw telemetry row); not
	// required for replay but useful for forensics when draining.
	Entry *telemetry.RequestLogEntry
}

// sessionV2MirrorBacklogPending is the Prometheus gauge exposing the
// current backlog depth. A rate-of-change alert on this metric (or a
// static threshold) tells operators the V2 mirror is losing rows
// faster than it can be drained — the exact "data drift during
// cutover" failure mode spec §12 GAP 2 calls out.
var sessionV2MirrorBacklogPending = promauto.NewGauge(prometheus.GaugeOpts{
	Name: "session_v2_mirror_backlog_pending",
	Help: "Number of failed Session V2 shadow-write entries currently held in the in-process backlog (bounded by session_v2_mirror_backlog_capacity). Non-zero during a V2 mirror outage; drain via DrainBacklog or a future background replayer (spec §12 GAP 2).",
})

var (
	backlogMu sync.Mutex
	backlog   []BacklogItem
)

// sessionV2MirrorBacklogRequeued counts entries the drainer successfully moved
// from the in-process backlog into the durable session_mirror_outbox. Before
// 2026-12-25 the backlog had no production drainer: every entry that failed
// outbox registration (the 500ms INSERT under DB contention) stayed in memory
// until the process restarted and was then lost forever. That is the exact
// "billed but no request log" hole (missing_request_log=258 in the 12-24
// full run, 33 in the 12-22 run).
var sessionV2MirrorBacklogRequeued = promauto.NewCounter(prometheus.CounterOpts{
	Name: "session_v2_mirror_backlog_requeued_total",
	Help: "In-process session V2 mirror backlog entries successfully re-registered into session_mirror_outbox by the background drainer.",
})

// backlogDrainBatch bounds one drain pass so a large backlog does not hold the
// DB pool for an unbounded time. Called once per MirrorOutboxReaper tick
// (default every 30s), so 200/tick drains the 10k cap in ~25 minutes.
const backlogDrainBatch = 200

// shadowWriteEnabledFn is the feature-flag seam the hook consults.
// It is stored in an atomic.Value so concurrent hook invocations (the
// telemetry onPersisted path runs under load) and a test override never
// race on the function pointer. Defaulting to the settings-backed
// reader keeps production behaviour unchanged; tests override it via
// setShadowWriteEnabledForTest because settings.Global is nil in the
// unit-test binary (the reader returns false and short-circuits the
// hook before the write — and therefore the backlog — is reached).
type shadowEnabledFn func() bool

var shadowWriteEnabledPtr atomic.Value // holds shadowEnabledFn

func init() {
	shadowWriteEnabledPtr.Store(shadowEnabledFn(func() bool {
		return settings.GetPlatformBool("sessions_v2.enabled", false) &&
			settings.GetPlatformBool("sessions_v2.shadow_write", false)
	}))
}

// shadowWriteEnabled reads the current seam under the atomic load.
func shadowWriteEnabled() bool {
	fn := shadowWriteEnabledPtr.Load().(shadowEnabledFn)
	return fn()
}

// setShadowWriteEnabledForTest replaces the seam. Test-only; production
// never overrides (the settings-backed default reads the live
// settings_kv value on every call, so hot-reload is preserved).
func setShadowWriteEnabledForTest(fn shadowEnabledFn) {
	if fn == nil {
		fn = func() bool { return false }
	}
	shadowWriteEnabledPtr.Store(fn)
}

// appendBacklog adds one failed entry, evicting the oldest (FIFO) when
// the backlog is at capacity. pending must never exceed cap. The gauge
// is updated under the same lock so a scrape never observes a torn
// (stale) depth.
func appendBacklog(item BacklogItem) {
	backlogMu.Lock()
	defer backlogMu.Unlock()
	if len(backlog) >= mirrorBacklogCap {
		// Drop the oldest entry to make room. This is intentional: the
		// backlog is a bounded observability/replay buffer, not an
		// unbounded queue; under a sustained outage the oldest entries
		// are the least actionable and the monotonic
		// llm_gateway_shadow_write_failed_total counter already recorded
		// every drop.
		backlog = backlog[1:]
	}
	backlog = append(backlog, item)
	sessionV2MirrorBacklogPending.Set(float64(len(backlog)))
}

// BacklogStats returns the current backlog depth and the fixed
// capacity. Both are read under the backlog lock so the pair is
// consistent. Used by /debug endpoints and tests.
func BacklogStats() (pending, capacity int) {
	backlogMu.Lock()
	defer backlogMu.Unlock()
	return len(backlog), mirrorBacklogCap
}

// DrainBacklog removes and returns up to max entries (oldest first),
// preserving FIFO order. max <= 0 drains nothing. The gauge is
// refreshed after the drain.
func DrainBacklog(max int) []BacklogItem {
	if max <= 0 {
		return nil
	}
	backlogMu.Lock()
	defer backlogMu.Unlock()
	n := len(backlog)
	if n == 0 {
		return nil
	}
	if max > n {
		max = n
	}
	out := make([]BacklogItem, max)
	copy(out, backlog[:max])
	backlog = backlog[max:]
	sessionV2MirrorBacklogPending.Set(float64(len(backlog)))
	return out
}

// resetBacklogForTest clears the backlog and zeroes the gauge. Test-only.
func resetBacklogForTest() {
	backlogMu.Lock()
	defer backlogMu.Unlock()
	backlog = nil
	sessionV2MirrorBacklogPending.Set(0)
}

// requeueBacklogFront puts items back at the head of the backlog (FIFO order
// preserved relative to the existing tail). Used when the durable outbox is
// still unavailable: dropping them would recreate the permanent-loss hole.
//
// ★ 2026-12-25（12h 审计轮 FIX-3）★：**超 cap 时不再丢弃待救条目**。
//
//	修复前：回队条目放在**队首**（最旧），超 cap 时按「保留最新」裁剪
//	（`combined[len(combined)-mirrorBacklogCap:]`）⇒ **恰好把队首的待救条目
//	全部裁掉** ⇒ 实测「失败条目当场丢失、无计数、无日志」。
//	而触发条件正是 drainer 的目标场景（backlog 满 ＋ outbox INSERT 持续超时）
//	⇒ 相对修复前（条目留在内存等人工 drain）属**净退化**。
//
//	修法：**回队条目永远优先保留**。超 cap 时裁掉的是**队尾**（较新的、
//	尚未尝试过的条目）⇒ 待救条目不丢 ⇒ 语义回到「不丢」。
//
//	★ 与 `appendBacklog` 的「丢最旧」策略**刻意不同**：那里丢的是
//	  「最旧且最不可能被处理」的新条目；这里的队首是**刚失败、正要重试**的
//	  条目 ⇒ 丢队尾才是保住语义的那一侧。
func requeueBacklogFront(items []BacklogItem) {
	if len(items) == 0 {
		return
	}
	backlogMu.Lock()
	defer backlogMu.Unlock()
	combined := make([]BacklogItem, 0, len(items)+len(backlog))
	combined = append(combined, items...)
	combined = append(combined, backlog...)
	if len(combined) > mirrorBacklogCap {
		// Keep the head (the entries we are trying to rescue), drop the tail.
		combined = combined[:mirrorBacklogCap]
	}
	backlog = combined
	sessionV2MirrorBacklogPending.Set(float64(len(backlog)))
}

// drainBacklogWith pops up to max entries and hands each to enqueue. A false
// return means the durable surface is unavailable right now: the failing entry
// and everything behind it go back to the head of the backlog and the pass
// stops (no spin, no loss). Returns how many entries were moved.
func drainBacklogWith(enqueue func(BacklogItem) bool, max int) int {
	if enqueue == nil || max <= 0 {
		return 0
	}
	items := DrainBacklog(max)
	if len(items) == 0 {
		return 0
	}
	moved := 0
	for i, item := range items {
		if enqueue(item) {
			moved++
			continue
		}
		requeueBacklogFront(items[i:])
		break
	}
	if moved > 0 {
		sessionV2MirrorBacklogRequeued.Add(float64(moved))
	}
	return moved
}

// drainBacklogToOutbox moves in-process backlog entries into the durable
// session_mirror_outbox so the existing MirrorOutboxReaper replays them.
// No-op when the outbox pool is not wired (tests / degraded boot).
func drainBacklogToOutbox(max int) int {
	if mirrorOutbox.Load() == nil {
		return 0
	}
	return drainBacklogWith(func(item BacklogItem) bool {
		if item.Entry == nil {
			// Nothing replayable left (diagnostics-only item): drop it rather
			// than blocking the drain head forever.
			return true
		}
		sessionID := ""
		if item.Req != nil {
			sessionID = item.Req.SessionID
		}
		if sessionID == "" {
			return true
		}
		return EnqueueMirrorFailure(item.Entry, sessionID, "backlog_drained")
	}, max)
}
