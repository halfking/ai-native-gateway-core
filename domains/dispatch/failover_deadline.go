package dispatch

import (
	"fmt"
	"log/slog"
	"time"
)

// failover_deadline.go — 2026-12-22（L460／第 329 轮 · R-1 裁决：新增整轮
// failover 总时长预算，默认 120s，热配置 llmgw_dispatch_failover_deadline_ms）。
//
// 口径：一次请求的 failover「一轮」是**整请求**口径，不是按节点/按模型各算。
// 总预算从请求到达（ReqStageArrived，回退 EnqueuedAt）起算，覆盖同节点重试
// 等待、凭据切换、容量等待与模型级兜底。预算耗尽 ⇒ 立即终态，并且**保留
// 真实上游错误 kind**（不得改写成合成的 deadline kind）。
//
// 0 = 关闭预算（保留旧的无界行为）；到达时间缺失（测试构造的字面量请求）
// 也不启用预算，避免把零时间误判成「早已超时」。

// failoverDeadlineFor returns the request's failover wall-clock deadline.
// Zero time means disabled (knob <= 0) or unknown arrival time.
func (p *Pipeline) failoverDeadlineFor(qr *QueuedRequest) time.Time {
	if p == nil || qr == nil {
		return time.Time{}
	}
	ms := p.config().FailoverDeadlineMS
	if ms <= 0 {
		return time.Time{}
	}
	start := qr.ReqStageTime(ReqStageArrived)
	if start.IsZero() {
		start = qr.EnqueuedAt
	}
	if start.IsZero() {
		return time.Time{}
	}
	return start.Add(time.Duration(ms) * time.Millisecond)
}

// failoverDeadlineExceeded reports whether the request's failover round has
// no wall-clock budget left at now.
func (p *Pipeline) failoverDeadlineExceeded(qr *QueuedRequest, now time.Time) bool {
	return p.failoverDeadlineBlocks(qr, now)
}

// failoverDeadlineBlocks reports whether reaching wakeAt (zero = now) would
// exhaust the request's failover deadline. Continuation sites use it to reject
// a retry/switch/capacity wait that would only start after the budget is gone.
func (p *Pipeline) failoverDeadlineBlocks(qr *QueuedRequest, wakeAt time.Time) bool {
	deadline := p.failoverDeadlineFor(qr)
	if deadline.IsZero() {
		return false
	}
	if wakeAt.IsZero() {
		wakeAt = time.Now()
	}
	return !wakeAt.Before(deadline)
}

// lastFailureOutcome returns the concrete outcome of the request's most
// recent upstream failure (real err + ErrorKind / HTTPStatus / answerless
// flag), falling back to the failover marker's bounded diagnostics and then
// to the plain no-route sentinel for never-routed requests. Used by terminal
// sites that no longer hold the triggering outcome (retry-due, capacity wait,
// dispatch re-entry, model change landing on an all-tried model).
func lastFailureOutcome(qr *QueuedRequest) ForwardOutcome {
	if qr != nil && qr.lastFailure.Err != nil {
		return qr.lastFailure
	}
	out := ForwardOutcome{Err: ErrNoRoute}
	if qr != nil {
		out.ErrorKind = qr.LastFailover.ErrorKind
		out.HTTPStatus = qr.LastFailover.HTTPStatus
	}
	return out
}

// terminateOnFailoverDeadline ends a request whose whole-round wall-clock
// budget is exhausted. The real upstream error kind is preserved; the cause
// is wrapped in the aggregate ExhaustedError like every other terminal that
// made attempts. Answerless requests keep the answerless terminal envelope.
func (p *Pipeline) terminateOnFailoverDeadline(qr *QueuedRequest, out ForwardOutcome) {
	if qr == nil {
		return
	}
	metricFailover.WithLabelValues("failover_deadline").Inc()

	kind := firstNonEmpty(out.ErrorKind, qr.LastFailover.ErrorKind)
	if kind == "" && out.Err != nil {
		kind = classifyError(out.Err)
	}
	terminal := out
	terminal.ErrorKind = kind
	if terminal.Err == nil {
		terminal.Err = ErrNoRoute
	}
	if terminal.AnswerlessTerminal {
		metricAnswerlessTerminal.WithLabelValues(qr.resolvedModel()).Inc()
		terminal.Err = fmt.Errorf("%w: %w", ErrAnswerlessTerminal, exhaustedTerminal(qr, terminal.Err))
	} else {
		terminal.Err = exhaustedTerminal(qr, terminal.Err)
	}

	elapsedMS := int64(-1)
	if start := qr.ReqStageTime(ReqStageArrived); !start.IsZero() {
		elapsedMS = time.Since(start).Milliseconds()
	} else if !qr.EnqueuedAt.IsZero() {
		elapsedMS = time.Since(qr.EnqueuedAt).Milliseconds()
	}
	slog.Warn("dispatch: failover deadline reached, ending request",
		"request_id", qr.ID,
		"model", qr.resolvedModel(),
		"error_kind", kind,
		"attempts", qr.AttemptCount,
		"elapsed_ms", elapsedMS,
		"deadline_ms", p.config().FailoverDeadlineMS)
	p.complete(qr, terminal)
}
