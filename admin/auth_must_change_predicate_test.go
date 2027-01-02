package admin

import (
	"os"
	"strings"
	"testing"
)

// TestMustChangePasswordForbiddenMatrix pins the shared must_change_password
// predicate used by both the ServeMux middlewares and the Echo JWT middleware:
// nil/st false passes; must=true is only allowed on the exact three-path
// whitelist; every other path (including prefix variants and tenant routes)
// is forbidden.
func TestMustChangePasswordForbiddenMatrix(t *testing.T) {
	claims := func(must bool) *JWTClaims { return &JWTClaims{MustChangePassword: must} }
	cases := []struct {
		name string
		c    *JWTClaims
		path string
		want bool
	}{
		{"nil claims", nil, "/api/admin/licenses", false},
		{"must=false admin route", claims(false), "/api/admin/licenses", false},
		{"must=true whitelist me", claims(true), "/api/auth/me", false},
		{"must=true whitelist change-password", claims(true), "/api/auth/change-password", false},
		{"must=true whitelist logout", claims(true), "/api/auth/logout", false},
		{"must=true admin route", claims(true), "/api/admin/licenses", true},
		{"must=true tenant route", claims(true), "/api/tenant/license/status", true},
		{"must=true whitelist prefix not exact", claims(true), "/api/auth/me/extra", true},
		{"must=true empty path", claims(true), "", true},
	}
	for _, tc := range cases {
		if got := MustChangePasswordForbidden(tc.c, tc.path); got != tc.want {
			t.Errorf("%s: MustChangePasswordForbidden(%v, %q) = %v, want %v", tc.name, tc.c, tc.path, got, tc.want)
		}
	}
}

// TestMustChangePasswordPredicateSingleSource pins that the ServeMux gate in
// admin/auth.go delegates to the shared predicate rather than re-implementing
// the whitelist check.
func TestMustChangePasswordPredicateSingleSource(t *testing.T) {
	src, err := os.ReadFile("auth.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	start := strings.Index(s, "func enforceMustChangePassword(")
	if start < 0 {
		t.Fatal("enforceMustChangePassword not found")
	}
	rest := s[start+len("func enforceMustChangePassword("):]
	next := strings.Index(rest, "\nfunc ")
	body := s[start:]
	if next >= 0 {
		body = s[start : start+len("func enforceMustChangePassword(")+next]
	}
	if !strings.Contains(body, "MustChangePasswordForbidden(claims, r.URL.Path)") {
		t.Error("enforceMustChangePassword must delegate to MustChangePasswordForbidden (single ruler)")
	}
	if !strings.Contains(s, "const PasswordChangeRequiredMessage = \"password change required before accessing other APIs\"") {
		t.Error("PasswordChangeRequiredMessage constant missing/altered")
	}
}
