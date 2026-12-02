package provider

import (
	"context"
	"fmt"
	"log/slog"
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

// EndpointSyncResult 是「端点行同步」的结果（★ 2026-12-02 12h 修订审计轮 ★）。
//
// ★ 为什么要**返回**这些量而不只是 bool ★：
//
//	★ 原实现只返回 (changed bool, err error) ⇒ ★ 调用方**无法区分**
//	  「副本已是目标值（★ 幂等 ★）」与「**根本没有端点行可对齐**」★
//	★ ⇒ ★ 两种情形都表现为 changed=false ⇒ ★ **静默** ★
//	★ ⇒ ★ 而 commit 08dc28dc2 自己承诺「best-effort……但必须留日志，不能静默」
//	  ⇒ ★ 承诺没兑现（★ 实测：三处调用点都只在 changed=true 时才留日志 ★）
type EndpointSyncResult struct {
	// Changed 为 true ⇒ 至少一行端点副本被改写。
	Changed bool
	// ChangedProtocols 是**被改写的那几行**的协议键（★ 排序后的逗号串 ★）。
	//
	// ★ 为什么要有它：★ 一行本地供应商**可以挂多个协议端点行** ★
	// ★ ⇒ ★ 改了几行、改的是哪些协议，★ 运维需要看得见 ★
	// ⇒ ★ 否则运营只看到「同步过了」，★ 不知道哪个协议面还在用旧地址 ★
	ChangedProtocols string
	// LocalRows 是该供应商名下**本地端点行**的总数（★ 含未被改写的 ★）。
	//
	// ★ 用途：★ 与 Changed 一起读，才能判断「没有端点行」这种静默情形 ★
	LocalRows int64
}

// SyncLocalEndpointBaseURL 把**本地供应商**的端点行副本 base_url 对齐到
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
// # ★★★ 2026-12-02 12h 修订审计轮 P1-4：★ 协议键**不再由调用方传入** ★★★
//
// ★★ 原实现有**两个**协议键来源（★ 两把尺子不同源 ★）★★：
//
//	★ ① `localservice/register.go` 传 **catalog 的 protocol**（★ 目录表 ★）
//	★ ② `admin/local_provider.go` 传 **providers 行的 protocol**（★ 供应商行 ★）
//	★ ⇒ ★ 而 `providers.protocol` 是**可被 PATCH 改写**的（★ admin/providers.go ★
//	  的 `normalizeProviderProtocolInput` 连 'adaptive' 都收 ★）
//	★ ⇒ ★ 一旦它被改成 **'adaptive'**（★ 自适应选择器、★ **不是线格式** ★）
//	  ⇒ ★ `pep.protocol = 'adaptive'` 在 `provider_endpoint_protocols` 的
//	    CHECK（★ 只允许 5 个线格式协议 ★）下**恒命中 0 行** ★
//	★ ⇒ ★ 副本**永远修不好**、★ 且**完全静默**（★ 实测复现 ★）★
//
// ★★ 而端点行的协议键**本来就是线格式**（★ 表 CHECK 强制 ★）★★：
//
//	★ `provider_endpoint_protocols.protocol` 的取值只能是 5 个线格式之一 ★
//	★ ⇒ ★ **线格式 ≠ providers.protocol**（★ 后者可以是 'adaptive' ★）★
//	★ ⇒ ★ 所以「按 providers.protocol 匹配端点行」这个做法**本身就选错了键** ★
//
// ★★★ 修法：★ **不再按单个协议键匹配** ★★★
//
//	★ 改按「该本地供应商的**全部**端点行」对齐 ★
//	★ ⇒ ★ 判据只剩**一条**（★ `p.kind = 'local'` ★）⇒ ★ 协议键的来源问题**消失** ★
//	★ ⇒ ★ 'adaptive' 那条路自然被覆盖（★ 它不再参与匹配 ★）★
//	★ ⇒ ★ 而「本地服务只有一个地址」这条不变式**本来就要求全部行跟随真源** ★
//	  （★ 端点选择器按**请求协议**命中哪一行、★ 就用哪一行的地址 ★
//	    ⇒ ★ 只要有一行没跟上，★ 那个协议面就还在连旧地址 ★）★
//
// ★ ★★ 为什么「全部对齐」不会踩坏合法的多地址配置 ★★：
//
//	★ 云供应商的多地址（★ 同一供应商不同协议指向不同地址 ★）**被 kind='local'
//	  挡在外面** ⇒ ★ 不受影响 ★
//	★ 本地供应商的「一个地址」语义 ⇒ ★ 全部行跟随真源**正是不变式本身** ★
//	★ ⇒ ★ 且线格式的版本段（★ /v1 ★）在出站 URL 构造时被**归一**
//	  （★ internal/upstreamurl.Build：★ 有版本段就保留、★ 没有就补 /v1 ★
//	    ⇒ ★ 两种写法落到**同一个**最终 URL ★）★
//	★ ⇒ ★ 所以「覆盖行里的路径后缀」不会改变最终请求地址 ★
//	★（★ 例外：★ 'gemini-generate' 的版本段语义与 OpenAI 族不同 ★
//	  ★ 而本地目录里的本地服务**没有** gemini 一族 ★ ⇒ ★ 不适用 ★）★
//
// # 幂等与副作用
//
//   - 已是目标值 ⇒ 不写、不失效缓存（返回 changed=false）。
//   - 改了就**失效候选缓存**：端点行进了候选缓存的投影，不失效的话本进程
//     还会按陈旧副本发请求（admin 侧改端点行后一直是这么做的）。
//   - **改了几行、改的是哪些协议**：★ 全部写进返回值 ★
//     ⇒ ★ 调用方不再需要自己拼日志（★ 原实现「命中 0 行」时**完全静默** ★）。
func SyncLocalEndpointBaseURL(ctx context.Context, db EndpointSyncDB, providerID int, baseURL string) (EndpointSyncResult, error) {
	var res EndpointSyncResult
	if db == nil || providerID <= 0 {
		return res, nil
	}
	baseURL = strings.TrimSpace(baseURL)
	if baseURL == "" {
		return res, nil
	}
	var changed, localRows int64
	var changedProtocols string
	// ★ 单次往返拿到「改了几行 / 改的是哪些协议 / 本地端点行一共几行」★
	//   ⇒ ★ 调用方不必再打一次库去问同样的事 ★
	// ★ changed_protocols 在 SQL 里已用 COALESCE 兜成空串 ⇒ 这里读普通 string ★
	err := db.QueryRow(ctx, syncLocalEndpointSQL(), providerID, baseURL).
		Scan(&changed, &changedProtocols, &localRows)
	if err != nil {
		return res, fmt.Errorf("provider: sync local endpoint base_url: %w", err)
	}
	res.Changed = changed > 0
	res.LocalRows = localRows
	res.ChangedProtocols = changedProtocols
	if !res.Changed {
		return res, nil
	}
	InvalidateAllCandidateCache()
	// ★ 「改了什么」必须留痕：★ 原实现在「命中 0 行」时完全静默 ★
	slog.Info("provider: synced local endpoint base_url",
		"provider_id", providerID, "base_url", baseURL,
		"rows_changed", changed, "protocols", res.ChangedProtocols)
	return res, nil
}

// syncLocalEndpointSQL 是「本地供应商端点行对齐」的 SQL。
//
// ★ 抽成函数（而不是内联字符串）⇒ 测试能钉住它的**形状**
//   （本仓既有做法：candidateQuerySQL()）。
//
// ★★★ 形状要点（★ 2026-12-02 12h 修订审计轮 P1-4 ★）★★★：
//
//	★ ① **不再有 `pep.protocol = $N`**（★ 协议键不由调用方传 ★）
//	★ ② **仍然有 `p.kind = 'local'`**（★ 云供应商的多地址配置不许被覆盖 ★）
//	★ ③ **仍然有 `IS DISTINCT FROM`**（★ base_url 可为 NULL ⇒ 用 `=` 会漏掉 ★）
//	★ ④ **单次往返**返回三组读数（★ changed / changed_protocols / local_rows ★）
func syncLocalEndpointSQL() string {
	return `
		WITH tgt AS (
			SELECT pep.id
			  FROM provider_endpoint_protocols pep
			  JOIN providers p ON p.id = pep.provider_id
			 WHERE pep.provider_id = $1
			   AND p.id = $1
			   AND p.kind = 'local'
			   AND pep.base_url IS DISTINCT FROM $2
		),
		upd AS (
			UPDATE provider_endpoint_protocols pep
			   SET base_url = $2, updated_at = NOW()
			  FROM tgt
			 WHERE pep.id = tgt.id
			RETURNING pep.protocol
		)
		SELECT
			(SELECT count(*) FROM upd) AS changed,
			(SELECT COALESCE(string_agg(protocol, ',' ORDER BY protocol), '') FROM upd) AS changed_protocols,
			(SELECT count(*)
			   FROM provider_endpoint_protocols pep
			   JOIN providers p ON p.id = pep.provider_id
			  WHERE pep.provider_id = $1
			    AND p.kind = 'local') AS local_rows
	`
}
