package partguard

import (
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// allowedParentDML 是**当前已知**的「对分区父表直接写」集合。
//
// 为什么要一张这么长的清单：objective 的红线是「更新、删除只能在 hot 表
// 中进行」，而现状是这条红线在 Go 侧被违反了 18 处 / 10 个文件
// （R78 复核，比子代理初报多了 5 个文件）。这些站点今天能跑，只因为
// 涉及的父表恰好还是 heap；按 objective 列存化后 citus-columnar 引擎
// 会直接拒绝 UPDATE/DELETE。改造它们是架构决策（须产品裁决，见 49 号
// 报告），本门不做改造，只保证**清单不再变长**。
//
// 门有三条独立判据，任一不满足即红：
//  1. 集合必须恰好相等：多一条 = 新违规；少一条 = 登记项已失效（代码改了
//     而白名单没跟），后者同样危险——它会让下一个人以为该文件已合规。
//  2. 每条的**条数**必须相等：同文件同表再加一条 UPDATE 会被计数抓到。
//     只比对集合的话，第二条会被第一条的登记项吸收掉。
//  3. Reason 必填且有实质长度：写"同上""已知问题"这类占位理由等于没有
//     理由——本门开发时在 metricguard 上已因同类占位理由被自己的门抓过一次。
var allowedParentDML = []struct {
	File   string
	Table  string
	Count  int
	Reason string
}{
	// ★ 2026-10-28 两处并行改动（★ 分支审计轮 wip/02 合入 与 r1041 各登了一份**同 3 条**：
	// ★ recording_consent.go / session_trash.go × session_bodies 与 sessions）
	// ★ ⇒ ⇒ 合并后按「**同一 (file, table) 只许一行**」去重（★ 保留已推送复核过的那份）
	// ★ ⇒ ⇒ 保留文末那组（★ 理由更完整、且带行号）。
	// ★★ r1043 轮补充的**为什么必须去重**（★ 本门自己也报出了「白名单重复登记」）：
	// ★ ★ 本门要求**条数**相等（★ 若只比集合，第二处会被第一处吸收掉 ⇒ 重复项查不出来）
	// ★ ★ ⇒ ⇒ ★★ 登记必须**一条**配一个**含条数**的 Count
	// ★ ★ ⇒ ★★ 重复登记会让实际条数与期望对不上 ⇒ ⇒ 门报红。
	{"admin/session_title_handler.go", "sessions", 1,
		"显式编辑或重新生成标题，单条 UPDATE 以 tenant_id、session_id 和最新 partition_date 定位。历史会话也支持编辑，沿用标题存储的分区定位方式。"},
	{"admin/session_turns_v2.go", "sessions", 1,
		"会话摘要/标题回写。代码自带分区 pin 绕行（partition_date = MAX(...))，注释自认「Partitioned sessions table: UPDATE ... ORDER BY/LIMIT is invalid in PostgreSQL」；改 hot 需要先有 v2 摘要投影列，R78 登记为待裁决。"},
	{"bg/opslog_trimmer.go", "candidate_failure_logs", 1,
		"7 天 TTL 行级清扫。文件头注释记录该 TTL 长期失效的真实形态（id 全 NULL 致 `id IN` 一行删不掉），换成 ctid 形态后才生效；是既有清扫通道，不是新增写路径。"},
	{"cmd/gateway/turn_logs_aggregator.go", "sessions", 2,
		"会话 turn-logs 摘要 flush（upsert 分支与 flush 分支各一处）。经 pg_advisory_xact_lock 串行，同 admin/session_turns_v2.go 属同一族「会话元数据直写父表」。"},
	{"cmd/tools/validate_sessions_v2/repair.go", "session_bodies", 1,
		"一次性校验修复工具（cmd/tools，手工触发，非请求路径）。按 session_id 删除孤儿 body；工具形态与在线链路分离，R78 登记为待裁决。"},
	{"cmd/tools/validate_sessions_v2/repair.go", "session_turns", 1,
		"同上，一次性修复工具按 session_id 删除孤儿 turn 元数据。"},
	{"cmd/tools/validate_sessions_v2/repair.go", "sessions", 1,
		"同上，一次性修复工具删除目标会话行本身。"},
	{"cmd/tools/validate_sessions_v2/repair.go", "session_turn_details", 1,
		"同上族，但**这条是 R43 轮 L4 补的第三族表腿**：重建只写 turns（partition_date=CURRENT_DATE），而 817 视图的 join 键含 partition_date ⇒ 上一轮遗留的存活旧行永不再匹配、同时留下孤儿行。只删 turns 那一面关不掉这个闭环，故必须扫 details 父表。一次性手工工具、R78 同族待裁决。"},
	{"db/session_migrations.go", "session_bodies", 1,
		"promote 函数内的 reconciled CTE：父表 UNIQUE(tenant_id,request_id,partition_date) 与 hot 的 ON CONFLICT (id,partition_date) 冲突，毒丸行会卡死 hot 窗口，故 promote 期间必须回写父表。与 R75 的 columns 冲突同源，是「promote 期间写父表」被引入不变量的根因。"},
	{"domains/session/v2/session_aggregator.go", "session_turns", 2,
		"聚合 claim（claimAggregateTurn）：把 aggregate_applied_at 置 NOW 以抢占该轮聚合。unified 视图中分区副本为权威，故必须先 claim 父表。★ 第二条是 2026-10-27（R169）新暴露的**动态**腿：`UPDATE `+table+` SET task_type = COALESCE(NULLIF(task_type,''), $3)`，table 遍历 {public.session_turns_hot, public.session_turns}（:484-485）⇒ 此前门看不见它（表名在变量里），本轮改造后可见。"},
	{"domains/session/v2/session_aggregator.go", "sessions", 2,
		"会话元数据状态机：CloseSession 置 status/closed_at，以及带 COALESCE 的字段合并更新（经 sessionAdvisoryLockSQL 串行）。"},
	{"domains/session/v2/session_request_status_backfill.go", "session_turns", 1,
		"request_status 回填的 UPDATE ... FROM (VALUES …) 批量回写（:667）。与同族 claim/状态机不同：它的**分母口径就是全量 turn**（候选集按 request_id join _request_logs 母表统计，见 sqlreadguard 同批登记），按 hot 单窗回写会让「已回填比例」的分母与写入面错位 ⇒ 统计恒为 0。带 WHERE request_status IS NULL 幂等守卫。"},
	{"domains/stats/event_writer.go", "stats_event_inbox", 1,
		"inbox 行状态机：pending→processed 回写。注释记录本条曾留下 119 万行「processed_at 已置但状态仍 pending」的脏数据。"},
	{"domains/stats/inbox_consumer.go", "stats_event_inbox", 4,
		"inbox 消费端状态机：claim 置 processing、markProcessed、失败重试置 pending、租约过期回收，四处同一状态机。带 fencing_token + lease_until 的租约语义，不能改成只写 hot。"},
	{"domains/ursm/v2/persist/retention.go", "ursm_node_snapshot_min", 1,
		"**兜底腿，不是主腿**：`CleanupWithStats`（retention.go:215-240）完全按 `pg_class.relkind` 分派——分区父表走 `cleanupPartitioned`（整分区 DROP，立即归还磁盘），只有两种情况才落到这里的行级批 DELETE：① 表还是普通 heap（825 分区迁移执行前的形态）；② DROP 本轮失败，降级重试。文件注释自陈理由「宁可慢也不能让留存静默停摆——停摆的表现是磁盘单调增长，而没有任何告警」，且降级路径会打 slog.Warn 并把 `Degraded: true` 写进结果。0b80d07b7 的「形态自适应」在此成立：主腿是 DROP，行删是它明确登记的退路。"},
	{"internal/titlestore/store.go", "sessions", 2,
		"标题投影的条件提交（WITH changed AS (UPDATE ...) 取 RETURNING）与清除标题；两处均带 partition_date = MAX(...) pin，注释指向与 admin/session_turns_v2.go 同一手写绕行模式。"},
	{"internal/trace/trace.go", "session_turns", 1,
		"trace_events 回写的**第二条腿**（df9a213de 退役 request_logs v1 双写族时引入）：先打 session_turns_hot，命中 0 行才回退分区父表。回退腿是必需的——FlushToPG 的退避重试链跨 1.2s+5s+5s+5s（domains/streaming/handler.go:2146），期间 session_turns_hot→月分区的晋级若已完成，只写 hot 会让 trace_events 永久丢失（Redis key 仅在 rowsAffected>0 时才删，见 shouldDeleteTraceAfterFlush:536）。拓扑佐证：session_turns 是月分区父表（session_turns_2026_09 等），而 session_turns_hot 是 706b 用 LIKE ... INCLUDING ALL 建的**独立表**（非 PARTITION OF），故父表这条腿只能命中已晋级行，两腿互补不重叠。与 domains/session/v2/session_request_status_backfill.go 同构（写面必须覆盖 hot 之外的分区行）。df9a213de 的验证清单跑了 internal/trace 但未跑 partguard，本门因此漏红，本条为补登。"},

	// ── 2026-10-27（R169）：动态表名父表写 —— 门改造后第一次可见的一批 ──────
	// 下面 7 条全部是「目标表名在运行时决定」的父表写（`UPDATE `+tbl+` / `+"`DELETE FROM `+tbl+`"）。
	// 改造前本门**看不见它们** ⇒ 门是绿的，而红线已被违反。
	// 其中 4 条在**每请求热路径**上（turn_writer / abandoned_turn / final_success_turn / session_aggregator）。
	{"bg/partition_manager.go", "stats_event_inbox", 1,
		"★ 分区父表 stats_event_inbox 的行级 TTL 批删（deleteTerminalRowsBatched，:2572）。★★ 门头注释（R78 起）自那时起就写着「bg/partition_manager.go 对分区父表 stats_event_inbox 直接 DELETE」——但表名是**形参**（\"DELETE FROM \"+table+…）⇒ 字面量扫描器看不见 ⇒ 这条登记项在本次改造前**根本不存在**，而门一直是绿的。门头与门的能力长期不一致，本条把两者对齐。"},
	{"domains/session/v2/session_digest_backfill.go", "session_turns", 1,
		"★ digest 回填的**第二条腿**：hot 命中 0 行时回退分区父表（execDigestUpdate 的 \"public.session_turns\" 实参，:436/:457）。与 internal/trace/trace.go 同构（写面必须覆盖 hot 之外的分区行）——否则 hot→月分区的晋级窗口里搬走的行回填不到，digest 会永久为空。"},
	{"domains/session/v2/test_helpers.go", "session_bodies", 1,
		"测试清理助手（**不是** _test.go，编译进包）：`DELETE FROM `+table+`，table 遍历 public.sessions / session_bodies / session_turns / session_turn_logs（:46-51）。不是请求路径，但仍是父表写 ⇒ 按红线登记。"},
	{"domains/session/v2/test_helpers.go", "session_turns", 1,
		"同上（同一处循环的 session_turns 腿）。"},
	{"domains/session/v2/test_helpers.go", "sessions", 1,
		"同上（同一处循环的 sessions 腿）。"},
	{"domains/session/v2/turn_writer.go", "session_turns", 1,
		"★ 每个 turn 落库后的**第二跳**（回填 compression_applied / compression_strategy / compression_meta / compression_tokens_saved）：`UPDATE `+table+`，table 遍历 {public.session_turns_hot, public.session_turns}（:689-691）。写在事务内、每请求必走 ⇒ 父表一旦列存化，这条腿会被引擎直接拒绝。"},
	{"internal/sessionv2mirror/abandoned_turn.go", "session_turns", 1,
		"★ 每个**失败**请求的 abandoned 标记：`UPDATE `+tbl+` SET is_abandoned = TRUE`，tbl 遍历 {hot, parent}（:211-212）。"},
	{"internal/sessionv2mirror/final_success_turn.go", "session_turns", 1,
		"★ 每个**成功**请求的 final 标记：`UPDATE `+tbl+` t SET is_final_success = TRUE`，tbl 遍历 {hot, parent}（:234）。这是四条热路径动态父表写里调用频次最高的一条。"},

	// ── 2026-10-28（r1041）：分支 02（录制同意 + 回收站）引入的父表写 ────────
	// ★ 下面两条都是「删除必须【两腿】」形态：★ 只删 hot 会漏掉
	// ★ 【已从 hot 晋级到月分区】的行 ⇒ ⇒ 删除语义不完整。
	// ★ 与 internal/trace/trace.go 同构（写面必须覆盖 hot 之外的分区行）。
	{"admin/session_trash.go", "session_bodies", 1,
		"★ 回收站「移入回收站」路径的第二腿：先从 unified 视图搬进 session_bodies_trash，再删 hot 与**分区父表**各一份（:121-122）。★ 删父表这一腿是必需的 —— hot 与月分区是两套存储，hot 删干净但父表留着 ⇒ 同一 session 的正文在两处可见 ⇒ 「回收站」语义破。"},
	{"admin/session_trash.go", "sessions", 2,
		"★ 回收站把会话标记为 deleted（:124）与恢复为 active（:192）—— 两处成对。★ sessions 是**分区父表**，且本仓既有登记（admin/session_turns_v2.go / cmd/gateway/turn_logs_aggregator.go / domains/session/v2/session_aggregator.go / internal/titlestore/store.go）都已在写它 ⇒ 本条是同一族的新站点，登记而不改代码。★ 门要求**条数**也相等（★ 只比集合的话，第二处会被第一处吸收掉 ⇒ 这就是「同文件同表再加一条」被抓的机制）。"},
	{"admin/recording_consent.go", "session_bodies", 1,
		"★ 关闭录制同意时的正文清空（:139-140）：hot 与**分区父表**各删一份。★ 与 admin/session_trash.go 同构 —— 关闭录制必须真的清掉正文，而正文分布在 hot + 月分区两处 ⇒ 只删 hot 会让「已关闭录制」名实存亡（★ 且这正是「默认关闭录制」的隐私承诺所在）。"},
	// ★ 2026-11-27（一周审计轮补登）：admin/permission_fix_examples.go 的 3 处
	//   sessions 父表写（UPDATE ×2 + DELETE ×1，:184/:231/:279）。★ 该文件是
	//   **教学示例代码**（文件头自陈「展示如何修复缺少租户/用户隔离的端点…模板」），
	//   Before/After 六个 handler **零路由接线**（逐符号全仓 grep 外部引用 = 0）
	//   ⇒ 不在请求路径上。★ 先例：233c14a2bc / 706297b758 对同一文件选了
	//   「登记进 canonical 读点登记簿」而不是删文件 ⇒ 本门同口径：登记而不改代码。
	//   ★ 门要求条数相等：文件里 3 处 DML 打在同表（2 UPDATE + 1 DELETE 被
	//   scan.go 归并为同 (file,table) 对）⇒ Count=3。
	{"admin/permission_fix_examples.go", "sessions", 3,
		"教学示例代码（文件头自陈「修复案例的模板」）：Before/After 成对展示租户隔离修复的 3 处 sessions 父表写（UPDATE 标题 ×2 + DELETE ×1）。零路由接线（逐符号外部引用=0）⇒ 不在请求路径；真实修复已落在 admin/context_enhanced.go + admin/my_endpoints.go。先例 233c14a2bc/706297b758 对同一文件选「登记不删」⇒ 本门同口径。"},
	// ★ 2026-11-27（V2 合并）：internal/metricsstore/projection.go 对
	//   request_metrics（分区父表）有 1 处 DELETE —— 投影 CTE 的「修订回退」：
	//   删除已被上游撤回（latest CTE 无对应行）的 fact 行，属投影表自维护语义
	//   （writer.go 只 INSERT，projection 负责 INSERT+DELETE+acknowledge 修订闭环），
	//   与红线本意（防 hot/分区双写不一致）不同 —— 登记而不改代码（本门同先例口径）。
	{"internal/metricsstore/projection.go", "request_metrics", 1,
		"V2 投影 removed CTE：DELETE 已被上游撤回的 fact 行（source_fact_id 非空且 latest 无对应）—— 投影修订闭环的自维护删除，非跨分区业务写。"},
	// ★ 2026-11-24（迁移 983，统计专用表 request_metrics）：**不**在此登记。
	//   本门的红线是「★ 更新/删除只能在 hot 表进行 ★」（scan.go 的 stmtPatterns
	//   只认 UPDATE / DELETE / TRUNCATE，**没有 INSERT**）⇒ 对父表的 INSERT
	//   由 PG 的分区路由负责（写进所属分区或默认分区），不属红线违规。
	//   ⇒ request_metrics 的写入（internal/metricsstore/writer.go，唯一一条
	//     INSERT ⇒ 幂等 upsert）**不需要**登记到本表；
	//   ★ 而登记了反而会被本门判「白名单登记项已失效（代码已改而登记未跟）」而报红
	//     （实测：登记后 TestNoParentTableDMLBeyondKnown 报 stale）。
	//   ⇒ request_metrics 只需登记进 parents.go 的 partitionParents 清单
	//     （让 TestPartitionParentsAreExhaustive 的「DDL 里的都在」那侧通过）。
}

type pair struct {
	file  string
	table string
}

func TestNoParentTableDMLBeyondKnown(t *testing.T) {
	root := repoRoot(t)
	vs, err := CollectViolations(root)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}

	got := map[pair]int{}
	for _, v := range vs {
		got[pair{v.File, v.Table}]++
	}

	want := map[pair]int{}
	for _, a := range allowedParentDML {
		p := pair{a.File, a.Table}
		if _, dup := want[p]; dup {
			t.Errorf("白名单重复登记 %s / %s", a.File, a.Table)
		}
		want[p] = a.Count
		if len([]rune(a.Reason)) < 20 {
			t.Errorf("%s / %s 的登记理由过短（%d 字），等于没写：%q",
				a.File, a.Table, len([]rune(a.Reason)), a.Reason)
		}
	}

	var extra, stale []string
	for p, n := range got {
		w, ok := want[p]
		switch {
		case !ok:
			extra = append(extra, p.file+" / "+p.table)
		case n != w:
			extra = append(extra, fmt.Sprintf("%s / %s 条数 %d≠登记的 %d", p.file, p.table, n, w))
		}
	}
	for p := range want {
		if _, ok := got[p]; !ok {
			stale = append(stale, p.file+" / "+p.table)
		}
	}
	sort.Strings(extra)
	sort.Strings(stale)

	if len(extra) > 0 {
		t.Errorf("发现未登记的分区父表写操作（%d 项）——违反「更新/删除只在 hot 表」红线：\n  %s",
			len(extra), strings.Join(extra, "\n  "))
	}
	if len(stale) > 0 {
		t.Errorf("白名单登记项已失效（%d 项）——代码已改而登记未跟，下一个人会误以为该文件已合规：\n  %s",
			len(stale), strings.Join(stale, "\n  "))
	}
}

// allowedDynamicDML 是**当前已知**的「目标表名在运行时决定」的 DML 站点集合。
//
// 为什么要这张表（allowedParentDML 只管一半）：
//
// allowedParentDML 登记的是「**已被归属到父表**」的动态站点。但动态站点还有
// 另一半——**归属不出来**的那些：表名来自框架清单（internal/dbx 的 CRUD
// 构造器）、来自配置、来自远端参数。它们今天没有违反红线，可它们正是
// 「下一个父表写」的藏身处：只要有人把某个动态目标改成父表、而归属仍然解析
// 不出来，红线就再次被绕过且门不会红。
//
// ⇒ 这张表的要求是：**每一处动态 DML 站点都必须登记**，新增站点 ⇒ 门红；
// 登记项失效（站点被改写成字面量或删掉）⇒ 门也红（否则下一个人会以为
// 「这个文件已经没有动态写了」）。
//
// ★ 为什么按 (文件, 语句形态) 计数而不是按行号：行号会随任何编辑漂移，
//
//	登记项就会变成日常噪声；站点数量才是稳定的性质。
var allowedDynamicDML = []struct {
	File   string
	Stmt   string
	Count  int
	Reason string
}{
	// ★ 2026-11-27（V2 合并补登）：投影日汇总的刷新路径 DELETE——全部指向
	//   983 系**投影表**（非业务分区父表），与红线本意（hot/分区双写）无关。
	{"domains/metrics/request_hourly_board_distributions.go", "DELETE", 3,
		"小时分布刷新：DELETE FROM prefix+pies/providers/keys（prefix=public.request_metrics_board_ 前缀，983q/r 投影小时表）—— 按日重建看板小时分布的先删后插，纯投影表自维护。"},
	{"domains/reportrollup/daily_history.go", "DELETE", 1,
		"日历史重算：DELETE FROM cells（historyTables(kind) 返回的 983o 投影日历表）—— 按日重算报表行的先删后插，纯投影表自维护。"},
	// ★ 2026-11-28（配额 L139 车道随 origin/main 并入补登）：模型策略审辩
	//   UPDATE 走 fmt.Sprintf("UPDATE %s ...")，表名来自 policyTableFor()
	//   静态映射（org_model_policies / user_model_policies / tenant_model_policies）
	//   —— 三张都是 1003/1004 新建的独立普通表（024 范式：软删 + active 视图），
	//   非分区父表 ⇒ 红线无关，登记备案。
	{"admin/wallet_ledger.go", "UPDATE", 1,
		"余额入账仅更新 serveWallet 选定的 tenant_credit_wallets、org_credit_wallets 或 user_credit_wallets 普通表，流水写 credit_ledger_hot。"},
	{"admin/wallet_patch.go", "UPDATE", 1,
		"限额和超额策略复用 serveWallet 固定枚举的三级钱包普通表，主键参数单独绑定，不写分区父表。"},
	{"admin/org_model_policies.go", "UPDATE", 3,
		"模型策略审辩（approve/revoke 链）：UPDATE 目标为 policyTableFor() 静态映射的三张 1003/1004 策略表（org/user/tenant_model_policies），均为普通表非分区父表。"},
	// ★ 2026-11-18 登记：数据初始化面板（admin 手工触发的一次性重置）的两处 DELETE。
	// ① 机制：:463 `fmt.Sprintf("DELETE FROM public.%s WHERE NOT (%s)", t.Name, spec.Where)`
	//    与 :468 `fmt.Sprintf("DELETE FROM public.%s", t.Name)` —— 表名来自**同文件的
	//    静态注册表** dataInitCategories（dataInitTable.Name），**运行时才决定**
	//    ⇒ 字面量扫描器看不见，父表归属（Tier 0/1/A）也解析不出来（args[1] 是
	//    选择器 `t.Name`，不是标识符；±20 行窗口里也没有父表字面量，父表清单在 :139-288）。
	// ② ★ 这**确实是**父表 DELETE，而且是**故意的**：注册表里的
	//    session_turn_details / session_bodies / session_turns / sessions 四张都是
	//    分区父表（partguard.partitionParents），本工具的用途就是清掉**已晋级到月分区**的
	//    历史行 —— 文件自己的注释已写明（dataInitTable.Name，:103）：
	//    「分区父表写父表名；DELETE 会覆盖全部分区」。
	// ③ ⇒ 为什么登记而不改写：这不是**请求路径**的父表写，而是**运维主动清库**动作
	//    （admin 面板「数据初始化」，带预览 + 令牌绑定的两阶段确认），与本表已登记的
	//    cmd/tools/validate_sessions_v2/repair.go 同族（同款：一次性手工工具按
	//    session_id 删 session_bodies / session_turns / sessions 父表，已在
	//    allowedParentDML 登记，理由同为「非请求路径、R78 待裁决」）。
	//    ★ 改写成「只删 hot」会让本工具**删不到已晋级的历史行** ⇒ 那是改产品
	//    （清库工具的用途被掏空），不是修门 ⇒ 按 R78 的口径登记为待裁决例外。
	// ④ 由哪道行为门把住：admin/data_lifecycle_data_init_test.go 的
	//    TestBuildDataInitPlan_TableNamesComeFromRegistryOnly（表名**只能**来自静态注册表
	//    ⇒ 动态目标不是「任意表」，注入面被钉死）、TestBuildDataInitPlan_ForeignKeySafeOrder
	//    （执行顺序按外键安全）、TestBuildDataInitPlan_KeepsProtectedRows 与
	//    TestBuildDataInitPlan_KeepArgsAreBoundParameters（保留谓词 + 绑定参数）；
	//    admin/data_lifecycle_data_init_realdb_test.go 的 TestDataInitDeleteStatements_PlanOnRealDB
	//    （这些 DELETE 语句在真库上的执行证明）；admin/data_lifecycle_data_init_execute_mapping_test.go
	//    的三条「每类别行数归属」门。
	{"admin/data_lifecycle_data_init.go", "DELETE", 2,
		"数据初始化面板（admin 手工触发的一次性重置）：两处 fmt.Sprintf 动态 DELETE（:463 带保留谓词、:468 整表），表名来自同文件静态注册表 dataInitCategories ⇒ 运行时决定，父表归属静态不可解析。★ 其中 session_turn_details / session_bodies / session_turns / sessions **是分区父表**，本工具**故意**删父表（用途=清掉已晋级到月分区的历史行；dataInitTable.Name 注释自陈「分区父表写父表名；DELETE 会覆盖全部分区」）⇒ 与已登记的 cmd/tools/validate_sessions_v2/repair.go 同族（非请求路径的运维清库、R78 待裁决），改写成只删 hot 会掏空该工具的用途 ⇒ 登记不改写。行为门：admin/data_lifecycle_data_init_test.go（TestBuildDataInitPlan_TableNamesComeFromRegistryOnly / _ForeignKeySafeOrder / _KeepsProtectedRows / _KeepArgsAreBoundParameters）+ data_lifecycle_data_init_realdb_test.go（TestDataInitDeleteStatements_PlanOnRealDB）+ data_lifecycle_data_init_execute_mapping_test.go（三条类别行数归属门）。"},
	{"bg/partition_manager.go", "DELETE", 2,
		"两处动态 DELETE：:1415 清理 request_stats_minute 族（普通表），:2572 deleteTerminalRowsBatched（表名由调用方给 ⇒ 归属到父表 stats_event_inbox，已在 allowedParentDML 登记）。两者都不是分区父表的**直接**写，但表名在运行时决定 ⇒ 必须登记。"},
	{"domains/session/v2/session_aggregator.go", "UPDATE", 1,
		"task_type 回填（:485），表名来自 {hot, parent} 遍历 ⇒ 归属到父表 session_turns（已在 allowedParentDML 登记）。"},
	{"domains/session/v2/session_digest_backfill.go", "UPDATE", 1,
		"digest 回填（:457），表名来自调用点实参 ⇒ 归属到父表 session_turns（已在 allowedParentDML 登记）。"},
	{"domains/session/v2/test_helpers.go", "DELETE", 1,
		"测试清理助手（:54），表名遍历 {sessions, session_bodies, session_turns, session_turn_logs} ⇒ 三张父表已在 allowedParentDML 登记。"},
	{"domains/session/v2/turn_writer.go", "UPDATE", 1,
		"compression_* 回填（:691），表名来自 {hot, parent} 遍历 ⇒ 归属到父表 session_turns（已在 allowedParentDML 登记）。"},
	{"domains/stats/minute_flush.go", "DELETE", 1,
		"分钟统计表 TTL 清理（:113），表名遍历 minute_flush.go:105-111 的分钟表清单 ⇒ 全是普通表，归属不到父表。"},
	{"internal/dbx/crud.go", "UPDATE", 2,
		"dbx 通用 CRUD 构造器（:210 update / :245 软删），表名来自 manifest + quoteTriple 的返回值 ⇒ 静态不可解析，归属不到任何父表。★ 这是本仓**最可能藏住下一个父表写**的位置：manifest 里加一张分区父表 ⇒ 门看不见 ⇒ 需要人盯。"},
	{"internal/sessionv2mirror/abandoned_turn.go", "UPDATE", 1,
		"abandoned 标记（:212），表名来自 {hot, parent} 遍历 ⇒ 归属到父表 session_turns（已在 allowedParentDML 登记）。"},
	{"internal/sessionv2mirror/final_success_turn.go", "UPDATE", 1,
		"final 标记（:234），表名来自 {hot, parent} 遍历 ⇒ 归属到父表 session_turns（已在 allowedParentDML 登记）。"},
}

// TestNoUnregisteredDynamicDML 要求**每一处动态 DML 站点都被登记**。
//
// 这道门与 TestNoParentTableDMLBeyondKnown 是互补的两条：
//   - 前者管「已经归属到父表的动态写」（红线：更新/删除只能在 hot 表）；
//   - 本道管「动态写本身」（红线之外的一条更弱的纪律：动态目标必须可见）。
//
// 为什么需要后者：动态目标**不可静态判定**这件事，意味着「今天没违反红线」
// 不等于「明天也不会」。把每一处动态站点登记下来，等于把「将来可能被绕过」
// 的地方变成**有名有姓的清单**，而不是靠下一次有人想起来去翻代码。
func TestNoUnregisteredDynamicDML(t *testing.T) {
	root := repoRoot(t)
	sites, err := CollectDynamicSites(root)
	if err != nil {
		t.Fatalf("scan dynamic sites: %v", err)
	}

	// 覆盖下限：集合相等判据在空集合上恒真 ⇒ 必须自带下限（实测 11 处）。
	const minSites = 8
	if len(sites) < minSites {
		t.Fatalf("只扫到 %d 处动态 DML 站点（下限 %d）：扫描范围疑似失效，"+
			"此时「集合相等」会与空集合同步为真而安静通过", len(sites), minSites)
	}

	type pair struct {
		file string
		stmt string
	}
	got := map[pair]int{}
	for _, s := range sites {
		got[pair{s.File, s.Stmt}]++
	}
	want := map[pair]int{}
	for _, a := range allowedDynamicDML {
		p := pair{a.File, a.Stmt}
		if _, dup := want[p]; dup {
			t.Errorf("动态站点白名单重复登记 %s / %s", a.File, a.Stmt)
		}
		want[p] = a.Count
		if len([]rune(a.Reason)) < 20 {
			t.Errorf("%s / %s 的登记理由过短（%d 字），等于没写：%q",
				a.File, a.Stmt, len([]rune(a.Reason)), a.Reason)
		}
	}

	var extra, stale []string
	for p, n := range got {
		w, ok := want[p]
		switch {
		case !ok:
			extra = append(extra, fmt.Sprintf("%s / %s（%d 处）", p.file, p.stmt, n))
		case n != w:
			extra = append(extra, fmt.Sprintf("%s / %s 处数 %d≠登记的 %d", p.file, p.stmt, n, w))
		}
	}
	for p := range want {
		if _, ok := got[p]; !ok {
			stale = append(stale, p.file+" / "+p.stmt)
		}
	}
	sort.Strings(extra)
	sort.Strings(stale)

	if len(extra) > 0 {
		t.Errorf("发现未登记的动态 DML 站点（%d 项）——表名在运行时决定 ⇒ "+
			"「不写分区父表」这条红线在这里是**看不见**的，请登记或改写：\n  %s",
			len(extra), strings.Join(extra, "\n  "))
	}
	if len(stale) > 0 {
		t.Errorf("动态站点登记项已失效（%d 项）——站点已改写或删除而登记未跟，"+
			"下一个人会误以为该文件已没有动态写：\n  %s",
			len(stale), strings.Join(stale, "\n  "))
	}
	var attributed int
	for _, s := range sites {
		if len(s.Tables) > 0 {
			attributed++
		}
	}
	t.Logf("动态 DML 站点 %d 处（其中 %d 处已归属到分区父表）已全部登记",
		len(sites), attributed)
}

// sqliteBacked 是**排除**项。若它变成死代码（SQLite 侧不再有同名表
// DELETE），这条排除就会静默地不再需要解释——本门必须知道它还在承重。
func TestSQLiteExclusionIsLoadBearing(t *testing.T) {
	root := repoRoot(t)
	vs, err := collectViolations(root, true)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	var fromSQLite int
	for _, v := range vs {
		if isSQLitePath(v.File) {
			fromSQLite++
		}
	}
	if fromSQLite == 0 {
		t.Fatal("sqliteBacked 排除项已失效：SQLite 侧没有任何同名表写操作，" +
			"应当把该排除项删掉，而不是留一条不再承重的规则")
	}
	t.Logf("SQLite 侧同名表写操作 %d 处已按路径排除（非 PostgreSQL 分区父表）", fromSQLite)
}

// TestParentsAreDeclaredInDDL 防止父表清单漂移：列表里的每个名字必须在
// 仓内 DDL 中确实以 PARTITION BY 声明。硬编码列表的固有风险是「拼错」
// 与「把不存在的表写进来」，后者会让门对该表彻底失效却毫无征兆。
func TestParentsAreDeclaredInDDL(t *testing.T) {
	root := repoRoot(t)
	var stmts []string
	err := filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.IsDir() {
			switch info.Name() {
			case ".git", "node_modules", "vendor", "web", "bin", ".build-local":
				return filepath.SkipDir
			}
			return nil
		}
		// ★ 2026-10-06（R47）：`.sql.skip` 必须一并收进来。
		//
		// `404050630` 把 830 改标成
		// `830_ursm_node_snapshot_min_partitioned.sql.skip`（它是一条
		// manual-by-design 迁移：无人值守升级会 RENAME 一张 10GB 在线表）。
		// 该扩展名以 `.skip` 结尾 ⇒ 被下面这条 `.sql` 后缀判断整个排除
		// ⇒ 本门扫不到它的 `PARTITION BY` 声明 ⇒
		// `TestParentsAreDeclaredInDDL` 把**仍然存在**的父表
		// `ursm_node_snapshot_min` 报成「拼错或已下线」。
		//
		// 为什么必须收：`.sql.skip` 是本仓既有的「不投递、但保留 DDL」
		// 形态（见 bg/partition_manager.go:39 对 336 的记述），
		// DDL 仍是仓内关于该表形状的**唯一声明来源**。
		// 排除它 ⇒ 任何改标为 skip 的分区表都会让本门失效，
		// 且失效方向是「悄悄少扫」而不是「报错」。
		//
		// ⚠ 只改这一处，不改下面 :255 那处：那是 DDL 文件**计数**，
		// 语义上只数真正会投递的 .sql；把 skip 计进去会漂移它的基线。
		//
		// 负控（去掉 `.sql.skip` 那一半）⇒ 精确复现原红：
		//   guard_test.go:223: 父表清单里的 "ursm_node_snapshot_min" … 找不到
		if !strings.HasSuffix(p, ".sql") && !strings.HasSuffix(p, ".sql.skip") {
			return nil
		}
		b, rerr := os.ReadFile(p)
		if rerr != nil {
			return nil
		}
		txt := commentStripRE.ReplaceAllString(string(b), "")
		for _, s := range strings.Split(txt, ";") {
			if strings.Contains(strings.ToUpper(s), "PARTITION BY") {
				stmts = append(stmts, strings.ToUpper(s))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk: %v", err)
	}
	if len(stmts) < 50 {
		t.Fatalf("只扫到 %d 条 PARTITION BY 语句，扫描范围疑似失效（仓内应有近百条）", len(stmts))
	}
	// 迁移 860（2026-10-14）把 request_logs 族改名 `_` 前缀后，清单里的
	// 前缀名在静态 DDL 里没有 PARTITION BY 声明——它们的声明经 RENAME 链
	// 落在旧名上。与 admin 包 liveRelations 的迁移文本重放同一条路：
	// `ALTER TABLE <old> RENAME TO <new>` 让 <new> 继承 <old> 的声明。
	renamedTo := map[string]bool{}
	ren := regexp.MustCompile(`(?i)ALTER\s+TABLE\s+(?:public\.)?([a-z_][a-z0-9_]*)\s+RENAME\s+TO\s+(?:public\.)?([a-z_][a-z0-9_]*)`)
	err = filepath.Walk(filepath.Join(root, "sql", "migrations"), func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || !(strings.HasSuffix(p, ".sql") && !strings.HasSuffix(p, ".down.sql")) {
			return nil
		}
		b, rerr := os.ReadFile(p)
		if rerr != nil {
			return nil
		}
		for _, m := range ren.FindAllStringSubmatch(string(b), -1) {
			renamedTo[strings.ToLower(m[2])] = true
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk migrations for renames: %v", err)
	}
	for _, name := range partitionParents {
		re := regexp.MustCompile(`\b` + strings.ToUpper(name) + `\b`)
		found := false
		for _, s := range stmts {
			if re.MatchString(s) {
				found = true
				break
			}
		}
		if !found && renamedTo[strings.ToLower(name)] {
			found = true
		}
		if !found {
			t.Errorf("父表清单里的 %q 在仓内 DDL 中找不到 PARTITION BY 声明（含 RENAME 链）："+
				"要么拼错，要么该表已改名/已下线——两种都要立刻改清单", name)
		}
	}
}

// TestPartitionParentsAreExhaustive 补 TestParentsAreDeclaredInDDL 缺的**反向**判据。
//
// 既有那道门只做正向：「清单里的每个名字在 DDL 里确有 PARTITION BY」。它挡得住
// 拼错与「把不存在的表写进白名单」，但**挡不住新迁移加一个分区父表而没人登记** ——
// 而 objective 的红线是「**所有**的大数据表是 hot+分区（columnar）表，
// 更新、删除只能在 hot 表中进行」。一张新分区表若没进清单，它上面的
// Go 写操作会被本门**完全放过**，且没有任何征兆。
//
// 201 号实测：当前树**没有**这个缺口（DDL 侧发现的父表与 32 条清单恰好一致，
// 多一张少一张都没有）。所以这道门现在守的是**将来**，不是现状 —— 但
// 「今天恰好没有」和「明天也不会有」之间，差的正是这道判据。
//
// 为什么必须自带覆盖下限：本门判据的形式是「集合相等」，而**空集合也相等**。
// 若抽取逻辑某天坏掉（DDL 形态变了、路径过滤写错、换行解析退化），它会抽出
// 0 个父表、比对通过、安静下来。所以下限取**贴近实测值的下界**，且把实测值
// 一起打出来，便于日后校准 —— 一个只会 Logf 的覆盖数字是装饰，不是守卫。
func TestPartitionParentsAreExhaustive(t *testing.T) {
	root := repoRoot(t)

	// 锚在 CREATE TABLE 上取名，并**取点分路径的最后一段**。
	//
	// 只认 `public.` 前缀是错的：641_local_shared_platform_schema_fixup.sql:41 写的是
	// `CREATE TABLE IF NOT EXISTS platform.platform_outbox (`，naive 正则会把 **schema 名**
	// platform 当成表名，于是凭空多出一张「清单里没有的父表」。
	// 这与基线 :164 的 PL/pgSQL 格式串让 ALTER 变体误抓 schema 名 public 是同一类假阳性，
	// 两次都是「先把抓到的名字当表名，再怀疑清单」——顺序反了。
	//
	// 同时**不要**改用 `ALTER TABLE … ATTACH PARTITION`：实测那个形态贡献 0 个独有父表
	//（涉及的表都已被 PARTITION BY 收全），只贡献假阳性 —— 零收益的模式要拿掉，不是修补。
	nameRe := regexp.MustCompile(`(?is)CREATE\s+TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?([a-z_][a-z0-9_]*(?:\s*\.\s*[a-z_][a-z0-9_]*)*)`)

	found := map[string]string{} // 小写表名 -> 声明它的第一个 .sql
	sqlFiles := 0
	err := filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.IsDir() {
			switch info.Name() {
			case ".git", "node_modules", "vendor", "web", "bin", ".build-local":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".sql") {
			return nil
		}
		b, rerr := os.ReadFile(p)
		if rerr != nil {
			return nil
		}
		sqlFiles++
		rel := filepath.ToSlash(p)
		if abs, e := filepath.Rel(root, p); e == nil {
			rel = filepath.ToSlash(abs)
		}
		for _, s := range strings.Split(commentStripRE.ReplaceAllString(string(b), ""), ";") {
			up := strings.ToUpper(s)
			if !strings.Contains(up, "PARTITION BY") {
				continue
			}
			m := nameRe.FindStringSubmatch(s)
			if m == nil {
				continue
			}
			// 取最后一段：`platform.platform_outbox` → `platform_outbox`。
			// 清单里是**不带 schema** 的表名，跨 schema 的同名表也据此归一。
			path := m[1]
			if i := strings.LastIndex(path, "."); i >= 0 {
				path = path[i+1:]
			}
			name := strings.ToLower(strings.TrimSpace(path))
			if name == "" {
				continue
			}
			if _, dup := found[name]; !dup {
				found[name] = rel
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk: %v", err)
	}

	// 覆盖面下限：先证「扫到东西了」，再谈集合比较。
	// 199 号教训：下限只能证明「我数到了」，不能证明「我数对了」—— 所以
	// 阈值贴着实测值取（实测 32 个父表），并在失败时把实际抽到的名字打出来。
	const minParents = 25 // 实测 33；留 8 的余量给「合法新增父表时同步登记」
	if len(found) < minParents {
		t.Fatalf("只从 %d 个 .sql 里抽出 %d 个分区父表（下限 %d）：抽取逻辑很可能已失效，"+
			"此时「集合相等」会与空集合同步为真而安静通过。抽到的：%v",
			sqlFiles, len(found), minParents, keysOf(found))
	}

	known := map[string]bool{}
	for _, n := range partitionParents {
		known[n] = true
	}
	var missing []string
	for name, src := range found {
		if !known[name] {
			missing = append(missing, fmt.Sprintf("%s <- %s", name, src))
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("DDL 里有 %d 个分区父表不在 partitionParents 清单里（守卫看不见它们上面的写操作）：\n  %s\n"+
			"  修法：把它们加进 parents.go 清单，并给每张表补 TestNoParentTableDMLBeyondKnown 的登记理由"+
			"（若该表确无 Go 侧写操作，加进清单即可，登记项可不加）。\n"+
			"  这道门与 TestParentsAreDeclaredInDDL 是互补的两向：那边查「清单里的都在」，\n"+
			"  这边查「DDL 里的都在」——只有单向时，父表清单会静默腐化。",
			len(missing), strings.Join(missing, "\n  "))
	}
	t.Logf("从 %d 个 .sql 抽出 %d 个分区父表，清单 %d 条，缺 %d 条", sqlFiles, len(found), len(partitionParents), len(missing))
}

func keysOf(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// 扫描器自身的编译健全性：仓内 Go 源必须能解析。若解析被静默跳过
// （CollectViolations 里 `parse 失败就 return nil`），扫描范围会在无人
// 察觉的情况下缩水，门变成恒绿。
func TestScannerParsesRepoGo(t *testing.T) {
	root := repoRoot(t)
	fset := token.NewFileSet()
	var parsed, failed int
	_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			if err == nil && info != nil && info.IsDir() {
				switch info.Name() {
				case ".git", "node_modules", "vendor", "web", "bin", ".build-local":
					return filepath.SkipDir
				}
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		if _, perr := parser.ParseFile(fset, p, nil, 0); perr != nil {
			failed++
			if failed <= 3 {
				t.Errorf("解析失败 %s: %v", p, perr)
			}
			return nil
		}
		parsed++
		return nil
	})
	if failed > 0 {
		t.Errorf("共 %d 个 .go 文件解析失败", failed)
	}
	if parsed < 500 {
		t.Errorf("只解析到 %d 个 .go 文件，扫描范围疑似缩水", parsed)
	}
	t.Logf("解析 %d 个非测试 .go 文件", parsed)
}

var commentStripRE = regexp.MustCompile(`--[^\n]*`)
