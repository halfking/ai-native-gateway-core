package bg

import (
	"context"
	"log/slog"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// ★★ 2026-12-21（L455／第 324 轮 · 探针速率闸续轮）：**执行面**的凭据级速率闸 ★★
//
// ★ 为什么这一层是缺的（前三轮的框架在这里 ★）★★
//
//	L445 / L448 / L451 三轮把「凭据级探针速率闸」做成了三道闸，
//	**全部落在【入队面】**：
//	  · L445 SQL 侧闸   ＝ bg/node_probe.go#pumpDueStatesSQL（泵挑哪些到期对入队）
//	  · L448 提交点闸   ＝ bg/node_probe.go#submitViaQueueSource（入队收口）
//	  · L451 legacy 闸  ＝ bg/node_probe.go#legacyPickerCredentialRateOK（取件面）
//
//	★ 而 211 生产实测（2026-12-21 13:5x–14:4x CST，只读）显示：
//	  · 凭据 99023 在 30 分钟里**只入队 32 次**、却**执行了 389 轮**；
//	  · 6 小时窗口 attempt 分布是 1→9 / 2→15 / 3→9 / 4→4 / **5→7186**
//	    ⇒ 99.5% 的执行是同一条链的**最后一级在重放**；
//	  · 触发词表判定：395/397 轮是 `credential_recovery`
//	    ⇒ 该词只可能来自队列路径（`SubmitWithSource(..., "credential_recovery")`
//	      → submitViaQueueSource → ProbeQueue → ProbeService）⇒ **执行面在高速空转**。
//
//	⇒ ★★ **真因：凭据级速率闸只长在【入队面】，而探针执行的 94% 来自
//	  【队列消费面】的重试链自续。** 入队面的闸再严，也管不住一条
//	  **已经入队、可以无限重试**的链 —— 那条链每重试一次就真实打一次上游。
//
// ★★ 为什么这一层同时解决 R3／R5／R10（跨副本计数）★★
//
//	前轮把「跨副本」当成「进程内滑动窗口 vs DB 窗口」的差别
//	⇒ 双副本下上限是 2× 闸值。
//	★ 但实测总量是闸值的 **20~50 倍** ⇒ 差的是**两个数量级**，不是 2 倍
//	⇒ 跨副本计数是**对的方向、错的层**。
//	★ 本层的判据**天然跨副本**（读共享 DB 的占用面）
//	⇒ ⇒ **把闸落在执行面，跨副本这件事就顺带解决了**，
//	  不需要再单独造一套「跨副本计数」机制。
//
// ★ 判据口径（与既有三道闸**同纪律**）★
//
//	★ 读**执行面**（node_probe_runs：真发过几轮），不是排期面
//	  （node_probe_state：只记「排过」）★
//	★ 并上「已入队未执行」的量（credential_probe_queue 的 ready/running 行）
//	  ⇒ 「已发 ＋ 已排」才是真实占用 ⇒ 窗口内总占用 ≤ 闸值 ⇒ 真硬上限 ★
//	★ 队列侧必须有 expires_at > now() 上界 ★
//	  —— ReviveExpiredReady（bg/probe_queue.go）会把 attempt < max_attempts 的
//	    'ready' 行**无限复活**（只续 TTL、不置 expired）
//	  ⇒ 没有上界 ⇒ 僵尸行把某凭据的闸**永久压成假**
//	  ⇒ 该凭据的绑定永远回不来（永久不可路由）。
//
// ★ 只挡批量来源 ★
//
//	request_failure（真实业务失败触发）与 admin（人工）**不挡**
//	—— 前者是需求信号、后者是显式动作；两者都已由**对级**闸节流。
//	挡掉它们会把「业务失败要尽快复检」换成批量节流，属于用批量策略覆盖需求信号。
//
// ★ 读不到时**放行**（fail-open）★
//
//	度量失败不该阻塞恢复 —— 与既有三道闸同一口径。

// probeExecutionRateCap 是**执行面**凭据级速率闸的闸值（轮/窗口）。
//
// ★ 与入队面的 nodeProbeCredentialRateCap 取同一个值（20）★
//
//	理由：入队面与执行面是同一把锁的两半 ⇒ 用**同一个数**
//	⇒ 「一个凭据在窗口内最多探 N 次」这条承诺在两侧口径一致。
//	★ 若两侧用不同的数 ⇒ 就会出现「入队面按 20 放行、执行面按 5 拒绝」
//	  或反之的**口径裂缝** ⇒ 看板上的数与实际行为对不上。
const probeExecutionRateCap = 20

// probeExecutionRateWindow 是执行面速率闸的观察窗口。
//
// ★ 与入队面的 nodeProbeCredentialRateWindow 同值（5min）★ ⇒ 同一条锁的两半。
const probeExecutionRateWindow = 5 * time.Minute

// probeExecutionRateGateTimeout 给执行面速率闸的**读**设的上界。
//
// ★ 与 probeNecessityGateTimeout 同款纪律 ★
//
//	闸读的是共享 DB 上的两个聚合 ⇒ 在探针的热路径上（队列 worker 的循环里）
//	⇒ 必须有界 ⇒ 读超时**按放行处理**（fail-open）⇒
//	**度量失败不阻塞恢复**（与既有三道闸同一口径）。
const probeExecutionRateGateTimeout = 5 * time.Second

// probeExecutionRateSQL 返回某凭据在最近窗口内的**真实探针占用**。
//
// ★ 执行面（node_probe_runs：真发过几轮）★
// ＋ ★ 已入队未执行（credential_probe_queue 的 ready/running 且未过期）★
// ⇒ 两者之和 = 真实占用 ⇒ 窗口内总占用 ≤ 闸值 ⇒ 真硬上限。
//
// ★ 为什么必须带上队列侧 ★
//
//	一条**已入队、且到期可取**的行占着这个凭据的上游配额
//	（上游限额按 API key 计，覆盖它名下所有模型）
//	⇒ 只数已执行的 ⇒ 窗口内可以「先放 20 个、它们还没跑完、再放 20 个」
//	⇒ 闸不是硬上限（这正是 L445 轮第二版修掉的同一个形状）。
//
//	★★ 2026-12-21（L455 轮 · 真机复核后的**关键订正**）★★
//
//	★ 队列侧**必须**再扣一道 `next_run_at <= now()` ★
//
//	—— 为什么：★ `ReviveExpiredReady`（bg/probe_queue.go）把
//	  `attempt < max_attempts` 的 'ready' 行**无限复活**（只续 TTL、不置 expired）
//	  ⇒ 211 真机实测（凭据 99023）：★ **813 行** ready、★ 其中 **779 行**在
//	    **深度退避中**（`next_run_at` 在未来几十分钟到几小时后）
//	  ⇒ ★ 若把它们全算成「占用」⇒ 占用读数 **922**（实测）
//	    ⇒ ★ 而闸值是 20 ⇒ ★ **该凭据的闸被永久压成假**
//	    ⇒ ★ **它一个探针都再也探不了** ⇒ ★ 该凭据的绑定永远回不来
//	      （永久不可路由）—— ★ 这正是 L445 轮「僵尸行把闸永久压成假」的**同族缺陷**
//	        在**新一层**上的复现（那一轮修的是泵侧与恢复侧，本层是新面）。
//	  ⇒ ★ 加 `next_run_at <= now()`（只算**到期可取**的行）后
//	    ⇒ ★ 占用读数 **922 → 72**（★ 同一次实测 ★）
//	    ⇒ ★ 剩下的 72 ＝ **57 轮已执行** ＋ 1 行到期可取 ＋ 14 行在飞
//	      ⇒ ★ 主体仍是**已执行的轮数** ⇒ ★ 这才是闸真正要钳的那个量 ★
//	★ ⇒ ★ 一句话：**「已发 ＋ 已排（到期可取）」才是占用；
//	  「已发 ＋ 已排（含深度退避中的僵尸）」是 backlog，不是占用** ★
//	★ ⇒ ★ 排期面（`node_probe_state`）**绝不能**算进来
//	  —— 它只记「排过」，★ 而一个凭据的 backlog 可以是几千行
//	  ⇒ ★ 把 backlog 当占用 ⇒ ★ 闸会把自己锁死。
const probeExecutionRateSQL = `
	SELECT
	    (SELECT COUNT(*) FROM node_probe_runs
	     WHERE credential_id = $1
	       AND started_at > now() - make_interval(secs => $2))
	  + (SELECT COUNT(*) FROM credential_probe_queue
	     WHERE credential_id = $1
	       AND status IN ('ready', 'running')
	       AND expires_at > now()
	       AND next_run_at <= now())`

// probeExecutionRateGateTotal 统计被**执行面**凭据级速率闸挡下的探针。
//
// ★ source 标签与入队面同名 ⇒ 看板上可以按 source 区分
//
//	「入队时被挡」与「执行时被挡」★
var probeExecutionRateGateTotal = promauto.NewCounterVec(
	prometheus.CounterOpts{
		Name: "llmgw_probe_execution_rate_gate_total",
		Help: "Probe executions skipped by the per-credential execution-side probe rate gate, by source.",
	},
	[]string{"source"},
)

// probeExecutionRateDeferTotal 统计被闸挡下后**推后**的队列行。
var probeExecutionRateDeferTotal = promauto.NewCounterVec(
	prometheus.CounterOpts{
		Name: "llmgw_probe_execution_rate_defer_total",
		Help: "Probe queue rows deferred because the per-credential execution-side probe rate gate was saturated, by source.",
	},
	[]string{"source"},
)

// probeExecutionRateOK 判断该凭据在最近窗口内是否还有探针配额。
//
// ★ 读不到 ⇒ **放行**（fail-open）★ —— 度量失败不该阻塞恢复。
func (s *ProbeService) probeExecutionRateOK(ctx context.Context, credID int) bool {
	if s == nil {
		return true
	}
	query := s.executionRateQuery()
	if query == nil {
		return true
	}
	rows, err := query.Query(ctx, probeExecutionRateSQL, credID,
		int(probeExecutionRateWindow.Seconds()))
	if err != nil {
		slog.Warn("probe_service: execution-side credential rate gate read failed, allowing probe",
			"credential_id", credID, "error", err)
		return true
	}
	defer rows.Close()
	used := 0
	if rows.Next() {
		if err := rows.Scan(&used); err != nil {
			slog.Warn("probe_service: execution-side credential rate gate scan failed, allowing probe",
				"credential_id", credID, "error", err)
			return true
		}
	} else {
		// ★ 一行都没有 ⇒ 读不到 ⇒ 放行 ★
		return true
	}
	if err := rows.Err(); err != nil {
		slog.Warn("probe_service: execution-side credential rate gate iterate failed, allowing probe",
			"credential_id", credID, "error", err)
		return true
	}
	return used < probeExecutionRateCap
}

// executionRateQuery 返回执行面速率闸的读接口。
//
// ★ 生产走共享 DB（跨副本天然成立）★；测试注入 mock。
func (s *ProbeService) executionRateQuery() nodeProbeQueryDB {
	if s == nil {
		return nil
	}
	if s.executionRateQueryFn != nil {
		return s.executionRateQueryFn
	}
	if s.queue != nil && s.queue.db != nil {
		return s.queue.db
	}
	if s.worker != nil {
		return s.worker.executionRateQuery()
	}
	return nil
}

// deferExecutionRateGatedTask 把被执行面闸挡下的队列行**推后**。
//
// ★ 为什么是「推后」而不是「置 failed」★
//
//	★ 置 failed = 判这个对「探过了、没成功」⇒ 它会**永久失去**
//	  credential_recovery 的重入机会 ⇒ 该凭据的绑定永远回不来
//	  （永久不可路由）—— 这正是 L445 轮「僵尸行把闸永久压成假」的同族缺陷。
//	★ 推后 = 「这一轮不探，下个窗口再来」⇒ **恢复语义不变**
//	  （与 deferScopeSkippedRow / deferCredentialRateGatedRow 同形：
//	    只动排期面，不碰计数与错误字段）。
//
// ★ 不消耗 attempt ★
//
//	被闸挡下的行 attempt **不变** ⇒ 它不会因为「没探成」而往 attempt=5 走
//	⇒ ⇒ **直接掐断本轮定位到的那条「attempt=5 无限自续」链**
//	（6h 窗口 attempt=5 占 99.5%）。
func (s *ProbeService) deferExecutionRateGatedTask(ctx context.Context, task ProbeQueueTask) {
	if s == nil || s.queue == nil {
		return
	}
	tag, err := s.queue.DeferByID(ctx, task.ID, task.LeaseToken, probeExecutionRateWindow)
	if err != nil {
		slog.Warn("probe_service: execution-side credential rate gate defer failed",
			"credential_id", task.CredentialID, "model", task.RawModel, "error", err)
		return
	}
	if tag > 0 {
		probeExecutionRateDeferTotal.WithLabelValues(task.Source).Inc()
		slog.Info("probe_service: execution-side credential rate gate deferred task",
			"credential_id", task.CredentialID, "model", task.RawModel,
			"source", task.Source,
			"defer_seconds", int(probeExecutionRateWindow.Seconds()),
			"cap", probeExecutionRateCap)
	}
}

// executionRateGateReasonCode 是「被执行面速率闸挡下」的结果标识。
//
// ★ 它是**队列消费者**判定「这一行是被闸挡下、不是探完了失败」的**唯一依据**
//
//	（bg/probe_queue_worker.go#completeNodeProbe）★
//
// ⇒ ⇒ 必须是一个**稳定串**（不能随版本变），且**不得**与其它 reason_code 撞。
var executionRateGateReasonCode = "credential_execution_rate_cap"

// executionRateGateDeferredResult 返回「被闸挡下」时给队列消费者的结果。
//
// ★ Status=ProbeQueueReady + NextRunAt=未来 ⇒ 消费者会把它**留在队列里**
//
//	（re-arm 而不是终态）⇒ 恢复语义不变 ★
//
// ★ ReasonCode 让看板能区分「被闸挡下」与「真探完了失败」★
func executionRateGateDeferredResult(now time.Time) ProbeQueueResult {
	next := now.Add(probeExecutionRateWindow)
	return ProbeQueueResult{
		Status:     ProbeQueueReady,
		ReasonCode: executionRateGateReasonCode,
		NextRunAt:  &next,
	}
}

// probeExecutionRateGateSourceBlocked 判断该来源是否受执行面闸约束。
//
// ★ 只挡批量来源（periodic / credential_recovery / selfcheck）★
//
//	—— request_failure（业务信号）与 admin（人工动作）不挡。
func probeExecutionRateGateSourceBlocked(source string) bool {
	return probeSourceIsBulk(source)
}
