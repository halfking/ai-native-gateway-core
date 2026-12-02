package authplugin

import (
	"testing"
)

// ── 2026-12-02 Casdoor 组织映射轮：环境变量装配钉测 ──
//
// ★ 为什么必须有这个钉测：OrgMapper 的代码链（OrgMapper → provisioner →
//   auth_provider）每一环都有测试，唯独「部署侧环境变量 → CasdoorConfig
//   三字段」这一环是裸的——config.go 的 LoadConfigFromEnv 漏装配这三行时
//   （第一版真实漏了），其余测试全绿、部署后 OrgMapper 恒 nil、功能静默
//   不生效。这就是「登记≠接线」：装配点必须有可红判据。
//
// 变异守卫：把 LoadConfigFromEnv 里的三个 getEnv* 行删掉，本测试当场红。
func TestLoadConfigFromEnv_CasdoorOrgMappingWiring(t *testing.T) {
	t.Setenv("AUTH_PROVIDER", "casdoor")
	// needsCasdoorConfig 触发所需的最小合法 Casdoor 面（validateCasdoorConfig 全过）
	t.Setenv("DATABASE_DSN", "postgres://user:pass@localhost:5432/db?sslmode=disable")
	t.Setenv("JWT_SECRET", "test-jwt-secret-0123456789abcdef0123456789abcdef")
	t.Setenv("CASDOOR_ENDPOINT", "http://casdoor.example.com")
	t.Setenv("CASDOOR_CLIENT_ID", "test-client")
	t.Setenv("CASDOOR_CLIENT_SECRET", "test-client-secret")
	t.Setenv("CASDOOR_ORGANIZATION", "built-in")
	t.Setenv("CASDOOR_APPLICATION", "app-test")

	cfg, err := LoadConfigFromEnv()
	if err != nil {
		t.Fatalf("LoadConfigFromEnv: %v", err)
	}
	if cfg.Casdoor == nil {
		t.Fatal("CasdoorConfig must be loaded when AUTH_PROVIDER=casdoor")
	}

	// C1: 缺省语义 —— 未设三个环境变量时，Enabled=false / Source=disabled / FailOpen=true
	if cfg.Casdoor.OrgMappingEnabled {
		t.Errorf("OrgMappingEnabled default must be false, got true")
	}
	if cfg.Casdoor.OrgMappingSource != "disabled" {
		t.Errorf("OrgMappingSource default must be disabled, got %q", cfg.Casdoor.OrgMappingSource)
	}
	if !cfg.Casdoor.OrgMappingFailOpen {
		t.Errorf("OrgMappingFailOpen default must be true, got false")
	}

	// C2: 显式装配 —— 三个环境变量都要能进来（缺任何一个即红）
	t.Setenv("CASDOOR_ORG_MAPPING_ENABLED", "true")
	t.Setenv("CASDOOR_ORG_MAPPING_SOURCE", "affiliation")
	t.Setenv("CASDOOR_ORG_MAPPING_FAIL_OPEN", "false")

	cfg2, err := LoadConfigFromEnv()
	if err != nil {
		t.Fatalf("LoadConfigFromEnv(2nd): %v", err)
	}
	if !cfg2.Casdoor.OrgMappingEnabled {
		t.Error("CASDOOR_ORG_MAPPING_ENABLED=true must flow into CasdoorConfig.OrgMappingEnabled")
	}
	if cfg2.Casdoor.OrgMappingSource != "affiliation" {
		t.Errorf("CASDOOR_ORG_MAPPING_SOURCE must flow into CasdoorConfig.OrgMappingSource, got %q", cfg2.Casdoor.OrgMappingSource)
	}
	if cfg2.Casdoor.OrgMappingFailOpen {
		t.Error("CASDOOR_ORG_MAPPING_FAIL_OPEN=false must flow into CasdoorConfig.OrgMappingFailOpen")
	}
}
