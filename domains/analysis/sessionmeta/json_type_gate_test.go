package sessionmeta

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// sessionmeta_json_type_gate —— 2026-12-05「211 生产实测」轮新增门。
//
// # 缺陷（生产实况，不是读代码猜的）
//
// 211 的 PG 日志每几秒一条：
//
//	ERROR: COALESCE could not convert type jsonb to json at character 219
//	STATEMENT: SELECT COALESCE(json_agg(json_build_object(…)), '[]'::jsonb)
//	          FROM public.session_tags WHERE tenant_id = $1 AND gw_session_id = $2
//
// 根因：`json_agg(...)` 的返回类型是 **json**；COALESCE 的公共类型解析取了 json；
// 兜底字面量却写成 `'[]'::jsonb` ⇒ PG 需要 jsonb → json 的**赋值转换**
// （PG 不隐式做）⇒ **整条查询每次都失败**。
//
// # 为什么这道门是源码级
//
// 判据是「COALESCE 的兜底字面量类型 == json_agg 的返回类型」，这是**纯源码事实**；
// 真库验证成本高（需要隔离的一次性 PG），且 211 上已经做过一次对拍
// （改前 ERROR / 改后返回 []，见 store.go 的注释）。
//
// ★ 负控自带：同一套判据对着「改回 ::jsonb」的合成体必须判红。

// sessionTagsQueryRe 抽取 store.go 里 SessionTags 用的那条查询。
var sessionTagsQueryRe = regexp.MustCompile(`(?s)SELECT COALESCE\(json_agg\(.*?FROM public\.session_tags`)

// jsonTypeMatchOK 判定一个查询片段里 json_agg 的兜底字面量类型是否与 json_agg 一致。
//
// ★ 只看**可执行文本**（剥掉注释）—— 否则门会因为自己的说明文字恒红
//
//	（仓内对这条坑有既成结论：「纯文本判据会把注释当成 DDL ⇒ 门恒红 ⇒
//	门被关掉 ⇒ 真缺陷没人管」）。
func jsonTypeMatchOK(query string) (ok bool, reasons []string) {
	code := stripLineComments(query)

	if !strings.Contains(code, "json_agg(") {
		reasons = append(reasons, "查询里应有 json_agg（COALESCE 的第一个分支）")
	}
	if strings.Contains(code, "'[]'::jsonb") {
		reasons = append(reasons,
			"COALESCE 的兜底字面量不能写 '[]'::jsonb —— json_agg 的返回类型是 json，"+
				"PG 不隐式做 jsonb→json 的赋值转换 ⇒ 整条查询每次都失败"+
				"（211 实测 ERROR: COALESCE could not convert type jsonb to json）")
	}
	if !strings.Contains(code, "'[]'::json") {
		reasons = append(reasons, "COALESCE 的兜底字面量应当是 '[]'::json（与 json_agg 同型）")
	}
	return len(reasons) == 0, reasons
}

// stripLineComments 去掉整行注释（只去整行，不动行尾，避免改坏 raw string）。
func stripLineComments(src string) string {
	lines := strings.Split(src, "\n")
	kept := make([]string, 0, len(lines))
	for _, ln := range lines {
		if strings.HasPrefix(strings.TrimSpace(ln), "//") {
			continue
		}
		kept = append(kept, ln)
	}
	return strings.Join(kept, "\n")
}

func TestSessionTagsQueryKeepsJsonTypeConsistent(t *testing.T) {
	src, err := os.ReadFile("store.go")
	if err != nil {
		t.Fatalf("read store.go: %v", err)
	}
	text := string(src)

	m := sessionTagsQueryRe.FindString(text)
	if m == "" {
		t.Fatal("store.go 里应能找到 SessionTags 的 json_agg 查询")
	}

	ok, reasons := jsonTypeMatchOK(m)
	if !ok {
		for _, r := range reasons {
			t.Error(r)
		}
		t.Fatal("SessionTags 查询的 json 类型必须自洽")
	}
}

// TestSessionTagsJsonTypeGateNegativeControl —— 负控：改回 '[]'::jsonb 必须判红。
func TestSessionTagsJsonTypeGateNegativeControl(t *testing.T) {
	broken := `SELECT COALESCE(json_agg(json_build_object('key', tag_key)
		     ORDER BY tag_key, tag_value), '[]'::jsonb)
	  FROM public.session_tags`

	ok, reasons := jsonTypeMatchOK(broken)
	if ok {
		t.Fatal("负控失败：写回 '[]'::jsonb 的查询竟然被判为合格 ⇒ 判据本身失效")
	}
	if len(reasons) == 0 {
		t.Fatal("负控失败：判红时必须给出理由")
	}
	t.Logf("负控按预期判红，理由：%v", reasons)
}
