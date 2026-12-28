package autoroute

// model_routable.go — 「某个模型当前是否还可路由」的对外探针。
//
// 2026-12-22（L461／第 330 轮「路由记忆与回切」轮新增；2026-12-28 批判式
// 审计修正）。
//
// 为什么需要它：auto 会话命中**会话意图缓存**时，Decision 里既没有
// CandidatesTopN 也没有 ReselectCandidates（autoroute/decision.go 的缓存
// 命中分支只回填 ChosenModel/ChosenCredentialID）。⇒ 「原模型是否已经恢复」
// 这道判断**不能**只看决策对象，否则在生产里（会话缓存命中是常态）永远
// 判不出「已恢复」⇒ 回切永远不发生。
//
// ★ 2026-12-28 审计修正（原实现误用 5 分钟快照）：
//
// 旧实现调用 Index.HasRoutableModel，只检查内存里的 credential_model_index
// 5 分钟快照的 UnavailableReason。但 refreshIndexSQL 在刷新时就用 WHERE
// 过滤掉不可路由的绑定 ⇒ 快照既可能**滞后保留已死模型**（故障后最多 5 分钟
// 仍判可路由 ⇒ 强制回切到坏模型、每请求再换回 fallback），也可能**滞后
// 丢弃已恢复模型**（恢复后最多 5 分钟仍判不可路由 ⇒ 回切被拖延）。
//
// 现实现 LiveRoutableModel：从 DB 读取该 canonical 的绑定，再过与决策路径
// **同一套**实时可用性 SQL（availabilityFilterSQL / v_routable_credential_models），
// 只有实时可路由时才允许切回。DB 查询或过滤失败时 fail-closed（不切回），
// 避免把请求送到未经证实的模型上。

import (
	"context"
	"log/slog"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
)

// ModelRoutableFunc overrides the model-routability probe.
//
// It is a test seam (same pattern as CachedChoiceValidator): production
// leaves it nil and the probe falls back to the live availability check.
type ModelRoutableFunc func(ctx context.Context, canonicalName string) bool

// ModelRoutable reports whether the canonical model currently has at least
// one **live-routable** candidate.
//
// Failure semantics are fail-closed on "we don't know": a nil decider, a
// non-index accessor (test stub), an empty name, a binding lookup error or
// a live availability-filter error all answer false — the caller must not
// switch back to a model it cannot verify.
func (d *Decider) ModelRoutable(ctx context.Context, canonicalName string) bool {
	if d == nil || strings.TrimSpace(canonicalName) == "" {
		return false
	}
	if d.ModelRoutableChecker != nil {
		return d.ModelRoutableChecker(ctx, canonicalName)
	}
	idx, ok := d.index.(*Index)
	if !ok || idx == nil {
		return false
	}
	return idx.LiveRoutableModel(ctx, canonicalName)
}

// poolSnapshot returns the pgx pool under the index read lock.
func (idx *Index) poolSnapshot() *pgxpool.Pool {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	return idx.pool
}

// snapshotBindingsForModel collects the snapshot's bindings for one canonical
// model (used only when no DB pool / binding loader is available, e.g. unit
// tests with an availabilityFilter seam).
func (idx *Index) snapshotBindingsForModel(canonicalName string) []Candidate {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	want := strings.ToLower(strings.TrimSpace(canonicalName))
	if want == "" {
		return nil
	}
	seen := make(map[int64]struct{}, 4)
	out := make([]Candidate, 0, 4)
	for i := range idx.entries {
		c := idx.entries[i]
		if strings.ToLower(strings.TrimSpace(c.CanonicalName)) != want {
			continue
		}
		if c.CredentialID == 0 {
			continue
		}
		if _, dup := seen[c.CredentialID]; dup {
			continue
		}
		seen[c.CredentialID] = struct{}{}
		out = append(out, c)
	}
	return out
}

// queryModelBindings loads every credential binding of one canonical model
// from the authoritative tables. It deliberately does NOT filter availability
// here so the same live availability filter as the decision path can decide.
func queryModelBindings(ctx context.Context, pool *pgxpool.Pool, canonicalName string) ([]Candidate, error) {
	rows, err := pool.Query(ctx, `
		SELECT cmb.credential_id, mc.canonical_name
		FROM credential_model_bindings cmb
		JOIN provider_models pm ON pm.id = cmb.provider_model_id
		JOIN models_canonical mc ON mc.id = pm.canonical_id
		WHERE lower(mc.canonical_name) = lower($1)
		LIMIT 256
	`, strings.TrimSpace(canonicalName))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Candidate, 0, 8)
	seen := make(map[int64]struct{}, 8)
	for rows.Next() {
		var credentialID int64
		var canonical string
		if err := rows.Scan(&credentialID, &canonical); err != nil {
			return nil, err
		}
		if credentialID == 0 {
			continue
		}
		if _, dup := seen[credentialID]; dup {
			continue
		}
		seen[credentialID] = struct{}{}
		out = append(out, Candidate{CredentialID: credentialID, CanonicalName: canonical})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// LiveRoutableModel answers "can this canonical model be routed right now?"
// with the live availability gate used by the auto decision path.
//
// Paths:
//   - production (pool != nil): load all bindings for the canonical from DB,
//     then apply availabilityFilterSQL via filterCurrentlyAvailable (same
//     gates as RecommendV2: credentials/provider/binding/quota/probe/view/
//     lifecycle/broken-pair).
//   - unit tests with availabilityFilter override (and optional binding
//     loader): use those seams without a DB.
//   - fallback (no pool, no overrides): cached snapshot check.
//
// Errors are fail-closed (false): during failback the caller must keep using
// the healthy fallback model rather than risk switching to an unverified one.
func (idx *Index) LiveRoutableModel(ctx context.Context, canonicalName string) bool {
	if idx == nil || strings.TrimSpace(canonicalName) == "" {
		return false
	}
	pool := idx.poolSnapshot()
	loader := idx.modelBindingsLoader
	filterOverride := idx.availabilityFilter
	if pool == nil && loader == nil && filterOverride == nil {
		return idx.HasRoutableModel(canonicalName)
	}

	var (
		bindings []Candidate
		err      error
	)
	switch {
	case loader != nil:
		bindings, err = loader(ctx, canonicalName)
	case pool != nil:
		bindings, err = queryModelBindings(ctx, pool, canonicalName)
	default:
		bindings = idx.snapshotBindingsForModel(canonicalName)
	}
	if err != nil {
		slog.Warn("autoroute: live model routability binding lookup failed; refusing failback",
			"model", canonicalName, "error", err)
		return false
	}
	if len(bindings) == 0 {
		return false
	}
	filtered, err := idx.filterCurrentlyAvailable(ctx, pool, filterOverride, bindings)
	if err != nil {
		slog.Warn("autoroute: live model routability filter failed; refusing failback",
			"model", canonicalName, "candidates", len(bindings), "error", err)
		return false
	}
	return len(filtered) > 0
}
