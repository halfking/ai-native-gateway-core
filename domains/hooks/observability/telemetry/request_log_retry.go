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
	// ★ 2026-12-29（12h 修订审计轮）★：**重放 INSERT 之前先判「这行是不是已经
	//	在库里了」**（★ 否则重放会制造重复计费行 ★）。
	//
	//	背景：下面那条「23505 判重」分支在 INSERT 路径上**不可达**——目标表
	//	`usage_ledger_hot` 的唯一索引是 (request_id, ts)
	//	（sql/migrations/startup/344_usage_ledger_hot_independence.sql:32）
	//	而 ts 取 now() ⇒ 每次插入的 ts 都不同 ⇒ **不冲突** ⇒ 重放会插出
	//	**同 request_id 的重复行**；且同事务里的 api_keys 计数
	//	（client.go 的 api_keys UPDATE 段）会**再加一次**
	//	⇒ total_requests / tokens / cost 双加 ⇒ 重复计费。
	//
	//	★ 口径 ★：查**冷热两张表**（★ usage_ledger_hot 与 usage_ledger ★）——
	//	分区维护会把行搬走，只查热表会漏判；判据与同文件既有的
	//	standalone-usage 幂等分支（client.go 的 EXISTS 判定）同款。
	//	★ 成本口径 ★：只放在**重试路径**上（★ 不进正常写入路径 ★）⇒
	//	正常请求的写账本往返次数不变。
	if item.entry.Op == RequestLogInsert {
		recorded, checkErr := c.requestLogAlreadyPersisted(item.entry.RequestID)
		if checkErr == nil && recorded {
			requestLogRetryTotal.WithLabelValues("success").Inc()
			slog.Info("telemetry request log retry found existing row; treated as persisted",
				"request_id", item.entry.RequestID, "attempts", item.attempts+1)
			return nil
		}
		if checkErr != nil {
			slog.Warn("telemetry request log retry existence check failed; falling through to replay",
				"request_id", item.entry.RequestID, "error", checkErr)
		}
	}
	err := c.persistRequestLog(item.entry)
	if err == nil {
		// ★ 2026-12-29（12h 修订审计轮）★：**UPDATE 重放要复核「行真的在」**。
		//	背景：updateRequestLog 对「UPDATE 命中 0 行」**刻意**不判错
		//	（★ 契约由 TestUpdateRequestLog_MissingRowDoesNotFallBackToInsert
		//	钉住 ★）⇒ 而 INSERT 与 UPDATE 是**两个独立队列条目**
		//	（key=reqID:op）⇒ 若 INSERT 仍在退避、UPDATE 先到期 ⇒ UPDATE
		//	命中 0 行却返回 nil ⇒ 旧判据把它当「成功」⇒ ① 终态
		//	tokens/cost/latency **永久丢失**（条目被丢弃）；②
		//	persistRequestLog 随后 fire persisted hooks ⇒ 下游收到一个
		//	**从未落库**的「成功」信号。
		//	★ 口径 ★：0 行 ⇒ **不算成功** ⇒ 继续退避重试（★ INSERT 落地后
		//	UPDATE 就能命中 ★）；INSERT 也没了 ⇒ 两边各自耗尽 ⇒ 落回
		//	**fallback 文件**这条既有保底（★ 不静默丢 ★）。
		if item.entry.Op == RequestLogUpdate {
			recorded, checkErr := c.requestLogAlreadyPersisted(item.entry.RequestID)
			if checkErr != nil {
				slog.Warn("telemetry request log retry persistence check failed; treating as not persisted",
					"request_id", item.entry.RequestID, "op", item.entry.Op, "error", checkErr)
			} else if !recorded {
				err = fmt.Errorf("request log update matched no row (request_id=%s)", item.entry.RequestID)
			}
		}
	}
	if err == nil {
		requestLogRetryTotal.WithLabelValues("success").Inc()
		slog.Info("telemetry request log retry succeeded",
			"request_id", item.entry.RequestID, "op", item.entry.Op, "attempts", item.attempts+1)
		return nil
	}
	if item.entry.Op == RequestLogInsert && isDuplicateKeyError(err) {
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
