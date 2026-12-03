package metrics

import (
	"regexp"
	"strings"
	"testing"
)

// ★ user 档 clients/tasks 维度必须按 owner_user 收窄（审计 2026-11-29：
// 实测 user 档 clients 返回与 admin 同量 50 条——Owner 字段与 SQL 条件均缺失）。
// 变异：删掉 sessionDimensionBase 里的 `($8='' OR d.owner_user=$8)` ⇒ 本判据红。
func TestSessionDimensionBaseNarrowsByOwner(t *testing.T) {
	if !strings.Contains(sessionDimensionBase, SessionDimensionOwnerWhereForTest) {
		t.Fatalf("sessionDimensionBase lost owner narrowing %q", SessionDimensionOwnerWhereForTest)
	}
}

// 占位符与 args 数量必须逐个对上：list 形态 args=7+owner+org+limit+offset=11，detail 形态=9
// （2026-12-04 审计轮：org 收窄 $9 追加在 owner $8 之后 —— 追加不重排，既有 $1-$8 语义零漂移）。
func TestSessionDimensionPlaceholderArity(t *testing.T) {
	maxIdx := func(s string) int {
		m := 0
		for _, g := range regexp.MustCompile(`\$(\d+)`).FindAllStringSubmatch(s, -1) {
			n := 0
			for _, c := range g[1] {
				n = n*10 + int(c-'0')
			}
			if n > m {
				m = n
			}
		}
		return m
	}
	if got := maxIdx(sessionDimensionBase + sessionDimensionDetail); got != 9 {
		t.Fatalf("detail statement max placeholder = $%d, want $9 (7 原参数 + owner + org)", got)
	}
	if got := maxIdx(sessionDimensionBase + sessionDimensionList); got != 11 {
		t.Fatalf("list statement max placeholder = $%d, want $11 (org 之后 limit/offset 顺延)", got)
	}
}
