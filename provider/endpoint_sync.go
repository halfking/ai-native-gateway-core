package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// EndpointSyncDB 是「端点行同步」需要的最小 DB 面。
//
// ★ *pgxpool.Pool / pgx.Tx / localservice.Querier 都满足它
//   ⇒ 一份实现多处调用（同一把尺子只一份实现）。
type EndpointSyncDB interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// SyncLocalEndpointBaseURL 把**本地供应商**某个协议下的端点行 base_url 对齐到
// 供应商自身的 base_url。
//
// # 为什么需要它（2026-12-02 第 148 轮实测，容器化部署）
//
// `provider_endpoint_protocols` 是 `providers.base_url` 的**派生副本**（同一个
// 地址的两份记录）。2026-10-16 建的那批端点行记的是 `http://127.0.0.1:11434/v1`
// —— 那时网关**原生**跑在宿主上，回环是对的；搬进容器之后，
// `providers.base_url` 被漂移修正成 `http://host.docker.internal:11434/v1`，
// **端点行却没跟着改**。
//
// ⇒ 端点选择器（internal/endpointselect；`FF_ENDPOINT_SELECTOR` 自 2026-11-28 的
// A6 起**默认开**）在协议匹配命中端点行时**直接取副本的 base_url**
// （stage1a / stage1b / stage1c 全部是 `BaseURL: ep.BaseURL`）⇒ 容器里
// 127.0.0.1 指的是**容器自己** ⇒ 本地模型**必然连不上**（实测：上游 200 变成
// `err_kind=network` / 连接被拒）。
//
// # 为什么只对 kind='local' 生效
//
// 本地服务**只有一个地址** ⇒ 「端点行 ≡ provider base_url」对它是**不变式**；
// 而云供应商可以有多个协议端点、各自指向不同地址（那是合法的多地址配置），
// 不能被这条对齐覆盖 ⇒ 判据放在 SQL 里（`p.kind = 'local'`），调用方不必
// 自己判断 kind。
//
// # 幂等与副作用
//
//   - 已经是目标值 ⇒ 不写、不失效缓存（返回 changed=false）。
//   - 改了就**失效候选缓存**：端点行进了候选缓存的投影，不失效的话本进程
//     还会按陈旧副本发请求（admin 侧改端点行后一直是这么做的）。
//
// 返回 (是否改过, error)。
func SyncLocalEndpointBaseURL(ctx context.Context, db EndpointSyncDB, providerID int, protocol, baseURL string) (bool, error) {
	if db == nil || providerID <= 0 {
		return false, nil
	}
	protocol = strings.TrimSpace(protocol)
	baseURL = strings.TrimSpace(baseURL)
	if protocol == "" || baseURL == "" {
		return false, nil
	}
	// ★ IS DISTINCT FROM：base_url 可为 NULL ⇒ 用 = 比会把 NULL 行漏掉。
	tag, err := db.Exec(ctx, syncLocalEndpointSQL(), providerID, protocol, baseURL)
	if err != nil {
		return false, fmt.Errorf("provider: sync local endpoint base_url: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return false, nil
	}
	InvalidateAllCandidateCache()
	return true, nil
}

// syncLocalEndpointSQL 是「本地供应商端点行对齐」的 SQL。
//
// ★ 抽成函数（而不是内联字符串）⇒ 测试能钉住它的**形状**
//   （本仓既有做法：candidateQuerySQL()）。
func syncLocalEndpointSQL() string {
	return `
		UPDATE provider_endpoint_protocols pep
		   SET base_url = $3, updated_at = NOW()
		  FROM providers p
		 WHERE pep.provider_id = p.id
		   AND p.id = $1
		   AND p.kind = 'local'
		   AND pep.protocol = $2
		   AND pep.base_url IS DISTINCT FROM $3
	`
}
