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
