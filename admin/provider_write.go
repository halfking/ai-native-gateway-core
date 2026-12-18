package admin

// provider_write.go —— 管理台写路径 ↔ authplugin.UserManager / TenantManager
// 的「双写」胶水（Casdoor 统一决策：体系一 —— Casdoor 是认证与权限的权威源，
// 本地表是镜像 + 业务数据）。
//
// ── 2026-12-18（管理台写路径接 provider 族轮）────────────────────────────
//
// ★ 何时启用：仅当 registry 选中的 manager 名为 "casdoor"。registry 为 nil
//   （大量单测直接构造 Handler{usersDB: mock}）或选中的是 native ⇒ 这些 helper
//   返回 nil，管理台行为与之前逐字一致。
//
// ★ 语义（写失败不静默）：
//   - 建用户：本地 INSERT 先落库拿 users.id（users.org_id 触发器要求默认组织，
//     沿用原流程）→ um.CreateUser（Casdoor 建号 + RBAC 角色成员）→
//     LinkLocalUser（auth_id_mapping.metadata.users_id = users.id）。
//     Casdoor 建号 / 链失败 ⇒ 删掉刚建的本地行并回 502（不留 Casdoor 没有的本地
//     用户；映射未指向任何行时下一轮目录同步按 Casdoor 重新物化，自愈）。
//   - 改 / 删 / 重置口令：先写 Casdoor，成功（或「非 Casdoor 用户」）再写本地。
//     Casdoor 失败 ⇒ 502 且本地不写。
//   - 建租户：先建 Casdoor 组织（含默认应用）→ 本地事务（租户 + 默认组织 +
//     默认管理员）→ Casdoor 建默认管理员 → 链。中间任何一步失败都尽量补偿
//     （删 Casdoor 组织 + 回滚本地半成品租户）。
//   - updateTenant 改 name：同步改 Casdoor 组织 DisplayName；status/description/
//     contact_email 仍是本地治理状态（Casdoor 组织没有 status 字段）。
//   - authplugin.ErrNotFound = 该本地用户/租户没有 Casdoor 映射（native / 本地
//     遗留）⇒ 仅本地写，不报错。

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"github.com/kaixuan/llm-gateway-go/pkg/authplugin"
)

// providerWriteTimeout 是单次外部身份 provider 写请求（建号/建组织/角色同步）
// 的总预算：管理台 handler 原本的 5s ctx 留给本地 SQL，外部 HTTP 单独放宽。
const providerWriteTimeout = 10 * time.Second

// tenantDB 返回租户写路径的窄注入面；未注入时回落 h.db（未初始化返回 nil）。
func (h *Handler) tenantDB() tenantsDB {
	if h == nil {
		return nil
	}
	if h.tenantsDB != nil {
		return h.tenantsDB
	}
	if h.db == nil {
		return nil
	}
	return h.db
}

// casdoorUserManager 返回 registry 选中的 Casdoor UserManager；未选中返回 nil。
func (h *Handler) casdoorUserManager() authplugin.UserManager {
	if h == nil || h.registry == nil {
		return nil
	}
	um, err := h.registry.GetUserManager()
	if err != nil || um == nil || um.Name() != "casdoor" {
		return nil
	}
	return um
}

// casdoorTenantManager 返回 registry 选中的 Casdoor TenantManager；未选中返回 nil。
func (h *Handler) casdoorTenantManager() authplugin.TenantManager {
	if h == nil || h.registry == nil {
		return nil
	}
	tm, err := h.registry.GetTenantManager()
	if err != nil || tm == nil || tm.Name() != "casdoor" {
		return nil
	}
	return tm
}

// writeProviderWriteError 统一处理外部身份 provider 写失败：502 + 日志留真因。
// 响应体不回 Casdoor 内部文案（避免把提供方细节/地址回给调用方）。
func writeProviderWriteError(w http.ResponseWriter, op string, err error) {
	slog.Warn("admin: identity provider write failed", "op", op, "error", err)
	respPkg.WriteJSONError(w, http.StatusBadGateway, "identity provider write failed; no local change applied", nil)
}

// linkLocalUserWithRetry 调 LocalUserLinker.LinkLocalUser（manager 未实现该可选
// 能力则视作无需链接），最多 3 次、间隔 50ms。失败由调用方回滚本地行并回 502。
func linkLocalUserWithRetry(ctx context.Context, um authplugin.UserManager, externalID, tenantID string, localUserID int) error {
	linker, ok := um.(authplugin.LocalUserLinker)
	if !ok {
		return nil
	}
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if err := linker.LinkLocalUser(ctx, externalID, tenantID, localUserID); err == nil {
			return nil
		} else {
			lastErr = err
		}
		select {
		case <-ctx.Done():
			return lastErr
		case <-time.After(50 * time.Millisecond):
		}
	}
	return lastErr
}

// syncCasdoorTenantRename 把租户改名同步到 Casdoor 组织 DisplayName。
//   - 未选中 casdoor tenant manager ⇒ 不做任何事（native 部署零变化）；
//   - 组织不存在（ErrNotFound，本地遗留租户）⇒ 跳过（只写本地）；
//   - 其它错误 ⇒ 返回给调用方（502，本地不写）。
func (h *Handler) syncCasdoorTenantRename(ctx context.Context, code string, name *string) error {
	if name == nil {
		return nil
	}
	tm := h.casdoorTenantManager()
	if tm == nil {
		return nil
	}
	pctx, cancel := context.WithTimeout(ctx, providerWriteTimeout)
	defer cancel()
	n := *name
	if _, err := tm.UpdateTenant(pctx, code, &authplugin.UpdateTenantRequest{Name: &n, DisplayName: &n}); err != nil {
		if errors.Is(err, authplugin.ErrNotFound) {
			return nil
		}
		return err
	}
	return nil
}

// rollbackCreatedTenantRows 回滚 createTenant 在本地已提交的半成品租户：
// 默认管理员行 → 默认组织钱包 → 默认组织 → 租户行。best-effort（失败只记日志；
// 下一轮目录同步按 Casdoor 权威收敛）。
//
// 用独立的 providerWriteTimeout 上下文：调用方 handler ctx（10s）可能已被
// 慢的 Casdoor 写请求耗到过期 ⇒ 复用它会一条回滚 SQL 都发不出去。
func (h *Handler) rollbackCreatedTenantRows(code string, adminUserID, defaultOrgID int) {
	db := h.tenantDB()
	if db == nil {
		return
	}
	rctx, cancel := context.WithTimeout(context.Background(), providerWriteTimeout)
	defer cancel()
	stmts := []struct {
		sql  string
		args []any
	}{
		{`DELETE FROM users WHERE id = $1`, []any{adminUserID}},
		{`DELETE FROM org_credit_wallets WHERE org_id = $1`, []any{defaultOrgID}},
		{`DELETE FROM organizations WHERE id = $1`, []any{defaultOrgID}},
		{`DELETE FROM tenants WHERE code = $1`, []any{code}},
	}
	for _, s := range stmts {
		if _, err := db.Exec(rctx, s.sql, s.args...); err != nil {
			slog.Warn("admin: rollback created tenant rows failed (best-effort)",
				"tenant", code, "sql", s.sql, "error", err)
		}
	}
}
