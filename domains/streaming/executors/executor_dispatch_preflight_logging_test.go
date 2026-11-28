package executors

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/kaixuan/llm-gateway-go/credentialfpslot"
	"github.com/kaixuan/llm-gateway-go/domains/credential"
	"github.com/kaixuan/llm-gateway-go/domains/dispatch"
	"github.com/kaixuan/llm-gateway-go/errorsx"
	"github.com/kaixuan/llm-gateway-go/provider"
	"github.com/redis/go-redis/v9"
)

// recordingFailureDB is an in-memory candidateFailureDB that records every
// INSERT call's arguments so tests can assert which preflight rejections
// were logged and with what kind / context. It implements the small
// candidateFailureDB interface used by CandidateFailureWriter (see
// candidate_failure_logger.go:61-63).
type recordingFailureDB struct {
	mu       sync.Mutex
	inserts  [][]any
	sqls     []string // 与 inserts 同下标：一次 LogFailure 会写候选表 + 供应商错误投影两处
	insertCh chan struct{}
}

func newRecordingFailureDB(buffer int) *recordingFailureDB {
	return &recordingFailureDB{insertCh: make(chan struct{}, buffer)}
}

func (r *recordingFailureDB) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	cp := make([]any, len(args))
	copy(cp, args)
	r.mu.Lock()
	r.inserts = append(r.inserts, cp)
	r.sqls = append(r.sqls, sql)
	r.mu.Unlock()
	select {
	case r.insertCh <- struct{}{}:
	default:
	}
	return pgconn.CommandTag{}, nil
}

// candidateFailureRows returns only the writes aimed at candidate_failure_logs_hot
// (the supplier_errors projection is a second Exec per LogFailure call).
func (r *recordingFailureDB) candidateFailureRows() [][]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out [][]any
	for i, row := range r.inserts {
		if i < len(r.sqls) && strings.Contains(r.sqls[i], "candidate_failure_logs_hot") {
			out = append(out, row)
		}
	}
	return out
}

// findInsertByKind locates the first recorded INSERT whose error_kind
// argument matches want. The arguments layout matches candidateFailureInsertSQL:
//
//	$7  = attempt_index, $8 = error_kind
func (r *recordingFailureDB) findInsertByKind(want string) ([]any, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, row := range r.inserts {
		if len(row) < 8 {
			continue
		}
		got, _ := row[7].(string)
		if got == want {
			return row, true
		}
	}
	return nil, false
}

func TestForwardForDispatch_LogsCircuitOpen(t *testing.T) {
	cm := newCircuitManagerForTest()
	limiter := newLimiterForTest()
	defer limiter.Stop()
	db := newRecordingFailureDB(4)

	// Force the breaker into StateOpen for (32, 22, "glm-5.2") so Allow()
	// returns false.
	//
	// ★ P0-a（2026-11-19 审计轮）：作用域模型分量必须与生产准入用的完全
	// 一致（candidate 的 offer 身份 = "glm-5.2"）——用整凭据作用域造熔断，
	// 准入就查不到那把 breaker ⇒ 断言会误判成「熔断没生效」。
	cm.RecordFailurePerModel(32, 22, "glm-5.2", errorsx.KindTransient)
	cm.RecordFailurePerModel(32, 22, "glm-5.2", errorsx.KindTransient)
	cm.RecordFailurePerModel(32, 22, "glm-5.2", errorsx.KindTransient)
	// Sanity: confirm the breaker is now open in-memory.
	if got := cm.GetPerModel(32, 22, "glm-5.2").State(); got != credential.StateOpen {
		t.Fatalf("breaker state = %s, want open (test setup)", got)
	}

	exec := &Executor{
		Circuit:         cm,
		Limiter:         limiter,
		FailureLogger:   &CandidateFailureWriter{pool: db},
		UpstreamTimeout: 5 * time.Second,
	}
	candidate := provider.Candidate{
		ProviderID: 32, CredentialID: 22, BaseURL: "http://upstream.invalid",
		Protocol: "openai-completions", RawModel: "glm-5.2", APIKey: "k",
		AvailabilityState: "ready", CircuitState: "open",
	}
	params := &ExecParams{
		R:           httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil),
		BodyBytes:   []byte(`{"model":"glm-5.2"}`),
		ClientModel: "glm-5.2", Model: "glm-5.2",
		RequestID: "circuit-open-test", TenantID: "default",
		UpstreamAttempts: NewUpstreamAttemptBudget(DefaultUpstreamAttemptLimit),
	}
	dctx := &dispatchCtx{
		params: params, candidates: []provider.Candidate{candidate},
		initialModel: "glm-5.2", retryPerCred: 0, tTotal: time.Now(),
	}

	out := exec.forwardForDispatch(dctx, candidate, "circuit-open-attempt", func() {}, nil)
	if out.Err == nil {
		t.Fatal("expected circuit-open error, got nil")
	}

	select {
	case <-db.insertCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for circuit-open LogFailure insert")
	}
	row, ok := db.findInsertByKind(string(errorsx.KindCircuitOpen))
	if !ok {
		t.Fatalf("no insert with kind=%s; recorded kinds = %v",
			errorsx.KindCircuitOpen, db.insertKinds())
	}
	if ctxField, _ := row[15].(string); ctxField == "" {
		// context JSON is the 16th positional arg ($16::text::jsonb in the SQL);
		// the executor passes the raw map to the writer. We don't decode the
		// blob here — the call having been made with the right kind and a
		// per-attempt latency is sufficient evidence.
		t.Fatal("context JSON missing from circuit-open insert")
	}
}

func TestForwardForDispatch_LogsRateLimitRejection(t *testing.T) {
	// Saturate every limiter slot the candidate will touch so Acquire returns
	// an error. The default 4-layer limiter has bucket sizes; the simplest
	// way to force AcquireAllNoCredLayer to fail is to attach a context that
	// is already canceled — the limiter returns ctx.Err() before consulting
	// the bucket.
	limiter := newLimiterForTest()
	defer limiter.Stop()
	db := newRecordingFailureDB(4)
	exec := &Executor{
		Circuit:         newCircuitManagerForTest(),
		Limiter:         limiter,
		FailureLogger:   &CandidateFailureWriter{pool: db},
		UpstreamTimeout: 5 * time.Second,
	}
	candidate := provider.Candidate{
		ProviderID: 32, CredentialID: 22, BaseURL: "http://upstream.invalid",
		Protocol: "openai-completions", RawModel: "glm-5.2", APIKey: "k",
		AvailabilityState: "ready", CircuitState: "closed",
	}
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	params := &ExecParams{
		R:           httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil).WithContext(canceledCtx),
		BodyBytes:   []byte(`{"model":"glm-5.2"}`),
		ClientModel: "glm-5.2", Model: "glm-5.2", RequestID: "rl-test", TenantID: "default",
		UpstreamAttempts: NewUpstreamAttemptBudget(DefaultUpstreamAttemptLimit),
	}
	dctx := &dispatchCtx{
		params: params, candidates: []provider.Candidate{candidate},
		initialModel: "glm-5.2", retryPerCred: 0, tTotal: time.Now(),
	}

	out := exec.forwardForDispatch(dctx, candidate, "rl-attempt", func() {}, nil)
	if out.Err == nil {
		t.Fatal("expected limiter-rejection error, got nil")
	}

	// The canceled-context path produces a limiter error whose message is
	// "context canceled"; the executor's preflight logging classifies it as
	// KindRateLimit (the dispatcher-side "we won't admit this request"
	// family). Verify the insert landed with that kind.
	select {
	case <-db.insertCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for limiter-rejection LogFailure insert")
	}
	if _, ok := db.findInsertByKind(string(errorsx.KindRateLimit)); !ok {
		t.Fatalf("no insert with kind=rate_limit; recorded kinds = %v", db.insertKinds())
	}
}

func TestForwardForDispatch_LogsFpSlotSaturation(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	fpMgr := credentialfpslot.New(credentialfpslot.Config{DefaultLimit: 1, Enabled: true}, rdb)
	fpLimit := 1
	// Saturate the only available slot for credential 22 with a different
	// holder, so the test request cannot acquire it.
	lease, ok := fpMgr.Acquire(t.Context(), 22, &fpLimit, "other-session", "default")
	if !ok || lease == nil {
		t.Fatal("failed to saturate fingerprint slot for fixture")
	}

	limiter := newLimiterForTest()
	defer limiter.Stop()
	db := newRecordingFailureDB(4)
	exec := &Executor{
		Circuit:         newCircuitManagerForTest(),
		Limiter:         limiter,
		FailureLogger:   &CandidateFailureWriter{pool: db},
		FpSlots:         fpMgr,
		UpstreamTimeout: 5 * time.Second,
		StreamTimeout:   10 * time.Second,
	}
	candidate := provider.Candidate{
		ProviderID: 32, CredentialID: 22, BaseURL: "http://upstream.invalid",
		Protocol: "openai-completions", RawModel: "glm-5.2", APIKey: "k",
		FpSlotLimit:       &fpLimit,
		AvailabilityState: "ready", CircuitState: "closed",
	}
	params := &ExecParams{
		R:           httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil),
		BodyBytes:   []byte(`{"model":"glm-5.2"}`),
		ClientModel: "glm-5.2", Model: "glm-5.2",
		RequestID: "fpslot-test", TenantID: "default",
		UpstreamAttempts: NewUpstreamAttemptBudget(DefaultUpstreamAttemptLimit),
	}
	dctx := &dispatchCtx{
		params: params, candidates: []provider.Candidate{candidate},
		initialModel: "glm-5.2", retryPerCred: 0, tTotal: time.Now(),
		holder: "this-session",
	}

	out := exec.forwardForDispatch(dctx, candidate, "fpslot-attempt", func() {}, nil)
	// FpSlot saturation is a *degradation*, not a hard reject — the request
	// must still proceed to the upstream call (which fails on the bogus URL).
	// The contract we lock here is the audit-trail side effect: one insert
	// with kind=fp_slot_saturated (a dedicated kind, NOT rate_limit, so the
	// gateway-side admission event does not pollute the upstream-throttling
	// bucket that feeds provider quality evaluation).
	select {
	case <-db.insertCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for fpslot LogFailure insert")
	}
	row, ok := db.findInsertByKind(string(errorsx.KindFpSlotSaturated))
	if !ok {
		t.Fatalf("no insert with kind=fp_slot_saturated; recorded kinds = %v", db.insertKinds())
	}
	// Arg index 8 is error_message; arg 15 is the JSON context blob. We
	// can decode the context if we want to verify rejection_type, but a
	// positive kind match is sufficient to lock the contract.
	_ = row
	_ = out
}

func TestForwardForDispatch_LogsKeyRotationExhausted(t *testing.T) {
	// Note: credential.KeyRotator.EnsureCred short-circuits when count <= 1
	// (single-key credential always uses the primary, no rotation). To force
	// ResolveKey to actually run the "all keys exhausted" branch we have to
	// register at least 2 keys (primary + one extra) and mark both terminal.
	kr := credential.NewKeyRotator()
	kr.EnsureCred(22, 2) // primary at index 0, extra at index 1
	kr.RecordKeyFailure(22, 0, errorsx.KindAuthRevoked)
	kr.RecordKeyFailure(22, 1, errorsx.KindAuthRevoked)
	if !kr.AllKeysInvalid(22) {
		t.Fatalf("key rotator setup wrong: AllKeysInvalid(22) = false; ResolveKey(22, -1) = %d", kr.ResolveKey(22, -1))
	}

	limiter := newLimiterForTest()
	defer limiter.Stop()
	db := newRecordingFailureDB(4)
	exec := &Executor{
		Circuit:         newCircuitManagerForTest(),
		Limiter:         limiter,
		FailureLogger:   &CandidateFailureWriter{pool: db},
		UpstreamTimeout: 5 * time.Second,
		StreamTimeout:   10 * time.Second,
	}
	candidate := provider.Candidate{
		ProviderID: 32, CredentialID: 22, BaseURL: "http://upstream.invalid",
		Protocol: "openai-completions", RawModel: "glm-5.2", APIKey: "primary-key",
		APIKeys:           []string{"primary-key", "extra-1", "extra-2"},
		KeyRotator:        kr,
		AvailabilityState: "ready", CircuitState: "closed",
	}
	params := &ExecParams{
		R:           httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil),
		BodyBytes:   []byte(`{"model":"glm-5.2"}`),
		ClientModel: "glm-5.2", Model: "glm-5.2",
		RequestID: "keys-exhausted-test", TenantID: "default",
		UpstreamAttempts: NewUpstreamAttemptBudget(DefaultUpstreamAttemptLimit),
	}
	dctx := &dispatchCtx{
		params: params, candidates: []provider.Candidate{candidate},
		initialModel: "glm-5.2", retryPerCred: 0, tTotal: time.Now(),
	}

	out := exec.forwardForDispatch(dctx, candidate, "keys-attempt", func() {}, nil)
	if out.Err == nil {
		t.Fatal("expected keys-exhausted error, got nil")
	}

	select {
	case <-db.insertCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for keys-exhausted LogFailure insert")
	}
	if _, ok := db.findInsertByKind(string(errorsx.KindRateLimit)); !ok {
		t.Fatalf("no insert with kind=rate_limit; recorded kinds = %v", db.insertKinds())
	}
}

// insertKinds returns the error_kind argument of every recorded insert, in
// order. Debug-only helper used in test failure messages.
func (r *recordingFailureDB) insertKinds() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, 0, len(r.inserts))
	for _, row := range r.inserts {
		if len(row) >= 8 {
			if k, ok := row[7].(string); ok {
				out = append(out, k)
			}
		}
	}
	return out
}

// TestForwardForDispatch_CircuitOpenKindSurvivesDefer — 2026-11-29（节点无感切换轮）。
//
// 端到端接上「Forward 预检拒绝 → 规划层」这一段（此前两层的判据各说各话：本文件
// 只断言日志行里有 kind=circuit_open，dispatch 包的规划层判据直接喂 ErrorKind）。
//
// 修前 forwardForDispatch 的 defer 无条件按错误消息重新分类并覆写 out.ErrorKind ⇒
// 熔断哨兵对外变成 transient ⇒ 规划层判成「可同节点重试」⇒ 在熔断打开的节点上再排
// 同节点重试。211 受控实测：一次预检拒绝后同一请求又等 9.2 秒、在同一节点上再被拒
// 一次才切到兄弟。
//
// 三条断言：
//
//	① outcome 的 kind 是 circuit_open（活过了 defer）；
//	② 把这个 outcome 原样交给 dispatch.PlanAfterFailure ⇒ 落空（＝换兄弟节点），
//	   而不是 retry_same_cred；
//	③ candidate_failure 只记一行，且 kind=circuit_open（不再有误标 transient 的重复行）。
func TestForwardForDispatch_CircuitOpenKindSurvivesDefer(t *testing.T) {
	cm := newCircuitManagerForTest()
	limiter := newLimiterForTest()
	defer limiter.Stop()
	db := newRecordingFailureDB(8)
	cm.RecordFailurePerModel(32, 22, "glm-5.2", errorsx.KindTransient)
	cm.RecordFailurePerModel(32, 22, "glm-5.2", errorsx.KindTransient)
	cm.RecordFailurePerModel(32, 22, "glm-5.2", errorsx.KindTransient)
	if got := cm.GetPerModel(32, 22, "glm-5.2").State(); got != credential.StateOpen {
		t.Fatalf("breaker state = %s, want open (test setup)", got)
	}
	exec := &Executor{
		Circuit:         cm,
		Limiter:         limiter,
		FailureLogger:   &CandidateFailureWriter{pool: db},
		UpstreamTimeout: 5 * time.Second,
	}
	candidate := provider.Candidate{
		ProviderID: 32, CredentialID: 22, BaseURL: "http://upstream.invalid",
		Protocol: "openai-completions", RawModel: "glm-5.2", APIKey: "k",
		AvailabilityState: "ready", CircuitState: "open",
	}
	params := &ExecParams{
		R:           httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil),
		BodyBytes:   []byte(`{"model":"glm-5.2"}`),
		ClientModel: "glm-5.2", Model: "glm-5.2",
		RequestID: "circuit-open-defer", TenantID: "default",
		UpstreamAttempts: NewUpstreamAttemptBudget(DefaultUpstreamAttemptLimit),
	}
	dctx := &dispatchCtx{
		params: params, candidates: []provider.Candidate{candidate},
		initialModel: "glm-5.2", retryPerCred: 0, tTotal: time.Now(),
	}

	out := exec.forwardForDispatch(dctx, candidate, "circuit-open-defer-attempt", func() {}, nil)
	if out.Err == nil {
		t.Fatal("expected circuit-open error, got nil")
	}
	// ①
	if out.ErrorKind != string(errorsx.KindCircuitOpen) {
		t.Fatalf("outcome ErrorKind = %q, want %q — the defer reclassified the preflight sentinel by message",
			out.ErrorKind, errorsx.KindCircuitOpen)
	}
	// ②：与生产同款调用（executor_dispatch.go executeViaDispatch → dispatch.move）。
	// 已选凭据只用于给决策打标签，不参与判定（dispatch 包未导出 setter；同包判据
	// 也不设置）。预算给足，证明「不同节点重试」不是因为预算不够。
	qr := dispatch.NewQueuedRequest(params.RequestID, params.TenantID, "glm-5.2", context.Background(), nil)
	qr.ResolvedModel = "glm-5.2"
	d := dispatch.PlanAfterFailure(qr, dispatch.ForwardOutcome{
		Err: out.Err, ErrorKind: out.ErrorKind, HTTPStatus: out.HTTPStatus,
	}, dispatch.DefaultConfig())
	if d.Action == dispatch.NextActionRetrySameCred {
		t.Fatalf("planner proposed a same-node retry against an open breaker: %+v", d)
	}
	if d.Action == dispatch.NextActionFailed {
		t.Fatalf("planner terminated the request on the rejected node without a sibling switch: %+v", d)
	}
	if d.Action != "" {
		t.Fatalf("planner action = %q, want fall-through (sibling switch)", d.Action)
	}
	// ③：异步写入落定后只应有一行。
	select {
	case <-db.insertCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for the circuit-open failure insert")
	}
	time.Sleep(150 * time.Millisecond) // 给可能存在的重复行留出落地时间（生产上间隔 14ms）
	// 一次 LogFailure 调用 = 候选表 1 行 + supplier_errors 投影 1 行；只数候选表。
	rows := db.candidateFailureRows()
	if got := len(rows); got != 1 {
		t.Fatalf("candidate_failure inserts = %d, want exactly 1 (kinds=%v) — the generic defer log duplicated the preflight rejection",
			got, db.insertKinds())
	}
	if row := rows[0]; row[7] != string(errorsx.KindCircuitOpen) {
		t.Fatalf("logged kind = %v, want %s", row[7], errorsx.KindCircuitOpen)
	}
}
