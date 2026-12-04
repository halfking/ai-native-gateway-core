package maas

// idem_pool_scope_test.go —— 「同口径幂等查询」的三处口径对拍门
// （★ 2026-12-04 12h 修订审计轮补 ★）
//
// ★★★ **★ 这个门为什么存在（★ 一次真实缺陷的复盘 ★）★★ ★：
//
//	★ 2026-12-03 的「三级钱包幂等性修复」（eee3b2cbf）在**三层路径**的幂等查询上加了
//	  `AND pool IS NULL`（★ 因为三层路径对同一 request_id 写 **3 行** consume：
//	    租户层 pool=NULL、组织层 pool='org_wallet'、用户层 pool='user_wallet' ★）
//	  ⇒ 不加过滤时 SUM 返回 600 而不是 200 ⇒ 幂等判定被污染 ★
//
//	★ 而【同款查询在仓里有三处】、★ 那一轮**只改了三处中的一处**：
//	  ① maas/deduct_three_tier.go —— 三层路径 ⇒ `AND pool IS NULL` ✔（已修）
//	  ② maas/deduct_credits.go   —— 单层扣费 ⇒ **原先无 pool 过滤** ✘
//	  ③ maas/service.go           —— token 计费 ⇒ **原先无 pool 过滤** ✘
//
//	★ **后果**：★ 同一个 request_id 先后走过三层路径与单层路径时
//	  ⇒ ②③ 的 alreadyCharged 被多算成 3 倍（600 而不是 200）
//	  ⇒ 返回给调用方的「已扣额」被放大 ⇒ 写进 reqLog.CreditsCharged / 对账流水后口径偏差 3 倍 ★
//
//	★★ **★ 而【不能照抄 `pool IS NULL`】★★ ★：
//
//	★ 单层路径自己的消费行 pool 取值域是 **NULL / 'purchased' / 'granted' / 'token_plan'**
//	  ⇒ 若照抄 `pool IS NULL`，★ 这些行会被排除 ⇒ SUM 恒为 0
//	  ⇒ 幂等**完全失效** ⇒ 每次都重新扣费 ⇒ **比原缺陷更糟（重复扣费）** ★
//
//	★ ⇒ 故正确口径是「**排除三层专属的那两个 pool 取值**」、
//	  而**不是**「只留 NULL」 ★
//
// ★★★ **★ 本门的作用 ★★★：
//
//	★ 钉住三处查询的 pool 口径**互相对齐且各守自己的取值域** ★
//	★ ⇒ 任何人再动其中一处而不动另两处 ⇒ 本门立刻红 ★

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// idemRepoRoot 从当前目录往上找仓根（找 go.mod）。
func idemRepoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("找不到仓根（★ 往上没找到 go.mod ★）")
		}
		dir = parent
	}
}

// idemQueryBlock 取出某文件里「幂等求和查询」的 SQL 片段。
//
//	★ 锚点：★ `COALESCE(SUM(-amount), 0)::bigint` ★
//	★ 取到 `ORDER BY id, created_at DESC` 为止（★ 那是该子查询的收口 ★）
func idemQueryBlock(t *testing.T, rel string) string {
	t.Helper()
	root := idemRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatalf("读 %s: %v", rel, err)
	}
	src := string(raw)
	const start = "COALESCE(SUM(-amount), 0)::bigint"
	i := strings.Index(src, start)
	if i < 0 {
		t.Fatalf("%s 里找不到幂等求和查询", rel)
	}
	rest := src[i:]
	const end = "ORDER BY id, created_at DESC"
	j := strings.Index(rest, end)
	if j < 0 {
		t.Fatalf("%s 里的幂等求和查询缺少收口锚点 %q", rel, end)
	}
	return rest[:j+len(end)]
}

// TestIdempotencyQueryPoolScopeIsAligned 门：三处幂等查询的 pool 口径必须各守其取值域。
func TestIdempotencyQueryPoolScopeIsAligned(t *testing.T) {
	cases := []struct {
		rel  string
		must []string
		ban  []string
	}{
		{
			// ① 三层路径：★ 租户层那一行就是 pool IS NULL ⇒ 只取租户层 ★
			rel:  "maas/deduct_three_tier.go",
			must: []string{"pool IS NULL"},
			// ★ 不能带「排除三层专属值」那套 ⇒ 那是单层路径的口径 ★
			ban: []string{"org_wallet"},
		},
		{
			// ② 单层扣费：★ 排除三层专属值、★ 但保留自己的 NULL/purchased/granted/token_plan ★
			rel:  "maas/deduct_credits.go",
			must: []string{"pool IS NULL OR pool NOT IN ('org_wallet','user_wallet')"},
			ban:  []string{},
		},
		{
			// ③ token 计费：★ 同 ② ★
			rel:  "maas/service.go",
			must: []string{"pool IS NULL OR pool NOT IN ('org_wallet','user_wallet')"},
			ban:  []string{},
		},
	}
	for _, c := range cases {
		q := idemQueryBlock(t, c.rel)
		for _, frag := range c.must {
			if !strings.Contains(q, frag) {
				t.Errorf("%s 的幂等查询缺少 pool 口径片段 %q\n实际片段：\n%s", c.rel, frag, q)
			}
		}
		for _, frag := range c.ban {
			if strings.Contains(q, frag) {
				t.Errorf("%s 的幂等查询不该含片段 %q（★ 那是别的路径的口径 ★）\n实际片段：\n%s", c.rel, frag, q)
			}
		}
	}
}

// TestIdempotencyQueryPoolScope_ThreeTierPoolsAreExcluded 单层路径的负控：
//
//	★ 「三层专属的两个 pool 取值」必须真的被排除 ——
//	  否则同一 request_id 走过三层路径后、单层路径的 SUM 仍然是 3 倍 ★
func TestIdempotencyQueryPoolScope_ThreeTierPoolsAreExcluded(t *testing.T) {
	for _, rel := range []string{"maas/deduct_credits.go", "maas/service.go"} {
		q := idemQueryBlock(t, rel)
		for _, pool := range []string{"org_wallet", "user_wallet"} {
			if !strings.Contains(q, pool) {
				t.Errorf("%s 的幂等查询没有排除三层专属 pool %q\n实际片段：\n%s", rel, pool, q)
			}
		}
	}
}

// TestIdempotencyQueryPoolScope_SingleTierPoolsAreKept 单层路径的正控：
//
//	★ 单层路径自己的消费行 pool 取值域**必须仍然被计入** ★
//	★ 否则幂等恒为 0 ⇒ **每次都重新扣费**（比原缺陷更糟）★
func TestIdempotencyQueryPoolScope_SingleTierPoolsAreKept(t *testing.T) {
	for _, rel := range []string{"maas/deduct_credits.go", "maas/service.go"} {
		q := idemQueryBlock(t, rel)
		// ★ 判据：★ 必须以「pool IS NULL OR ...」开头 ⇒ 说明 NULL 行仍然计入 ★
		if !strings.Contains(q, "pool IS NULL OR pool NOT IN") {
			t.Errorf("%s 的幂等查询没有保留 NULL 层的消费行（★ 会导致幂等恒为 0 ⇒ 重复扣费 ★）\n实际片段：\n%s", rel, q)
		}
		// ★ 而这三个取值域的单层消费行**不在排除名单里** ★
		for _, pool := range []string{"'purchased'", "'granted'", "'token_plan'"} {
			if strings.Contains(q, "pool NOT IN ('org_wallet','user_wallet',"+pool) {
				t.Errorf("%s 的幂等查询把单层自己的 pool %s 也排除了（★ 会导致重复扣费 ★）", rel, pool)
			}
		}
	}
}
