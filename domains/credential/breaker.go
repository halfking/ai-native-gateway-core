// Package circuit implements a circuit breaker state machine for upstream
// provider connections, with per-error-kind cooling policies and half-open probing.
//
// States:
//
//	CLOSED       — Normal operation, requests pass through
//	OPEN         — Cooling period active, requests are rejected
//	HALF_OPEN    — Probe period, one request allowed to test recovery
//	QUARANTINED  — Permanent failure (Auth/Quota), manual recovery only
package credential

import (
	"fmt"
	"log/slog"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kaixuan/llm-gateway-go/errorsx"
)

// ---------------------------------------------------------------------------
// State
// ---------------------------------------------------------------------------

// State represents the circuit breaker state.
type State int32

const (
	StateClosed      State = 0
	StateOpen        State = 1
	StateHalfOpen    State = 2
	StateQuarantined State = 3
)

func (s State) String() string {
	switch s {
	case StateClosed:
		return "closed"
	case StateOpen:
		return "open"
	case StateHalfOpen:
		return "half_open"
	case StateQuarantined:
		return "quarantined"
	default:
		return "unknown"
	}
}

// ---------------------------------------------------------------------------
// ErrorKind — shared error classification from errorsx package
// ---------------------------------------------------------------------------

type ErrorKind = errorsx.ErrorKind

var (
	KindTransient          = errorsx.KindTransient
	KindTimeout            = errorsx.KindTimeout
	KindNetwork            = errorsx.KindNetwork
	KindRateLimit          = errorsx.KindRateLimit
	KindAuth               = errorsx.KindAuth
	KindQuota              = errorsx.KindQuota
	KindUpstreamDown       = errorsx.KindUpstreamDown
	KindUpstreamOverloaded = errorsx.KindUpstreamOverloaded
	KindStreamTimeout      = errorsx.KindStreamTimeout
	KindConcurrent         = errorsx.KindConcurrent
	KindNoAvailableChannel = errorsx.KindNoAvailableChannel
)

const (
	autoRecoveryFailureThreshold        int32 = 2 // 从 3 降到 2，更激进地降级不稳定凭据（如 NVIDIA NIM）
	exponentialRecoveryFailureThreshold int32 = 2
	permanentRecoveryFailureThreshold   int32 = 2

	// halfOpenProbeTimeout is how long a half-open probe may hold its single
	// slot before it is auto-released. Guards against a leaked probe slot
	// (Allow() consumed but no Record*/ReleaseProbe ever called, e.g. a probe
	// blocked by the concurrency/RPM limiter) permanently wedging the breaker
	// in HALF_OPEN. Set longer than a realistic single upstream call so a
	// genuinely slow probe is not force-released.
	halfOpenProbeTimeout = 5 * time.Minute
)

// ---------------------------------------------------------------------------
// CoolingPolicy — per-error-kind recovery strategy
// ---------------------------------------------------------------------------

// CoolingPolicy defines how a circuit recovers from an error.
type CoolingPolicy struct {
	InitialCooling time.Duration // First cooling period
	MaxCooling     time.Duration // Maximum cooling period (exponential backoff cap)
	RecoveryType   RecoveryType  // How the circuit recovers
	ShrinkFactor   float64       // Multiplier for concurrency limiter (0=no shrink)
}

// RecoveryType describes the recovery strategy.
type RecoveryType int

const (
	RecoveryAuto        RecoveryType = iota // Auto-recover after cooling period
	RecoveryExponential                     // Exponential backoff cooling
	RecoveryPermanent                       // Quarantine, manual recovery only
)

// Default cooling policies per error kind.
var defaultPolicies = map[ErrorKind]CoolingPolicy{
	KindTransient: {InitialCooling: 60 * time.Second, MaxCooling: 60 * time.Second, RecoveryType: RecoveryAuto, ShrinkFactor: 0},
	KindTimeout:   {InitialCooling: 60 * time.Second, MaxCooling: 60 * time.Second, RecoveryType: RecoveryAuto, ShrinkFactor: 0},
	KindNetwork:   {InitialCooling: 60 * time.Second, MaxCooling: 60 * time.Second, RecoveryType: RecoveryAuto, ShrinkFactor: 0},
	// Wave 1 A4 (2026-09-22): KindRateLimit 策略项已删除——429 不再进入断路
	// 失败计数（RecordFailure 早退），限流降权由 writer.go 绑定级冷却承担。
	// 2026-07-24 历史注：RateLimit 曾为 15min，后改 2min，再后整体剔除。
	// 2026-07-22 fix (BUG #1): KindAuth used to be RecoveryPermanent
	// (quarantine, manual recovery only). That combined with BUG #2
	// (writer.go writing availability_recover_at=NULL) meant a single
	// 401/403 from an upstream permanently disabled a credential for
	// 15+ hours until admin intervention. With writer.go:218 now
	// writing a 15-minute recover_at AND bg/credential_recovery.go:56
	// including 'auth_failed' in its whitelist, the recovery ticker
	// can flip the credential back to ready; the in-memory breaker
	// now uses exponential backoff (15min → 30min → 60min → 2h → 4h →
	// 24h cap) so a flapping credential (admin rotated the apikey but
	// the new one is also bad) degrades gracefully instead of being
	// pinned forever. After 24h of cooling the credential is
	// effectively permanent-by-time, matching the old UX.
	// 2026-07-24: Auth InitialCooling 从 15分钟 改为 5分钟，减少多轮对话中的长时间中断
	KindAuth:         {InitialCooling: 5 * time.Minute, MaxCooling: 24 * time.Hour, RecoveryType: RecoveryExponential, ShrinkFactor: 0.5},
	KindQuota:        {InitialCooling: 0, MaxCooling: 0, RecoveryType: RecoveryPermanent, ShrinkFactor: 0},
	KindUpstreamDown: {InitialCooling: 30 * time.Second, MaxCooling: 1800 * time.Second, RecoveryType: RecoveryExponential, ShrinkFactor: 0.5},
	// 2026-08-08: overload-shaped 5xx recovers far faster than a real
	// outage, so the exponential ceiling stops at 5 min instead of
	// KindUpstreamDown's 30 min. Keeping it exponential (not RecoveryAuto)
	// still punishes a relay that stays overloaded across many rounds.
	errorsx.KindUpstreamOverloaded: {InitialCooling: 30 * time.Second, MaxCooling: 5 * time.Minute, RecoveryType: RecoveryExponential, ShrinkFactor: 0.5},
	KindStreamTimeout:              {InitialCooling: 30 * time.Second, MaxCooling: 30 * time.Second, RecoveryType: RecoveryAuto, ShrinkFactor: 0},
	// 2026-11-02（第十一轮 · F-C）：登记「无可用后端」这一档。
	// ★ 它此前**不在**本表里 ⇒ RecordFailure 走 `policy = b.coolingPolicy`
	//   那条兜底（= 构造时的 defaultPolicy = defaultPolicies[KindTransient]
	//   = 60s）⇒ 付费档恰好不差，但那是**碰巧**，不是登记。
	// ★ 档位取「瞬时」族同值（60s）：这一档的**凭据级**语义是「中转分组
	//   暂时没有通道」⇒ 瞬时 ⇒ 与 KindTransient 同档。
	//   （绑定级那一支走 credential.Writer 的绑定级冷却，不经过本表。）
	errorsx.KindNoAvailableChannel: {InitialCooling: 60 * time.Second, MaxCooling: 60 * time.Second, RecoveryType: RecoveryAuto, ShrinkFactor: 0},
	// 2026-07-24: Concurrent 从 5分钟 改为 2分钟，减少多轮对话中的长时间中断
	errorsx.KindConcurrent: {InitialCooling: 2 * time.Minute, MaxCooling: 2 * time.Minute, RecoveryType: RecoveryAuto, ShrinkFactor: 0.5},
}

// freeTierPolicies (2026-09-15, 245 free-capacity plan) is the cooling profile
// for billing_mode='free' credentials (on 245 that is the NVIDIA NIM free
// pool). Rationale, from the 24h log evidence on 245:
//
//   - A free provider is "long-term flaky but occasionally usable". Its
//     capacity is exactly what we must NOT discard for minutes: the default
//     KindConcurrent policy (2 min flat) turned a single "engine busy" 503 on
//     a 1-concurrency credential into a 2-minute outage even though the
//     vendor was alive and free again milliseconds later. "Busy" on a
//     1-concurrency free tier is the NORMAL state, not a health incident.
//   - The transient family (60s flat + escalation) similarly punished bursts:
//     326 "circuit opened" cycles / 24h flapped 18/8 and 18/19, and every
//     open window discarded usable free capacity while requests bounced with
//     KindCircuitOpen (36 + 23 rows in candidate_failure_logs_hot).
//
// Shorter cooling lets the soft-demote path (cmi.success_rate / URSM quality
// score, which already ranks free bindings behind healthy paid ones) do the
// ranking, while the breaker only hard-stops genuinely sustained outages.
// Escalation for the transient family still applies after the threshold, so a
// truly dead free credential still stops receiving first attempts.
var freeTierPolicies = map[ErrorKind]CoolingPolicy{
	errorsx.KindTransient:          {InitialCooling: 15 * time.Second, MaxCooling: 15 * time.Second, RecoveryType: RecoveryAuto, ShrinkFactor: 0},
	errorsx.KindTimeout:            {InitialCooling: 15 * time.Second, MaxCooling: 15 * time.Second, RecoveryType: RecoveryAuto, ShrinkFactor: 0},
	errorsx.KindNetwork:            {InitialCooling: 15 * time.Second, MaxCooling: 15 * time.Second, RecoveryType: RecoveryAuto, ShrinkFactor: 0},
	errorsx.KindStreamTimeout:      {InitialCooling: 15 * time.Second, MaxCooling: 15 * time.Second, RecoveryType: RecoveryAuto, ShrinkFactor: 0},
	errorsx.KindConcurrent:         {InitialCooling: 5 * time.Second, MaxCooling: 5 * time.Second, RecoveryType: RecoveryAuto, ShrinkFactor: 0},
	errorsx.KindUpstreamDown:       {InitialCooling: 15 * time.Second, MaxCooling: 5 * time.Minute, RecoveryType: RecoveryExponential, ShrinkFactor: 0.5},
	errorsx.KindUpstreamOverloaded: {InitialCooling: 15 * time.Second, MaxCooling: 2 * time.Minute, RecoveryType: RecoveryExponential, ShrinkFactor: 0.5},
	// 2026-11-02（第十一轮 · F-C）：登记「无可用后端」这一档 —— 此前**不在**
	// 本表里 ⇒ 免费档会落到 defaultPolicies 的 60s（而不是 15s）⇒
	// 免费额度被白扔 4 倍时间，正是 245 free-capacity plan 要防的事。
	// 档位取「瞬时」族同值（15s）：凭据级语义是「中转暂时没有通道」。
	errorsx.KindNoAvailableChannel: {InitialCooling: 15 * time.Second, MaxCooling: 15 * time.Second, RecoveryType: RecoveryAuto, ShrinkFactor: 0},
	// KindRateLimit 已剔除（Wave 1 A4，同 defaultPolicies 注）。
}

// ---------------------------------------------------------------------------
// Breaker
// ---------------------------------------------------------------------------

// legacyScopeModel 是「整凭据作用域」保留的模型分量标记。
//
// ★ P0-a（2026-11-19 审计轮）：熔断器的键空间曾分裂成两套——
// 准入走 "providerID/model"（丢弃 credentialID ⇒ 跨凭据连坐），
// 记账走 "providerID/credentialID"，探针释放/重置/上卷又各走各的。
// 现统一为 "providerID/credentialID/model"（见 breakerScopeKey）。
// 整凭据作用域（legacy）保留为该三元组的第三段 "_legacy_"，
// 生产路径**不得**使用（由 breaker_scope_guard_test.go 源码门禁钉死），
// 仅供库内既有单测与 DB 上卷兼容。
const legacyScopeModel = "_legacy_"

// breakerScopeKey 是熔断器键的唯一构造点。
//
// 三元组 (providerID, credentialID, model) 与 nodehealth.NodeKey
// 同粒度：凭据隔离（同一 provider 的不同凭据互不连坐），
// 模型隔离（同一凭据的不同模型互不连坐），
// 且 credentialID 恒等于该实例真正所属的凭据 ⇒ DB 上卷不会归错凭据。
//
// ★ 模型名为空 ⇒ 落到整凭据作用域（legacyScopeModel）。这不是偷懒，
//
//	而是**一致性保证**：准入、记账、探针释放三处若模型名各自为空，
//	仍必须解析到同一把 breaker，否则又会退化成「准入查 A、记账写 B」的
//	分裂。空的模型名是退化候选（无模型身份），退化为凭据级语义是
//	保守且安全的方向（宁可粗，不可分裂）。
//
// ★ 任何新增 breaker 实例都必须经由本函数构造，禁止在调用点自行拼键。
func breakerScopeKey(providerID, credentialID int, model string) string {
	model = strings.TrimSpace(model)
	if model == "" {
		model = legacyScopeModel
	}
	return fmt.Sprintf("%d/%d/%s", providerID, credentialID, model)
}

// Breaker is a single circuit breaker instance, keyed by
// (providerID, credentialID, model).
// W1 缺口① (2026-11-19): 改为 per-model 粒度，单模型故障不连坐其他模型。
// P0-a (2026-11-19 审计轮): 键补齐 credentialID ⇒ 跨凭据不再连坐。
type Breaker struct {
	key            string // "providerID/credentialID/model"（整凭据作用域第三段为 "_legacy_"）
	providerID     int
	credentialID   int    // 该实例真正所属的凭据（DB 上卷据此归因）
	model          string // 模型名（空格已修剪；整凭据作用域为 "_legacy_"）
	state          atomic.Int32
	failCount      atomic.Int32
	consecutive    atomic.Int32
	halfOpenProbes atomic.Int32
	freeTier       atomic.Bool // billing_mode='free': use freeTierPolicies cooling
	coolingPolicy  CoolingPolicy
	// recoveredAtUnix (P0-A, 2026-10-28 两层路由审计 G1) 最近一次「从非健康态
	// 转回 CLOSED」的时刻（unix seconds；0 = 无恢复证据）。RecordSuccess 在
	// prev != CLOSED 时写入、Reset（管理员手动恢复）写入、RecordFailure 进入
	// OPEN/QUARANTINED 时清零。路由评分侧（executors.recoveryPenaltyForCandidate
	// → Router.CircuitRecovery）用它对恢复期候选做渐进回流量（recovery ramp），
	// 防止「1 成功即全量回池 → 二次打挂 → 再翻红」的 re-flapping 振荡。
	// atomic 而非 mu 保护：读方在路由热路径上无锁快照，写方在既有 mu 区间内。
	recoveredAtUnix atomic.Int64

	// onChange 是状态迁移观察者（Manager.SetObserver 装配，nil 安全）。
	// 契约：必须非阻塞（原子计数 + buffered channel send 级别），因为它在
	// b.mu 持有期间被同步调用。见 notify。
	onChange func(StateChange)

	mu             sync.Mutex
	lastFailureAt  time.Time
	openSince      time.Time // when the circuit was opened
	coolingExpires time.Time // when cooling ends
	coolingCycle   int       // current exponential backoff cycle
	nextProbeAt    time.Time // when half-open probe is allowed
	lastErrorKind  ErrorKind
	// quotaOpened 标记当前 OPEN 是否由**配额平面**失败开路：credit 平面平铺
	// 节奏（coolingOverride）或对齐上游声明的额度重置时刻。探针确认配额/余额
	// 恢复时，这一类 OPEN 与 QUARANTINED 一并解除（2026-12-25 R-07 实测缺陷：
	// 探针已把 DB 翻回 ready/ok、触发 OnQuotaRecovered，但进程内 credit-rest
	// OPEN 仍带着 30 分钟冷却 ⇒ 原节点在整个恢复窗 0 流量）；瞬时/上游故障的
	// OPEN 仍走自己的冷却—半开探测阶梯，不被探针成功绕过。
	// atomic 而非 mu 保护：Manager.ResetQuarantinedByCredential 在持有
	// m.mu.RLock 时做可释放性判定，不得再嵌套 b.mu（recordFailure 持 b.mu
	// 期间会回调 observer，锁序嵌套有死锁风险）；写入方仍在 b.mu 区间内。
	quotaOpened atomic.Bool
	// authOpened 标记当前 OPEN 是否由**认证平面**失败（KindAuth：401/403 key
	// 失效/吊销类）开路。凭据级探针在 availability_recover 到期后实测成功，
	// 说明这把 key 已重新可用（writeHealth 把 DB 的 auth_failed 翻回 ready），
	// 但 KindAuth 的指数冷却阶梯（5m→10m→20m）在并发 401 反复重入时可达
	// 20 分钟，超出路由可靠性场景的恢复窗（2026-12-25 R-08 实测：探针
	// 13:17:05Z 已翻 ready，绑定级 auth 熔断到 13:21:41Z 才半开，比
	// max_wait 晚约 55s ⇒ switchback 0/4）。探针确认恢复时只释放这一类
	// 由认证失败开路的 OPEN；瞬时/上游故障或配额开路的 OPEN 仍走各自路径
	// （后者由 quotaOpened 管）。atomic 而非 mu 保护：与 quotaOpened 同因
	// ——Manager 持 m.mu.RLock 扫描时不得嵌套 b.mu；写入方仍在 b.mu 内。
	authOpened atomic.Bool
}

// NewPerModel creates a new circuit breaker for the given provider+model.
// W1 缺口① (2026-11-19): per-model 粒度，单模型故障不连坐。
func NewPerModel(providerID, credentialID int, model string) *Breaker {
	return NewPerModelWithPolicy(providerID, credentialID, model, CoolingPolicy{})
}

// NewPerModelWithPolicy creates a per-model circuit breaker with a custom default policy.
// If policy is zero-valued, KindTransient policy is used as the default.
// P0-a (2026-11-19): 键含 credentialID ⇒ 跨凭据隔离。
func NewPerModelWithPolicy(providerID, credentialID int, model string, defaultPolicy CoolingPolicy) *Breaker {
	if defaultPolicy.InitialCooling == 0 && defaultPolicy.RecoveryType == 0 {
		defaultPolicy = defaultPolicies[KindTransient]
	}
	model = strings.TrimSpace(model)
	// ★ P0-a (2026-11-19 审计轮): 模型名为空 ⇒ 整凭据作用域。与
	// breakerScopeKey 的映射保持一致，避免「键是 legacy、字段却是空串」
	// 的半吊子状态（字段与键不一致会让诊断信息自相矛盾）。
	if model == "" {
		model = legacyScopeModel
	}
	return &Breaker{
		key:           breakerScopeKey(providerID, credentialID, model),
		providerID:    providerID,
		credentialID:  credentialID,
		model:         model,
		coolingPolicy: defaultPolicy,
	}
}

// New creates a new circuit breaker for the given provider/credential.
// 🔧 W1①: 兼容旧接口（测试用），生产环境应使用 NewPerModel。
// P0-a (2026-11-19): 键改为三元组，第三段固定 "_legacy_"（整凭据作用域）。
func New(providerID, credentialID int) *Breaker {
	return NewWithPolicy(providerID, credentialID, CoolingPolicy{})
}

// NewWithPolicy creates a circuit breaker with a custom default policy.
// If policy is zero-valued, KindTransient policy is used as the default.
// 🔧 W1①: 兼容旧接口（测试用），生产环境应使用 NewPerModelWithPolicy.
// P0-a (2026-11-19): 该实例归属「整凭据作用域」，model 记为 "_legacy_"；
// 生产路径一律走 per-model 作用域（三元组键），见 breakerScopeKey。
func NewWithPolicy(providerID, credentialID int, defaultPolicy CoolingPolicy) *Breaker {
	if defaultPolicy.InitialCooling == 0 && defaultPolicy.RecoveryType == 0 {
		defaultPolicy = defaultPolicies[KindTransient]
	}
	return &Breaker{
		key:           breakerScopeKey(providerID, credentialID, legacyScopeModel),
		providerID:    providerID,
		credentialID:  credentialID,
		model:         legacyScopeModel, // 整凭据作用域标记
		coolingPolicy: defaultPolicy,
	}
}

// notify 上报一次状态迁移。在 b.mu 持有期间同步调用，因此 onChange 必须
// 非阻塞（这是接线的契约，见 StateChange 与 DBStateSync.Observe）。
// onChange == nil 时为零开销直返——未装配观察者的独立 Breaker（测试、
// 库消费方）保持原行为。
func (b *Breaker) notify(from, to State, kind ErrorKind, coolingUntil time.Time) {
	if b.onChange == nil {
		return
	}
	b.onChange(StateChange{
		ProviderID:   b.providerID,
		CredentialID: b.credentialID,
		From:         from,
		To:           to,
		Kind:         kind,
		CoolingUntil: coolingUntil,
	})
}

// Key returns the breaker's identifier.
func (b *Breaker) Key() string { return b.key }

// State returns the current circuit state.
func (b *Breaker) State() State { return State(b.state.Load()) }

// ConsecutiveFailures returns the consecutive failure count.
func (b *Breaker) ConsecutiveFailures() int { return int(b.consecutive.Load()) }

// Allow checks whether a request should be allowed through the credential.
func (b *Breaker) Allow() bool {
	switch b.State() {
	case StateClosed:
		return true
	case StateQuarantined:
		return false
	case StateOpen:
		if b.tryTransitionToHalfOpen() {
			return b.claimProbe()
		}
		return false
	case StateHalfOpen:
		return b.claimProbe()
	default:
		return false
	}
}

// claimProbe attempts to claim the single half-open probe slot. Returns true
// only if this caller is admitted as the probe. If a previously-held probe has
// exceeded halfOpenProbeTimeout without any Record*/ReleaseProbe call (i.e. it
// leaked — the request that consumed Allow() exited without recording a
// result), the slot is force-reclaimed so the breaker cannot stay wedged in
// HALF_OPEN indefinitely (2026-07-03 incident: probe blocked by the limiter at
// executor.go AcquireAll-fail path, breaker stuck HALF_OPEN for hours until
// process restart).
//
// The whole claim is serialized under b.mu: a lock-free fast path (e.g.
// halfOpenProbes.Add(1)==1) would race the timeout-reclaim path — two
// concurrent Allow() calls right after an OPEN→HALF_OPEN transition could both
// be admitted as "the" probe (one via the fast path, one via a slow-path
// timeout check that fires against tryTransitionToHalfOpen's fresh
// nextProbeAt=time.Now()), admitting two probes to a degraded credential.
func (b *Breaker) claimProbe() bool {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.State() != StateHalfOpen {
		return false
	}
	now := time.Now()
	if b.halfOpenProbes.Load() == 0 || now.After(b.nextProbeAt) {
		b.halfOpenProbes.Store(1)
		b.nextProbeAt = now.Add(halfOpenProbeTimeout)
		return true
	}
	return false
}

// PeekAllowed reports whether a request would currently be allowed through
// WITHOUT consuming the half-open probe slot. Read-only: safe to call from
// pre-checks that must not steal the probe from the real attempt that follows
// (e.g. the sync-retry allCircuitOpen pre-scan).
func (b *Breaker) PeekAllowed() bool {
	switch b.State() {
	case StateClosed:
		return true
	case StateQuarantined:
		return false
	case StateHalfOpen:
		b.mu.Lock()
		defer b.mu.Unlock()
		return b.halfOpenProbes.Load() == 0 || time.Now().After(b.nextProbeAt)
	case StateOpen:
		b.mu.Lock()
		defer b.mu.Unlock()
		return time.Now().After(b.coolingExpires)
	default:
		return false
	}
}

// ReleaseProbe releases the half-open probe slot without recording a result.
// Called when a request consumed the probe via Allow() but exits before
// RecordSuccess/RecordFailure — e.g. the limiter rejected it, or an
// early-continue skip path (model-not-found / client-bug / content-filter /
// stream-interrupt) decided the error is not a credential-health signal.
// Releasing the slot lets the next request probe the credential again instead
// of wedging the breaker in HALF_OPEN.
func (b *Breaker) ReleaseProbe() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.State() != StateHalfOpen {
		return
	}
	if b.halfOpenProbes.Load() > 0 {
		b.halfOpenProbes.Store(0)
		b.nextProbeAt = time.Time{}
	}
}

// tryTransitionToHalfOpen checks if the cooling period has expired and
// transitions from OPEN to HALF_OPEN if so. Only returns true when this
// goroutine actually performed the OPEN→HALF_OPEN transition.
func (b *Breaker) tryTransitionToHalfOpen() bool {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.State() != StateOpen {
		return false
	}

	if time.Now().After(b.coolingExpires) {
		previous := b.State()
		coolingDuration := b.coolingExpires.Sub(b.openSince)
		if coolingDuration < 0 {
			coolingDuration = 0
		}
		b.state.Store(int32(StateHalfOpen))
		b.halfOpenProbes.Store(0)
		b.nextProbeAt = time.Now()
		slog.Info("circuit half-open",
			"key", b.key,
			"previous_state", previous.String(),
			"new_state", StateHalfOpen.String(),
			"error_kind", b.lastErrorKind,
			"cooling_duration_ms", coolingDuration.Milliseconds(),
			"cooling_cycle", b.coolingCycle,
		)
		b.notify(previous, StateHalfOpen, b.lastErrorKind, time.Time{})
		return true
	}
	return false
}

// 瞬时错误族：同族错误共享连续失败计数（2026-07-09 修复 NVIDIA NIM 连续失败不降级问题）
// NVIDIA NIM 等不稳定凭据可能返回多种瞬时错误（Timeout/Network/Transient），但本质都是"不可用"。
// 如果每次错误类型切换就重置计数，会导致永远达不到降级阈值。
var transientFamily = map[ErrorKind]bool{
	KindTransient:     true,
	KindTimeout:       true,
	KindNetwork:       true,
	KindStreamTimeout: true,
	// 2026-11-02（第十一轮 · F-C）：登记「无可用后端」这一档 —— 此前**不在**
	// 本表里 ⇒ 它与 transient/timeout/network 交替出现时会被判成「族变化」
	// ⇒ consecutive 被清零 ⇒ 熔断要多一次失败才跳（breaker.go 的族变化清零
	// 那段注释说的正是「族变化就清零会导致永远达不到降级阈值」）。
	// 语义：凭据级的「中转暂时没有通道」与瞬时族同族。
	KindNoAvailableChannel: true,
}

// MarkFreeTier switches this breaker onto the freeTierPolicies cooling
// profile (billing_mode='free' credentials). Idempotent; safe to call on
// every failure recording. See freeTierPolicies for the rationale.
func (b *Breaker) MarkFreeTier() { b.freeTier.Store(true) }

// IsFreeTier reports whether the free-tier cooling profile is active.
func (b *Breaker) IsFreeTier() bool { return b.freeTier.Load() }

// P0-4 (2026-10-14, docs/research/2026-10-14-magpie对比与优化方案.md):
// quota 熔断冷却对齐上游声明的重置时刻（rest 分级）的上下界。下界防止
// 「resets in 5s」把冷却缩成没有意义的瞬窗；上界防止正文里的垃圾时间戳
// 把凭据 park 到小时级（超过 2h 的重置信号交给 quota 探活通道按周期收回）。
const (
	quotaResetMinCooling = 30 * time.Second
	quotaResetMaxCooling = 2 * time.Hour
)

// RecordFailureWithReset records a failure whose quota window carries an
// upstream-declared reset moment (errorsx.ParseQuotaResetAt /
// errorsx.GradeQuotaRest). Signature keeps the legacy RecordFailure intact;
// ok=false (reset not parseable) or a non-quota kind falls back to the exact
// legacy behaviour.
//
// Rest grading (magpie P0-4): for a quota-family kind with a valid future
// resetAt, the breaker transitions to OPEN IMMEDIATELY (the upstream's own
// reset declaration is confirmation enough — no 2-failure threshold) with
// cooling = clamp(resetAt-now, 30s, 2h). This also DOWNGRADES a prior
// QUARANTINED that was set by a quota kind: an explicit reset time proves
// the exhaustion is time-bounded, and QUARANTINED is reserved for auth-class
// / genuinely permanent states. A reset in the past is treated as "not ok"
// (the window has rolled; the legacy path decides what to do).
//
// Credit-class 402/429 (errorsx.IsCreditExhausted) routes through here with
// resetAt = now + errorsx.CreditExhaustedCooling (30min flat re-probe) —
// money exhaustion has no reset semantics, only a top-up fixes it, so a
// bounded re-probe replaces the permanent quarantine.
//
// ⚠ wiring note: as of this change the request-path call sites
// (executor_nodehealth.go ApplyNodeHealthDecision / recordProtocolCircuitFailure)
// still call RecordFailureWithBillingMode — the reset hint must be threaded
// through upstream.Error alongside Retry-After to reach this method. See the
// delivery report for the exact call-site list.
func (b *Breaker) RecordFailureWithReset(kind ErrorKind, resetAt time.Time, ok bool) {
	now := time.Now()
	if ok && errorsx.IsQuotaExhaustion(kind) && resetAt.After(now) {
		b.openAlignedToQuotaReset(kind, resetAt, now)
		return
	}
	b.RecordFailure(kind)
}

// openAlignedToQuotaReset performs the reset-aligned OPEN transition. The
// explicit upstream reset replaces any earlier cooling window (exponential
// ladder / credit flat) — it is the authoritative evidence for when the
// quota window rolls. Counters (consecutive/failCount) still advance so a
// later non-reset failure escalates from real history, and observers are
// notified with the new cooling deadline (same contract as RecordFailure's
// re-entry notification).
func (b *Breaker) openAlignedToQuotaReset(kind ErrorKind, resetAt, now time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()

	cooling := resetAt.Sub(now)
	clamped := false
	if cooling < quotaResetMinCooling {
		cooling = quotaResetMinCooling
		clamped = true
	}
	if cooling > quotaResetMaxCooling {
		cooling = quotaResetMaxCooling
		clamped = true
	}

	previous := b.State()
	b.lastFailureAt = now
	b.lastErrorKind = kind
	b.consecutive.Add(1)
	b.failCount.Add(1)
	b.quotaOpened.Store(true) // 配额平面（对齐上游声明重置时刻）⇒ 探针确认恢复时可被解除
	b.authOpened.Store(false)
	b.state.Store(int32(StateOpen))
	b.halfOpenProbes.Store(0)
	b.openSince = now
	b.coolingCycle = 0 // not part of the exponential ladder
	b.coolingExpires = now.Add(cooling)
	// P0-A: 重新进入 OPEN ⇒ 上一次的恢复证据作废（ramp 只属于当前
	// CLOSED 会话，翻红后旧 recoveredAt 留着会让恢复期判定读到幽灵时刻）。
	b.recoveredAtUnix.Store(0)

	slog.Warn("circuit quota cooling aligned to upstream reset",
		"key", b.key,
		"previous_state", previous.String(),
		"new_state", StateOpen.String(),
		"error_kind", kind,
		"reset_at", resetAt.Format(time.RFC3339),
		"cooling_duration_ms", cooling.Milliseconds(),
		"cooling_until", b.coolingExpires.Format(time.RFC3339),
		"clamped", clamped,
	)

	if final := b.State(); final != previous || final == StateOpen || final == StateQuarantined {
		b.notify(previous, final, kind, b.coolingExpires)
	}
}

// RecordModelScopedFailure records a failure that is scoped to ONE
// (credential, model) binding — the upstream error names the model
// (errorsx.ModelScopedRejection: "model 'X' not found/retired/EOL/
// unsupported", 410 family). Per P0-4 the credential-level breaker must NOT
// accumulate such failures (the credential's sibling models are healthy —
// counting them here is exactly the 凭据连坐 this change removes).
//
// Behaviour: no consecutive/failCount accumulation, no state transition. If
// the breaker sits in HALF_OPEN (the failed attempt consumed the probe
// slot), the slot is released so the next request can probe the credential
// again — the model-scoped error is not probe evidence against the
// credential (same semantics as the KindRateLimit early-return).
//
// The binding-level marking itself belongs to the model-probe state machine
// (bg/model_probe.go 'model_probe_broken' via SubmitManualProbe →
// consensus); this method only keeps the credential breaker out of the way.
func (b *Breaker) RecordModelScopedFailure(kind ErrorKind, model string) {
	b.mu.Lock()
	halfOpen := State(b.state.Load()) == StateHalfOpen
	b.mu.Unlock()
	if halfOpen {
		b.ReleaseProbe()
	}
	slog.Info("circuit skipped credential failure: model-scoped rejection",
		"key", b.key,
		"error_kind", kind,
		"model", model,
		"half_open_probe_released", halfOpen,
	)
}

// LastErrorKind returns the error kind of the most recent failure recorded on
// this breaker ("" when the breaker has never failed).
//
// ★ 用途：客户端可见归因。熔断把候选打空时，客户端拿到的不该只是
// 「circuit_open」这个**状态**，还该知道**触发熔断的是什么上游错误**
// （如上游余额耗尽）。该 kind 是熔断器自己的记忆 ⇒ 唯一权威来源。
func (b *Breaker) LastErrorKind() ErrorKind {
	if b == nil {
		return ""
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.lastErrorKind
}

// RecordFailure records a failure and transitions the circuit state.
// CoolingUntil returns when the current OPEN/QUARANTINE cooling ends.
// Zero when not cooling. Used by P0-D probeOne CoolUntil enrichment.
func (b *Breaker) CoolingUntil() time.Time {
	if b == nil {
		return time.Time{}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.coolingExpires
}

func (b *Breaker) RecordFailure(kind ErrorKind) {
	b.recordFailure(kind, 0)
}

// RecordFailureWithCreditRest 记录「上游说账户没钱、但**没有**给出重置时刻」
// 的配额失败（errorsx.QuotaRestCredit）。
//
// ★ 为什么它不能走 RecordFailureWithReset 的「已对齐上游重置 ⇒ 立即开路」
//
//	那条路的语义前提是「上游**声明**了额度窗的重置时刻」⇒ 上游的声明本身
//	就是确认 ⇒ 无需等 2 次失败阈值。而 credit 平面**没有**这个声明：
//	errorsx.GradeQuotaRest 的 money-word 分支是**网关自己**按
//	「now + errorsx.CreditExhaustedCooling（30 分钟）」**合成**了一个重置
//	时刻（Source="credit_word"），上游正文里根本没有时间。
//
//	⇒ 把合成值当声明用，会产生一个**硬事实外观**的假证据：
//	日志写「aligned to upstream reset」，实际没有任何上游声明；
//	且该路径**绕过 2 次确认阈值**⇒ 上游**一次**噪声 403 就把
//	(凭据, 模型) 硬封 30 分钟。
//
//	211 实证（2026-12-01 claude-sonnet-5-5 事故）：同一副本、同一凭据(31)、
//	同一上游(apiclaude.cc)、同一模型，15:49:06Z **200**、15:49:29Z
//	**403 insufficient balance**（相隔 23 秒）⇒ 这个 403 不是账户状态，
//	是上游噪声；而它让该副本上 5 条凭据 × 该模型被硬封 30 分钟。
//
// ⇒ 修法：credit 平面走**普通失败路径**——尊重 2 次连续失败阈值，
//
//	达标后按 credit 节奏（30 分钟平铺重探测）开路，不豁免阈值、
//	不再自称「对齐上游重置」。上游**真的**给了重置时刻时（periodic 类）
//	仍然走 RecordFailureWithReset 的立即开路（那是硬事实，不动）。
func (b *Breaker) RecordFailureWithCreditRest(kind ErrorKind) {
	b.recordFailure(kind, errorsx.CreditExhaustedCooling)
}

// recordFailure 是失败记账的**唯一**实现；coolingOverride > 0 时表示
// 「这条失败族有自己的固定重探测节奏」（credit 平面：30 分钟平铺）。
//
// ★ coolingOverride 的作用范围被刻意限制在**开路时长**上：
// 阈值判定、连续计数、族变化重置、成功复位一律**不变** ⇒
// credit 失败与其它失败族共用同一套「要不要开路」的判据，
// 只是开路后的冷却窗口按 credit 节奏走。
func (b *Breaker) recordFailure(kind ErrorKind, coolingOverride time.Duration) {
	// P0-C：PenaltyOf 是 breaker 前置——PenaltyNone（client_bug / shape /
	// context_length / content_filter / …）永不冷却节点。取代仅 IsClientBug
	// 的窄集，与 Writer 短路同矩阵。
	if errorsx.PenaltyOf(errorsx.ErrorKind(kind)).Target == errorsx.PenaltyNone {
		return
	}

	// Wave 1 A4 (2026-09-22 设计红线裁决，设计 §5.6"429 只回传客户端，不计
	// 供应商错误、不动节点状态" 与"限流即降权"演进的折中定版)：429/限流是
	// 上游容量信号，不是节点健康故障——断路器只由真实故障驱动，KindRateLimit
	// 不计入失败/连续失败，不触发 OPEN/QUARANTINE。短期限流惩罚仍由
	// writer.go 的绑定级冷却（coolingDuration，Retry-After 优先、默认 3min）
	// 承担：它只影响 v_routable 排序降权，节点对 resolve 依然可见可用。
	// HALF_OPEN 期间探针撞上 429：限流不构成"被探针验证的失败证据"，
	// 归还探针槽并保持 HALF_OPEN，避免断路器卡在探针被占的半开态
	// （对齐 client-bug 早退路径的 ReleaseProbe 语义，见 claimProbe 注释）。
	if kind == KindRateLimit {
		if b.State() == StateHalfOpen {
			b.ReleaseProbe()
		}
		return
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	now := time.Now()
	previous := b.State()
	policy, ok := defaultPolicies[kind]
	if !ok {
		policy = b.coolingPolicy
	}
	// 2026-09-15 (245 free-capacity plan): free-tier credentials cool on the
	// shortened freeTierPolicies profile so a busy/blip on an occasionally-
	// usable free provider does not discard its capacity for minutes. The
	// state machine (thresholds, half-open probe) is unchanged — only the
	// cooling durations differ.
	if b.freeTier.Load() {
		if fp, ok := freeTierPolicies[kind]; ok {
			policy = fp
		}
	}
	// 2026-07-09: 同族错误不重置连续失败计数
	//
	// R87（2026-10-01）修正：原判据只看**错误族名**，覆盖面不足。
	// transientFamily 只有 4 种（Transient/Timeout/Network/StreamTimeout），
	// 而 KindUpstreamDown 走 RecoveryExponential（Initial 30s / Max 30min）
	// 却**不在**其中 ⇒ Timeout ↔ UpstreamDown 交替时每次都判为「族变化」
	// ⇒ consecutive 被清零 ⇒ 永远够不到 failureConfirmationThreshold
	// ⇒ **熔断永不跳闸**。这与本段上方 2026-07-09 注释写的初衷正好相反：
	// 那次修复只想解决「错误类型切换就重置计数导致永远达不到降级阈值」，
	// 但只覆盖了瞬时族**内部**交替，漏了最常见的「瞬时族 ↔ UpstreamDown」。
	//
	// 改为：**同一次事件**的判定加一层**时间窗**（参照 OmniRoute
	// accountFallback.ts:640 的 resetAfter+lastCooldown 窗口判据）。
	// 冷却期内到达的失败属同一次事件；已关闭态用该策略的 InitialCooling
	// 作「是否延续」窗口（本仓 CoolingPolicy 无 ResetAfter 字段，
	// InitialCooling 是语义最接近的既有量）。
	//
	// 注意：coolingCycle 仍按 R34 意图在族变化时归零 —— 同事件内不继承
	// 陈旧升级档，避免下次升级直接从 2³× 起步。代价是交替族下冷却停在
	// 第 1 档不指数爬升（比「永不跳闸」好得多，但不是完美解）；
	// 要两者都保留需推翻 R34 的记录决策，须先取得产品认可。
	lastIsTransient := transientFamily[b.lastErrorKind]
	nowIsTransient := transientFamily[kind]
	incidentWindow := policy.InitialCooling
	if remaining := time.Until(b.coolingExpires); remaining > incidentWindow {
		incidentWindow = remaining
	}
	sameIncident := !b.lastFailureAt.IsZero() && now.Sub(b.lastFailureAt) <= incidentWindow
	if b.lastErrorKind != "" && b.lastErrorKind != kind && !(lastIsTransient && nowIsTransient) {
		if !sameIncident {
			b.consecutive.Store(0)
		}
		// R34 (2026-09-17 audit): reset the cooling cycle on any error-family
		// change. Previously only a successor whose own policy was exponential
		// reset it, so upstream_down(cycle 3) → timeout kept the stale cycle
		// and the next escalation started at 2³× the initial cooling.
		b.coolingCycle = 0
	}

	b.lastFailureAt = now
	b.lastErrorKind = kind
	consecutive := b.consecutive.Add(1)
	b.failCount.Add(1)

	threshold := failureConfirmationThreshold(policy)
	if b.State() == StateHalfOpen {
		threshold = 1
	}
	if consecutive < threshold {
		slog.Warn("circuit failure pending confirmation",
			"key", b.key,
			"error_kind", kind,
			"consecutive", consecutive,
			"threshold", threshold,
		)
		return
	}

	switch {
	case coolingOverride > 0:
		// ★ credit 平面（上游只说「没钱」、**没有**给重置时刻）：固定节奏
		// 开路（30 分钟平铺重探测）。
		//
		// 三条纪律：
		// ① **不豁免**失败确认阈值（阈值判定在上面已经做过 ⇒ 只有连续 2 次
		//    同族失败才走到这里）——上游一次噪声 403 不得硬封 30 分钟；
		// ② **不**按 RecoveryPermanent 隔离——「钱不够」要的是「等充值后
		//    重探测」，不是「永久摘掉」；
		// ③ 日志**不**写「aligned to upstream reset」——上游没声明过任何
		//    重置时刻，那个措辞会让运维以为上游给过窗口。
		b.quotaOpened.Store(true) // 配额平面开路 ⇒ 探针确认恢复时可被解除
		b.authOpened.Store(false)
		b.state.Store(int32(StateOpen))
		b.halfOpenProbes.Store(0)
		b.openSince = now
		b.recoveredAtUnix.Store(0) // P0-A: 翻红即作废旧恢复证据
		b.coolingCycle = 0
		coolingDuration := coolingOverride
		b.coolingExpires = now.Add(coolingOverride)
		slog.Warn("circuit opened (credit rest cadence; upstream declared no reset time)",
			"key", b.key,
			"previous_state", previous.String(),
			"new_state", StateOpen.String(),
			"error_kind", kind,
			"cooling_duration_ms", coolingDuration.Milliseconds(),
			"cooling_until", b.coolingExpires.Format(time.RFC3339),
			"cycle", b.coolingCycle,
		)
	case policy.RecoveryType == RecoveryPermanent:
		b.quotaOpened.Store(false)
		b.authOpened.Store(false)
		b.state.Store(int32(StateQuarantined))
		b.coolingCycle = 0
		b.recoveredAtUnix.Store(0) // P0-A: 翻红即作废旧恢复证据（同 OPEN 分支）
		slog.Warn("circuit quarantined",
			"key", b.key,
			"previous_state", previous.String(),
			"new_state", StateQuarantined.String(),
			"error_kind", kind,
			"cooling_duration_ms", int64(0),
		)

	default:
		// RecoveryAuto / RecoveryExponential：走策略自己的冷却档。
		b.quotaOpened.Store(false)
		// 只有 KindAuth 开路的 OPEN 能被凭据探针确认恢复后释放；同一次重入
		// 若最新失败换成了别的族，标记随最新开路平面走（负控见测试）。
		b.authOpened.Store(kind == KindAuth)
		b.state.Store(int32(StateOpen))
		b.halfOpenProbes.Store(0)
		b.openSince = now
		b.recoveredAtUnix.Store(0) // P0-A: 翻红即作废旧恢复证据

		var coolingDuration time.Duration
		if policy.RecoveryType == RecoveryExponential {
			b.coolingCycle++
			cooling := exponentialCooling(policy.InitialCooling, policy.MaxCooling, b.coolingCycle)
			coolingDuration = cooling
			b.coolingExpires = now.Add(cooling)
			if b.coolingCycle >= 5 {

				slog.Warn("circuit repeated cooling cycles",
					"key", b.key,
					"cycle", b.coolingCycle,
					"cooling", cooling,
					"error_kind", kind,
				)
			}
		} else {
			coolingDuration = policy.InitialCooling
			b.coolingExpires = now.Add(policy.InitialCooling)

			// Escalate: 3 consecutive transient/timeout/network → use exponential policy.
			// 2026-08-08 P0 Fix: do NOT escalate upstream_overloaded here. Overloaded
			// is a supplier-side short-lived condition that already gets its own
			// RecoveryExponential path (KindUpstreamOverloaded policy). Locking the
			// circuit for 30 minutes because the supplier is briefly over capacity
			// is the wrong response — and was the direct cause of every Claude/GPT
			// request failing for half an hour after a single overload blip.
			switch kind {
			case KindTransient, KindTimeout, KindNetwork, KindStreamTimeout:
				if consecutive >= autoRecoveryFailureThreshold {
					escalated := defaultPolicies[KindUpstreamDown]
					// Free tier escalates onto its own (shorter) UpstreamDown
					// profile: a sustained free outage still backs off, but the
					// ceiling stays the free profile's 5 min, not 30 min.
					if fp, ok := freeTierPolicies[KindUpstreamDown]; ok && b.freeTier.Load() {
						escalated = fp
					}
					// R31 (audit 2026-09-16 §四#10): this branch previously wrote
					// a flat escalated.InitialCooling and never advanced
					// coolingCycle, so the "exponential" in the log was false —
					// every sustained outage cooled the same 15s forever (free
					// profile: permanently, paid: until a different kind
					// happened to route here) and the cycle>=5 sustained-outage
					// alert below could never fire for this family. Advance the
					// cycle and compute the duration from the escalated policy,
					// capped at its MaxCooling — the same formula the
					// RecoveryExponential branch above uses. RecordSuccess resets
					// coolingCycle, so single blips never climb past the first
					// step; only genuine sustained failures back off.
					b.coolingCycle++
					cooling := exponentialCooling(escalated.InitialCooling, escalated.MaxCooling, b.coolingCycle)
					coolingDuration = cooling
					b.coolingExpires = now.Add(cooling)

					if b.coolingCycle >= 5 {
						slog.Warn("circuit repeated cooling cycles",
							"key", b.key,
							"cycle", b.coolingCycle,
							"cooling", cooling,
							"error_kind", kind,
						)
					}
					slog.Warn("circuit escalated to exponential cooling",
						"key", b.key,
						"consecutive", consecutive,
						"error_kind", kind,
						"cycle", b.coolingCycle,
						"cooling", cooling,
					)
				}
			}
		}

		slog.Warn("circuit opened",
			"key", b.key,
			"previous_state", previous.String(),
			"new_state", StateOpen.String(),
			"error_kind", kind,
			"cooling_duration_ms", coolingDuration.Milliseconds(),
			"cooling_until", b.coolingExpires.Format(time.RFC3339),
			"cycle", b.coolingCycle,
		)
	}

	// 三十七轮审计 §三#4 (2026-09-30): 迁移观察者上报。除 from≠to 的真实迁移
	// 外，OPEN/QUARANTINED 的原地重入（已开路再吃满阈值失败会顺延冷却窗口）
	// 也要上报，否则 DB 侧 cooling_until 会停在第一次开路的过期时间。
	if final := b.State(); final != previous || final == StateOpen || final == StateQuarantined {
		cooling := time.Time{}
		if final == StateOpen {
			cooling = b.coolingExpires
		}
		b.notify(previous, final, kind, cooling)
	}
}

func failureConfirmationThreshold(policy CoolingPolicy) int32 {
	switch policy.RecoveryType {
	case RecoveryPermanent:
		return permanentRecoveryFailureThreshold
	case RecoveryExponential:
		return exponentialRecoveryFailureThreshold
	default:
		return autoRecoveryFailureThreshold
	}
}

// exponentialCooling computes InitialCooling·2^(cycle-1) clamped to max.
// R34 (2026-09-17 audit): the naive int64 multiply overflows/wraps once the
// cycle count is large enough — a sustained multi-hour outage advances
// coolingCycle without bound (free profile ~30 cycles ≈ 2h), and the wrapped
// duration can come out negative, which defeats the `> max` clamp and makes
// coolingExpires land in the past (breaker stops protecting the credential).
// Do the math in float64 and clamp before the int64 conversion.
func exponentialCooling(initial, max time.Duration, cycle int) time.Duration {
	step := cycle - 1
	if step < 0 {
		step = 0
	}
	v := float64(initial) * math.Pow(2, float64(step))
	if v <= 0 || v >= float64(max) {
		return max
	}
	return time.Duration(v)
}

// RecordSuccess records a success and transitions the circuit to CLOSED.
func (b *Breaker) RecordSuccess() {
	b.mu.Lock()
	defer b.mu.Unlock()

	prev := b.State()
	b.state.Store(int32(StateClosed))
	b.consecutive.Store(0)
	b.coolingCycle = 0
	b.halfOpenProbes.Store(0)
	b.lastFailureAt = time.Time{}
	b.quotaOpened.Store(false)
	b.authOpened.Store(false)

	if prev != StateClosed {
		// P0-A: 这次成功把 breaker 从 OPEN/HALF_OPEN/QUARANTINED 拉回
		// CLOSED——「恢复被验证」的时刻，recovery ramp 由此起算。一直
		// CLOSED 的常规成功不写（写了会让所有节点永远处于"刚恢复"）。
		b.recoveredAtUnix.Store(time.Now().Unix())
		slog.Info("circuit closed",
			"key", b.key,
			"previous_state", prev.String(),
			"new_state", StateClosed.String(),
			"error_kind", b.lastErrorKind,
			"cooling_duration_ms", int64(0),
		)
		b.notify(prev, StateClosed, b.lastErrorKind, time.Time{})
	}
}

// RecoveredAt returns the instant this breaker last recovered from a
// non-CLOSED state (P0-A). Zero time = no recovery evidence — the credential
// either never tripped or recovered before this process started.
func (b *Breaker) RecoveredAt() time.Time {
	sec := b.recoveredAtUnix.Load()
	if sec == 0 {
		return time.Time{}
	}
	return time.Unix(sec, 0)
}

// Reset resets the breaker to CLOSED state (admin/manual recovery).
func (b *Breaker) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	previous := b.State()
	b.state.Store(int32(StateClosed))
	b.consecutive.Store(0)
	b.failCount.Store(0)
	b.coolingCycle = 0
	b.halfOpenProbes.Store(0)
	b.lastFailureAt = time.Time{}
	// P0-A: 管理员手动恢复同样进入 ramp——「未经流量验证的恢复」恰是
	// re-flapping 风险最高的时候（HAProxy slow-start 对手动 up 的节点
	// 同样生效）。方案（审计 P0-A）明确 RecordSuccess/Reset 两处都写。
	b.recoveredAtUnix.Store(time.Now().Unix())
	// 2026-10-01 第十八轮审计：Reset 必须同时清掉剩余冷却窗口，否则管理面
	// 复位后最长 30 分钟内同一事件的判定窗仍在（R87 的 sameIncident 时间窗
	// 以 coolingExpires 为界），交替故障族的计数不归零、复位后反而更易跳闸
	// ——「手动恢复」操作把熔断器恢复成比复位前更敏感的形态。
	b.coolingExpires = time.Time{}
	b.quotaOpened.Store(false)
	b.authOpened.Store(false)
	lastErrorKind := b.lastErrorKind
	b.lastErrorKind = ""
	slog.Info("circuit reset",
		"key", b.key,
		"previous_state", previous.String(),
		"new_state", StateClosed.String(),
		"error_kind", lastErrorKind,
		"cooling_duration_ms", int64(0),
	)
	if previous != StateClosed {
		b.notify(previous, StateClosed, lastErrorKind, time.Time{})
	}
}

// Stats returns diagnostic information about the breaker.
func (b *Breaker) Stats() map[string]any {
	b.mu.Lock()
	defer b.mu.Unlock()

	stats := map[string]any{
		"key":                  b.key,
		"state":                b.State().String(),
		"consecutive_failures": b.consecutive.Load(),
		"total_failures":       b.failCount.Load(),
		"cooling_cycle":        b.coolingCycle,
		"free_tier":            b.freeTier.Load(),
	}
	if !b.lastFailureAt.IsZero() {
		stats["last_failure_at"] = b.lastFailureAt.Format(time.RFC3339)
		stats["last_error_kind"] = string(b.lastErrorKind)
	}
	if sec := b.recoveredAtUnix.Load(); sec > 0 {
		stats["recovered_at"] = time.Unix(sec, 0).Format(time.RFC3339)
	}
	if !b.openSince.IsZero() {
		stats["open_since"] = b.openSince.Format(time.RFC3339)
	}
	if !b.coolingExpires.IsZero() {
		stats["cooling_expires"] = b.coolingExpires.Format(time.RFC3339)
	}
	return stats
}

// ---------------------------------------------------------------------------
// Manager — global registry of circuit breakers
// ---------------------------------------------------------------------------

// Manager manages all circuit breakers keyed by
// (provider, credential, model) — see breakerScopeKey.
//
// ★ P0-a (2026-11-19 审计轮)：原注释为 "keyed by (provider, model)"，
// 键空间分裂为两套（"providerID/model" 与 "providerID/credentialID"），
// 同一张 map 里并存 ⇒ 准入与记账落在不同 breaker 上。
type Manager struct {
	mu       sync.RWMutex
	breakers map[string]*Breaker
	onChange func(StateChange)
}

// NewManager creates a new circuit breaker manager.
func NewManager() *Manager {
	return &Manager{breakers: make(map[string]*Breaker)}
}

// SetObserver 装配状态迁移观察者（三十七轮审计 §三#4）：观察者会收到每个
// breaker 的真实状态迁移（含 OPEN 原地顺延冷却的重入），由它决定推给
// Prometheus 计数器、DB 列同步等消费面。必须非阻塞（见 Breaker.notify 的
// 契约）。在启动期、任何请求流量之前调用一次即可；对已存在的 breaker
// 会回填装配。传 nil 撤销观察。
func (m *Manager) SetObserver(fn func(StateChange)) {
	m.mu.Lock()
	m.onChange = fn
	for _, b := range m.breakers {
		b.onChange = fn
	}
	m.mu.Unlock()
}

// GetOrCreatePerModel returns the breaker for the given provider/credential/model.
//
// ★ P0-a (2026-11-19 审计轮)：键由 "providerID/model" 改为
// "providerID/credentialID/model"——原实现丢弃 credentialID，导致同一
// provider 下的不同凭据共享同一把 breaker（跨凭据连坐），且该实例的
// credentialID 取决于「谁先创建」⇒ DB 上卷归错凭据。
func (m *Manager) GetOrCreatePerModel(providerID, credentialID int, model string) *Breaker {
	model = strings.TrimSpace(model)
	key := breakerScopeKey(providerID, credentialID, model)

	m.mu.RLock()
	b, ok := m.breakers[key]
	m.mu.RUnlock()
	if ok {
		return b
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	// 双检锁
	if b, ok = m.breakers[key]; ok {
		return b
	}
	b = NewPerModel(providerID, credentialID, model)
	b.onChange = m.onChange
	m.breakers[key] = b
	return b
}

// GetPerModel returns the breaker for the given provider/credential/model, or nil.
//
// ★ P0-a (2026-11-19 审计轮)：签名补齐 credentialID——原签名
// GetPerModel(providerID, model) 无法表达凭据维度，在多凭据同模型的场景下
// 会取到另一把凭据的 breaker（诊断面板因此显示错误的 circuit_state）。
//
// model 为空 ⇒ 整凭据作用域（见 breakerScopeKey）。
func (m *Manager) GetPerModel(providerID, credentialID int, model string) *Breaker {
	model = strings.TrimSpace(model)
	key := breakerScopeKey(providerID, credentialID, model)
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.breakers[key]
}

// GetCredentialState returns the rolled-up worst state across all models of a credential.
// W1 缺口① (2026-11-19): DB 上卷逻辑，返回该凭据所有模型的最差状态。
// 用于向后兼容（DB 镜像 credentials.circuit_state 按凭据存储）。
//
// ★ P0-a (2026-11-19 审计轮)：上卷正确性依赖 Breaker.credentialID 归属
// 真实凭据。修复前 per-model breaker 的键是 "providerID/model"（无
// credentialID），实例的 credentialID 取决于「谁先创建」⇒ 同 provider
// 下另一把凭据的 breaker 会被算到本凭据头上（DB 上卷归错凭据）。
// 现在键含 credentialID，每个实例归属唯一凭据，上卷不再串号。
func (m *Manager) GetCredentialState(credentialID int) State {
	m.mu.RLock()
	defer m.mu.RUnlock()

	worstState := StateClosed
	for _, b := range m.breakers {
		if b.credentialID == credentialID {
			state := b.State()
			if state > worstState {
				worstState = state
			}
		}
	}
	return worstState
}

// GetModelState returns the state of a specific provider/credential/model
// scope, or StateClosed if not found.
//
// ★ P0-a (2026-11-19 审计轮)：签名补齐 credentialID（原为
// GetModelState(providerID, model)）。
func (m *Manager) GetModelState(providerID, credentialID int, model string) State {
	if b := m.GetPerModel(providerID, credentialID, model); b != nil {
		return b.State()
	}
	return StateClosed
}

// ReleaseProbe releases the half-open probe slot for the given
// provider/credential/model scope without recording a result.
// See Breaker.ReleaseProbe.
//
// ★ P0-a (2026-11-19 审计轮)：签名补齐 model——探针是在 per-model breaker
// 上消费的，而释放动作此前走 legacy 凭据键 ⇒ 探针槽永不释放，per-model
// breaker 永久卡在 HALF_OPEN（该凭据再也无法被探活）。
func (m *Manager) ReleaseProbe(providerID, credentialID int, model string) {
	if b := m.GetPerModel(providerID, credentialID, model); b != nil {
		b.ReleaseProbe()
	}
}

// PeekAllowed reports whether a request would currently be allowed through
// WITHOUT consuming the half-open probe slot. Read-only pre-check; the caller
// must still call Allow() on the real attempt. See Breaker.PeekAllowed.
//
// ★ P0-a (2026-11-19 审计轮)：签名补齐 model（见 ReleaseProbe）。
func (m *Manager) PeekAllowed(providerID, credentialID int, model string) bool {
	if b := m.GetPerModel(providerID, credentialID, model); b != nil {
		return b.PeekAllowed()
	}
	return true
}

// Stats returns diagnostic information for all breakers.
func (m *Manager) Stats() []map[string]any {
	m.mu.RLock()
	defer m.mu.RUnlock()

	result := make([]map[string]any, 0, len(m.breakers))
	for _, b := range m.breakers {
		result = append(result, b.Stats())
	}
	return result
}

// ResetAll resets all breakers to CLOSED state.
func (m *Manager) ResetAll() {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, b := range m.breakers {
		b.Reset()
	}
}

// Reset resets the breaker(s) of the given provider/credential scope to
// CLOSED state (admin emergency repair — force_enable / clear_circuit).
// A breaker that was never created has nothing to reset; this is a no-op.
//
// ★ P0-a (2026-11-19 审计轮)：签名补齐 model。修复前 Reset 只重置
// legacy 凭据键，而生产记账落在 per-model 键 ⇒ 管理面「清除熔断」返回
// 200 却毫无效果（per-model breaker 仍是 OPEN，请求继续被拒）。
//
// model 为空 ⇒ 重置该 (provider, credential) 下的**全部**模型作用域
// （整凭据紧急修复，不依赖 DB 的绑定枚举）；model 非空 ⇒ 只重置该模型。
func (m *Manager) Reset(providerID, credentialID int, model string) {
	model = strings.TrimSpace(model)
	if model != "" {
		if b := m.GetPerModel(providerID, credentialID, model); b != nil {
			b.Reset()
		}
		return
	}
	m.mu.RLock()
	targets := make([]*Breaker, 0, 4)
	for _, b := range m.breakers {
		if b.providerID == providerID && b.credentialID == credentialID {
			targets = append(targets, b)
		}
	}
	m.mu.RUnlock()
	for _, b := range targets {
		b.Reset()
	}
}

// ResetQuarantinedByCredential 把某凭据下**配额平面**的熔断器按「探针已验证
// 恢复」拉回 CLOSED，返回复位个数。解除对象有两类：
//
//	① QUARANTINED（永久隔离，设计上仅手工恢复）；
//	② 由配额平面失败开路的 OPEN（quotaOpened：credit 平面 30 分钟平铺节奏，
//	   或对齐上游声明的额度重置时刻）。
//
// 2026-12-22（路由可靠性轮 · R-07 实测缺陷）：
//
//	KindQuota 的 CoolingPolicy 是 RecoveryPermanent ⇒ breaker 进入
//	StateQuarantined；随后余额配额探针（BalanceQuotaProbe / credProbeV2）
//	在上游充值后成功，writeHealth 把 DB 的 quota_state 清回 ok、
//	availability_state 回 ready，并触发 OnQuotaRecovered（清候选缓存 +
//	重排失败探针）——但进程内 QUARANTINED 熔断器没有任何自动解除路径
//	（Allow() 对 QUARANTINED 恒 false，只有手工 clear_circuit 或重启）。
//	结果：DB 与探针都说「原节点已恢复可用」，路由仍然排除它，无法自动切回
//	（211 真机 R-07：probe 成功 18:00:03，到 18:03:42 circuit_state 仍
//	open/quarantined，恢复窗内原端口 0 次尝试）。
//
// 2026-12-25（同场景复测 · R-07 二次缺陷）：
//
//	credit 平面（上游只说「没钱」、没给重置时刻）走 RecordFailureWithCreditRest
//	⇒ coolingOverride 分支进入 StateOpen + 30 分钟平铺冷却（不是 QUARANTINED）。
//	探针确认余额恢复后同样触发 OnQuotaRecovered，但旧实现只解除 QUARANTINED
//	⇒ 进程内 OPEN 带着 30 分钟冷却继续排除该凭据，恢复窗内原节点 0 流量，
//	且 3 个粘性会话持续被打散到不同凭据（R-08..R-12 warmup 随之失败）。
//	⇒ 探针成功是配额恢复的权威证据，对「配额平面开路」的一并解除。
//
// 只动 QUARANTINED 与 quotaOpened 的 OPEN：瞬时/上游故障的 OPEN 与
// HALF_OPEN 仍走各自冷却与半开探测阶梯，不被一次常规探针成功绕过冷却。
// 解除时写入 recoveredAt，让恢复期 ramp 生效。
func (m *Manager) ResetQuarantinedByCredential(credentialID int) int {
	if credentialID <= 0 {
		return 0
	}
	m.mu.RLock()
	targets := make([]*Breaker, 0, 4)
	for _, b := range m.breakers {
		if b.credentialID == credentialID && b.releasableByQuotaRecovery() {
			targets = append(targets, b)
		}
	}
	m.mu.RUnlock()
	recovered := 0
	for _, b := range targets {
		// 2026-12-28 审计加固：上面 RLock 选目标与这里加 b.mu 之间可能有
		// 请求写入新的非配额失败（例如 timeout 把 breaker 打入 OPEN / 冷却
		// 窗顺延）。recoverFromQuotaProbe 在 b.mu 下重新核对可解除条件，
		// 避免一次配额探针成功把刚发生的新故障状态清掉。
		if b.recoverFromQuotaProbe() {
			recovered++
		}
	}
	return recovered
}

// releasableByQuotaRecovery reports whether probe-confirmed quota recovery
// supersedes this breaker's current state: QUARANTINED (permanent quota
// isolation) or an OPEN entered by a quota failure (quotaOpened). Non-quota
// OPEN / HALF_OPEN keep their own cooling and half-open probe ladder.
// Lock-free: callers scan under Manager.mu.RLock and must not nest b.mu.
func (b *Breaker) releasableByQuotaRecovery() bool {
	switch b.State() {
	case StateQuarantined:
		return true
	case StateOpen:
		return b.quotaOpened.Load()
	default:
		return false
	}
}

// recoverFromQuotaProbe closes a quota-plane breaker on probe-verified
// recovery. Same contract as RecordSuccess (CLOSED + recoveredAt + observer
// notify, so the DB mirror returns to circuit_state='closed'), plus clearing
// the leftover quota cooling deadline/openSince and the quotaOpened marker so
// no stale cool-until or same-incident window lingers after recovery.
//
// Returns true only when the breaker was still releasable under b.mu. The
// manager selects candidates under its own RLock and then calls this method,
// so a request that recorded a brand-new failure in between must keep that
// state (TOCTOU guard, 2026-12-28 audit).
func (b *Breaker) recoverFromQuotaProbe() bool {
	b.mu.Lock()
	defer b.mu.Unlock()

	if !b.releasableByQuotaRecovery() {
		return false
	}
	prev := b.State()
	b.state.Store(int32(StateClosed))
	b.consecutive.Store(0)
	b.coolingCycle = 0
	b.halfOpenProbes.Store(0)
	b.lastFailureAt = time.Time{}
	b.coolingExpires = time.Time{}
	b.openSince = time.Time{}
	b.quotaOpened.Store(false)

	if prev != StateClosed {
		b.recoveredAtUnix.Store(time.Now().Unix())
		slog.Info("circuit closed",
			"key", b.key,
			"previous_state", prev.String(),
			"new_state", StateClosed.String(),
			"error_kind", b.lastErrorKind,
			"cooling_duration_ms", int64(0),
			"reason", "quota_probe_recovered",
		)
		b.notify(prev, StateClosed, b.lastErrorKind, time.Time{})
	}
	return true
}

// ResetAuthOpenedByCredential 把某凭据下由**认证平面**失败开路的 OPEN 熔断器
// 按「凭据级探针已验证恢复」拉回 CLOSED，返回实际复位个数。
//
// 2026-12-28（路由可靠性轮 · R-08 实测缺陷）：
//
//	KindAuth（401/403 key 失效）走 RecoveryExponential（5m→10m→20m），并发
//	401 在原 OPEN 上反复重入会逐档翻倍冷却（20 分钟）。writer 把 DB 记为
//	availability_state='auth_failed' + availability_recover_at=+15min，到期后
//	credential_recovery 翻 ready 并立即提交凭据级探针，探针实测成功后触发
//	onQuotaRecovered → ResetQuarantinedByCredential。但旧实现只释放配额平面
//	⇒ 探针已证明 key 可用（DB ready）时，绑定级 auth 熔断仍 open 到 20 分钟，
//	R-08 的 switchback 在 max_wait=1080s 窗口内 0/4（比半开早约 55s 超时）。
//	⇒ 探针成功是认证恢复的权威证据，对称于 R-07 的配额平面修法，一并释放。
//
// 只动 StateOpen && authOpened：配额开路、瞬时/上游故障开路的 OPEN 与
// HALF_OPEN 保持各自冷却/半开阶梯；非探针钩子（如 balance floor 恢复）不调用
// 本方法，不给未经探针验证的 key 提前放行。
func (m *Manager) ResetAuthOpenedByCredential(credentialID int) int {
	if credentialID <= 0 {
		return 0
	}
	m.mu.RLock()
	targets := make([]*Breaker, 0, 4)
	for _, b := range m.breakers {
		if b.credentialID == credentialID && b.releasableByAuthProbeRecovery() {
			targets = append(targets, b)
		}
	}
	m.mu.RUnlock()
	recovered := 0
	for _, b := range targets {
		if b.recoverFromAuthProbe() {
			recovered++
		}
	}
	return recovered
}

// releasableByAuthProbeRecovery reports whether probe-confirmed credential
// recovery supersedes an auth-plane OPEN breaker. Quota-opened, transient
// OPEN, QUARANTINED and HALF_OPEN keep their own ladders.
// Lock-free: callers scan under Manager.mu.RLock and must not nest b.mu.
func (b *Breaker) releasableByAuthProbeRecovery() bool {
	return b.State() == StateOpen && b.authOpened.Load()
}

// recoverFromAuthProbe closes an auth-plane breaker on probe-verified
// credential recovery. Same contract as RecordSuccess (CLOSED + recoveredAt
// + observer notify, so the DB mirror returns to circuit_state='closed'),
// plus clearing the leftover auth cooling deadline/openSince and the plane
// markers so no stale cool-until or same-incident window lingers.
//
// Returns true only when the breaker was still releasable under b.mu
// (TOCTOU guard mirroring recoverFromQuotaProbe: the Manager snapshots
// candidates under its own RLock, then calls this after releasing it).
func (b *Breaker) recoverFromAuthProbe() bool {
	b.mu.Lock()
	defer b.mu.Unlock()

	if !b.releasableByAuthProbeRecovery() {
		return false
	}
	prev := b.State()
	b.state.Store(int32(StateClosed))
	b.consecutive.Store(0)
	b.coolingCycle = 0
	b.halfOpenProbes.Store(0)
	b.lastFailureAt = time.Time{}
	b.coolingExpires = time.Time{}
	b.openSince = time.Time{}
	b.quotaOpened.Store(false)
	b.authOpened.Store(false)

	if prev != StateClosed {
		b.recoveredAtUnix.Store(time.Now().Unix())
		slog.Info("circuit closed",
			"key", b.key,
			"previous_state", prev.String(),
			"new_state", StateClosed.String(),
			"error_kind", b.lastErrorKind,
			"cooling_duration_ms", int64(0),
			"reason", "auth_probe_recovered",
		)
		b.notify(prev, StateClosed, b.lastErrorKind, time.Time{})
	}
	return true
}

// RecordFailurePerModel records a failure on the per-model breaker.
// W1 缺口① (2026-11-19): per-model 粒度，单模型故障不连坐。
// ★ P0-a (2026-11-19 审计轮): 键补齐 credentialID ⇒ 跨凭据隔离。
//
// ★ 模型名为空 ⇒ 整凭据作用域（见 breakerScopeKey）。
func (m *Manager) RecordFailurePerModel(providerID, credentialID int, model string, kind ErrorKind) {
	b := m.GetOrCreatePerModel(providerID, credentialID, model)
	b.RecordFailure(kind)
}

// RecordFailureWithBillingMode records a failure and, when the billing mode
// is "free", marks the breaker for the shortened freeTierPolicies cooling
// profile first (2026-09-15, 245 free-capacity plan). The mark is sticky:
// a credential observed as free once keeps the profile until process
// restart, matching the stable billing_mode column it derives from.
//
// R31 (audit 2026-09-16 §四#5): an empty billingMode deliberately falls back
// to the paid profile — an unknown billing mode must never silently adopt
// the free profile's laxer cooling. On the live paths the empty case is
// unreachable anyway: every candidate SQL COALESCEs mo.billing_mode to
// 'per_token' (provider/client.go), so callers always pass a concrete mode.
//
// ★ P0-a (2026-11-19 审计轮)：签名补齐 model——记账必须落在准入所查的
// 同一把 breaker 上（见 breakerScopeKey）。
func (m *Manager) RecordFailureWithBillingMode(providerID, credentialID int, model string, kind ErrorKind, billingMode string) {
	b := m.GetOrCreatePerModel(providerID, credentialID, model)
	if strings.EqualFold(strings.TrimSpace(billingMode), "free") {
		b.MarkFreeTier()
	}
	b.RecordFailure(kind)
}

// RecordFailureWithReset is the Manager wrapper for the P0-4 reset-aligned
// quota cooling (see Breaker.RecordFailureWithReset).
//
// ★ P0-a (2026-11-19 审计轮)：签名补齐 model（见 RecordFailureWithBillingMode）。
func (m *Manager) RecordFailureWithReset(providerID, credentialID int, model string, kind ErrorKind, resetAt time.Time, ok bool) {
	b := m.GetOrCreatePerModel(providerID, credentialID, model)
	b.RecordFailureWithReset(kind, resetAt, ok)
}

// RecordFailureWithCreditRest 是 Manager 侧的 credit 平面记账入口
// （见 Breaker.RecordFailureWithCreditRest 的口径说明）。
func (m *Manager) RecordFailureWithCreditRest(providerID, credentialID int, model string, kind ErrorKind) {
	b := m.GetOrCreatePerModel(providerID, credentialID, model)
	b.RecordFailureWithCreditRest(kind)
}

// RecordModelScopedFailure is the Manager wrapper for the P0-4 model-level
// isolation (see Breaker.RecordModelScopedFailure).
//
// ★ P0-a (2026-11-19 审计轮)：改记到 per-model 作用域——「模型级拒绝」
// 的语义正是「这一对 (凭据, 模型) 有问题」，落到 legacy 凭据作用域会
// 让无关模型被误伤。
func (m *Manager) RecordModelScopedFailure(providerID, credentialID int, kind ErrorKind, model string) {
	b := m.GetOrCreatePerModel(providerID, credentialID, model)
	b.RecordModelScopedFailure(kind, model)
}

// RecoveredAt returns the last recovery instant for the given
// provider/credential/model scope's breaker, or zero time when no breaker
// exists or it has no recovery evidence. Lock-free single-map read on the
// routing hot path (P0-A recovery ramp).
//
// ★ P0-a (2026-11-19 审计轮)：签名补齐 model——恢复期 ramp 必须读准入所查
// 的同一把 breaker。
func (m *Manager) RecoveredAt(providerID, credentialID int, model string) time.Time {
	if b := m.GetPerModel(providerID, credentialID, model); b != nil {
		return b.RecoveredAt()
	}
	return time.Time{}
}

// RecordSuccessPerModel records a successful request on the per-model breaker.
// W1 缺口① (2026-11-19): per-model 粒度。
// ★ P0-a (2026-11-19 审计轮): 键补齐 credentialID ⇒ 跨凭据隔离。
//
// ★ 模型名为空 ⇒ 整凭据作用域（见 breakerScopeKey）。
func (m *Manager) RecordSuccessPerModel(providerID, credentialID int, model string) {
	b := m.GetOrCreatePerModel(providerID, credentialID, model)
	b.RecordSuccess()
}

// AllowPerModel checks if a request should be allowed through the per-model breaker.
// W1 缺口① (2026-11-19): per-model 粒度，单模型故障不连坐。
// AllowPerModel checks if a request should be allowed through the per-model breaker.
// W1 缺口① (2026-11-19): per-model 粒度，单模型故障不连坐。
// ★ P0-a (2026-11-19 审计轮): 键补齐 credentialID ⇒ 跨凭据隔离。
//
// ★ 模型名为空 ⇒ 整凭据作用域（见 breakerScopeKey）。
func (m *Manager) AllowPerModel(providerID, credentialID int, model string) bool {
	b := m.GetOrCreatePerModel(providerID, credentialID, model)
	return b.Allow()
}

// R31 (audit 2026-09-16 §四#5): Manager.ProbeCheck / Manager.CloseProbe were
// removed as dead seams. They were the explicit half-open probe API of the
// pre-unified probe design and had zero production callers — probe
// scheduling is owned by ProbeQueue/StateObserver since 2026-09-01, probe
// recovery closes the breaker through the live half-open lifecycle
// (Allow + RecordSuccess / ReleaseProbe), and reducer probe-phase effects
// (EffectRecordCircuitFailure on PhaseDirectProbe/GatewayProbe) reach the
// breaker billing-aware via the adapter. CloseProbe also recorded failures
// billing-blind, which would have re-introduced the free-profile gap had it
// ever been wired.
