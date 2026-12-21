package bg

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/pashagolub/pgxmock/v4"

	ursmv2 "github.com/kaixuan/llm-gateway-go/domains/ursm/v2"
	ursmv2api "github.com/kaixuan/llm-gateway-go/domains/ursm/v2/api"
)

// fakeUrsmlState 是 reconciler 对 URSM v2 视图/写入面的替身。
// 视图按 seed 顺序返回预置 NodeView，写侧记录 ApplyProbeForTenant 调用。
type fakeUrsmlState struct {
	mode    ursmv2api.RolloutMode
	ready   bool
	views   []ursmv2api.NodeView
	viewErr error
	seen    []ursmv2.CandidateSeed

	applied  []ursmv2api.ProbeOutcome
	tenants  []string
	applyErr error
}

func (f *fakeUrsmlState) Mode() ursmv2api.RolloutMode { return f.mode }

func (f *fakeUrsmlState) Ready(ctx context.Context) bool { return f.ready }

func (f *fakeUrsmlState) FilterAndScoreReady(ctx context.Context, seeds []ursmv2.CandidateSeed, ready bool) ([]ursmv2api.NodeView, error) {
	f.seen = seeds
	if f.viewErr != nil {
		return nil, f.viewErr
	}
	if f.views != nil {
		return f.views, nil
	}
	// T4 缺键语义：键不存在 ⇒ Available=false。views 未预置时按 seed 逐个
	// 合成不可用视图，与生产读路径对缺失键的判定一致。
	out := make([]ursmv2api.NodeView, len(seeds))
	for i, s := range seeds {
		out[i] = viewFor(s, false)
	}
	return out, nil
}

func (f *fakeUrsmlState) ApplyProbeForTenant(ctx context.Context, tenant string, p ursmv2api.ProbeOutcome) error {
	f.applied = append(f.applied, p)
	f.tenants = append(f.tenants, tenant)
	return f.applyErr
}

// seedHealthyRows 让 pgxmock 返回 (tenant, credential_id, raw_model_name, provider_id) 四列。
func seedHealthyRows(mock pgxmock.PgxPoolIface, rows [][]any) {
	expect := mock.ExpectQuery("SELECT DISTINCT").
		WithArgs(ursmHealthyReconcileLimit, ursmHealthyRequestTenantLookbackHours)
	out := pgxmock.NewRows([]string{"tenant_id", "credential_id", "raw_model_name", "provider_id"})
	for _, r := range rows {
		out = out.AddRow(r[0], r[1], r[2], r[3])
	}
	expect.WillReturnRows(out)
}

func viewFor(seed ursmv2.CandidateSeed, available bool) ursmv2api.NodeView {
	return ursmv2api.NodeView{
		ProviderID:   seed.ProviderID,
		CredentialID: seed.CredentialID,
		RawModel:     seed.RawModel,
		TenantID:     seed.TenantID,
		Available:    available,
	}
}

// TestUrsmlHealthyReconcileRewritesUnavailableHealthyPairs 是核心判据：
// DB 健康且视图判不可用的对，必须经 ApplyProbeForTenant(success=true) 修复。
// 驱动入口是 reconcileOnce（与生产同层），不是包装函数。
func TestUrsmlHealthyReconcileRewritesUnavailableHealthyPairs(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	seedHealthyRows(mock, [][]any{
		{"default", 62, "glm-5.3", 32},
		{"default", 63, "gpt-6-astra", 36},
	})
	state := &fakeUrsmlState{mode: ursmv2api.ModeAuthoritative, ready: true}
	r := NewUrsmlHealthyKeyReconciler(state, mock)
	r.reconcileOnce(context.Background())

	if len(state.applied) != 2 {
		t.Fatalf("expected 2 probe-grade writes, got %d", len(state.applied))
	}
	// 写入必须是成功语义（available=1），修复的是 view 判死的对。
	for i, p := range state.applied {
		if !p.Success {
			t.Errorf("write %d: Success=false, want true", i)
		}
	}
	if state.tenants[0] != "default" || state.tenants[1] != "default" {
		t.Errorf("tenants = %v, want all default", state.tenants)
	}
}

// TestUrsmlHealthyReconcileNoOpWhenViewHealthy：视图全绿时必须零写入。
// 变异验证锚点：把 reconcileOnce 的 Available 过滤删掉（每 tick 全量重写）
// 会让本测试变红。
func TestUrsmlHealthyReconcileNoOpWhenViewHealthy(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	seedHealthyRows(mock, [][]any{{"default", 62, "glm-5.3", 32}})
	state := &fakeUrsmlState{
		mode:  ursmv2api.ModeAuthoritative,
		ready: true,
		views: []ursmv2api.NodeView{{Available: true}},
	}
	r := NewUrsmlHealthyKeyReconciler(state, mock)
	r.reconcileOnce(context.Background())

	if len(state.applied) != 0 {
		t.Fatalf("expected 0 writes when all views healthy, got %d", len(state.applied))
	}
}

// TestUrsmlHealthyReconcileNeverWritesUnverifiedPairs：只有 DB 返回的对才有资格
// 被写。视图读到的 seed 集合必须与 DB 健康集合一致 —— 这是 T4 fail-closed
// 不被本 reconciler 打穿的判据。
func TestUrsmlHealthyReconcileNeverWritesUnverifiedPairs(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	seedHealthyRows(mock, [][]any{{"default", 62, "glm-5.3", 32}})
	state := &fakeUrsmlState{mode: ursmv2api.ModeAuthoritative, ready: true}
	r := NewUrsmlHealthyKeyReconciler(state, mock)
	r.reconcileOnce(context.Background())

	if len(state.seen) != 1 || state.seen[0].CredentialID != 62 || state.seen[0].RawModel != "glm-5.3" {
		t.Fatalf("seeds seen by view = %+v, want exactly the DB-healthy pair", state.seen)
	}
}

// TestUrsmlHealthyReconcileSkipsClosedGate：ready 门关着时（recovery 持有命名空间）
// 既不读视图也不写 —— 写会与 bootstrap/recovery 打架。
// ★ 判据必须真的能失败：这里播种了健康行；若门检查被绕过，流程会走到视图读
//
//	（seen 非空）并产生写入（变异验证以此变红）。
func TestUrsmlHealthyReconcileSkipsClosedGate(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	seedHealthyRows(mock, [][]any{{"default", 62, "glm-5.3", 32}})
	state := &fakeUrsmlState{mode: ursmv2api.ModeAuthoritative, ready: false}
	r := NewUrsmlHealthyKeyReconciler(state, mock)
	r.reconcileOnce(context.Background())

	if len(state.applied) != 0 {
		t.Fatalf("writes behind a closed gate: %d", len(state.applied))
	}
	if state.seen != nil {
		t.Fatalf("view read behind a closed gate: %d seeds", len(state.seen))
	}
}

// TestUrsmlHealthyReconcileSkipsEmptyTenantInAuthoritative：authoritative 模式
// 校验 seed.TenantID 非空；空租户对必须被跳过而不是让整轮失败。
func TestUrsmlHealthyReconcileSkipsEmptyTenantInAuthoritative(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	seedHealthyRows(mock, [][]any{
		{"", 71, "claude-opus-5", 59},
		{"default", 62, "glm-5.3", 32},
	})
	state := &fakeUrsmlState{mode: ursmv2api.ModeAuthoritative, ready: true}
	r := NewUrsmlHealthyKeyReconciler(state, mock)
	r.reconcileOnce(context.Background())

	if len(state.seen) != 1 || state.seen[0].CredentialID != 62 {
		t.Fatalf("seeds = %+v, want only the non-empty-tenant pair", state.seen)
	}
}

// TestUrsmlHealthyReconcileViewErrorIsContainable：视图读失败不允许产生任何写入，
// 也不允许 panic 外溢（下一 tick 重试）。
func TestUrsmlHealthyReconcileViewErrorIsContainable(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	seedHealthyRows(mock, [][]any{{"default", 62, "glm-5.3", 32}})
	state := &fakeUrsmlState{
		mode:    ursmv2api.ModeAuthoritative,
		ready:   true,
		viewErr: errors.New("redis timeout"),
	}
	r := NewUrsmlHealthyKeyReconciler(state, mock)
	r.reconcileOnce(context.Background())

	if len(state.applied) != 0 {
		t.Fatalf("writes after a view read error: %d", len(state.applied))
	}
}

// TestUrsmlHealthyReconcileDisabledBySettings：interval <= 0 时 Start 必须
// 空转（运维 kill switch），不能留下任何 goroutine 或写入。
func TestUrsmlHealthyReconcileDisabledBySettings(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	state := &fakeUrsmlState{mode: ursmv2api.ModeAuthoritative, ready: true}
	r := newUrsmlHealthyKeyReconcilerWithInterval(state, mock, 0)
	if r.interval != 0 {
		t.Fatalf("interval = %v, want 0 (disabled)", r.interval)
	}
	r.Start(context.Background()) // must not panic / not write
	if len(state.applied) != 0 {
		t.Fatalf("disabled reconciler wrote %d times", len(state.applied))
	}
	// 负值同样折叠为 0（禁用哨兵），而不是按字面值跑。
	r2 := newUrsmlHealthyKeyReconcilerWithInterval(state, mock, -5*time.Second)
	if r2.interval != 0 {
		t.Fatalf("negative interval = %v, want 0", r2.interval)
	}
}

// TestUrsmlHealthyReconcilePairsViewsByIdentity — 2026-11-29（节点无感切换轮）。
//
// 生产读路径 FilterAndScoreReady 返回前会按分数排序视图（manager.go scoreAndSort），
// 所以 views 与 seeds 不同序。上面的 fake 恒按 seed 顺序回视图，正是这一点让
// 「按下标配对」的缺陷在判据全绿的情况下在生产上从未生效（211 实证：每分钟恒定
// repaired=62，与 62 个无键的 DB 健康对个数相同——一轮都没修对过）。
//
// 本判据预置一份**乱序**视图（身份齐全），断言：
//   - 被修的恰是「视图判不可用」的那两对（按身份）；
//   - 视图健康的节点一次都不被写（修前它会顶替别人被写）；
//   - 身份缺失/不在候选集的视图不写（宁可不修，不许错配）。
func TestUrsmlHealthyReconcilePairsViewsByIdentity(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	// DB 顺序（pairs 下标）：A=62/glm-5.3, B=63/gpt-6-astra, C=64/claude-opus-5
	seedHealthyRows(mock, [][]any{
		{"default", 62, "glm-5.3", 32},
		{"default", 63, "gpt-6-astra", 36},
		{"default", 64, "claude-opus-5", 36},
	})
	// 视图按分数排序后的顺序：C（健康）、B（缺键 ⇒ 不可用）、A（不可用）。
	// 修前按下标配对：i=0 C 健康 ⇒ 跳过；i=1 写 pairs[1]=B（碰巧对）；
	// i=2 写 pairs[2]=C（错：C 是健康的，真正缺键的 A 永远得不到修复）。
	sorted := []ursmv2api.NodeView{
		{ProviderID: 36, CredentialID: 64, RawModel: "claude-opus-5", TenantID: "default", Available: true},
		{ProviderID: 36, CredentialID: 63, RawModel: "gpt-6-astra", TenantID: "default", Available: false},
		{ProviderID: 32, CredentialID: 62, RawModel: "glm-5.3", TenantID: "default", Available: false},
		// 归属不了的视图：身份缺失 / 不在 DB 健康集合里。
		{Available: false},
		{ProviderID: 99, CredentialID: 999, RawModel: "not-verified", TenantID: "default", Available: false},
	}
	state := &fakeUrsmlState{mode: ursmv2api.ModeAuthoritative, ready: true, views: sorted}
	r := NewUrsmlHealthyKeyReconciler(state, mock)
	r.reconcileOnce(context.Background())

	if len(state.applied) != 2 {
		t.Fatalf("expected exactly 2 probe-grade writes (the two pairs whose OWN view is unavailable), got %d: %+v",
			len(state.applied), state.applied)
	}
	got := map[string]bool{}
	for _, p := range state.applied {
		if !p.Success {
			t.Errorf("write %+v: Success=false, want true", p)
		}
		got[p.RawModel] = true
	}
	for _, m := range []string{"glm-5.3", "gpt-6-astra"} {
		if !got[m] {
			t.Errorf("pair %q is unavailable in its own view but was NOT repaired (index pairing wrote the wrong node)", m)
		}
	}
	if got["claude-opus-5"] {
		t.Error("healthy pair claude-opus-5 was written — views are paired with pairs by index, not by identity")
	}
	if got["not-verified"] {
		t.Error("a pair outside the DB-verified set was written — T4 fail-closed must not be punched through")
	}
	for _, tenant := range state.tenants {
		if tenant != "default" {
			t.Errorf("tenant = %q, want default", tenant)
		}
	}
}

// TestUrsmlHealthyReconcileCoversRequestSideTenants — 2026-12-21（URSM 对齐
// 时延轮，211 glimmer_1_5 首跳事故）。
//
// 请求侧租户（api key 所属 tenant）可以走另一个租户名下的健康凭据：211
// 实测 tenant quota-e2e-20261216 使用 credential 99561（credentials.tenant_id
// = 'default'）调用 glimmer_1_5。URSM 节点键按 (tenant, credential, model)
// 分片，只修凭据属主租户的键会让请求侧租户的键在 7h TTL 后消失，下一跳
// 被权威视图判 Available=false。本判据钉住：候选集含请求侧租户时，两个
// 租户的不可用视图都必须按各自 tenant 经 ApplyProbeForTenant 修复。
func TestUrsmlHealthyReconcileCoversRequestSideTenants(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	seedHealthyRows(mock, [][]any{
		{"default", 99561, "glimmer_1_5", 114618},
		{"quota-e2e-20261216", 99561, "glimmer_1_5", 114618},
	})
	state := &fakeUrsmlState{mode: ursmv2api.ModeAuthoritative, ready: true}
	r := NewUrsmlHealthyKeyReconciler(state, mock)
	r.reconcileOnce(context.Background())

	if len(state.applied) != 2 {
		t.Fatalf("expected 2 probe-grade writes across both tenants, got %d", len(state.applied))
	}
	gotTenants := map[string]int{}
	for i, tenant := range state.tenants {
		gotTenants[tenant]++
		if state.applied[i].CredentialID != 99561 || state.applied[i].RawModel != "glimmer_1_5" || !state.applied[i].Success {
			t.Errorf("write %d = %+v (tenant %q), want cred=99561 model=glimmer_1_5 success=true", i, state.applied[i], tenant)
		}
	}
	for _, tenant := range []string{"default", "quota-e2e-20261216"} {
		if gotTenants[tenant] != 1 {
			t.Errorf("tenant %q repaired %d times, want 1 (tenants=%v)", tenant, gotTenants[tenant], state.tenants)
		}
	}
}

// TestHealthyCandidateSQLIncludesRequestSideTenantArm pins the SQL shape that
// makes the request-side tenant discovery work without weakening the health
// gates: recent successful session turns (hot + parent arms) feed the
// request-side arm, scoped by a parameterized lookback window.
func TestHealthyCandidateSQLIncludesRequestSideTenantArm(t *testing.T) {
	sql := healthyCandidateSQL()
	for _, want := range []string{
		"recent_request_tenants",
		"session_turns_hot",
		"FROM session_turns",
		"rl.success = TRUE",
		"$2::int * interval '1 hour'",
		"JOIN recent_request_tenants rp",
		"cmb.available = TRUE",
		"LIMIT $1",
	} {
		if !strings.Contains(sql, want) {
			t.Errorf("healthyCandidateSQL missing %q\nSQL:\n%s", want, sql)
		}
	}
	if !strings.Contains(sql, "COALESCE(c.tenant_id, '') AS owner_tenant") {
		t.Error("healthyCandidateSQL must keep the credential-owner tenant arm")
	}
}
