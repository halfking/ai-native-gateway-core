package db

// replica_pool_budget_gate_test.go —— 连接池按副本分摊的门（2026-12-16 P1-3）。
//
// ★ 这道门钉的是**多副本形态**下的资源预算正确性：
//
//	池子上限是**每进程**的 ⇒ N 个副本 ⇒ 网关一家的总占用是 N 倍
//	⇒ PG 是**多服务共用**实例时（★ 211 实测 max_connections=500、
//	  当前 135 条客户端连接、网关两实例分别占 31 与 20 条 ⇒ 合计 51），
//	  副本数变多会让网关的总占用**线性膨胀**、挤掉其它服务的槽位。
//
// ★ 门的三条腿：
//   ① 分摊函数的口径：floor（合计不超预算）、下限 1（池子不退化成 0）；
//   ② 副本数解析：未设 ⇒ 1（★ 现有单实例部署**行为完全不变**）、
//      非法值 ⇒ 回落 1 且不阻断启动；
//   ③ 接线门：`db.Open` 必须真的分摊，且**显式** DB_MAX_CONNS 时不摊
//      （★ 那是运维的每副本意图）。

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// ── 腿 1：分摊函数口径 ───────────────────────────────────────────────

func TestPoolBudgetForReplicas(t *testing.T) {
	cases := []struct {
		budget  int32
		replica int32
		want    int32
	}{
		// 单副本 ⇒ 原样（★ 零回归面）。
		{32, 1, 32},
		{12, 1, 12},
		// 两副本 ⇒ 一半。
		{32, 2, 16},
		{12, 2, 6},
		// 三副本 ⇒ floor（★ 合计不超过预算）。
		{32, 3, 10}, // 3×10=30 ≤ 32 ✓（ceil 会给 11 ⇒ 33 > 32 ⇒ 超支）
		{10, 3, 3},
		// 预算极小时下限 1（★ 池子不得退化成 0 ⇒ 不得静默变 no-DB 模式）。
		{1, 4, 1},
		{2, 8, 1},
	}
	for _, c := range cases {
		got := poolBudgetForReplicas(c.budget, c.replica)
		if got != c.want {
			t.Errorf("poolBudgetForReplicas(%d, %d) = %d, want %d", c.budget, c.replica, got, c.want)
		}
	}
}

func TestPoolBudgetForReplicas_NeverExceedsBudget(t *testing.T) {
	// ★ 不变式：N 份之和**不超过**预算（这是「分摊」的语义本身）。
	for replicas := int32(1); replicas <= 16; replicas++ {
		for budget := int32(1); budget <= 64; budget++ {
			per := poolBudgetForReplicas(budget, replicas)
			if per < 1 {
				t.Fatalf("per-replica cap must be ≥ 1 (budget=%d replicas=%d got=%d)", budget, replicas, per)
			}
			if per*replicas > budget && budget >= replicas {
				t.Fatalf("per-replica cap exceeds budget (budget=%d replicas=%d per=%d total=%d)",
					budget, replicas, per, per*replicas)
			}
		}
	}
}

// ── 腿 2：副本数解析 ─────────────────────────────────────────────────

func TestReplicaCountFromEnv(t *testing.T) {
	t.Setenv(replicaCountEnv, "")
	if got := replicaCountFromEnv(); got != 1 {
		t.Fatalf("★ 未设副本数时必须按 1 处理（★ 现有单实例部署行为完全不变），★ 实际 %d", got)
	}
	t.Setenv(replicaCountEnv, "3")
	if got := replicaCountFromEnv(); got != 3 {
		t.Fatalf("副本数解析错误：3 → %d", got)
	}
}

func TestReplicaCountFromEnv_InvalidFallsBackToOne(t *testing.T) {
	for _, bad := range []string{"0", "-2", "abc", "3.5"} {
		t.Setenv(replicaCountEnv, bad)
		if got := replicaCountFromEnv(); got != 1 {
			t.Errorf("★ 非法副本数 %q 必须回落 1（★ 不阻断启动），★ 实际 %d", bad, got)
		}
	}
}

// ── 腿 3（接线门）：db.Open 必须真的分摊 ─────────────────────────────
//
// ★ 只测分摊函数不够：若有人把 db.Open 里的分摊分支删掉，
//
//	腿 1/2 仍全绿，而多副本总占用照样膨胀。
func TestDBOpenDividesPoolCapAcrossReplicas(t *testing.T) {
	src := readMigrationsModeDBGo(t)
	openBody := migrationsModeFuncOf(src, "func Open(ctx context.Context, databaseURL string) (*DB, error) {")

	if !strings.Contains(openBody, "replicaCountFromEnv()") {
		t.Error("db.Open 内没有读 replicaCountFromEnv ——池上限没有按副本分摊")
	}
	if !strings.Contains(openBody, "poolBudgetForReplicas(") {
		t.Error("db.Open 内没有调用 poolBudgetForReplicas —— 分摊函数没被接线")
	}
	// ★ 显式 DB_MAX_CONNS 时**不摊**（那是运维的每副本意图）。
	if !strings.Contains(openBody, "poolMaxConnsEnvExplicit()") {
		t.Error("db.Open 内没有检查 poolMaxConnsEnvExplicit —— " +
			"运维显式设的每副本上限会被误摊薄")
	}

	// ★★ 死分支盲区（★ 本轮变异自证真抓到的）：★★
	//
	//   上面几条断言只查「字符串在不在」⇒ 一句
	//   `if replicas := replicaCountFromEnv(); false && replicas > 1 {`
	//   就能让门**全绿**而分摊**根本没生效** ⇒ ⇒ 必须额外断言：
	//
	//   ① 分摊分支的**条件**里没有恒假项（false / 0 / never）；
	//   ② 分摊的**结果**真的写回了 cfg.MaxConns。
	//
	//   ★ 为什么要专门防这一类：这类变异（把分支条件改成恒假）在真实代码里
	//     极常见——「先加个开关later 打开」的半成品、`&& false` 的临时禁用、
	//     或复制粘贴时把条件写坏 ⇒ ⇒ 门必须能抓住它。
	if strings.Contains(openBody, "false && replicas") {
		t.Error("★ db.Open 的分摊分支条件里含恒假项（false && …）—— " +
			"分摊**根本没生效**，而上面的字符串断言仍然会绿")
	}
	// ★ 分摊结果必须写回 cfg.MaxConns（而不是算完丢掉）。
	if !strings.Contains(openBody, "cfg.MaxConns = poolBudgetForReplicas(") {
		t.Error("db.Open 内没有把分摊结果写回 cfg.MaxConns —— " +
			"分摊算出来了却没生效（死分支的另一种形态）")
	}
}

// ── 腿 4：副节点 env 派生必须声明副本数 ─────────────────────────────

func TestSecondaryEnvDerivationDeclaresReplicaCount(t *testing.T) {
	src, err := os.ReadFile("../scripts/deploy-seamless-docker.sh")
	if err != nil {
		t.Fatalf("read deploy-seamless-docker.sh: %v", err)
	}
	s := string(src)
	if !strings.Contains(s, "LLM_GATEWAY_REPLICA_COUNT") {
		t.Error("副节点 env 派生里没有 LLM_GATEWAY_REPLICA_COUNT —— " +
			"副本数不被声明 ⇒ 池上限不会按副本分摊 ⇒ 加副本会多吃 PG 槽位")
	}
	// ★ 覆盖键清单里也要有它（否则照抄段会覆盖掉显式派生）。
	//   ★ 用分隔符感知的判定（见 migrations_mode_gate_test.go 的
	//     overrideKeyListed 注释）：相邻字面量匹配在「往后加新键」时会假红。
	if !overrideKeyListed(s, "LLM_GATEWAY_REPLICA_COUNT") {
		t.Error("覆盖键清单里没有 LLM_GATEWAY_REPLICA_COUNT —— " +
			"照抄段会把主槽的值写进副节点 env，覆盖掉显式派生")
	}
}

// ── 腿 5：主槽未声明副本数时必须提醒（2026-12-17，211 实测缺口）──────
//
// ★ 为什么需要：副节点派生 env 时显式写了 LLM_GATEWAY_REPLICA_COUNT，
//
//	但**主槽**的 env 是运维事实源、脚本不改它。211 实测主槽未声明
//	⇒ db/db.go:105 的分摊条件 `replicas > 1` 不成立 ⇒ **主槽吃满单副本上限**
//	⇒ 双副本总预算 = 主槽满额 + 副节点 N，与「按副本分摊」意图不符。
//	⇒ 起副节点时必须有一条**运维可见**的提醒（只 warn，不改主槽 env）。
//
// ★ 判据要指名形态，而且必须是**行为判据**（不只是「字符串在不在」）：
//
//	① 必须真的**检查主槽 env**（同一行里同时出现 grep -qE +
//	   LLM_GATEWAY_REPLICA_COUNT + _gw_env_file）；
//	② 该行不得含恒假/恒真项（否则是死分支，字符串断言照样绿）；
//	③ 必须真的 warn（否则运维看不到）；
//	④ ★ 把该行的 ERE 模式**抽出来真跑**：必须同时命中
//	   「裸键」与「export 前缀」两种写法（★ 211 的 env 是
//	   `export KEY=value` 形态 —— 只写裸键形态的模式会让提醒永不触发，
//	   而纯文本断言对这种漏网**完全无感**），且不得命中注释行/前缀碰撞行。
func TestSecondaryStartWarnsWhenPrimaryLacksReplicaCount(t *testing.T) {
	src, err := os.ReadFile("../scripts/deploy-seamless-docker.sh")
	if err != nil {
		t.Fatalf("read deploy-seamless-docker.sh: %v", err)
	}
	s := string(src)

	var hit string
	for _, line := range strings.Split(s, "\n") {
		if strings.Contains(line, "grep -qE") &&
			strings.Contains(line, "LLM_GATEWAY_REPLICA_COUNT") &&
			strings.Contains(line, "_gw_env_file") {
			hit = line
			break
		}
	}
	if hit == "" {
		t.Fatal("★ 起副节点时没有「检查主槽 env 是否声明 LLM_GATEWAY_REPLICA_COUNT」的行 —— " +
			"主槽未声明时无人提醒 ⇒ 主槽池不按副本分摊（吃满单副本上限）⇒ " +
			"双副本总预算超预期（211 实测缺口）")
	}
	if strings.Contains(hit, "false &&") || strings.Contains(hit, "true ||") {
		t.Errorf("★ 主槽 REPLICA_COUNT 检查行含恒假/恒真项 —— 提醒是死分支：%s", hit)
	}
	// ★ 2026-12-17 变异实测漏网补口：去掉取反（`if grep -qE …; then warn`）
	//   会让上面①②③④ 四道判据**全部照绿**，但语义整个反过来 ——
	//   主槽**已声明**时才提醒、真正未声明时反而静默。⇒ 必须钉住取反形态。
	if !strings.Contains(hit, "if ! grep -qE") {
		t.Errorf("★ 主槽 REPLICA_COUNT 检查行不是取反形态（须为 `if ! grep -qE`）—— "+
			"提醒会在主槽已声明时触发、真正未声明时反而静默：%s", hit)
	}
	if !strings.Contains(s, "未声明 LLM_GATEWAY_REPLICA_COUNT") {
		t.Error("★ 有检查但没有 warn 提醒文案 —— 运维看不到这条风险")
	}

	// ── 行为判据：抽出 ERE 模式真跑 ────────────────────────────────
	const marker = `grep -qE "`
	a := strings.Index(hit, marker)
	if a < 0 {
		t.Fatalf("★ 检查行里取不到 ERE 模式（形态变了，请同步本门）：%s", hit)
	}
	rest := hit[a+len(marker):]
	b := strings.Index(rest, `"`)
	if b < 0 {
		t.Fatalf("★ ERE 模式没有闭合引号：%s", hit)
	}
	pat := rest[:b]
	re, err := regexp.CompilePOSIX(pat)
	if err != nil {
		t.Fatalf("★ 检查行的 ERE 模式无法按 POSIX ERE 编译（%v）：%s", err, pat)
	}
	// 正控：两种真实写法都必须命中（211 的 env 是 export 形态）。
	for _, want := range []string{
		"LLM_GATEWAY_REPLICA_COUNT=2",
		"export LLM_GATEWAY_REPLICA_COUNT=2",
		"  export LLM_GATEWAY_REPLICA_COUNT=2",
		"export\tLLM_GATEWAY_REPLICA_COUNT=2",
	} {
		if !re.MatchString(want) {
			t.Errorf("★ 模式 %q 漏掉真实写法 %q ⇒ 主槽明明声明了副本数却误报「未声明」", pat, want)
		}
	}
	// 负控：注释行与前缀碰撞行都不得命中（否则「未声明」永不触发）。
	for _, notWant := range []string{
		"# LLM_GATEWAY_REPLICA_COUNT=2",
		"MY_LLM_GATEWAY_REPLICA_COUNT=2",
		"LLM_GATEWAY_REPLICA_COUNTX=2",
		"LLM_GATEWAY_REPLICA_COUNTS=2",
	} {
		if re.MatchString(notWant) {
			t.Errorf("★ 模式 %q 误命中 %q ⇒ 主槽未声明时不提醒", pat, notWant)
		}
	}
}

// ── 腿 6：主槽环境必须传递副本数（2026-12-18 P1-3 收口）──────────────
//
// ★ 背景：db.Open 已按 LLM_GATEWAY_REPLICA_COUNT 分摊池上限，但
//
//	deploy-seamless-docker.sh 的 gateway.env 是**整文件重写**的，且此前只在
//	副节点 env 派生里写该键 ⇒ 主槽永远读不到它 ⇒ 双副本下主槽仍吃满单副本
//	上限（211 实测：主槽 env 无该键）。本门钉住三条接线：
//	① gateway.env 写入块写它（跨部署保留/运维可手改）；
//	② GW_ENV 注入容器（否则容器里读不到）；
//	③ --via 转发清单含它（否则远端拿不到部署机传入值）；
//	④ 副节点从主槽 env 继承同一值（避免主=3/副=2 的口径漂移）；
//	⑤ 211 入口默认声明 2 副本。
func TestPrimaryReplicaCountPropagation(t *testing.T) {
	script, err := os.ReadFile("../scripts/deploy-seamless-docker.sh")
	if err != nil {
		t.Fatalf("read deploy-seamless-docker.sh: %v", err)
	}
	s := string(script)

	// ① env 写入块（GATEWAY-ENV-WRITE 段内）
	begin := strings.Index(s, "GATEWAY-ENV-WRITE:BEGIN")
	end := strings.Index(s, "GATEWAY-ENV-WRITE:END")
	if begin < 0 || end <= begin {
		t.Fatal("找不到 GATEWAY-ENV-WRITE 段 —— 引擎形状变了，请同步本门")
	}
	writeBlock := s[begin:end]
	if !strings.Contains(writeBlock, "LLM_GATEWAY_REPLICA_COUNT=%q") ||
		!strings.Contains(writeBlock, "MAIN_REPLICA_COUNT") {
		t.Error("GATEWAY-ENV-WRITE 段没有写 LLM_GATEWAY_REPLICA_COUNT——" +
			"gateway.env 整文件重写会把副本数丢掉 ⇒ 主槽永远不分摊")
	}

	// ② GW_ENV 注入
	if !strings.Contains(s, `GW_ENV+=( -e "LLM_GATEWAY_REPLICA_COUNT=${MAIN_REPLICA_COUNT}" )`) {
		t.Error("GW_ENV 没有注入 LLM_GATEWAY_REPLICA_COUNT——容器里读不到 ⇒ 仍不分摊")
	}
	// 主槽值解析必须真的读旧 env 值（跨部署保留），并接受部署机显式变量
	if !strings.Contains(s, `LLM_GATEWAY_REPLICA_COUNT="$(_dd_unq "$MAIN_REPLICA_COUNT")"`) &&
		!strings.Contains(s, `MAIN_REPLICA_COUNT="$(_dd_unq "$MAIN_REPLICA_COUNT")"`) {
		t.Error("主槽副本数解析没有读 gateway.env 既有值（运维手改会被下次部署丢掉）")
	}
	if !strings.Contains(s, `MAIN_REPLICA_COUNT="${LLM_GATEWAY_REPLICA_COUNT:-}"`) {
		t.Error("主槽副本数解析没有接收部署机显式 LLM_GATEWAY_REPLICA_COUNT")
	}

	// ③ --via 转发清单
	fwdStart := strings.Index(s, `for _v in DD_TARGET DD_HOST`)
	fwdEnd := -1
	if fwdStart >= 0 {
		if i := strings.Index(s[fwdStart:], "; do"); i >= 0 {
			fwdEnd = fwdStart + i
		}
	}
	if fwdStart < 0 || fwdEnd < 0 {
		t.Fatal("取不到 _dd_fwd 转发清单 —— 引擎形状变了，请同步本门")
	}
	fwd := s[fwdStart:fwdEnd]
	for _, v := range []string{"DD_REPLICA_COUNT", "LLM_GATEWAY_REPLICA_COUNT"} {
		if !strings.Contains(fwd, v) {
			t.Errorf("--via 转发清单里没有 %s —— 部署机传的值到不了远端", v)
		}
	}

	// ④ 副节点从主槽 env 继承同一值
	if !strings.Contains(s, `dd_read_env_file_value "$_gw_env_file" LLM_GATEWAY_REPLICA_COUNT`) {
		t.Error("副节点派生没有优先读主槽 env 的 LLM_GATEWAY_REPLICA_COUNT——主副副本数会漂移")
	}

	// ⑤ 211 入口默认 2 副本
	entry, err := os.ReadFile("../scripts/deploy-211.sh")
	if err != nil {
		t.Fatalf("read deploy-211.sh: %v", err)
	}
	if !strings.Contains(string(entry), `export DD_REPLICA_COUNT="${DD_REPLICA_COUNT:-2}"`) {
		t.Error("deploy-211.sh 没有默认导出 DD_REPLICA_COUNT=2 —— 211 稳态双副本仍不会分摊")
	}
}
