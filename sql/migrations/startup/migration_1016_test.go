// sql/migrations/startup/migration_1016_test.go —— 视图「原因优先级」迁移的契约门
// （★ 2026-12-21 批判式审计轮 ★）
//
// ★★ 这道门钉的是什么 ★★
//
// ★ G4 半开兜底的 F1 根因：周期配额耗尽（quota_state='periodic_exhausted'）在
// ★ 写入路径上**同时**把 availability_state 置为 'suspended'
// ★（domains/credential/writer.go 的 KindQuotaPeriodic 分支）
// ★ ⇒ 视图 unavailable_reason 的 CASE 先命中 'availability_suspended'
// ★ ⇒ 对外报的原因是「人工挂起」，而不是「周期配额」
// ★ ⇒ loadHalfOpenFallback 词表里的 'quota_periodic_exhausted' 永远命中不到。
//
// ★ 所以判据不是「文件里有这个字符串」，而是**顺序**：
// ★ 周期配额分支必须**排在** suspended 分支之前 ⇒ 本门用下标比较来判。
//
// ★ 同时钉住「只改口径、不改可路由性」：is_routable 的 quota_state 排除项
// 必须仍然包含 'periodic_exhausted' ⇒ 迁移不得把周期配额凭据放进可路由集合。

package startup

import (
	"os"
	"strings"
	"testing"
)

func TestMigration1016QuotaReasonPriorityBranch(t *testing.T) {
	raw, err := os.ReadFile("1016_v_routable_credential_models_quota_reason_priority.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := string(raw)

	for _, required := range []string{
		"BEGIN;",
		"CREATE OR REPLACE VIEW public.v_routable_credential_models",
		"WHEN c.quota_state = 'periodic_exhausted' THEN 'quota_periodic_exhausted'",
		"WHEN c.availability_state = 'suspended' THEN 'availability_suspended'",
		"GRANT SELECT ON public.v_routable_credential_models TO PUBLIC;",
		"COMMENT ON VIEW public.v_routable_credential_models",
		"COMMIT;",
	} {
		if !strings.Contains(sql, required) {
			t.Errorf("migration 1016 缺 %q", required)
		}
	}

	// ★ 顺序判据：周期配额分支必须排在 suspended 分支之前。
	quotaIdx := strings.Index(sql, "WHEN c.quota_state = 'periodic_exhausted' THEN 'quota_periodic_exhausted'")
	suspendedIdx := strings.Index(sql, "WHEN c.availability_state = 'suspended' THEN 'availability_suspended'")
	if quotaIdx < 0 || suspendedIdx < 0 {
		t.Fatalf("migration 1016 缺少两个分支（quota=%d suspended=%d）", quotaIdx, suspendedIdx)
	}
	if quotaIdx > suspendedIdx {
		t.Errorf("★ 周期配额分支排在了 suspended 分支之后（quota=%d > suspended=%d）⇒ "+
			"视图仍会把周期配额报成 availability_suspended ⇒ G4 周期配额半开分支依旧不可达 ★",
			quotaIdx, suspendedIdx)
	}

	// ★ 只改口径、不改可路由性：is_routable 必须继续排除周期配额。
	if !strings.Contains(sql,
		"c.quota_state NOT IN ('permanently_exhausted', 'balance_exhausted', 'periodic_exhausted')") {
		t.Error("★ migration 1016 动了 is_routable 的 quota_state 排除项 ⇒ " +
			"周期配额凭据可能被放进可路由集合 ★")
	}
}

// TestMigration1016ObjectsSnapshotIsInSync —— 迁移与 sql/objects 的视图快照必须同序，
// 否则「迁移改了、对象快照没改」⇒ 两份真相 ⇒ 下一轮审计又要重新对一遍。
func TestMigration1016ObjectsSnapshotIsInSync(t *testing.T) {
	raw, err := os.ReadFile("../../objects/views/v_routable_credential_models.sql")
	if err != nil {
		t.Fatal(err)
	}
	snapshot := string(raw)

	quotaIdx := strings.Index(snapshot,
		"WHEN (c.quota_state = 'periodic_exhausted'::text) THEN 'quota_periodic_exhausted'::text")
	suspendedIdx := strings.Index(snapshot,
		"WHEN (c.availability_state = 'suspended'::text) THEN 'availability_suspended'::text")
	if quotaIdx < 0 {
		t.Fatal("★ 对象快照缺「周期配额分支」⇒ 与 migration 1016 不同步 ★")
	}
	if suspendedIdx < 0 {
		t.Fatal("★ 对象快照缺「suspended 分支」")
	}
	if quotaIdx > suspendedIdx {
		t.Errorf("★ 对象快照的分支顺序与迁移不一致（quota=%d > suspended=%d）★", quotaIdx, suspendedIdx)
	}
}
