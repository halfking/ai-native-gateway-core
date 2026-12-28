package dispatch

import (
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"
)

// DispatchNoticeKind is the closed vocabulary of client-visible dispatch
// progress events (架构优化 v6 G-Ⅲ, docs/架构优化v6/08-dispatch-executor-loop.md
// §R5). Notices ride the pre-stream `: thinking:` SSE comment channel so they
// never enter the conversation content.
type DispatchNoticeKind string

const (
	// NoticeKindRetry reports a same-credential retry was scheduled.
	NoticeKindRetry DispatchNoticeKind = "retry"
	// NoticeKindNodeSwitch reports a switch to a sibling credential.
	NoticeKindNodeSwitch DispatchNoticeKind = "node_switch"
	// NoticeKindModelSwitch reports a model change.
	NoticeKindModelSwitch DispatchNoticeKind = "model_switch"
	// NoticeKindQueued reports a capacity wait (all lanes saturated).
	NoticeKindQueued DispatchNoticeKind = "queued"
	// NoticeKindScheduled reports a scheduled request parked/due.
	NoticeKindScheduled DispatchNoticeKind = "scheduled"
)

// DispatchNotice is the structured payload handed to QueuedRequest.
// OnDispatchNotice on every requeue/schedule site. The executor bridges it to
// the handler's thinking-frame writer (params.OnNodeJump). Callbacks must be
// non-blocking: they run on dispatcher/failover goroutines.
type DispatchNotice struct {
	Kind      DispatchNoticeKind `json:"kind"`
	Message   string             `json:"message"`
	ErrorKind string             `json:"error_kind,omitempty"`
	// RetryAt / WaitHint describe the next execution window for waiting
	// notices (retry/queued/scheduled). Zero when not applicable.
	RetryAt  time.Time `json:"retry_at,omitempty"`
	WaitHint string    `json:"wait_hint,omitempty"`
	// From*/To* carry the routing transition for switch notices.
	FromModel        string `json:"from_model,omitempty"`
	ToModel          string `json:"to_model,omitempty"`
	FromCredentialID int    `json:"from_credential_id,omitempty"`
	ToCredentialID   int    `json:"to_credential_id,omitempty"`
	Vendor           string `json:"vendor,omitempty"`
	Attempt          int    `json:"attempt,omitempty"`
	Seq              int    `json:"attempt_seq,omitempty"`
}

// NextActionKind is the closed vocabulary for FailoverMarker.NextAction —
// "回队打标" (v6 G-Ⅴ): every requeue stamps what the next round will do.
// V6-W1.6 R9 extends it with the three terminal states so the journal tail
// can record how the request ended.
type NextActionKind string

const (
	NextActionRetrySameCred NextActionKind = "retry_same_cred"
	NextActionSwitchCred    NextActionKind = "switch_cred"
	NextActionSwitchModel   NextActionKind = "switch_model"
	NextActionCapacityWait  NextActionKind = "capacity_wait"
	NextActionScheduledWait NextActionKind = "scheduled_wait"
	// Terminal actions (V6-W1.6 R9): only written by complete(), never by a
	// requeue site — invariant: no journal entry follows a terminal one.
	NextActionCompleted NextActionKind = "completed"
	NextActionFailed    NextActionKind = "failed"
	NextActionCanceled  NextActionKind = "canceled"
)

// FailoverMarker summarizes the previous round's outcome plus the decided
// next action. Written under the QueuedRequest single-owner invariant at
// every requeue site; surfaced via DispatchNotice, DimensionIndex entries and
// logs so "为什么这个请求又排队了" is answerable without heap digging.
type FailoverMarker struct {
	ErrorKind    string         `json:"error_kind,omitempty"`
	HTTPStatus   int            `json:"http_status,omitempty"`
	Model        string         `json:"model,omitempty"`
	CredentialID int            `json:"credential_id,omitempty"`
	Vendor       string         `json:"vendor,omitempty"`
	NextAction   NextActionKind `json:"next_action"`
	Attempt      int            `json:"attempt,omitempty"`
	StampedAt    time.Time      `json:"stamped_at"`
}

// Each admitted retry is either picked or drained once. If that happens
// during publication, let the publisher continue it once the waiting notice
// is written. The shared scheduler never waits on a client's response writer.
type retryNoticeHandoff struct {
	mu         sync.Mutex
	publishing bool
	pending    func()

	// Owned by the publisher until finish, then by the one pickup or
	// shutdown callback. A new retry can only start after takeSlot.
	slot chan struct{}
}

// Reserve before publishing. A slow transport must not stall the shared
// picker or recursively wait for a slot still held by its own previous retry.
// At capacity, use the same fallback as a full retry heap.
func (p *Pipeline) reserveRetry(qr *QueuedRequest) bool {
	if qr.OnDispatchNotice == nil && qr.OnNodeSwitchSummary == nil {
		return true
	}
	select {
	case p.retrySlots <- struct{}{}:
		qr.retryNotice.slot = p.retrySlots
		return true
	default:
		return false
	}
}

func (h *retryNoticeHandoff) takeSlot() chan struct{} {
	slot := h.slot
	h.slot = nil
	return slot
}

func (h *retryNoticeHandoff) releaseSlot() {
	if slot := h.takeSlot(); slot != nil {
		<-slot
	}
}

func (h *retryNoticeHandoff) begin() {
	h.mu.Lock()
	h.publishing = true
	h.mu.Unlock()
}

func (h *retryNoticeHandoff) finish() {
	h.mu.Lock()
	resume := h.pending
	h.publishing, h.pending = false, nil
	h.mu.Unlock()
	if resume != nil {
		resume()
	}
}

func (h *retryNoticeHandoff) after(fn func()) {
	h.mu.Lock()
	if h.publishing {
		h.pending = fn
		h.mu.Unlock()
		return
	}
	h.mu.Unlock()
	fn()
}

// A transport callback must not abort a retry or leak a queue reservation.
func (qr *QueuedRequest) writeNotice(kind DispatchNoticeKind, write func()) {
	qr.noticeWriterMu.Lock()
	defer qr.noticeWriterMu.Unlock()
	if qr.completed.Load() || qr.abandoned.Load() {
		return
	}
	defer func() {
		if recover() != nil {
			slog.Warn("dispatch: dispatch notice callback panicked", "request_id", qr.ID, "kind", kind)
		}
	}()
	write()
}

func (qr *QueuedRequest) notifySwitchSummary(message string) {
	if qr.OnNodeSwitchSummary != nil {
		qr.writeNotice(NoticeKindNodeSwitch, func() { qr.OnNodeSwitchSummary(message) })
	}
}

// Submit must not return the transport to the caller mid-notice. Terminal
// flags have already been set, so later dequeues cannot start a new write.
func (qr *QueuedRequest) drainNoticeWriter() {
	qr.noticeWriterMu.Lock()
	qr.noticeWriterMu.Unlock()
}

// prepareNotice stamps the per-request sequence number. Call while the
// scheduling goroutine still owns qr (single-owner invariant).
func (qr *QueuedRequest) prepareNotice(notice DispatchNotice) DispatchNotice {
	// ★ 2026-12-23（12h 审计轮 F-1 修正）：★ 原子序号 —— 盖章不再要求
	//   「调用方独占 qr」这一易碎前提（请求可能已被发布给重试调度器，
	//   另一个 worker 可能同时在盖章）。
	notice.Seq = int(qr.noticeSeq.Add(1))
	return notice
}

// deliverNotice hands an already-stamped notice to the transport bridge.
// The callback may write headers, so it must finish before the next attempt.
func (qr *QueuedRequest) deliverNotice(notice DispatchNotice) {
	if qr == nil {
		return
	}
	metricDispatchNotice.WithLabelValues(string(notice.Kind)).Inc()
	if qr.OnDispatchNotice == nil {
		return
	}
	qr.writeNotice(notice.Kind, func() { qr.OnDispatchNotice(notice) })
}

// notifyDispatch prepares and delivers a notice in one step. Requires the
// caller to own qr (use prepareNotice/deliverNotice around ownership
// handoffs).
func (qr *QueuedRequest) notifyDispatch(notice DispatchNotice) {
	if qr == nil {
		return
	}
	qr.deliverNotice(qr.prepareNotice(notice))
}

// waitHint renders a human-friendly wait description for waiting notices.
func waitHint(d time.Duration) string {
	if d <= 0 {
		return "即将执行"
	}
	if d < time.Minute {
		return strconv.Itoa(int(d.Seconds())) + "s"
	}
	return d.Truncate(time.Second).String()
}

// scheduledAcceptedMessage builds the scheduled-request acceptance message.
func scheduledAcceptedMessage(dueAt time.Time) string {
	return fmt.Sprintf("定时请求已受理，将于 %s 执行…", dueAt.Format("15:04:05"))
}
