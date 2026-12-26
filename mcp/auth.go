package mcp

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// KeyPrefix 是网关签发的 key 明文前缀。
const KeyPrefix = "sk-mcp-"

// HashSecret 计算明文的 SHA-256 十六进制摘要（账本只存摘要）。
func HashSecret(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

// SharedCredentialVerifier is the narrow authentication seam used by the MCP
// gateway when the host application already owns API-key verification.
//
// The MCP package deliberately depends on this small contract instead of the
// gateway's authentication implementation. A verifier must return nil for an
// unknown key and an error for an unavailable verifier. Both outcomes are
// rejected by authenticate when this seam is configured.
type SharedCredentialVerifier interface {
	Verify(ctx context.Context, rawKey string) (*SharedCredential, error)
}

// SharedCredential is the identity and authorization projection returned by a
// host application's API-key verifier. It intentionally contains no verifier
// implementation details, so cmd/gateway can adapt its KeyInfo without making
// the mcp package depend on domains/authentication.
type SharedCredential struct {
	SubjectUserID   int64
	BlockedServices []string
	ID              string
	TenantID        string
	OrgID           string
	UserID          string
	AgentID         string

	// ApplicationCode and ClientProfile identify the application/workload that
	// owns the key. DefaultClientProfile is accepted as an explicit alias for
	// adapters that preserve the source field name.
	ApplicationCode      string
	ClientProfile        string
	DefaultClientProfile string

	// Scopes must contain explicit mcp.* capabilities. Unknown capabilities are
	// ignored by the MCP authentication path and never grant access.
	Scopes []string

	// Optional key-level restrictions. ★ 2026-12-23（12h 审计轮 M-02 口径订正）★：
	// **共享凭据投影路径当前一个都不填**（`cmd/gateway/mcp_shared_auth.go` 的
	// `sharedCredentialFromKeyInfo` 未投影，且 `authentication.KeyInfo` 里
	// **根本没有这些字段**）⇒ `keyAllowsTool`/`keyAllowsAdapter` 因
	// `len(...)==0` 直接放行 ⇒ **共享 key 实际拿到的是 allow-all**，
	// 比本地 MCP key（本地账本有工具级限制）**更松**。
	// ⇒ 本注释改为如实描述现状；补齐限制投影需 owner 裁决（与 M-01 同批）。
	AllowedTools     []string
	DeniedTools      []string
	AllowedAdapters  []string
	Bindings         map[string]bool
	ToolAllowEnforce bool

	ExpiresAt *time.Time
	Status    string
}

// GenerateSecret 生成一条新的 key 明文。
func GenerateSecret() (string, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("mcp: generate secret: %w", err)
	}
	return KeyPrefix + hex.EncodeToString(buf), nil
}

// Identity 是一次调用的身份视图。
type Identity struct {
	SubjectUserID   int64
	BlockedServices []string
	// KeyID 凭证 ID。
	KeyID string
	// TenantID / OrgID / UserID / AgentID 归因维度。
	TenantID string
	OrgID    string
	UserID   string
	AgentID  string
	// Application/workload identity from the shared API-key verifier.
	ApplicationCode      string
	ClientProfile        string
	DefaultClientProfile string
	WorkloadID           string
	// Shared key restrictions. Record remains the ledger-compatible source used
	// by existing policy helpers, while these fields make the authenticated
	// identity self-describing to callers and tests.
	AllowedTools     []string
	DeniedTools      []string
	AllowedAdapters  []string
	Bindings         map[string]bool
	ToolAllowEnforce bool
	ExpiresAt        *time.Time
	// Scopes 角色位。
	Scopes []string
	// Record 账本记录。
	Record *KeyRecord
	// Admin 是否为控制面管理员。
	Admin bool
}

// HasScope 判断身份是否具备 scope（mcp.admin 隐含全部）。
func (i *Identity) HasScope(scope string) bool {
	if i == nil {
		return false
	}
	if i.Admin {
		return true
	}
	for _, s := range i.Scopes {
		if s == scope || s == ScopeAdmin {
			return true
		}
	}
	return false
}

// extractCredential 从请求头提取凭证明文。
//
// 支持 `Authorization: Bearer <token>` 与 `X-Api-Key: <token>` 两种形态
// （与既有 tools/mcp-gateway 的 extract-key 口径一致）。
func extractCredential(r *http.Request) string {
	if v := strings.TrimSpace(r.Header.Get("X-Api-Key")); v != "" {
		return v
	}
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if auth == "" {
		return ""
	}
	if len(auth) >= 7 && strings.EqualFold(auth[:7], "Bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	return auth
}

// authenticate 解析并校验调用身份。
//
// 顺序：
//  1. 控制面管理令牌（AdminToken）→ 管理员身份。
//  2. 账本查询：远端账本不可达时 fail-open（记录为无绑定身份，交由上游校验）。
//  3. key 不存在 → 401；key 失效/吊销/过期 → 401。
func (g *Gateway) authenticate(ctx context.Context, r *http.Request) (*Identity, error) {
	token := extractCredential(r)
	if token == "" {
		return nil, ErrUnauthorized
	}
	if g.cfg.AdminToken != "" && subtle.ConstantTimeCompare([]byte(token), []byte(g.cfg.AdminToken)) == 1 {
		return &Identity{
			Admin:    true,
			Scopes:   []string{ScopeAdmin, ScopeRead, ScopeExecute},
			TenantID: g.cfg.DefaultTenantID,
		}, nil
	}

	// The host verifier is authoritative when configured. In particular, do not
	// fall back to the MCP ledger on a verifier error or miss. Falling back would
	// let a key rejected by the shared authentication plane use a stale/local
	// ledger entry, defeating revocation and tenant boundaries.
	if verifier := g.sharedCredentialVerifier(); verifier != nil {
		credential, err := verifier.Verify(ctx, token)
		if err != nil {
			keyChecksTotal.WithLabelValues("shared_error").Inc()
			return nil, ErrUnauthorized
		}
		if credential != nil && g.subjectAccess != nil {
			// Never persist per-request grants in the key verifier cache.
			snapshot := *credential
			if err := g.subjectAccess(ctx, &snapshot); err != nil {
				keyChecksTotal.WithLabelValues("shared_error").Inc()
				return nil, ErrUnauthorized
			}
			credential = &snapshot
		}
		id, err := identityFromSharedCredential(credential, g.cfg.DefaultTenantID, g.now())
		if err != nil {
			keyChecksTotal.WithLabelValues("shared_rejected").Inc()
			return nil, err
		}
		keyChecksTotal.WithLabelValues("shared_ok").Inc()
		return id, nil
	}

	rec, err := g.ledger.Lookup(ctx, token)
	if err != nil {
		// 远端账本不可达 ⇒ fail-open（放行），但要留下审计痕迹。
		keyChecksTotal.WithLabelValues("ledger_unavailable").Inc()
		// ★ 遗留旧名计数器：既有 tool-allow 与 bindings **各自**查一次账本，
		//   查不到就各自记一次 lookup_error ⇒ 本实现共用一次查询，故两个族
		//   在同一点位各自自增（量级与既有一致）。
		toolAllowLookupErrorsTotal.Inc()
		bindingsLookupErrorsTotal.Inc()
		g.audit.Record(AuditEvent{
			Kind:    AuditKindKey,
			Outcome: OutcomeError,
			Reason:  "ledger_unavailable",
			Detail:  map[string]any{"error": err.Error()},
		})
		return &Identity{TenantID: g.cfg.DefaultTenantID}, nil
	}
	if rec == nil || !rec.Found {
		keyChecksTotal.WithLabelValues("unknown").Inc()
		// ★ 遗留旧名计数器：**远端**账本明确回答「不在账本」⇒ 既有记
		//   lookup_miss（并放行交由后端校验）。本地账本的「不存在」是正常
		//   401，不是账本 miss ⇒ 只在远端模式下计数。
		if g.ledger.Remote() {
			toolAllowLookupMissesTotal.Inc()
			bindingsLookupMissesTotal.Inc()
		}
		return nil, ErrUnauthorized
	}
	if !rec.Active {
		keyChecksTotal.WithLabelValues("inactive").Inc()
		bindingsInactiveTotal.Inc() // 遗留旧名计数器（既有 bindings.js 同名）
		// ★ 既有 bindings.js 对 inactive/revoked 返回 401 + **-32001**
		//   ⇒ 用专属哨兵把「失效」与「不存在」分开。
		return nil, ErrCredentialInactive
	}
	keyChecksTotal.WithLabelValues("ok").Inc()

	tenant := rec.TenantID
	if tenant == "" {
		tenant = g.cfg.DefaultTenantID
	}
	// A local ledger keeps its own grants and receives only the host restrictions.
	scoped := SharedCredential{TenantID: tenant, OrgID: rec.OrgID, UserID: rec.UserID}
	if g.subjectAccess != nil && g.subjectAccess(ctx, &scoped) != nil {
		return nil, ErrUnauthorized
	}
	return &Identity{
		SubjectUserID:    scoped.SubjectUserID,
		BlockedServices:  scoped.BlockedServices,
		KeyID:            rec.ID,
		TenantID:         tenant,
		OrgID:            scoped.OrgID,
		UserID:           rec.UserID,
		AgentID:          rec.AgentID,
		Scopes:           rec.Scopes,
		Record:           rec,
		AllowedTools:     rec.AllowedTools,
		DeniedTools:      rec.DeniedTools,
		AllowedAdapters:  rec.AllowedAdapters,
		Bindings:         rec.Bindings,
		ToolAllowEnforce: rec.Enforce,
		ExpiresAt:        rec.ExpiresAt,
	}, nil
}

// sharedCredentialVerifier returns the configured host verifier. SharedVerifier
// is a compatibility alias for embedders that used the shorter name.
func (g *Gateway) sharedCredentialVerifier() SharedCredentialVerifier {
	if g == nil {
		return nil
	}
	g.sharedVerifierMu.RLock()
	defer g.sharedVerifierMu.RUnlock()
	if g.sharedVerifier != nil {
		return g.sharedVerifier
	}
	if g.cfg.SharedCredentialVerifier != nil {
		return g.cfg.SharedCredentialVerifier
	}
	return g.cfg.SharedVerifier
}

// identityFromSharedCredential converts the host projection into the identity
// shape used by the existing MCP authorization chain.
func identityFromSharedCredential(credential *SharedCredential, defaultTenant string, now time.Time) (*Identity, error) {
	if credential == nil || strings.TrimSpace(credential.ID) == "" {
		return nil, ErrUnauthorized
	}
	if credential.Status != "" && credential.Status != StatusActive {
		return nil, ErrUnauthorized
	}
	if credential.ExpiresAt != nil && !now.Before(*credential.ExpiresAt) {
		return nil, ErrUnauthorized
	}

	scopes := normalizeSharedScopes(credential.Scopes)
	if len(scopes) == 0 {
		// A valid host API key without an explicit MCP capability is not an MCP
		// credential. Keep this fail-closed and avoid default read/execute scopes.
		return nil, ErrUnauthorized
	}
	tenant := strings.TrimSpace(credential.TenantID)
	if tenant == "" {
		tenant = defaultTenant
	}
	clientProfile := credential.ClientProfile
	if clientProfile == "" {
		clientProfile = credential.DefaultClientProfile
	}
	record := &KeyRecord{
		Found:           true,
		Active:          true,
		ID:              credential.ID,
		TenantID:        tenant,
		OrgID:           credential.OrgID,
		UserID:          credential.UserID,
		AgentID:         credential.AgentID,
		Scopes:          scopes,
		Bindings:        cloneBoolMap(credential.Bindings),
		AllowedTools:    cloneStrings(credential.AllowedTools),
		DeniedTools:     cloneStrings(credential.DeniedTools),
		AllowedAdapters: cloneStrings(credential.AllowedAdapters),
		Enforce:         credential.ToolAllowEnforce,
		ExpiresAt:       credential.ExpiresAt,
	}
	return &Identity{
		KeyID:                credential.ID,
		SubjectUserID:        credential.SubjectUserID,
		BlockedServices:      cloneStrings(credential.BlockedServices),
		TenantID:             tenant,
		OrgID:                credential.OrgID,
		UserID:               credential.UserID,
		AgentID:              credential.AgentID,
		ApplicationCode:      credential.ApplicationCode,
		ClientProfile:        clientProfile,
		DefaultClientProfile: clientProfile,
		WorkloadID:           clientProfile,
		Scopes:               scopes,
		Record:               record,
		AllowedTools:         record.AllowedTools,
		DeniedTools:          record.DeniedTools,
		AllowedAdapters:      record.AllowedAdapters,
		Bindings:             record.Bindings,
		ToolAllowEnforce:     record.Enforce,
		ExpiresAt:            record.ExpiresAt,
	}, nil
}

func normalizeSharedScopes(scopes []string) []string {
	// ★ 2026-12-26（第十四轮批判式审计轮 R14-3）★：**两份词表各自同源**。
	//
	//	根因：本函数此前**手抄**一份 scope 白名单
	//	  ⇒ ⇒ 而控制面词表（`ControlScopes()`）与出站写授权位
	//	    （`mcp.write`，住在 `servicejwt.go`）**各有一份**
	//	  ⇒ ⇒ **三份清单互不一致**
	//	  ⇒ ⇒ `mcp.write` 被**静默丢弃** ⇒ ⇒
	//	    宿主 API key（共享凭证路径）**永远拿不到写授权**
	//	  ⇒ ⇒ 文档 §8.2 已对外发布的能力**不可达**。
	//
	//	修法：**两份词表都从各自的 SSOT 取**
	//	  ⇒ ⇒ `ControlScopes()`（控制面能力位）
	//	  ⇒ ⇒ `WriteScopes()`（出站写授权位）
	//	  ⇒ ⇒ 以后新增 scope **不可能**再分裂。
	//
	//	★ 口径不变：未知 scope **丢弃**（不报错）⇒ ⇒
	//	  宿主能力面里那些非 MCP 的能力位（`session.audit` 等）仍被过滤。
	//
	//	★ 为什么 `mcp.write` **不在** `ControlScopes()` 里却仍要被认：
	//	  见 `ScopeMCPWrite` 的注释 —— 它是**出站**写授权位，
	//	  不是**控制面**能力位 ⇒ ⇒ 两类词表**分开**。
	allowed := make(map[string]struct{}, len(ControlScopes())+len(WriteScopes()))
	for _, scope := range ControlScopes() {
		allowed[scope] = struct{}{}
	}
	for _, scope := range WriteScopes() {
		allowed[scope] = struct{}{}
	}
	out := make([]string, 0, len(scopes))
	seen := make(map[string]struct{}, len(scopes))
	for _, scope := range scopes {
		scope = strings.TrimSpace(scope)
		if _, ok := allowed[scope]; !ok {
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

func cloneStrings(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	return append([]string(nil), values...)
}

func cloneBoolMap(values map[string]bool) map[string]bool {
	if len(values) == 0 {
		return nil
	}
	out := make(map[string]bool, len(values))
	for key, value := range values {
		out[key] = value
	}
	return out
}

// touchKey 更新凭证最后使用时间（best-effort，不阻断调用）。
func (g *Gateway) touchKey(ctx context.Context, id *Identity) {
	if id == nil || id.KeyID == "" || g.store == nil {
		return
	}
	_ = g.store.TouchKey(ctx, id.TenantID, id.KeyID, g.now())
}

// IssueKey 签发一条凭证，返回明文（只在签发/轮换时可见一次）。
func (g *Gateway) IssueKey(ctx context.Context, spec KeySpec) (*Key, string, error) {
	if g.store == nil {
		return nil, "", fmt.Errorf("mcp: store not configured")
	}
	secret, err := GenerateSecret()
	if err != nil {
		return nil, "", err
	}
	now := g.now()
	key := Key{
		ID:       "key_" + HashSecret(secret + now.Format(time.RFC3339Nano))[:16],
		TenantID: spec.TenantID,
		OrgID:    spec.OrgID,
		UserID:   spec.UserID,
		Name:     spec.Name,
		Prefix:   secret[:len(KeyPrefix)+6],
		Hash:     HashSecret(secret),
		Status:   StatusActive,
		// ★ 2026-12-27（第十六轮批判式审计轮 R16-5）★：**归一放在**
		//	**真正的写入口**（`IssueKey`）⇒ ⇒ 而**不是**某个
		//	HTTP handler 上。
		//
		//	根因：第十五轮 R15-5 把 scope 归一挂在 `handleCreateKey`
		//	  （**控制面签发**那**一个** handler）上 ⇒ ⇒ 而 `IssueKey`
		//	  是**所有**签发路径的**唯一**写入口 ⇒ ⇒ 其余路径
		//	  （**轮换** `RotateKey` → `IssueKey`、**bootstrap**
		//	  `approveApplicationFor` → `IssueKey`、**直接**调用
		//	  `IssueKey` 的**嵌入式**用法）**全部绕过**归一。
		//
		//	实测 PROBE-R16-E：直接 `IssueKey` 落库 scope＝
		//	  `[" mcp.read ","mcp.execute"]` ⇒ ⇒ `HasScope` 的
		//	  **精确相等**命中不了 ⇒ ⇒ **静默降权**。
		//	实测 PROBE-R16-O（**可达性**）：把一把**存量**形态的 key
		//	  （scope 带前后空白）塞进注册面 ⇒ ⇒ **轮换**它
		//	  ⇒ ⇒ `RotateKey` **原样复制**存量 scope ⇒ ⇒ 新 key 的
		//	  scope **仍然带空白** ⇒ ⇒ 静默降权**经轮换存活**。
		//
		//	★ 为什么放在这里**零副作用**★：
		//	  · 归一只做「**去空白 + 去重**」⇒ ⇒ **不新增、不删除**
		//	    任何词表外的值 ⇒ ⇒ 封闭词表校验（R14-1）**不受影响**。
		//	  · 授权判定**零变化**（`HasScope` 仍是精确相等；只是落库的
		//	    值不再带空白 ⇒ ⇒ 与判定口径**对齐**）。
		//	  · **省略** scopes 时仍走既有默认档 `[mcp.read, mcp.execute]`
		//	    （本函数下方的既有逻辑逐字不动 ⇒ ⇒ 既有契约不变）。
		//	  · **存量** key **不受影响**（本函数不读注册面、不回写）。
		//	    ⇒ ⇒ 存量 key 的 scope 保持原样 ⇒ ⇒ 授权语义**零变化**
		//	    （只有**新签发／新轮换**出来的 key 拿到归一后的 scope）。
		Scopes:           normalizeScopeList(spec.Scopes),
		AllowedTools:     spec.AllowedTools,
		DeniedTools:      spec.DeniedTools,
		AllowedAdapters:  spec.AllowedAdapters,
		Bindings:         spec.Bindings,
		AgentID:          spec.AgentID,
		ToolAllowEnforce: spec.ToolAllowEnforce,
		ExpiresAt:        spec.ExpiresAt,
		CreatedAt:        now,
	}
	if len(key.Scopes) == 0 {
		key.Scopes = []string{ScopeRead, ScopeExecute}
	}
	if err := g.store.PutKey(ctx, key); err != nil {
		return nil, "", err
	}
	g.audit.Record(AuditEvent{
		Kind:     AuditKindKey,
		Outcome:  OutcomeAllowed,
		TenantID: key.TenantID,
		OrgID:    key.OrgID,
		UserID:   key.UserID,
		KeyID:    key.ID,
		AgentID:  key.AgentID,
		Reason:   "issued",
	})
	return &key, secret, nil
}

// KeySpec 是签发凭证的入参。
//
// ★ JSON 标签必须与 Key 的出参字段名一致（snake_case）：控制面直接把它
// 当作请求体解码（见 control.go 的 handleCreateKey）。没有标签时
// encoding/json 只能按 Go 字段名做**大小写不敏感**匹配 ⇒ 客户端按
// 仓内其它接口的惯例传 "allowed_tools" / "scopes" 会被**静默丢弃**
// （曾经如此：scopes 为空 ⇒ 落回默认档，看起来"能用"其实没生效）。
type KeySpec struct {
	TenantID         string          `json:"tenant_id,omitempty"`
	OrgID            string          `json:"org_id,omitempty"`
	UserID           string          `json:"user_id,omitempty"`
	AgentID          string          `json:"agent_id,omitempty"`
	Name             string          `json:"name,omitempty"`
	Scopes           []string        `json:"scopes,omitempty"`
	AllowedTools     []string        `json:"allowed_tools,omitempty"`
	DeniedTools      []string        `json:"denied_tools,omitempty"`
	AllowedAdapters  []string        `json:"allowed_adapters,omitempty"`
	Bindings         map[string]bool `json:"bindings,omitempty"`
	ToolAllowEnforce bool            `json:"tool_allow_enforce,omitempty"`
	ExpiresAt        *time.Time      `json:"expires_at,omitempty"`
}

// RevokeKey 吊销凭证（离职回收的落点）。
func (g *Gateway) RevokeKey(ctx context.Context, tenantID, keyID string) error {
	key, err := g.store.GetKey(ctx, tenantID, keyID)
	if err != nil {
		return err
	}
	if key == nil {
		return ErrNotFound
	}
	now := g.now()
	key.Status = StatusRevoked
	key.RevokedAt = &now
	if err := g.store.PutKey(ctx, *key); err != nil {
		return err
	}
	g.limiter.Reset(keyID)
	g.audit.Record(AuditEvent{
		Kind:     AuditKindKey,
		Outcome:  OutcomeAllowed,
		TenantID: key.TenantID,
		OrgID:    key.OrgID,
		UserID:   key.UserID,
		KeyID:    key.ID,
		Reason:   "revoked",
	})
	return nil
}

// RotateKey 轮换凭证：吊销旧 key 并签发新 key（返回新明文）。
func (g *Gateway) RotateKey(ctx context.Context, tenantID, keyID string) (*Key, string, error) {
	old, err := g.store.GetKey(ctx, tenantID, keyID)
	if err != nil {
		return nil, "", err
	}
	if old == nil {
		return nil, "", ErrNotFound
	}
	if err := g.RevokeKey(ctx, tenantID, keyID); err != nil {
		return nil, "", err
	}
	spec := KeySpec{
		TenantID:         old.TenantID,
		OrgID:            old.OrgID,
		UserID:           old.UserID,
		AgentID:          old.AgentID,
		Name:             old.Name,
		Scopes:           old.Scopes,
		AllowedTools:     old.AllowedTools,
		DeniedTools:      old.DeniedTools,
		AllowedAdapters:  old.AllowedAdapters,
		Bindings:         old.Bindings,
		ToolAllowEnforce: old.ToolAllowEnforce,
		ExpiresAt:        old.ExpiresAt,
	}
	return g.IssueKey(ctx, spec)
}
