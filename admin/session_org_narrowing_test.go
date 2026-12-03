package admin

// 组织收窄（2026-12-02 用户综合信息轮）的源码钉测 —— 沿
// TestSessionRankingHandlerUsesQueryBuilder / TestSessionDimensionHandlerCarriesOwner
// 的既有范式（变异守卫：对应字段落丢 ⇒ 本文件当场红）。
//
// 三面：
//   ① rankings 面板 —— buildSessionRankingQuery 必须把 scope.org 传进
//     SessionRequestRankingQuery.Org（漏传 ⇒ 组织层看板退化为租户全量）；
//   ② people/detail/overview 面板 —— handleSessionPeopleV2 必须把 scope.org
//     传进 SessionPeopleQuery.Org 与 SessionAnalyticsOverviewQuery.Org；
//   ③ 角色闸 —— prepareSessionRankingScope 内必须有 organizations 租户归属
//     校验（tenant_admin 传别家租户的组织 ⇒ 403）。

import (
	"os"
	"strings"
	"testing"
)

func TestSessionRankingQueryCarriesOrg(t *testing.T) {
	src, err := os.ReadFile("session_request_rankings_v2.go")
	if err != nil {
		t.Fatal(err)
	}
	// gofmt 会对齐 struct 字段冒号 ⇒ 用「键名 + 冒号 + 键值」的宽松匹配。
	if !strings.Contains(strings.Join(strings.Fields(string(src)), " "), "Org: scope.org") {
		t.Fatal("buildSessionRankingQuery 未把 scope.org 传入 SessionRequestRankingQuery（组织层看板会退化为租户全量）")
	}
}

func TestSessionPeopleHandlerCarriesOrg(t *testing.T) {
	src, err := os.ReadFile("session_people_v2.go")
	if err != nil {
		t.Fatal(err)
	}
	// gofmt 宽松匹配后数落点：people 窗口与 overview 查询两处都要带。
	flat := strings.Join(strings.Fields(string(src)), " ")
	if strings.Count(flat, "Org: scope.org") < 2 {
		t.Fatalf("handleSessionPeopleV2 的 org 收窄落点不足（people 与 overview 两处都要带 Org: scope.org），实际 %d 处", strings.Count(flat, "Org: scope.org"))
	}
}

func TestPrepareSessionRankingScopeValidatesOrgTenant(t *testing.T) {
	src, err := os.ReadFile("session_request_rankings_v2.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, frag := range []string{
		`SELECT tenant_id FROM organizations WHERE id::text = $1`,
		`"org scope is outside the tenant"`,
		`"org scope requires an administrator role"`,
	} {
		if !strings.Contains(string(src), frag) {
			t.Fatalf("prepareSessionRankingScope 缺少组织角色闸片段 %q（tenant_admin 越租户传 org_id 必须被 403）", frag)
		}
	}
}

// SQL 侧：四个查询族的 org 谓词必须真的在位（谓词被删 ⇒ 组织层收窄失效）。
func TestSessionOrgNarrowingSQLPredicates(t *testing.T) {
	cases := []struct {
		file string
		frag string
	}{
		{"../domains/metrics/request_session_rankings.go", "($5='' OR org_id=$5)"},
		{"../domains/metrics/request_session_people.go", "(p.org='' OR m.org_id=p.org)"},
		{"../domains/metrics/request_session_overview.go", "($6='' OR m.org_id=$6)"},
		// clients/tasks 维度（2026-12-04 审计轮补：此前漏收窄，组织层看板的
		// 维度面板仍显示租户全量）。
		{"../domains/metrics/request_session_dimensions.go", "($9='' OR m.org_id=$9)"},
	}
	for _, tc := range cases {
		src, err := os.ReadFile(tc.file)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(src), tc.frag) {
			t.Fatalf("%s 缺少 org 收窄谓词 %q（组织层收窄失效 = 越权放大）", tc.file, tc.frag)
		}
	}
}

// 维度 handler 必须把 scope.org 传进 SessionDimensionQuery（对偶钉测，
// 沿 TestSessionDimensionHandlerCarriesOwner 范式；变异：删掉 Org: scope.org ⇒ 红）。
func TestSessionDimensionHandlerCarriesOrg(t *testing.T) {
	src, err := os.ReadFile("session_dimensions_v2.go")
	if err != nil {
		t.Fatal(err)
	}
	flat := strings.Join(strings.Fields(string(src)), " ")
	if !strings.Contains(flat, "Org: scope.org") {
		t.Fatal("handleSessionDimensionV2 未把 scope.org 传入 SessionDimensionQuery（组织层维度面板退化为租户全量）")
	}
}
