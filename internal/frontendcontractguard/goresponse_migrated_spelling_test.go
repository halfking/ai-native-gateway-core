package frontendcontractguard

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
	"testing"
)

// TestWriteJSONCallsOf_AcceptsMigratedSpelling 钉住：响应写出点在 writeJSON 迁移后
// 写作 respPkg.WriteJSON(w, status, payload)，提取器必须照样认出来。
//
// ★★ 迁移只改了调用点、没改这里 ⇒ ★ 提取器在全部 handler 里找不到任何响应
//
//	写出 ⇒ ★ 整个前端↔后端契约守卫失效（★ 15 条测试同时红 ★）★★
//
// ★ 两种写法都认，★ 守卫才对迁移前后的代码都有牙 ★。★ 错误路径
//
//	（WriteJSONError*）与同名的四参 httpx.WriteJSON 仍然不算响应 ★。
func TestWriteJSONCallsOf_AcceptsMigratedSpelling(t *testing.T) {
	src := `package fixture

func handler() {
	writeJSON(w, http.StatusOK, map[string]any{"b": true})
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{"c": true})
	respPkg.WriteJSON(w, http.StatusCreated, map[string]any{"d": true})
	respPkg.WriteJSONError(w, http.StatusBadRequest, "x", nil)
	respPkg.WriteJSONErrorWithCode(w, http.StatusBadRequest, "code", "x", nil)
	httpx.WriteJSON(w, http.StatusOK, "application/json", map[string]any{"e": true})
}
`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "fixture.go", src, 0)
	if err != nil {
		t.Fatalf("parse fixture: %v", err)
	}
	body := file.Decls[0].(*ast.FuncDecl).Body

	var got []string
	for _, call := range writeJSONCallsOf(body) {
		got = append(got, src[fset.Position(call.Pos()).Offset:fset.Position(call.End()).Offset])
	}
	want := []string{
		`writeJSON(w, http.StatusOK, map[string]any{"b": true})`,
		`respPkg.WriteJSON(w, http.StatusOK, map[string]any{"c": true})`,
		`respPkg.WriteJSON(w, http.StatusCreated, map[string]any{"d": true})`,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("response writes found =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
