// Package modelpolicy is the tenant-scoped model denylist used by
// the relay hot path.  Default behaviour (table empty) is "all
// models allowed for all tenants".  super_admin can configure a
// per-tenant denylist via /api/admin/tenants/{code}/model-policies.
//
// Design summary (see docs/llm-gateway-go/2026-06-21-tenant-model-policy.md §2):
//
//   - Read from the local snapshot for up to 60s, reloading from
//     PostgreSQL on a miss.
//
//   - Admin writes evict the local subject and send a best-effort
//     notification to peer gateways sharing the Redis database.
//
//   - singleflight prevents thundering-herd reloads when many
//     requests find the same tenant expired at once.
//
//   - Tenant reloads set a transaction-local tenant for RLS. A full
//     pre-warm uses the super_admin read policy.
//
//   - Fail-open on DB errors: a governance DB outage must not
//     become an availability outage.  We log and return false.
package modelpolicy

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/sync/singleflight"
)

// DefaultTTL is the per-tenant cache lifetime.  60s is a balance
// between staleness (admin creates a policy, users see it within
// 60s absent explicit invalidation) and DB pressure.
const DefaultTTL = 60 * time.Second

// Policy mode constants (2026-11-27 三级配额制轮).
//   - ModeDeny: blacklist semantics — model present in the set ⇒ forbidden
//     (the pre-1004 behaviour; the column default keeps every legacy row
//     and every legacy behaviour byte-for-byte identical).
//   - ModeAllow: whitelist semantics — model ABSENT from the set ⇒
//     forbidden.  An empty whitelist means "no restriction configured"
//     (fail-open) so that creating a policy row with mode=allow but no
//     entries does not lock the tenant out of every model.
const (
	ModeDeny  = "deny"
	ModeAllow = "allow"
)

// Each row carries its own mode. A non-empty allowlist restricts the
// subject to those names. An explicit deny always wins, even for a
// case-insensitive collision. Both sets empty means no policy.
type subjectPolicy struct {
	allow map[string]bool
	deny  map[string]bool
}

func (p *subjectPolicy) add(name, mode string) {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" {
		return
	}
	set := &p.deny
	if mode == ModeAllow {
		set = &p.allow
	}
	if *set == nil {
		*set = make(map[string]bool)
	}
	(*set)[name] = true
}

func (p *subjectPolicy) verdict(canonicalName string) bool {
	return p != nil && (p.deny[canonicalName] || (len(p.allow) > 0 && !p.allow[canonicalName]))
}

// Checker is a process-wide singleton.  Construct once in main, pass
// to relay.ChatHandler and admin.Handler.
type Checker struct {
	dbPool *pgxpool.Pool

	// cache is subject_key -> policy.  subject_key is "t:<tenant>",
	// "o:<orgID>" or "u:<userID>" (scope prefix avoids key collisions
	// between the three namespaces; org/user IDs are ints but stored
	// as their decimal text form).
	// Mutated under mu; reads use RLock.
	mu          sync.RWMutex
	cache       map[string]*subjectPolicy
	expires     map[string]time.Time
	revision    uint64      // invalidates snapshots started before a write
	peerChanges chan string // optional, nonblocking. Protected by mu.

	// sfGroup collapses concurrent reloads of the same tenant.
	sfGroup singleflight.Group

	// ttl is the per-tenant cache lifetime.  Defaults to DefaultTTL
	// but tunable for tests.
	ttl time.Duration

	// stopCh signals the background reload loop to exit.
	stopCh chan struct{}

	// started marks whether Run() has been called; protects against
	// double-start.
	startedMu sync.Mutex
	started   bool

	// One identity per tenant/username, including suspended and unknown
	// owners. TTL matches the policy TTL.
	ownerMu       sync.RWMutex
	ownerCache    map[ownerKey]OwnerAccess
	ownerExp      map[ownerKey]time.Time
	ownerRevision uint64
}

type ownerKey struct {
	tenant   string // empty only for the legacy unscoped ResolveOwner
	username string
}

// OwnerAccess keeps an explicit suspension distinct from an unknown
// external owner (zero value). Blocked owners retain IDs for eviction.
type OwnerAccess struct {
	UserID  int64
	OrgID   int64
	Blocked bool
}

// ResolveOwner preserves the legacy enabled-user lookup. Admission must
// use ResolveTenantOwner so a disabled account cannot look like a missing one.
func (c *Checker) ResolveOwner(ctx context.Context, ownerUser string) (int64, int64, bool) {
	ref := c.resolveOwner(ctx, ownerKey{username: ownerUser})
	return ref.UserID, ref.OrgID, ref.UserID > 0
}

// ResolveTenantOwner uses the same default organization as billing. A
// dangling or foreign membership does not confer that organization's grants.
func (c *Checker) ResolveTenantOwner(ctx context.Context, tenantID, ownerUser string) OwnerAccess {
	if tenantID == "" {
		tenantID = "default"
	}
	return c.resolveOwner(ctx, ownerKey{tenant: tenantID, username: ownerUser})
}

func (c *Checker) resolveOwner(ctx context.Context, key ownerKey) OwnerAccess {
	if c == nil || c.dbPool == nil || key.username == "" {
		return OwnerAccess{}
	}
	c.ownerMu.RLock()
	ref, has := c.ownerCache[key]
	exp, revision := c.ownerExp[key], c.ownerRevision
	c.ownerMu.RUnlock()
	if has && time.Now().Before(exp) {
		return ref
	}

	qctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var fresh OwnerAccess
	var err error
	if key.tenant == "" {
		err = c.dbPool.QueryRow(qctx, `
			SELECT id, COALESCE(org_id, 0)
			FROM users WHERE username = $1 AND enabled LIMIT 1
		`, key.username).Scan(&fresh.UserID, &fresh.OrgID)
	} else {
		err = c.dbPool.QueryRow(qctx, `
			SELECT u.id, COALESCE(o.id, 0),
			       NOT COALESCE(u.enabled AND (o.enabled OR (u.org_id IS NULL AND o.id IS NULL)), false)
			FROM users u
			LEFT JOIN organizations o ON o.tenant_id = u.tenant_id
			  AND (o.id = u.org_id OR (u.org_id IS NULL AND o.is_default))
			WHERE u.tenant_id = $1 AND u.username = $2
		`, key.tenant, key.username).Scan(&fresh.UserID, &fresh.OrgID, &fresh.Blocked)
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		slog.Debug("model_policy owner resolution failed (fail-open)",
			"tenant", key.tenant, "owner_user", key.username, "error", err)
		return OwnerAccess{}
	}
	// Include negative lookups for external owners. Avoid publishing a
	// lookup that started before an intervening membership change.
	c.setOwnerRef(key, fresh, revision)
	return fresh
}

func (c *Checker) setOwnerRef(key ownerKey, ref OwnerAccess, revision uint64) {
	c.mu.RLock()
	ttl := c.ttl
	c.mu.RUnlock()
	c.ownerMu.Lock()
	defer c.ownerMu.Unlock()
	if revision != c.ownerRevision {
		return
	}
	if c.ownerCache == nil {
		c.ownerCache = make(map[ownerKey]OwnerAccess)
		c.ownerExp = make(map[ownerKey]time.Time)
	}
	c.ownerCache[key] = ref
	c.ownerExp[key] = time.Now().Add(ttl)
}

// New constructs a Checker.  dbPool may be nil (used in unit
// tests); in that case IsForbidden always returns false (fail-open).
func New(dbPool *pgxpool.Pool) *Checker {
	return &Checker{
		dbPool:  dbPool,
		cache:   make(map[string]*subjectPolicy),
		expires: make(map[string]time.Time),
		ttl:     DefaultTTL,
		stopCh:  make(chan struct{}),
	}
}

// SetTTL overrides the default cache lifetime.  Test-only.
func (c *Checker) SetTTL(ttl time.Duration) {
	if ttl <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ttl = ttl
}

// Enabled reports whether the Checker can load fresh policies from
// the DB.  When false, IsForbidden still works for tenants already
// in the cache (from a previous load) but cannot refresh expired
// entries — it returns the cached value until TTL expires.
func (c *Checker) Enabled() bool {
	return c != nil && c.dbPool != nil
}

// IsForbidden returns true if (tenantID, canonicalName) violates the
// tenant's active policy — mode=deny (legacy blacklist) hits a listed
// model; mode=allow (whitelist) misses an unlisted model.  Returns
// false (allow) on any error or if the tenant has no policy —
// fail-open by design.
//
// canonicalName must be the canonical model name from
// models_canonical.canonical_name (lowercase, no vendor prefix,
// post-NormalizeRouteKeyAliases resolution).  The Checker matches
// by exact equality on the lowercased value.
//
// We do NOT call NormalizeRouteKeyAliases here because the resolver
// (resolve.Resolver) already produces the canonical form.  Doing
// it twice would also mean the cache key is ambiguous ("did the
// client ask for glm-5-1 or glm-5.1?") which makes debugging hard.
//
// Fail-open contract: any error or nil state returns false
// (allow).  This prevents the governance DB from becoming an
// availability dependency.  The cache may still return forbidden
// if the entry is fresh and the tenant was previously denied.
func (c *Checker) IsForbidden(ctx context.Context, tenantID, canonicalName string) bool {
	if c == nil {
		return false
	}
	if tenantID == "" {
		tenantID = "default"
	}
	return c.isForbiddenForSubject(ctx, "t:"+tenantID, "tenant", tenantID, canonicalName)
}

// IsForbiddenForOrg returns true if the model violates the org's
// active policy (same deny/allow semantics as the tenant scope,
// 2026-11-27 三级配额制轮).  orgID <= 0 (user/org not resolved or
// not configured) ⇒ allow.  Fail-open identical to the tenant path.
func (c *Checker) IsForbiddenForOrg(ctx context.Context, orgID int64, canonicalName string) bool {
	if c == nil || orgID <= 0 || canonicalName == "" {
		return false
	}
	return c.isForbiddenForSubject(ctx, "o:"+strconv.FormatInt(orgID, 10), "org", orgID, canonicalName)
}

// IsForbiddenForUser returns true if the model violates the user's
// active policy (same deny/allow semantics, 2026-11-27).
func (c *Checker) IsForbiddenForUser(ctx context.Context, userID int64, canonicalName string) bool {
	if c == nil || userID <= 0 || canonicalName == "" {
		return false
	}
	return c.isForbiddenForSubject(ctx, "u:"+strconv.FormatInt(userID, 10), "user", userID, canonicalName)
}

// IsForbiddenForApplication returns true if the model violates the
// application's allowed_models_json allowlist — the fourth tier of the
// model policy chain (2026-11-28 L144 轮：死列激活).  Scope key
// "a:<applicationID>".  NULL / empty array ⇒ not engaged ⇒ allow
// (fail-open; 存量 NULL 列零行为变化).  appID <= 0 (key without an
// application) ⇒ allow.
func (c *Checker) IsForbiddenForApplication(ctx context.Context, appID int64, canonicalName string) bool {
	if c == nil || appID <= 0 || canonicalName == "" {
		return false
	}
	return c.isForbiddenForSubject(ctx, "a:"+strconv.FormatInt(appID, 10), "application", appID, canonicalName)
}

// isForbiddenForSubject is the shared hot path for the three scopes.
// scopeKind is for logging only; subjectKey is the cache key.
func (c *Checker) isForbiddenForSubject(ctx context.Context, subjectKey, scopeKind string, subjectID interface{}, canonicalName string) bool {
	if canonicalName == "" {
		return false
	}
	canonicalName = strings.ToLower(canonicalName)

	// Fast path: cache hit and not expired.
	c.mu.RLock()
	exp, hasExp := c.expires[subjectKey]
	pol, hasPol := c.cache[subjectKey]
	revision := c.revision
	hit := hasExp && time.Now().Before(exp) && hasPol
	c.mu.RUnlock()

	if !hit {
		// Cache miss or expired: lazy reload via singleflight.
		// Skip if no DB pool is configured (fail-open, but
		// preserve any pre-existing cache entry).
		if c.dbPool == nil {
			return false
		}
		// Errors are swallowed (logged) because we fail-open.
		// Writes must also isolate new readers from an older in-flight load.
		key := strconv.FormatUint(revision, 10) + ":" + subjectKey
		value, err, _ := c.sfGroup.Do(key, func() (interface{}, error) {
			reloadCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			fresh, err := c.reloadSubject(reloadCtx, subjectKey, scopeKind)
			if err == nil {
				c.storeSubject(subjectKey, fresh, revision)
			}
			return fresh, err
		})
		if err != nil {
			slog.Warn("model_policy reload failed (fail-open)",
				"scope", scopeKind, "subject", subjectID, "error", err)
			return false
		}
		pol = value.(*subjectPolicy)
	}

	return pol.verdict(canonicalName)
}

// Invalidate clears the cache entry for one subject key.  Tenant
// scope callers pass the bare tenant id (legacy shape, prefixed
// here); org/user callers use InvalidateOrg/InvalidateUser or the
// generic InvalidateSubject.  Safe to call for unknown subjects
// (no-op).
func (c *Checker) Invalidate(tenantID string) {
	if c == nil || tenantID == "" {
		return
	}
	c.InvalidateSubject("t:" + tenantID)
}

// InvalidateOrg clears the cached policy for one org.  Called from
// the admin write path.
func (c *Checker) InvalidateOrg(orgID int64) {
	if c == nil || orgID <= 0 {
		return
	}
	c.InvalidateSubject("o:" + strconv.FormatInt(orgID, 10))
}

// InvalidateUser clears the cached policy for one user.
func (c *Checker) InvalidateUser(userID int64) {
	if c == nil || userID <= 0 {
		return
	}
	c.InvalidateSubject("u:" + strconv.FormatInt(userID, 10))
}

func (c *Checker) evictOwners(userID, orgID int64) {
	c.ownerMu.Lock()
	c.ownerRevision++
	for name, ref := range c.ownerCache {
		// New and re-enabled users may have negative cache entries.
		if (userID > 0 && (ref.UserID == userID || ref.UserID == 0)) || (orgID > 0 && ref.OrgID == orgID) {
			delete(c.ownerCache, name)
			delete(c.ownerExp, name)
		}
	}
	c.ownerMu.Unlock()
}

// InvalidateApplication clears the cached policy for one application
// (Key allowlist write path, 2026-11-28 L144 轮).
func (c *Checker) InvalidateApplication(appID int64) {
	if c == nil || appID <= 0 {
		return
	}
	c.InvalidateSubject("a:" + strconv.FormatInt(appID, 10))
}

// InvalidateSubject clears one raw cache key (scope-prefixed).
func (c *Checker) InvalidateSubject(subjectKey string) {
	if c == nil || subjectKey == "" {
		return
	}
	c.evictSubject(subjectKey)
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.peerChanges != nil {
		select {
		case c.peerChanges <- subjectKey:
		default:
			slog.Warn("model policy invalidation queue full, peers will fall back to TTL")
		}
	}
}

// Remote events must not be broadcast a second time.
func (c *Checker) evictSubject(subjectKey string) {
	c.mu.Lock()
	c.revision++
	delete(c.cache, subjectKey)
	delete(c.expires, subjectKey)
	c.mu.Unlock()
	scope, raw, _ := strings.Cut(subjectKey, ":")
	if scope == "u" || scope == "o" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			return
		}
		if scope == "o" {
			c.evictOwners(0, id)
		} else {
			c.evictOwners(id, 0)
		}
	}
}

// InvalidateAll clears the entire cache.  Used by tests and as an
// emergency knob.
func (c *Checker) InvalidateAll() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.revision++
	c.cache = make(map[string]*subjectPolicy)
	c.expires = make(map[string]time.Time)
	c.mu.Unlock()
	c.ownerMu.Lock()
	c.ownerRevision++
	c.ownerCache, c.ownerExp = nil, nil
	c.ownerMu.Unlock()
}

// ReloadAll reloads every tenant's denylist.  Used at startup
// (pre-warm) and by the background ticker as a safety net.
//
// RLS Phase 2 适配 (R41 P1-2): 跨租户拉取必须显式事务 + super_admin 旁路
// GUC（迁移 725 新增的 tenant_model_policies_super_admin_bypass policy），
// 因为 NOSUPERUSER owner 在 FORCE+ENABLE 形态下不能用 SET LOCAL row_security
// 旁路（PG 在 SELECT 阶段抛 ERROR，R41 staging 矩阵 B/F 实证）。事务在
// superuser 角色（llm_gateway SUPERUSER+BYPASSRLS）期间仍命中 BYPASSRLS
// 旁路、与旧直连语义等价；NOSUPERUSER owner 角色下 725 bypass policy 触
// 发、跨租户可见。
func (c *Checker) ReloadAll(ctx context.Context) error {
	if c == nil || !c.Enabled() {
		return nil
	}
	c.mu.RLock()
	revision := c.revision
	c.mu.RUnlock()
	tx, err := c.dbPool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() {
		_ = tx.Rollback(ctx) // no-op after Commit
	}()
	// 725 super_admin_bypass policy 旁路分支
	if _, err := tx.Exec(ctx, `SELECT set_config('app.current_role', 'super_admin', true)`); err != nil {
		return fmt.Errorf("set super_admin role: %w", err)
	}

	// 2026-11-27 三级配额制轮：三条策略面一次拉全（tenant/org/user）。
	//   tenant 沿用 active 视图（RLS 旁路 GUC 形态不变）；org/user 表无
	//   RLS（admin-only 写入面，读路径是网关系统读者），直接读 active 视图。
	fresh := make(map[string]*subjectPolicy)

	rows, err := tx.Query(ctx, `
		SELECT tenant_id, canonical_name, mode
		FROM tenant_model_policies_active
	`)
	if err != nil {
		return fmt.Errorf("query active policies: %w", err)
	}
	fresh = collectPolicies(rows, fresh, "t:", func(scan func(dest ...any) error) (string, string, string, error) {
		var tenant, model, mode string
		if err := scan(&tenant, &model, &mode); err != nil {
			return "", "", "", err
		}
		return tenant, model, mode, nil
	})
	if err := rows.Err(); err != nil {
		return fmt.Errorf("rows.Err: %w", err)
	}
	rows.Close()

	orgRows, err := tx.Query(ctx, `
		SELECT org_id, canonical_name, mode
		FROM org_model_policies_active
	`)
	if err != nil {
		return fmt.Errorf("query org policies: %w", err)
	}
	fresh = collectPolicies(orgRows, fresh, "o:", func(scan func(dest ...any) error) (string, string, string, error) {
		var orgID int64
		var model, mode string
		if err := scan(&orgID, &model, &mode); err != nil {
			return "", "", "", err
		}
		return strconv.FormatInt(orgID, 10), model, mode, nil
	})
	if err := orgRows.Err(); err != nil {
		return fmt.Errorf("org rows.Err: %w", err)
	}
	orgRows.Close()

	userRows, err := tx.Query(ctx, `
		SELECT user_id, canonical_name, mode
		FROM user_model_policies_active
	`)
	if err != nil {
		return fmt.Errorf("query user policies: %w", err)
	}
	fresh = collectPolicies(userRows, fresh, "u:", func(scan func(dest ...any) error) (string, string, string, error) {
		var userID int64
		var model, mode string
		if err := scan(&userID, &model, &mode); err != nil {
			return "", "", "", err
		}
		return strconv.FormatInt(userID, 10), model, mode, nil
	})
	if err := userRows.Err(); err != nil {
		return fmt.Errorf("user rows.Err: %w", err)
	}
	userRows.Close()

	// 2026-11-28 L144 轮：application（Key）allowlist 一次拉全。行源是
	// applications.allowed_models_json 单列 JSONB（非 (subject, model, mode)
	// 形状）⇒ 不走 collectPolicies，专用循环直接构建 "a:" 前缀条目。
	appRows, err := tx.Query(ctx, `
		SELECT id, allowed_models_json
		FROM applications
		WHERE enabled
		  AND allowed_models_json IS NOT NULL
		  AND jsonb_typeof(allowed_models_json) = 'array'
		  AND jsonb_array_length(allowed_models_json) > 0
	`)
	if err != nil {
		return fmt.Errorf("query application allowlists: %w", err)
	}
	for appRows.Next() {
		var appID int64
		var raw []string
		if err := appRows.Scan(&appID, &raw); err != nil {
			appRows.Close()
			return fmt.Errorf("scan application allowlist: %w", err)
		}
		models := make(map[string]bool, len(raw))
		for _, m := range raw {
			name := strings.ToLower(strings.TrimSpace(m))
			if name != "" {
				models[name] = true
			}
		}
		if len(models) > 0 {
			fresh["a:"+strconv.FormatInt(appID, 10)] = &subjectPolicy{allow: models}
		}
	}
	if err := appRows.Err(); err != nil {
		return fmt.Errorf("app rows.Err: %w", err)
	}
	appRows.Close()

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	expires := make(map[string]time.Time, len(fresh))
	total := countTotal(fresh)
	c.mu.Lock()
	if c.revision != revision {
		c.mu.Unlock()
		return nil
	}
	expiry := time.Now().Add(c.ttl)
	for subject := range fresh {
		expires[subject] = expiry
	}
	c.cache, c.expires = fresh, expires
	subjects := len(fresh)
	c.mu.Unlock()
	slog.Info("model_policy cache reloaded", "subjects_with_policies", subjects, "total_rows", total)
	return nil
}

// collectPolicies folds one policy row stream into the fresh map.
// keyFn maps a scanned row to (subject-suffix, canonical_name, mode).
// mode falls back to "deny" for NULL/empty (pre-1004 rows all default
// to deny at the DB level; the fallback is defence in depth).
func collectPolicies(rows pgx.Rows, fresh map[string]*subjectPolicy, prefix string, keyFn func(scan func(dest ...any) error) (string, string, string, error)) map[string]*subjectPolicy {
	for rows.Next() {
		suffix, model, mode, err := keyFn(rows.Scan)
		if err != nil {
			// Let the caller's rows.Err() surface the error; stop folding.
			return fresh
		}
		key := prefix + suffix
		if fresh[key] == nil {
			fresh[key] = &subjectPolicy{}
		}
		fresh[key].add(model, mode)
	}
	// ★ rowsguard（2026-11-28 代上游收口）：循环出口的终检——流被截断时
	//   不得静默当作「策略为空」。rowsguard 纪律：调用方的 rows.Err() 覆盖
	//   不到本折叠函数自己的循环。
	if err := rows.Err(); err != nil {
		slog.Warn("modelpolicy: policy stream truncated mid-fold", "prefix", prefix, "err", err)
	}
	return fresh
}

// reloadSubject fetches one subject's policy (scope-dispatched on the
// subjectKey prefix).  Sets `app.current_tenant`
// in the local tx for the tenant scope so tenant_model_policies's
// `tenant_isolation_tmp` policy lets the row through (canonical
// vocabulary form); org/user tables have no RLS so no GUC is needed.
//
// RLS Phase 2 适配 (R41 P1-2): 原 `SET LOCAL row_security=off` 在
// NOSUPERUSER owner + FORCE+ENABLE 形态下被 PG 在 SELECT 阶段抛 ERROR
// （staging 矩阵 B/F 实证）。改用 tenant GUC 走标准 tenant_id 隔离分支——
// 比 bypass 路径更窄、更安全（不能跨租户），且与同包其它读路径（denylist
// cache refresh）一致。
func (c *Checker) reloadSubject(ctx context.Context, subjectKey, scopeKind string) (*subjectPolicy, error) {
	// application（Key）allowlist 的行源不是 (subject, model, mode) 表——
	// 是 applications.allowed_models_json 单列 JSONB 数组 ⇒ 走专用加载
	// （2026-11-28 L144 轮死列激活）。
	if strings.HasPrefix(subjectKey, "a:") {
		return c.reloadApplicationPolicy(ctx, subjectKey)
	}

	// Dispatch on the scope prefix to (table, subject column, subject value).
	var table, idCol, idVal string
	switch {
	case strings.HasPrefix(subjectKey, "t:"):
		table, idCol, idVal = "tenant_model_policies_active", "tenant_id", strings.TrimPrefix(subjectKey, "t:")
	case strings.HasPrefix(subjectKey, "o:"):
		table, idCol, idVal = "org_model_policies_active", "org_id", strings.TrimPrefix(subjectKey, "o:")
	case strings.HasPrefix(subjectKey, "u:"):
		table, idCol, idVal = "user_model_policies_active", "user_id", strings.TrimPrefix(subjectKey, "u:")
	default:
		return nil, fmt.Errorf("unknown subject key: %s", subjectKey)
	}

	tx, err := c.dbPool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin: %w", err)
	}
	defer func() {
		_ = tx.Rollback(ctx) // no-op after Commit
	}()

	// Tenant scope rows are RLS-protected (Pattern A): set the tenant
	// GUC so the isolation policy lets them through.  org/user tables
	// carry no RLS; setting the GUC is harmless but pointless, skip it.
	if scopeKind == "tenant" {
		if _, err := tx.Exec(ctx, `SELECT set_config('app.current_tenant', $1, true)`, idVal); err != nil {
			return nil, fmt.Errorf("set tenant guc: %w", err)
		}
	}

	query := fmt.Sprintf(`
		SELECT canonical_name, mode
		FROM %s
		WHERE %s = $1
	`, table, idCol)
	rows, err := tx.Query(ctx, query, idVal)
	if err != nil {
		return nil, fmt.Errorf("query: %w", err)
	}
	pol := &subjectPolicy{}
	for rows.Next() {
		var model, mode string
		if err := rows.Scan(&model, &mode); err != nil {
			rows.Close()
			return nil, fmt.Errorf("scan: %w", err)
		}
		pol.add(model, mode)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("rows.Err: %w", err)
	}
	rows.Close()

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit: %w", err)
	}

	return pol, nil
}

// reloadApplicationPolicy loads one application's allowed_models_json
// allowlist（scope "a:"，2026-11-28 L144 轮死列激活）.  NULL / empty
// array / non-array JSON / disabled row ⇒ nothing cached ⇒ "not
// engaged" ⇒ allow everything (fail-open).  Non-empty array ⇒
// allowlist（不在名单即拒），与 org/user 的 allow 模式同语义.
func (c *Checker) reloadApplicationPolicy(ctx context.Context, subjectKey string) (*subjectPolicy, error) {
	id, err := strconv.ParseInt(strings.TrimPrefix(subjectKey, "a:"), 10, 64)
	if err != nil {
		return nil, fmt.Errorf("bad application subject key: %s", subjectKey)
	}
	rows, err := c.dbPool.Query(ctx, `
		SELECT allowed_models_json
		FROM applications
		WHERE id = $1 AND enabled
		  AND allowed_models_json IS NOT NULL
		  AND jsonb_typeof(allowed_models_json) = 'array'
		  AND jsonb_array_length(allowed_models_json) > 0
	`, id)
	if err != nil {
		return nil, fmt.Errorf("query application allowlist: %w", err)
	}
	pol := &subjectPolicy{}
	if rows.Next() {
		var raw []string
		if err := rows.Scan(&raw); err != nil {
			rows.Close()
			return nil, fmt.Errorf("scan allowed_models_json: %w", err)
		}
		for _, m := range raw {
			pol.add(m, ModeAllow)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("rows.Err: %w", err)
	}
	rows.Close()

	return pol, nil
}

func (c *Checker) storeSubject(subjectKey string, pol *subjectPolicy, revision uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if revision != c.revision {
		return
	}
	if len(pol.deny)+len(pol.allow) == 0 {
		delete(c.cache, subjectKey)
		delete(c.expires, subjectKey)
		return
	}
	c.cache[subjectKey] = pol
	c.expires[subjectKey] = time.Now().Add(c.ttl)
}

// Run starts a background loop that reloads every TTL/2 so a
// forgotten tenant (one whose Invalidate nobody calls) still gets
// refreshed.  Call once from main; cancel via the returned func or
// by calling Stop().
func (c *Checker) Run(ctx context.Context) {
	c.startedMu.Lock()
	if c.started {
		c.startedMu.Unlock()
		return
	}
	c.started = true
	c.startedMu.Unlock()

	c.mu.RLock()
	interval := c.ttl / 2
	c.mu.RUnlock()
	if interval < 10*time.Second {
		interval = 10 * time.Second
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-c.stopCh:
				return
			case <-ticker.C:
				reloadCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
				if err := c.ReloadAll(reloadCtx); err != nil {
					slog.Warn("model_policy background reload failed",
						"error", err)
				}
				cancel()
			}
		}
	}()
}

// Stop signals the background loop to exit.  Idempotent.
func (c *Checker) Stop() {
	if c == nil {
		return
	}
	select {
	case <-c.stopCh:
		// already closed
	default:
		close(c.stopCh)
	}
}

// Stats returns cache state for /api/admin/model-policy/stats
// observability (count of cached subjects, total policy rows, oldest
// expiration).  Used by future tests; harmless to expose.
type Stats struct {
	Tenants      int   `json:"tenants"`
	TotalDenials int   `json:"total_denials"`
	OldestExpiry int64 `json:"oldest_expiry_unix"`
}

func (c *Checker) Stats() Stats {
	c.mu.RLock()
	defer c.mu.RUnlock()
	var oldest int64
	for _, t := range c.expires {
		ts := t.Unix()
		if oldest == 0 || ts < oldest {
			oldest = ts
		}
	}
	return Stats{
		Tenants:      len(c.cache),
		TotalDenials: countTotal(c.cache),
		OldestExpiry: oldest,
	}
}

func countTotal(m map[string]*subjectPolicy) int {
	total := 0
	for _, inner := range m {
		total += len(inner.deny) + len(inner.allow)
	}
	return total
}
