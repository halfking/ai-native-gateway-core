package schemadelivery

import "sort"

// KnownUndelivered 是「生产 SQL 引用了未投递对象」的已知欠账台账：逐条登记，带理由与处置方向。
//
// 门对命中的登记不红，但两头都核账（与仓里其它棘轮台账是同一个纪律）：
//
//   - 没登记的引用 ⇒ 红（Result.References 非空）；
//   - 登记了却不再被命中 ⇒ 红（Result.Stale 非空）——问题修好了就必须回来删登记，防免死金牌。
//
// 登记一条不是「认可它没问题」，而是「已经有人看过、写下了它为什么还在」。每条的出路只有两种：
// 把对象的定义搬进投递通道并登记（这是 schema 变更，owner 决定），或改代码不再引用它。
//
// 键是「文件 ⇒ 表 ⇒ 列」，不含行号（行号会漂；对象与归属文件才是事实）。
// 台账按对象精确到列：同一文件里新引用的别名列照样红。
type KnownEntry struct {
	Since  string   // 登记日期
	Reason string   // 它为什么还在、证据在哪、出路是什么
	Cols   []string // 该文件里允许引用的未投递列（已排序）
}

var KnownUndelivered = map[string]map[string]KnownEntry{
	// ── 死代码 ─────────────────────────────────────────────────────────────────
	"bg/bandit_flusher.go": {
		"credentials": {
			Since: "2026-11-26",
			Reason: "死代码：Bandit 选路 2026-09-19 已删除（cmd/gateway/main.go 同位置注释：自 2026-06-26 起从未在生产接线，" +
				"R28 审计 #20 判死代码后整体移除），本文件是那次移除的漏网件，bg.NewBanditFlusher 没有生产调用方。" +
				"它写的 13 列只在 sql/migrations/domain/033_bandit_scoring.sql 里有定义、任何通道都不建（空库实测 42703）" +
				"⇒ 一旦被重新接线就恒失败。出路：删除本文件及其测试，然后删本条登记。",
			Cols: []string{
				"bandit_alpha", "bandit_beta", "failure_requests", "last_quota_update", "last_rate_limit_hit",
				"last_scored_at", "quota_remaining", "quota_total", "rate_limit_hits", "rate_limit_penalty",
				"success_requests", "total_latency_ms", "total_requests",
			},
		},
	},
	// ── 有意的双形状写侧 ────────────────────────────────────────────────────────
	"domains/promptinjection/detector.go": {
		"prompt_injection_detections": {
			Since: "2026-11-26",
			Reason: "有意的双形状：fleet 里这张表的形状真实分歧（211 是正典、没有这四列；245/154 的活表带 315 的四列），" +
				"写侧在 boot 期探测列集后于正典 INSERT 与 insertDetectionSQLLegacyCols 之间二选一；" +
				"四列在 sql/schema/fresh_install_column_gaps.tsv 另有登记。空库（正典）上走不到这条分支。" +
				"出路：待 fleet 形状收敛后删掉旧形状写侧与本条登记。",
			Cols: []string{"detection_layers", "detection_score", "matched_rules", "matched_rules_count"},
		},
	},
	// ── 存量缺口（待 owner：投递迁移，或改代码）─────────────────────────────────
	// ── 上游 W4.3 渠道商车道（492）投递面缺口：2026-11-26 审计轮登记 ⇒ 2026-11-27 已闭合 ⇒ 登记已删 ──
	//
	// ★ 台账现状（2026-11-27）：此组已清空——最后两条登记已按「两头核账」规则删除，历史如下。
	//
	// ★ 历史两条登记：admin/channels.go → customers（整表＋7 列）／ channel_users（整表＋2 列）。
	//   缘起：渠道/客户读端 SQL 读 sql/migrations/startup/492_channels_customers.sql 建的两张表，
	//   而该件当时不在任何投递通道 ⇒ 部署后读端 42P01；两道投递通道覆盖门只断言【最大编号近邻窗口】，
	//   492 远在窗口外 ⇒ 门没看它（「拿旧编号当新迁移的编号」会绕过门）。
	// ★ 闭合（2026-11-27，上游 W4.3 渠道商车道投递收口笔 1357e6291，五点同步）：
	//   ① 安装器 TSV 清单（sql/schema/installed_startup_migrations.tsv:433，序 415）
	//   ② installer embeddata 副本 up+down 两件
	//   ③ go:embed ＋ embeddedSQLFiles（installer/cmd/llm-gw-installer/main.go:2014/2017）
	//   ④ dbinit.Runner.StartupFiles（installer/internal/dbinit/runner.go:2194）
	//   ⑤ 部署通道 files=()（scripts/apply-db-revision-sequence.sh:3027）
	//   ⇒ 本仓 fresh 新装建造器 418/418 全绿（含 492）⇒ 两表在新装与升级库都可达
	//   ⇒ 门重新命中全部引用 ⇒ 登记沦为「登记了却不再命中」⇒ 按防免死金牌纪律删登记。
	// ★ 同文件更早的 request_logs 那条登记也按同纪律删除（2026-11-26 审计轮）：
	//   admin/channels.go 的三处读点已改指 canonical 视图 request_logs_with_current_month
	//   （v1 底表 public.request_logs 已被迁移 890 物理删除 ⇒ 运行时 42P01）。
	// ── 存量缺口三组（2026-11-26 存量缺口收口轮 · 第 31 轮已修 ⇒ 登记已删）──────
	// ★ 历史（本轮之前的三条登记，★ 本轮修完 ⇒ 按「两头核账」的规则删掉登记）：
	//   ① bg/systemmonitor/audit.go → system_probe_runs.total_tokens
	//      （346 那份件躺在 sql/migrations/domain/ ⇒ 不被任何通道消费 ⇒ 列从没到过库）
	//   ② domains/toolexecution/postgres_store.go → tool_usage_stats 的 13 列
	//      （134 那份件不在任何通道里；仓内权威形状是 335/348 那套 tool_id 口径）
	//   ③ tenantops/handler.go → licenses.tenant_id / releases.tenant_id
	//      （389 那份件躺在 sql/migrations/startup/up/ ⇒ ★ 那个目录整体不被任何通道消费）
	// ★ 本轮的修法（owner 2026-11-26 决定：都走投递迁移）：
	//   ① → 999b_system_probe_run_tokens.sql（列 ＋ 读侧聚合同批恢复）
	//   ② → 999c_tool_usage_stats_columns.sql（13 列 ＋ tool_id/tenant_id/usage_date 去 NOT NULL
	//        ＋ hot 表 UNIQUE (tool_name, date)）
	//   ③ → 999d_tenant_ops_scope.sql（两列 ＋ 两索引）
	// ★ 三条都已进两条投递通道 ⇒ 「已投递对象」里就有这些列 ⇒ 门不再命中
	//   ⇒ **按两头核账的规则删登记**（登记了却不再被命中＝失效登记，门会红）。
	// ★ 保留这段历史注释，是为了让下一个读的人知道「这里曾经有过三条欠账、
	//   怎么修的、为什么删」—— 免得同一个缺口再被当成新发现。

	// ── 上游计费 P0 批次的投递面缺口（2026-11-26 第 32 轮登记 ⇒ 2026-11-27 已修 ⇒ 登记已删）──
	//
	// ★ 历史（本轮之前的三条登记，★ 本轮修完 ⇒ 按「两头核账」的规则删掉登记）：
	//   maas/billing_retry_queue.go → billing_retry_queue 整表（1002 创建）
	//   maas/bill_payment.go → maas_bill_status_audit 整表 ＋ maas_monthly_bills 八列（1001 创建）
	//   maas/balance_precheck.go → billing_precheck_log 九列 ＋ tenant_credit_wallets 两列（1000 创建）
	// ★ 登记缘起：★ 上游计费 P0 修复批次带了三份新迁移 1000／1001／1002_*.sql，
	//   三份都不在两条投递通道里（2026-11-26 实测三道门全没看它）；且 1000 的两个
	//   索引引用了 session_turns.created_at——**四环境 census 均无此列**（时间列是 ts）
	//   ⇒ 即便投递了也会在所有环境失败。
	// ★ 本轮修法（2026-11-27 计费迁移投递收口轮）：
	//   ① 1000 的 created_at 全部改 ts（四环境真实时间列；①两个索引键 ②回填 WHERE ③视图两处 FILTER）
	//   ② 三条补 BEGIN/COMMIT 事务包裹 ＋ 5s lock_timeout 守卫（999a/999d 口径）
	//   ③ 五点同步：embeddata 副本 ＋ go:embed ＋ embeddedSQLFiles ＋ StartupFiles ＋
	//     部署通道 files=() ＋ nonplain 登记册（canonical/embeddata 双键）＋ 安装器 TSV 清单
	//   ④ fresh 新装 415/415 全绿（含三条）⇒ 新装链闭合
	// ★ 三条都已进两条投递通道 ⇒ 门不再命中 ⇒ 按两头核账的规则删登记。
	// ★ 保留这段历史注释的理由同上段。
	// ── 未接线新包（2026-11-29 12h 审计轮登记）────────────────────────────────
	"maas/billing/admin_api.go": {
		"billing_configs": {
			Since: "2026-11-29",
			Reason: "未接线新包：maas/billing 是 2026-11-29 新增的计费引擎插件化战役（Phase 1-5，零生产调用方），" +
				"表定义在 maas/billing/migrations/001_create_billing_tables.sql——该目录不在任何投递通道，" +
				"且迁移第 23 行 UNIQUE(tenant_id, COALESCE(user_id,'')) 是非法 PG 语法（表级 UNIQUE 不接受表达式，" +
				"空库实测 syntax error），投递前必须先改成表达式唯一索引并接管线。" +
				"出路：接线战役启动时修迁移语法 → 搬进 deploy/sql 投递通道（五点同步）→ 删本条登记。",
			Cols: []string{
				"", "billing_mode", "cache_priority", "cache_ttl_seconds", "created_at",
				"engine_config", "plan_id", "preload_hint", "tenant_id", "updated_at", "user_id",
			},
		},
		"billing_plans": {
			Since:  "2026-11-29",
			Reason: "同 admin_api.go/billing_configs 条：未接线新包引用未投递表，出处与出路同条。",
			Cols: []string{
				"", "base_price_cents", "created_at", "currency", "description", "is_active",
				"monthly_quota", "overage_rate", "plan_id", "plan_name", "updated_at",
			},
		},
		"booster_packs": {
			Since:  "2026-11-29",
			Reason: "同 admin_api.go/billing_configs 条：未接线新包引用未投递表，出处与出路同条。",
			Cols: []string{
				"", "currency", "expires_at", "pack_id", "pack_type", "price_cents",
				"purchased_at", "quota_amount", "remaining_amount", "status", "tenant_id",
			},
		},
	},
	"maas/billing/loader.go": {
		"billing_configs": {
			Since:  "2026-11-29",
			Reason: "同 admin_api.go/billing_configs 条：未接线新包引用未投递表，出处与出路同条。",
			Cols: []string{
				"", "billing_mode", "cache_priority", "cache_ttl_seconds", "created_at",
				"discount_rules", "engine_config", "id", "plan_id", "preload_hint",
				"quota_limits", "tenant_id", "updated_at", "user_id",
			},
		},
		"api_key_billing_map": {
			Since: "2026-11-29",
			Reason: "同 admin_api.go/billing_configs 条。另注意 loader.go:178 查询 akbm.api_key_hash 列——" +
				"本包迁移里该表只有 api_key_id（bigint PK），api_key_hash 不存在 ⇒ PreloadHotConfigs 上线即 42703，" +
				"接线前必须随迁移一起修。",
			Cols: []string{
				"", "api_key_id", "billing_config_id", "last_used_at", "request_count_1h",
			},
		},
	},
}

// knownEntry 查一处引用是否在台账里（精确到列）。
func knownEntry(file string, o Object) (KnownEntry, bool) {
	e, ok := KnownUndelivered[file][o.Table]
	if !ok {
		return KnownEntry{}, false
	}
	for _, c := range e.Cols {
		if c == o.Column {
			return e, true
		}
	}
	return KnownEntry{}, false
}

// staleKnown 返回台账里已经不被任何引用命中的条目（「文件 表.列」）。
func staleKnown(known []Reference) []string {
	type key struct{ file, table, col string }
	hit := map[key]bool{}
	for _, r := range known {
		hit[key{r.File, r.Object.Table, r.Object.Column}] = true
	}
	var stale []string
	for file, tables := range KnownUndelivered {
		for table, e := range tables {
			for _, c := range e.Cols {
				if !hit[key{file, table, c}] {
					stale = append(stale, file+" "+table+"."+c)
				}
			}
		}
	}
	sort.Strings(stale)
	return stale
}
