// provider/candidate_tenant_scope_test.go —— ★ 租户口径共享件的三道钉（2026-12-05 L350 轮）
//
// ★ 被钉的缺陷（S06 实测复现）：零候选出口给客户端回 403 permission_error，
// ★ 响应体 cause="provider_not_in_tenant"、message 说「这些供应商属于另一个租户」——
// ★ 而被指的供应商**就在请求自己的租户里**（mock 栈四家 mock-vendor-* 全是
// ★ providers.tenant_id='default'）⇒ **假归因**。
//
// ★ 根因是两条 SQL 对「请求租户为空」的处理不一致：
// ★   · 候选 SQL：空租户回落成 'default' ⇒ 照样拿到那 4 条 offer；
// ★   · 归因 SQL：不回落 ⇒ 谓词「p_tenant_id IS DISTINCT FROM 空串」对 'default' 恒真
// ★     ⇒ 「其他租户」闸把**全部** offer 算进去 ⇒ 命中数最大 ⇒ 排到主因。
//
// ★ 三道钉的分工：
// ★   ① 纯函数钉：空租户 ⇒ 'default'（与候选 SQL 逐字一致）。
// ★   ② 结构钉：候选 SQL 与归因 SQL **引用同一份**租户可用性判定 ⇒ 口径不可能分叉。
// ★   ③ 真库语义钉：跑**真实的归因 SQL**，断言「default 租户的 offer 不被算成其他租户」
// ★      ——★ 改前必红（命中数 2 vs 期望 1）⇒ 门有牙。
package provider

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// fakeDiagQuerier 记录传给归因 SQL 的参数，并回一行零值。
type fakeDiagQuerier struct {
	sql  string
	args []any
}

func (f *fakeDiagQuerier) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	f.sql = sql
	f.args = args
	return fakeDiagRow{}
}

// fakeDiagRow 把扫描目标全部置零。
//
// ★ 2026-12-09（L421 轮）修：归因 SQL 的终端投影里多了一列 **int64**
// ★ （transient_cooldown_recover_at_unix）⇒ 旧写法只认 *int ⇒ 这道门
// ★ **从 L421 起就一直是红的**（"unexpected scan target *int64"）★
// ★ ⇒ 本轮顺手收口本车道自己的债（不是对侧的车道债）。
type fakeDiagRow struct{}

func (fakeDiagRow) Scan(dest ...any) error {
	for _, d := range dest {
		switch p := d.(type) {
		case *int:
			*p = 0
		case *int64:
			*p = 0
		default:
			return fmt.Errorf("unexpected scan target %T", d)
		}
	}
	return nil
}

// TestDiagnoseEmptyCandidatesNormalizesTenantArg —— ★ 确定性钉：
// 传进**归因 SQL** 的租户参数必须是**回落后**的租户。
//
// ★ 为什么这道门不可省：★ 回落发生在**调用查询之前** ⇒ ★ 若只能靠真库腿验，
// ★ CI 上多半 skip ⇒ ★ 「把回落那一行删掉」这个变异就抓不到（★ 门会变成假门 ★）。
// ★ 这里用假 querier 记录实参 ⇒ ★ 回落被**逐字**钉住、★ 且确定性、★ 零依赖。
func TestDiagnoseEmptyCandidatesNormalizesTenantArg(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", "default"},
		{"default", "default"},
		{"acme", "acme"},
		{"tenant-x", "tenant-x"},
	}
	for _, c := range cases {
		q := &fakeDiagQuerier{}
		if _, err := diagnoseEmptyCandidatesWith(context.Background(), q, "M", c.in); err != nil {
			t.Fatalf("diagnose(tenant=%q): %v", c.in, err)
		}
		if len(q.args) != 2 {
			t.Fatalf("参数个数 = %d, want 2（模型名 ＋ 租户）", len(q.args))
		}
		got, ok := q.args[1].(string)
		if !ok {
			t.Fatalf("租户参数类型 = %T, want string", q.args[1])
		}
		if got != c.want {
			t.Errorf("传进归因 SQL 的租户参数 = %q, want %q", got, c.want)
		}
		if model, ok := q.args[0].(string); !ok || model != "m" {
			t.Errorf("模型参数 = %v, want 小写化后的 \"m\"", q.args[0])
		}
	}
}

// TestNormalizeCandidateTenant —— 纯函数钉：空租户回落成 'default'。
//
// ★ 「只判空串」是**刻意**的：候选 SQL 原来的回落就是「空串才回落」，
// ★ 这里逐字复制 ⇒ 诊断与候选 SQL 不会因为回落范围不同而**再次**分叉。
func TestNormalizeCandidateTenant(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", "default"},
		{"default", "default"},
		{"acme", "acme"},
		{"tenant-x", "tenant-x"},
		{" ", " "}, // 不 trim：与候选 SQL 既有回落逐字一致
		{"Default", "Default"},
	}
	for _, c := range cases {
		if got := normalizeCandidateTenant(c.in); got != c.want {
			t.Errorf("normalizeCandidateTenant(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestCandidateTenantScopeSharedByCandidateAndDiag —— 结构钉：
// 候选 SQL 与归因 SQL 必须引用**同一份**租户可用性判定。
//
// ★ 为什么是结构钉而不是逐字比对：逐字比对会被无意义的空格/换行改动打碎；
// ★ 这里钉的是**引用关系**——★ 任何人只改一边（改候选 SQL 的租户规则却不改归因，
// ★ 或反过来），本门当场红 ⇒ 「口径分叉」从靠自觉变成机器拦得住。
func TestCandidateTenantScopeSharedByCandidateAndDiag(t *testing.T) {
	candidateSQL := candidateQuerySQL()
	if !strings.Contains(candidateSQL, candidateTenantUsableSQL) {
		t.Errorf("候选 SQL 未引用共享租户判定 %q ⇒ 租户口径分叉了", candidateTenantUsableSQL)
	}
	if !strings.Contains(emptyCandidateBreakdownSQL, candidateDiagTenantUsableSQL) {
		t.Errorf("归因 SQL 未引用共享租户判定 %q ⇒ 租户口径分叉了", candidateDiagTenantUsableSQL)
	}
	// ★ 两条形态必须**同形**（只差列名：候选用 p.tenant_id，归因用 CTE 投影的 p_tenant_id）
	// ★ ⇒ 「各自写一条」在机器上立刻可见，而不是靠人眼比对。
	if want := strings.ReplaceAll(candidateTenantUsableSQL, "p.tenant_id", "p_tenant_id"); candidateDiagTenantUsableSQL != want {
		t.Errorf("归因侧租户判定 = %q，与候选侧 %q 不同形 ⇒ 两处口径可能已经分叉",
			candidateDiagTenantUsableSQL, candidateTenantUsableSQL)
	}
	// ★ 共享件本身必须与候选 SQL 的**既有文本逐字一致** ⇒ 拼接不得改动查询文本
	// ★ （改动会让服务端已缓存的执行计划失效 ⇒ 一次改写波及全量候选查询）。
	if want := "(p.tenant_id = $2 OR p.tenant_id = 'default')"; candidateTenantUsableSQL != want {
		t.Errorf("共享租户判定 = %q, want %q（候选 SQL 的既有文本不得被改写）",
			candidateTenantUsableSQL, want)
	}
	if !strings.Contains(candidateSQL, "(p.tenant_id = $2 OR p.tenant_id = 'default')") {
		t.Errorf("候选 SQL 的租户子句文本发生了变化 ⇒ 查询文本被改动（执行计划会失效）")
	}
	// ★ 归因 SQL 的「其他租户」闸必须**取反**共享判定，而不是另写一条谓词。
	if !strings.Contains(emptyCandidateBreakdownSQL, "NOT COALESCE") {
		t.Errorf("归因 SQL 的租户闸未对共享判定取反 ⇒ 可能又分叉出一条独立口径")
	}
	// ★ ★ PostgreSQL 解析坑的钉（2026-12-05 实测）：COALESCE 的第一个实参带**顶层 OR**
	// ★ ★ 时必须**再包一层括号** ⇒ 文本形态是 COALESCE( (可用性判定), FALSE )。
	// ★ ★ 少一层 ⇒ 解析器在逗号处报 `syntax error at or near ","`
	// ★ ★ （LOCATION: scanner_yyerror，词法器级错误，**不是**语法结构错 ⇒ 极难定位）。
	if !strings.Contains(emptyCandidateBreakdownSQL, "NOT COALESCE((") {
		t.Errorf("归因 SQL 的租户闸缺双层括号 ⇒ PostgreSQL 会在逗号处报 scanner 错（实测踩过）")
	}
	if strings.Contains(emptyCandidateBreakdownSQL, "p_tenant_id IS DISTINCT FROM $2") {
		t.Errorf("归因 SQL 仍用旧谓词 p_tenant_id IS DISTINCT FROM $2 ⇒ 未落共享判定")
	}
}

// TestEmptyCandidateBreakdownTenantGate_RealDB —— 真库语义钉：
// 「default 租户的 offer」在**任何**请求租户下都**不是**「其他租户」
// （候选 SQL 的共享租户规则：请求租户 **或** 'default' 都算可用）。
//
// ★ 破坏性：会在目标库里建/删隔离 schema gw_tenant_scope_test。
// ★ 因此只在库名含 "itgate_"（本仓一次性库约定）时运行，其它库一律跳过。
// ★ 需要 TEST_DATABASE_URL。
func TestEmptyCandidateBreakdownTenantGate_RealDB(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set — 租户闸语义需要在真库上验（SQL 谓词无法用 mock 验）")
	}
	if !strings.Contains(dsn, "/itgate_") {
		t.Skip("refusing to create/drop schema objects outside a disposable itgate_* database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close) // drop the test schema before closing its pool

	if _, err := pool.Exec(ctx, `DROP SCHEMA IF EXISTS gw_tenant_scope_test CASCADE`); err != nil {
		t.Fatalf("drop stale schema: %v", err)
	}
	if _, err := pool.Exec(ctx, `CREATE SCHEMA gw_tenant_scope_test`); err != nil {
		t.Fatalf("create schema: %v", err)
	}
	t.Cleanup(func() {
		cctx, ccancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer ccancel()
		_, _ = pool.Exec(cctx, `DROP SCHEMA IF EXISTS gw_tenant_scope_test CASCADE`)
	})

	// ★ 归因 SQL 用的是**未限定**表名 ⇒ 必须让 search_path 指向隔离 schema。
	// ★ 用同一连接（Acquire）持有 session 状态 ⇒ 不会串到别的连接上。
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `SET search_path TO gw_tenant_scope_test`); err != nil {
		t.Fatalf("set search_path: %v", err)
	}

	// ★ 只建归因 SQL 真正读到的列（少一列就会当场报 42703 ⇒ 夹具不会悄悄漂移）。
	if _, err := conn.Exec(ctx, `
		CREATE TABLE providers (
			id int PRIMARY KEY, tenant_id text, enabled boolean, manual_disabled boolean,
			base_url text, protocol text);
		CREATE TABLE credentials (
			id int PRIMARY KEY, provider_id int, status text, lifecycle_status text,
			quota_state text, manual_disabled boolean, health_status text,
			availability_state text, availability_recover_at timestamptz);
		CREATE TABLE credential_model_bindings (
			id int PRIMARY KEY, provider_model_id int, available boolean,
			unavailable_reason text, unavailable_recover_at timestamptz);
		CREATE TABLE provider_models (id int PRIMARY KEY, available boolean);
		CREATE TABLE node_probe_state (
			credential_id int, raw_model_name text, last_direct_ok boolean,
			next_retry_at timestamptz, last_err_code text);
		CREATE TABLE models_canonical (id int PRIMARY KEY, canonical_name text);
		CREATE TABLE model_aliases (raw_name text, canonical_id int, status text);
		CREATE TABLE model_offers (
			id int PRIMARY KEY, credential_id int, canonical_id int,
			canonical_raw_name text, standardized_name text, unavailable_reason text,
			raw_model_name text);

		-- 供应商 A：共享的 'default' 租户（候选 SQL 视其对任何请求都可用）
		INSERT INTO providers VALUES (1, 'default', true, false, 'http://a', 'openai-completions');
		-- 供应商 B：第三方租户
		INSERT INTO providers VALUES (2, 'tenant-x', true, false, 'http://b', 'openai-completions');
		INSERT INTO credentials VALUES (10, 1, 'active', 'active', 'ok', false);
		INSERT INTO credentials VALUES (20, 2, 'active', 'active', 'ok', false);
		INSERT INTO models_canonical VALUES (1, 'm');
		-- 两条同名 offer：一条挂 default 租户的供应商，一条挂第三方租户的供应商
		INSERT INTO model_offers VALUES (100, 10, 1, 'm', 'm', NULL);
		INSERT INTO model_offers VALUES (200, 20, 1, 'm', 'm', NULL);
	`); err != nil {
		t.Fatalf("create fixtures: %v", err)
	}

	run := func(t *testing.T, tenantArg string) EmptyCandidateBreakdown {
		t.Helper()
		var b EmptyCandidateBreakdown
		row := conn.QueryRow(ctx, emptyCandidateBreakdownSQL, "m", tenantArg)
		if err := row.Scan(emptyCandidateScanTargets(&b)...); err != nil {
			t.Fatalf("diagnose(tenant=%q): %v", tenantArg, err)
		}
		return b
	}

	// ★ ① 第三方租户的 offer **是**「其他租户」（闸本身必须还会响，否则闸就没了）。
	bOther := run(t, "default")
	if bOther.OffersTotal != 2 {
		t.Fatalf("offers_total = %d, want 2（夹具不对）", bOther.OffersTotal)
	}
	if bOther.BlockedByProviderTenant != 1 {
		t.Errorf("blocked_by_provider_tenant = %d, want 1（只有 tenant-x 那条算其他租户）",
			bOther.BlockedByProviderTenant)
	}
	// ★ ② ★ 核心断言：★ 空租户与 'default' 租户必须**同结果** ⇒ 回落真的生效。
	// ★   改前（不回落）：空租户下 'default' 的那条也被算成「其他租户」⇒ 计数 2 ⇒ 红。
	bEmpty := run(t, "")
	if bEmpty.BlockedByProviderTenant != bOther.BlockedByProviderTenant {
		t.Errorf("空租户的租户闸命中数 = %d，而 'default' 租户 = %d ⇒ 空租户没有按候选 SQL 同口径回落",
			bEmpty.BlockedByProviderTenant, bOther.BlockedByProviderTenant)
	}
	// ★ ③ 对第三方租户发请求：'default' 租户的供应商**仍然可用**（共享租户）
	// ★    ⇒ 它不该被算成「其他租户」⇒ 命中数仍只有 tenant-x 那条。
	bThird := run(t, "acme")
	if bThird.BlockedByProviderTenant != 1 {
		t.Errorf("租户 'acme' 下的租户闸命中数 = %d, want 1（'default' 是共享租户，不算其他租户）",
			bThird.BlockedByProviderTenant)
	}
}
