// unified_detail.go — GET /api/admin/request-detail/{request_id}
// Unified request detail facade: memory → file → 会话族（session_turns）。
//
// 2026-10-20（迁移 890，v1 族整体退役）：facade 的第三段（v1 请求日志）
// 删除，元数据与正文都从会话族读（db.SessionFamilyTurnsSourceSQL /
// db.SessionFamilyBodiesSourceSQL）。
package admin

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	dbpkg "github.com/kaixuan/llm-gateway-go/db"
	"github.com/kaixuan/llm-gateway-go/domains/requestdetail"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"github.com/kaixuan/llm-gateway-go/settings"
)

// LocatorRetryConfig carries the L3 DB read-your-writes retry policy from
// env into the admin Locator. Zero Count / zero Delay fall back to the
// package defaults (2 / 100ms). Count==0 explicitly disables retry.
type LocatorRetryConfig struct {
	Count int
	Delay time.Duration
}

// SetRequestDetailStore wires the in-flight content store + locator.
func (h *Handler) SetRequestDetailStore(store *requestdetail.Store, retry ...LocatorRetryConfig) {
	h.requestDetailStore = store
	if store == nil {
		h.requestDetailLocator = nil
		return
	}
	cfg := LocatorRetryConfig{Count: 2, Delay: 100 * time.Millisecond}
	if len(retry) > 0 {
		cfg = retry[0]
		if cfg.Count == 0 {
			// explicit "disable" wins over the default
		} else if cfg.Count < 0 {
			cfg.Count = 2
		}
		if cfg.Delay < 0 {
			cfg.Delay = 100 * time.Millisecond
		}
	} else if h.requestDetailRetrySet {
		cfg = h.requestDetailRetry
	}
	h.requestDetailRetry = cfg
	h.requestDetailRetrySet = true
	locator := &requestdetail.Locator{
		Store:        store,
		DBRetryCount: cfg.Count,
		DBRetryDelay: cfg.Delay,
	}
	if h.db != nil {
		locator.Bodies = &pgBodyReader{db: h.db, fetch: h}
	}
	// 2026-08-30: route Redis-backed live-stream details through the
	// same locator so a click on a still-running swim lane resolves
	// without waiting for the eventual request-log write. The adapter
	// is nil-safe — when liveStreamRedisStore is nil (no Redis or
	// feature flag off), the live step is simply skipped.
	if h.liveStreamRedisStore != nil {
		locator.Live = &liveStreamLiveDetailAdapter{store: h.liveStreamRedisStore}
	}
	h.requestDetailLocator = locator
}

// SetHotzoneBodySource wires the **兜底**正文源（本地热区请求侧镜像）。
//
// ★ 为什么需要（2026-11-02 chat tab 空态根修）：PG 会话族正文的写入受
//
//	录制同意开关门控 ⇒ 同意关闭时一行正文都不落库 ⇒ 统一详情 bodies 为空
//	⇒ 前端「对话」页全空；而热区镜像里**同一批请求的正文仍在磁盘上**。
//	⇒ 本源只在 PG 三件套全空时补位，PG 有值时绝不覆盖。
//
// ★ requestsDir 是 H3 镜像子树根（{HotZone.Dir}/requests）；为空 ⇒ 不回源
//
//	（未装配热区 / 镜像关闭的环境保持原行为）。
func (h *Handler) SetHotzoneBodySource(requestsDir string) {
	if h.requestDetailLocator == nil {
		return
	}
	reader, ok := h.requestDetailLocator.Bodies.(*pgBodyReader)
	if !ok || reader == nil {
		return
	}
	reader.hotzone = NewHotzoneBodySource(requestsDir)
}

type bodyFetcher interface {
	fetchRequestBodies(ctx context.Context, requestID string) (requestBody, responseBody any, err error)
}

type queryRower interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

type pgBodyReader struct {
	db    queryRower
	fetch bodyFetcher
	// hotzone 是**兜底**正文源（本地热区请求侧镜像）。nil ⇒ 不回源。
	//
	// ★ 只在 PG 会话族三件套**全空**时才用（见 ReadSessionTurnsBodies）——
	//   PG 有正文时热区镜像绝不参与 ⇒ 回源不会覆盖权威载荷。
	hotzone *HotzoneBodySource
}

func (r *pgBodyReader) ReadRequestLogsBodies(ctx context.Context, requestID string, omitBody bool) (requestdetail.Bodies, requestdetail.Meta, error) {
	scope := requestdetail.LookupScopeFromContext(ctx)
	meta, err := r.loadRequestLogMeta(ctx, requestID, scope)
	if err != nil {
		return requestdetail.Bodies{}, requestdetail.Meta{}, err
	}
	canonicalRequestID := meta.RequestID
	if omitBody {
		return requestdetail.Bodies{}, meta, nil
	}
	reqBody, respBody, bodyErr := r.fetch.fetchRequestBodies(ctx, canonicalRequestID)
	if bodyErr != nil && !errors.Is(bodyErr, sql.ErrNoRows) {
		return requestdetail.Bodies{}, requestdetail.Meta{}, bodyErr
	}
	if bodyErr != nil {
		if errors.Is(bodyErr, sql.ErrNoRows) {
			// Keep the metadata so Locator can try session_turns before
			// returning a metadata-only detail.
			return requestdetail.Bodies{}, meta, requestdetail.ErrNotFound
		}
		return requestdetail.Bodies{}, requestdetail.Meta{}, bodyErr
	}
	bodies := requestdetail.Bodies{
		RequestBody:  anyToRaw(reqBody),
		ResponseBody: anyToRaw(respBody),
	}
	outbound, outboundErr := r.loadOutboundBody(ctx, canonicalRequestID)
	if outboundErr != nil && !errors.Is(outboundErr, requestdetail.ErrNotFound) {
		return requestdetail.Bodies{}, requestdetail.Meta{}, outboundErr
	}
	bodies.OutboundBody = outbound

	// A persisted body row may be partial (for example, a successful stream
	// with no captured response). Fill only missing fields from session_turns;
	// never replace fields that are already present in the bodies store.
	if len(bodies.RequestBody) == 0 || len(bodies.ResponseBody) == 0 || len(bodies.OutboundBody) == 0 {
		if sessionBodies, sessionMeta, sessionErr := r.ReadSessionTurnsBodies(ctx, canonicalRequestID, false); sessionErr == nil {
			if len(bodies.RequestBody) == 0 {
				bodies.RequestBody = sessionBodies.RequestBody
			}
			if len(bodies.ResponseBody) == 0 {
				bodies.ResponseBody = sessionBodies.ResponseBody
			}
			if len(bodies.OutboundBody) == 0 {
				bodies.OutboundBody = sessionBodies.OutboundBody
			}
			// ★ 正文可能来自**兜底回源**（热区镜像）⇒ 来源必须跟着搬过来，
			//   否则 Detail.Source 会谎称「request_logs」而正文其实来自磁盘镜像。
			if sessionMeta.BodySource != "" {
				meta.BodySource = sessionMeta.BodySource
			}
		} else if !errors.Is(sessionErr, requestdetail.ErrNotFound) {
			// A request-log body is already usable; session recovery is an
			// optional completion path and must not discard the primary payload.
			slog.WarnContext(ctx, "requestdetail: session body recovery failed", "request_id", canonicalRequestID, "error", sessionErr)
		}
	}
	if len(bodies.RequestBody) == 0 && len(bodies.ResponseBody) == 0 && len(bodies.OutboundBody) == 0 {
		return requestdetail.Bodies{}, meta, requestdetail.ErrNotFound
	}
	return bodies, meta, nil
}

func (r *pgBodyReader) loadRequestLogMeta(ctx context.Context, requestID string, scope requestdetail.LookupScope) (requestdetail.Meta, error) {
	var (
		canonicalRequestID string
		tenantID           string
		gwSessionID        sql.NullString
		gwTaskID           sql.NullString
		clientModel        sql.NullString
		status             sql.NullString
		success            sql.NullBool
		latencyMs          sql.NullInt32
	)
	tenantClause := ""
	args := []any{requestID}
	if !scope.Unrestricted {
		tenantClause = " AND tenant_id = $2"
		args = append(args, scope.TenantID)
	}

	// 2026-08-28 (audit follow-up, request-detail tenant gate):
	// tenant-scoped lookups MUST be enforced inside SQL, not just at the HTTP
	// handler. Otherwise a tenant_admin can still trip a cross-tenant collision
	// when:
	//   - tenant A and tenant B both wrote a row whose canonical request_id is
	//     shared (rare; usually via shared upstream id) but client_request_id
	//     collides more often because clients control that value.
	//   - the request_id path matches a row owned by another tenant.
	//
	// The HTTP handler still applies its post-fetch 404 gate (defense in depth);
	// SQL-level tenant filtering prevents the wrong row from ever being
	// scanned/serialized on the path.

	// 2026-08-27 OPTIMIZATION: Split OR into two separate queries for better index usage.
	// The previous OR query prevented efficient index usage. Now we try request_id first
	// (primary key lookup), then client_request_id if not found (indexed lookup).

	// 2026-10-20（迁移 890）：v1 族整体退役 ⇒ 原来的「v1 hot 表 → 视图冷扫」
	// 四腿退化为两腿：两条都读会话族原生源
	// （db.SessionFamilyTurnsSourceSQL，hot ∪ 母表 + 734 details 层）。
	//
	// 为什么是原生源而不是 canonical 视图：视图本身就是这两条腿的封装，
	// 走视图等于把同一份会话族数据查两遍；原生源的列名与视图逐字相同
	// （118 列同名同序），所以下方的扫描目标一个都不用改。
	//
	// request_id / client_request_id 两个谓词都能下推进会话族索引
	// （idx_session_turns_request_id / idx_session_turns_client_request_id），
	// 限制先于 118 列投影求值 ⇒ 命中行数级开销。
	//
	// Try request_id first (should be fast - primary key or indexed lookup)
	err := r.db.QueryRow(ctx, `
		SELECT rl.request_id, COALESCE(rl.tenant_id, ''),
		       rl.gw_session_id, rl.gw_task_id, rl.client_model,
		       rl.request_status, rl.success, rl.latency_ms
		  FROM `+dbpkg.SessionFamilyTurnsSourceSQL()+` rl
		 WHERE rl.request_id = $1`+tenantClause+`
		 LIMIT 1
	`, args...).Scan(&canonicalRequestID, &tenantID, &gwSessionID, &gwTaskID, &clientModel, &status, &success, &latencyMs)

	// If not found by request_id, try client_request_id
	if errors.Is(err, pgx.ErrNoRows) {
		err = r.db.QueryRow(ctx, `
			SELECT rl.request_id, COALESCE(rl.tenant_id, ''),
			       rl.gw_session_id, rl.gw_task_id, rl.client_model,
			       rl.request_status, rl.success, rl.latency_ms
			  FROM `+dbpkg.SessionFamilyTurnsSourceSQL()+` rl
			 WHERE rl.client_request_id = $1`+tenantClause+`
			 ORDER BY rl.ts DESC
			 LIMIT 1
		`, args...).Scan(&canonicalRequestID, &tenantID, &gwSessionID, &gwTaskID, &clientModel, &status, &success, &latencyMs)
	}

	if errors.Is(err, pgx.ErrNoRows) {
		return requestdetail.Meta{}, requestdetail.ErrNotFound
	}
	if err != nil {
		return requestdetail.Meta{}, err
	}
	// 2026-08-28 (audit follow-up): when the SQL lookup was tenant-scoped, the
	// returned tenant_id is the row's stored tenant. A non-empty mismatch with
	// the caller's scope would only happen if RLS/role bypass GUCs widened the
	// view — defense in depth: refuse to leak a cross-tenant row.
	if !scope.Unrestricted && (scope.TenantID == "" || tenantID == "" || tenantID != scope.TenantID) {
		return requestdetail.Meta{}, requestdetail.ErrNotFound
	}
	meta := requestdetail.Meta{RequestID: canonicalRequestID, TenantID: tenantID}
	if gwSessionID.Valid {
		v := gwSessionID.String
		meta.GwSessionID = &v
	}
	if gwTaskID.Valid {
		v := gwTaskID.String
		meta.GwTaskID = &v
	}
	if clientModel.Valid {
		v := clientModel.String
		meta.ClientModel = &v
	}
	if status.Valid {
		v := status.String
		meta.Status = &v
	}
	if success.Valid {
		v := success.Bool
		meta.Success = &v
	}
	if latencyMs.Valid {
		v := int(latencyMs.Int32)
		meta.LatencyMs = &v
	}
	return meta, nil
}

func (r *pgBodyReader) loadOutboundBody(ctx context.Context, requestID string) (json.RawMessage, error) {
	var raw []byte

	// Body tables are intentionally tenant-neutral after migration 604. The
	// canonical request ID was resolved through a tenant-scoped metadata query;
	// use that immutable identity for the body lookup rather than duplicating a
	// removed tenant_id column in the body schema.
	// 2026-10-20（迁移 890）：v1 族整体退役 ⇒ 正文只有一条腿：会话族
	// （session_bodies hot ∪ 父表，db.SessionFamilyBodiesSourceSQL）。
	//
	// 被删掉的两条腿分别是「v1 hot 正文表」与「v1 bodies 视图冷扫」；
	// 冷扫那条原本就是「证明缺席」——columnar 分区无 btree，154 实测单 id
	// miss 59s，30s ctx 必超时，而超时不是 ErrNoRows，挂在 ErrNoRows 分支下
	// 的兜底永远够不着（unified 全量 500 的直接根因）。v1 表退役后这个
	// 超时面直接消失，正文只可能来自会话族。
	err := r.db.QueryRow(ctx, `
		SELECT outbound_body::text
		  FROM `+dbpkg.SessionFamilyBodiesSourceSQL()+`
		 WHERE request_id = $1
		 LIMIT 1
	`, requestID).Scan(&raw)

	if errors.Is(err, pgx.ErrNoRows) {
		return nil, requestdetail.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, nil
	}
	if int64(len(raw)) > requestdetail.MaxBodyFileSize {
		return nil, fmt.Errorf("%w: %d bytes (limit %d)", requestdetail.ErrBodyTooLarge, len(raw), requestdetail.MaxBodyFileSize)
	}
	return json.RawMessage(raw), nil
}

func (r *pgBodyReader) ReadSessionTurnsBodies(ctx context.Context, requestID string, omitBody bool) (requestdetail.Bodies, requestdetail.Meta, error) {
	var (
		sessionID     string
		turnNo        int
		tenantID      string
		requestDelta  []byte
		responseDelta []byte
		outboundBody  []byte
		model         sql.NullString
		latencyMs     sql.NullInt32
		turnTs        sql.NullTime
	)
	// 2026-08-28 (audit follow-up): session_turns already joins on
	// tenant_id; for restricted lookups, pin t.tenant_id to the caller's scope
	// so a cross-tenant row never enters the result set, then double-check
	// after scan as defense-in-depth.
	scope := requestdetail.LookupScopeFromContext(ctx)
	tenantClause := ""
	tenantArg := ""
	if !scope.Unrestricted {
		tenantClause = " AND t.tenant_id = $2"
		tenantArg = scope.TenantID
	}

	bodyColumns := "NULL::text, NULL::text, NULL::text"
	bodyJoin := ""
	if !omitBody {
		bodyColumns = "b.request_delta, b.response_delta, b.outbound_body"
		bodyJoin = `
		  LEFT JOIN public.session_bodies_unified b
		    ON b.tenant_id = t.tenant_id
		   AND b.session_id = t.session_id
		   AND b.turn_no = t.turn_no
		   AND b.request_id = t.request_id`
	}
	args := []any{requestID}
	if !scope.Unrestricted {
		args = append(args, tenantArg)
	}
	err := r.db.QueryRow(ctx, `
		SELECT t.session_id, t.turn_no, t.tenant_id,
		       `+bodyColumns+`,
		       t.model, t.latency_ms, t.ts
		  FROM public.session_turns_with_current_month t`+bodyJoin+`
		 WHERE t.request_id = $1`+tenantClause+`
		 ORDER BY t.ts DESC NULLS LAST
		 LIMIT 1
	`, args...).Scan(&sessionID, &turnNo, &tenantID, &requestDelta, &responseDelta, &outboundBody, &model, &latencyMs, &turnTs)
	if errors.Is(err, pgx.ErrNoRows) {
		return requestdetail.Bodies{}, requestdetail.Meta{}, requestdetail.ErrNotFound
	}
	if err != nil {
		return requestdetail.Bodies{}, requestdetail.Meta{}, err
	}
	if !scope.Unrestricted && (scope.TenantID == "" || tenantID == "" || tenantID != scope.TenantID) {
		return requestdetail.Bodies{}, requestdetail.Meta{}, requestdetail.ErrNotFound
	}
	meta := requestdetail.Meta{
		RequestID:   requestID,
		TenantID:    tenantID,
		GwSessionID: &sessionID,
		TurnNumber:  &turnNo,
	}
	if model.Valid {
		v := model.String
		meta.ClientModel = &v
	}
	if latencyMs.Valid {
		v := int(latencyMs.Int32)
		meta.LatencyMs = &v
	}
	// Subtask 3 — body_status two-state contract. The locator returns this
	// through requestdetail.Meta so any consumer (admin request-detail facade,
	// future dashboards) can decide whether to surface a "bodies unavailable"
	// hint instead of failing the request. When omitBody is true the three
	// body columns are never fetched (NULL placeholders): there is nothing
	// to classify, so BodyStatus stays unset — per types.go, missing means
	// "unknown / not computed". A metadata-only fetch must not fabricate
	// "unavailable" (R73 audit M-3: that was a false signal for any future
	// Meta.BodyStatus consumer).
	if !omitBody {
		meta.BodyStatus = classifyBodyStatus(requestDelta, responseDelta, outboundBody)
	}
	bodies := requestdetail.Bodies{
		RequestBody:  json.RawMessage(requestDelta),
		ResponseBody: json.RawMessage(responseDelta),
		OutboundBody: json.RawMessage(outboundBody),
	}
	// 正文来源默认是 PG 会话族。
	meta.BodySource = requestdetail.SourceSessionTurns
	// ★★ 兜底回源：热区镜像（2026-11-02 chat tab 空态根修）。
	//
	// PG 会话族正文的写入**受录制同意门控**（domains/session/v2/bodies_writer.go）：
	// 同意关闭 ⇒ 一行不写 ⇒ 三件套全空 ⇒ 前端「对话」页四个页签全空，
	// 而**同一批请求的正文在热区镜像里仍然存在**（H3 镜像不受该门控）。
	// ⇒ PG 全空时用镜像补位；PG 有值时**绝不**用镜像覆盖（权威载荷优先）。
	//
	// ★ ★ 回源**也受同一个同意门控**：录制同意关闭的租户，「正文不可用」
	//   是它的产品语义（回放/摘要/取证一律 recording_unavailable）⇒
	//   镜像里有正文也不许在详情接口吐出来 ⇒ 否则同意开关对详情面形同虚设。
	//   ⇒ 这里只在【该租户已开启录制同意】时回源。
	//
	// ★ 只在 !omitBody 时回源：omitBody 是元数据快路径，不该付磁盘 IO。
	if !omitBody && len(bodies.RequestBody) == 0 && len(bodies.ResponseBody) == 0 && len(bodies.OutboundBody) == 0 &&
		r.hotzone != nil && settings.RecordingConsentEnabled(tenantID) {
		var at time.Time
		if turnTs.Valid {
			at = turnTs.Time
		}
		if hb, ok, hzErr := r.hotzone.Lookup(tenantID, requestID, at); hzErr != nil {
			// 回源失败**不是**详情失败：正文缺失只降级为 body_status=unavailable。
			slog.WarnContext(ctx, "requestdetail: hotzone mirror fallback failed",
				"request_id", requestID, "tenant_id", tenantID, "error", hzErr)
		} else if ok {
			bodies = hb
			meta.BodySource = requestdetail.SourceHotzoneMirror
			// 正文有了 ⇒ body_status 必须重算（否则仍停在 unavailable ⇒ 前端
			// 会把「有正文」也显示成「正文未落库」——又一处错的量具）。
			meta.BodyStatus = classifyBodyStatus(hb.RequestBody, hb.ResponseBody, hb.OutboundBody)
		}
	}
	return bodies, meta, nil
}

func anyToRaw(v any) json.RawMessage {
	if v == nil {
		return nil
	}
	switch t := v.(type) {
	case json.RawMessage:
		return t
	case []byte:
		return json.RawMessage(t)
	case string:
		return requestdetail.DecodeRaw(&t)
	default:
		b, err := json.Marshal(t)
		if err != nil {
			return nil
		}
		return b
	}
}

func (h *Handler) handleUnifiedRequestDetail(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	if h.requestDetailLocator == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "request detail store not configured", nil)
		return
	}
	prefix := "/api/admin/request-detail/"
	if !strings.HasPrefix(r.URL.Path, prefix) {
		respPkg.WriteJSONError(w, http.StatusNotFound, "not found", nil)
		return
	}
	requestID := strings.Trim(strings.TrimPrefix(r.URL.Path, prefix), "/")
	if err := requestdetail.ValidateRequestID(requestID); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid request id", nil)
		return
	}
	// Idle heartbeat tiles are Redis markers (idle-*), not persisted requests.
	// Reject before locator so deep links do not 404-spin as "missing detail".
	if isIdleMarkerRequestID(requestID) {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "idle_marker: not a persisted request", nil)
		return
	}
	omitBody := r.URL.Query().Get("omit_body") == "1" || r.URL.Query().Get("omit_body") == "true"
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	ctx = requestdetail.WithLookupScope(ctx, requestdetail.LookupScope{
		TenantID:     GetTenantID(r),
		Unrestricted: IsSuperAdminOrLegacy(r),
	})
	detail, err := h.requestDetailLocator.Get(ctx, requestID, omitBody)
	if errors.Is(err, requestdetail.ErrNotFound) {
		probeDetail, probeErr := h.loadProbeLaneDetail(ctx, requestID)
		if probeErr == nil && probeDetail != nil {
			detail = probeDetail
		} else if probeErr != nil && !errors.Is(probeErr, requestdetail.ErrNotFound) {
			slog.Error("probe lane detail lookup failed", "request_id", requestID, "error", probeErr)
			writeInternalErr(w, "failed to load request detail", probeErr)
			return
		} else {
			respPkg.WriteJSONError(w, http.StatusNotFound, "request detail not found", nil)
			return
		}
	} else if errors.Is(err, requestdetail.ErrBodyTooLarge) {
		respPkg.
			// 2026-08-29 (audit follow-up): a body that exceeds MaxBodyFileSize
			// is a request-level constraint violation, not a server failure.
			// Mapping to 500 misleads operators and clients; 413 is correct.
			WriteJSONError(w, http.StatusRequestEntityTooLarge, "request body exceeds 10MB limit", nil)
		return
	} else if err != nil {
		slog.Error("request detail lookup failed", "request_id", requestID, "error", err)
		writeInternalErr(w, "failed to load request detail", err)
		return
	}
	// 2026-08-26 (P1-29 fix): the previous implementation only checked
	// tenant isolation for PersistencePersisted details, leaving the
	// in-flight / on-disk path (PersistenceInFlight) open to a tenant
	// admin who knew / guessed another tenant's request_id. Apply the
	// same gate to ALL sources: a tenant_admin may only see details
	// whose TenantID matches their own. An empty TenantID on the
	// detail is treated as "unknown origin" and denied for tenant_admins
	// (fail-closed) — legacy in-flight meta written before this commit
	// has no tenant recorded and must not leak across tenants.
	if !IsSuperAdminOrLegacy(r) {
		tenant := GetTenantID(r)
		if detail.Meta.TenantID == "" || detail.Meta.TenantID != tenant {
			respPkg.WriteJSONError(w, http.StatusNotFound, "request detail not found", nil)
			return
		}
	}
	// ★ 录制同意状态随详情一起给出（2026-11-02 chat tab 空态根修）：
	//   「正文为空」有 ①本来就没正文 ②租户没开录制同意 两种成因，
	//   只给 body_status=unavailable 时前端只能显示「无消息」⇒ 把 ② 读成 ①。
	//   ⇒ 与会话族三路列表同口径同字段名（session_recording_consent 的租户级值）。
	consent := settings.RecordingConsentEnabled(detail.Meta.TenantID)
	detail.RecordingConsent = &consent
	respPkg.WriteJSON(w, http.StatusOK, detail)
}
