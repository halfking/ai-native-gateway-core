package authplugin

import (
	"context"
	"fmt"
	"sync"
	"testing"
)

// ── 2026-12-03（Casdoor 参数可配置化轮）registry 参数热切换钉 ──
//
// 判据：
//   ① SwapCasdoorConfig 原子换 Casdoor 子配置（GET 口径立即变化）+ 选择同换。
//   ② nil casdoor ⇒ 只换选择（子配置保持）。
//   ③ ReplaceCasdoorProviders 原子换四个 casdoor 实例（Register 语义是拒绝
//      重名 ⇒ 热切换参数必须走这条专用替换口）。
//   ④ Replace 拒绝非 casdoor 名字与 nil 成员（半新半旧比全旧更危险）。

type stubProv struct{ name string }

func (s stubProv) Name() string { return s.name }
func (stubProv) Authenticate(ctx context.Context, req *AuthRequest) (*AuthResult, error) {
	return nil, nil
}
func (stubProv) ValidateToken(ctx context.Context, token string) (*TokenClaims, error) {
	return nil, nil
}
func (stubProv) RefreshToken(ctx context.Context, refreshToken string) (*AuthResult, error) {
	return nil, nil
}
func (stubProv) Logout(ctx context.Context, token string) error { return nil }
func (stubProv) SupportsFeature(feature AuthFeature) bool       { return false }

// stubUM / stubTM / stubAP：满足全接口的最小桩（admin/plugin_config_hotswitch_test.go
// 的 stubApprovalProvider 同款形状；方法体全 nil，Replace 的判据只看 Name()）。
type stubUM struct{ name string }

func (s stubUM) Name() string                                         { return s.name }
func (stubUM) GetUser(ctx context.Context, userID int) (*User, error) { return nil, nil }
func (stubUM) GetUserByUsername(ctx context.Context, username string) (*User, error) {
	return nil, nil
}
func (stubUM) GetUserByExternalID(ctx context.Context, externalID string) (*User, error) {
	return nil, nil
}
func (stubUM) ListUsers(ctx context.Context, filter *UserFilter) ([]*User, error) { return nil, nil }
func (stubUM) CreateUser(ctx context.Context, req *CreateUserRequest) (*User, error) {
	return nil, nil
}
func (stubUM) UpdateUser(ctx context.Context, userID int, req *UpdateUserRequest) (*User, error) {
	return nil, nil
}
func (stubUM) DeleteUser(ctx context.Context, userID int) error                        { return nil }
func (stubUM) ResetPassword(ctx context.Context, userID int, newPassword string) error { return nil }
func (stubUM) ChangePassword(ctx context.Context, userID int, oldPassword, newPassword string) error {
	return nil
}
func (stubUM) UpdateLastLogin(ctx context.Context, userID int) error { return nil }
func (stubUM) SupportsFeature(feature UserFeature) bool              { return false }

type stubTM struct{ name string }

func (s stubTM) Name() string                                                  { return s.name }
func (stubTM) GetTenant(ctx context.Context, tenantID string) (*Tenant, error) { return nil, nil }
func (stubTM) ListTenants(ctx context.Context, filter *TenantFilter) ([]*Tenant, error) {
	return nil, nil
}
func (stubTM) CreateTenant(ctx context.Context, req *CreateTenantRequest) (*Tenant, error) {
	return nil, nil
}
func (stubTM) UpdateTenant(ctx context.Context, tenantID string, req *UpdateTenantRequest) (*Tenant, error) {
	return nil, nil
}
func (stubTM) DeleteTenant(ctx context.Context, tenantID string) error  { return nil }
func (stubTM) EnableTenant(ctx context.Context, tenantID string) error  { return nil }
func (stubTM) DisableTenant(ctx context.Context, tenantID string) error { return nil }
func (stubTM) SupportsFeature(feature TenantFeature) bool               { return false }

func stubUMForReplace(name string) UserManager      { return stubUM{name: name} }
func stubTMForReplace(name string) TenantManager    { return stubTM{name: name} }
func stubAPForReplace(name string) ApprovalProvider { return stubApproval{name: name} }

type stubApproval struct{ name string }

func (s stubApproval) Name() string { return s.name }
func (stubApproval) GetConfig(ctx context.Context, tenantID string) (*ApprovalConfig, error) {
	return nil, nil
}
func (stubApproval) UpdateConfig(ctx context.Context, tenantID string, config *ApprovalConfig) error {
	return nil
}
func (stubApproval) GetApprovers(ctx context.Context, tenantID string) ([]*Approver, error) {
	return nil, nil
}
func (stubApproval) AddApprover(ctx context.Context, tenantID string, approver *Approver) error {
	return nil
}
func (stubApproval) UpdateApprover(ctx context.Context, tenantID, userID string, approver *Approver) error {
	return nil
}
func (stubApproval) RemoveApprover(ctx context.Context, tenantID, userID string) error { return nil }
func (stubApproval) GetRules(ctx context.Context, tenantID string) ([]*ApprovalRule, error) {
	return nil, nil
}
func (stubApproval) AddRule(ctx context.Context, tenantID string, rule *ApprovalRule) error {
	return nil
}
func (stubApproval) RemoveRule(ctx context.Context, tenantID, ruleName string) error { return nil }
func (stubApproval) SupportsFeature(feature ApprovalFeature) bool                    { return false }

func TestSwapCasdoorConfigReplacesSubConfig(t *testing.T) {
	reg := NewRegistry(&PluginConfig{
		AuthProvider: "casdoor", UserManager: "casdoor",
		TenantManager: "casdoor", ApprovalProvider: "casdoor",
		Casdoor: &CasdoorConfig{Endpoint: "https://old.example.com", ClientID: "old"},
	})

	reg.SwapCasdoorConfig(&CasdoorConfig{Endpoint: "https://new.example.com", ClientID: "new"}, "", "", "", "")

	cfg := reg.Config()
	if cfg.Casdoor.Endpoint != "https://new.example.com" || cfg.Casdoor.ClientID != "new" {
		t.Fatalf("casdoor sub-config not swapped: %+v", cfg.Casdoor)
	}
	// 选择保持（空串 = keep current）
	if cfg.AuthProvider != "casdoor" {
		t.Fatalf("selection changed unexpectedly: %q", cfg.AuthProvider)
	}
}

func TestSwapCasdoorConfigNilCasdoorKeepsSubConfig(t *testing.T) {
	reg := NewRegistry(&PluginConfig{
		AuthProvider: "native", UserManager: "native",
		TenantManager: "native", ApprovalProvider: "native",
		Casdoor: &CasdoorConfig{Endpoint: "https://keep.example.com"},
	})

	reg.SwapCasdoorConfig(nil, "casdoor", "casdoor", "", "")

	cfg := reg.Config()
	if cfg.Casdoor == nil || cfg.Casdoor.Endpoint != "https://keep.example.com" {
		t.Fatalf("nil casdoor must keep sub-config, got %+v", cfg.Casdoor)
	}
	if cfg.AuthProvider != "casdoor" || cfg.UserManager != "casdoor" {
		t.Fatalf("selection not switched: auth=%s user=%s", cfg.AuthProvider, cfg.UserManager)
	}
	if cfg.TenantManager != "native" {
		t.Fatalf("empty selection field must keep current, got %q", cfg.TenantManager)
	}
}

func TestSwapCasdoorConfigConcurrentReadWrite(t *testing.T) {
	reg := NewRegistry(&PluginConfig{
		AuthProvider: "native", UserManager: "native",
		TenantManager: "native", ApprovalProvider: "native",
		Casdoor: &CasdoorConfig{Endpoint: "https://start.example.com"},
	})

	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			reg.SwapCasdoorConfig(&CasdoorConfig{Endpoint: fmt.Sprintf("https://v%d.example.com", i)}, "", "", "", "")
		}(i)
		go func() {
			defer wg.Done()
			if cfg := reg.Config(); cfg.Casdoor == nil {
				t.Error("concurrent reader saw nil casdoor")
			}
		}()
	}
	wg.Wait()
}

func TestReplaceCasdoorProvidersRequiresCasdoorNames(t *testing.T) {
	reg := NewRegistry(&PluginConfig{AuthProvider: "casdoor", UserManager: "casdoor", TenantManager: "casdoor", ApprovalProvider: "casdoor"})
	if err := reg.RegisterAuthProvider(stubProv{name: "casdoor"}); err != nil {
		t.Fatalf("seed: %v", err)
	}

	// 非 casdoor 名字 ⇒ 整体拒绝（含原槽位不换）
	err := reg.ReplaceCasdoorProviders(stubProv{name: "native"}, stubUMForReplace("casdoor"), stubTMForReplace("casdoor"), stubAPForReplace("casdoor"))
	if err == nil {
		t.Fatalf("replace with wrong name must fail")
	}
	if _, getErr := reg.GetAuthProvider(); getErr != nil {
		t.Fatalf("rejected replace must leave old auth provider intact: %v", getErr)
	}

	// nil 成员 ⇒ 拒绝
	if err := reg.ReplaceCasdoorProviders(nil, stubUMForReplace("casdoor"), stubTMForReplace("casdoor"), stubAPForReplace("casdoor")); err == nil {
		t.Fatalf("replace with nil member must fail")
	}
}

func TestReplaceCasdoorProvidersSwapsAllSlots(t *testing.T) {
	reg := NewRegistry(&PluginConfig{AuthProvider: "casdoor", UserManager: "casdoor", TenantManager: "casdoor", ApprovalProvider: "casdoor"})
	if err := reg.RegisterAuthProvider(stubProv{name: "casdoor"}); err != nil {
		t.Fatalf("seed auth: %v", err)
	}

	auth2 := stubProv{name: "casdoor"}
	if err := reg.ReplaceCasdoorProviders(auth2, stubUMForReplace("casdoor"), stubTMForReplace("casdoor"), stubAPForReplace("casdoor")); err != nil {
		t.Fatalf("replace: %v", err)
	}
	got, err := reg.GetAuthProvider()
	if err != nil || got.Name() != "casdoor" {
		t.Fatalf("after replace: %v (err=%v)", got, err)
	}
	um, err := reg.GetUserManager()
	if err != nil || um.Name() != "casdoor" {
		t.Fatalf("user manager slot not replaced: %v (err=%v)", um, err)
	}
}
