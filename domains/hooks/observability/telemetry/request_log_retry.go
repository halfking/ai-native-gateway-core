package telemetry

// 2026-12-28（Phase 12 ⑤ · full L7 `missing_request_log=4` 收口）：
// request_log 写入在共享 PG 过载时会在 5s 写超时上失败（context deadline
// exceeded）。旧行为只有「失败即写 fallback 文件」一条路：账务有
// billing_retry_queue 自动补扣，request_log 没有对应补写路径 ⇒ 4 条
// 已完成扣费的请求在 request_logs/session_turns 里永久缺失（4 条记录
// 实测留在 211 的 sessions-2026-12-26.jsonl.gz fallback 文件里从未回放）。
//
// 本文件补上内存退避重试：persistRequestLog 失败（且 fallback 文件仍照旧
// 写入保底）后把 entry 放进有界重试队列，按 2s→4s→…→2min 退避重试最多
// 10 次（约 10 分钟窗口，覆盖实测 4.5 分钟的 DB 过载恢复时长）。重试成功
// 走 persistRequestLog 的正常成功路径（触发 onPersisted 钩子、释放正文）；
// 耗尽、队列满淘汰、重复键都计入 telemetry_request_log_retry_total 并有
// 限频 WARN —— 不静默丢。
//
// 边界：degraded 模式下 persistRequestLog 本身写 fallback 文件并返回 nil，
// 不进入重试队列（降级恢复走既有 fallback 文件回放路径）；本队列只覆盖
// 「DB 未判降级但单次写超时/报错」的瞬态失败。

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

const (
	requestLogRetryMaxAttempts  = 10
	requestLogRetryMaxPending   = 1024
	requestLogRetryBaseDelay    = 2 * time.Second
	requestLogRetryMaxDelay     = 2 * time.Minute
	requestLogRetryIdleWait     = time.Hour
	requestLogRetryDegradedWait = 5 * time.Second
)

var requestLogRetryTotal = promauto.NewCounterVec(prometheus.CounterOpts{
	Name: "telemetry_request_log_retry_total",
	Help: "In-memory retry outcomes for failed request_log persistence (outcome=success|exhausted|dropped|replaced). The durable fallback file is still written on the original failure; retries recover transient PG timeouts without operator replay.",
}, []string{"outcome"})

func init() {
	for _, outcome := range []string{"success", "exhausted", "dropped", "replaced"} {
		requestLogRetryTotal.WithLabelValues(outcome)
	}
}

type requestLogRetryItem struct {
	key      string
	entry    *RequestLogEntry
	attempts int
	nextAt   time.Time
}

func requestLogRetryKey(entry *RequestLogEntry) string {
	return entry.RequestID + ":" + string(entry.Op)
}

// enqueueRequestLogRetry schedules a failed request_log entry for background
// retry. The same request_id:op replaces the previous pending item (newest
// payload wins) so repeated failures for one request never pile up.
func (c *Client) enqueueRequestLogRetry(entry *RequestLogEntry) {
	if c == nil || entry == nil || entry.RequestID == "" {
		return
	}
	key := requestLogRetryKey(entry)
	item := &requestLogRetryItem{
		key:    key,
		entry:  entry,
		nextAt: time.Now().Add(requestLogRetryBaseDelay),
	}
	c.retryMu.Lock()
	replaced := false
	for i, pending := range c.retryPending {
		if pending.key == key {
			c.retryPending[i] = item
			replaced = true
			break
		}
	}
	if replaced {
		requestLogRetryTotal.WithLabelValues("replaced").Inc()
	} else {
		if len(c.retryPending) >= requestLogRetryMaxPending {
			dropped := c.retryPending[0]
			c.retryPending = append(c.retryPending[:0], c.retryPending[1:]...)
			requestLogRetryTotal.WithLabelValues("dropped").Inc()
			slog.Warn("telemetry request log retry queue full; oldest failed entry dropped (fallback file retains it)",
				"request_id", dropped.entry.RequestID, "op", dropped.entry.Op, "capacity", requestLogRetryMaxPending)
		}
		c.retryPending = append(c.retryPending, item)
	}
	c.retryMu.Unlock()
	if c.retryNotify != nil {
		select {
		case c.retryNotify <- struct{}{}:
		default:
		}
	}
}

// takeDueRequestLogRetryItem pops the first due retry item, if any. The item
// is removed while the attempt runs outside the lock; a concurrent enqueue
// for the same key becomes a fresh item that supersedes a failed requeue.
func (c *Client) takeDueRequestLogRetryItem(now time.Time) *requestLogRetryItem {
	c.retryMu.Lock()
	defer c.retryMu.Unlock()
	for i, item := range c.retryPending {
		if !item.nextAt.After(now) {
			c.retryPending = append(c.retryPending[:i], c.retryPending[i+1:]...)
			return item
		}
	}
	return nil
}

// nextRequestLogRetryWait returns how long until the earliest pending retry,
// or requestLogRetryIdleWait when the queue is empty.
func (c *Client) nextRequestLogRetryWait(now time.Time) time.Duration {
	c.retryMu.Lock()
	defer c.retryMu.Unlock()
	if len(c.retryPending) == 0 {
		return requestLogRetryIdleWait
	}
	earliest := c.retryPending[0].nextAt
	for _, item := range c.retryPending[1:] {
		if item.nextAt.Before(earliest) {
			earliest = item.nextAt
		}
	}
	wait := earliest.Sub(now)
	if wait < 100*time.Millisecond {
		wait = 100 * time.Millisecond
	}
	return wait
}

func requestLogRetryBackoff(attempts int) time.Duration {
	delay := requestLogRetryBaseDelay
	for i := 1; i < attempts && delay < requestLogRetryMaxDelay; i++ {
		delay *= 2
	}
	if delay > requestLogRetryMaxDelay {
		delay = requestLogRetryMaxDelay
	}
	return delay
}

// isDuplicateKeyError reports SQLSTATE 23505. An insert retry that hits the
// unique request_id key means the row already exists (e.g. the timed-out
// first attempt committed on the server) — treat it as durable, not failed.
func isDuplicateKeyError(err error) bool {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return false
	}
	return pgErr.Code == "23505"
}

// requestLogAlreadyPersisted 判定「该 request_id 的账本行是不是已经在库里」。
//
// ★ 2026-12-29（12h 修订审计轮）★：重放 INSERT 前的幂等判据。
//
//	口径与仓内既有口径一致（★ 见 client.go 里 standalone-usage 的 EXISTS 判定 ★）：
//	**冷热两张表都查**（★ usage_ledger_hot 与 usage_ledger ★）——分区维护会把
//	行从热表搬走 ⇒ 只查热表会漏判 ⇒ 漏判就会插出重复计费行。
//	★ 无 DB 时（★ db==nil ★）⇒ 返回 (false, nil) ⇒ 走原路径（★ 不改变行为 ★）。
func (c *Client) requestLogAlreadyPersisted(requestID string) (bool, error) {
	if c == nil {
		return false, nil
	}
	db := c.requestLogDatabase()
	if db == nil {
		return false, nil
	}
	ctx, cancel := context.WithTimeout(c.writeContext(), 5*time.Second)
	defer cancel()
	var recorded bool
	err := db.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM usage_ledger_hot WHERE request_id = $1)
		    OR EXISTS (SELECT 1 FROM usage_ledger WHERE request_id = $1)
	`, requestID).Scan(&recorded)
	if err != nil {
		return false, err
	}
	return recorded, nil
}

// finishRequestLogRetryAsPersisted 收尾「重试时发现行已在库」的两条短路分支
// （存在性探针命中 / INSERT 返回 23505 判重）。
//
// ★ 2026-12-29 24h 审计轮 ★：12h 修订的短路分支直接 `return nil`，跳过了
// `persistRequestLog` 成功尾巴里的 `firePersistedHooks` ＋ `releaseBodies`
// （client.go:1329-1342）⇒ 对于「首次 INSERT 超时但服务端其实已提交」的请求，
// 行虽在库，但下游（session v2 mirror / live stream SSE / stats / route
// incident / body size tracker / attachment mirror）**永远收不到终态信号**，
// 且 entry 的三份正文常驻内存。这里补齐与正常成功路径一致的收尾
// （hook 语义本就是「至少一次、幂等」：同一请求的 INSERT/UPDATE 两次成功
// 各 fire 一次，镜像侧用 ON CONFLICT + COALESCE(NULLIF(...)) 单调富化）。
//
// SessionV2WriteRequired 的置位口径与 insertRequestLog 一致：探测隔离条目为
// false、其余按 `Op != RequestLogStandaloneUsage`（insertRequestLog 只在
// 成功路径上置位；短路时没跑到那里，必须显式补上，否则 sessionv2mirror 的
// 门 `if !entry.SessionV2WriteRequired && !shadowWriteEnabled()` 会直接跳过）。
func (c *Client) finishRequestLogRetryAsPersisted(entry *RequestLogEntry) {
	if entry == nil {
		return
	}
	if shouldIsolateProbeEntry(entry) {
		entry.SessionV2WriteRequired = false
	} else {
		entry.SessionV2WriteRequired = entry.Op != RequestLogStandaloneUsage
	}
	c.firePersistedHooks(entry)
	entry.releaseBodies()
}

// attemptRequestLogRetry performs one retry; it returns the item to requeue
// when another attempt is scheduled, or nil when the item is resolved.
func (c *Client) attemptRequestLogRetry(item *requestLogRetryItem) *requestLogRetryItem {
	if item == nil || item.entry == nil {
		return nil
	}
	if c.stopped.Load() || c.degraded.Load() {
		// Keep the item for a later pass (Stop drops the queue naturally;
		// degraded mode replays via the fallback file instead).
		item.nextAt = time.Now().Add(requestLogRetryDegradedWait)
		return item
	}
	// ★ 2026-12-29（12h 修订审计轮；同日 24h 审计轮复核修正）★：
	//	**重放前的存在性判据统一放在 `persistRequestLog` 之前**。
	//
	//	★ 为什么必须前置（★ 24h 审计轮 PROVEN ★）★：
	//	  · INSERT：已在库 ⇒ **不重放**（否则插出同 request_id 的重复行：唯一索引
	//	    是 (request_id, ts)，ts=now() 每次不同 ⇒ 下面「23505 判重」在 INSERT
	//	    路径上**不可达**；同事务的 api_keys 计数会再加一次 ⇒ 重复计费）。
	//	    ★ 探针本身失败时**不再盲目 fall-through 重放**：那样同样会制造重复
	//	    计费行 ⇒ 改为按失败退避重试（fail-closed，宁延迟不重复）。
	//	  · UPDATE：`updateRequestLog` 对「命中 0 行」**刻意**返回 nil（契约由
	//	    TestUpdateRequestLog_MissingRowDoesNotFallBackToInsert 钉住）⇒ 而
	//	    `persistRequestLog` 在 `err==nil` 的**那一刻**就 `firePersistedHooks`
	//	    ＋ `releaseBodies`（client.go:1329-1342）。若把复核放在调用**之后**：
	//	    UPDATE 命中 0 行 ⇒ 行不存在却先发出了「已落库」hook（session v2
	//	    mirror / live stream SSE / stats / route incident 全都会收到，且每次
	//	    重试都会重复 fire 一次）⇒ 上游缺陷②的「假成功信号」**并未被堵住** ⇒
	//	    必须前置：行不在（或探针失败）⇒ 不调用 persistRequestLog ⇒ 不发
	//	    hook、不发 UPDATE，直接退避重试（INSERT 落地后即可命中）。
	//	  · 其余 op（例如旧条目 Op 为空）：保持原路径。
	//
	//	★ 口径 ★：查**冷热两张表**（★ usage_ledger_hot 与 usage_ledger ★）——
	//	分区维护会把行搬走，只查热表会漏判。★ 成本 ★：只放在重试路径上。
	var err error
	switch item.entry.Op {
	case RequestLogInsert:
		recorded, checkErr := c.requestLogAlreadyPersisted(item.entry.RequestID)
		if checkErr != nil {
			slog.Warn("telemetry request log retry existence check failed; deferring replay",
				"request_id", item.entry.RequestID, "error", checkErr)
			err = fmt.Errorf("request log insert retry existence check failed: %w", checkErr)
			break
		}
		if recorded {
			c.finishRequestLogRetryAsPersisted(item.entry)
			requestLogRetryTotal.WithLabelValues("success").Inc()
			slog.Info("telemetry request log retry found existing row; treated as persisted",
				"request_id", item.entry.RequestID, "attempts", item.attempts+1)
			return nil
		}
		err = c.persistRequestLog(item.entry)
	case RequestLogUpdate:
		recorded, checkErr := c.requestLogAlreadyPersisted(item.entry.RequestID)
		if checkErr != nil {
			slog.Warn("telemetry request log update retry existence check failed; deferring update",
				"request_id", item.entry.RequestID, "error", checkErr)
			err = fmt.Errorf("request log update retry existence check failed: %w", checkErr)
			break
		}
		if !recorded {
			err = fmt.Errorf("request log update matched no row (request_id=%s)", item.entry.RequestID)
			break
		}
		err = c.persistRequestLog(item.entry)
	default:
		err = c.persistRequestLog(item.entry)
	}
	if err == nil {
		requestLogRetryTotal.WithLabelValues("success").Inc()
		slog.Info("telemetry request log retry succeeded",
			"request_id", item.entry.RequestID, "op", item.entry.Op, "attempts", item.attempts+1)
		return nil
	}
	if item.entry.Op == RequestLogInsert && isDuplicateKeyError(err) {
		c.finishRequestLogRetryAsPersisted(item.entry)
		requestLogRetryTotal.WithLabelValues("success").Inc()
		slog.Info("telemetry request log retry found existing row; treated as persisted",
			"request_id", item.entry.RequestID, "attempts", item.attempts+1)
		return nil
	}
	item.attempts++
	if item.attempts >= requestLogRetryMaxAttempts {
		requestLogRetryTotal.WithLabelValues("exhausted").Inc()
		slog.Warn("telemetry request log retry exhausted; durable copy remains in fallback file",
			"request_id", item.entry.RequestID, "op", item.entry.Op,
			"attempts", item.attempts, "error", err)
		return nil
	}
	delay := requestLogRetryBackoff(item.attempts)
	item.nextAt = time.Now().Add(delay)
	if item.attempts <= 2 || item.attempts%3 == 0 {
		slog.Warn("telemetry request log retry failed; will retry",
			"request_id", item.entry.RequestID, "op", item.entry.Op,
			"attempts", item.attempts, "retry_in", delay.Round(time.Second), "error", err)
	}
	return item
}

// requeueRequestLogRetry puts a failed item back unless a newer item with the
// same key was enqueued while the attempt was running.
func (c *Client) requeueRequestLogRetry(item *requestLogRetryItem) {
	if item == nil {
		return
	}
	c.retryMu.Lock()
	defer c.retryMu.Unlock()
	for _, pending := range c.retryPending {
		if pending.key == item.key {
			return // newer entry supersedes this attempt's snapshot
		}
	}
	if len(c.retryPending) >= requestLogRetryMaxPending {
		requestLogRetryTotal.WithLabelValues("dropped").Inc()
		slog.Warn("telemetry request log retry queue full; requeued entry dropped (fallback file retains it)",
			"request_id", item.entry.RequestID, "op", item.entry.Op, "capacity", requestLogRetryMaxPending)
		return
	}
	c.retryPending = append(c.retryPending, item)
}

func (c *Client) requestLogRetryWorker() {
	defer c.wg.Done()
	timer := time.NewTimer(requestLogRetryIdleWait)
	defer timer.Stop()
	for {
		select {
		case <-c.done:
			return
		default:
		}
		var wait time.Duration
		if c.degraded.Load() {
			wait = requestLogRetryDegradedWait
		} else if item := c.takeDueRequestLogRetryItem(time.Now()); item != nil {
			if requeue := c.attemptRequestLogRetry(item); requeue != nil {
				c.requeueRequestLogRetry(requeue)
			}
			continue
		} else {
			wait = c.nextRequestLogRetryWait(time.Now())
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(wait)
		select {
		case <-c.done:
			return
		case <-c.retryNotify:
		case <-timer.C:
		}
	}
}
