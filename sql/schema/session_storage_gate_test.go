package schema

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

type sessionDBContract struct {
	database, pkg, testPrefix, fixture string
}

// These fixtures DROP public. Registration means proving a separate required
// runner owns them, never injecting the generic populated gate database.
func dedicatedSessionDB(name string) (sessionDBContract, bool) {
	switch name {
	case "TEST_SESSION_INGEST_DATABASE_URL":
		return sessionDBContract{"session_ingest_test", "./internal/sessionv2mirror", "TestSessionIngest", "internal/sessionv2mirror/ingest_schema_realdb_test.go"}, true
	case "TEST_SESSION_SETTINGS_DATABASE_URL":
		return sessionDBContract{"session_settings_test", "./settings", "TestSessionWriteSettings", "settings/session_write_safety_realdb_test.go"}, true
	default:
		return sessionDBContract{}, false
	}
}

type sessionGateSources struct{ generic, runner, gate, verify, fixture string }

// destructiveGuardedDB names a DSN that must **never** be injected by the
// integration-gate fact source, and which protects itself instead: the test
// skips when the variable is unset, and a runtime guard rejects any database
// that does not look like a disposable scratch/e2e library.
//
// R86 轮 introduced REPORT_E2E_TEST_DATABASE_URL when it split the shared
// TEST_DATABASE_URL / TEST_DB_URL away from the destructive reportrollup legs,
// and registered it as `dsn_exclusive` — but this gate kept its own two-entry
// switch, so it demanded the exact injection that the registry forbids.
// The red was the gate being right about the shape and wrong about the
// bookkeeping.
//
// ★ Why this cannot be folded into dedicatedSessionDB: those two own a
// **required dedicated runner** (createdb + isolation opt-in + a -run filter).
// reportrollup has no runner on purpose — the 2026-09-29 incident (~978k
// usage_facts rows deleted because a developer library was passed as a
// scratch library) is why it stays opt-in and guard-enforced rather than
// being wired into a populated gate run.
// destructiveFixture 携带各自的守卫牙齿：注册即申报「这个 fixture 用哪种
// 自守卫形态拒绝错误 DSN」，牙齿断言按形态分别落在 guard 里，不共用一把尺。
type destructiveFixture struct {
	path  string
	guard func(body string) []string
}

var destructiveGuardedDB = map[string]destructiveFixture{
	// ★ 2026-11-28（12h 审计轮 P0 修复）：「REQUEST_METRICS_TEST_DSN」曾在本表里
	//   **登记两次**——一份是 1655ad7ce9c（11-25 22:07）登记的具名守卫
	//   （requestMetricsFixtureGuardProblems，见本表下方），一份是 b7874fce72
	//   （11-25 23:51）后补的内联守卫。Go 的 map 字面量**重复键是编译错误**
	//   ⇒ sql/schema 整个测试包自 11-25 起就编译不过 ⇒ 本表承载的
	//   「破坏型夹具自守卫」门与「台账 ⊇ 本表」对账门**双双处于静默失效态**
	//   （门本身跑不起来 ⇒ 恒绿假象）。
	//   修法＝删掉后补的内联重复项，保留**具名守卫**那份：
	//     · 具名守卫是本表的既有范式（每条腿一把尺，勿共用）；
	//     · 它断言的属性是内联版的两条的超集（库名前缀守卫 + 空库守卫 +
	//       「大声失败而非跳过」守卫，三条都钉）；
	//     · 它对目标件的断言形态更稳健（分别要求三处 token，不锁死
	//       「|| 合并条件」这一写法 ⇒ 目标件日后改成两段独立 if 不会假红）。
	//   目标件当前内容已逐 token 核对，三条全部在位。
	"REQUEST_METRICS_POLL_TEST_DSN": {
		path:  "internal/metricsstore/projection_load_test.go",
		guard: requestMetricsLoadFixtureGuardProblems,
	},
	"REQUEST_METRICS_LOAD_DSN": {
		path:  "internal/metricsstore/projection_load_test.go",
		guard: requestMetricsLoadFixtureGuardProblems,
	},
	"NODE_PROBE_AUDIT_TEST_DSN": {
		path: "bg/node_probe_audit_test.go",
		guard: func(body string) []string {
			for _, token := range []string{
				`cfg.ConnConfig.Host != "127.0.0.1" && cfg.ConnConfig.Host != "localhost"`,
				`!strings.HasSuffix(cfg.ConnConfig.Database, "_test")`,
				`t.Fatal("requires a dedicated loopback *_test database")`,
				`range cfg.ConnConfig.Fallbacks`,
				`fallback.Host != "127.0.0.1" && fallback.Host != "localhost"`,
				`t.Fatal("requires loopback-only fallback hosts")`,
			} {
				if !strings.Contains(body, token) {
					return []string{"node-probe audit disposable database guard missing: " + token}
				}
			}
			return nil
		},
	},
	// These fixtures need migrated loopback databases and must check resolved PG hosts.
	"SCOPE_TEST_DATABASE_URL": {
		path: "admin/scope_report_pg_test.go",
		guard: func(body string) []string {
			history, err := os.ReadFile("../../admin/scope_history_pg_test.go")
			if err != nil {
				return []string{err.Error()}
			}
			for _, src := range []string{body, string(history)} {
				for _, token := range []string{
					`os.Getenv("SCOPE_TEST_DATABASE_URL")`, `if dsn == "" {`, `t.Skip(`,
					`pgxpool.ParseConfig(dsn)`, `!strings.HasSuffix(cfg.ConnConfig.Database, "_test")`,
					`cfg.ConnConfig.Host != "localhost" && cfg.ConnConfig.Host != "127.0.0.1"`,
					`t.Fatal("local _test database required")`, `range cfg.ConnConfig.Fallbacks`,
					`fallback.Host != "localhost" && fallback.Host != "127.0.0.1"`,
					`t.Fatal("remote fallback not permitted")`, `pgxpool.NewWithConfig(ctx, cfg)`,
				} {
					if !strings.Contains(src, token) {
						return []string{"scope fixture guard missing: " + token}
					}
				}
			}
			return nil
		},
	},
	"TEST_MAAS_PERIOD_QUOTA_DATABASE_URL": {
		path: "maas/period_quota_live_test.go",
		guard: func(body string) []string {
			for _, token := range []string{
				`pgxpool.ParseConfig(url)`,
				`require.True(t, strings.HasSuffix(cfg.ConnConfig.Database, "_test"))`,
				`require.Contains(t, []string{"127.0.0.1", "localhost", "::1"}, cfg.ConnConfig.Host)`,
				`range cfg.ConnConfig.Fallbacks`,
				`require.Contains(t, []string{"127.0.0.1", "localhost", "::1"}, fallback.Host)`,
				`cfg.MaxConns = 1`, `pgxpool.NewWithConfig(ctx, cfg)`,
			} {
				if !strings.Contains(body, token) {
					return []string{"period quota fixture guard missing: " + token}
				}
			}
			return nil
		},
	},
	"REPORT_E2E_TEST_DATABASE_URL": {
		path:  "domains/reportrollup/realdb_e2e_test.go",
		guard: reportRollupGuardProblems,
	},
	// 2026-10-31（48h 轮）：maas 月账单真库 e2e（maas/bills_realdb_test.go）。
	// ursmcheck 侧已按 dsn_exclusive 豁免登记（datasource_env_test.go），但本门
	// 的仓内扫描器同样扫到这个变量名，若不在此注册就会**反向**要求
	// `TEST_MAAS_BILLS_DATABASE_URL="$GATE_URL"` —— 恰是 R86 那次「门对形状
	// 判得对、台账记错边」的第三次重演。它的自守卫形态与 reportrollup 不同：
	// 守卫是 current_database() 的 `_test` 后缀检查，配置了不合觓名 ⇒ Fatal。
	"TEST_MAAS_BILLS_DATABASE_URL": {
		path:  "maas/bills_realdb_test.go",
		guard: maasBillsGuardProblems,
	},
	// 2026-11-01（12h 审计轮）：modelcredibility rollup 真库契约腿
	// （domains/modelcredibility/store_rollup_integration_test.go）。
	// 该腿的守卫形态与 maas 同款：current_database() 的 `_test` 后缀检查 ⇒
	// 事实源统一下发的 TEST_DATABASE_URL（产品库 llm_gateway）必被拒绝 ⇒
	// 必须用专用名 TEST_MODELCREDIBILITY_ROLLUP_DATABASE_URL（已登记进
	// scripts/audit/dsn_exclusive_registry.tsv）。此处登记为「非注入车道」
	// 是为了不让本门的扫描器反向要求 `TEST_MODELCREDIBILITY_ROLLUP_DATABASE_URL="$GATE_URL"`。
	"TEST_MODELCREDIBILITY_ROLLUP_DATABASE_URL": {
		path:  "domains/modelcredibility/store_rollup_integration_test.go",
		guard: modelCredibilityRollupGuardProblems,
	},
	// 2026-11-09（模型指纹验证增强轮 / 迁移 955）：modelcredibility 被动指纹
	// 基线真库契约腿（domains/modelcredibility/store_passive_realdb_test.go）。
	// ★ 与 rollup 腿同款处置，但**只登记了共享台账、漏了本门的「非注入车道」**
	//   ⇒ 共享台账对账门（TestDestructiveDBsRegisteredInSharedDsnExclusiveTSV
	//   的 (b) 方向）报红：台账里 DB-DSN 形状的名字必须落在本门两条非注入
	//   车道之一，否则主门会反向要求 $GATE_URL 注入 ——
	//   而这条腿的守卫要求库名以 _test 结尾，注入产品库必被 Fatal 拒绝
	//   （假红），且一旦被注入就有破坏性风险 ⇒ 台账记错边，R86 形态复发。
	"TEST_MODELCREDIBILITY_PASSIVE_DATABASE_URL": {
		path:  "domains/modelcredibility/store_passive_realdb_test.go",
		guard: modelCredibilityPassiveGuardProblems,
	},
	// 2026-11-23（211 配置优化执行报告 §9.24 轮 / N4）：maas 租户预算门真库腿
	// （maas/tenant_budget_gate_realdb_test.go）。
	// ★ 守卫形态与 maasBills 同款：current_database() 的 `_test` 后缀检查 ⇒
	//   事实源统一下发的通用 DSN（产品库 llm_gateway）必被拒绝 ⇒ 必须用专用名
	//   （已登记进 scripts/audit/dsn_exclusive_registry.tsv 与
	//   scripts/ursmcheck/pg_test_env_registry.tsv）。
	// ★ 登记为「非注入车道」是为了不让本门的扫描器反向要求
	//   `TEST_MAAS_BUDGET_GATE_DATABASE_URL="$GATE_URL"`。
	"TEST_MAAS_BUDGET_GATE_DATABASE_URL": {
		path:  "maas/tenant_budget_gate_realdb_test.go",
		guard: maasBudgetGateGuardProblems,
	},
	// ★★ 2026-11-23（合并轮六 · 代上游登记）：★ 请求/会话对账集成腿
	// （domains/reconciliation/report_integration_test.go，★ 上游 aac6602ab 带进来）。
	// ★ 守卫形态与前几条**都不同** ⇒ 各自用各自的尺（★ 共用尺会让其中一条腿的
	// ★ 文案改动误伤另一条）：
	//   ★ 读 current_database() 并要求库名前缀 `reconciliation_fixture_`
	//   ★ **且** public 表数必须为 0（★ 空库要求比 maas 的 `_test` 后缀更严）
	"RECONCILIATION_TEST_DSN": {
		path:  "domains/reconciliation/report_integration_test.go",
		guard: reconciliationFixtureGuardProblems,
	},
	"REQUEST_METRICS_TEST_DSN": {
		path:  "internal/metricsstore/projection_integration_test.go",
		guard: requestMetricsFixtureGuardProblems,
	},
	// ★★ 2026-11-23（合并轮六 · 代上游登记）：★ maas 计费幂等真库腿
	// （maas/charge_idempotency_realdb_test.go，★ 上游 aac6602ab 带进来）。
	// ★ 守卫形态与 maasBills 同款（current_database() 的 `_test` 后缀）⇒
	// ★ 但 Fatal 文案不同 ⇒ 各用各的尺。
	"TEST_MAAS_CHARGE_IDEMPOTENCY_DATABASE_URL": {
		path:  "maas/charge_idempotency_realdb_test.go",
		guard: maasChargeIdempotencyGuardProblems,
	},
	// ★★ 2026-11-24（合并轮二十 · 代上游登记）：★ 请求/会话对账【安装态 schema】腿
	// （domains/reconciliation/report_integration_test.go 的
	//   TestRequestReconciliationInstallerSchema，★ 上游 aac6602ab 带进来）。
	// ★ 守卫形态与 RECONCILIATION_TEST_DSN **都不同** ⇒ 各自用各自的尺：
	//   ★ 读 current_database() 并要求库名**同时**具备前缀 `reconciliation_`
	//     与后缀 `_test`
	//   ★ ★ 它**不**要求 public 表数为 0（★ 它要读的是【已安装】的 schema，
	//     不是空库）⇒ 复用 fixture 那把尺会判错形态。
	"RECONCILIATION_INSTALLED_TEST_DSN": {
		path:  "domains/reconciliation/report_integration_test.go",
		guard: reconciliationInstalledFixtureGuardProblems,
	},
	// ★★ 2026-11-24（合并轮二十 · 代上游登记）：★ 流式对账【transport】腿
	// （domains/streaming/executors/reconciliation_transport_integration_test.go 的
	//   TestStreamingTransportRetryPreservesBothAttempts，★ 上游 aac6602ab 带进来）。
	// ★ 守卫形态第三种：库名前缀 `reconciliation_transport_fixture_`
	//   且 public 表数必须为 0（★ 它要在空库里建 canonical 迁移）⇒ 又一把尺。
	"RECONCILIATION_TRANSPORT_TEST_DSN": {
		path:  "domains/streaming/executors/reconciliation_transport_integration_test.go",
		guard: reconciliationTransportFixtureGuardProblems,
	},
}

func requestMetricsLoadFixtureGuardProblems(body string) []string {
	for _, token := range []string{
		`cfg.ConnConfig.Host != "127.0.0.1"`,
		`!strings.HasPrefix(cfg.ConnConfig.Database, "request_metrics_fixture_")`,
		`fallback.Host != "127.0.0.1"`,
		`t.Fatal("use an isolated loopback request_metrics_fixture_* database")`,
		`t.Fatal("requires loopback-only fallback hosts")`,
	} {
		if !strings.Contains(body, token) {
			return []string{"request metrics fixture guard missing: " + token}
		}
	}
	if strings.Count(body, `cfg := requestMetricsFixtureConfig(t, dsn)`) != 2 {
		return []string{"poll and load fixtures must both check the fixture configuration"}
	}
	return nil
}

// modelCredibilityPassiveGuardProblems 断言 modelcredibility 被动指纹基线真库腿的
// 自守卫仍然有牙（形态同 modelCredibilityRollupGuardProblems，但 Fatal 文案不同
// ⇒ 各用各的尺，不共用一把 —— 共用尺会让其中一条腿的文案改动误伤另一条）。
func modelCredibilityPassiveGuardProblems(body string) []string {
	var problems []string
	require := func(ok bool, property string) {
		if !ok {
			problems = append(problems, property)
		}
	}
	require(strings.Contains(body, `HasSuffix(database, "_test")`), "destructive _test-suffix guard")
	require(strings.Contains(body, `t.Fatalf("refusing to run against non-test database`), "guard fails loudly instead of skipping")
	return problems
}

// modelCredibilityRollupGuardProblems 断言 modelcredibility rollup 真库腿的
// 自守卫仍然有牙（照 maasBillsGuardProblems 的形态）。
func modelCredibilityRollupGuardProblems(body string) []string {
	var problems []string
	require := func(ok bool, property string) {
		if !ok {
			problems = append(problems, property)
		}
	}
	require(strings.Contains(body, `HasSuffix(database, "_test")`), "destructive _test-suffix guard")
	require(strings.Contains(body, `t.Fatalf("refusing mutating PostgreSQL contract test`), "guard fails loudly instead of skipping")
	return problems
}

// reportRollupGuardProblems 断言 reportrollup fixture 的自守卫仍然有牙。
func reportRollupGuardProblems(body string) []string {
	var problems []string
	require := func(ok bool, property string) {
		if !ok {
			problems = append(problems, property)
		}
	}
	// ★ Must assert the guard is **called** on the resolved DSN, not merely
	// that its definition still sits in the file. Checking for the name alone
	// is satisfied by an uncalled helper — mutation M3 removed the single call
	// site and the gate stayed green, which is precisely the regression this
	// registration exists to catch.
	require(strings.Contains(body, "func guardDestructiveE2E(") &&
		strings.Contains(body, `REPORT_E2E_ALLOW_DESTRUCTIVE`), "destructive scratch guard")
	require(regexp.MustCompile(`guardDestructiveE2E\(\s*t\s*,\s*dsn\s*\)`).MatchString(body),
		"destructive guard call site")
	return problems
}

// maasBillsGuardProblems 断言 maas fixture 的自守卫仍然有牙：守卫落在
// current_database() 的后缀检查上，且不合规是 Fatal（响亮失败）而不是静默。
func maasBillsGuardProblems(body string) []string {
	var problems []string
	require := func(ok bool, property string) {
		if !ok {
			problems = append(problems, property)
		}
	}
	require(strings.Contains(body, `HasSuffix(database, "_test")`), "destructive _test-suffix guard")
	require(strings.Contains(body, `t.Fatalf("refusing to write maas tables`), "guard fails loudly instead of skipping")
	return problems
}

// maasBudgetGateGuardProblems 断言 maas 租户预算门真库腿的自守卫仍然有牙
// （形态与 maasBillsGuardProblems 同款，但 Fatal 文案不同 ⇒ 各用各的尺 ——
// 共用尺会让其中一条腿的文案改动误伤另一条）。
func maasBudgetGateGuardProblems(body string) []string {
	var problems []string
	require := func(ok bool, property string) {
		if !ok {
			problems = append(problems, property)
		}
	}
	require(strings.Contains(body, `HasSuffix(database, "_test")`), "destructive _test-suffix guard")
	require(strings.Contains(body, `t.Fatalf("refusing to write tenant_budgets in`), "guard fails loudly instead of skipping")
	return problems
}

// maasChargeIdempotencyGuardProblems 断言 maas 计费幂等真库腿的自守卫仍然有牙
// （★ 形态与 maasBillsGuardProblems 同款：current_database() 的 `_test` 后缀
// ★ 检查；★ 但 Fatal 文案不同 ⇒ 各用各的尺 —— 共用尺会让其中一条腿的文案
// ★ 改动误伤另一条）。
func maasChargeIdempotencyGuardProblems(body string) []string {
	var problems []string
	require := func(ok bool, property string) {
		if !ok {
			problems = append(problems, property)
		}
	}
	require(strings.Contains(body, `HasSuffix(database, "_test")`), "destructive _test-suffix guard")
	require(strings.Contains(body, `t.Fatalf("refusing to write billing rows in`), "guard fails loudly instead of skipping")
	return problems
}

// reconciliationFixtureGuardProblems 断言请求/会话对账集成腿的自守卫仍然有牙
// （★ 形态比 maas 同款更严：★ 库名**前缀** `reconciliation_fixture_` **且**
// ★ public 表数必须为 0 ⇒ 它的牙是「独占的空库」⇒ 误配 DSN 时既不会写别人的
// ★ 表、也不会在半满的库上跑出假读数）。
func reconciliationFixtureGuardProblems(body string) []string {
	var problems []string
	require := func(ok bool, property string) {
		if !ok {
			problems = append(problems, property)
		}
	}
	require(strings.Contains(body, `HasPrefix(db, "reconciliation_fixture_")`), "destructive fixture-name-prefix guard")
	require(strings.Contains(body, `publicTables != 0`), "empty-database guard")
	require(strings.Contains(body, `t.Fatalf("fixture must run in its own empty reconciliation_fixture_* database`), "guard fails loudly instead of skipping")
	return problems
}

// requestMetricsFixtureGuardProblems checks that the projection test only writes to an empty fixture.
func requestMetricsFixtureGuardProblems(body string) []string {
	var problems []string
	if !strings.Contains(body, `HasPrefix(database, "request_metrics_fixture_")`) {
		problems = append(problems, "destructive fixture-name-prefix guard")
	}
	if !strings.Contains(body, `tables != 0`) {
		problems = append(problems, "empty-database guard")
	}
	if !strings.Contains(body, `t.Fatalf("expected an empty owned fixture`) {
		problems = append(problems, "guard fails loudly instead of skipping")
	}
	return problems
}

// reconciliationInstalledFixtureGuardProblems 断言「安装态 schema」腿的自守卫仍然有牙
// （★ 形态与 reconciliationFixtureGuardProblems **不同**：★ 它要求库名**同时**具备
//
//	前缀 `reconciliation_` 与后缀 `_test`，★ 且**不**要求 public 表数为 0
//	——★ 因为它要读的是【已安装】的 schema，不是空库 ⇒ ⇒ 共用一把尺会判错形态）。
func reconciliationInstalledFixtureGuardProblems(body string) []string {
	var problems []string
	require := func(ok bool, property string) {
		if !ok {
			problems = append(problems, property)
		}
	}
	require(strings.Contains(body, `HasPrefix(db, "reconciliation_")`), "destructive fixture-name-prefix guard")
	require(strings.Contains(body, `HasSuffix(db, "_test")`), "destructive _test-suffix guard")
	require(strings.Contains(body, `t.Fatal("could not verify installed fixture isolation")`), "guard fails loudly instead of skipping")
	return problems
}

// reconciliationTransportFixtureGuardProblems 断言 transport 腿的自守卫仍然有牙
// （★ 形态：库名前缀 `reconciliation_transport_fixture_` 且 public 表数必须为 0
//
//	——★ 它要在空库里建 canonical 迁移 ⇒ 又与前两把尺都不同 ⇒ 各用各的尺）。
func reconciliationTransportFixtureGuardProblems(body string) []string {
	var problems []string
	require := func(ok bool, property string) {
		if !ok {
			problems = append(problems, property)
		}
	}
	require(strings.Contains(body, `HasPrefix(database, "reconciliation_transport_fixture_")`), "destructive fixture-name-prefix guard")
	require(strings.Contains(body, `tables != 0`), "empty-database guard")
	require(strings.Contains(body, `t.Fatal("dedicated empty transport fixture required")`), "guard fails loudly instead of skipping")
	return problems
}

// destructiveGuardedDBProblems asserts the "must stay out of the fact source"
// property. Registration is only half the claim; the guard has to keep
// rejecting real databases, otherwise dropping it would silently re-open the
// destructive path while the gate stayed green. The per-fixture teeth live in
// destructiveFixture.guard; the base below is shared by every registration.
func destructiveGuardedDBProblems(name string, fixture destructiveFixture, src sessionGateSources) []string {
	var problems []string
	require := func(ok bool, property string) {
		if !ok {
			problems = append(problems, property)
		}
	}
	require(!regexp.MustCompile(regexp.QuoteMeta(name)+`="\$GATE_URL"`).MatchString(active(src.generic)),
		"shared DSN injection")
	read := func(path string) string {
		data, err := os.ReadFile("../../" + path)
		if err != nil {
			problems = append(problems, "read fixture: "+err.Error())
			return ""
		}
		return string(data)
	}
	body := read(fixture.path)
	if body == "" {
		return problems
	}
	require(strings.Contains(body, `os.Getenv("`+name+`")`), "fixture DSN consumer")
	// The skip arm is what makes "unset" the safe state.
	require(regexp.MustCompile(`(?s)os\.Getenv\("`+regexp.QuoteMeta(name)+`"\)\s*\n\s*if [^{]*\{\s*\n?\s*t\.Skip\(`).MatchString(body),
		"unset skips instead of failing open")
	return append(problems, fixture.guard(body)...)
}

func sessionStorageGateSources(t *testing.T, contract sessionDBContract, generic string) sessionGateSources {
	t.Helper()
	read := func(path string) string {
		data, err := os.ReadFile("../../" + path)
		if err != nil {
			t.Fatalf("read dedicated session gate %s: %v", path, err)
		}
		return string(data)
	}
	src := sessionGateSources{generic, "", "", "", ""}
	if contract == (sessionDBContract{}) {
		// A self-guarded destructive leg owns no dedicated runner: it has no
		// createdb, no isolation opt-in and no -run filter to prove. Reading
		// those files would assert nothing and only couple this guard to
		// unrelated scripts.
		return src
	}
	src.runner = read("scripts/audit/run-session-storage-stream.sh")
	src.gate = read("tests/session_storage_audit_gate.sh")
	src.verify = read("verify.sh")
	src.fixture = read(contract.fixture)
	return src
}

func sessionStorageGateProblems(name string, contract sessionDBContract, src sessionGateSources) []string {
	var problems []string
	require := func(ok bool, property string) {
		if !ok {
			problems = append(problems, property)
		}
	}
	// Join only shell continuations; comments and echo lines cannot satisfy an
	// anchored command check. Require execution, not a mention of the package.
	runner := strings.ReplaceAll(active(src.runner), "\\\n", " ")
	line := func(command string) string { return `(?m)^` + regexp.QuoteMeta(command) + `$` }
	create := `docker exec "$pg_id" createdb -U postgres ` + contract.database
	export := `export ` + name + `="postgres://postgres@$pg_addr/` + contract.database + `?sslmode=disable"`
	isolate := `export TEST_SESSION_INGEST_ISOLATED=1`
	testCommand := regexp.MustCompile(`(?m)^go test [^\n]*` + regexp.QuoteMeta(contract.pkg) + ` [^\n]*$`).FindString(runner)
	require(!regexp.MustCompile(regexp.QuoteMeta(name)+`="\$GATE_URL"`).MatchString(active(src.generic)), "shared DSN injection")
	require(regexp.MustCompile(line(create)).MatchString(runner), "dedicated database creation")
	require(regexp.MustCompile(line(export)).MatchString(runner), "dedicated database export")
	require(regexp.MustCompile(line(isolate)).MatchString(runner), "isolation opt-in")
	require(testCommand != "" && strings.Contains(testCommand, "-tags=integration") &&
		strings.Contains(testCommand, "-run '^"+contract.testPrefix+"'") &&
		strings.Contains(testCommand, "-count=1") && !strings.Contains(testCommand, "||"), "fixture execution")
	if testCommand != "" {
		testAt := strings.Index(runner, testCommand)
		require(strings.Index(runner, create) >= 0 && strings.Index(runner, create) < strings.Index(runner, export) &&
			strings.Index(runner, export) < testAt && strings.Index(runner, isolate) >= 0 && strings.Index(runner, isolate) < testAt,
			"isolation before fixture execution")
	}
	guard := `(?m)^\s*if !strings\.HasSuffix\(cfg\.ConnConfig\.Database, "_test"\) \|\| os\.Getenv\("TEST_SESSION_INGEST_ISOLATED"\) != "1" \{\s*t\.Fatal\(`
	require(strings.Contains(src.fixture, `dsn := os.Getenv("`+name+`")`), "fixture DSN consumer")
	require(regexp.MustCompile(guard).MatchString(src.fixture), "fixture isolation guard")
	require(regexp.MustCompile(line(`bash scripts/audit/run-session-storage-stream.sh --require-coherence "$@"`)).MatchString(active(src.gate)) &&
		strings.Contains(active(src.gate), "set -euo pipefail"), "required storage runner")
	verify := active(src.verify)
	entry := `bash tests/session_storage_audit_gate.sh`
	require(regexp.MustCompile(line(entry)).MatchString(verify) &&
		strings.Index(verify, entry) < strings.Index(verify, `if [[ "$RUN_WEB" == true ]]`), "default verification entry")
	return problems
}

// Mutation checks protect the special registration from becoming a known-ignore
// list: losing any execution or isolation edge must fail its own property.
func TestDedicatedSessionDBGateRejectsMissingIsolationAndExecution(t *testing.T) {
	for _, name := range []string{"TEST_SESSION_INGEST_DATABASE_URL", "TEST_SESSION_SETTINGS_DATABASE_URL"} {
		t.Run(name, func(t *testing.T) {
			contract, ok := dedicatedSessionDB(name)
			if !ok {
				t.Fatal("dedicated fixture has no contract")
			}
			src := sessionStorageGateSources(t, contract, gateSource(t))
			if problems := sessionStorageGateProblems(name, contract, src); len(problems) != 0 {
				t.Fatalf("real required runner is incomplete: %v", problems)
			}
			for _, tc := range []struct {
				name, property string
				mutate         func(*sessionGateSources)
			}{
				{"shared-database", "shared DSN injection", func(s *sessionGateSources) { s.generic += "\n" + name + `="$GATE_URL"` }},
				{"no-createdb", "dedicated database creation", func(s *sessionGateSources) {
					s.runner = strings.Replace(s.runner, `docker exec "$pg_id" createdb -U postgres `+contract.database, "# removed", 1)
				}},
				{"no-export", "dedicated database export", func(s *sessionGateSources) {
					s.runner = strings.Replace(s.runner, "export "+name+"=", "# removed "+name+"=", 1)
				}},
				{"shared-export", "dedicated database export", func(s *sessionGateSources) {
					s.runner = strings.Replace(s.runner, "/"+contract.database+"?sslmode=disable", "/postgres?sslmode=disable", 1)
				}},
				{"no-isolation-opt-in", "isolation opt-in", func(s *sessionGateSources) {
					s.runner = strings.Replace(s.runner, "export TEST_SESSION_INGEST_ISOLATED=1", "# removed", 1)
				}},
				{"no-fixture-guard", "fixture isolation guard", func(s *sessionGateSources) {
					s.fixture = strings.Replace(s.fixture, `if !strings.HasSuffix`, `if false && !strings.HasSuffix`, 1)
				}},
				{"wrong-fixture-dsn", "fixture DSN consumer", func(s *sessionGateSources) {
					s.fixture = strings.Replace(s.fixture, `dsn := os.Getenv("`+name+`")`, `dsn := os.Getenv("TEST_DB_URL")`, 1)
				}},
				{"no-fixture-execution", "fixture execution", func(s *sessionGateSources) {
					s.runner = strings.Replace(s.runner, contract.pkg+" -run", "./wrong-package -run", 1)
				}},
				{"optional-runner", "required storage runner", func(s *sessionGateSources) {
					s.gate = strings.Replace(s.gate, "bash scripts/audit/run-session-storage-stream.sh", "# removed", 1)
				}},
				{"no-default-entry", "default verification entry", func(s *sessionGateSources) {
					s.verify = strings.Replace(s.verify, "bash tests/session_storage_audit_gate.sh\n", "# removed\n", 1)
				}},
			} {
				t.Run(tc.name, func(t *testing.T) {
					mutated := src
					tc.mutate(&mutated)
					if problems := sessionStorageGateProblems(name, contract, mutated); !contains(problems, tc.property) {
						t.Fatalf("mutation did not fail %q: %v", tc.property, problems)
					}
				})
			}
		})
	}
}
