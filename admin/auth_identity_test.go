package admin

import (
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/kaixuan/llm-gateway-go/pkg/identity"
)

// sharedSecret is the 32-byte HS256 secret used by every project's
// IDENTITY_SHARED_SECRET in tests. Real deploys inject this via env.
const sharedSecret = "llm-gateway-test-shared-secret-32-bytes!!"

// legacySecret is the LLM_GATEWAY_JWT_SECRET used to test the
// backward-compatible legacy path.
const legacySecret = "llm-gateway-test-legacy-secret-32-bytes!!"

// withSharedSecret sets IDENTITY_SHARED_SECRET (and forces the
// multi-issuer cache to reload) for the duration of t.
func withSharedSecret(t *testing.T) {
	t.Helper()
	t.Setenv(identity.EnvSharedSecret, sharedSecret)
	identity.ResetForTest()
	t.Cleanup(identity.ResetForTest)
}

// mintMultiIssuerForTest signs a token with the shared secret so the
// identity-go allowlist accepts it.
func mintMultiIssuerForTest(t *testing.T, issuer, subject, audience, secret string, ttl time.Duration, extra jwt.MapClaims) string {
	t.Helper()
	if extra == nil {
		extra = jwt.MapClaims{}
	}
	now := time.Now()
	extra["iss"] = issuer
	extra["sub"] = subject
	extra["aud"] = audience
	extra["iat"] = now.Unix()
	extra["exp"] = now.Add(ttl).Unix()
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, extra)
	signed, err := tok.SignedString([]byte(secret))
	if err != nil {
		t.Fatalf("mint token: %v", err)
	}
	return signed
}

func newTestSigner(t *testing.T) {
	t.Helper()
	os.Setenv("LLM_GATEWAY_JWT_SECRET", legacySecret)
}

func TestIdentity_LegacyOnly_NoSharedSecret(t *testing.T) {
	os.Unsetenv(identity.EnvSharedSecret)
	identity.ResetForTest()
	newTestSigner(t)

	tok, _, err := SignToken(42, "tenant-x", "alice", "tenant_admin", legacySecret, false)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}

	p, err := identity.Verify(tok, legacyAdapter(legacySecret))
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if p.UserID != 42 || p.TenantID != "tenant-x" || p.Username != "alice" || p.Role != "tenant_admin" {
		t.Fatalf("unexpected: %+v", p)
	}
	if p.Source != "legacy" {
		t.Fatalf("source = %q want legacy", p.Source)
	}
}

func TestIdentity_AcceptsOwnIssuerViaSharedSecret(t *testing.T) {
	withSharedSecret(t)
	newTestSigner(t)

	tok, _, err := SignToken(7, "tenant-l", "bob", "tenant_admin", legacySecret, false)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}

	// Token was signed with legacySecret — multi-issuer will reject
	// (allowlist uses sharedSecret). legacy fallback rescues it.
	p, err := identity.Verify(tok, legacyAdapter(legacySecret))
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if p.UserID != 7 || p.Source != "legacy" {
		t.Fatalf("unexpected: %+v", p)
	}
}

func TestIdentity_AcceptsForeignIssuer(t *testing.T) {
	withSharedSecret(t)
	newTestSigner(t)

	tok := mintMultiIssuerForTest(t, "pocket", "u-pocket", identity.DefaultAudience, sharedSecret, time.Hour, jwt.MapClaims{
		"user_id":   "999",
		"tenant_id": "tenant-pocket",
		"username":  "carol",
		"roles":     []any{"tenant_admin"},
	})

	p, err := identity.Verify(tok, legacyAdapter(legacySecret))
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if p.Issuer != "pocket" || p.UserID != 0 || p.TenantID != "tenant-pocket" || p.Username != "" || p.Subject != "u-pocket" || p.ExternalUserID != "999" {
		t.Fatalf("unexpected foreign: %+v", p)
	}
	if p.Source != "multi_issuer" {
		t.Fatalf("source = %q want multi_issuer", p.Source)
	}
}

func TestIdentity_RejectsWrongAudience(t *testing.T) {
	withSharedSecret(t)
	newTestSigner(t)

	tok := mintMultiIssuerForTest(t, "pocket", "u", "pocket-api", sharedSecret, time.Hour, nil)

	if _, err := identity.Verify(tok, legacyAdapter(legacySecret)); err == nil {
		t.Fatalf("expected rejection for wrong audience")
	}
}

func TestIdentity_RejectsExpired(t *testing.T) {
	withSharedSecret(t)
	newTestSigner(t)

	tok := mintMultiIssuerForTest(t, "pocket", "u", identity.DefaultAudience, sharedSecret, -1*time.Minute, nil)

	if _, err := identity.Verify(tok, legacyAdapter(legacySecret)); err == nil {
		t.Fatalf("expected rejection for expired token")
	}
}

func TestIdentity_RejectsAsmIssuer(t *testing.T) {
	withSharedSecret(t)
	newTestSigner(t)

	// ai-session-manager must NEVER be a recognized identity provider.
	tok := mintMultiIssuerForTest(t, "asm", "u-asm", identity.DefaultAudience, sharedSecret, time.Hour, nil)

	if _, err := identity.Verify(tok, legacyAdapter(legacySecret)); err == nil {
		t.Fatalf("expected rejection for asm issuer (allowlist forbids)")
	}
}

func TestIdentity_RejectsWrongSecret(t *testing.T) {
	withSharedSecret(t)
	newTestSigner(t)

	tok := mintMultiIssuerForTest(t, "pocket", "u", identity.DefaultAudience, "rogue-secret-32-bytes!!!!", time.Hour, nil)

	if _, err := identity.Verify(tok, legacyAdapter(legacySecret)); err == nil {
		t.Fatalf("expected rejection for token signed with wrong secret")
	}
}

func TestIdentity_RejectsEmptyToken(t *testing.T) {
	withSharedSecret(t)
	if _, err := identity.Verify("", legacyAdapter(legacySecret)); err == nil {
		t.Fatalf("expected error for empty token")
	}
}

func TestSignToken_StampsAudience(t *testing.T) {
	newTestSigner(t)
	tok, _, err := SignToken(1, "default", "alice", "user", legacySecret, false)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	parsed, err := jwt.Parse(tok, func(t *jwt.Token) (any, error) {
		return []byte(legacySecret), nil
	})
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	mc, ok := parsed.Claims.(jwt.MapClaims)
	if !ok {
		t.Fatalf("claims type")
	}
	aud, _ := mc["aud"].([]any)
	if len(aud) == 0 || aud[0] != AudienceName {
		t.Fatalf("aud = %v want %q", mc["aud"], AudienceName)
	}
	if mc["iss"] != "llm-gateway" {
		t.Fatalf("iss = %v want llm-gateway", mc["iss"])
	}
}

// 回归（2026-12-23）：org_admin 是合法 JWT 角色。identity.supportedRole 曾缺
// org_admin ⇒ 组织管理员登录成功但所有 AdminMiddleware 请求 401
// "authentication required"（E2E 模拟暴露，45 条级联失败）。
func TestIdentity_OrgAdminRoleAcceptedThroughAdminMiddleware(t *testing.T) {
	os.Unsetenv(identity.EnvSharedSecret)
	identity.ResetForTest()
	newTestSigner(t)

	tok, _, err := SignToken(77, "tenant-a", "orgadmin", "org_admin", legacySecret, false)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	var got *AuthContext
	h := AdminMiddleware(func(w http.ResponseWriter, r *http.Request) {
		got = GetAuthContext(r)
		w.WriteHeader(http.StatusOK)
	}, nil, legacySecret)

	req := httptest.NewRequest(http.MethodGet, "/api/users", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	rr := httptest.NewRecorder()
	h(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s want 200", rr.Code, rr.Body.String())
	}
	if got == nil || got.Role != "org_admin" || got.TenantID != "tenant-a" || got.UserID != 77 || !got.HasRole("org_admin") {
		t.Fatalf("auth context=%+v want org_admin tenant-a user 77", got)
	}
}

func TestVerifyTokenRequiresIssuerAndAudience(t *testing.T) {
	newTestSigner(t)
	cases := []struct {
		name     string
		issuer   string
		audience []string
		wantErr  bool
	}{
		{"valid", "llm-gateway", []string{AudienceName}, false},
		{"missing issuer", "", []string{AudienceName}, true},
		{"wrong issuer", "other-service", []string{AudienceName}, true},
		{"missing audience", "llm-gateway", nil, true},
		{"wrong audience", "llm-gateway", []string{"other-api"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tok := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
				"user_id": 1, "tenant_id": "default", "username": "alice", "role": "user",
				"iss": tc.issuer, "aud": tc.audience,
				"exp": time.Now().Add(time.Hour).Unix(),
			})
			raw, err := tok.SignedString(jwtSecret(legacySecret))
			if err != nil {
				t.Fatal(err)
			}
			_, err = VerifyToken(raw, legacySecret)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err=%v wantErr=%v", err, tc.wantErr)
			}
		})
	}
}
