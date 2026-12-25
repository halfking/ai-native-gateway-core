// admin/content_access.go — T-04（2026-12-25）管理面「正文查看分权与审计」闸。
//
// 口径来源：03 §五 Q4（问卷超时自动选中推荐项，非 owner 显式确认；可随时改）：
//
//	Q4-a：Bank Profile 下 super_admin 无内容审计员角色亦禁看正文；
//	Q4-c：审计写不进去即拒绝访问（fail-closed；正文审计面同步落地）。
//
// 设计（全部落在 AdminMiddleware 这一条统一入口上，见 admin/auth.go）：
//
//	① ops_readonly：只读角色。写方法（GET/HEAD/OPTIONS 之外）一律 403，仅
//	   /api/auth/change-password 与 /api/auth/logout 例外；正文接口一律 403。
//	② Bank Profile（按调用方租户判，与 security/kernel.Config.ProfileForTenant
//	   同源；开关值非法 ⇒ 按 Bank fail-closed）：正文接口只允许持
//	   content_auditor 角色的身份访问 —— super_admin / admin_key / tenant_admin
//	   无该角色同样 403。
//	③ content_auditor（任何画像）：每次访问正文接口必须带事由头
//	   X-Content-Access-Reason（非空、≤512 rune），并**同步**写
//	   routing_audit_log；写审计失败 ⇒ 503 拒绝访问（fail-closed）。
//	④ default 画像 + 既有角色（super_admin / admin_key / tenant_admin 等）：
//	   不进正文闸，行为与既往逐字节一致（零行为变更）。
//
// 覆盖范围（「正文接口」＝响应中含业务正文载荷、或正文截断预览/派生文本
// （request_preview / response_preview / TurnDigest 的 user_input、
// assistant_output / content_summary / content_title / Memora 事实文本 /
// 会话消息）的读面 —— 口径按 03 §1.2「运维只看指标、配置与审计元数据」以及
// 02 §「ops_readonly 无法查到任何业务正文」，宁宽勿漏）：
//
//	① /api/admin/request-detail/{id}         （omit_body=1 元数据放行）
//	② /api/admin/sessions 与 /api/admin/sessions/...（整段：turns 列表带
//	   TurnDigest 正文、turns/bodies、sanitize-matches、detail v2、summary、
//	   trash…）—— ops 的指标面走 /api/admin/dashboard/* 与
//	   /api/admin/session-analytics/{stats,activity,cost-trend,…}（不受影响）
//	③ /api/admin/session-compare
//	④ /api/admin/session-export、/session-export/pack
//	⑤ /api/admin/session-audit 与 /api/admin/session-audit/{id}、/export
//	   （content_summary/content_title）；/stats 仅聚合计数 ⇒ 放行
//	⑥ /api/admin/session-clusters 与子路径（成员带会话标题）
//	⑦ /api/admin/session-analytics（列表带 title/summary/user_intent）与
//	   /api/admin/session-analytics/{id}、/{id}/export、/top-sessions 等；
//	   仅 stats/model-breakdown/session-shape/health-distribution/filter-options/
//	   activity/cost-trend/latency-trend/health-trend/clients*/tasks*/users*/v2*
//	   这些纯聚合/维度子路径放行
//	⑧ /api/admin/turns 与子路径（TurnDigest 含 user_input/assistant_output）
//	⑨ /api/admin/probe/lane/{requests,live}  （带 request_preview）
//	⑩ /api/admin/pi-analysis/results 与子路径（evidence 带 request_preview）
//	⑪ /api/admin/sanitize-rules/blocked-reviews（命中上下文带请求/响应文本）
//	⑯ /api/admin/annotations/first-turn-samples（title / last_request_summary）
//	⑰ /api/admin/pi-analysis/queue 与子路径（input_text 为用户提示词原文）
//	⑱ /api/admin/prompt-injection/detections（evidence_text 命中片段）
//	⑲ /api/admin/session-approvals 与子路径（DetectResult 的 sensitive_words
//	   与 threats[].evidence 为用户输入命中片段）
//	⑫ /api/sessions 与 /api/sessions/...（会话管理旧面：detail 带 request_preview）
//	⑬ /api/logs 与 /api/logs/...：列表行带 request_preview/response_preview、
//	   详情带完整 request_body/response_body；仅 top-models / top-problems
//	   （聚合元数据）、/{id}/attachments（附件元数据列表）、omit_body=1 放行
//	⑭ /api/system/memora-sessions、memora-context/*、memora-query/*、
//	   session-messages/*、no-topic-session/*/messages（Memora 事实/会话消息）
//	⑮ /api/attachments/*（附件本体，业务数据）
//
// 不在本闸范围（有自身鉴权边界，或经核对为纯元数据）：
//   - /api/admin/bodies/{body_ref...}（handleControlledBody：service JWT 专用，
//     显式绕过人类 admin 中间件）
//   - SuperAdminMiddleware 包装的端点（仅 super_admin/admin_key；已核对均为
//     配置/审计元数据，无正文接口）
//   - /api/self-check/*（网关自检探针，响应为系统合成提示词，非业务正文）
//   - /api/candidate-failures*、/api/vendors/credentials/*/error-detail 等
//     错误摘要字段（经 SanitizeErrorText 截断/脱敏的上游错误文本，按元数据）
package admin

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgconn"

	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	seckernel "github.com/kaixuan/llm-gateway-go/security/kernel"
)

const (
	// ContentAccessReasonHeader 是内容审计员访问正文接口时必带的事由头。
	// ★ 只用请求头，不用查询参数：查询串会进 access log / 浏览器历史，
	//   事由里可能含业务敏感信息（如工单号、客户名）。
	ContentAccessReasonHeader = "X-Content-Access-Reason"

	// contentAccessAuditAction 写入 routing_audit_log.action 的固定动作名。
	contentAccessAuditAction = "content.access.view"

	// maxContentAccessReasonLen 事由最大长度（rune）。
	maxContentAccessReasonLen = 512

	// contentAuditInsertSQL 与既有 admin auditLog 同表同列形态（after_json jsonb）。
	contentAuditInsertSQL = `INSERT INTO routing_audit_log (actor, action, target_type, target_id, after_json) VALUES ($1, $2, $3, $4, $5::text::jsonb)`
)

// contentAuditExecer 是正文访问审计的最小执行面（*pgxpool.Pool 满足；
// 测试用 pgxmock 注入）。
type contentAuditExecer interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
}

// contentEndpointAction 判定本次请求是否命中「正文接口」，命中时返回动作标签
// （写入审计的 target_type），未命中返回 ""。
//
// ★ 只做纯函数判定（路径 + omit_body 开关），不发 DB/网络；单测表驱动覆盖。
func contentEndpointAction(r *http.Request) string {
	if r == nil || r.URL == nil {
		return ""
	}
	p := r.URL.Path
	switch {
	case strings.HasPrefix(p, "/api/admin/request-detail/"):
		if contentOmitBody(r) {
			return ""
		}
		return "request_detail"

	// ② 会话族（admin）：列表行带 summary/title，子路径带 TurnDigest 正文、
	//    bodies、sanitize-matches、detail v2 增量等 ⇒ 整段按正文口径拦。
	case p == "/api/admin/sessions" || strings.HasPrefix(p, "/api/admin/sessions/"):
		return "session_content"

	case p == "/api/admin/session-compare" || strings.HasPrefix(p, "/api/admin/session-compare/"):
		return "session_compare"

	case p == "/api/admin/session-export" || strings.HasPrefix(p, "/api/admin/session-export/"):
		return "session_export"

	// ⑤ 会话审计记录含 content_summary / content_title（正文派生文本）；
	//    /stats 仅聚合计数 ⇒ 元数据放行。
	case p == "/api/admin/session-audit/stats":
		return ""
	case p == "/api/admin/session-audit" || strings.HasPrefix(p, "/api/admin/session-audit/"):
		return "session_audit"

	case p == "/api/admin/session-clusters" || strings.HasPrefix(p, "/api/admin/session-clusters/"):
		return "session_clusters"

	// ⑦ 会话分析面：只有纯聚合/维度子路径按元数据放行。
	case p == "/api/admin/session-analytics":
		return "session_analytics"
	case strings.HasPrefix(p, "/api/admin/session-analytics/"):
		rest := strings.Trim(strings.TrimPrefix(p, "/api/admin/session-analytics/"), "/")
		if sessionAnalyticsSubpathIsMetadata(rest) {
			return ""
		}
		return "session_analytics"

	case p == "/api/admin/turns" || strings.HasPrefix(p, "/api/admin/turns/"):
		return "turns_digest"

	case p == "/api/admin/probe/lane/requests" || p == "/api/admin/probe/lane/live":
		return "probe_lane"

	case p == "/api/admin/pi-analysis/results" || strings.HasPrefix(p, "/api/admin/pi-analysis/results/"):
		return "pi_analysis_evidence"

	// ⑰ PI 分析队列（列表与 /queue/{id} 详情/取证）：input_text 是用户
	//    提示词原文，error_details / detection_layers 也可能带请求上下文
	//    ⇒ 整段按正文口径拦（仅 /stats 为聚合元数据）。
	//    ★ 2026-12-25 复核补漏（Verifier 指出）：原闸只覆盖 /results。
	case p == "/api/admin/pi-analysis/queue" || strings.HasPrefix(p, "/api/admin/pi-analysis/queue/"):
		return "pi_analysis_queue"

	case p == "/api/admin/sanitize-rules/blocked-reviews":
		return "sanitize_block_review"

	// ⑯ 首轮标注工作台：行内带 sessions.title / last_request_summary
	//    （会话标题或截断请求预览）⇒ 按正文口径拦；/annotations/samples
	//    只有元数据与标注结论（无标题/正文）⇒ 不在此列。
	//    ★ 2026-12-25 复核补漏。
	case p == "/api/admin/annotations/first-turn-samples" || strings.HasPrefix(p, "/api/admin/annotations/first-turn-samples/"):
		return "annotation_first_turn"

	// ⑱ 提示注入检测记录：evidence_text 为命中的用户输入片段
	//    ⇒ 按正文口径拦（/prompt-injection/stats 为聚合元数据）。
	//    ★ 2026-12-25 复核补漏。
	case p == "/api/admin/prompt-injection/detections" || strings.HasPrefix(p, "/api/admin/prompt-injection/detections/"):
		return "pi_detection_evidence"

	// ⑲ 会话审批队列与详情：DetectResult 带 sensitive_words（命中的敏感词）
	//    与 threats[].evidence（用户输入命中片段，≤50 字符）⇒ 按正文口径拦；
	//    approve/reject 等写动作另由只读角色闸拦截。
	//    ★ 2026-12-25 复核补漏。
	case p == "/api/admin/session-approvals" || strings.HasPrefix(p, "/api/admin/session-approvals/"):
		return "session_approval_evidence"

	// ⑫ 会话管理旧面（/api/sessions/detail 带 request_preview、列表/标题等）。
	case p == "/api/sessions" || strings.HasPrefix(p, "/api/sessions/"):
		return "session_management"

	// ⑬ 日志面：列表行带 request_preview/response_preview/transform_summary，
	//    详情带完整 request_body/response_body。
	case p == "/api/logs" || p == "/api/logs/":
		return "request_log_list"
	case strings.HasPrefix(p, "/api/logs/"):
		rest := strings.Trim(strings.TrimPrefix(p, "/api/logs/"), "/")
		// 与 admin/logs.go handleLogs 的分支表同源：这些子路径不是正文读面。
		switch rest {
		case "top-models", "top-problems":
			return ""
		}
		if strings.HasSuffix(rest, "/attachments") {
			return ""
		}
		if contentOmitBody(r) {
			return ""
		}
		return "request_log_detail"

	// ⑭ 系统面：Memora 事实正文 / 会话消息。
	case p == "/api/system/memora-sessions",
		strings.HasPrefix(p, "/api/system/memora-context/"),
		strings.HasPrefix(p, "/api/system/memora-query/"),
		strings.HasPrefix(p, "/api/system/session-messages/"):
		return "session_messages"
	case strings.HasPrefix(p, "/api/system/no-topic-session/") && strings.HasSuffix(p, "/messages"):
		return "no_topic_session_messages"

	// ⑮ 附件本体（业务数据）。
	case strings.HasPrefix(p, "/api/attachments/"):
		return "attachment_download"
	}
	return ""
}

// sessionAnalyticsSubpathIsMetadata 判 /api/admin/session-analytics/ 之后的
// 子路径是否为「纯聚合/维度」读面（不含会话标题 / 摘要 / 正文预览）。
// 不在白名单里的子路径（会话 id 详情、/export、/panorama、/top-sessions、
// /tags…）一律按正文口径拦（fail-closed 方向：宁可多拦）。
func sessionAnalyticsSubpathIsMetadata(rest string) bool {
	if rest == "" {
		return false
	}
	parts := strings.Split(rest, "/")
	switch parts[0] {
	case "stats", "model-breakdown", "session-shape", "health-distribution",
		"filter-options", "activity", "cost-trend", "latency-trend",
		"health-trend", "clients", "tasks", "users", "v2":
		return true
	}
	return false
}

func contentOmitBody(r *http.Request) bool {
	if r == nil || r.URL == nil {
		return false
	}
	v := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("omit_body")))
	return v == "1" || v == "true"
}

// isReadOnlyRoleAllowedPostPath 是只读角色仍可执行的写方法路径白名单
// （账号自身口令/会话管理；既不写业务配置也不读正文）。
func isReadOnlyRoleAllowedPostPath(path string) bool {
	switch path {
	case "/api/auth/change-password", "/api/auth/logout":
		return true
	}
	return false
}

// enforceReadOnlyRoleGate 挡下只读角色（ops_readonly / content_auditor）的
// 写方法请求。返回 true 表示已写 403 响应、调用方应直接返回。
func enforceReadOnlyRoleGate(w http.ResponseWriter, r *http.Request, auth *AuthContext) bool {
	if auth == nil {
		return false
	}
	if !auth.HasRole(RoleOpsReadonly) && !auth.HasRole(RoleContentAuditor) {
		return false
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	}
	if isReadOnlyRoleAllowedPostPath(r.URL.Path) {
		return false
	}
	respPkg.WriteJSONError(w, http.StatusForbidden, "read-only role cannot perform write operations", nil)
	return true
}

// contentAccessReason 从事由头取非空且不超长的事由。
func contentAccessReason(r *http.Request) (string, bool) {
	reason := strings.TrimSpace(r.Header.Get(ContentAccessReasonHeader))
	if reason == "" || utf8.RuneCountInString(reason) > maxContentAccessReasonLen {
		return "", false
	}
	return reason, true
}

// enforceContentAccess 执行正文查看分权与审计。返回 true 表示已写错误响应
// （403/400/503）、调用方应直接返回；返回 false 表示放行到下游 handler。
func enforceContentAccess(w http.ResponseWriter, r *http.Request, auth *AuthContext, db contentAuditExecer) bool {
	action := contentEndpointAction(r)
	if action == "" {
		return false
	}
	if auth == nil {
		respPkg.WriteJSONError(w, http.StatusUnauthorized, "authentication required", nil)
		return true
	}
	// ① ops_readonly：任何画像下都禁看正文。
	if auth.HasRole(RoleOpsReadonly) {
		respPkg.WriteJSONError(w, http.StatusForbidden, "content access is forbidden for ops_readonly", nil)
		return true
	}
	// ② 按调用方租户判 Bank（解析失败 ⇒ fail-closed 按 Bank）。
	bank, err := seckernel.BankProfileActiveForTenantFromEnv(auth.TenantID)
	if err != nil {
		slog.Warn("content access: bank profile env parse failed; treating as Bank (fail-closed)",
			"error", err, "tenant_id", auth.TenantID)
		bank = true
	}
	auditor := auth.HasRole(RoleContentAuditor)
	if bank && !auditor {
		respPkg.WriteJSONError(w, http.StatusForbidden,
			"content access under Bank profile requires content_auditor role", nil)
		return true
	}
	if !auditor {
		// default 画像 + 既有角色：不进正文闸，行为不变。
		return false
	}
	// ③ content_auditor：必带事由 + 同步写审计，写失败即拒绝。
	reason, ok := contentAccessReason(r)
	if !ok {
		respPkg.WriteJSONError(w, http.StatusBadRequest,
			"missing or invalid "+ContentAccessReasonHeader+" header (non-empty, max 512 chars)", nil)
		return true
	}
	if err := writeContentAccessAudit(r, auth, db, action, reason); err != nil {
		slog.Error("content access audit write failed; denying access (fail-closed)",
			"action", action, "path", r.URL.Path, "tenant_id", auth.TenantID, "error", err)
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "content access audit unavailable", nil)
		return true
	}
	return false
}

// writeContentAccessAudit 同步写一条正文访问审计。失败即返回 error（调用方
// fail-closed 拒绝访问）。审计载荷只含元数据：动作、路径、方法、事由、租户、
// 操作者；**不含正文、不含任何查询参数值**（只记键名，避免 ?token= 入审计）。
func writeContentAccessAudit(r *http.Request, auth *AuthContext, db contentAuditExecer, action, reason string) error {
	if db == nil {
		return errors.New("audit sink not configured")
	}
	details := map[string]any{
		"action":    action,
		"path":      r.URL.Path,
		"method":    r.Method,
		"reason":    reason,
		"tenant_id": auth.TenantID,
		"username":  auth.Username,
		"role":      RoleContentAuditor,
	}
	if keys := sortedQueryKeys(r); len(keys) > 0 {
		details["query_keys"] = keys
	}
	payload, err := json.Marshal(details)
	if err != nil {
		payload = []byte("null")
	}
	payload = sanitizeJSONBPayload(payload)
	actor := strings.TrimSpace(auth.Username)
	if actor == "" {
		actor = "unknown"
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	_, err = db.Exec(ctx, contentAuditInsertSQL, actor, contentAccessAuditAction, action, int64(0), string(payload))
	return err
}

func sortedQueryKeys(r *http.Request) []string {
	if r == nil || r.URL == nil {
		return nil
	}
	q := r.URL.Query()
	if len(q) == 0 {
		return nil
	}
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
