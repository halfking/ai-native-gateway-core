package credential

// ratebackoff.go — 429（限流）的**绑定级累计升级**退避器。
//
// # 这道改造补的是哪块缺口
//
// 2026-10-30 的 magpie 四域对比刷新轮（docs/research/2026-10-30-magpie四域对比刷新与优化方案.md
// §三 B5 / §五 A2，下轮主轴第一项）指出 magpie 对「持续限流」的税则契约
// （magpie 源码 internal/gateway/routing.go:1194 rateRest）：
//
//	rateRest：`1m << min(n-1, 10)` 封顶 30m；rateForget=30m 遗忘窗；
//	Retry-After 可超过退避值（vendor 明说了就信 vendor）。
//
// 拆成四条可断言的判据（§五 A2 的验收量具）：
//
//	① **单次 429 冷却 = 3min 不变**（本仓现值，writer.go coolingDuration）；
//	② **连续第 2 次 = 6min、第 3 次 = 12min、第 4 次 = 24min、第 5 次起 = 30min 封顶**
//	   （base 3min，shift 上限 4：3→6→12→24→30。用 min 封顶而非 2^4=48>30 的自然封顶，
//	   30min 是 magpie rateRest 的封顶值对齐）；
//	③ **遗忘窗后回 3min**（rateForget=30min：距上次 429 超过 30min ⇒ 计数归零；
//	   否则一个陈年的 429 会把绑定一直按在长冷却里）；
//	④ **Retry-After 信任上限 1h**（目标文本新增，收紧 coolingDuration 现有的 24h
//	   全局帽 —— 对 429 这一个 kind 而言，vendor 广告的等待超过 1h 几乎总是
//	   quota 类而不是 rate 类，超帽部分由 quota 路径（inferQuotaRecoverAt）自己管；
//	   升级退避值本身不受影响，仍以 30min 封顶）。
//
// # 红线（本轮不动的设计裁决）
//
// **429 不进断路器**（breaker.go:112-121，Wave 1 A4 2026-09-22 的定版）：
// 升级只作用于**绑定级冷却时长**（credential_model_bindings.unavailable_recover_at），
// 断路器对 KindRateLimit 照旧早退。**HALF_OPEN 探针撞 429 不加计数**
// ——「限流不是被验证的失败证据」，与 breaker.go:553 的探针语义同源；
// 本器由 writer.go 的 WriteOnError 驱动，而 probe 写路径（SetCredentialUnavailable
// / writeProtocolCredentialStateOnError 的 params.DispatchAttempt 分流）不经过它。
//
// # 节奏校准（2026-11-08，token 桶 W1 —— 本文件当前的生产行为）
//
// docs/audit/2026-11-07-token桶双层路由优化方案.md §三 T1：A2 梯对「节奏正常」
// 的桶过重——3/min 免费桶的正常性 429 也被升到 30min 封顶 ⇒ 池饥饿（211 上
// 2710 例 no_candidate 的同构形态；四策略仿真：亏空域 client_ok 62.8%→80.0%）。
// 生产路径（rateLimitedCoolingDuration）现在默认走**节奏校准**：
//
//	冷却下限 = 窗口重灌估计（settings routing.rate.window_refill_seconds，
//	默认 60s）；两次 429 间隔 ≥ 窗口 ⇒ 计数归零（节奏正常不罚）；
//	快速连击 ≥ routing.rate.pace_violation_threshold（默认 3）才进升级梯。
//
// Retry-After 优先（信任上限 1h）与遗忘窗 30min 兜底均不变；refill=0 =
// 逐字节回到本文件的遗留 A2 行为（Observe）。红线全部不动。
//
// # 载体（2027-W01 R8 起支持 Redis 多实例载体）
//
// 默认仍是**进程内**（slowrest.go 同款）：多实例部署时第 2 次的判定可能各实例
// 各算一份 ⇒ 退避起点偏保守（少罚，不会多罚）。共享 ursm v2 Redis 可用时 main
// 通过 SetDefaultRateBackoff 注入 Redis 载体（ratebackoff_redis.go：键
// gw:ratebackoff:{cred}/{model}，TTL=RateForget，Lua 原子推进）；载体失败时
// fail-open 退回进程内镜像。无 Redis 部署（252 形态）保持进程内语义不变。
//
// # 引用
//
//	domains/credential/writer.go —— WriteOnError KindRateLimit 接入点
//	domains/credential/slowrest.go —— 同款形态先例（模型粒度退避 + 遗忘窗）
//	domains/credential/breaker.go —— 429 不进断路器的红线（本器不触碰）

import (
	"context"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kaixuan/llm-gateway-go/settings"
)

// rateBackoffStoreTimeout 封顶一次载体往返（Observe/Load），防止慢 Redis
// 拖住 429 失败处理路径。Observe 位于 writer 的 429 分支（其后本就有 DB
// 写），50ms 对回环 Redis 是约两个数量级余量，超时即 fail-open 回进程内镜像。
const rateBackoffStoreTimeout = 50 * time.Millisecond

const (
	// RateBackoffBase 是单次 429 的基准冷却（= coolingDuration 的现值）。
	// 判据①：单次 429 冷却不变。
	RateBackoffBase = 3 * time.Minute

	// rateBackoffMaxShift 是退避倍增的移位上限。
	// 3min<<4 = 48min > 30min 封顶 ⇒ 实际封顶由 rateBackoffMax 执行：
	// 3→6→12→24→30min（第 5 次起），与 magpie rateRest 的 30m 封顶对齐。
	rateBackoffMaxShift = 4

	// RateBackoffMax 是升级冷却的封顶值（magpie rateRest 顶格 30m）。
	RateBackoffMax = 30 * time.Minute

	// RateForget 是 429 计数的遗忘窗。
	// magpie: rateForget = 30min —— 距上次 429 超过 30min ⇒ 计数归零，
	// 恢复后第一时间回全速（判据③）。
	RateForget = 30 * time.Minute

	// MaxRateRetryAfter 是 429 这个 kind 对 Retry-After 的信任上限（判据④）。
	// 目标文本新增：超过 1h 的「限流等待」几乎总是 quota 类（window/monthly），
	// 那条路径有自己的恢复点推断（inferQuotaRecoverAt）；rate 路径信它 1h 封顶。
	// 注意：这是**收紧**——只影响 KindRateLimit，其他 kind 的 24h 全局帽不动。
	MaxRateRetryAfter = 1 * time.Hour
)

// RateRun 是一个 (凭据, 模型) 键上的 429 连败计数。
type RateRun struct {
	// n 是连续 429 次数（含本次）。
	n int
	// at 是最近一次 429 的时刻（用于遗忘窗）。
	at time.Time
}

// RateBackoffDecision 是一次 429 观察后的冷却判定。
type RateBackoffDecision struct {
	// Duration 是本次的绑定冷却时长。
	Duration time.Duration
	// Count 是当前的连续 429 计数（含本次）。
	Count int
	// Escalated 标记本次是否升级（false = 首次，= 旧固定 3min 路径）。
	Escalated bool
}

// rateBackoffStore 是 RateBackoffTracker 的可选跨实例载体（2027-W01 R8，
// Redis 实现见 ratebackoff_redis.go）。实现方必须把同一 key 的读-改-写做成
// 原子操作（Redis 载体用 WATCH/MULTI），否则多实例并发 429 会丢失更新。
type rateBackoffStore interface {
	// Observe 读取 key 当前连败状态，按遗忘窗/节奏校准推进一次 429
	//（等价于 advanceRateRun(prev, now, refill)），写回并返回更新后的状态。
	Observe(ctx context.Context, key string, now time.Time, refill time.Duration) (RateRun, error)
	// Load 读取 key 当前状态；miss ⇒ zero RateRun。
	Load(ctx context.Context, key string) (RateRun, error)
}

// RateBackoffTracker 实现 magpie 的 rateRest（多实例版的本仓落地形态）。
//
// ★ 并发安全；零值不可用，请用 NewRateBackoffTracker。
type RateBackoffTracker struct {
	mu   sync.Mutex
	runs map[string]RateRun

	// now 可注入时钟（测试用；生产用 time.Now）。
	now func() time.Time

	// store 可选跨实例载体（nil = 纯进程内）。配置后 ObserveWithPace 优先
	// 走载体；载体失败时 fail-open 退回进程内镜像。
	store rateBackoffStore
}

// NewRateBackoffTracker 构造一个 429 累计升级退避器。
func NewRateBackoffTracker() *RateBackoffTracker {
	return &RateBackoffTracker{
		runs: make(map[string]RateRun),
		now:  time.Now,
	}
}

// SetClock 注入时钟（仅测试用）。
func (t *RateBackoffTracker) SetClock(now func() time.Time) {
	if t == nil || now == nil {
		return
	}
	t.mu.Lock()
	t.now = now
	t.mu.Unlock()
}

// Observe 记录一次 429，返回本次的绑定冷却时长。
//
// key 必须是**绑定粒度**的键：本仓用 RateBackoffKey(credentialID, model)
// （与 slowrest.SlowRestKey 同构——冷却落在 (凭据,模型) 绑定上，不动账号）。
//
// 与 slowrest 的差异：429 **第一次就罚**（现契约 = 3min 冷却，判据①），
// 升级发生在「连续再犯」——这与慢启动的「第一次放过」是两类归责
// （429 是上游明确说了"你被限流"的失败证据；首字节超时可能是自己 prompt 长）。
//
// ★ 2026-11-08：本方法 = **遗留 A2 路径**（无节奏校准，refill=0）。
// 生产路径走 rateLimitedCoolingDuration → ObserveWithPace（settings 旋钮）。
// 既有 A2 测试族（本文件）全部按遗留路径保持原断言 = 逃生口的门。
func (t *RateBackoffTracker) Observe(key string) RateBackoffDecision {
	return t.ObserveWithPace(key, 0, 0)
}

// ObserveWithPace 记录一次 429 并按「节奏校准」判定冷却时长（token 桶 W1）。
//
// refill > 0 时启用节奏校准（docs/audit/2026-11-07-token桶双层路由优化方案.md §三 T1）：
//
//   - **节奏正常**（距上次 429 ≥ refill：vendor 窗口有时间重灌）⇒ 计数归零，
//     本次按窗口时长冷却（refill）——这是仿真 S3 的全部杠杆来源：A2 梯把
//     3/min 免费桶的正常性 429 也升到 30min 封顶 ⇒ 池饥饿；节奏正常的 429
//     不该被升级梯惩罚。
//   - **节奏违规**（间隔 < refill 的快速连击）达到 threshold 次 ⇒ 才进
//     3min<<min(n-thr,4) 梯（封顶 RateBackoffMax=30min 不变）。
//   - Retry-After 仍由 rateLimitedCoolingDuration 的 RA 分支优先处理
//     （vendor 明说了就信 vendor，判据④不变），本函数只管无 RA 路径。
//
// refill == 0 = 遗留 A2（无条件升级，与 Observe 逐字节同语义）。
// threshold < 2 按 2 兜底（防 0/负值让梯子第一次就触发）。
//
// ★ 2026-11-11（冷却/令牌池审计档 §5.3-1）：本函数（绑定级、单次 429）与
// writer.go coolingDuration(KindRateLimit) 的固定 3 分钟（凭据级、触发源 =
// nodehealth 整卡降级决策）是双轨，各有触发面；两处已互指。
func (t *RateBackoffTracker) ObserveWithPace(key string, refill time.Duration, threshold int) RateBackoffDecision {
	if t == nil {
		return RateBackoffDecision{}
	}
	if t.store != nil {
		now := t.nowLocked()
		ctx, cancel := context.WithTimeout(context.Background(), rateBackoffStoreTimeout)
		run, err := t.store.Observe(ctx, key, now, refill)
		cancel()
		if err == nil {
			return rateBackoffDecisionFor(run, refill, threshold)
		}
		// fail-open：载体失败退回进程内镜像，保证 429 仍有冷却判定
		//（载体故障窗内的计数只留在本实例，恢复后偏保守——与 slowrest 同款
		// 已知局限：少罚不多罚）。
		slog.Debug("rate backoff store observe failed, falling back to in-process map",
			"key", key, "error", err)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	run := advanceRateRun(t.runs[key], now, refill)
	t.runs[key] = run
	t.pruneLocked(now)
	return rateBackoffDecisionFor(run, refill, threshold)
}

// nowLocked 读注入时钟（持锁：SetClock 可能并发调用）。
func (t *RateBackoffTracker) nowLocked() time.Time {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.now()
}

// advanceRateRun 应用遗忘窗与节奏校准归零后推进一次 429 计数（纯函数；
// 进程内路径与 Redis 载体共用同一口径，避免两处漂移）。
func advanceRateRun(run RateRun, now time.Time, refill time.Duration) RateRun {
	// 遗忘窗（判据③）仍是兜底：refill 再大也不超过 RateForget 的重置语义。
	if !run.at.IsZero() && now.Sub(run.at) >= RateForget {
		run.n = 0
	}
	// 节奏校准：间隔 ≥ 窗口重灌估计 = 上游窗口已经重灌过 ⇒ 本次是新鲜的
	// 窗口边界命中，不是持续锤击 ⇒ 计数归零（refill ≤ RateForget 时本条
	// 恒先于遗忘窗触发；两条都留是防运维把 refill 配得比遗忘窗还大）。
	if refill > 0 && !run.at.IsZero() && now.Sub(run.at) >= refill {
		run.n = 0
	}
	run.n++
	run.at = now
	return run
}

// rateBackoffDecisionFor 由更新后的连败状态算出本次冷却判定（纯函数）。
func rateBackoffDecisionFor(run RateRun, refill time.Duration, threshold int) RateBackoffDecision {
	if refill <= 0 {
		// 遗留 A2：3min 基准 + 无条件累计升级（6/12/24/30 封顶）。
		d := RateBackoffBase
		escalated := false
		if run.n > 1 {
			shift := run.n - 1
			if shift > rateBackoffMaxShift {
				shift = rateBackoffMaxShift
			}
			d = RateBackoffBase << shift
			if d > RateBackoffMax {
				d = RateBackoffMax
			}
			escalated = true
		}
		return RateBackoffDecision{Duration: d, Count: run.n, Escalated: escalated}
	}
	thr := threshold
	if thr < 2 {
		thr = 2
	}
	if run.n < thr {
		// 窗口冷却：让 vendor 的窗口重灌完再说（T1a）。
		return RateBackoffDecision{Duration: refill, Count: run.n, Escalated: false}
	}
	// 节奏违规升级梯（T1b）：从第 thr 次快速连击起 3min→6min→12min→24min→30min。
	shift := run.n - thr
	if shift > rateBackoffMaxShift {
		shift = rateBackoffMaxShift
	}
	d := RateBackoffBase << shift
	if d > RateBackoffMax {
		d = RateBackoffMax
	}
	return RateBackoffDecision{Duration: d, Count: run.n, Escalated: true}
}

// pruneLocked 清掉过期条目（遗忘窗之外的键）。
//
// 与 slowrest.pruneLocked 同款门槛：键空间是 (凭据, 模型) 组合，
// 长跑进程会积累过期键；每次 Observe 至多扫 64 个，避免全量扫描。
func (t *RateBackoffTracker) pruneLocked(now time.Time) {
	if len(t.runs) < 1024 {
		return
	}
	scanned := 0
	for k, r := range t.runs {
		if now.Sub(r.at) >= RateForget {
			delete(t.runs, k)
		}
		scanned++
		if scanned >= 64 {
			return
		}
	}
}

// Count 返回某个键当前的 429 计数（测试与观测用）。配置了跨实例载体时
// 优先读载体；载体失败退回进程内镜像。
func (t *RateBackoffTracker) Count(key string) int {
	if t == nil {
		return 0
	}
	if t.store != nil {
		ctx, cancel := context.WithTimeout(context.Background(), rateBackoffStoreTimeout)
		run, err := t.store.Load(ctx, key)
		cancel()
		if err == nil {
			return run.n
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.runs[key].n
}

// defaultRateBackoff 是进程级的默认退避器（atomic：启动期可注入 Redis 载体，
// 请求路径并发读取）。
var defaultRateBackoff atomic.Pointer[RateBackoffTracker]

func init() {
	defaultRateBackoff.Store(NewRateBackoffTracker())
}

// DefaultRateBackoff 返回进程级的默认 429 退避器。
func DefaultRateBackoff() *RateBackoffTracker { return defaultRateBackoff.Load() }

// SetDefaultRateBackoff 替换进程级默认退避器（启动期装配用，例如 main 在
// ursm v2 Redis 可用时注入 Redis 载体）。nil 忽略。
func SetDefaultRateBackoff(t *RateBackoffTracker) {
	if t == nil {
		return
	}
	defaultRateBackoff.Store(t)
}

// RateBackoffKey 构造绑定粒度的退避键 "<credential_id>/<model>"。
//
// 与 slowrest.SlowRestKey 同构：升级**永远**落在 (凭据,模型) 绑定上，
// 同一凭据的其它模型不受影响。
func RateBackoffKey(credentialID int, model string) string {
	return strconv.Itoa(credentialID) + "/" + strings.TrimSpace(model)
}

// rateLimitedCoolingDuration 计算一次 429 的绑定冷却时长。
//
// 来源链（判据④ + coolingDuration 的既有语义 + token 桶 W1 节奏校准）：
//  1. Retry-After（vendor 明说了就信 vendor）——但 429 只信到 1h
//     （MaxRateRetryAfter；超过的部分几乎总是 quota 类，由 quota 路径管）。
//     这一条**独立于计数**：即使第 5 次连败，vendor 说等 20s 就等 20s。
//  2. 无 Retry-After ⇒ 节奏校准（2026-11-08，settings
//     routing.rate.window_refill_seconds 默认 60s）：窗口内冷却 refill，
//     快速连击 ≥ threshold 才进升级梯；refill=0 = 遗留 A2 累计升级
//     （3min→6min→12min→24min→30min 封顶）。
//
// coolingDuration 的 24h 全局帽对其它 kind 不变（函数不动）。
func rateLimitedCoolingDuration(retryAfter time.Duration, t *RateBackoffTracker, key string) time.Duration {
	if retryAfter > 0 {
		if retryAfter > MaxRateRetryAfter {
			return MaxRateRetryAfter
		}
		return retryAfter
	}
	refill := time.Duration(settings.RateWindowRefillSeconds()) * time.Second
	if t == nil {
		// 无计数器（未装配）：没有历史就没有升级，只保证窗口下限。
		if refill > 0 {
			return refill
		}
		return RateBackoffBase
	}
	return t.ObserveWithPace(key, refill, settings.RatePaceViolationThreshold()).Duration
}
