// Package admin — live request stream SSE hub.
//
//	GET /api/admin/live-stream  →  text/event-stream
//
// The hub fans out newly-persisted _request_logs rows to every
// connected dashboard client. It also sends an initial replay of the
// most recent N requests when a client connects, so a freshly opened
// dashboard fills from left-to-right immediately rather than waiting
// for the next request to land.
//
// Why SSE and not WebSocket (a deliberate v2→current migration
// simplification):
//
//  1. SSE rides on standard HTTP — the cookie-based JWT auth path
//     (rule 20 §6.1, HttpOnly "llmgw_session" cookie) just works.
//     WebSocket upgrade cannot set Authorization and the cookie is
//     HttpOnly so the browser JS cannot read it; v2 had to smuggle
//     the token via ?token=… which is fragile (bearer leaks into
//     proxy access logs, server access logs, browser history).
//  2. SSE is browser-native (EventSource) with built-in auto-reconnect
//     + Last-Event-ID resume; we get resilience for free.
//  3. The dashboard is read-only — no need for the bidirectional
//     channel that WebSocket provides.
//
// Backpressure: the broadcast channel is bounded; if the hub can not
// enqueue, the message is dropped (the dashboard will catch up on
// reconnect via initial replay). Per-client writes are guarded by a
// mutex so a slow client can not stall the broadcast loop.
package admin

import (
	"context"
	cryptoRand "crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kaixuan/llm-gateway-go/domains/hooks/observability/telemetry"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	met "github.com/kaixuan/llm-gateway-go/metrics"
	"github.com/redis/go-redis/v9"
)

// LiveStreamEnvelope wraps every SSE payload. The Type field
// lets the frontend switch on the variant without sniffing the shape.
//
//	"initial_data" — first message after connect; carries []LiveRequest + full snapshot
//	"request"      — a new request completed (or transitioned to in-progress); carries delta
//	"idle_marker"  — 1 minute of silence; carries delta
//	"ping"         — keepalive; the EventSource ignores these
//
// Delta is the tenant-scoped delta (for tenant-admin clients). superDelta
// is the global/super-admin-scoped delta (for super-admin clients). The
// hub's shouldDeliver picks the right one per client so a super-admin's
// lane view is never overwritten by an individual tenant's snapshot.
type LiveStreamEnvelope struct {
	Type      string              `json:"type"`
	Timestamp time.Time           `json:"ts"`
	Request   *LiveRequest        `json:"request,omitempty"`
	Requests  []LiveRequest       `json:"requests,omitempty"`
	Snapshot  *LiveStreamSnapshot `json:"snapshot,omitempty"`
	Delta     *LiveStreamDelta    `json:"delta,omitempty"`
	// TileDelta (2026-10-27) is the slim (?slim=1) alternative to Delta:
	// tile-granular upserts/removals instead of whole lanes. Legacy clients
	// never receive it (fanOut picks per client), so the legacy wire is
	// byte-identical. superTileDelta mirrors superDelta's role.
	TileDelta *LiveStreamTileDelta `json:"tile_delta,omitempty"`
	Health    *LiveStreamHealth    `json:"health,omitempty"`
	// Incident (2026-07-13) carries a route incident update for the
	// dashboard's diagnose entry. Type="incident_update" identifies
	// this variant on the wire. The body is sanitized — no tenant
	// id, no credential value, no full request body.
	Incident   *LiveIncidentUpdate `json:"incident,omitempty"`
	superDelta *LiveStreamDelta    `json:"-"` // attached to Delta during fanOut for super clients; not serialised directly
	// superTileDelta pairs with TileDelta the same way superDelta pairs with
	// Delta: the global/super-admin-scoped slim payload, chosen per client
	// inside fanOut and never serialised directly.
	superTileDelta *LiveStreamTileDelta `json:"-"`

	// LaneIDs carries the list of known lane IDs for idle_marker envelopes.
	// The frontend uses this to decide which lanes need idle tiles.
	LaneIDs []string `json:"lane_ids,omitempty"`

	// Queue (2026-08-13, V3.2 BE-A1) carries a dispatch queue snapshot for
	// the queue-perspective panel. Type="queue_snapshot" identifies this
	// variant. Optional — nil on envelopes that don't carry queue data.
	Queue *LiveQueueSnapshot `json:"queue,omitempty"`
	// QueuePresent distinguishes an envelope with no queue opinion from an
	// authoritative initial frame whose queue provider is absent. The latter
	// must clear a previous identity's queue rather than leave stale state.
	QueuePresent bool `json:"queue_present,omitempty"`

	// Nodes (2026-08-13, V3.2 BE-A4) carries the node status matrix for the
	// node-status panel. Sent in initial_data (full) and node_update (delta).
	// Optional — nil on envelopes that don't carry node data.
	Nodes []LiveNodeStatus `json:"nodes,omitempty"`
	// NodesPresent makes an authoritative empty node list visible on the wire
	// despite Nodes' omitempty tag.
	NodesPresent bool `json:"nodes_present,omitempty"`

	// RequestsPresent (2026-10-16 audit fix) makes an authoritative EMPTY
	// request replay visible on the wire despite Requests' omitempty tag.
	//
	// Requests has carried `omitempty` since the field was introduced, and
	// encoding/json drops BOTH a nil slice and a zero-length one. h.replay
	// returns nil,nil when there is no DB handle (live_stream_sse.go replay())
	// and otherwise a zero-length slice whenever the identity scope holds no
	// rows. So for every quiet tenant the initial_data frame went out with no
	// `requests` key at all.
	//
	// The frontend gate is `env.type === 'initial_data' && Array.isArray(env.requests)`
	// (web/src/composables/liveStreamStore.ts handleEnvelope). Array.isArray(undefined)
	// is false, so initialDataReceived was never set: awaitingInitialData /
	// streamAwaitingData / coldStartText stayed pinned to "正在连接 / 接收首批数据中"
	// indefinitely while the connection was open and later request frames
	// arrived normally, and the only recovery was unmount+remount, which repeats
	// the same handshake.
	//
	// QueuePresent / NodesPresent already solve this exact hazard for the two
	// sibling fields; Requests was the third field with the same shape and was
	// missed. This flag completes the set.
	RequestsPresent bool `json:"requests_present,omitempty"`

	// Action (OBS-BE2, V3.3-OBS 2026-08-15, 24号 §3) carries the
	// request_lifecycle payload: one flattened action object for a single
	// event, or an array for an aggregated batch frame. Per-action detail
	// attributes (24号 §2 的 detail 字段) are flattened to the top level of
	// each object so the frontend ActionEvent shape is satisfied without a
	// second wire DTO. Optional — nil on every other envelope type; older
	// clients that do not know "request_lifecycle" ignore the frame.
	Action any `json:"action,omitempty"`

	// ParentRequestID (OBS-BE2, 24号 §3) pairs with Request on child_request
	// frames (主从关系建立/更新： title/summary/sensitive_check/compression).
	// Optional — empty on every other envelope type.
	ParentRequestID string `json:"parent_request_id,omitempty"`

	// RouteTrace (2026-11-11) carries the routing decision chain for a request.
	// Type="route_trace" identifies this variant. Incremental updates are sent
	// as routing progresses (selecting → attempting → responding → done/failed).
	// Wire-safe: no sensitive data (credentials, internal IDs). Optional — nil
	// on envelopes that don't carry routing trace data. Older clients ignore it.
	RouteTrace *RouteTrace `json:"route_trace,omitempty"`

	// StageTree (2026-11-16) carries the complete pipeline stage visualization
	// for a request. Type="stage_tree" identifies this variant. Sent incrementally
	// as the request progresses through pipeline stages (auth → provider → reply).
	// Derived from RouteTrace but includes all pipeline stages, not just routing.
	// Wire-safe: sanitized, no secrets. Optional — nil when not applicable.
	StageTree *StageTreeFrame `json:"stage_tree,omitempty"`
}

// LiveQueueSnapshot is the wire shape of a dispatch queue snapshot pushed
// to the frontend queue-perspective panel. It mirrors dispatch's Tier-1
// (model) and Tier-2 (credential) queue depths plus the dispatch gate state.
// Kept as a local struct to avoid an admin → dispatch import cycle.
//
// Pipeline + SourceVersion (V3.3-OBS OBS-BE3, 2026-08-15) promote the §4
// contract (docs/会话优化v3/13 号) pipeline layer from TARGET to CURRENT.
// Both are optional (omitempty): absent when dispatch is disabled or the
// collector is unwired. When present, Depth/InFlight of 0 is a real zero;
// waitingMsP50/P95 are absent (not 0) when the ring window has no sample.
type LiveQueueSnapshot struct {
	Enabled       bool                    `json:"enabled"`
	Wired         bool                    `json:"wired"`
	SourceVersion int64                   `json:"sourceVersion,omitempty"`
	Pipeline      *LiveQueuePipelineStats `json:"pipeline,omitempty"`
	Models        []LiveQueueLaneSnapshot `json:"models"`
	Credentials   []LiveQueueLaneSnapshot `json:"credentials"`
}

// LiveQueuePipelineStats is the aggregate pipeline-layer view of one
// queue_snapshot tick (V3.3-OBS OBS-BE3):
//
//   - depth:        requests admitted to the pipeline but not yet forwarded
//     (Σ Tier-1 model queue depth + Σ Tier-2 credential queue depth)
//   - waitingMsP50/P95: nearest-rank p50/p95 of T0→T6 total queue wait over
//     the most recent ≤200 completed requests (ring window);
//     omitted when no valid sample exists
//   - inFlight:     requests past governor admission currently being forwarded
//   - degraded:     any forwarder governor disabled (un-paced) or an overflow
//     (queue full / pace timeout) since the previous tick
type LiveQueuePipelineStats struct {
	Depth        int64  `json:"depth"`
	WaitingMsP50 *int64 `json:"waitingMsP50,omitempty"`
	WaitingMsP95 *int64 `json:"waitingMsP95,omitempty"`
	InFlight     int64  `json:"inFlight"`
	Degraded     bool   `json:"degraded"`
}

// LiveQueueLaneSnapshot is one queue lane (a model queue or a credential queue).
type LiveQueueLaneSnapshot struct {
	Model      string `json:"model,omitempty"`
	Credential int    `json:"credential,omitempty"`
	Mode       string `json:"mode,omitempty"`
	Depth      int64  `json:"depth"`
	Limit      int64  `json:"limit,omitempty"`
	Full       bool   `json:"full,omitempty"`
}

// LiveNodeStatus is the wire shape of one supplier node's status for the
// homepage node-status matrix. It is a PROJECTION of the credentialhealth /
// circuit / quota state (ADR-V3-103: those packages remain the single source
// of truth — this struct only carries what the UI needs).
type LiveNodeStatus struct {
	CredentialID      int    `json:"credential_id"`
	CredentialLabel   string `json:"credential_label,omitempty"`
	ProviderID        int    `json:"provider_id,omitempty"`
	ProviderCode      string `json:"provider_code,omitempty"`
	CircuitState      string `json:"circuit_state,omitempty"`
	AvailabilityState string `json:"availability_state,omitempty"`
	QuotaState        string `json:"quota_state,omitempty"`
	HealthStatus      string `json:"health_status,omitempty"`
	ManualDisabled    bool   `json:"manual_disabled"`
	InFlight          int64  `json:"in_flight,omitempty"`
	LastLatencyMs     *int   `json:"last_latency_ms,omitempty"`
	LastError         string `json:"last_error,omitempty"`

	// OBS-BE4 (V3.3-OBS, 2026-08-15): disable-kind / cooldown projection,
	// sourced at snapshot time from the credentials row and the
	// credentialfpslot per-(credential, model) NodeState. All fields are
	// optional (omitempty): older clients ignore them, healthy nodes omit
	// them, and no state is stored here (ADR-V3-103 — projection only).
	//
	//   - FPDisabled:      any bound model is currently inside an fpslot
	//                      cooldown (Disabled && now < DisabledUntil)
	//   - FPDisabledUntil: the DisabledUntil of the most recent disable
	//                      (max LastDisabledAt across bound models)
	//   - DisableKind:     "manual" (manual_disabled) | "system"
	//                      (availability/quota/circuit degraded) | "" (ok)
	//   - SystemRecoverAt: earliest of DB availability_recover_at /
	//                      quota_recover_at / cooling_until
	//   - LastErrorAt:     most recent fpslot failure across bound models
	FPDisabled      *bool      `json:"fp_disabled,omitempty"`
	FPDisabledUntil *time.Time `json:"fp_disabled_until,omitempty"`
	DisableKind     string     `json:"disable_kind,omitempty"`
	SystemRecoverAt *time.Time `json:"system_recover_at,omitempty"`
	LastErrorAt     *time.Time `json:"last_error_at,omitempty"`

	// RawModels (2026-08-17, OBS-UI model-grouped nodes): 路由可见的原始模型
	// 名列表（credential_model_bindings JOIN provider_models 投影）。该字段
	// 决定"按模型分组显示可用节点"的能力：前端基于此建立
	// model → LiveNodeStatus[] 索引。不上报时按缺省隐藏，禁止零值冒充空数组。
	RawModels []string `json:"raw_models,omitempty"`
}

// LiveIncidentUpdate is the wire shape of a route incident update
// (see domains/routeincident.IncidentUpdate). It is duplicated here
// to keep admin's import surface clean and to keep the SSE contract
// decoupled from the domain types. The body is identical by
// convention; tests assert the field set.
type LiveIncidentUpdate struct {
	Type           string              `json:"type"`
	TenantID       string              `json:"-"`
	IncidentID     string              `json:"incident_id"`
	State          string              `json:"state"`
	FailureStreak  int                 `json:"failure_streak"`
	RecoveryStreak int                 `json:"recovery_streak"`
	Visible        bool                `json:"visible"`
	AffectedLanes  []AffectedLane      `json:"affected_lanes,omitempty"`
	LastError      *LiveSanitizedError `json:"last_error,omitempty"`
	RouteKey       LiveRouteKey        `json:"route_key"`
	UpdatedAt      time.Time           `json:"updated_at"`
}

// AffectedLane matches domains/routeincident.AffectedLane.
type AffectedLane struct {
	Dimension string `json:"dimension"`
	Value     string `json:"value"`
}

// LiveSanitizedError matches domains/routeincident.SanitizedError.
type LiveSanitizedError struct {
	Kind  string `json:"kind"`
	Stage string `json:"stage,omitempty"`
}

// LiveRouteKey is the sanitized projection of a route key. The
// tenant id is intentionally NOT serialised so the dashboard
// cannot accidentally surface a cross-tenant incident on the wrong
// user's screen.
type LiveRouteKey struct {
	Protocol     string `json:"endpoint_protocol"`
	Model        string `json:"model"`
	ProviderID   *int64 `json:"provider_id,omitempty"`
	CredentialID *int64 `json:"credential_id,omitempty"`
}

// LiveStreamHealth reports backend resource health for the dashboard.
// Sent as part of periodic keepalive / health_update envelopes so the
// frontend can warn operators when Redis (or other critical infra) is
// degraded.
type LiveStreamHealth struct {
	RedisConnected bool   `json:"redis_connected"`
	RedisError     string `json:"redis_error,omitempty"`
}

// providerCodeForSQL resolves providers.id → display name with a sensible fallback chain.
//
// IMPORTANT (2026-07-07): must reference providers.display_name (not providers.name).
// providers.name does not exist in sql/schema/01-schema.sql — pgx returns
// ERROR: column "name" does not exist (SQLSTATE 42703), which the caller
// silently treats as an empty result and the live stream dashboard then
// renders as "未知" / "未知供应商". The static regression test in
// live_stream_sse_test.go prevents accidental reverts of this column.
const providerCodeForSQL = `
		SELECT COALESCE(NULLIF(display_name, ''), NULLIF(catalog_code, ''), NULLIF(code, ''), '')
		FROM providers
		WHERE id = $1
	`

// providerCodeForCredentialSQL resolves credentials.id → provider display
// name via credentials → providers JOIN.
//
// IMPORTANT (2026-07-07): same constraint as providerCodeForSQL — must
// reference p.display_name, not p.name. See providerCodeForSQL doc.
const providerCodeForCredentialSQL = `
		SELECT COALESCE(NULLIF(p.display_name, ''), NULLIF(p.catalog_code, ''), NULLIF(p.code, ''), '')
		FROM credentials c
		JOIN providers p ON p.id = c.provider_id
		WHERE c.id = $1
	`

// 2026-08-23 (Agent C): credential label lookup for the request_lifecycle
// SSE channel. The dashboard tiles render "供应商+凭据" so each action's
// credential_label needs to be on the wire — the front-end store keeps a
// per-tenant cache populated from /api/credentials/monitor-summary, but
// the SSE path can race the cache fill on a fresh page load. Resolving
// here, server-side, makes the first frame self-sufficient.
//
// COALESCE keeps the column non-NULL so pgx can scan into a plain string
// without a sql.NullString dance. Empty labels stay empty (the frontend
// then falls back to "凭据 #ID").
const credentialLabelForSQL = `
		SELECT id, COALESCE(label, '')
		FROM credentials
		WHERE id = ANY($1)
	`

// providerCodeForSQLBody / providerCodeForCredentialSQLBody are plain
// copies used only by regression tests; the live code path uses the
// unindented constants above. The test asserts the SQL still references
// display_name so a future careless rename can't silently regress.
var (
	providerCodeForSQLBody           = providerCodeForSQL
	providerCodeForCredentialSQLBody = providerCodeForCredentialSQL
)

// LiveRequest is the minimal projection the dashboard swim lane needs.
// Fields are nullable to match the database shape — clients render "—"
// when a value is missing.
type LiveRequest struct {
	Type      string `json:"type,omitempty"` // "request" | "idle_marker"
	RequestID string `json:"request_id"`
	Ts        string `json:"ts"`
	TenantID  string `json:"tenant_id"`
	// GwSessionID is the LLM-Gateway session id (_request_logs.gw_session_id)
	// if the request was sent through a session. Empty when the request
	// is one-off (e.g. a /v1/chat/completions call without a session).
	GwSessionID      string `json:"gw_session_id,omitempty"`
	Model            string `json:"model"`          // Standard model name (canonical preferred; 2026-07-16: outbound-only as last-resort fallback so tile matches the dimension key)
	CanonicalName    string `json:"canonical_name"` // Standard model name for aggregation (canonical_name in DB)
	ModelCategory    string `json:"model_category"`
	ProviderCode     string `json:"provider_code"`
	Status           string `json:"status"`
	LatencyMs        *int   `json:"latency_ms,omitempty"`
	PromptTokens     *int   `json:"prompt_tokens,omitempty"`
	CompletionTokens *int   `json:"completion_tokens,omitempty"`
	TotalTokens      *int   `json:"total_tokens,omitempty"`
	// 2026-09-18: 缓存 token 投影（_request_logs.cache_read_tokens /
	// cache_write_tokens）。可空语义与其余 token 字段一致 —— 缺省渲染 "—"，
	// 禁止零值冒充（前端 tooltip 计算缓存命中率时以 null 跳过）。
	CacheReadTokens  *int     `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens *int     `json:"cache_write_tokens,omitempty"`
	CostUSD          *float64 `json:"cost_usd,omitempty"`
	ErrorKind        *string  `json:"error_kind,omitempty"`
	FailureStage     *string  `json:"failure_stage,omitempty"` // "gateway" | "upstream" — failure origin

	// 2026-07-13: 主动探测标记字段
	// IsProbe 由 entry.TaskType=='probe_triggered' 推断。
	// ProbeOrigin = "direct" / "gateway" / "scheduled"，目前仅 "direct"。
	// ProbeAttempt 是当前轮次 (1-5)。
	IsProbe        bool   `json:"is_probe,omitempty"`
	ProbeOrigin    string `json:"probe_origin,omitempty"`
	ProbeAttempt   int    `json:"probe_attempt,omitempty"`
	ClientProfile  string `json:"client_profile,omitempty"`
	IdentityHash   string `json:"identity_hash,omitempty"`
	CreditsCharged *int   `json:"credits_charged,omitempty"`
	// 2026-07-27: 客户端感知扩展。_request_logs_hot 写入后,SSE 推送
	// 给前端的实时请求流 tile,前端可按"客户端"筛选 + 显示。
	AgentName      string `json:"agent_name,omitempty"`
	AgentType      string `json:"agent_type,omitempty"`
	ClientProtocol string `json:"client_protocol,omitempty"`

	// 2026-08-13 (V3.2 BE-A3): 主从请求关联。
	// ParentRequestID 非空表示这是扩展请求（标题生成/总结/敏感词检查/压缩），
	// 挂在父请求下展示。RequestType 区分 main/title_gen/summary/sensitive_check/compression。
	// Children 仅在推送主请求时异步附带（深度≤3，循环保护），其余时候为 nil。
	ParentRequestID string         `json:"parent_request_id,omitempty"`
	RequestType     string         `json:"request_type,omitempty"`
	Children        []*LiveRequest `json:"children,omitempty"`

	// 2026-08-26: 凭据维度泳道（实时请求流"按凭据"分组的身份）。
	// CredentialID 是稳定身份；CredentialLabel 是显示名（凭据标签），
	// 空时由 liveStreamCredentialKey / 前端回退为 "凭据 #ID"。
	CredentialID    int    `json:"credential_id,omitempty"`
	CredentialLabel string `json:"credential_label,omitempty"`

	// 2026-10-28（live 拓扑·模型选择层表达轮）: 模型选择与压缩可观测字段。
	// 四个字段全部来自 telemetry.RequestLogEntry 的既有投影（不新增采集），
	// 只是此前没上 SSE —— 线上只有最终 canonical 模型，看不出「客户端要的
	// 是 auto 还是具体名字」「auto 按任务选了谁」「这条请求是否触发压缩」。
	//   ClientModel   客户端原始请求模型名（"auto" / 别名 / 具体名）；
	//   IsAutoRequest model=auto 的请求（handler 侧 post-auto 改写前打的标）；
	//   TaskType      auto 分类的任务类型（chat/reasoning/code/…）；
	//   TokenBand     会话滑窗压缩的**档位观测**（below/preliminary/forced）。
	//   Compressed    压缩层**实际改写**了出站体（2026-10-28 环回口径轮补）。
	//
	// ★ TokenBand ≠ 「触发过压缩」（2026-10-28 实测修正，211 生产 7 天读数）：
	//   band 只按**绝对 token 档位**分类（200k/400k），而滑窗压缩还有
	//   COUNT（消息数）/相对窗口（contextWindow×0.8）/IDLE 三个与档位无关的
	//   触发器——实测 4665 条实际压缩里 1069 条 band='below'；另有 80 条
	//   band 越线但 summary 失败且 trim 无收缩（档位越了，什么都没改成）。
	//   ⇒ 「这条请求被压缩了吗」必须看 Compressed，不能看 band。
	//
	// ★ Compressed 的判据 = compression_strategy ∉ {"", "delta_append"}：
	//   strategy 非空即压缩层改写了出站体（滑窗 LLM summary 环回 / memo 回放 /
	//   mechanical_trim / 4xx 恢复全族同一把尺）；delta_append 是会话增量
	//   组装不是压缩，排除（211 全量实测 0 条，排除是语义性的不是凑数）。
	// in_progress 预投影帧可能尚未携带（logCtx 后补）——optional 字段，
	// 缺省渲染成「未知」，禁止用零值冒充。
	ClientModel   string `json:"client_model,omitempty"`
	IsAutoRequest bool   `json:"is_auto_request,omitempty"`
	TaskType      string `json:"task_type,omitempty"`
	TokenBand     string `json:"token_band,omitempty"`
	Compressed    bool   `json:"compressed,omitempty"`

	// 2026-11-16（/live 阶段树 Phase 1）：上游协议。
	//
	// ★ 为什么必须上帧：缓存命中率的分母口径**取决于上游协议**
	//   （domains/streaming/usage.go 的 CacheTokenConvention）：
	//     · OpenAI 口径   prompt_tokens ⊇ cached_tokens      ⇒ 分母 = prompt
	//     · Anthropic 口径 input_tokens ∥ cache_read_input_tokens ⇒ 分母 = prompt + cache_read
	//   没有这个字段，前端只能给一个**混了两种口径的假命中率**
	//   （2026-10-06 真库事故同族：cache_read 是 prompt 的 25 倍、cost_usd 负数 1628 行）。
	//
	// 缺省 = 上游未上报 ⇒ 前端显示「—」而不是 0%。
	UpstreamProtocol string `json:"upstream_protocol,omitempty"`
}

// LiveStreamConfig controls hub behaviour. Zero values are safe and
// resolve to defaults in NewLiveStreamHub.
type LiveStreamConfig struct {
	BroadcastQueueSize            int
	InitialReplayLimit            int
	IdleThreshold                 time.Duration
	IdleTickInterval              time.Duration
	KeepaliveInterval             time.Duration
	RedisClient                   *redis.Client // optional: enables 1-hour Redis cache
	CachedSnapshotTTL             time.Duration // 淘汰阈值；零值 → 4h。可通过 LLM_GATEWAY_LIVE_STREAM_CACHED_TTL 覆盖
	CachedSnapshotCleanupInterval time.Duration // evict ticker 周期；零值 → 与 TTL 一致。可通过 LLM_GATEWAY_LIVE_STREAM_CACHED_CLEANUP_INTERVAL 覆盖
	SnapshotRefreshInterval       time.Duration // 全量快照推送间隔；零值 → 30min。可通过 LLM_GATEWAY_LIVE_STREAM_SNAPSHOT_REFRESH_INTERVAL 覆盖

	// ActionPollInterval (OBS-BE2) is the live-action poll tick against the
	// Redis LIST llmgw:live:actions. 零值 → 250ms; 两次 tick 之内聚合推送，
	// 满足 24号/27号 的 ≤500ms 端到端预算。
	ActionPollInterval time.Duration
	// ActionReplayLimit (OBS-BE2) is how many recent actions initial_data
	// replays after connect (24号 §4: 默认 200).
	ActionReplayLimit int
}

func (c *LiveStreamConfig) defaults() {
	if c.BroadcastQueueSize <= 0 {
		c.BroadcastQueueSize = 1024
	}
	if c.InitialReplayLimit <= 0 {
		c.InitialReplayLimit = liveStreamReplayLimit
	}
	if c.IdleThreshold <= 0 {
		c.IdleThreshold = LiveStreamIdleThreshold
	}
	if c.IdleTickInterval <= 0 {
		// Wave 3 B10 (2026-09-22): 5min → 1min so the no_traffic_1min
		// tier is actually observed; the scan is index-driven (方案C)
		// and cheap at this cadence.
		c.IdleTickInterval = 1 * time.Minute
	}
	if c.KeepaliveInterval <= 0 {
		c.KeepaliveInterval = 25 * time.Second
	}
	if c.CachedSnapshotTTL <= 0 {
		c.CachedSnapshotTTL = LiveStreamLaneRetention
	}
	if c.CachedSnapshotCleanupInterval <= 0 {
		c.CachedSnapshotCleanupInterval = c.CachedSnapshotTTL
	}
	if c.SnapshotRefreshInterval <= 0 {
		// 2026-07-27: Reconciled with the field-doc default and the production
		// caller. cmd/gateway/main.go passes 30m (or LLM_GATEWAY_LIVE_STREAM_
		// SNAPSHOT_REFRESH_INTERVAL) so this branch is a last-resort fallback
		// for direct construction without main.go. Previously this returned 2h,
		// contradicting both the field comment and the effective production
		// value — a stale value left over from an interim 2026-07-19 change.
		// 30m matches what actually runs and is what the frontend's snapshot
		// guard (now '<' instead of '<=') expects for periodic reconciliation.
		c.SnapshotRefreshInterval = 30 * time.Minute
	}
	if c.ActionPollInterval <= 0 {
		c.ActionPollInterval = defaultActionPollInterval
	}
	if c.ActionReplayLimit <= 0 {
		c.ActionReplayLimit = defaultActionReplayLimit
	}
}

// liveStreamClient is the per-connection state held by the hub. The
// write mutex serialises writes because http.Flusher is not
// concurrent-safe on the same ResponseWriter under the net/http stdlib.
type liveStreamClient struct {
	fl       http.Flusher
	w        http.ResponseWriter
	tenantID string
	isSuper  bool
	// Slim wire (2026-10-27): ?slim=1 opts the client into tile-granular
	// deltas (TileDelta instead of Delta). dims is the ?dims= subscription
	// (nil = all dimensions; empty set = none — queue-mode UIs). Legacy
	// clients keep the exact pre-slim wire.
	slim bool
	dims map[string]bool
	// wantProbe (2026-11-02 U2): ?probe=1 / ?lanes=…,probe 显式订探测频道。
	// 默认 false ⇒ 初始回放与实时 fan-out 都不下发 IsProbe tile（网络层
	// 隔离；前端 requestTypes 过滤不再是唯一闸门）。
	wantProbe bool
	writeMu   sync.Mutex
	closed    bool
	// Only queue_snapshot/node_update use this bounded, per-connection cache.
	// Protected by writeMu; a new connection always receives its first state.
	periodicState map[string][sha256.Size]byte
}

// LiveStreamSSEHub is the singleton fan-out point. Create one at
// startup, call Run() in a goroutine, and call HandleLiveStream on
// the admin mux. Producers call Publish() to fan a new request out.
type LiveStreamSSEHub struct {
	db    *pgxpool.Pool
	cfg   LiveStreamConfig
	store *LiveStreamRedisStore

	register   chan *liveStreamClient
	unregister chan *liveStreamClient
	broadcast  chan LiveRequest

	mu      sync.RWMutex
	clients map[*liveStreamClient]struct{}

	lastActivityMu sync.RWMutex
	lastActivity   time.Time

	// dataHorizonCanaries are bounded LOCAL terminal requests that should exist
	// in the session family. One canary per minute is enough to detect a stream
	// outage without retaining per-request state; keeping the recent window
	// prevents continuous traffic from perpetually replacing an immature canary.
	// Redis fan-out never updates this set, so another gateway cannot mask this
	// instance's mirror outage with unrelated fresh rows.
	dataHorizonCanaries []requestMirrorCanary

	// providerCache is a sync.Map of provider_id → catalog_code.
	// Populated lazily on first miss by ProviderCodeFor() so the
	// telemetry hot path can resolve a provider_id cheaply.
	providerCache sync.Map

	// 2026-08-23 (Agent C): credential label cache for the SSE
	// request_lifecycle channel. Populated lazily by CredentialLabelsFor()
	// (batched) / CredentialLabelFor() (single-id convenience). Values are
	// the raw credentials.label (no fallback chain — an empty string means
	// "no label configured" and the frontend keeps its "凭据 #ID"
	// fallback). Same sync.Map shape as providerCache so the access pattern
	// is consistent.
	credentialLabelCache sync.Map

	// modelFamilyCache is a sync.Map of model → vendor.
	// Populated lazily by ModelVendorFor() to resolve model vendor from
	// models_canonical.family → model_families.vendor.
	modelFamilyCache sync.Map

	// canonicalCache is a sync.Map of canonical_id → canonical_name.
	// Populated lazily by CanonicalNameFor() so live stream can display
	// model names by their standard/canonical identity rather than the
	// credential-level outbound name, enabling proper aggregation in the
	// model dimension view (same canonical model from different credentials
	// should appear in one lane, not scattered across multiple lanes).
	canonicalCache sync.Map

	stopCh   chan struct{}
	stopOnce sync.Once

	// cachedSnapshot holds the last-known snapshot per tenant so broadcast
	// can compute a delta instead of sending the full snapshot every time.
	// Each entry carries a lastAccessed timestamp for periodic cleanup of
	// stale tenants (prevents unbounded memory growth).
	cachedSnapshotMu sync.RWMutex
	cachedSnapshot   map[string]*cachedSnapshotEntry // key = tenantID
	// 2026-08-25: per-scope snapshot throttle. broadcast 路径里每个 SSE 事件
	// 都会触发 computeScopeDelta(原设计 bug); 在 154 网关 8k req/min 下每秒
	// 调用 SnapshotFromDimensionQueues 数百次, 制造 ZRevRange 慢查询风暴.
	// 改为最小刷新间隔 (默认 2s, env LLM_GATEWAY_LIVE_STREAM_SNAPSHOT_MIN_INTERVAL):
	// 在窗口内复用上一次成功的 delta (delta 缓存), 不重复跑 Redis pipeline.
	lastSnapshotAtMu    sync.RWMutex
	lastSnapshotAt      map[string]time.Time       // key = scope.cacheKey
	lastDeltaByScope    map[string]*scopeDeltaPair // 上次成功的 delta 缓存 (供节流命中时复用; legacy + slim 双格式)
	lastDeltaMu         sync.RWMutex
	snapshotMinInterval time.Duration // 最小刷新间隔; 0 禁用节流

	// 2026-08-26: 快照终态 overlay 节流。"请求已完成但 tile 卡在 in_progress"
	// 修复第 3 环：每个 scope 至多每 60s 对 in_progress 卡死 tile 做一次
	// DB _request_logs 状态对账（详见 overlaySnapshotTerminalStatuses）。
	terminalOverlayMu sync.Mutex
	terminalOverlayAt map[string]time.Time // key = scope.cacheKey（初始帧用连接级 key）
	// 淘汰阈值统一使用 cfg.CachedSnapshotTTL，不再单独维护字段。

	// Metrics (added 2026-07-03 for monitoring)
	totalConnections              int64 // 累计连接数
	totalDisconnections           int64 // 累计断开数
	authFailures                  int64 // 认证失败次数
	broadcastCount                int64 // 广播消息数
	broadcastDrops                int64 // 广播队列满丢弃数
	cachedSnapshotBaselinePresent int64 // computeScopeDelta 时已有 delta baseline
	cachedSnapshotBaselineAbsent  int64 // computeScopeDelta 时尚无 delta baseline
	cachedSnapshotEmptySkips      int64 // 读出空 snapshot 触发早返的次数
	cachedSnapshotDegradedSkips   int64 // 读出残缺 snapshot（total 远低于 cached）触发丢弃的次数
	cachedSnapshotEvictions       int64 // evictStaleCachedSnapshots 累计清掉的 entry 数
	cachedSnapshotThrottleHits    int64 // 2026-08-25: 节流命中, 复用 lastDeltaByScope 跳过 Redis pipeline

	// lastHealth tracks the previous Redis health state so we only
	// broadcast a health_update envelope when the state changes.
	lastHealthMu sync.RWMutex
	lastHealth   *LiveStreamHealth

	// 2026-07-13: route-incident updates ride their own channel
	// so a burst of incidents cannot starve the per-request feed.
	// Initialised lazily on the first PublishIncidentUpdate call so
	// deployments that never wire the diagnose feature pay nothing.
	incidentMu       sync.Mutex
	incidentUpdateCh chan LiveStreamEnvelope
	incidentDrops    atomic.Int64

	// queueSnapshotProvider (2026-08-13, V3.2 BE-A1) supplies live dispatch
	// queue snapshots for the queue-perspective panel. Injected from
	// cmd/gateway (which owns the dispatch.Pipeline) via SetQueueSnapshotProvider
	// to avoid an admin → dispatch import cycle. nil disables queue_snapshot pushes.
	queueSnapshotMu       sync.RWMutex
	queueSnapshotProvider func() *LiveQueueSnapshot

	// nodeStatusProvider (2026-08-13, V3.2 BE-A4) supplies the node status
	// matrix for the homepage node-status panel. Injected from cmd/gateway
	// (which owns credentialhealth/circuit) via SetNodeStatusProvider to
	// avoid an import cycle. nil disables node pushes.
	nodeStatusMu       sync.RWMutex
	nodeStatusProvider func() []LiveNodeStatus

	// routeTraceStore (2026-11-11) tracks active route traces for dynamic
	// routing visualization. Cleaned up periodically to bound memory usage.
	routeTraceStore *RouteTraceStore

	// OBS-BE2 (V3.3-OBS, 2026-08-15): request_lifecycle action consumption
	// state. See live_stream_lifecycle.go — the hot-path emitter
	// (internal/liveactions) is untouched; the hub only READS the bounded
	// Redis LIST and fans filtered batches out to SSE clients.
	actionMu          sync.Mutex
	actionCursor      string               // unique key of the newest processed action entry ("" = 未消费)
	actionTenantIndex *lruCache            // request_id → tenant (LRU-bounded ownership index, 2026-08-27 P1 fix)
	actionTenantMiss  map[string]time.Time // negative cache for unresolved lookups
	actionsDelivered  int64
	actionScanErrors  int64

	// instanceID is a per-hub random tag stamped onto every Redis pub/sub
	// notify we emit. The same hub subscribes to the channel, so without
	// this tag it would re-enqueue its OWN publishes as if they came from a
	// remote instance, doubling every child_request frame. A notify carrying
	// our own instanceID is ignored; payloads with no tag (older payloads /
	// other writers) and tags from other instances are still processed.
	instanceID string

	// 2026-08-25 (fix-154, SSE Hub 异步化): 主循环慢操作外移到 worker,
	// 详见 live_stream_async.go 文件头。
	//
	// actionTrigger 是 cap-1 的触发 chan: 主循环的 actionTicker case 只做
	// 非阻塞投递 (triggerActionPoll), worker 忙时 tick 合并 —— pollLiveActions
	// 每次 LRANGE 最新 500 条 + cursor 推进, 下一 tick 自然追赶。
	actionTrigger chan struct{}
	// actionWorkerDone 由 runActionWorker 退出时 close, Stop 有界 join 用。
	actionWorkerDone chan struct{}
	// recordQueue 承载 Publish 移交的 store.Record 写入 (本地广播先行),
	// 单个 drainer goroutine FIFO 消费。
	recordQueue chan LiveRequest
	// recordDrainerDone 由 runRecordDrainer 退出时 close, Stop 有界 join 用。
	recordDrainerDone chan struct{}
	// recordDrops 统计 recordQueue 满时的丢弃 (Redis 持续慢的背压信号)。
	recordDrops atomic.Int64
	// asyncMu 保护两个 started 标记与对应 done chan 的可见性: Run 启动
	// worker、Stop join worker、Publish 检查 drainer 三方在此竞争。
	asyncMu              sync.Mutex
	actionWorkerStarted  bool
	recordDrainerStarted bool

	// credentialLabelsQuery (2026-08-25): CredentialLabelsFor 的查询缝,
	// 默认指向 queryCredentialLabels (原内联 SQL 抽出)。测试可注入慢查询
	// /错误以验证 lifecycle 广播不被 DB 抖动阻塞; 字段为 nil 时回退默认
	// 实现 —— 手工构造 (零值) 的 hub 也安全。
	credentialLabelsQuery func(ctx context.Context, ids []int) (map[int]string, error)
}

// cachedSnapshotEntry is one tenant's cached snapshot plus its last-access
// timestamp (drives periodic eviction of stale tenants).
type cachedSnapshotEntry struct {
	snapshot     *LiveStreamSnapshot
	lastAccessed time.Time
}

// SetQueueSnapshotProvider injects the dispatch queue snapshot source.
// Called once from cmd/gateway after the dispatch pipeline is wired.
// The provider is invoked on each queue tick; it must be cheap and non-blocking.
func (h *LiveStreamSSEHub) SetQueueSnapshotProvider(p func() *LiveQueueSnapshot) {
	h.queueSnapshotMu.Lock()
	h.queueSnapshotProvider = p
	h.queueSnapshotMu.Unlock()
}

// queueSnapshot reads the current queue projection. It is shared by the
// periodic fan-out and the initial SSE envelope so newly connected dashboards
// do not wait for the next ticker cycle.
func (h *LiveStreamSSEHub) queueSnapshot() *LiveQueueSnapshot {
	h.queueSnapshotMu.RLock()
	provider := h.queueSnapshotProvider
	h.queueSnapshotMu.RUnlock()
	if provider == nil {
		return nil
	}
	return provider()
}

// fanOutQueueSnapshot reads the current dispatch queue snapshot and broadcasts
// it as a queue_snapshot envelope. No-op when no provider is wired.
func (h *LiveStreamSSEHub) fanOutQueueSnapshot() {
	snap := h.queueSnapshot()
	if snap == nil {
		return
	}
	h.fanOut(LiveStreamEnvelope{
		Type:         "queue_snapshot",
		Timestamp:    time.Now().UTC(),
		Queue:        snap,
		QueuePresent: true,
	})
}

// SetNodeStatusProvider injects the node status matrix source.
// Called once from cmd/gateway after credentialhealth/circuit are wired.
// The provider is invoked on each node tick; it must be cheap and non-blocking.
func (h *LiveStreamSSEHub) SetNodeStatusProvider(p func() []LiveNodeStatus) {
	h.nodeStatusMu.Lock()
	h.nodeStatusProvider = p
	h.nodeStatusMu.Unlock()
}

func (h *LiveStreamSSEHub) nodeStatusSnapshot() []LiveNodeStatus {
	h.nodeStatusMu.RLock()
	provider := h.nodeStatusProvider
	h.nodeStatusMu.RUnlock()
	if provider == nil {
		return nil
	}
	return provider()
}

// fanOutNodeUpdate reads the current node status matrix and broadcasts it as
// a node_update envelope. No-op when no provider is wired.
func (h *LiveStreamSSEHub) fanOutNodeUpdate() {
	nodes := h.nodeStatusSnapshot()
	if nodes == nil {
		return
	}
	h.fanOut(LiveStreamEnvelope{
		Type:         "node_update",
		Timestamp:    time.Now().UTC(),
		Nodes:        nodes,
		NodesPresent: true,
	})
}

// NewLiveStreamSSEHub constructs a hub. The caller MUST call Run()
// once in its own goroutine before the hub accepts traffic.
func NewLiveStreamSSEHub(db *pgxpool.Pool, cfg LiveStreamConfig) *LiveStreamSSEHub {
	cfg.defaults()
	h := &LiveStreamSSEHub{
		db:         db,
		cfg:        cfg,
		store:      NewLiveStreamRedisStore(cfg.RedisClient),
		register:   make(chan *liveStreamClient, 16),
		unregister: make(chan *liveStreamClient, 16),
		broadcast:  make(chan LiveRequest, cfg.BroadcastQueueSize),
		clients:    make(map[*liveStreamClient]struct{}),
		// 2026-10-15：零值初始化——lastActivity 语义改为「本进程最后一次
		// 广播请求」的真实值，而不是「hub 创建时刻」。data_horizon 的断流
		// 判据（admin/data_horizon.go）把零值读作「无流量信号」；用创建
		// 时刻冒充信号会让空闲网关在每次重启后的近期窗内被误判 stale。
		lastActivity:        time.Time{},
		stopCh:              make(chan struct{}),
		cachedSnapshot:      make(map[string]*cachedSnapshotEntry),
		lastSnapshotAt:      make(map[string]time.Time),
		lastDeltaByScope:    make(map[string]*scopeDeltaPair),
		terminalOverlayAt:   make(map[string]time.Time),
		snapshotMinInterval: defaultLiveStreamSnapshotMinInterval,
		actionTenantIndex:   newLRUCache(actionTenantIndexCap), // 2026-08-27 P1 fix: use LRU instead of random eviction
		actionTenantMiss:    make(map[string]time.Time),
		instanceID:          generateLiveStreamInstanceID(),
		// 2026-08-25 (fix-154): 异步化基础设施。actionTrigger cap=1 ——
		// 主循环非阻塞投递, worker 忙时 tick 合并; recordQueue cap 见
		// live_stream_async.go 的 recordQueueCapacity。done chan 由各自
		// worker 启动时创建 (startActionWorker / startRecordDrainer),
		// Run 未调用时保持 nil, Stop 的 join 据此跳过。
		actionTrigger:   make(chan struct{}, 1),
		recordQueue:     make(chan LiveRequest, recordQueueCapacity),
		routeTraceStore: NewRouteTraceStore(), // 2026-11-11: dynamic routing visualization
	}
	// 查询缝默认指向真实 DB 实现; 构造完成后再挂, 避免构造期内自引用。
	h.credentialLabelsQuery = h.queryCredentialLabels
	return h
}

// generateLiveStreamInstanceID returns a short random per-hub tag used to
// de-duplicate our own Redis pub/sub notifies. Encoded as 8 hex chars from
// crypto rand to avoid collisions across restarts. Mirrors newFreePoolInstanceID.

// SetSnapshotMinInterval overrides the per-scope snapshot throttle. Set to 0
// to disable throttling (each broadcast always calls SnapshotFromDimensionQueues).
// 2026-08-25: 节流, 默认 2s; 调小会更敏感但增加 Redis 压力.
func (h *LiveStreamSSEHub) SetSnapshotMinInterval(d time.Duration) {
	h.snapshotMinInterval = d
	slog.Info("live stream: snapshot min interval set", "interval", d.String())
}

// generateLiveStreamInstanceID returns a short random per-hub tag used to
// de-duplicate our own Redis pub/sub notifies. Encoded as 8 hex chars from
// crypto rand to avoid collisions across restarts. Mirrors newFreePoolInstanceID.
func generateLiveStreamInstanceID() string {
	var b [4]byte
	if _, err := cryptoRand.Read(b[:]); err != nil {
		return fmt.Sprintf("h-%d", time.Now().UnixNano())
	}
	return fmt.Sprintf("h-%s", hex.EncodeToString(b[:]))
}

// tryRegister sends the client to the hub without ever blocking the HTTP
// handler goroutine: when the run loop is wedged by a slow client or the
// hub is stopping, a bare `h.register <- c` send would leak the whole SSE
// connection handler (goroutine + socket) forever.
func (h *LiveStreamSSEHub) tryRegister(client *liveStreamClient, ctx context.Context) bool {
	t := time.NewTimer(3 * time.Second)
	defer t.Stop()
	select {
	case h.register <- client:
		return true
	case <-h.stopCh:
		return false
	case <-ctx.Done():
		return false
	case <-t.C:
		slog.Warn("live stream hub register timed out; run loop wedged")
		return false
	}
}

// Run drives the hub event loop. Blocks until Stop() is called.
func (h *LiveStreamSSEHub) Run() {
	if h.store != nil && h.cfg.RedisClient != nil {
		go h.runRedisSubscriber()
	}

	// 2026-08-25 (fix-154, SSE Hub 异步化): 慢操作 worker 先于主循环启动。
	// action worker 承接 pollLiveActions 整条链 (含 CredentialLabelsFor 的
	// 500ms DB 批量查询), record drainer 承接 Publish 的 store.Record ——
	// 主循环从此只做非阻塞投递, DB/Redis 抖动不再阻塞注册/注销与普通
	// request 广播。Stop() 会 close(stopCh) 并有界 join 这两个 worker。
	h.startActionWorker()
	h.startRecordDrainer()

	idleTicker := time.NewTicker(h.cfg.IdleTickInterval)
	keepaliveTicker := time.NewTicker(h.cfg.KeepaliveInterval)
	// evict ticker 周期默认跟随 CachedSnapshotTTL，但可被独立放宽——
	// 拆开避免 TTL > TTL 时 ticker 也被放大导致过期 entry 滞留。
	cacheCleanupTicker := time.NewTicker(h.cfg.CachedSnapshotCleanupInterval)
	healthTicker := time.NewTicker(30 * time.Second) // Redis health check interval
	snapshotRefreshTicker := time.NewTicker(h.cfg.SnapshotRefreshInterval)
	queueTicker := time.NewTicker(2 * time.Second) // V3.2 BE-A1: queue snapshot push interval
	nodeTicker := time.NewTicker(2 * time.Second)  // V3.2 BE-A4: node status push interval
	// OBS-BE2: live action poll tick. Two consecutive ticks bound the
	// end-to-end latency (poll interval + one tick of aggregation) inside
	// the ≤500ms budget from 27号 §3.
	actionTicker := time.NewTicker(h.cfg.ActionPollInterval)
	// 2026-11-11: route trace cleanup ticker. Clean up stale route traces
	// every 5 minutes to prevent unbounded memory growth.
	routeTraceCleanupTicker := time.NewTicker(5 * time.Minute)
	defer idleTicker.Stop()
	defer keepaliveTicker.Stop()
	defer cacheCleanupTicker.Stop()
	defer healthTicker.Stop()
	defer snapshotRefreshTicker.Stop()
	defer queueTicker.Stop()
	defer nodeTicker.Stop()
	defer actionTicker.Stop()
	defer routeTraceCleanupTicker.Stop()

	// Emit initial health status immediately so freshly-connected
	// clients do not have to wait 30s to learn about Redis state.
	h.checkAndBroadcastHealth()

	for {
		select {
		case <-h.stopCh:
			h.closeAll()
			return
		case c := <-h.register:
			h.mu.Lock()
			h.clients[c] = struct{}{}
			h.mu.Unlock()
			atomic.AddInt64(&h.totalConnections, 1)
		case c := <-h.unregister:
			h.mu.Lock()
			if _, ok := h.clients[c]; ok {
				delete(h.clients, c)
			}
			h.mu.Unlock()
			atomic.AddInt64(&h.totalDisconnections, 1)
		case req := <-h.broadcast:
			h.lastActivityMu.Lock()
			h.lastActivity = time.Now()
			h.lastActivityMu.Unlock()
			atomic.AddInt64(&h.broadcastCount, 1)
			// Compute BOTH scopes so super-admin and tenant-admin clients each
			// receive a delta consistent with their own view. Previously a
			// single tenant-scoped snapshot was fanned out to everyone, which
			// caused super-admin lanes to flicker/disappear as different
			// tenants' requests alternately overwrote the shared cache.
			// The super-scope delta is only computed when at least one
			// super-admin client is connected (avoids 2x Redis reads when no
			// super admin is watching).
			tenantID := normalizeLiveStreamTenant(req.TenantID)
			hasSuperClient := h.hasSuperClient()
			var tenantDeltas, superDeltas scopeDeltaPair
			if h.store != nil {
				// 2026-07-23: 修复实时流只显示 1 个泳道的 bug。
				// 原来用 200ms 超时，但 SnapshotFromDimensionQueues 内部需要
				// SCAN 多次迭代 + 27+ 个 pipeline 读，200ms 不够，导致
				// SCAN 第一次返回后 ctx 已超时，所有后续 SCAN/Pipeline 失败。
				// 2026-08-04 (方案B): 读取已 pipeline 化（2 次 RTT），超时从 2s
				// 放宽到 liveStreamSnapshotReadTimeout(5s)，避免远程共享 Redis
				// 下 ~40% 的读取被 deadline 截断导致泳道跳动。
				ctx, cancel := context.WithTimeout(context.Background(), liveStreamSnapshotReadTimeout)
				tenantDeltas = h.computeScopeDeltas(ctx, tenantID, false)
				if hasSuperClient {
					superDeltas = h.computeScopeDeltas(ctx, "", true)
				}
				cancel()

				// 2026-07-21: 详细日志记录每次推送的delta内容
				if tenantDeltas.legacy != nil {
					h.logDeltaDetails("tenant", tenantID, req.RequestID, tenantDeltas.legacy)
				}
				if superDeltas.legacy != nil {
					h.logDeltaDetails("super", "", req.RequestID, superDeltas.legacy)
				}
				// 2026-07-21: 当 delta 为 nil 但 store 可用时记录 warning，
				// 帮助诊断"流不更新"类问题（空 snapshot / Redis 队列过期等）。
				if tenantDeltas.legacy == nil || (hasSuperClient && superDeltas.legacy == nil) {
					slog.Warn("live stream: scope delta nil, request may not appear in swim lanes",
						"request_id", req.RequestID,
						"tenant_id", tenantID,
						"has_super_client", hasSuperClient,
						"empty_skips", atomic.LoadInt64(&h.cachedSnapshotEmptySkips))
				}
			}
			h.fanOut(LiveStreamEnvelope{
				Type:           "request",
				Timestamp:      time.Now().UTC(),
				Request:        &req,
				Delta:          tenantDeltas.legacy,
				TileDelta:      tenantDeltas.slim,
				superDelta:     superDeltas.legacy,
				superTileDelta: superDeltas.slim,
			})
			// OBS-BE2: every streamed request teaches the lifecycle filter
			// its tenant (action events themselves carry no tenant id), and
			// child/extended requests additionally get a child_request frame.
			h.rememberActionTenant(req.RequestID, tenantID)
			if req.ParentRequestID != "" {
				h.fanOutChildRequest(req)
			}
		case <-actionTicker.C:
			// 2026-08-25 (fix-154): 非阻塞投递给 action worker。此前这里
			// 同步执行 pollLiveActions —— 冷缓存时 CredentialLabelsFor 的
			// 500ms DB 批量查询 (叠加 actionReadTimeout 2s) 会把整个主循环
			// 卡住最长 ~2.5s, 普通 request 广播全部排队。worker 忙时本次
			// tick 被合并: pollLiveActions 每 tick LRANGE 最新 500 条并按
			// cursor 推进, 下一次触发自然追赶, at-least-once 语义由前端
			// (request_id, seq) 去重兜底。
			h.triggerActionPoll()
		case <-idleTicker.C:
			h.maybeEmitIdleMarker()
		case <-keepaliveTicker.C:
			h.fanOutKeepalive()
		case <-cacheCleanupTicker.C:
			h.evictStaleCachedSnapshots()
			// 2026-08-29: 这 4 个 sync.Map 是懒加载 + 永不过期 (Store on miss,
			// 从无 Delete/Range 淘汰), 随 catalog 规模只增不减。虽然按 catalog
			// 基数有界, 但在 245 3.5G/3G-cgroup 主机上仍属于无谓的常驻内存。
			// 复用清理 ticker 周期性 Clear, 下次访问重新查 DB (catalog 稳定,
			// 重查代价极低), 防止其无限常驻。
			h.evictStaleLabelCaches()
		case <-healthTicker.C:
			h.checkAndBroadcastHealth()
		case <-snapshotRefreshTicker.C:
			h.PushFullSnapshots()
		case <-queueTicker.C:
			h.fanOutQueueSnapshot()
		case <-nodeTicker.C:
			h.fanOutNodeUpdate()
		case <-routeTraceCleanupTicker.C:
			// 2026-11-11: Clean up route traces older than 10 minutes.
			// Route traces are short-lived (request duration + small buffer)
			// and this prevents unbounded memory growth.
			removed := h.routeTraceStore.Cleanup(10 * time.Minute)
			if removed > 0 {
				slog.Debug("route trace cleanup", "removed", removed, "remaining", h.routeTraceStore.Len())
			}
		}
	}
}

// liveStreamScope identifies one cache/subscription scope. The tenant is
// normalized once so Redis reads and in-memory baselines cannot diverge for
// "" and "default".
type liveStreamScope struct {
	cacheKey string
	tenantID string
	isSuper  bool
}

func newLiveStreamScope(tenantID string, isSuper bool) liveStreamScope {
	if isSuper {
		return liveStreamScope{
			cacheKey: "scope:super",
			isSuper:  true,
		}
	}

	tenantID = normalizeLiveStreamTenant(tenantID)
	return liveStreamScope{
		cacheKey: "scope:tenant:" + tenantID,
		tenantID: tenantID,
	}
}

// Degraded-snapshot detection thresholds (方案A).
// SnapshotFromDimensionQueues can return a partial snapshot when its context
// deadline fires mid-scan (remaining dimension queues are skipped). Such a
// degraded read has a far smaller Summary.Total than the real state. To avoid
// pushing the shrunken lanes to the dashboard (the "swim lane jumps 20↔3"
// symptom), computeScopeDelta drops a snapshot whose total falls below
// threshold_pct % of the cached baseline, provided the baseline itself is at
// least minBaseline (so the check only arms after steady state, not cold start).
const (
	degradedSnapshotMinBaseline  = 20
	degradedSnapshotThresholdPct = 40
)

// liveStreamSnapshotReadTimeout bounds how long computeScopeDelta may spend
// reading a full snapshot from Redis. SnapshotFromDimensionQueues pipelines
// its reads (方案B), so even against a remote shared Redis a full scan of ~40
// dimension queues + their detail fetches finishes well within this budget.
// 5s is ample headroom; the previous 2s was the root cause of ~40% of reads
// being truncated by a context deadline (production logs 2026-08-04).
const liveStreamSnapshotReadTimeout = 5 * time.Second

// 2026-08-25: broadcast 路径里每个 SSE 事件都会触发 computeScopeDelta, 在高流量
// 网关 (154, 8k req/min) 下每秒数百次 SnapshotFromDimensionQueues 调用 →
// Redis ZRevRange 慢查询风暴 + gateway CPU. 最小刷新间隔内复用上次成功的 delta.
// 0 表示禁用节流 (回滚开关).
// 可通过 LLM_GATEWAY_LIVE_STREAM_SNAPSHOT_MIN_INTERVAL 覆盖.
const defaultLiveStreamSnapshotMinInterval = 2 * time.Second

// computeScopeDelta reads a fresh snapshot for the given scope
// (tenantID="" + isSuper=true for the global view, or tenantID+false
// for a tenant view) and returns the delta against the cached snapshot
// for that scope. It NEVER overwrites the cache with an empty snapshot:
// when Redis is momentarily empty we keep the last good snapshot so a
// transient Redis hiccup cannot blank out every client's lanes (the
// root cause of the "queues disappear, come back on refresh" bug).
//
// scopeDeltaPair carries both wire formats for one scope tick: the legacy
// whole-lane delta and the slim tile-granular delta, both derived from the
// same (baseline → new) snapshot pair so the two formats can never disagree.
// slim is computed alongside legacy at negligible cost (pure in-memory diff
// of snapshots already resident in the cache).
type scopeDeltaPair struct {
	legacy *LiveStreamDelta
	slim   *LiveStreamTileDelta
}

// computeScopeDelta returns the legacy whole-lane delta for the scope.
// Slim-aware callers should use computeScopeDeltas.
func (h *LiveStreamSSEHub) computeScopeDelta(ctx context.Context, tenantID string, isSuper bool) *LiveStreamDelta {
	return h.computeScopeDeltas(ctx, tenantID, isSuper).legacy
}

// computeScopeDeltas is the shared engine behind computeScopeDelta; the
// returned pair always describes the same snapshot transition.
func (h *LiveStreamSSEHub) computeScopeDeltas(ctx context.Context, tenantID string, isSuper bool) scopeDeltaPair {
	if h.store == nil {
		return scopeDeltaPair{}
	}
	scope := newLiveStreamScope(tenantID, isSuper)

	// 2026-08-25: per-scope snapshot throttle. broadcast 路径里每个 SSE 事件
	// 都会调用本函数, 在 154 网关 8k req/min 下每秒跑数百次
	// SnapshotFromDimensionQueues → Redis ZRevRange 慢查询风暴.
	// 节流命中: 复用上次成功的 delta 缓存, 不重复跑 Redis pipeline.
	// 注意 Summary/Lanes 数据略陈旧 (≤ interval), 这是有意的取舍:
	// dashboard 接受 sub-second 延迟换 gateway CPU + Redis 压力骤降.
	if h.snapshotMinInterval > 0 {
		h.lastSnapshotAtMu.RLock()
		lastAt, hasLast := h.lastSnapshotAt[scope.cacheKey]
		h.lastSnapshotAtMu.RUnlock()
		if hasLast && time.Since(lastAt) < h.snapshotMinInterval {
			h.lastDeltaMu.RLock()
			cachedDelta := h.lastDeltaByScope[scope.cacheKey]
			h.lastDeltaMu.RUnlock()
			if cachedDelta != nil {
				atomic.AddInt64(&h.cachedSnapshotThrottleHits, 1)
				return *cachedDelta
			}
			// 上次未成功 (cachedDelta==nil) — 仍要走完整路径,
			// 但不要再延后 lastSnapshotAt, 避免冷启时持续 skip.
		}
	}

	// Entering the scope refreshes an existing baseline before any Redis I/O.
	// This preserves the last known snapshot across a transient empty/error
	// read without creating entries for scopes that never produced a snapshot.
	h.cachedSnapshotMu.Lock()
	if entry := h.cachedSnapshot[scope.cacheKey]; entry != nil {
		entry.lastAccessed = time.Now()
		atomic.AddInt64(&h.cachedSnapshotBaselinePresent, 1)
	} else {
		atomic.AddInt64(&h.cachedSnapshotBaselineAbsent, 1)
	}
	h.cachedSnapshotMu.Unlock()

	// 2026-07-19: Use dimension-queue-based snapshot to fix swim lane flickering.
	// Read from dimension queues ensures each vendor/provider/model gets its
	// full 20-tile allocation regardless of traffic distribution in main queue.
	snapshot, err := h.store.SnapshotFromDimensionQueues(ctx, scope.tenantID, scope.isSuper)
	if err != nil {
		slog.Warn("live stream scope snapshot failed",
			"scope_tenant", scope.tenantID, "is_super", scope.isSuper, "err", err.Error())
		return scopeDeltaPair{}
	}
	if snapshot == nil || snapshot.Summary.Total == 0 {
		// Scope delta 走业务频道（wantProbe=false）：探测 tile 只经显式
		// ?probe=1 连接的初始回放 / request fan-out 下发，不进泳道 delta。
		if items, replayErr := h.replay(ctx, scope.tenantID, scope.isSuper, h.cfg.InitialReplayLimit, false); replayErr == nil && len(items) > 0 {
			snapshot = BuildLiveStreamSnapshot(items)
		} else if replayErr != nil {
			slog.Warn("live stream scope replay fallback failed",
				"scope_tenant", scope.tenantID, "is_super", scope.isSuper, "err", replayErr.Error())
		}
	}
	// Guard: do not let an empty snapshot overwrite a populated cache.
	// An empty read from Redis is treated as "no change" (return the
	// last delta is pointless; better to simply skip). This is what
	// stops a 200ms Redis stall from clearing every dashboard.
	if snapshot == nil || snapshot.Summary.Total == 0 {
		atomic.AddInt64(&h.cachedSnapshotEmptySkips, 1)
		slog.Warn("live stream: empty snapshot (no dimension data in Redis), skipping delta",
			"scope_tenant", scope.tenantID, "is_super", scope.isSuper,
			"empty_skips", atomic.LoadInt64(&h.cachedSnapshotEmptySkips))
		return scopeDeltaPair{}
	}
	h.cachedSnapshotMu.Lock()
	defer h.cachedSnapshotMu.Unlock()
	var cached *LiveStreamSnapshot
	if entry := h.cachedSnapshot[scope.cacheKey]; entry != nil {
		cached = entry.snapshot
	}

	// 2026-08-04: Degraded-snapshot guard (方案A).
	// 生产实测发现：SnapshotFromDimensionQueues 在 2s 超时内读不完 42 个维度队列
	// 时，ctx 取消后剩余队列被 continue 跳过，但已读成员仍组成"残缺" snapshot 返回
	// （无 error）。这种残缺 snapshot 的 total 可能从正常的 ~258 掉到 8/34/165，
	// 直接推给前端会导致泳道条数 20↔3 跳动。
	//
	// 检测策略：当 cached 已有非空基线（total≥20，排除冷启动），而本次 snapshot 的
	// total 不到 cached 的 40% 时，判定为超时残缺读取 → 丢弃、不更新 cached、返回 nil。
	// 前端 mergeDelta 不会因 nil delta 而清空，保留上一次的好数据，下一次完整 snapshot
	// 会修正。流量真实暴跌不可能瞬间掉 60%+，阈值 40% 安全。
	if cached != nil && cached.Summary.Total >= degradedSnapshotMinBaseline &&
		snapshot.Summary.Total*100 < cached.Summary.Total*degradedSnapshotThresholdPct {
		atomic.AddInt64(&h.cachedSnapshotDegradedSkips, 1)
		slog.Warn("live stream: degraded snapshot skipped (likely Redis read timeout)",
			"scope_tenant", scope.tenantID, "is_super", scope.isSuper,
			"cached_total", cached.Summary.Total,
			"incoming_total", snapshot.Summary.Total,
			"threshold_pct", degradedSnapshotThresholdPct)
		return scopeDeltaPair{}
	}

	// 2026-08-26: 终态 overlay —— 把卡死在 in_progress 的 tile 用 DB 终态纠正
	// （per-scope 60s 节流，避免每个 2s tick 打 DB）。
	snapshot = h.maybeOverlaySnapshotTerminal(ctx, scope.cacheKey, snapshot)

	delta := ComputeDelta(cached, snapshot)
	// Slim format derives from the exact same snapshot pair, so the two
	// wire formats can never disagree about what changed.
	slimDelta := ComputeTileDelta(cached, snapshot)
	h.cachedSnapshot[scope.cacheKey] = &cachedSnapshotEntry{
		snapshot:     snapshot,
		lastAccessed: time.Now(),
	}
	// 2026-08-25: 节流缓存. 把本次成功 delta 写入 lastDeltaByScope,
	// 并把 lastSnapshotAt 标为 now, 让后续 ≤ interval 的 broadcast 复用之.
	h.lastDeltaMu.Lock()
	h.lastDeltaByScope[scope.cacheKey] = &scopeDeltaPair{legacy: delta, slim: slimDelta}
	h.lastDeltaMu.Unlock()
	h.lastSnapshotAtMu.Lock()
	h.lastSnapshotAt[scope.cacheKey] = time.Now()
	h.lastSnapshotAtMu.Unlock()
	return scopeDeltaPair{legacy: delta, slim: slimDelta}
}

// evictStaleLabelCaches periodically clears the four lazy sync.Map label
// caches (providerCache / credentialLabelCache / modelFamilyCache /
// canonicalCache). They are populated on every miss via Store() and never
// evicted, so they only grow with catalog cardinality for the process
// lifetime. Clearing them on the cleanup ticker forces a cheap re-query on
// next access — bounded, never-leaking memory under the 3GB cgroup.
//
// 2026-08-29: see cacheCleanupTicker handler.
func (h *LiveStreamSSEHub) evictStaleLabelCaches() {
	h.providerCache.Clear()
	h.credentialLabelCache.Clear()
	h.modelFamilyCache.Clear()
	h.canonicalCache.Clear()
}

// evictStaleCachedSnapshots removes cached snapshots for scopes that are both
// inactive and older than CachedSnapshotTTL. Connected SSE clients retain
// their scope baseline so their next request continues as a delta rather than
// restarting from a full snapshot.
func (h *LiveStreamSSEHub) evictStaleCachedSnapshots() {
	now := time.Now()
	activeScopes := h.activeScopes()
	var evicted int64

	// Clean cachedSnapshot map
	h.cachedSnapshotMu.Lock()
	for key, entry := range h.cachedSnapshot {
		if _, active := activeScopes[key]; active {
			continue
		}
		if now.Sub(entry.lastAccessed) > h.cfg.CachedSnapshotTTL {
			delete(h.cachedSnapshot, key)
			evicted++
		}
	}
	remain := int64(len(h.cachedSnapshot))
	h.cachedSnapshotMu.Unlock()

	// Clean actionTenantMiss map (P1-7)
	h.actionMu.Lock()
	for key, ts := range h.actionTenantMiss {
		if _, active := activeScopes[key]; active {
			continue
		}
		if now.Sub(ts) > h.cfg.CachedSnapshotTTL {
			delete(h.actionTenantMiss, key)
		}
	}
	h.actionMu.Unlock()

	// Clean lastDeltaByScope map (P1-7)
	h.lastDeltaMu.Lock()
	for key := range h.lastDeltaByScope {
		if _, active := activeScopes[key]; active {
			continue
		}
		// Check lastSnapshotAt to determine staleness
		h.lastSnapshotAtMu.RLock()
		lastAccess, exists := h.lastSnapshotAt[key]
		h.lastSnapshotAtMu.RUnlock()
		if !exists || now.Sub(lastAccess) > h.cfg.CachedSnapshotTTL {
			delete(h.lastDeltaByScope, key)
		}
	}
	h.lastDeltaMu.Unlock()

	// Clean lastSnapshotAt map (P1-7)
	h.lastSnapshotAtMu.Lock()
	for key, ts := range h.lastSnapshotAt {
		if _, active := activeScopes[key]; active {
			continue
		}
		if now.Sub(ts) > h.cfg.CachedSnapshotTTL {
			delete(h.lastSnapshotAt, key)
		}
	}
	h.lastSnapshotAtMu.Unlock()

	// Clean terminalOverlayAt map (P1-7)
	h.terminalOverlayMu.Lock()
	for key, ts := range h.terminalOverlayAt {
		if _, active := activeScopes[key]; active {
			continue
		}
		if now.Sub(ts) > h.cfg.CachedSnapshotTTL {
			delete(h.terminalOverlayAt, key)
		}
	}
	h.terminalOverlayMu.Unlock()

	atomic.AddInt64(&h.cachedSnapshotEvictions, evicted)

	if evicted > 0 {
		slog.Info("live stream cached snapshot evicted",
			"evicted", evicted,
			"remain", remain,
			"active_scopes", len(activeScopes),
			"ttl", h.cfg.CachedSnapshotTTL.String(),
			"cleanup_interval", h.cfg.CachedSnapshotCleanupInterval.String())
	}
}

// PushFullSnapshots reads a fresh snapshot from Redis for every active
// scope and pushes it to connected clients as a "snapshot_refresh" envelope.
// This ensures the dashboard's base data stays current even when the delta
// stream has gaps (e.g. after a period of no traffic or a Redis partition).
// The frontend replaces its local snapshot with the fresh one.
//
// 2026-07-19: Temporarily disabled because periodic snapshot_refresh overwrote
// newer delta updates (race condition: Redis snapshot data could be older than
// what the frontend already received via real-time deltas).
//
// 2026-07-25 RE-ENABLED: Each snapshot now carries LatestRequestTs — the max
// request timestamp across all tiles in the snapshot. The frontend tracks the
// max timestamp it has ever seen (from snapshots, deltas, and initial_data)
// and rejects any snapshot_refresh whose LatestRequestTs ≤ local max timestamp.
// This prevents stale Redis snapshots from overwriting newer frontend state.
func (h *LiveStreamSSEHub) PushFullSnapshots() {
	if h.store == nil {
		return
	}
	h.mu.RLock()
	type scopeEntry struct {
		tenantID string
		isSuper  bool
	}
	seen := make(map[string]scopeEntry)
	for c := range h.clients {
		scope := newLiveStreamScope(c.tenantID, c.isSuper)
		if _, ok := seen[scope.cacheKey]; !ok {
			seen[scope.cacheKey] = scopeEntry{tenantID: scope.tenantID, isSuper: scope.isSuper}
		}
	}
	h.mu.RUnlock()

	if len(seen) == 0 {
		return
	}

	for _, entry := range seen {
		h.pushScopeSnapshot(entry.tenantID, entry.isSuper)
	}
}

// pushScopeSnapshot reads a fresh snapshot for one scope and broadcasts it.
func (h *LiveStreamSSEHub) pushScopeSnapshot(tenantID string, isSuper bool) {
	ctx, cancel := context.WithTimeout(context.Background(), liveStreamSnapshotReadTimeout)
	defer cancel()

	snapshot, err := h.store.SnapshotFromDimensionQueues(ctx, tenantID, isSuper)
	if err != nil {
		slog.Debug("live stream snapshot refresh failed",
			"tenant_id", tenantID, "is_super", isSuper, "err", err.Error())
		return
	}
	if snapshot == nil || snapshot.Summary.Total == 0 {
		return
	}

	scope := newLiveStreamScope(tenantID, isSuper)
	// 2026-08-26: 周期性全量刷新也带上终态 overlay（约束见函数 doc）。
	snapshot = h.maybeOverlaySnapshotTerminal(ctx, scope.cacheKey, snapshot)
	env := LiveStreamEnvelope{
		Type:      "snapshot_refresh",
		Timestamp: time.Now().UTC(),
		Snapshot:  snapshot,
	}
	h.fanOutScope(scope, env)
}

// Stop tears down the hub. It is safe to call concurrently.
//
// 2026-08-25 (fix-154): close(stopCh) 后有界 join 异步 worker (action
// worker / record drainer, 见 live_stream_async.go)。契约: 调用方应先 Run
// 再 Stop (main.go 即此顺序); Run 从未被调用时 worker 未启动、done chan
// 为 nil, join 直接跳过 —— Stop 对"Run 未调用"安全, 绝不永久挂起。
func (h *LiveStreamSSEHub) Stop() {
	h.stopOnce.Do(func() {
		// Serialize shutdown with lazy incident-worker startup so Stop cannot
		// leave behind a newly created channel with no active consumer.
		h.incidentMu.Lock()
		// 2026-08-25 (review 修复): close(stopCh) 与 enqueueRecord 的
		// "stopCh 检查 + recordQueue 投递"（同一 asyncMu 临界区）互斥，
		// 消除"Stop 之后投递仍成功、但 drainer 已排空退出导致该条
		// Record 静默滞留 chan"的竞态窗口 —— close 之后的 enqueueRecord
		// 必见 stopCh 已关闭并走同步兜底。锁序 incidentMu → asyncMu
		// 单向嵌套（asyncMu 不会在 incidentMu 内反向获取），无死锁。
		h.asyncMu.Lock()
		close(h.stopCh)
		h.asyncMu.Unlock()
		h.incidentMu.Unlock()
	})
	h.joinAsyncWorkers()
}

// ProviderCodeFor resolves a providers.id to its display name, falling
// back to catalog_code/code when the provider has no name.
func (h *LiveStreamSSEHub) ProviderCodeFor(ctx context.Context, providerID int) string {
	if providerID == 0 {
		slog.Debug("live stream provider lookup: zero provider_id")
		return ""
	}
	if h.db == nil {
		slog.Debug("live stream provider lookup: no database connection")
		return ""
	}
	if cached, ok := h.providerCache.Load(providerID); ok {
		return cached.(string)
	}
	var display string
	row := h.db.QueryRow(ctx, providerCodeForSQL, providerID)
	if err := row.Scan(&display); err != nil {
		slog.Debug("live stream provider lookup failed", "provider_id", providerID, "err", err.Error())
		h.providerCache.Store(providerID, "")
		return ""
	}
	if display == "" {
		slog.Debug("live stream provider lookup: empty result", "provider_id", providerID)
	}
	h.providerCache.Store(providerID, display)
	return display
}

// ProviderCodeForCredential resolves the provider through the credential
// actually used by the request. This avoids displaying a stale or missing
// provider_id from the telemetry envelope.
func (h *LiveStreamSSEHub) ProviderCodeForCredential(ctx context.Context, credentialID int) string {
	if credentialID == 0 || h == nil || h.db == nil {
		if credentialID == 0 {
			slog.Debug("live stream credential provider lookup: zero credential_id")
		} else if h.db == nil {
			slog.Debug("live stream credential provider lookup: no database connection")
		}
		return ""
	}
	cacheKey := fmt.Sprintf("cred:%d", credentialID)
	if cached, ok := h.providerCache.Load(cacheKey); ok {
		return cached.(string)
	}
	var display string
	row := h.db.QueryRow(ctx, providerCodeForCredentialSQL, credentialID)
	if err := row.Scan(&display); err != nil {
		slog.Debug("live stream credential provider lookup failed", "credential_id", credentialID, "err", err.Error())
		h.providerCache.Store(cacheKey, "")
		return ""
	}
	if display == "" {
		slog.Debug("live stream credential provider lookup: empty result", "credential_id", credentialID)
	}
	h.providerCache.Store(cacheKey, display)
	return display
}

// 2026-08-23 (Agent C): CredentialLabelFor resolves a single credential
// id to its label. Returns the empty string when the lookup is unavailable
// (no DB / row missing / label blank) — flattenActionEvent treats empty as
// "no projection" and the frontend falls back to "凭据 #ID".
func (h *LiveStreamSSEHub) CredentialLabelFor(ctx context.Context, credentialID int) string {
	if credentialID <= 0 || h == nil || h.db == nil {
		return ""
	}
	if cached, ok := h.credentialLabelCache.Load(credentialID); ok {
		return cached.(string)
	}
	// 2026-08-25 (fix-154 核对): credentialLabelForSQL 是
	// `SELECT id, COALESCE(label,'') FROM credentials WHERE id = ANY($1)`,
	// 传单元素数组时至多返回一行且 id 恒等于入参 —— 旧代码
	// `row.Scan(&credentialID, &label)` 把查询结果扫回函数参数, 因参数绑定
	// 发生在 Scan 之前而"碰巧正确", 但属于隐患写法 (SQL 一旦演化为多行/
	// 不同列序, 入参会被静默覆写)。修为扫进局部变量, 语义显式化。
	var id int
	var label string
	row := h.db.QueryRow(ctx, credentialLabelForSQL, []int{credentialID})
	if err := row.Scan(&id, &label); err != nil {
		// No row → cache "" so the next call doesn't retry for this id.
		h.credentialLabelCache.Store(credentialID, "")
		slog.Debug("live stream credential label lookup failed", "credential_id", credentialID, "err", err.Error())
		return ""
	}
	h.credentialLabelCache.Store(credentialID, label)
	return label
}

// 2026-08-23 (Agent C): CredentialLabelsFor resolves many credential ids
// in one round-trip. Returns a map that flattenActionEvent consumes; ids
// missing from the response (or whose label is blank) are omitted so the
// map can be passed straight through. nil on lookup failure or empty
// input — flattenActionEvent treats nil as a no-op so the wire contract
// stays intact.
//
// Best-effort: a slow / unavailable DB never blocks the broadcast path.
// The whole lookup runs inside the existing 2s actionReadTimeout window so
// a degraded DB cannot push request_lifecycle delivery beyond the ≤500ms
// contract budget.
//
// 2026-08-25 (fix-154): 实际的 DB 批量查询抽到 queryCredentialLabels,
// 经 hub.credentialLabelsQuery 字段间接调用 (测试缝 —— 注入慢查询/错误
// 用); 缓存/负缓存逻辑保留在本方法。该链路现由 action worker 串行执行
// (见 live_stream_async.go), 不再阻塞主循环。
func (h *LiveStreamSSEHub) CredentialLabelsFor(ctx context.Context, ids []int) map[int]string {
	if h == nil || h.db == nil || len(ids) == 0 {
		return nil
	}
	out := make(map[int]string, len(ids))
	missing := make([]int, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if cached, ok := h.credentialLabelCache.Load(id); ok {
			if label := cached.(string); label != "" {
				out[id] = label
			}
			continue
		}
		missing = append(missing, id)
	}
	if len(missing) == 0 {
		if len(out) == 0 {
			return nil
		}
		return out
	}
	queryCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	// 2026-08-25 (fix-154): 查询缝 —— 默认走 queryCredentialLabels (原内联
	// SQL 移入该方法), 测试可注入 hub.credentialLabelsQuery 模拟慢查询/
	// 错误, 验证 lifecycle 广播链不被 DB 抖动阻塞; 手工构造的 hub 字段为
	// nil 时回退默认实现, 零值安全。
	query := h.credentialLabelsQuery
	if query == nil {
		query = h.queryCredentialLabels
	}
	found, err := query(queryCtx, missing)
	if err != nil && len(found) == 0 {
		slog.Debug("live stream credential labels batch lookup failed", "count", len(missing), "err", err.Error())
		// Cache the miss so we don't retry every tick for the same ids.
		for _, id := range missing {
			h.credentialLabelCache.Store(id, "")
		}
		return nil
	}
	if err != nil {
		// 部分成功 (如 rows 迭代中途超时/出错): 沿用旧内联语义 —— 使用已
		// 读到的行, 只记 Debug, 不让整批失败。
		slog.Debug("live stream credential labels batch scan failed", "err", err.Error())
	}
	for id, label := range found {
		h.credentialLabelCache.Store(id, label)
		if label != "" {
			out[id] = label
		}
	}
	// Negative-cache ids the query did not return so we don't re-query them
	// on every tick (the row genuinely doesn't exist).
	for _, id := range missing {
		if _, ok := found[id]; !ok {
			h.credentialLabelCache.Store(id, "")
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// queryCredentialLabels 是 CredentialLabelsFor 的默认 DB 实现
// (2026-08-25 从其内联 SQL 抽出, 形成可注入的查询缝 credentialLabelsQuery)。
// 返回找到的 id→label 原映射 (label 可为空串 —— 缓存/负缓存由调用方负责);
// 迭代中途出错时返回 (部分结果, err), 与旧内联行为逐字对齐。h.db 为 nil 时
// 返回 (nil, nil) —— 调用方已在入口处挡掉该情况, 这里再防御一次。
func (h *LiveStreamSSEHub) queryCredentialLabels(ctx context.Context, ids []int) (map[int]string, error) {
	if h == nil || h.db == nil {
		return nil, nil
	}
	rows, err := h.db.Query(ctx, credentialLabelForSQL, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[int]string, len(ids))
	for rows.Next() {
		var id int
		var label string
		if err := rows.Scan(&id, &label); err != nil {
			continue
		}
		out[id] = label
	}
	return out, rows.Err()
}

// ModelVendorFor resolves a model name to its vendor via models_canonical.family → model_families.vendor.
// Falls back to pattern matching when DB lookup fails.
func (h *LiveStreamSSEHub) ModelVendorFor(ctx context.Context, model string) string {
	model = strings.TrimSpace(model)
	if model == "" {
		return "" // Don't cache empty strings, return empty to skip this dimension
	}
	if h == nil || h.db == nil {
		vendor := classifyModelCategoryFallback(model)
		if vendor == "" {
			slog.Debug("model vendor classification failed (no db, no pattern match)", "model", model)
		}
		return vendor
	}

	// Check cache first
	if cached, ok := h.modelFamilyCache.Load(model); ok {
		return cached.(string)
	}

	// Query database: model → family → vendor
	var vendor string
	row := h.db.QueryRow(ctx, `
		SELECT COALESCE(mf.vendor, '')
		FROM models_canonical mc
		LEFT JOIN model_families mf ON mf.id = mc.family
		WHERE mc.canonical_name = $1
		LIMIT 1
	`, model)

	if err := row.Scan(&vendor); err != nil || vendor == "" {
		// Fallback to pattern matching
		vendor = classifyModelCategoryFallback(model)
		if vendor == "" {
			slog.Debug("model vendor not found in db or pattern", "model", model, "db_error", err)
		}
		h.modelFamilyCache.Store(model, vendor)
		return vendor
	}

	// Normalize vendor name to lowercase for consistency
	vendor = strings.ToLower(strings.TrimSpace(vendor))
	h.modelFamilyCache.Store(model, vendor)
	return vendor
}

// CanonicalNameFor resolves a canonical_id to its canonical_name from
// models_canonical. This enables the live stream to display models by their
// standard identity rather than credential-level outbound names, so the same
// model from different credentials aggregates into one lane instead of being
// scattered. Returns empty string when the ID is zero, invalid, or lookup fails.
//
// 2026-07-16: cache check moved BEFORE the db nil guard so unit tests can
// pre-populate canonicalCache to drive the new canonical-first fallback in
// LiveRequestFromTelemetry without standing up a real database.
func (h *LiveStreamSSEHub) CanonicalNameFor(ctx context.Context, canonicalID int) string {
	if canonicalID == 0 {
		return ""
	}
	// h == nil guard MUST come before any h.<field> access to avoid panic.
	if h == nil {
		return ""
	}

	// Check cache first (works without DB; tests pre-populate here).
	if cached, ok := h.canonicalCache.Load(canonicalID); ok {
		return cached.(string)
	}

	if h.db == nil {
		return ""
	}

	// Query database: canonical_id → canonical_name
	var canonicalName string
	row := h.db.QueryRow(ctx, `
		SELECT canonical_name
		FROM models_canonical
		WHERE id = $1
		  AND COALESCE(status, 'active') = 'active'
		LIMIT 1
	`, canonicalID)

	if err := row.Scan(&canonicalName); err != nil {
		slog.Debug("canonical name lookup failed", "canonical_id", canonicalID, "err", err.Error())
		h.canonicalCache.Store(canonicalID, "")
		return ""
	}

	canonicalName = strings.TrimSpace(canonicalName)
	h.canonicalCache.Store(canonicalID, canonicalName)
	return canonicalName
}

// VendorFromProvider attempts to infer the model vendor (category) from the
// provider code when the model name itself is unknown/empty. Many providers
// have a 1:1 mapping with a vendor (e.g., "openai" provider → "openai" vendor).
// Returns empty string if no mapping exists or provider is unrecognized.
func VendorFromProvider(providerCode string) string {
	// Normalize to lowercase for comparison
	p := strings.ToLower(strings.TrimSpace(providerCode))

	// Direct provider → vendor mappings (providers that exclusively serve one vendor)
	knownMappings := map[string]string{
		"openai":    "openai",
		"anthropic": "anthropic",
		"google":    "google",
		"alibaba":   "alibaba",
		"qwen":      "alibaba",
		"zhipu":     "zhipu",
		"deepseek":  "deepseek",
		"bytedance": "bytedance",
		"doubao":    "bytedance",
		"baidu":     "baidu",
		"moonshot":  "moonshot",
		"01ai":      "01ai",
		"baichuan":  "baichuan",
		"meta":      "meta",
		"mistral":   "mistral",
		"xiaomi":    "xiaomi",
		"microsoft": "microsoft",
		"xai":       "xai",
		"stepfun":   "stepfun",
		"minimax":   "minimax",
	}

	if vendor, ok := knownMappings[p]; ok {
		return vendor
	}

	// Partial match for composite provider codes (e.g., "openai-azure" → "openai")
	for providerKey, vendor := range knownMappings {
		if strings.Contains(p, providerKey) {
			return vendor
		}
	}

	return ""
}

func (h *LiveStreamSSEHub) closeAll() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.clients {
		h.safeClose(c)
		delete(h.clients, c)
	}
}

func (h *LiveStreamSSEHub) safeClose(c *liveStreamClient) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	c.closed = true
}

func (h *LiveStreamSSEHub) maybeEmitIdleMarker() {
	now := time.Now().UTC()

	// 1) Write idle markers to Redis so they survive delta updates.
	//    Previously the frontend managed idle tiles locally, but backend
	//    delta updates (mergeLanesById → target.requests = lane.requests)
	//    would wipe them, causing the "idle tile flicker" bug.
	if h.store != nil {
		// 60s budget: SCAN must traverse all 396K+ keys in the shared
		// Redis DB to find ~50 activity keys. With 0.2ms RTT to Redis
		// the actual scan takes <1s, but we keep 60s headroom so the
		// hub never logs a spurious "context deadline exceeded" if the
		// network blips.
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		if err := h.store.ScanAndRecordIdleMarkers(ctx, now, 0); err != nil {
			slog.Warn("live stream idle marker scan failed", "err", err.Error())
		}
		cancel()
	}

	// 2) Collect all known lane IDs from cached snapshots across all
	//    scopes. This is still sent so the frontend can synchronise its
	//    lane roster without waiting for the next request delta.
	h.cachedSnapshotMu.RLock()
	seenIDs := make(map[string]bool)
	var laneIDs []string

	for _, entry := range h.cachedSnapshot {
		if entry == nil || entry.snapshot == nil {
			continue
		}
		snap := entry.snapshot
		for _, dim := range []string{"vendor", "provider", "model"} {
			for _, lane := range snap.Dimensions[dim] {
				lid := dim + ":" + lane.ID
				if !seenIDs[lid] {
					seenIDs[lid] = true
					laneIDs = append(laneIDs, lid)
				}
			}
		}
	}
	h.cachedSnapshotMu.RUnlock()

	if len(laneIDs) == 0 {
		return
	}

	// 3) Compute a delta for each active scope so the idle markers
	//    written in step 1 are pushed to every connected client as a
	//    real delta (no flicker — the idle tile arrives via the same
	//    mergeDelta path that regular request updates use).
	h.mu.RLock()
	type clientScope struct {
		c        *liveStreamClient
		tenantID string
		isSuper  bool
	}
	all := make([]clientScope, 0, len(h.clients))
	for c := range h.clients {
		all = append(all, clientScope{
			c:        c,
			tenantID: normalizeLiveStreamTenant(c.tenantID),
			isSuper:  c.isSuper,
		})
	}
	h.mu.RUnlock()

	// Deduplicate scopes so we call computeScopeDeltas once per unique
	// (tenantID, isSuper) pair.
	deltasByCacheKey := make(map[string]scopeDeltaPair, len(all))
	for _, cs := range all {
		sk := newLiveStreamScope(cs.tenantID, cs.isSuper).cacheKey
		if _, ok := deltasByCacheKey[sk]; ok {
			continue
		}
		if h.store == nil {
			deltasByCacheKey[sk] = scopeDeltaPair{}
			continue
		}
		// 2026-07-23: 修复实时流只显示 1 个泳道的 bug（同上：从 200ms 改为 2s）
		// 2026-08-04 (方案B): 放宽到 liveStreamSnapshotReadTimeout(5s)。
		ctx, cancel := context.WithTimeout(context.Background(), liveStreamSnapshotReadTimeout)
		deltasByCacheKey[sk] = h.computeScopeDeltas(ctx, cs.tenantID, cs.isSuper)
		cancel()
	}

	// 4) Fan out — each client receives the envelope whose delta matches
	//    its own scope (legacy lane-level for legacy clients, tile-level for
	//    slim ?slim=1 clients).
	base := LiveStreamEnvelope{
		Type:      "idle_marker",
		Timestamp: now,
		LaneIDs:   laneIDs,
	}
	for _, cs := range all {
		sk := newLiveStreamScope(cs.tenantID, cs.isSuper).cacheKey
		env := base
		if cs.c.slim {
			// Slim clients get the tile-granular patch only — the legacy
			// whole-lane delta must not ride their wire.
			env.Delta = nil
			env.TileDelta = filterTileDeltaForDims(deltasByCacheKey[sk].slim, cs.c.dims)
		} else {
			env.Delta = deltasByCacheKey[sk].legacy
			env.TileDelta = nil
		}
		data, err := json.Marshal(env)
		if err != nil {
			slog.Warn("live stream idle marker marshal failed", "err", err.Error())
			continue
		}
		if !h.writeEvent(cs.c, data) {
			h.evict(cs.c)
		}
	}

	slog.Debug("live stream idle marker injected",
		"lanes", len(laneIDs))
}

// checkAndBroadcastHealth pings Redis and broadcasts a health_update
// envelope when the health state changes. This lets the frontend show
// a warning banner when Redis is unavailable.
func (h *LiveStreamSSEHub) checkAndBroadcastHealth() {
	health := h.checkRedisHealth()

	h.lastHealthMu.RLock()
	prev := h.lastHealth
	h.lastHealthMu.RUnlock()

	// Only broadcast when state changes (or on first check).
	if prev != nil && prev.RedisConnected == health.RedisConnected &&
		prev.RedisError == health.RedisError {
		return
	}

	h.lastHealthMu.Lock()
	h.lastHealth = health
	h.lastHealthMu.Unlock()

	h.fanOut(LiveStreamEnvelope{
		Type:      "health_update",
		Timestamp: time.Now().UTC(),
		Health:    health,
	})
}

// checkRedisHealth pings Redis with a short timeout. Returns a
// healthy status when the store or client is nil (graceful degradation).
func (h *LiveStreamSSEHub) checkRedisHealth() *LiveStreamHealth {
	if h.store == nil || h.store.rdb == nil {
		return &LiveStreamHealth{RedisConnected: false, RedisError: "Redis not configured"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	if err := h.store.rdb.Ping(ctx).Err(); err != nil {
		slog.Warn("live stream sse: redis ping failed", "err", err)
		return &LiveStreamHealth{RedisConnected: false, RedisError: "redis ping failed"}
	}
	return &LiveStreamHealth{RedisConnected: true}
}

// fanOutKeepalive sends an SSE comment frame to every connected
// client. Comments (lines starting with ":") are ignored by
// EventSource but DO reset the read deadline on most reverse
// proxies (nginx, cloudflare).
func (h *LiveStreamSSEHub) fanOutKeepalive() {
	h.mu.RLock()
	clients := make([]*liveStreamClient, 0, len(h.clients))
	for c := range h.clients {
		clients = append(clients, c)
	}
	h.mu.RUnlock()

	for _, c := range clients {
		h.writeComment(c, ":keepalive\n\n")
	}
}

// fanOut serialises a payload to every eligible client. When the
// envelope carries a super-scope delta (superDelta) in addition to the
// tenant-scope delta, super-admin clients are serialised with the
// super delta so their lane view reflects the global snapshot rather
// than whichever tenant happened to produce the latest request.
func (h *LiveStreamSSEHub) fanOut(env LiveStreamEnvelope) {
	h.mu.RLock()
	clients := make([]*liveStreamClient, 0, len(h.clients))
	hasSlim := false
	for c := range h.clients {
		clients = append(clients, c)
		if c.slim {
			hasSlim = true
		}
	}
	h.mu.RUnlock()

	// Pre-serialise the two variants at most once.
	var tenantData, superData []byte
	var marshalErr error
	tenantEnv := env
	tenantEnv.Delta = env.Delta
	// Legacy bytes never carry the slim payload — the two formats must not
	// leak into each other's wire (and legacy clients must keep the exact
	// pre-slim byte stream).
	tenantEnv.TileDelta = nil
	if tenantData, marshalErr = json.Marshal(tenantEnv); marshalErr != nil {
		slog.Warn("live stream marshal failed (tenant)", "err", marshalErr.Error())
		return
	}
	if env.superDelta != nil {
		superEnv := env
		superEnv.Delta = env.superDelta
		superEnv.TileDelta = nil
		if superData, marshalErr = json.Marshal(superEnv); marshalErr != nil {
			slog.Warn("live stream marshal failed (super)", "err", marshalErr.Error())
			// Fall back to tenant payload for everyone rather than dropping.
			superData = nil
		}
	}

	// Slim (2026-10-27): pre-serialise per distinct (scope, dims-set) at most
	// once. The slim envelope carries TileDelta (tile-granular) instead of
	// Delta (whole lanes); everything else (Request, Queue, Nodes, Health,
	// Action…) rides unchanged. Legacy clients never see these bytes and slim
	// clients never see the legacy ones — the legacy wire stays byte-identical.
	// Envelope types that carry no delta at all (queue_snapshot, node_update,
	// request_lifecycle, …) are format-agnostic: both variants are byte-equal,
	// so no slim payload is built for them and slim clients get the legacy
	// bytes below.
	slimPayloads := map[string][]byte{}
	if hasSlim && (env.TileDelta != nil || env.superTileDelta != nil) {
		base := env
		base.Delta = nil
		base.TileDelta = nil
		base.superDelta = nil
		base.superTileDelta = nil
		for _, variant := range []struct {
			scopeKey string
			td       *LiveStreamTileDelta
			super    bool
		}{{"t", env.TileDelta, false}, {"s", env.superTileDelta, true}} {
			if variant.td == nil {
				continue
			}
			seen := map[string]bool{}
			for _, c := range clients {
				if c.isSuper != variant.super {
					continue
				}
				key := liveStreamDimsKey(c.dims)
				if seen[key] {
					continue
				}
				seen[key] = true
				slimEnv := base
				slimEnv.TileDelta = filterTileDeltaForDims(variant.td, c.dims)
				data, err := json.Marshal(slimEnv)
				if err != nil {
					slog.Warn("live stream slim marshal failed", "err", err.Error())
					continue
				}
				slimPayloads[variant.scopeKey+"|"+key] = data
			}
		}
	}

	var stateDigest [sha256.Size]byte
	periodic := env.Type == "queue_snapshot" || env.Type == "node_update"
	if periodic {
		state := env
		state.Timestamp = time.Time{} // delivery time is not a state change
		if state.Queue != nil {
			queue := *state.Queue
			// QueueProjection increments this counter on every read, even idle.
			// Ignore it for equality only; preserve the real version on the wire.
			queue.SourceVersion = 0
			state.Queue = &queue
		}
		data, err := json.Marshal(state)
		if err != nil {
			slog.Warn("live stream state marshal failed", "err", err.Error())
			return
		}
		stateDigest = sha256.Sum256(data)
	}

	for _, c := range clients {
		if !h.shouldDeliver(c, env) {
			continue
		}
		// Slim clients prefer the tile-granular payload for their own scope.
		// No slim entry = the envelope carries no delta (or the scope had a
		// nil delta while another scope had one) → the legacy bytes, whose
		// Delta/TileDelta are both absent anyway.
		payload := tenantData
		if c.isSuper && superData != nil {
			payload = superData
		}
		if c.slim {
			scopeKey := "t"
			if c.isSuper {
				scopeKey = "s"
			}
			if slimData, ok := slimPayloads[scopeKey+"|"+liveStreamDimsKey(c.dims)]; ok {
				payload = slimData
			}
		}
		var written bool
		if periodic {
			written = h.writeEventState(c, payload, env.Type, stateDigest)
		} else {
			written = h.writeEvent(c, payload)
		}
		if !written {
			h.evict(c)
		}
	}
}

// fanOutScope delivers a scope-specific refresh only to clients subscribed to
// that scope. A snapshot for one tenant must never replace another tenant's
// lane queue in an open dashboard.
func (h *LiveStreamSSEHub) fanOutScope(scope liveStreamScope, env LiveStreamEnvelope) {
	h.mu.RLock()
	clients := make([]*liveStreamClient, 0, len(h.clients))
	for c := range h.clients {
		if newLiveStreamScope(c.tenantID, c.isSuper).cacheKey == scope.cacheKey {
			clients = append(clients, c)
		}
	}
	h.mu.RUnlock()

	// 2026-10-27 (slim): snapshot_refresh honours each client's ?dims=
	// subscription — a queue-mode client subscribed to no dimension must not
	// receive a multi-megabyte all-dimension snapshot every 30 minutes.
	// Serialise once per distinct (slim, dims, wantProbe) shape.
	payloads := make(map[string][]byte, 2)
	for _, c := range clients {
		key := fanOutScopePayloadKey(c)
		if _, done := payloads[key]; done {
			continue
		}
		variant := env
		if c.dims != nil && variant.Snapshot != nil {
			variant.Snapshot = filterSnapshotForDims(variant.Snapshot, c.dims)
		}
		variant.Snapshot = filterSnapshotByProbeSub(variant.Snapshot, c.wantProbe)
		data, err := json.Marshal(variant)
		if err != nil {
			slog.Warn("live stream scoped marshal failed", "err", err.Error())
			return
		}
		payloads[key] = data
	}

	for _, c := range clients {
		key := fanOutScopePayloadKey(c)
		data := payloads[key]
		if len(data) == 0 {
			continue
		}
		if !h.writeEvent(c, data) {
			h.evict(c)
		}
	}
}

func (h *LiveStreamSSEHub) shouldDeliver(c *liveStreamClient, env LiveStreamEnvelope) bool {
	// 2026-11-02 U2：探测 tile 只下发给显式订了探测频道的连接。
	// 必须在 isSuper 短路之前判定 —— 否则超管默认连接仍会被探测刷屏，
	// 「默认只订业务」在网络层不成立。
	if env.Request != nil && env.Request.IsProbe && !c.wantProbe {
		return false
	}
	if c.isSuper {
		return true
	}
	if env.Incident != nil {
		return normalizeLiveStreamTenant(env.Incident.TenantID) == normalizeLiveStreamTenant(c.tenantID)
	}
	if env.Request != nil {
		return env.Request.TenantID == c.tenantID
	}
	return true
}

// activeScopes returns the currently subscribed cache scopes. It derives the
// set from the authoritative client registry, so register/unregister and
// shutdown need no parallel subscription bookkeeping.
func (h *LiveStreamSSEHub) activeScopes() map[string]struct{} {
	h.mu.RLock()
	defer h.mu.RUnlock()

	scopes := make(map[string]struct{}, len(h.clients))
	for client := range h.clients {
		scope := newLiveStreamScope(client.tenantID, client.isSuper)
		scopes[scope.cacheKey] = struct{}{}
	}
	return scopes
}

// hasSuperClient reports whether any connected client is a super admin.
// Used to skip the (relatively expensive) global-scope snapshot read on
// the hot broadcast path when nobody is watching the super-admin view.
func (h *LiveStreamSSEHub) hasSuperClient() bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for c := range h.clients {
		if c.isSuper {
			return true
		}
	}
	return false
}

// logDeltaDetails logs detailed delta information for debugging swim-lane rolling issues.
// 2026-07-21: Track every delta push to identify when/why lane windows shift.
func (h *LiveStreamSSEHub) logDeltaDetails(scope string, tenantID string, requestID string, delta *LiveStreamDelta) {
	if delta == nil {
		return
	}

	// Only log when there are actual lane changes
	if len(delta.ChangedLanes) == 0 {
		return
	}

	// Build a compact summary of what changed
	var changedSummary []string
	for dim, lanes := range delta.ChangedLanes {
		for _, lane := range lanes {
			// Extract request IDs for detailed tracking
			requestIDs := make([]string, 0, len(lane.Requests))
			for _, tile := range lane.Requests {
				requestIDs = append(requestIDs, tile.RequestID)
			}

			summary := fmt.Sprintf("%s/%s: total=%d tiles=%d ids=[%s...%s]",
				dim,
				lane.Name,
				lane.Stats.Total,
				len(lane.Requests),
				firstN(requestIDs, 2),
				lastN(requestIDs, 2),
			)
			changedSummary = append(changedSummary, summary)
		}
	}

	// 2026-09-23 (request-forensics audit): this per-push detail line ran at
	// Info on EVERY broadcast and dominated the gateway log (measured 99.7%
	// of bytes, ~130KB per line with lane rollups), rotating the 100MB×10
	// file set in ~9 minutes — stream-failure evidence (survival_attempt_*,
	// executor: stream interrupted, survival_resume_blocked) was already on
	// disk but aged out before anyone could read it. Demoted to Debug: the
	// swim-lane debug value survives behind a debug level while the request
	// audit trail retains hours of history at the default Info level.
	slog.Debug("live stream delta push",
		"scope", scope,
		"tenant_id", tenantID,
		"trigger_request", requestID,
		"summary_total", delta.Summary.Total,
		"summary_success", delta.Summary.Success,
		"summary_failure", delta.Summary.Failure,
		"changed_lanes_count", len(delta.ChangedLanes),
		"changed_details", strings.Join(changedSummary, " | "),
	)
}

// firstN returns the first N elements of a slice as a comma-separated string
func firstN(items []string, n int) string {
	if len(items) == 0 {
		return ""
	}
	if len(items) <= n {
		return strings.Join(items, ",")
	}
	return strings.Join(items[:n], ",")
}

// lastN returns the last N elements of a slice as a comma-separated string
func lastN(items []string, n int) string {
	if len(items) == 0 {
		return ""
	}
	if len(items) <= n {
		return strings.Join(items, ",")
	}
	return strings.Join(items[len(items)-n:], ",")
}

// writeEvent serialises one envelope to one client.
//
// Wire format:
//
//	event: message\n
//	data: <json>\n
//	\n
func (h *LiveStreamSSEHub) writeEvent(c *liveStreamClient, data []byte) bool {
	return h.writeEventState(c, data, "", [sha256.Size]byte{})
}

// writeEventState suppresses only identical periodic state for this client.
// Comparing and remembering under the write lock prevents concurrent duplicate
// sends; failed writes never advance the remembered state. Other event types
// bypass and invalidate the cache: an initial replay can finish after a newer
// periodic write, so the next tick must repair its potentially older state.
func (h *LiveStreamSSEHub) writeEventState(c *liveStreamClient, data []byte, kind string, digest [sha256.Size]byte) bool {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.closed {
		return false
	}
	if kind != "" {
		if previous, ok := c.periodicState[kind]; ok && previous == digest {
			return true
		}
	}
	defer func() {
		if r := recover(); r != nil {
			slog.Debug("live stream write panic", "err", fmt.Sprint(r))
			c.closed = true
		}
	}()
	// Write deadline: a client that stopped reading but holds the TCP
	// connection open would otherwise block this write at the kernel
	// buffer, wedging the entire fan-out loop (every other client and the
	// register/unregister paths). Deadline-wise eviction trades one slow
	// client for the health of all others.
	rc := http.NewResponseController(c.w)
	if err := rc.SetWriteDeadline(time.Now().Add(5 * time.Second)); err == nil {
		defer rc.SetWriteDeadline(time.Time{}) //nolint:errcheck // clear for keepalive cadence
	}
	if _, err := fmt.Fprintf(c.w, "event: message\ndata: %s\n\n", data); err != nil {
		return false
	}
	if c.fl != nil {
		c.fl.Flush()
	}
	if kind == "" {
		c.periodicState = nil
	} else {
		if c.periodicState == nil {
			c.periodicState = make(map[string][sha256.Size]byte, 2)
		}
		c.periodicState[kind] = digest
	}
	return true
}

func (h *LiveStreamSSEHub) writeComment(c *liveStreamClient, commentFrame string) bool {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.closed {
		return false
	}
	defer func() {
		if r := recover(); r != nil {
			slog.Debug("live stream keepalive panic", "err", fmt.Sprint(r))
			c.closed = true
		}
	}()
	if _, err := c.w.Write([]byte(commentFrame)); err != nil {
		return false
	}
	if c.fl != nil {
		c.fl.Flush()
	}
	return true
}

func (h *LiveStreamSSEHub) evict(c *liveStreamClient) {
	h.mu.Lock()
	delete(h.clients, c)
	h.mu.Unlock()
	h.safeClose(c)
}

// runRedisSubscriber listens for Redis pub/sub notifications and
// enqueues reconstructed requests for SSE fan-out. This decouples
// live updates from the request handler: any gateway instance that
// writes to Redis can drive dashboards on every connected hub.
func (h *LiveStreamSSEHub) runRedisSubscriber() {
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-h.stopCh
		cancel()
	}()

	pubsub := h.cfg.RedisClient.Subscribe(ctx, liveStreamNotifyChannel)
	defer pubsub.Close()

	slog.Info("live stream redis subscriber started", "channel", liveStreamNotifyChannel)

	for {
		select {
		case <-ctx.Done():
			return
		case msg, ok := <-pubsub.Channel():
			if !ok {
				return
			}
			h.handleRedisNotify(msg.Payload)
		}
	}
}

func (h *LiveStreamSSEHub) handleRedisNotify(payload string) {
	if h.store == nil {
		return
	}
	var notify liveStreamNotifyPayload
	if err := json.Unmarshal([]byte(payload), &notify); err != nil {
		slog.Debug("live stream redis notify: invalid payload", "err", err.Error())
		return
	}
	// Skip our own publishes: Publish() already enqueued the request locally
	// before writing to Redis, so re-importing our own notify would double the
	// child_request frames. Older payloads with no InstanceID and notifies from
	// other instances are still processed.
	if notify.InstanceID != "" && notify.InstanceID == h.instanceID {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	req, err := h.store.LoadRequest(ctx, notify.TenantID, notify.RequestID)
	cancel()
	if err != nil {
		slog.Debug("live stream redis notify: load request failed", "request_id", notify.RequestID, "tenant_id", notify.TenantID, "err", err.Error())
		return
	}
	h.enqueueBroadcast(req)
}

func (h *LiveStreamSSEHub) enqueueBroadcast(req LiveRequest) {
	select {
	case h.broadcast <- req:
	default:
		atomic.AddInt64(&h.broadcastDrops, 1)
		slog.Warn("live stream broadcast queue full, dropping request",
			"request_id", req.RequestID,
			"drops_total", atomic.LoadInt64(&h.broadcastDrops))
	}
}

// Publish broadcasts a request to local SSE clients and persists it to
// Redis. Always broadcasts regardless of Redis state so connected SSE
// clients receive the request in real-time.
//
// 2026-08-25 (fix-154, SSE Hub 异步化): 本地广播优先 —— 先 enqueueBroadcast
// (SSE 立即可见), store.Record 移到 recordQueue 由单个 drainer goroutine
// 异步执行。此前 Record (200ms 超时的 Redis 读改写 + per-request SETNX 锁
// 重试) 在调用方 goroutine 里同步完成, Redis 慢时 telemetry 侧的 Publish
// 一起被拖慢。
//
// 取舍: 广播先于 Record 后, 主循环的 computeScopeDelta 可能在 Redis 写入
// 前运行, 该次 delta 可能不含本请求 —— envelope 自带 Request tile, 泳道
// 汇总由下一次 delta (2s 节流窗) / snapshot_refresh 收敛, 接受这一窗口。
//
// Record 乱序安全性: recordQueue 是 FIFO 且只有一个 drainer —— 同一
// request_id 的 in_progress → terminal 两阶段保持 Publish 调用顺序 (比旧版
// 两个调用方 goroutine 并发抢跑 Record 更严格); 跨 request_id 本就无顺序
// 依赖 (ZSET score 来自 req.Ts 而非墙钟), store.Record 内部的 per-request
// SETNX 锁继续兜底跨实例并发。
func (h *LiveStreamSSEHub) Publish(req LiveRequest) {
	// 本地 SSE 广播优先: 无 Redis 也立即可见 (旧版同样保证)。
	h.enqueueBroadcast(req)
	if h.store == nil || h.cfg.RedisClient == nil {
		// store 非 nil 但 RedisClient 为 nil 时, 旧版会调 Record 并由其在
		// rdb==nil 分支 Warn + no-op —— 跳过这次纯 no-op 调用, 对外行为
		// (无 Redis 写、广播照发) 不变。
		return
	}
	if h.enqueueRecord(req) {
		return
	}
	// drainer 不可用 (Run 未调用 —— 测试/嵌入式用法; Stop 之后; 手工构造
	// 的 hub): 同步兜底, 保持旧语义 —— Redis 写失败仅 Warn, 不影响已发出
	// 的本地广播。
	h.recordToStore(req)
}

// incidentUpdateCh is a separate, lower-priority channel for
// route-incident updates. We keep the two channels distinct so
// bursts of incident updates (e.g. a flapping route) cannot
// starve the per-request feed.
const (
	incidentUpdateChCapacity = 256
	incidentUpdateDropsLog   = 50 // log every Nth drop to bound the log volume
)

// PublishIncidentUpdate fans out a route incident transition to all
// connected SSE clients. It is non-blocking: when the channel is
// full the update is dropped and a counter is incremented (logged
// at most every incidentUpdateDropsLog drops). Returns immediately
// if the hub is nil or the update is nil.
//
// The function is intentionally separate from Publish so the
// per-request feed (which has its own back-pressure policy) is not
// affected by incident bursts. The observer calls this from its
// own goroutine so the call is also non-blocking with respect to
// the telemetry worker.
func (h *LiveStreamSSEHub) PublishIncidentUpdate(upd *LiveIncidentUpdate) {
	if h == nil || upd == nil {
		return
	}
	incidentUpdates := h.incidentUpdates()
	if incidentUpdates == nil {
		return
	}
	upd.Type = "incident_update"
	env := LiveStreamEnvelope{
		Type:      "incident_update",
		Timestamp: time.Now().UTC(),
		Incident:  upd,
	}
	select {
	case incidentUpdates <- env:
	default:
		h.incidentDrops.Add(1)
		if n := h.incidentDrops.Load(); n%incidentUpdateDropsLog == 1 {
			slog.Warn("live stream incident update queue full, dropping",
				"dropped", n,
				"incident_id", upd.IncidentID,
				"state", upd.State,
			)
		}
	}
}

// incidentUpdates lazily creates the incident channel and returns a stable
// reference. The mutex makes publication safe while another goroutine performs
// the first initialization.
// The hub constructor doesn't pre-allocate them so the cost is
// only paid when the diagnose feature is actually wired in.
func (h *LiveStreamSSEHub) incidentUpdates() chan LiveStreamEnvelope {
	h.incidentMu.Lock()
	defer h.incidentMu.Unlock()
	select {
	case <-h.stopCh:
		return nil
	default:
	}
	if h.incidentUpdateCh == nil {
		h.incidentUpdateCh = make(chan LiveStreamEnvelope, incidentUpdateChCapacity)
		// Drive a tiny fan-out goroutine so the observer never
		// touches the broadcast channel directly. The hub's main
		// loop is too expensive to poll many channels; this is
		// the cheapest correct path.
		go h.fanOutIncidentUpdates()
	}
	return h.incidentUpdateCh
}

func (h *LiveStreamSSEHub) fanOutIncidentUpdates() {
	for {
		select {
		case <-h.stopCh:
			return
		case env, ok := <-h.incidentUpdateCh:
			if !ok {
				return
			}
			h.fanOut(env)
		}
	}
}

// HandleLiveStream is the SSE entry point.
//
// Route: GET /api/admin/live-stream
//
// IMPORTANT: this handler is mounted inside the admin Handler (which
// runs it inside h.admin() / h.superAdmin()). The auth check has
// already passed by the time we get here.
//
// Browser EventSource uses the same-origin HttpOnly session cookie. Clients
// without that cookie must authenticate through the standard Authorization
// header; credentials are never accepted in a query string.
func (h *LiveStreamSSEHub) HandleLiveStream(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}

	tenantID := ""
	isSuper := IsSuperAdminOrLegacy(r)
	if IsTenantAdmin(r) {
		tenantID = GetTenantID(r)
		isSuper = false
	}
	// ★ 2026-11-27 非管理员菜单重构轮（P0 越权修复）：普通 role=user 原先
	//   tenantID="" + isSuper=false ⇒ redis store 的 `!isSuper && tenantID != ""`
	//   条件全部不成立 ⇒ 直接读全局键 `llmgw:live:main`（跨租户全平台流量）。
	//   /live 实时拓扑菜单对非管理员放开后，user 档必须与 tenant_admin 同样
	//   收进本租户键（租户内可见；本人级过滤由前端 topology 面板按需做，
	//   数据面不越租户即守住底线）。
	if !isSuper && tenantID == "" {
		if tid := GetTenantID(r); tid != "" {
			tenantID = tid
		}
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "streaming not supported", nil)
		return
	}

	// Origin check.
	origin := r.Header.Get("Origin")
	if origin != "" {
		o := strings.TrimPrefix(strings.TrimPrefix(origin, "https://"), "http://")
		if o != r.Host && !strings.HasPrefix(o, r.Host+":") && !strings.HasPrefix(r.Host, o+":") {
			respPkg.WriteJSONError(w, http.StatusForbidden, "origin not allowed", nil)
			return
		}
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-store, no-transform")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no") // disable nginx buffering
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	client := &liveStreamClient{
		fl:       flusher,
		w:        w,
		tenantID: tenantID,
		isSuper:  isSuper,
	}
	// Slim wire (2026-10-27): ?slim=1 opts into tile-granular deltas;
	// ?dims= narrows the lane subscription (absent = all, empty = none).
	// Both are display-bandwidth knobs — auth/scope are untouched.
	if r.URL.Query().Get("slim") == "1" {
		client.slim = true
	}
	if dims, present := parseLiveStreamDims(r); present {
		client.dims = dims
	}
	client.wantProbe = parseLiveStreamWantProbe(r)
	// Register with interruptible sends: when the hub run-loop is wedged
	// (slow clients blocking fan-out) or shutting down, a blocking send here
	// would leak the request goroutine and its socket.
	if !h.tryRegister(client, r.Context()) {
		http.Error(w, "live stream unavailable", http.StatusServiceUnavailable)
		return
	}
	// ★ 2026-12-05（L349 轮）：注销必须**确定**发生。
	//   ★ 原实现把 `case <-r.Context().Done():` 也当成「注销完成」——但 handler
	//     正是 `<-r.Context().Done()` 之后才走到这里 ⇒ **ctx 一定已 done** ⇒
	//     该分支与 `h.unregister <- client`（缓冲 16，通常立即就绪）**同时就绪**
	//     ⇒ Go 的 select 随机选 ⇒ **约一半的断连根本没注销** ⇒ 那个连接永远留在
	//     h.clients 里 ⇒ hub 此后每次扇出都往一个**已归还给 net/http 全局池**的
	//     ResponseWriter 写 ⇒ SSE 字节污染别的响应体（见下面 safeClose 的说明）。
	//   ⇒ 去掉 ctx.Done 分支：hub 必须记住「客户端没了」这件事，与客户端自己的
	//     ctx 状态无关；channel 有缓冲，正常路径不阻塞；run loop 卡死时由 2s
	//     超时兜底（此时客户端已被下面的 safeClose 封门，不会再产生污染写）。
	defer func() {
		select {
		case h.unregister <- client:
		case <-h.stopCh:
		case <-time.After(2 * time.Second):
		}
	}()
	// ★ 2026-12-05（L349 轮·08 徽标 SSE 污染根因）：**handler 退出前必须关闭客户端**。
	//   ★ 机制：net/http 在 finishRequest() 里把该连接用的 *bufio.Writer **还回全局池**
	//     （putBufioWriter → bufioWriter2kPool），而 (*response).write **只检查
	//     conn.hijacked()、不检查 handlerDone** ⇒ handler 一返回，hub 后台扇出的
	//     迟到写仍会写进那个**已被下一个请求借走**的 bufio.Writer。
	//   ★ 后果（245 生产实测，2026-12-05 08:05:29）：/api/admin/usage/v2/cache-economics
	//     的 JSON 响应里混进了 `event: message data: {"type":"queue_snapshot",…}`
	//     （nginx 转发 1027B vs Go 写出 741B ⇒ 差出的 286B 正是 SSE 帧）
	//     ⇒ 前端 JSON.parse 失败 ⇒ Promise.all 整页进错误态 ⇒ 用量增强徽标永不渲染。
	//   ★ 本 defer 的位置：写在注销 defer **之后** ⇒ LIFO ⇒ **先**执行 ⇒ 退出前就封门。
	//   ★ safeClose 在 writeMu 下置 closed ⇒ 既保证「返回时无写在途」，也保证「返回后不再写」。
	defer h.safeClose(client)

	// Initial replay (oldest → newest so client renders left-to-right).
	// Always emit one authoritative initial_data frame, even when the scope is
	// empty. Omitting an empty replay lets a previous user's singleton state
	// survive indefinitely because there is no later frame that means "clear".
	initialHealth := h.checkRedisHealth()
	items, replayErr := h.replay(r.Context(), tenantID, isSuper, h.cfg.InitialReplayLimit, client.wantProbe)
	if replayErr != nil {
		slog.Warn("live stream initial replay failed", "err", replayErr.Error())
		// Do not claim an authoritative empty replay on read failure. The
		// client keeps the generation in loading state and EventSource retries.
	} else {
		// OBS-BE2: replayed requests teach the action filter their tenant
		// BEFORE the action replay below resolves ownership.
		for _, item := range items {
			h.rememberActionTenant(item.RequestID, item.TenantID)
		}
		snapshot := BuildLiveStreamSnapshot(items)
		if h.store != nil {
			// Use dimension-queue snapshots when available, including an explicit
			// zero snapshot; zero is authoritative for an empty identity scope.
			if ss, ssErr := h.store.SnapshotFromDimensionQueues(r.Context(), tenantID, isSuper); ssErr == nil && ss != nil {
				snapshot = ss
			}
		}
		// Initial-frame terminal correction is harmless for an empty snapshot.
		snapshot = h.overlaySnapshotTerminalStatuses(r.Context(), snapshot)
		// 2026-10-27 (slim): honour the client's ?dims= subscription on the
		// initial frame too — a queue-mode client (dims=) must not receive a
		// multi-megabyte all-dimension snapshot on every page load.
		snapshot = filterSnapshotForDims(snapshot, client.dims)
		// 2026-11-02 U2: 未订探测频道时剥掉 snapshot 里的探测 tile（业务
		// dim 队列在 flag 关闭时仍可能混有 is_probe）。
		snapshot = filterSnapshotByProbeSub(snapshot, client.wantProbe)
		queue := h.queueSnapshot()
		nodes := h.nodeStatusSnapshot()
		data, mErr := json.Marshal(LiveStreamEnvelope{
			Type:            "initial_data",
			Timestamp:       time.Now().UTC(),
			Requests:        items,
			RequestsPresent: true,
			Snapshot:        snapshot,
			Health:          initialHealth,
			Queue:           queue,
			QueuePresent:    true,
			Nodes:           nodes,
			NodesPresent:    true,
		})
		if mErr == nil {
			h.writeEvent(client, data)
			h.replayLifecycleActionsFor(r.Context(), client, snapshotRequestIDs(snapshot))
		}
	}

	// Block until the client disconnects.
	<-r.Context().Done()
}

// HandleTriggerSnapshot is a POST-only TEMPORARY DEBUG endpoint that triggers an immediate
// full-snapshot push. Added 2026-07-26 for snapshot_refresh guard validation.
// TODO: Remove this endpoint when no longer needed for debugging.
//
// Route: POST /api/admin/live-stream/trigger-snapshot
func (h *LiveStreamSSEHub) HandleTriggerSnapshot(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	h.PushFullSnapshots()
	w.Header().Set("Content-Type", "application/json")
	w.Write([]byte(`{"status":"ok"}`))
}

// replay loads the most recent N requests. ASC order so the client
// renders them left-to-right.
//
// wantProbe 控制是否纳入探测频道：
//
//	· false → 剥掉 IsProbe（业务频道默认）
//	· true + PhysicalEnabled → 另 ReplayLane("probe") 并按 ts 合并
//	· true + flag 关 → 业务队列里本就有 is_probe 行，保留即可
func (h *LiveStreamSSEHub) replay(ctx context.Context, tenantID string, isSuper bool, limit int, wantProbe bool) ([]LiveRequest, error) {
	if h.store != nil {
		items, err := h.store.Replay(ctx, tenantID, isSuper, limit)
		if err == nil {
			if wantProbe && probeLanePhysicalOn() {
				if probeItems, pErr := h.store.ReplayLane(ctx, tenantID, isSuper, limit, "probe"); pErr == nil {
					items = mergeLiveRequestsByTs(items, probeItems)
				} else {
					slog.Debug("live stream probe lane replay failed", "err", pErr.Error())
				}
			}
			items = filterLiveRequestsByProbeSub(items, wantProbe)
			if len(items) > 0 {
				// 2026-08-26: Redis 回放可能含有卡死的 in_progress tile（forwarder
				// 丢弃 persisted 终态 / Record 锁失败等遗留路径）。用 DB
				// _request_logs 的终态覆盖一次，让卡住 tile 在初始帧即被纠正。
				return h.overlayTerminalStatuses(ctx, items), nil
			}
			return items, nil
		}
		if err != nil {
			slog.Debug("live stream redis replay failed", "err", err.Error())
		}
	}
	if h.db == nil {
		return nil, nil
	}
	if limit <= 0 {
		limit = 50
	}
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	// DB 兜底回放窗取 2h：与前端最大时间窗预设（5m/30m/2h）和 Redis 主队列
	// TTL（2h）对齐 —— 此前硬编码 1h，Redis 故障降级到 DB 时 2h 窗口的
	// 回放会悄悄少一半（2026-11-19 过滤条件审计轮）。

	tenantClause := ""
	args := []any{limit}
	if !isSuper || tenantID != "" {
		tenantClause = "AND rl.tenant_id = $2"
		args = append(args, tenantID)
	}

	query := `
		SELECT rl.request_id,
		       rl.ts,
		       COALESCE(NULLIF(rl.tenant_id, ''), 'default') AS tenant_id,
		       COALESCE(NULLIF(rl.gw_session_id, ''), '') AS gw_session_id,
		       COALESCE(NULLIF(mc.canonical_name, ''), NULLIF(rl.client_model, ''), rl.outbound_model, '') AS model,
		       COALESCE(mc.canonical_name, '') AS canonical_name,
		       COALESCE(NULLIF(p.display_name, ''), NULLIF(p.catalog_code, ''), NULLIF(p.code, ''), '') AS provider_code,
		       COALESCE(NULLIF(rl.request_status, ''), CASE WHEN rl.success THEN 'success' WHEN rl.success = FALSE THEN 'failure' ELSE 'in_progress' END) AS status,
		       rl.latency_ms,
		       rl.prompt_tokens,
		       rl.completion_tokens,
		       rl.total_tokens,
		       rl.cache_read_tokens,
		       rl.cache_write_tokens,
		       rl.cost_usd::float8,
		       rl.error_kind,
		       COALESCE(rl.credential_id, 0) AS credential_id,
		       COALESCE(c.label, '') AS credential_label
		FROM request_logs_with_current_month rl
		LEFT JOIN credentials c ON c.id = rl.credential_id
		LEFT JOIN providers p ON p.id = COALESCE(c.provider_id, rl.provider_id)
		LEFT JOIN models_canonical mc ON mc.id = rl.canonical_id
		WHERE rl.ts >= NOW() - INTERVAL '2 hours'
		  ` + tenantClause + `
		ORDER BY rl.ts DESC, rl.request_id DESC
		LIMIT $1
	`

	// ★ 2026-12-05 修正（阶段树/实时流数据查询审计）：
	//
	//	LIMIT 配 ASC 会取到窗口里**最旧**的 N 条 —— 2h 窗口里只要请求数超过
	//	limit，回放窗就变成「两小时前的旧请求」，而**当前正在发生的请求被丢弃**。
	//	⇒ Redis 降级到 DB 兜底这条路径上，实时视图看到的是过期数据，
	//	  而运维最关心的「现在」反而不在画面里（统计及时性 + 准确性双失）。
	//
	//	⇒ 改成 DESC 取**最新** N 条，再在 Go 侧反转回时间升序
	//	  （首帧要求 oldest → newest 渲染，见 HandleLiveStream 的注释）。
	//	⇒ 次序键加 rl.request_id 与仓内 canonical 次序口径一致
	//	  （`ORDER BY rl.ts ASC, rl.request_id ASC`，见 R173 的读点登记），
	//	  同时消掉同一毫秒多条时的次序抖动。

	rows, err := h.db.Query(cctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]LiveRequest, 0, limit)
	for rows.Next() {
		var r LiveRequest
		var ts time.Time
		if err := rows.Scan(
			&r.RequestID, &ts, &r.TenantID, &r.GwSessionID, &r.Model,
			&r.CanonicalName, &r.ProviderCode, &r.Status, &r.LatencyMs, &r.PromptTokens,
			&r.CompletionTokens, &r.TotalTokens, &r.CacheReadTokens, &r.CacheWriteTokens, &r.CostUSD, &r.ErrorKind,
			&r.CredentialID, &r.CredentialLabel,
		); err != nil {
			warnRowSkip("liveStream.replay", err)
			continue
		}
		r.Ts = ts.UTC().Format(time.RFC3339)

		// Apply ModelCategory fallback: DB family.vendor → provider-code 映射 → 固化 model pattern → model 名本身
		// 老板要求："没有就用固化的标准，再没有就直接用模型名称，不要用未知或其它来标记。"
		if r.Model != "" {
			r.ModelCategory = h.ModelVendorFor(cctx, r.Model)
		}
		if r.ModelCategory == "" && r.ProviderCode != "" {
			r.ModelCategory = VendorFromProvider(r.ProviderCode)
		}
		if r.ModelCategory == "" && r.Model != "" {
			r.ModelCategory = InferVendorFromModel(r.Model)
		}
		// 最终兜底：把 model 名字本身当作"原厂"显示，前端泳道名称会显示出来，
		// 不会出现"未知"字样。
		if r.ModelCategory == "" {
			if r.Model != "" {
				r.ModelCategory = r.Model
			} else if r.CanonicalName != "" {
				r.ModelCategory = r.CanonicalName
			} else {
				r.ModelCategory = "其他"
			}
		}

		out = append(out, r)
	}
	// 迭代中断只让 Next() 返回 false，不查 Err() 就把「回放读到一半断了」
	// 当成「回放读完了」→ 首帧静默少一批请求，泳道图看上去只是「最近很
	// 闲」。上抛给调用方，由它按既有语义 warn + 跳过首帧。
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("live stream replay: iterate rows: %w", err)
	}
	// 查询按 DESC 取「最新 N 条」，这里反转回时间升序 —— 首帧要求
	// oldest → newest 渲染（HandleLiveStream 的首帧注释）。
	// ★ 不反转的话，前端会把最新的一批画在最左边，与既有渲染口径相反。
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return filterLiveRequestsByProbeSub(out, wantProbe), nil
}

// liveStreamTerminalOverlayMinAge 只覆盖"明显卡住"的进行中 tile：正常 LLM
// 请求在数秒~一两分钟内会由 persisted 终态补偿更新；超过该阈值还在
// in_progress 的大概率是补偿丢失，需要以 DB _request_logs 为准纠正。
const liveStreamTerminalOverlayMinAge = 90 * time.Second

// liveStreamSnapshotOverlayInterval 限制快照级 overlay 的数据库访问频率
// （computeScopeDelta 每 2s tick 都会被调用，不能让每个 tick 打 DB）。
const liveStreamSnapshotOverlayInterval = 60 * time.Second

// overlayTerminalStatuses 用 DB _request_logs 的终态覆盖 Redis 回放中仍停在
// in_progress 的请求。仅查询比 liveStreamTerminalOverlayMinAge 更旧的
// in_progress 请求；无 DB / 无候选时原样返回。2026-08-26: "请求已完成但
// tile 非终态" 修复的第 3 环（回放兜底）。
func (h *LiveStreamSSEHub) overlayTerminalStatuses(ctx context.Context, items []LiveRequest) []LiveRequest {
	if h == nil || h.db == nil || len(items) == 0 {
		return items
	}
	cutoff := time.Now().Add(-liveStreamTerminalOverlayMinAge)
	var stale []string
	for _, item := range items {
		if item.Type == "idle_marker" {
			continue
		}
		if status := strings.TrimSpace(item.Status); status != "" && status != "in_progress" {
			continue
		}
		ts, err := time.Parse(time.RFC3339, item.Ts)
		if err != nil || ts.After(cutoff) {
			continue
		}
		stale = append(stale, item.RequestID)
	}
	if len(stale) == 0 {
		return items
	}
	statuses := h.terminalStatusesFromDB(ctx, stale)
	if len(statuses) == 0 {
		return items
	}
	for i := range items {
		if st, ok := statuses[items[i].RequestID]; ok && st != "" {
			items[i].Status = st
		}
	}
	return items
}

// terminalStatusesFromDB 批量查询给定 request_id 的 DB 终态（排除
// in_progress / 空）。问不到/失败返回空 map —— best-effort，
// overlay 失败不阻塞 SSE。
func (h *LiveStreamSSEHub) terminalStatusesFromDB(ctx context.Context, requestIDs []string) map[string]string {
	if h == nil || h.db == nil || len(requestIDs) == 0 {
		return nil
	}
	qctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	rows, err := h.db.Query(qctx, `
		SELECT request_id, request_status
		FROM request_logs_with_current_month
		WHERE request_id = ANY($1)
		  AND COALESCE(request_status, '') NOT IN ('', 'in_progress')
	`, requestIDs)
	if err != nil {
		slog.Debug("live stream terminal overlay query failed", "count", len(requestIDs), "err", err.Error())
		return nil
	}
	defer rows.Close()
	out := make(map[string]string, len(requestIDs))
	for rows.Next() {
		var id, status string
		if err := rows.Scan(&id, &status); err != nil {
			warnRowSkip("liveStream.terminalOverlay", err)
			continue
		}
		out[id] = status
	}
	// best-effort overlay：失败不阻塞 SSE，但必须留痕——否则「终态纠正」
	// 静默半途失效时，in_progress tile 会一直卡住而无人知道纠正器挂了。
	if err := rows.Err(); err != nil {
		slog.Warn("live stream terminal overlay rows iteration aborted; overlay partial", "count", len(requestIDs), "err", err.Error())
	}
	return out
}

// overlaySnapshotTerminalStatuses 快照级终态覆盖：对快照中所有维度的
// in_progress tile（且 tile 比阈值更旧）用 DB 终态纠正。调用点：
// HandleLiveStream 初始帧 / computeScopeDelta (带 per-scope 60s 节流) /
// pushScopeSnapshot。无 DB、快照无卡死 tile 时零开销返回原快照。
func (h *LiveStreamSSEHub) overlaySnapshotTerminalStatuses(ctx context.Context, snapshot *LiveStreamSnapshot) *LiveStreamSnapshot {
	if h == nil || h.db == nil || snapshot == nil {
		return snapshot
	}
	cutoff := time.Now().Add(-liveStreamTerminalOverlayMinAge)
	stale := make([]string, 0, 64)
	seen := map[string]struct{}{}
	for _, lanes := range snapshot.Dimensions {
		for _, lane := range lanes {
			for i := range lane.Requests {
				tile := &lane.Requests[i]
				if tile.Status != "in_progress" || tile.RequestID == "" || strings.HasPrefix(tile.RequestID, "idle-") {
					continue
				}
				ts, err := time.Parse(time.RFC3339, tile.Timestamp)
				if err != nil || ts.After(cutoff) {
					continue
				}
				if _, ok := seen[tile.RequestID]; !ok {
					seen[tile.RequestID] = struct{}{}
					stale = append(stale, tile.RequestID)
				}
			}
		}
	}
	if len(stale) == 0 {
		return snapshot
	}
	statuses := h.terminalStatusesFromDB(ctx, stale)
	if len(statuses) == 0 {
		return snapshot
	}
	fixed := 0
	for _, lanes := range snapshot.Dimensions {
		for _, lane := range lanes {
			for i := range lane.Requests {
				if st, ok := statuses[lane.Requests[i].RequestID]; ok && st != "" {
					lane.Requests[i].Status = st
					met.RecordLiveStreamTileOverlayDBLookup(st)
					fixed++
				}
			}
		}
	}
	if fixed > 0 {
		slog.Info("live stream: overlaid terminal statuses from DB on snapshot",
			"fixed_tiles", fixed, "stale_checked", len(stale))
	}
	return snapshot
}

// maybeOverlaySnapshotTerminal 是 overlaySnapshotTerminalStatuses 的节流封装：
// 同一 scope 每 liveStreamSnapshotOverlayInterval 至多打一次 DB。初始帧
// 等低频路径可传 force=true（HandleLiveStream 的连接级调用）。
func (h *LiveStreamSSEHub) maybeOverlaySnapshotTerminal(ctx context.Context, scopeKey string, snapshot *LiveStreamSnapshot) *LiveStreamSnapshot {
	if h == nil || h.db == nil || snapshot == nil {
		return snapshot
	}
	h.terminalOverlayMu.Lock()
	last, ok := h.terminalOverlayAt[scopeKey]
	if ok && time.Since(last) < liveStreamSnapshotOverlayInterval {
		h.terminalOverlayMu.Unlock()
		return snapshot
	}
	h.terminalOverlayAt[scopeKey] = time.Now()
	h.terminalOverlayMu.Unlock()
	return h.overlaySnapshotTerminalStatuses(ctx, snapshot)
}

// classifyModelCategoryFallback provides pattern-based vendor classification
// when database lookup is unavailable or fails.
// This is a fallback mechanism; prefer using ModelVendorFor with database lookup.
func classifyModelCategoryFallback(model string) string {
	m := strings.ToLower(model)
	switch {
	case strings.Contains(m, "gpt"), strings.Contains(m, "o1"), strings.Contains(m, "o3"), strings.Contains(m, "o4"):
		return "openai"
	case strings.Contains(m, "claude"):
		return "anthropic"
	case strings.Contains(m, "gemini"), strings.Contains(m, "palm"):
		return "google"
	case strings.Contains(m, "qwen"):
		return "alibaba"
	case strings.Contains(m, "glm"):
		return "zhipu"
	case strings.Contains(m, "deepseek"):
		return "deepseek"
	case strings.Contains(m, "doubao"):
		return "bytedance"
	case strings.Contains(m, "ernie"):
		return "baidu"
	case strings.Contains(m, "moonshot"):
		return "moonshot"
	case strings.Contains(m, "yi-"):
		return "01ai"
	case strings.Contains(m, "baichuan"):
		return "baichuan"
	case strings.Contains(m, "llama"):
		return "meta"
	case strings.Contains(m, "mistral"), strings.Contains(m, "mixtral"):
		return "mistral"
	case strings.Contains(m, "minimax"):
		return "minimax"
	case strings.Contains(m, "mimo"):
		return "xiaomi"
	case strings.Contains(m, "phi"):
		return "microsoft"
	case strings.Contains(m, "gemma"):
		return "google"
	default:
		// Return empty string instead of "other" to avoid creating an "other" queue
		// The caller should handle empty vendor appropriately
		return ""
	}
}

// LiveRequestFromTelemetry adapts a raw RequestLogEntry into a
// LiveRequest. This is a method on Hub to enable database-backed model vendor lookup.
// Implements fallback chains for all three key dimensions:
//   - Model: canonical_name (from canonicalID) → clientModel → outboundModel
//     (2026-07-16: standard-name-first; vendor raw name only as last-resort fallback
//     so the dashboard tile matches the dimension key built from CanonicalName.)
//   - ModelCategory: from Model → from Provider (when model is empty)
//   - ProviderCode: already resolved by caller (credential → provider)
//
// The trailing *telemetry.RequestLogEntry arg is used to populate the
// 2026-07-13 probe-pill fields (IsProbe / ProbeOrigin / ProbeAttempt):
//
//	task_type        = "probe_triggered" → IsProbe = true
//	task_type_chosen = "probe_direct" | "probe_gateway" | "probe_scheduled"
//	auto_decision    = JSON {"probe_attempt": N} → ProbeAttempt = N
func (h *LiveStreamSSEHub) LiveRequestFromTelemetry(
	ctx context.Context,
	requestID string,
	ts time.Time,
	tenantID string,
	clientModel string,
	outboundModel string,
	canonicalID int,
	canonicalNameIn string, // 2026-07-27: 入参标准模型名 (避免 SSE 路径里 JOIN models_canonical)
	providerCode string,
	status string,
	success bool,
	errorKind *string,
	latencyMs *int,
	promptTokens *int,
	completionTokens *int,
	totalTokens *int,
	costUSD *float64,
	failureStage *string,
	agentName string, // 2026-07-27: 客户端类型(zcode/claude-code/opencode 等)
	agentType string, // 2026-07-27: 客户端类型分组(web/cli/api/bot)
	clientProtocol string, // 2026-07-27: openai-chat/anthropic-messages/gemini-generate
	entry *telemetry.RequestLogEntry,
) LiveRequest {
	out := LiveRequest{
		RequestID:        requestID,
		Ts:               ts.UTC().Format(time.RFC3339),
		TenantID:         tenantID,
		ProviderCode:     providerCode,
		LatencyMs:        latencyMs,
		PromptTokens:     promptTokens,
		CompletionTokens: completionTokens,
		TotalTokens:      totalTokens,
		CostUSD:          costUSD,
		ErrorKind:        errorKind,
		FailureStage:     failureStage,
		AgentName:        agentName,
		AgentType:        agentType,
		ClientProtocol:   clientProtocol,
	}

	// Model fallback chain: canonical_name → client → outbound.
	//
	// 老板要求（2026-07-16）"实时请求流后台分维要根据模型进行分维时，
	// 需要将调用的模型名称全部转成标准名称再建立维度，然后请求过来后
	// 要使用请求中的标准模型名称，不是供应商的原始模型名称"。
	//
	// 2026-07-27: 优先用入参 canonicalName (来自 _request_logs_hot.canonical_model
	// 字段),省掉一次 DB 查询。如果入参空 (canonical_id 没匹配),仍走原来的
	// CanonicalNameFor fallback。
	canonicalName := canonicalNameIn // 2026-07-27: 入参直接用 (跳过 DB JOIN)
	if canonicalName == "" && canonicalID > 0 {
		canonicalName = h.CanonicalNameFor(ctx, canonicalID)
	}
	if canonicalName != "" {
		out.Model = canonicalName
	} else if clientModel != "" {
		out.Model = clientModel
	} else {
		out.Model = outboundModel
	}

	// Set CanonicalName for model dimension aggregation (always use canonical if available)
	out.CanonicalName = canonicalName
	// Fallback: if no canonicalID but we have a model, use that as canonical (best effort)
	if out.CanonicalName == "" && out.Model != "" {
		out.CanonicalName = out.Model
	}

	// Log when provider is missing to help diagnose the issue
	if providerCode == "" {
		slog.Debug("live request from telemetry: missing provider_code",
			"request_id", requestID, "model", out.Model, "tenant_id", tenantID)
	}

	// ModelCategory fallback chain: from Model → from Provider → from Model pattern
	if out.Model != "" {
		out.ModelCategory = h.ModelVendorFor(ctx, out.Model)
	}
	if out.ModelCategory == "" && providerCode != "" {
		// Try inferring vendor from provider (e.g., "openai" provider → "openai" vendor)
		out.ModelCategory = VendorFromProvider(providerCode)
		if out.ModelCategory != "" {
			slog.Debug("live stream: inferred model_category from provider",
				"request_id", requestID, "provider", providerCode, "category", out.ModelCategory)
		}
	}
	if out.ModelCategory == "" && out.Model != "" {
		// Last resort: infer from model name patterns
		out.ModelCategory = InferVendorFromModel(out.Model)
		if out.ModelCategory != "" {
			slog.Debug("live stream: inferred model_category from model name pattern",
				"request_id", requestID, "model", out.Model, "category", out.ModelCategory)
		}
	}
	// 最终兜底：把 model 名字本身当作"原厂"显示。老板原话：
	//   "原厂"泳道没有正确从模型数据获取到原厂信息时，应该用固化的标准，
	//   再没有就直接用模型名称，不要用未知或其它来标记。
	if out.ModelCategory == "" {
		if out.Model != "" {
			out.ModelCategory = out.Model
		} else if out.CanonicalName != "" {
			out.ModelCategory = out.CanonicalName
		} else {
			out.ModelCategory = "其他"
		}
	}

	if status == "" {
		switch {
		case success:
			out.Status = "success"
		case errorKind != nil && strings.TrimSpace(*errorKind) != "":
			out.Status = "failure"
		default:
			out.Status = "in_progress"
		}
	} else {
		out.Status = status
	}

	// 2026-07-13: 主动探测 pill — 见 admin/probe_request_info.go 的 extractProbeInfo
	// （admin 包内直接调用，无需 import；同一文件内定义保持内聚）。
	probe := extractProbeInfo(entry)
	out.IsProbe = probe.IsProbe
	out.ProbeOrigin = probe.ProbeOrigin
	out.ProbeAttempt = probe.ProbeAttempt
	if entry != nil {
		if entry.ClientProfile != nil {
			out.ClientProfile = strings.TrimSpace(*entry.ClientProfile)
		}
		if entry.IdentityHash != nil {
			out.IdentityHash = strings.TrimSpace(*entry.IdentityHash)
		}
		if entry.CreditsCharged != nil {
			v := int(*entry.CreditsCharged)
			out.CreditsCharged = &v
		}
		// 2026-09-18: 缓存 token 投影（telemetry 已持久化 cache_read/write_tokens，
		// 这里只透传，可空语义保持）。
		if entry.CacheReadTokens != nil {
			out.CacheReadTokens = entry.CacheReadTokens
		}
		if entry.CacheWriteTokens != nil {
			out.CacheWriteTokens = entry.CacheWriteTokens
		}
		// 2026-10-28（live 拓扑·模型选择层表达轮）: 模型选择与压缩可观测字段。
		// 只透传既有持久化投影；缺省保持空（前端按「未知」渲染，不冒充）。
		// ClientModel 与入参 clientModel 同一事实源（入参就是从 entry 投出来的），
		// 入参优先；语义注意：auto 请求的 client_model 在 handler 侧已被改写为
		// 「选中的模型」（preAutoModel 只进 requestjourney），所以「客户端要的是
		// auto」这件事由 IsAutoRequest 表达，不能靠 ClientModel=="auto" 反推。
		if clientModel != "" {
			out.ClientModel = clientModel
		} else if entry.ClientModel != nil {
			out.ClientModel = strings.TrimSpace(*entry.ClientModel)
		}
		if entry.IsAutoRequest != nil && *entry.IsAutoRequest {
			out.IsAutoRequest = true
		}
		if entry.TaskType != nil {
			out.TaskType = strings.TrimSpace(*entry.TaskType)
		}
		if entry.TokenBand != nil {
			out.TokenBand = strings.TrimSpace(*entry.TokenBand)
		}
		// 2026-11-16（/live 阶段树 Phase 1）：上游协议（缓存命中率的**分母口径**
		// 判据）。缺省保持空 ⇒ 前端显示「—」，禁止用 0% 冒充。
		if entry.UpstreamProtocol != nil {
			out.UpstreamProtocol = strings.TrimSpace(*entry.UpstreamProtocol)
		}
		// 压缩实际发生判据（环回口径，2026-10-28）：strategy 非空且非
		// delta_append（增量组装不是压缩）。band 越线但 summary 失败的
		// 请求不算——档位观测与实际改写是两件事，见结构体注释的实测读数。
		if s := entry.CompressionStrategy; s != nil {
			switch strings.TrimSpace(*s) {
			case "", "delta_append":
			default:
				out.Compressed = true
			}
		}
		if entry.GwSessionID != nil && out.GwSessionID == "" {
			out.GwSessionID = strings.TrimSpace(*entry.GwSessionID)
		}
		// 2026-08-13 (V3.2 BE-A3): 主从请求关联字段。
		// OBS-BE2: request_type 归一到 24号 §3 冻结词表后再上线。
		if entry.ParentRequestID != nil {
			out.ParentRequestID = strings.TrimSpace(*entry.ParentRequestID)
		}
		if entry.RequestType != nil {
			out.RequestType = normalizeLiveRequestType(strings.TrimSpace(*entry.RequestType))
		}
	}

	return out
}

// AddDataHorizonCanary records a LOCAL terminal request that the session
// mirror should persist. At most one request per UTC minute is retained, plus
// a bounded recent window. Remote Redis notifications must never call this
// method: canaries are per gateway instance by construction.
func (h *LiveStreamSSEHub) AddDataHorizonCanary(requestID string, seenAt time.Time) {
	requestID = strings.TrimSpace(requestID)
	if requestID == "" {
		return
	}
	if seenAt.IsZero() {
		seenAt = time.Now().UTC()
	} else {
		seenAt = seenAt.UTC()
	}
	cutoff := seenAt.Add(-dataHorizonRecentTrafficWindow)
	bucket := seenAt.Truncate(time.Minute)

	h.lastActivityMu.Lock()
	defer h.lastActivityMu.Unlock()

	kept := h.dataHorizonCanaries[:0]
	for _, canary := range h.dataHorizonCanaries {
		if canary.SeenAt.Before(cutoff) {
			continue
		}
		if canary.SeenAt.Truncate(time.Minute).Equal(bucket) {
			// Keep the first eligible request in each minute. Replacing it with
			// every fresh request would let continuous traffic postpone the lag
			// threshold forever while the mirror is fully down.
			return
		}
		kept = append(kept, canary)
	}
	h.dataHorizonCanaries = append(kept, requestMirrorCanary{RequestID: requestID, SeenAt: seenAt})
}

func (h *LiveStreamSSEHub) DataHorizonCanaries() []requestMirrorCanary {
	h.lastActivityMu.RLock()
	defer h.lastActivityMu.RUnlock()
	return append([]requestMirrorCanary(nil), h.dataHorizonCanaries...)
}

// Stats 返回 SSE Hub 的监控指标
func (h *LiveStreamSSEHub) Stats() map[string]interface{} {
	h.mu.RLock()
	activeClients := len(h.clients)
	activeScopes := make(map[string]struct{}, activeClients)
	for client := range h.clients {
		scope := newLiveStreamScope(client.tenantID, client.isSuper)
		activeScopes[scope.cacheKey] = struct{}{}
	}
	h.mu.RUnlock()

	h.cachedSnapshotMu.RLock()
	cachedSnapshotEntries := len(h.cachedSnapshot)
	h.cachedSnapshotMu.RUnlock()

	h.lastActivityMu.RLock()
	lastActivity := h.lastActivity
	h.lastActivityMu.RUnlock()

	return map[string]interface{}{
		"active_clients":                   activeClients,
		"active_scope_subscriptions":       len(activeScopes),
		"total_connections":                atomic.LoadInt64(&h.totalConnections),
		"total_disconnections":             atomic.LoadInt64(&h.totalDisconnections),
		"auth_failures":                    atomic.LoadInt64(&h.authFailures),
		"broadcast_count":                  atomic.LoadInt64(&h.broadcastCount),
		"broadcast_drops":                  atomic.LoadInt64(&h.broadcastDrops),
		"cached_snapshot_baseline_present": atomic.LoadInt64(&h.cachedSnapshotBaselinePresent),
		"cached_snapshot_baseline_absent":  atomic.LoadInt64(&h.cachedSnapshotBaselineAbsent),
		"cached_snapshot_empty_skips":      atomic.LoadInt64(&h.cachedSnapshotEmptySkips),
		"cached_snapshot_evictions":        atomic.LoadInt64(&h.cachedSnapshotEvictions),
		"cached_snapshot_entries":          cachedSnapshotEntries,
		"last_activity":                    lastActivity.UTC().Format(time.RFC3339),
		"seconds_since_activity":           time.Since(lastActivity).Seconds(),
		// OBS-BE2: request_lifecycle delivery health.
		"lifecycle_actions_delivered":  atomic.LoadInt64(&h.actionsDelivered),
		"lifecycle_action_scan_errors": atomic.LoadInt64(&h.actionScanErrors),
		// 2026-08-25 (fix-154): recordQueue 背压信号 —— Redis 持续慢导致
		// 异步 Record 丢弃的累计条数 (与 broadcast_drops 对应)。
		"record_drops": h.recordDropsCount(),
	}
}
