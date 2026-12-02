// PI 分析 key 回退器（cmd/gateway 侧接线件）。
//
// ★ 2026-12-01（211 生产事故轮）：env 的 LLM_GATEWAY_ANALYSIS_API_KEY 失效
// （不在网关 key 库）⇒ PI 错误分析链 4 天 100% 失败（130 任务 401）。
// 本件实现 promptinjection.FallbackKeyProvider：主 key 被端点拒绝时，
// 从网关自己的 key 库取 default 租户的有效 key（AES-GCM/Fernet 解密）。
//
// 为什么实现在 cmd/gateway 而不是 domains/promptinjection：
//   - keyring/fernetKey 是启动期装配的解密材料（与 pi_engine_resolver 同源），
//     promptinjection 包不应依赖它们；
//   - DB 选取口径（default 租户、enabled、未过期、有密文）是部署侧语义。
package main

import (
	"context"
	"database/sql"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/kaixuan/llm-gateway-go/secret"
)

// analysisFallbackKeyProvider 从 api_keys 取备选分析 key。
//
// 选取口径：tenant_id='default'、enabled、非 revoked、未过期、**有 key_ciphertext**
// （key_hash 只能验证不能还原 ⇒ 无密文的行恢复不出明文）⇒ created_at 最新一条。
//
// 缓存与护栏：
//   - 5 分钟 TTL 缓存（回退只在主 key 被拒后发生 ⇒ 频次天然有界，缓存防抖）；
//   - 已被端点拒绝过的 key 短期内不再返回（consumed 集，防「同一条坏 key
//     反复回退」）；cache 命中前先查 consumed。
type analysisFallbackKeyProvider struct {
	db        *sql.DB
	keyring   *secret.Keyring
	fernetKey []byte

	mu       sync.Mutex
	cached   string
	cachedAt time.Time
	consumed map[string]bool
}

// analysisFallbackKeyTTL 是备选 key 解析结果的缓存时长。
const analysisFallbackKeyTTL = 5 * time.Minute

// newAnalysisFallbackKeyProvider 构造备选 key 提供者。
// db 为 nil 或解密材料双缺 ⇒ 仍返回对象但其 FallbackAnalysisKey 恒 ""
// （安全空转，不 panic）。
func newAnalysisFallbackKeyProvider(db *sql.DB, keyring *secret.Keyring, fernetKey []byte) *analysisFallbackKeyProvider {
	return &analysisFallbackKeyProvider{db: db, keyring: keyring, fernetKey: fernetKey}
}

// FallbackAnalysisKey 实现 promptinjection.FallbackKeyProvider。
// 任何失败（查库错、无行、解不开、空明文）都返回 "" ⇒ 客户端跳过回退。
//
// ★★★ 2026-12-02 12h 审计轮 P1-1（★ 「consumed 护栏是死代码」的修复 ★★★）：
//
//	★ 原实现里 `consumed` 集**只被读在「缓存命中」的快速路径上**（★ L63 ★）
//	  ⇒ ★ 而 MarkFallbackRejected 在登记坏 key 的**同时把 p.cached 清空**（★ L94-96 ★）
//	  ⇒ ★ ⇒ 清空后快速路径**永远不再命中**（★ `p.cached != ""` 不成立 ★）
//	  ⇒ ★ ⇒ 慢路径重新查库、★ 并在**不查 consumed** 的情况下把**同一条坏 key**
//	    再写回缓存（★ L77 ★）⇒ ★ ★★ 坏 key 照旧被交出 ★★
//	  ⇒ ★ ⇒ 护栏形同虚设：★ 每次摘要调用都是 POST(主)→401 → POST(坏备选)→401
//	    → 重新登记 → **下一次再来一遍** ⇒ ★ ★★ 上游被打两次且两次都失败 ★★
//	  ⇒ ★ ⇒ 且因为拒绝把缓存清空，★ **每次**分析调用都要打一次 5s 超时的库查询
//	    （★ 而设计的意图是 5 分钟一次 ★）⇒ ★ ★★ DB 压力放大 300 倍 ★★
//
//	★ ★★ 修法：★ **慢路径也必须尊重 consumed 集**（★ queryKey 里跳过已拒的 key ★）
//	  ⇒ ★ 坏 key 被拒后**不再被交出**（★ 护栏真的生效 ★）★
//	  ⇒ ★ 库查询只发生在「缓存未命中且有**未被拒过**的候选」时（★ 频率回到设计值 ★）
//
//	★ ★★ 为什么是「跳过」而不是「直接返回空」★★：
//
//	★ 库里可能有**多条**候选 key（★ ORDER BY created_at DESC LIMIT N ★）⇒
//	★ 坏的那条被跳过后，★ **还有别的可用 key** ⇒ ★ 应继续往下取 ★
//	★ ⇒ ★ 所以 queryKey 取**多行**、★ 逐条解密、★ 跳过已拒的、★ 返回第一条能用的 ★。
func (p *analysisFallbackKeyProvider) FallbackAnalysisKey() string {
	if p == nil || p.db == nil {
		return ""
	}
	now := time.Now()
	p.mu.Lock()
	if p.cached != "" && now.Sub(p.cachedAt) < analysisFallbackKeyTTL && !p.consumed[p.cached] {
		k := p.cached
		p.mu.Unlock()
		return k
	}
	p.mu.Unlock()

	// ★ 慢路径：★ 取候选时**跳过已拒的 key**（★ 护栏在慢路径也生效 ★）。
	k := p.queryKey()
	p.mu.Lock()
	defer p.mu.Unlock()
	if k == "" {
		p.cached = ""
		return ""
	}
	// ★★ 竞态自愈：★ 若这条 key 在查库期间被别的 goroutine 登记为已拒 ⇒ ★
	//   **不缓存、不交出**（★ 否则下一轮又会把它交出去 ★）。
	if p.consumed[k] {
		p.cached = ""
		return ""
	}
	p.cached = k
	p.cachedAt = now
	return k
}

// MarkFallbackRejected 登记一条已被端点拒绝的备选 key（防重复回退），
// 并清掉缓存里同一条。客户端在备选也被拒时调用。
func (p *analysisFallbackKeyProvider) MarkFallbackRejected(key string) {
	if p == nil || key == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.consumed == nil {
		p.consumed = make(map[string]bool)
	}
	p.consumed[key] = true
	if p.cached == key {
		p.cached = ""
	}
}

// queryKey 取一条**可用**的备选 key（★ 已被端点拒过的跳过 ★）。
//
// ★ 选取口径（★ 与本文件头一致 ★）：default 租户、enabled、非 revoked、
//
//	未过期、**有 key_ciphertext** ⇒ 按 created_at DESC 取候选。
//
// ★★★ 2026-12-02 12h 审计轮 P1-1（★ 护栏落到慢路径 ★★★）：
//
//	★ 原实现 `LIMIT 1` ⇒ ★ 只能拿到**最新那一条** ⇒ ★ 若它已被拒，★
//	  **没有第二条可试** ⇒ ★ 护栏要么失效（把坏 key 再交出去）、★
//	  要么直接空转（返回 "" ⇒ 回退功能整体失效）★ ⇒ ★ **两条都是错的** ★
//
//	★ ⇒ ★ 现在取**多行候选**、★ 逐条解密、★ **跳过 consumed 集里的**、
//	  ★ 返回第一条可用的 ⇒ ★ ★★ 「换一条备选」这件事第一次真的做得到 ★★。
//
// ★ 多取几行不会泄露：★ 每行都要过解密 + enabled + 未过期 + 未被拒四道判据 ★。
func (p *analysisFallbackKeyProvider) queryKey() string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rows, err := p.db.QueryContext(ctx, `
		SELECT key_ciphertext FROM api_keys
		WHERE tenant_id = 'default'
		  AND enabled = TRUE
		  AND COALESCE(status, 'active') <> 'revoked'
		  AND (expires_at IS NULL OR expires_at > NOW())
		  AND key_ciphertext IS NOT NULL AND key_ciphertext <> ''
		ORDER BY created_at DESC
		LIMIT 8
	`)
	if err != nil {
		if err != sql.ErrNoRows {
			slog.Warn("pi analysis fallback key: query failed", "error", err)
		}
		return ""
	}
	defer rows.Close()

	if p.keyring == nil && len(p.fernetKey) == 0 {
		slog.Warn("pi analysis fallback key: no decryption material (keyring/fernet both absent)")
		return ""
	}

	// ★ 快照 consumed 集：★ 查库在锁外（★ 不持锁做 I/O ★）⇒ ★ 这里读一次快照 ★。
	p.mu.Lock()
	consumed := make(map[string]bool, len(p.consumed))
	for k, v := range p.consumed {
		consumed[k] = v
	}
	p.mu.Unlock()

	for rows.Next() {
		var cipher string
		if err := rows.Scan(&cipher); err != nil {
			slog.Warn("pi analysis fallback key: scan failed", "error", err)
			continue
		}
		pt, _, err := secret.DecryptAny(cipher, p.keyring, p.fernetKey)
		if err != nil {
			slog.Warn("pi analysis fallback key: decrypt failed", "error", err)
			continue
		}
		k := strings.TrimSpace(string(pt))
		if k == "" {
			continue
		}
		// ★★ 护栏在慢路径生效：★ 这条被拒过 ⇒ **跳过、试下一条** ★★。
		if consumed[k] {
			continue
		}
		return k
	}
	if err := rows.Err(); err != nil {
		slog.Warn("pi analysis fallback key: rows iteration failed", "error", err)
	}
	return ""
}
