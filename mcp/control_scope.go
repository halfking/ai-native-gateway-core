package mcp

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/kaixuan/llm-gateway-go/internal/httpx"
)

// ---------------------------------------------------------------------------
// 控制面 scope 鉴权：业务 key 按细粒度能力位访问控制面
//
// 现状（改造前）：控制面**只认管理令牌** ⇒ 网关签发的业务 key（哪怕带
// mcp.admin scope）对控制面毫无作用；key 的 scope 与控制面完全脱节。
//
// 本文件把鉴权扩成「管理令牌 OR 持有对应 scope 的 key」，并给出**逐条可
// 断言**的失败口径。
//
// ★ 契约纪律（为什么这里没有任何 JSON-RPC 错误码）：控制面是**普通 HTTP
//   管理 API**（响应体形如 {"error": "..."}），不是 JSON-RPC 面 ⇒ 本机制
//   **不占用任何 JSON-RPC 错误码**；既有的 -32000~-32007 与既有响应体逐字
//   不动，既有码的取值范围不受影响。
//
// ★ 失败口径（HTTP 状态 + 响应体）：
//
//	无凭据，且管理令牌已配置              ⇒ 401 {"error":"unauthorized"}
//	凭据无效（既非管理令牌也非有效 key）  ⇒ 401 {"error":"unauthorized"}
//	无凭据/凭据无效，且管理令牌**未配置** ⇒ 503 {"error":"control plane disabled: admin token not configured"}
//	凭据有效但 scope 不足                 ⇒ 403 {"error":"forbidden","required_scope":"…","granted_scopes":[…]}
//	账本不可达（判不出 key 是否有效）      ⇒ 503 {"error":"control plane unavailable: credential ledger unreachable"}
//	key 访问其它租户                       ⇒ 403 {"error":"forbidden","reason":"tenant_mismatch"}
//
// ★ 与数据面的**刻意差异**：数据面对账本故障保持既有的 fail-open（放行、交由
//   上游校验）；控制面必须 **fail-closed** —— 管理动作（注册/变更/签发）在
//   身份无法判定时放行，等于把「谁有权改网关」交给网络位置来回答。
// ---------------------------------------------------------------------------

// controlIdentityKey 是控制面身份在请求上下文里的键。
type controlIdentityKey struct{}

// withControlIdentity 把已通过鉴权的身份挂到请求上下文。
//
// 供后续 handler 读取（租户收口、签发时的权限放大防护）。
func withControlIdentity(r *http.Request, id *Identity) *http.Request {
	if id == nil {
		return r
	}
	return r.WithContext(context.WithValue(r.Context(), controlIdentityKey{}, id))
}

// controlIdentity 取请求上下文里的控制面身份（没有 ⇒ nil）。
func controlIdentity(r *http.Request) *Identity {
	if r == nil {
		return nil
	}
	id, _ := r.Context().Value(controlIdentityKey{}).(*Identity)
	return id
}

// requestedTenant 取请求显式指定的租户（头或查询参数）。
func requestedTenant(r *http.Request) string {
	tenant := strings.TrimSpace(r.Header.Get("X-Tenant-Id"))
	if tenant == "" {
		tenant = strings.TrimSpace(r.URL.Query().Get("tenant"))
	}
	return tenant
}

// authorize 校验控制面访问资格。
//
// requiredScope 是该路由所需的能力位；管理令牌恒定放行（超集）。
// 返回的身份会被挂进请求上下文，供 handler 做租户收口与签发防护。
func (c *ControlPlane) authorize(w http.ResponseWriter, r *http.Request, requiredScope string) (*Identity, bool) {
	token := strings.TrimSpace(extractCredential(r))
	if token == "" {
		// 管理令牌既有形态：X-Admin-Token（Authorization/X-Api-Key 优先）。
		token = strings.TrimSpace(r.Header.Get("X-Admin-Token"))
	}
	adminToken := c.gateway.cfg.AdminToken
	if token == "" {
		c.writeAuthFailure(w, adminToken)
		return nil, false
	}

	// ① 管理令牌：全权（既有口径逐字保留）。
	if adminToken != "" && subtle.ConstantTimeCompare([]byte(token), []byte(adminToken)) == 1 {
		return &Identity{
			Admin:    true,
			Scopes:   adminScopes(),
			TenantID: c.gateway.cfg.DefaultTenantID,
		}, true
	}

	// ② 业务 key：走与数据面**同一套**账本执法（同一份凭证、同一套失效语义）。
	probe := r.Clone(r.Context())
	probe.Header.Set("X-Api-Key", token)
	id, err := c.gateway.authenticate(r.Context(), probe)
	if err != nil {
		if errors.Is(err, ErrUnauthorized) || errors.Is(err, ErrCredentialInactive) {
			c.writeAuthFailure(w, adminToken)
			return nil, false
		}
		c.writeLedgerUnavailable(w)
		return nil, false
	}
	if id == nil || id.KeyID == "" {
		// 账本不可达 ⇒ authenticate 按既有的 fail-open 语义放行并返回空身份
		// ⇒ 控制面必须 fail-closed（不放行）。
		c.writeLedgerUnavailable(w)
		return nil, false
	}

	// ③ 熔断开关：关掉后控制面**只认管理令牌**（回退到改造前口径）。
	if c.gateway.cfg.ControlScopeDisabled {
		c.writeForbidden(w, id, requiredScope, id.Scopes, "control_scope_disabled")
		return nil, false
	}

	// ④ scope 判定。
	if !id.HasScope(requiredScope) {
		c.writeForbidden(w, id, requiredScope, id.Scopes, "scope_denied")
		return nil, false
	}

	// ⑤ 租户收口：业务 key 只能操作自己所属租户；跨租户请求直接拒绝。
	if req := requestedTenant(r); req != "" && req != id.TenantID {
		c.writeTenantMismatch(w, id, id.TenantID, req)
		return nil, false
	}

	// ⑥ 记一次「最后使用时间」（best-effort，不阻断访问）⇒ 运维能看出
	//    「哪把业务 key 正在用控制面」。
	c.gateway.touchKey(r.Context(), id)

	return id, true
}

// scoped 给 handler 套上「管理令牌 OR 带 requiredScope 的 key」校验。
func (c *ControlPlane) scoped(requiredScope string, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := c.authorize(w, r, requiredScope)
		if !ok {
			return
		}
		h(w, withControlIdentity(r, id))
	}
}

// writeAuthFailure 写「凭据不对」的失败响应。
//
// ★ 未配置管理令牌 ⇒ 503「控制面整体不可用」（既有口径逐字保留：控制面
//
//	未配置管理令牌时不得出现任何可用入口）。
func (c *ControlPlane) writeAuthFailure(w http.ResponseWriter, adminToken string) {
	if adminToken == "" {
		_ = httpx.WriteJSON(w, http.StatusServiceUnavailable, "application/json", map[string]any{
			"error": "control plane disabled: admin token not configured",
		})
		return
	}
	_ = httpx.WriteJSON(w, http.StatusUnauthorized, "application/json", map[string]any{
		"error": "unauthorized",
	})
}

// writeForbidden 写「身份有效但权限不足」的失败响应（403）。
//
// ★ 2026-12-26（第三轮批判式审计轮 R3-17）★：**403 审计必须带身份归因**。
//
//	修复前：`writeForbidden` 记的 `AuditEvent{Kind,Outcome,Reason,Detail}`
//	**不带任何身份字段**（TenantID/UserID/KeyID/AgentID 全空）⇒
//	「谁被拒绝了」在审计环里**查不到**（实测 PROBE4-3：
//	`approval_already_decided` 事件 kind=authz、reason 正确，
//	但 tenant/key/user 全空）⇒ 与本轮已修的 R3-13「审批审计不可归因」
//	**同族**，只是落在**拒绝路径**上 ⇒ 第三轮报告未覆盖。
//
//	修法：`writeForbidden` 显式接收**身份**（`controlIdentity(r)` 或
//	上游已解析出的 `id`/`issuer`）⇒ 审计事件统一走
//	`auditEventForIdentity` 补全归因字段 ⇒ 拒绝事件与放行事件
//	**同一条审计链**可归因。
func (c *ControlPlane) writeForbidden(w http.ResponseWriter, id *Identity, requiredScope string, granted []string, reason string) {
	body := map[string]any{
		"error":          "forbidden",
		"reason":         reason,
		"required_scope": requiredScope,
	}
	if len(granted) > 0 {
		body["granted_scopes"] = granted
	}
	_ = httpx.WriteJSON(w, http.StatusForbidden, "application/json", body)
	c.gateway.audit.Record(auditEventForIdentity(id, AuditEvent{
		Kind:    AuditKindAuthz,
		Outcome: OutcomeDenied,
		Reason:  reason,
		Detail:  map[string]any{"required_scope": requiredScope, "granted_scopes": granted},
	}))
}

// writeTenantMismatch 写「跨租户访问」的失败响应（403）并**记审计**。
//
// ★ 2026-12-27（12 小时内修订审计 F4）★：**跨租户尝试必须进审计环**。
//
//	根因：本文件里的**兄弟拒绝路径** `writeForbidden` 在第三轮批判式审计轮
//	  R3-17 已按「403 审计必须带身份归因」修过（显式接收身份 ⇒ 审计事件
//	  统一走 `auditEventForIdentity` 补全归因字段）⇒ 而**本函数**当时
//	  只写响应体、**不记审计** ⇒ ⇒ 跨租户越权尝试在审计环里**查不到**
//	  ⇒ ⇒ 与 R3-17 修掉的「谁被拒绝了不可归因」**同族，却漏在同一条
//	  文件的另一个分支上**。
//
//	⇒ 越权尝试是**最需要留痕**的一类事件（它是入侵信号）⇒ 必须落审计环。
//
//	★ 为什么这个缺口没被第十三轮～第十八轮抓到：那些轮次审的是
//	  **写入口**（`maskAuditEventFreeText`）与**写出面**（scope 词表），
//	  审的是「写进来的是什么」，而本缺口是「**拒绝事件有没有被记下来**」
//	  ⇒ 属于**事件产生侧**，不在那几轮的覆盖面内。
//
//	★ ownerTenant / requested 显式传参（不从身份反推）：
//	  `managed_control` 的 owner 是**绑定租户**（`c.tenantOf(r)`），
//	  对管理令牌而言它**不等于** `id.TenantID`（后者是默认租户）
//	  ⇒ ⇒ 若从身份反推会**改掉既有响应体契约**（`tenant_id` 字段）。
//
//	★ 记什么：kind=authz、outcome=denied、reason=tenant_mismatch，
//	  身份字段由 `auditEventForIdentity` 补全（租户/主体/组织/agent）；
//	  Detail 里同时带**被访问的租户**（requested）与**owner 租户**
//	  ⇒ 排障时能直接看出「谁想访问哪个租户」。
func (c *ControlPlane) writeTenantMismatch(w http.ResponseWriter, id *Identity, ownerTenant, requested string) {
	_ = httpx.WriteJSON(w, http.StatusForbidden, "application/json", map[string]any{
		"error":     "forbidden",
		"reason":    "tenant_mismatch",
		"tenant_id": ownerTenant,
	})
	c.gateway.audit.Record(auditEventForIdentity(id, AuditEvent{
		Kind:    AuditKindAuthz,
		Outcome: OutcomeDenied,
		Reason:  "tenant_mismatch",
		Detail: map[string]any{
			"requested_tenant": requested,
			"owner_tenant":     ownerTenant,
		},
	}))
}

// writeLedgerUnavailable 写「账本不可达 ⇒ 无法判定身份」的失败响应（503）。
func (c *ControlPlane) writeLedgerUnavailable(w http.ResponseWriter) {
	_ = httpx.WriteJSON(w, http.StatusServiceUnavailable, "application/json", map[string]any{
		"error": "control plane unavailable: credential ledger unreachable",
	})
}

// ---------------------------------------------------------------------------
// 权限放大防护（委派边界）
//
// 场景：一把 key 能调用 POST /keys（签发凭证）。若不设防，它就能签出一把
// 权限比自己更大的 key（例如自己只有 mcp.register，却签出 mcp.admin）⇒
// 「拿到凭证即可提权」。⇒ 签发与轮换都按**签发者自身的 scope 集合**收口。
// ---------------------------------------------------------------------------

// delegateScopesOK 校验「签发者能否签出这把 key」。
//
// 规则：
//   - 管理令牌（issuer.Admin）不受限（超集，本来就能签任意 scope）。
//   - 业务 key：被签发的**每个** scope 都必须是签发者**自己持有**的 scope。
//     （签发者持有 mcp.admin 时视为全权 —— 与 HasScope 的超集语义一致。）
//   - scopes 省略时沿用既有默认档 [mcp.read, mcp.execute]（IssueKey 的既有
//     默认行为，逐字不变）⇒ 默认档同样要过这道收口。
//
// 返回值：超出签发者权限的那个 scope（空串表示通过）。
func delegateScopesOK(issuer *Identity, requested []string) (string, error) {
	if issuer == nil {
		return "", errors.New("mcp: no issuer identity")
	}
	if issuer.Admin {
		return "", nil
	}
	granted := requested
	if len(granted) == 0 {
		granted = []string{ScopeRead, ScopeExecute}
	}
	for _, s := range granted {
		if !issuer.HasScope(s) {
			return s, fmt.Errorf("scope %q exceeds issuer permissions", s)
		}
	}
	return "", nil
}

// unknownScopes 返回请求里**不在**网关 scope 词表内的那些 scope。
//
// ★ 2026-12-26（第十四轮批判式审计轮 R14-1）★：**封闭词表校验**。
//
//	根因：R-L491-4（第十三轮移交项）—— scope **没有封闭词表校验**
//	  ⇒ ⇒ `IssueKey` 原样存 `spec.Scopes`
//	  ⇒ ⇒ 客户端可把**任意文本**写进 `Scopes`
//	  ⇒ ⇒ 那个文本会：
//	    · 进**注册面**（落盘注册表 ⇒ 长期留存）
//	    · 进**审计环**（`detail.granted_scopes` ⇒ NDJSON 落盘）
//	    · 进**控制面读出面**（`GET /mcp/control/keys`）
//	  ⇒ ⇒ 而历轮修法**只遮了读出面**（R13-7 遮审计环、R13-8 遮控制面）
//	  ⇒ ⇒ **写出面仍原样接收** ⇒ ⇒ **本类只治了读侧**。
//
//	★ 为什么这是**根治**而不是又一处打补丁：
//	  scope 是**能力位** ⇒ ⇒ 它的取值集合**必须**是封闭的
//	  ⇒ ⇒ 未知 scope **在写入口就拒绝** ⇒ ⇒
//	  下游所有面（注册面／审计环／控制面／分析维度）**自动**干净
//	  ⇒ ⇒ 读侧那些脱敏**仍然保留**（双保险：存量注册面仍有原文）。
//
//	★ 口径：**只**在控制面**签发**这条写出路径上收口
//	  ⇒ ⇒ 数据面**读**既有 key 的 scope **不受影响**（存量 key 继续可用）
//	  ⇒ ⇒ 授权判定**零变化**（`HasScope` 只做精确相等 ⇒
//	    未知 scope 本来就不授权 ⇒ 拒绝它**不改变**任何授权语义）。
//
//	★ ★★★ 第十四轮 R14-3 修正：词表**不是**只有 `ControlScopes()` ★
//
//	  根因：上一版让本函数只认 `ControlScopes()` ⇒ ⇒ 而
//	    `ControlScopes()` **刻意不含** `mcp.write`（写授权位）
//	    ⇒ ⇒ 控制面**签不出**带写授权位的 key
//	    ⇒ ⇒ 而 HEAD（`0006f27233`）**签得出**（实测 **201**）
//	    ⇒ ⇒ 上一版引入了一个**行为回归**：§8.2 已对外发布的
//	      写授权能力**彻底不可达**
//	    ⇒ ⇒ 而这与本轮 R14-3 的本意（让共享凭证路径认 `mcp.write`）
//	      **自相矛盾**（一条路修好、另一条路堵死 ⇒ ⇒ 能力整体仍不可达）。
//
//	  修法：词表取**两类**位的并集
//	    ⇒ `ControlScopes()`（**控制面**能力位）
//	    ⇒ `WriteScopes()`（**出站**写授权位）
//	    ⇒ ⇒ 写授权位**可显式签发**（与 HEAD 逐字一致 ⇒ 零回归）
//	    ⇒ ⇒ 未知 scope 仍被拒（封闭词表的目的仍在）
//	    ⇒ ⇒ 「admin 不隐含写授权」**由 `writeGranted` 保证**
//	      （它**不走** `HasScope` ⇒ ⇒ 契约逐字保留）
//
//	★ 边界：**对外广告**的口径**不变**
//	  （`ControlScopes()` 仍是 RFC 9728 `scopes_supported` 的唯一来源
//	  ⇒ ⇒ `mcp.write` **不**被对外广告 ⇒ ⇒ 客户端不会误以为
//	    「在控制面申请得到」⇒ ⇒ 而它仍可由持有者**显式**申请/携带）。
func unknownScopes(requested []string) []string {
	if len(requested) == 0 {
		return nil
	}
	known := make(map[string]struct{}, len(ControlScopes())+len(WriteScopes()))
	for _, scope := range ControlScopes() {
		known[scope] = struct{}{}
	}
	for _, scope := range WriteScopes() {
		known[scope] = struct{}{}
	}
	out := make([]string, 0, len(requested))
	seen := make(map[string]struct{}, len(requested))
	for _, scope := range requested {
		scope = strings.TrimSpace(scope)
		if scope == "" {
			continue
		}
		if _, ok := known[scope]; ok {
			continue
		}
		if _, ok := seen[scope]; ok {
			continue
		}
		seen[scope] = struct{}{}
		out = append(out, scope)
	}
	return out
}

// normalizeScopeList 把请求里的 scope 列表**归一**成落库形态。
//
// ★ 2026-12-26（第十五轮批判式审计轮 R15-5）★：**判定口径与落库口径
//
//	  必须同一个** ⇒ ⇒ 否则出现「**静默降权**」。
//
//		根因：R14-1 的 `unknownScopes` 用 `strings.TrimSpace(scope)` **判定**
//		  ⇒ ⇒ 而 `IssueKey` **原样存** `spec.Scopes`
//		  ⇒ ⇒ 客户端写 `" mcp.read "`（**带空格**）⇒ ⇒ 校验**通过**
//		  ⇒ ⇒ 落库是 `" mcp.read "` ⇒ ⇒ 而 `HasScope` 只做**精确相等**
//		  ⇒ ⇒ 这把 key **拿不到** `mcp.read` ⇒ ⇒ **静默降权**
//		  ⇒ ⇒ 实测 PROBE-R15-O：`POST /mcp/control/keys` 带
//		    `scopes:[" mcp.read ","mcp.execute"]` ⇒ ⇒ **201 Created**
//		    ⇒ ⇒ 响应体里 `scopes` 原样带空格 ⇒ ⇒ 客户端拿到一把
//		      **读不了**的 key（且**没有任何报错**）。
//
//		★ 为什么这是**静默**降权（比拒绝更危险）★：
//		  拒绝（400）⇒ 客户端**知道**没生效 ⇒ ⇒ 会去查
//		  静默通过（201）⇒ 客户端**以为**生效 ⇒ ⇒ 到运行期才发现
//		  「key 能签发但调不动」⇒ ⇒ 排查成本高得多。
//
//		修法：**落库前**把每个 scope **去空白** ⇒ ⇒
//		  · `" mcp.read "` ⇒ `"mcp.read"` ⇒ ⇒ 判定与落库**同形**
//		    ⇒ ⇒ `HasScope` 精确相等**能**命中 ⇒ ⇒ 不再静默降权 ★
//		  · 空串（`""` / `"   "`）⇒ ⇒ **丢弃**（不是落一个空 scope）
//		    ⇒ ⇒ 落库里不出现空 scope ⇒ ⇒ 统计口径干净。
//
//		★ 口径影响（**只**在控制面**签发**这条写出路径上）：
//		  · 存量 key **不受影响**（本函数不读注册面）
//		  · 授权判定**零变化**（`HasScope` 仍是精确相等；只是落库的
//		    值**不再**带空白 ⇒ ⇒ 与判定口径对齐）
//		  · 重复 scope ⇒ ⇒ 去重（与 `normalizeSharedScopes` 同款口径）
func normalizeScopeList(requested []string) []string {
	if len(requested) == 0 {
		return nil
	}
	out := make([]string, 0, len(requested))
	seen := make(map[string]struct{}, len(requested))
	for _, scope := range requested {
		scope = strings.TrimSpace(scope)
		if scope == "" {
			continue
		}
		if _, ok := seen[scope]; ok {
			continue
		}
		seen[scope] = struct{}{}
		out = append(out, scope)
	}
	return out
}

// keyScopesWithinIssuer 报告目标 key 的 scope 集合是否都在签发者权限内。
//
// 用于**轮换**：轮换会返回新 key 的明文 ⇒ 若目标 key 的权限高于轮换者，
// 轮换者就等于拿到了一把更 powerful 的凭证 ⇒ 必须收口。
func keyScopesWithinIssuer(issuer *Identity, key *Key) bool {
	if issuer == nil || issuer.Admin {
		return true
	}
	if key == nil {
		return false
	}
	for _, s := range key.Scopes {
		if !issuer.HasScope(s) {
			return false
		}
	}
	return true
}
