package dispatch

import (
	"context"
	"errors"
	"math"
	"sync"
	"sync/atomic"
	"time"
)

// throttle.go —— 限流准入闸（Rate-Limit Admission Gate）。
//
// ★ 为什么有这个东西（★ 审计 2026-12-22 · 限速准入闸轮 ★）★：
//
//	上游返回 429 之后，今天的两条既有路是
//	  ① 各自退避重试同节点（★ domains/dispatch/failover.go:517-521 ★）
//	  ② 换兄弟凭据（★ domains/dispatch/planner.go:358-373 ★）
//	⇒ **后来者不会排队**：N 个并发请求各自独立地等 ≥5s、然后**几乎同时**再打一次
//	  （惊群）；且**没有任何共享状态**告诉后来的请求「这个节点正在限流」。
//
//	而「上游限流 ⇒ 降低该凭据并发上限」这条回路**在生产主路径上是断的**：
//	  · domains/streaming/executors/executor_chat.go:2287-2288 的
//	    e.Limiter.Shrink(...) 收缩的是**凭据级信号量**；
//	  · 而 dispatch 主路径用 AcquireAllNoCredLayer，**刻意不消费凭据级信号量**
//	    （★ domains/credential/limiter.go:611-621 的注释原文 ★）；
//	  · 且凭据级信号量的 Shrink 即使生效也只在本进程内、且由 recoveryStep
//	    恢复到 credentialLimit（★ domains/credential/limiter.go:778-800 ★）
//	    ⇒ 对 dispatch 主路径既不生效、也不跨进程。
//
//	本文件补上的是：**共享的节流窗 ＋ 可恢复的自适应并发预算 ＋ 可取消的准入等待**。
//
// ★ 语义边界（★ 务必读 ★）★：
//
//	· **节流窗是秒级的「快层」**，与绑定级 3min 冷却（★ domains/credential/writer.go:428-457 ★）
//	  是**两层互补**机制：前者挡住「窗口内的并发冲击」，后者把该 (凭据,模型) 移出候选池。
//	· **不写任何共享节点健康状态**：本文件不碰绑定冷却、熔断、配额状态机，
//	  也**不改** errorsx 的错误归责口径（★ errorsx/penalty.go ★）。
//	· **状态是进程内**的：与 concurrency 模式的 Governor 同级；
//	  redis_enforce 后端下不集群共享（★ 遗留登记在设计文档 §六 L-1 ★）。

// ErrThrottleTimeout is returned when a request parked by the rate-limit
// throttle exceeds its admission deadline (the failover budget) before the
// throttle window expires.
var ErrThrottleTimeout = errors.New("dispatch: rate-limit throttle wait timed out")

// ThrottleConfig is the hot-configurable shape of the admission gate.
//
// Defaults are conservative: the gate is enabled but the adaptive budget only
// ever *lowers* an already-configured concurrency cap, and never lowers a
// credential whose cap is unlimited (0).
type ThrottleConfig struct {
	// Enabled turns the whole gate off. When false every method is a no-op
	// except EffectiveCap, which returns the configured cap unchanged.
	Enabled bool

	// ShrinkFactor multiplies the adaptive budget on each upstream rate-limit
	// evidence. 0.7 means "cut 30%". Clamped to (0,1].
	ShrinkFactor float64

	// HoldBase is the minimum throttle window. Clamped to >= 100ms.
	HoldBase time.Duration

	// HoldMax caps the throttle window. Clamped to >= HoldBase.
	HoldMax time.Duration

	// SuccessRecoverStep is how much budget one upstream success restores.
	// Clamped to >= 1.
	SuccessRecoverStep int
}

// throttleConfigFrom maps the dispatch Config onto the gate's knobs.
//
// ★ 单一事实来源：★ Config 的默认值、LoadConfig 的 fallback 与本函数
//
//	共用同一组 Default* 常量 ★。
func throttleConfigFrom(cfg Config) ThrottleConfig {
	return ThrottleConfig{
		Enabled:            cfg.RateLimitThrottleEnabled,
		ShrinkFactor:       float64(cfg.RateLimitThrottleShrinkPercent) / 100,
		HoldBase:           time.Duration(cfg.RateLimitThrottleHoldBaseMS) * time.Millisecond,
		HoldMax:            time.Duration(cfg.RateLimitThrottleHoldMaxMS) * time.Millisecond,
		SuccessRecoverStep: cfg.RateLimitThrottleRecoverStep,
	}.normalized()
}

// DefaultThrottleConfig returns the conservative defaults.
func DefaultThrottleConfig() ThrottleConfig {
	return ThrottleConfig{
		Enabled:            true,
		ShrinkFactor:       0.7,
		HoldBase:           time.Second,
		HoldMax:            60 * time.Second,
		SuccessRecoverStep: 1,
	}
}

// 热配置默认值（★ 2026-12-22 · 限速准入闸轮 ★）★：
//
//	★ 单一事实来源：★ Config 的默认值与 LoadConfig 的 fallback 都引用这里 ★。
const (
	// DefaultThrottleShrinkPercent 自适应预算的收缩比例（百分比）。
	// 70 = 每次限流证据砍 30%。
	DefaultThrottleShrinkPercent = 70
	// DefaultThrottleHoldBaseMS 节流窗的基准时长（毫秒）。
	// ★ 1s 起步：★ 覆盖「同一瞬间的并发冲击」，★ 又不至于把一次偶发 429
	//   放大成几十秒的停顿 ★。
	DefaultThrottleHoldBaseMS = 1000
	// DefaultThrottleHoldMaxMS 节流窗的封顶时长（毫秒）。60s。
	// ★ 远短于绑定级 3min 冷却（★ 分钟级长层 ★）★ ⇒ 两层互补、不重复 ★。
	DefaultThrottleHoldMaxMS = 60000
	// DefaultThrottleRecoverStep 每次上游成功回补的预算额度。
	DefaultThrottleRecoverStep = 1
)

func (c ThrottleConfig) normalized() ThrottleConfig {
	if c.ShrinkFactor <= 0 || c.ShrinkFactor > 1 {
		c.ShrinkFactor = 0.7
	}
	if c.HoldBase < 100*time.Millisecond {
		c.HoldBase = 100 * time.Millisecond
	}
	if c.HoldMax < c.HoldBase {
		c.HoldMax = c.HoldBase
	}
	if c.SuccessRecoverStep < 1 {
		c.SuccessRecoverStep = 1
	}
	return c
}

// throttleState is the per-credential admission state.
//
// budget == 0 means "no adaptive cap yet" ⇒ EffectiveCap falls back to the
// configured cap. budget > 0 is the shrunk cap, always within [1, configured].
//
// ★ 为什么字段用 atomic（★ 而不是普通字段 ★）：★ 热路径（★ 每次准入、★
//
//	每次快照 ★）都要读 budget / holdUntil ⇒ RWMutex 的读锁在高并发下会
//	退化成原子加减争用 ⇒ 这里把**值**做成 atomic，只让**map 查找**走锁。
type throttleState struct {
	// mu serializes the window-open decision. ★ 它是必需的，不是优化 ★：
	//   一个限流事件通常同时命中多个并发请求（★ 4 个在飞请求一起收到 429 ★），
	//   若「窗口是否开着」的读与「升级计数 +1」不是原子的，★ 四个并发调用
	//   会同时看到「窗口关着」⇒ 计数被加到 4 ⇒ ★ 窗口被放大成 2^3＝8 倍 ★
	//   ⇒ ★ 恰恰制造了本轮要消除的「惊群放大」★。
	mu sync.Mutex
	// holdUntilNano 是节流窗结束时刻（UnixNano）。0 = 无节流窗。
	holdUntilNano atomic.Int64
	// budget 是自适应并发预算。0 = 未收缩（用配置值）。
	budget atomic.Int64
	// hits 是「自上次成功以来的连续限流事件数」。
	hits atomic.Int64
}

// ThrottleRegistry holds the shared rate-limit admission state, one entry per
// credential. It is safe for concurrent use.
//
// The zero value is not usable; call NewThrottleRegistry.
type ThrottleRegistry struct {
	// states is a sync.Map (int -> *throttleState) on purpose: ★ the hot
	// path (IsThrottled / EffectiveCap, one call per admission) must not
	// serialize on a single registry-wide RWMutex ★ — and, more importantly,
	// ★ a registry-wide lock would MASK the window-claim race ★ (all
	// evidence goroutines would queue on it, so the burst would never
	// overlap inside the critical section and the regression test could
	// not falsify the fix).
	states sync.Map

	// waitersMu guards the parked-waiter lists (the "who is waiting for this
	// credential's window" bookkeeping). It is only touched when somebody
	// actually parks or is woken.
	waitersMu sync.Mutex
	waiters   map[int][]chan struct{}

	clock   RetryClock
	sleeper RetrySleeper
	// cfg is hot-reloadable (Pipeline.Reload). It is read on every hot-path
	// call ⇒ atomic.Pointer instead of a plain field (a plain field would be
	// a data race against Reload).
	cfg atomic.Pointer[ThrottleConfig]
}

// NewThrottleRegistry builds a registry with the given clock/sleeper. A nil
// clock or sleeper falls back to the real implementations, so production code
// can pass nil while tests inject a virtual clock.
func NewThrottleRegistry(cfg ThrottleConfig, clock RetryClock, sleeper RetrySleeper) *ThrottleRegistry {
	if clock == nil {
		clock = RealRetryClock{}
	}
	if sleeper == nil {
		sleeper = RealRetrySleeper
	}
	r := &ThrottleRegistry{
		waiters: make(map[int][]chan struct{}),
		clock:   clock,
		sleeper: sleeper,
	}
	r.SetConfig(cfg)
	return r
}

// config returns the live configuration.
func (r *ThrottleRegistry) config() ThrottleConfig {
	if r == nil {
		return ThrottleConfig{}
	}
	if p := r.cfg.Load(); p != nil {
		return *p
	}
	return ThrottleConfig{}
}

// SetConfig hot-swaps the gate's knobs. Existing per-credential state (the
// open window and the adaptive budget) is preserved: turning the gate off
// stops new evidence and new waits, but does not wipe the history.
func (r *ThrottleRegistry) SetConfig(cfg ThrottleConfig) {
	if r == nil {
		return
	}
	r.cfg.Store(&cfg)
}

// state returns the per-credential state, creating it when absent.
//
// The read path takes the read lock and only creates the entry when it is
// genuinely missing (so a pure read never mutates the map).
func (r *ThrottleRegistry) state(credID int, create bool) *throttleState {
	if v, ok := r.states.Load(credID); ok {
		return v.(*throttleState)
	}
	if !create {
		return nil
	}
	v, _ := r.states.LoadOrStore(credID, &throttleState{})
	return v.(*throttleState)
}

// Throttle records one upstream rate-limit evidence for a credential.
//
// It opens a throttle window (during which new requests for this credential
// must not reach the upstream) and shrinks the adaptive concurrency budget.
//
//   - configuredCap: the credential's configured in-flight cap. <= 0 means
//     "unlimited" ⇒ no adaptive cap is applied (the window still applies).
//   - retryAfter: the upstream's hint. <= 0 falls back to the configured base.
//
// ★ 连续证据的语义（★ 2026-12-22 修订 ★）★：
//
//	★ **窗口升级按「事件」计数，不按「尝试」计数** ★ —— ★ 一个限流事件通常
//	  会同时命中多个并发请求（★ 4 个在飞请求一起收到 429 ★）⇒ ★ 若按尝试
//	  计数，★ 窗口会被放大成 2^3＝8 倍（★ 2s ⇒ 16s ★）⇒ ★ 恰恰制造了本轮
//	  要消除的「惊群放大」★。★
//	⇒ ★ 规则：★ **窗口仍开着** ⇒ 同一事件 ⇒ 只按基准时长**延长**窗口、
//	  **不**累加升级计数；★ 窗口已过期** ⇒ 新事件 ⇒ 升级计数 +1 ★
//	  （★ 窗口按 1×、2×、4× … 增长并封顶 HoldMax ★）。
//
//	★ **预算收缩按「尝试」计数**：★ 每次 429 都说明「当次在飞水位过高」★
//	  ⇒ 但收缩是乘性且带 ceil ⇒ ★ 小额度上会收敛（★ 4 ⇒ 3 ⇒ 3 … ★）
//	  ⇒ 真正的恢复靠 NoteSuccess 的**加性**回补（★ 成功一次 +1 ★）。
func (r *ThrottleRegistry) Throttle(credID int, configuredCap int, retryAfter time.Duration) {
	if r == nil || !r.config().Enabled {
		return
	}
	now := r.clock.Now()
	st := r.state(credID, true)
	cfg := r.config()

	base := retryAfter
	if base <= 0 {
		base = cfg.HoldBase
	}
	if base < cfg.HoldBase {
		base = cfg.HoldBase
	}
	if base > cfg.HoldMax {
		base = cfg.HoldMax
	}

	// ★ 临界区：★ 「窗口是否开着」的判定与「升级计数」必须是原子的 ★
	//   （★ 否则并发 429 会把同一个事件算成 N 次、★ 窗口被指数放大 ★）。
	st.mu.Lock()
	openWindow := now.UnixNano() < st.holdUntilNano.Load()
	hold := base
	if !openWindow {
		hits := st.hits.Add(1)
		if hits > 1 {
			factor := math.Pow(2, float64(hits-1))
			if factor > 64 {
				factor = 64
			}
			hold = time.Duration(float64(base) * factor)
		}
		if hold > cfg.HoldMax {
			hold = cfg.HoldMax
		}
	}
	// Extend (never shorten) the window.
	cur := st.holdUntilNano.Load()
	next := now.Add(hold).UnixNano()
	if next > cur {
		st.holdUntilNano.Store(next)
	}

	// Budget shrink (per evidence): every 429 says "the in-flight level was
	// too high". Multiplicative with ceil ⇒ it converges on small caps; the
	// real recovery path is NoteSuccess's additive step.
	if configuredCap > 0 {
		baseBudget := st.budget.Load()
		if baseBudget <= 0 || baseBudget > int64(configuredCap) {
			baseBudget = int64(configuredCap)
		}
		nextBudget := int64(math.Ceil(float64(baseBudget) * cfg.ShrinkFactor))
		if nextBudget < 1 {
			nextBudget = 1
		}
		if nextBudget > int64(configuredCap) {
			nextBudget = int64(configuredCap)
		}
		st.budget.Store(nextBudget)
	}
	st.mu.Unlock()

	r.wake(credID)
}

// NoteSuccess records one upstream success for a credential: the adaptive
// budget recovers by SuccessRecoverStep (additive, never above the
// configured cap) and the consecutive-evidence counter resets.
//
// This is what keeps the gate from becoming a monotone ratchet — the
// opposite of the credential semaphore's Shrink-only behaviour.
func (r *ThrottleRegistry) NoteSuccess(credID int, configuredCap int) {
	if r == nil || !r.config().Enabled {
		return
	}
	st := r.state(credID, false)
	if st == nil {
		return
	}
	cfg := r.config()
	st.mu.Lock()
	st.hits.Store(0)
	if configuredCap > 0 {
		cur := st.budget.Load()
		if cur > 0 {
			next := cur + int64(cfg.SuccessRecoverStep)
			if next > int64(configuredCap) {
				next = int64(configuredCap)
			}
			st.budget.Store(next)
		}
	}
	st.mu.Unlock()
}

// IsThrottled reports whether the credential is currently inside a throttle
// window.
func (r *ThrottleRegistry) IsThrottled(credID int) bool {
	if r == nil || !r.config().Enabled {
		return false
	}
	st := r.state(credID, false)
	if st == nil {
		return false
	}
	return r.clock.Now().UnixNano() < st.holdUntilNano.Load()
}

// HoldUntil returns the end of the current throttle window (zero when the
// credential is not throttled).
func (r *ThrottleRegistry) HoldUntil(credID int) time.Time {
	if r == nil {
		return time.Time{}
	}
	st := r.state(credID, false)
	if st == nil {
		return time.Time{}
	}
	n := st.holdUntilNano.Load()
	if n == 0 {
		return time.Time{}
	}
	return time.Unix(0, n)
}

// EffectiveCap returns the credential's current effective in-flight cap:
// the configured cap lowered by the adaptive budget. A configured cap <= 0
// means unlimited and is returned unchanged (0).
func (r *ThrottleRegistry) EffectiveCap(credID int, configuredCap int) int {
	if r == nil || !r.config().Enabled || configuredCap <= 0 {
		return configuredCap
	}
	st := r.state(credID, false)
	if st == nil {
		return configuredCap
	}
	b := st.budget.Load()
	if b <= 0 || b >= int64(configuredCap) {
		return configuredCap
	}
	return int(b)
}

// ConsecutiveHits returns how many rate-limit evidences the credential has
// produced since its last success.
func (r *ThrottleRegistry) ConsecutiveHits(credID int) int {
	if r == nil {
		return 0
	}
	st := r.state(credID, false)
	if st == nil {
		return 0
	}
	return int(st.hits.Load())
}

// Wait parks the caller until the credential's throttle window expires.
//
// The wait is event driven: a state change broadcasts to the parked waiters,
// so a credential that recovers early releases its queue immediately instead
// of sleeping out the whole window.
//
// It returns nil when the window expired, ctx.Err() when the client went
// away, and ErrThrottleTimeout when the admission deadline (giveUp) passed
// first while the window was still open.
//
// ★ giveUp 语义（★ 2026-12-22 修订 ★）：★ giveUp 是**准入截止期**，★
//
//	不是「立刻放弃」★ —— ★ 调用方给出截止期后，★ 本方法**等到截止期那一刻**
//	才返回 ErrThrottleTimeout（★ 而不是一到截止期就返回 ★）。
//	giveUp == 零值 ⇒ 无截止期（★ 等到窗口结束或客户端断开 ★）。
//
// ★ 与既有停泊堆的差别（★ 审计 F-7 ★）：HeapRetryScheduler 没有取消 API
//
//	（★ domains/dispatch/retry_schedule.go:26-35 ★）⇒ 客户端断开后条目滞留。
//	本等待**自带 ctx 取消**，不留悬挂项。
func (r *ThrottleRegistry) Wait(ctx context.Context, credID int, giveUp time.Time) error {
	if r == nil || !r.config().Enabled {
		return nil
	}
	for {
		st := r.state(credID, false)
		now := r.clock.Now()
		holdUntilNano := int64(0)
		if st != nil {
			holdUntilNano = st.holdUntilNano.Load()
		}
		if st == nil || now.UnixNano() >= holdUntilNano {
			return nil
		}
		deadline := time.Unix(0, holdUntilNano)
		ch := make(chan struct{})
		r.waitersMu.Lock()
		r.waiters[credID] = append(r.waiters[credID], ch)
		r.waitersMu.Unlock()

		// Wait until the earlier of (window end) and (admission deadline).
		wait := deadline.Sub(now)
		sleep := true
		if !giveUp.IsZero() {
			remaining := giveUp.Sub(now)
			if remaining <= 0 {
				// The deadline has already passed: do not sleep at all.
				sleep = false
			} else if remaining < wait {
				wait = remaining
			}
		}

		if sleep {
			r.sleeper(ctx, wait, ch)
		}
		r.dropWaiter(credID, ch)

		if err := ctx.Err(); err != nil {
			return err
		}

		st = r.state(credID, false)
		now = r.clock.Now()
		still := st != nil && now.UnixNano() < st.holdUntilNano.Load()

		if !still {
			// The window expired (or was lifted) ⇒ admitted.
			return nil
		}
		if !giveUp.IsZero() && now.UnixNano() >= giveUp.UnixNano() {
			// The admission deadline passed while the window was still open.
			return ErrThrottleTimeout
		}
		// Woken early by a state change (window extended / reset) ⇒ re-check
		// and re-park with the new window end.
	}
}

// wake broadcasts a state change to the waiters parked on a credential.
func (r *ThrottleRegistry) wake(credID int) {
	r.waitersMu.Lock()
	waiters := r.waiters[credID]
	delete(r.waiters, credID)
	r.waitersMu.Unlock()
	for _, ch := range waiters {
		close(ch)
	}
}

// dropWaiter removes a waiter that is no longer needed.
func (r *ThrottleRegistry) dropWaiter(credID int, ch chan struct{}) {
	r.waitersMu.Lock()
	defer r.waitersMu.Unlock()
	list := r.waiters[credID]
	for i, c := range list {
		if c == ch {
			r.waiters[credID] = append(list[:i], list[i+1:]...)
			return
		}
	}
}

// WaiterCount reports how many callers are parked on a credential. Test
// helper for the "no dangling waiter" invariant.
func (r *ThrottleRegistry) WaiterCount(credID int) int {
	if r == nil {
		return 0
	}
	r.waitersMu.Lock()
	defer r.waitersMu.Unlock()
	return len(r.waiters[credID])
}

// Reset drops all state for a credential (test helper and admin-facing reset).
func (r *ThrottleRegistry) Reset(credID int) {
	if r == nil {
		return
	}
	r.states.Delete(credID)
	r.wake(credID)
}
