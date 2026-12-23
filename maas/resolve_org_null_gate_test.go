package maas

import (
	"os"
	"strings"
	"testing"
)

// TestResolveOrgColumnNeverNull pins the SQL shape that makes the
// "user exists but no organization" branch actually reachable.
//
// ★ 2026-12-23（12h 审计轮 B-01 修正）★
//
// R-L463-2 的承诺是「resolve 失败仍交还已解析出的 userID，只跳过组织层」。
// 该承诺的实现落在 `resolveUserOrgWithDefault` 的 `orgID == 0` 分支上。
//
// ★ 但生产可达路径原本**到不了那个分支** ★：SQL 写的是
// `COALESCE(u.org_id, default_org.id)` —— 两个都为空时结果是 **NULL**，
// 而 pgx v5 对 `NULL → *int` 是**报错**（`cannot scan NULL into *int`），
// 不是写 0 ⇒ 走的是 `err != nil` 分支 ⇒ `return 0, 0, err` ⇒ **userID 被一并清零**
// ⇒ 调用方的 `orgID = 0` 修正根本没机会生效。
//
// ⇒ 修法（在判据层）：SQL 的 COALESCE 补第三个兜底值 `0` ⇒ orgID 永远是非 NULL
//   的 int ⇒ 「orgID 扫成 0」这条分支才真正可达 ⇒ R-L463-2 的语义成立。
//
// ★ 当前现网影响 ★：迁移 `1004B_enforce_org_not_null.sql` 已把 `users.org_id`
//   设为 NOT NULL 并加了自动补齐触发器（211 实测 `users WHERE org_id IS NULL`
//   = 0 行）⇒ 该状态**今天不可达** ⇒ 本修正对现网**行为不变**，属**潜伏缺陷**的
//   收口（防「约束一旦放宽 / 出现未跑 1004B 的环境 ⇒ 承诺静默失效」）。
//
// 本门用源码形状断言钉住「orgID 永远非 NULL」这条不变量（替身无法模拟
// 「pgx 把 NULL 扫成 0」这一真实行为）。
func TestResolveOrgColumnNeverNull(t *testing.T) {
	raw, err := os.ReadFile("deduct_three_tier.go")
	if err != nil {
		t.Fatalf("read deduct_three_tier.go: %v", err)
	}
	src := string(raw)
	idx := strings.Index(src, "COALESCE(u.org_id, default_org.id")
	if idx < 0 {
		t.Fatalf("deduct_three_tier.go: resolve SQL's COALESCE(u.org_id, default_org.id ...) not found")
	}
	segment := src[idx:]
	if end := strings.Index(segment, "\n"); end >= 0 {
		segment = segment[:end]
	}
	if !strings.Contains(segment, "default_org.id, 0)") {
		t.Errorf("deduct_three_tier.go: resolve SQL's COALESCE must carry the third fallback `0` "+
			"(⇒ orgID 永远是非 NULL int ⇒ R-L463-2 的「orgID==0 时仍交还 userID」分支才可达；"+
			"当前写法在两个源都为空时返回 NULL ⇒ pgx 报错 ⇒ userID 被一并清零) — got: %s", segment)
	}
}
