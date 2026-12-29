package admin

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestParsePositiveID —— 钉住「外部传入的 ID 必须是正整数」这条守卫语义。
//
// ★ 背景（★ 12h 修订审计轮 ★）★：本仓多处从 URL 路径/查询串解析 ID，
// 而 `strconv.Atoi` 对 "0" / "-1" **不返回 error** ⇒ 只判 `err != nil` 的写法
// 会把零与负数 ID 放行到 WHERE 子句。仓内已有 `parsePositiveID`（admin/proxy.go）
// 承担这条语义，但此前**无单测**、且未覆盖到凭据 ID 的三处调用点。
func TestParsePositiveID(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want int
		ok   bool
	}{
		{"正常正整数", "42", 42, true},
		{"首尾空白应被容忍", "  42  ", 42, true},
		{"零必须拒绝", "0", 0, false},
		{"负数必须拒绝", "-1", 0, false},
		{"非数字必须拒绝", "abc", 0, false},
		{"空串必须拒绝", "", 0, false},
		{"小数必须拒绝（不静默截断）", "1.5", 0, false},
		{"溢出必须拒绝", "99999999999999999999", 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parsePositiveID(tc.raw)
			if tc.ok {
				if err != nil {
					t.Fatalf("parsePositiveID(%q) = err %v，期望接受", tc.raw, err)
				}
				if got != tc.want {
					t.Fatalf("parsePositiveID(%q) = %d，期望 %d", tc.raw, got, tc.want)
				}
				return
			}
			if err == nil {
				t.Fatalf("parsePositiveID(%q) = %d（无 error），期望拒绝 ⇒ 守卫失效", tc.raw, got)
			}
			if got != 0 {
				t.Fatalf("parsePositiveID(%q) 拒绝时应回 0，实测 %d", tc.raw, got)
			}
		})
	}
}

// TestHandleForceRecoverRejectsNonPositiveCredentialID —— 端到端钉住
// `POST /api/providers/credentials/{id}/force-recover` 对零/负数凭据 ID 的拒绝。
//
// ★ 为什么这个用例不需要真库 ★：该 handler 的判据顺序是
// 「方法 → 路径 → **凭据 ID 守卫** → 读库」⇒ 守卫在前 ⇒ 本用例刻意用
// `&Handler{}`（零 db）⇒ ① 走不到 DB 调用；② 若守卫被改回「只判 err」，
// 则本用例会因 nil db 崩溃而红 ⇒ 判据自带负控。
func TestHandleForceRecoverRejectsNonPositiveCredentialID(t *testing.T) {
	h := &Handler{}
	for _, bad := range []string{"0", "-1"} {
		t.Run(bad, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/providers/credentials/"+bad+"/force-recover", nil)
			w := httptest.NewRecorder()
			h.handleForceRecover(w, req)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("凭据 ID %q ⇒ status = %d，期望 400（body: %s）", bad, w.Code, w.Body.String())
			}
		})
	}
}

// TestGetCandidateFailuresRejectsNonPositiveCredentialID —— 端到端钉住
// `GET /api/candidate-failures/credential/{id}` 对零/负数凭据 ID 的拒绝。
//
// ★ 为什么这个用例不需要真库 ★：该 handler 的判据顺序是
// 「db 判据 → **凭据 ID 守卫** → 读库」⇒ 零 db 时守卫之前即返回 400。
func TestGetCandidateFailuresRejectsNonPositiveCredentialID(t *testing.T) {
	h := &candidateFailureHandlers{}
	for _, bad := range []string{"0", "-1"} {
		t.Run(bad, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/candidate-failures/credential/"+bad, nil)
			req.SetPathValue("id", bad)
			w := httptest.NewRecorder()
			h.getCandidateFailuresByCredential(w, req)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("凭据 ID %q ⇒ status = %d，期望 400（body: %s）", bad, w.Code, w.Body.String())
			}
		})
	}
}
