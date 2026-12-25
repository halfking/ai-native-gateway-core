package maas

import (
	"errors"
	"testing"
)

// TestIsUndefinedTableErrNarrowed：判定只认「关系不存在」。
func TestIsUndefinedTableErrNarrowed(t *testing.T) {
	if isUndefinedTableErr(nil) {
		t.Fatal("nil error must be false")
	}
	if !isUndefinedTableErr(errors.New(`ERROR: relation "period_quota_policies" does not exist (SQLSTATE 42P01)`)) {
		t.Fatal("42P01 must be detected")
	}
	// ★ 真故障不得被当成「迁移未应用」⇒ 否则周期额度静默失效且无告警。
	if isUndefinedTableErr(errors.New(`ERROR: column "credits_charged" does not exist (SQLSTATE 42703)`)) {
		t.Fatal("42703（列不存在）是真故障，不得判为迁移未应用")
	}
	if isUndefinedTableErr(errors.New(`ERROR: database "gw" does not exist (SQLSTATE 3D000)`)) {
		t.Fatal("数据库不存在是真故障，不得判为迁移未应用")
	}
	if isUndefinedTableErr(errors.New("connection refused")) {
		t.Fatal("unrelated error must not be treated as missing table")
	}
}
