// Package litecatalog 实现 lite 形态的数据面候选源：
// 把 SQLite catalog 四表（providers / credentials / models /
// credential_model_bindings）投影为数据面 provider.Candidate 流，
// 同时满足 domains/streaming 的 providerResolver（5 方法）与
// domains/streaming/executors 的 providerResolver（3 方法）两个消费接口。
//
// 设计边界（如实声明）：
//   - 这是 PG 候选查询（provider/client.go candidateQuerySQL，15+ 表 JOIN、
//     JSONB/LATERAL/pgx 专有语法）的 **lite 轻量等价**，不是逐列复刻：
//     简化面 = 单端点（providers.base_url）、静态权重/优先级（credentials.priority，
//     无实时 success_rate/p95/active_sessions 信号列）、模态按 models.modality
//     列过滤（无 mmv 验证表）。full 形态不受影响（生产接线仍是 *provider.Client）。
//   - credentials.encrypted_key 是 Fernet 密文（与 full 同一条
//     secret.FernetKeyFromSecret(SecretKey, ...) 密钥链），候选构建时解密为
//     Candidate.APIKey（executor 直接用于 Authorization 头）。解密失败/
//     无钥匙链的凭据 fail-closed：该候选置为不可路由，不中断其余候选。
//   - 模态过滤复用 provider.ModalityAccepts（与 full 的候选 SQL 同一条判据，
//     含 211 事故修复「text 不接 embedding 登记」）；models.modality 为空的
//     绑定按 'text' 归一（与 SQL 的 COALESCE(mc.modality,'text') 一致）。
//   - 候选名匹配仅按 models.canonical_name / binding.model_id 精确匹配
//     （SQLite 目录没有 offers/aliases 解析链，等价面收窄）。
package litecatalog

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/kaixuan/llm-gateway-go/provider"
	"github.com/kaixuan/llm-gateway-go/secret"
)

// Resolver 是 lite 形态的候选源。
type Resolver struct {
	db        *sql.DB
	fernetKey []byte

	mu       sync.RWMutex
	cache    map[string]cacheEntry
	cacheTTL time.Duration

	// cacheMax 是缓存条目数上限（0 ⇒ 用 defaultCacheMaxEntries）。
	cacheMax int
}

// defaultCacheMaxEntries 是缓存条目数上限。
//
// ★ 2026-12-05（12h 修订审计轮 · P1-1）：缓存此前**只有写入点、没有淘汰**
//
//	⇒ 条目数随【互不相同的模型名】单调增长：探活脚本 / 扫描器 / 多租户各自的别名
//	都会各留一条（**未收录的模型也算一次成功查询**，照样留条目）
//	⇒ 长跑的 lite 单机最终 OOM。
//
// ⇒ 加上条目数上限 + 淘汰（先清过期、再淘汰最旧的一条）。
const defaultCacheMaxEntries = 1024

// cacheEntry 缓存一个模型名的全部绑定行（含不可路由的）。
// 模态过滤与 Routable 过滤都在消费时做——缓存与过滤条件无关，不存在投毒面。
type cacheEntry struct {
	known  bool
	loaded time.Time
	rows   []modelBindingRow
}

// modelBindingRow 是一次四表联查的中间行（候选构建的原料）。
type modelBindingRow struct {
	credID      string
	provID      string
	baseURL     string
	protocol    string
	catalogCode string
	modelName   string // 上游模型名（发往上游的 RawModel）
	modality    string // COALESCE(m.modality,'text')，已归一
	ctxWindow   int
	priority    int    // credentials.priority（小者先）
	apiKey      string // 解密后的明文；解密失败/无钥匙链 ⇒ 空
	routable    bool   // provider 未禁用 && 凭据 active && binding available && key 就绪
}

// 编译期双接口契约断言：同一 *Resolver 同时满足两个消费面的接口
// （domains/streaming/handler.go providerResolver 5 方法 +
// domains/streaming/executors/executor.go providerResolver 3 方法，前者是超集）。
var (
	_ interface {
		Enabled() bool
		GetCandidates(ctx context.Context, model, profile, tenantID string) ([]provider.Candidate, *provider.Policy, error)
		GetCandidatesByModality(ctx context.Context, model, profile, tenantID, modality string) ([]provider.Candidate, *provider.Policy, error)
		ModelKnown(ctx context.Context, model string) bool
		ModelModalityMismatch(ctx context.Context, model, profile, tenantID, requestModality string) (*provider.ModalityMismatch, error)
	} = (*Resolver)(nil)
)

// NewResolver 创建 lite 候选源。db 为 lite 工厂的 *sql.DB；
// secretKey / credentialEncryptionKey 与 full 形态同一把钥匙链
// （secret.FernetKeyFromSecret 语义）。cacheTTL<=0 取默认 30s。
func NewResolver(db *sql.DB, secretKey, credentialEncryptionKey string, cacheTTL time.Duration) *Resolver {
	if cacheTTL <= 0 {
		cacheTTL = 30 * time.Second
	}
	key, err := secret.FernetKeyFromSecret(secretKey, credentialEncryptionKey)
	if err != nil {
		slog.Warn("litecatalog: fernet key unavailable; credentials will not decrypt", "error", err)
		key = nil
	}
	return &Resolver{
		db:        db,
		fernetKey: key,
		cache:     make(map[string]cacheEntry),
		cacheTTL:  cacheTTL,
		cacheMax:  defaultCacheMaxEntries,
	}
}

// Enabled 数据面开关：db 在场即启用（对应 PG 版 dbPool != nil 语义）。
func (r *Resolver) Enabled() bool { return r != nil && r.db != nil }

// GetCandidates 返回可路由候选（按 text 请求语义过滤——与 full 的候选 SQL
// 一致：text 请求不接 embedding 登记的模型，211 事故修复语义）。
func (r *Resolver) GetCandidates(ctx context.Context, model, profile, tenantID string) ([]provider.Candidate, *provider.Policy, error) {
	return r.getCandidates(ctx, model, "text")
}

// GetCandidatesByModality 返回按模态过滤的可路由候选。
// modality 归一与 PG 判决同源：trim+lower；空串按 text。
func (r *Resolver) GetCandidatesByModality(ctx context.Context, model, profile, tenantID, modality string) ([]provider.Candidate, *provider.Policy, error) {
	m := normalizeModality(modality)
	if m == "" {
		m = "text"
	}
	return r.getCandidates(ctx, model, m)
}

// ModelKnown 报告目录里是否存在该模型（含不可路由绑定——「知道但不路由」）。
func (r *Resolver) ModelKnown(ctx context.Context, model string) bool {
	ent, ok := r.lookup(ctx, model)
	if !ok {
		return false
	}
	return ent.known
}

// ModelModalityMismatch 报告「模型存在且可路由，但登记模态服务不了本次请求」。
// 判决顺序与 provider.modalityMismatchDecision 逐条一致：
// 请求模态为空 ⇒ nil；目录无绑定（known=false）⇒ nil；
// 忽略模态后无一条可路由绑定 ⇒ nil（那是「暂时没东西可路由」，不是模态问题）；
// 登记模态能服务该请求 ⇒ nil；否则 ⇒ mismatch。
// 判决不查库的纯函数部分已在 provider 包内钉死；这里按同一顺序消费缓存行。
func (r *Resolver) ModelModalityMismatch(ctx context.Context, model, profile, tenantID, requestModality string) (*provider.ModalityMismatch, error) {
	rm := normalizeModality(requestModality)
	if rm == "" {
		return nil, nil
	}
	ent, ok := r.lookup(ctx, model)
	if !ok || !ent.known {
		return nil, nil
	}
	// 先判「忽略模态后可路由」再判「能不能服务」——顺序承重
	//（provider/modality_mismatch.go 第 2/3 条注释：换序会把没绑定的模型说成模态不对）。
	// lite 的同一模型名可有多条绑定（模态列可不同），与 PG 的单 canonical 行不同：
	// 判「接受」必须逐行——任一可路由行接受该请求模态 ⇒ 有候选 ⇒ 无 mismatch
	//（与 getCandidates 的逐行过滤保持同一判据，避免「有候选却诊断 mismatch」自相矛盾）。
	// RegisteredModality 在全拒绝时取第一条可路由行的登记模态（代表值，诊断文案用）。
	anyRoutable := false
	registered := ""
	accepted := false
	for i := range ent.rows {
		if !ent.rows[i].routable {
			continue
		}
		if !anyRoutable {
			anyRoutable = true
			registered = ent.rows[i].modality
		}
		if provider.ModalityAccepts(ent.rows[i].modality, rm) {
			accepted = true
		}
	}
	if !anyRoutable || accepted {
		return nil, nil
	}
	return &provider.ModalityMismatch{
		RequestedModality:  rm,
		RegisteredModality: registered,
		CanonicalModel:     model,
	}, nil
}

// getCandidates 带缓存的候选构建。
func (r *Resolver) getCandidates(ctx context.Context, model, modality string) ([]provider.Candidate, *provider.Policy, error) {
	if !r.Enabled() {
		return nil, provider.DefaultPolicy(), fmt.Errorf("lite catalog not configured")
	}
	ent, ok := r.lookup(ctx, model)
	if !ok {
		return nil, provider.DefaultPolicy(), nil
	}
	out := make([]provider.Candidate, 0, len(ent.rows))
	for i := range ent.rows {
		row := ent.rows[i]
		if !row.routable || !provider.ModalityAccepts(row.modality, modality) {
			continue
		}
		out = append(out, row.toCandidate())
	}
	sortCandidates(out)
	return out, provider.DefaultPolicy(), nil
}

// lookup 查缓存/建缓存。ok=false 表示查询失败（不缓存，下次重查）。
func (r *Resolver) lookup(ctx context.Context, model string) (cacheEntry, bool) {
	key := strings.ToLower(strings.TrimSpace(model))

	r.mu.RLock()
	if ent, ok := r.cache[key]; ok && time.Since(ent.loaded) < r.cacheTTL {
		r.mu.RUnlock()
		return ent, true
	}
	r.mu.RUnlock()

	ent, err := r.queryAll(ctx, key)
	if err != nil {
		slog.Warn("litecatalog: query failed", "error", err, "model", key)
		return cacheEntry{}, false
	}

	r.mu.Lock()
	r.cache[key] = ent
	r.evictIfNeededLocked()
	r.mu.Unlock()
	return ent, true
}

// evictIfNeededLocked 在缓存达到上限时腾位置。
//
// ★ 调用方必须已持有 r.mu（写锁）。
// ★ 顺序：先清【已过期】的条目（它们本来就没用了）⇒ 还超上限才淘汰【最旧的一条】
//
//	（按 loaded 时间；同刻则按 key 排序，保证结果确定、可复现）。
func (r *Resolver) evictIfNeededLocked() {
	limit := r.cacheMax
	if limit <= 0 {
		limit = defaultCacheMaxEntries
	}
	if len(r.cache) <= limit {
		return
	}
	now := time.Now()
	for k, ent := range r.cache {
		if now.Sub(ent.loaded) >= r.cacheTTL {
			delete(r.cache, k)
		}
	}
	for len(r.cache) > limit {
		oldestKey := ""
		var oldest time.Time
		for k, ent := range r.cache {
			if oldestKey == "" || ent.loaded.Before(oldest) ||
				(ent.loaded.Equal(oldest) && k < oldestKey) {
				oldestKey = k
				oldest = ent.loaded
			}
		}
		if oldestKey == "" {
			return
		}
		delete(r.cache, oldestKey)
	}
}

// queryAll 查四表联集（providers × credentials × models × bindings），
// 逐行解密凭据并判定 routable。
func (r *Resolver) queryAll(ctx context.Context, modelKey string) (cacheEntry, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT c.id, p.id, p.base_url, COALESCE(p.protocol,'openai'),
		       COALESCE(p.metadata_json,''),
		       COALESCE(m.canonical_name, b.model_id),
		       COALESCE(m.modality,'text'),
		       COALESCE(m.context_window,0),
		       COALESCE(c.priority,50),
		       c.encrypted_key, c.status,
		       p.disabled, (b.available IS NULL OR b.available != 0)
		FROM credential_model_bindings b
		JOIN credentials c ON c.id = b.credential_id
		JOIN providers p   ON p.id = c.provider_id
		LEFT JOIN models m ON m.id = b.model_id
		WHERE LOWER(COALESCE(m.canonical_name, b.model_id)) = ?
	`, modelKey)
	if err != nil {
		return cacheEntry{}, fmt.Errorf("query: %w", err)
	}
	defer rows.Close()

	ent := cacheEntry{loaded: time.Now()}
	for rows.Next() {
		var credID, provID, baseURL, protocol, provMeta, modelName, modality, credStatus string
		var encKey []byte
		var ctxWindow, priority, pDisabled, bAvailable int
		if err := rows.Scan(&credID, &provID, &baseURL, &protocol, &provMeta,
			&modelName, &modality, &ctxWindow, &priority, &encKey, &credStatus,
			&pDisabled, &bAvailable); err != nil {
			slog.Warn("litecatalog: scan failed", "error", err)
			continue
		}
		ent.known = true

		row := modelBindingRow{
			credID:      credID,
			provID:      provID,
			baseURL:     strings.TrimRight(baseURL, "/"),
			protocol:    protocol,
			catalogCode: catalogCodeFromMeta(provMeta),
			modelName:   modelName,
			modality:    normalizeModality(modality),
			ctxWindow:   ctxWindow,
			priority:    priority,
			routable:    pDisabled == 0 && bAvailable != 0 && strings.EqualFold(credStatus, "active"),
		}
		if row.modality == "" {
			row.modality = "text"
		}
		// 凭据解密（fail-closed）：可路由候选必须带得上明文 key；
		// 解密失败/无钥匙链 ⇒ 该候选不可路由，其余候选不受影响。
		if row.routable {
			dec, decErr := r.decryptKey(encKey)
			if decErr != nil || dec == "" {
				slog.Warn("litecatalog: credential key unavailable; candidate marked unroutable",
					"credential", credID, "error", decErr)
				row.routable = false
			} else {
				row.apiKey = dec
			}
		}
		ent.rows = append(ent.rows, row)
	}
	if err := rows.Err(); err != nil {
		return cacheEntry{}, fmt.Errorf("rows: %w", err)
	}
	return ent, nil
}

// decryptKey 解密一条 Fernet 密文。无钥匙链/空密文返回错误（fail-closed）。
func (r *Resolver) decryptKey(enc []byte) (string, error) {
	if r.fernetKey == nil {
		return "", fmt.Errorf("no fernet key configured")
	}
	if len(enc) == 0 {
		return "", fmt.Errorf("empty encrypted key")
	}
	return secret.DecryptFernet(enc, r.fernetKey)
}

// toCandidate 投影为数据面 Candidate。字段语义对齐消费面实测：
//   - Protocol/CatalogCode 决定协议分派与参数归一（executor_chat.go）；
//   - Candidate.APIKey 由 executor 直接放进 Authorization 头（executor_chat.go:492）；
//   - RawModel 是发往上游的模型名（COALESCE(canonical_name, model_id)）；
//   - Tier/Weight/BillingMode 取 PG 投影同款 COALESCE 默认（provider/client.go
//     候选 SQL：routing_tier→2 / weight→100 / billing_mode→'per_token'）。
//     ★ Tier 不是装饰：executors/router.go tierOrder={1,2,3,9} 按 tier 分桶，
//     Tier=0 不落任何桶会被 planByTier 静默丢弃 ⇒ 候选 1→0、转发 503
//     （2026-12-05 lite 部署实测根因，resolver_test 负控 TestGetCandidates_
//     RoutingProjectionDefaults 把它钉住）；Weight=100 参与 P2C/加权首跳；
//     BillingMode='per_token' 决定 splitByBillingRound 落 round2（按量轮）。
//   - ConcurrencyMode 空 ⇒ 调度器默认 concurrency 且 ConcurrencyLimit=nil
//     ⇒ 不限并发。
func (row modelBindingRow) toCandidate() provider.Candidate {
	cand := provider.Candidate{
		CredentialID:      stableID(row.credID),
		ProviderID:        stableID(row.provID),
		BaseURL:           row.baseURL,
		Protocol:          row.protocol,
		CatalogCode:       row.catalogCode,
		RawModel:          row.modelName,
		StandardizedName:  row.modelName,
		ManualPriority:    row.priority,
		Routable:          row.routable,
		CircuitState:      "closed",
		AvailabilityState: "available",
		StreamMode:        provider.StreamModeBoth,
		Tier:              2,
		Weight:            100,
		BillingMode:       "per_token",
	}
	if row.ctxWindow > 0 {
		w := row.ctxWindow
		cand.ContextWindow = &w
	}
	revealed := row.apiKey
	cand.APIKey = revealed
	return cand
}

// sortCandidates 稳定排序：ManualPriority 升序，同优先级按 CredentialID 升序
// （保持每次构建顺序确定，sticky/日志可复现）。
func sortCandidates(cands []provider.Candidate) {
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].ManualPriority != cands[j].ManualPriority {
			return cands[i].ManualPriority < cands[j].ManualPriority
		}
		return cands[i].CredentialID < cands[j].CredentialID
	})
}

// normalizeModality 与 provider 判决同源：trim+lower。
func normalizeModality(m string) string {
	return strings.TrimSpace(strings.ToLower(m))
}

// stableID 把 TEXT 主键映射为稳定非零 int（FNV-1a 32bit）。
// PG 候选用自增 int 主键；lite 目录是 TEXT 主键（如 "kaixuan"），消费方
// （executor 日志/限流键/fpslot）只需要稳定数值即可。
func stableID(s string) int {
	if s == "" {
		return 0
	}
	var h uint32 = 2166136261
	for i := 0; i < len(s); i++ {
		h ^= uint32(s[i])
		h *= 16777619
	}
	v := int(h)
	if v == 0 {
		v = 1
	}
	return v
}

// catalogCodeFromMeta 从 providers.metadata_json 提取 catalog_code
// （协议分派用；缺省返回空 ⇒ 消费端按 unknown-relay 保守处理）。
// 轻量定位式解析，避免把 encoding/json 引进此文件（设计边界：
// metadata_json 的约定只有 catalog_code 一个键）。
func catalogCodeFromMeta(meta string) string {
	const k = `"catalog_code"`
	i := strings.Index(meta, k)
	if i < 0 {
		return ""
	}
	rest := meta[i+len(k):]
	ci := strings.Index(rest, ":")
	if ci < 0 {
		return ""
	}
	rest = rest[ci+1:]
	q1 := strings.Index(rest, `"`)
	if q1 < 0 {
		return ""
	}
	rest = rest[q1+1:]
	q2 := strings.Index(rest, `"`)
	if q2 < 0 {
		return ""
	}
	return rest[:q2]
}
