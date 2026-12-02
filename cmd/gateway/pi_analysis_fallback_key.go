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

	k := p.queryKey()
	p.mu.Lock()
	defer p.mu.Unlock()
	if k == "" {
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

// queryKey 取一条**当前可用且未被登记为坏 key**的备选 key。
//
// ★ ★★ **必须跳过已登记为坏的 key**（★ 2026-12-02 审计轮实锤的真缺陷 ★★）：
//   `MarkFallbackRejected` 只把明文 key 记进 `consumed` 集、★ **库里没有任何标记**
//   ⇒ ★ 而旧实现的 SQL `ORDER BY created_at DESC LIMIT 1` **完全不查 consumed**
//   ⇒ ⇒ ★★ 刚被标记"已拒绝"的那条 key **立刻又被查出来返回** ★★
//   ⇒ ⇒ ★ 一条坏 key 会被**无限重试**（本提交想消灭的形态）★★
//   ⇒ ★★ 故：★ 取**多行**候选、★ 逐条解密、★ **跳过 consumed 集里的** ★★
//   ⇒ ★★ 且候选窗口有界（防「全库都是坏 key」时无界扫描）★★
func (p *analysisFallbackKeyProvider) queryKey() string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// ★ 取多条候选（★ 而非 LIMIT 1 ★）⇒ 才能跳过已登记为坏的那条。
	rows, err := p.db.QueryContext(ctx, `
		SELECT key_ciphertext FROM api_keys
		WHERE tenant_id = 'default'
		  AND enabled = TRUE
		  AND COALESCE(status, 'active') <> 'revoked'
		  AND (expires_at IS NULL OR expires_at > NOW())
		  AND key_ciphertext IS NOT NULL AND key_ciphertext <> ''
		ORDER BY created_at DESC
		LIMIT 20
	`)
	if err != nil {
		slog.Warn("pi analysis fallback key: query failed", "error", err)
		return ""
	}
	defer rows.Close()

	if p.keyring == nil && len(p.fernetKey) == 0 {
		slog.Warn("pi analysis fallback key: no decryption material (keyring/fernet both absent)")
		return ""
	}

	for rows.Next() {
		var cipher string
		if err := rows.Scan(&cipher); err != nil {
			continue
		}
		pt, _, derr := secret.DecryptAny(cipher, p.keyring, p.fernetKey)
		if derr != nil {
			slog.Warn("pi analysis fallback key: decrypt failed", "error", derr)
			continue
		}
		k := strings.TrimSpace(string(pt))
		if k == "" {
			continue
		}
		// ★★ 跳过已登记为坏的 key（★ 本次修复的核心 ★）★★
		if p.isConsumed(k) {
			slog.Info("pi analysis fallback key: skipping previously rejected key")
			continue
		}
		return k
	}
	// ★ 候选扫完仍没有可用的 ⇒ 如实返回空（客户端跳过回退）★。
	if err := rows.Err(); err != nil {
		slog.Warn("pi analysis fallback key: rows iteration failed", "error", err)
	}
	return ""
}

// isConsumed 查某把明文 key 是否已被登记为「被端点拒绝」（★ 读 consumed 集 ★）。
func (p *analysisFallbackKeyProvider) isConsumed(key string) bool {
	if p == nil || key == "" {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.consumed[key]
}
