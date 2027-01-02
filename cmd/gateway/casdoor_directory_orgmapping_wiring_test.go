package main

import (
	"os"
	"strings"
	"testing"
)

// casdoor_directory_orgmapping_wiring_test.go —— 目录同步组织映射接线合同门。
//
// 「登记≠接线」：casdoor_org_mapping 规则表与 OrgMapper 早已存在，但目录同步
// 构造 DirectorySyncer 时不装配 orgMapper，新建镜像行就永远只落默认组织
// （未登录用户统计/模型策略归属错位）。本门断言 runCasdoorDirectorySyncCycle
// 在 OrgMappingEnabled 守卫内调用 SetOrgMapper。

func TestCasdoorDirectorySyncOrgMappingWired(t *testing.T) {
	raw, err := os.ReadFile("casdoor_directory_sync.go")
	if err != nil {
		t.Fatalf("read casdoor_directory_sync.go: %v", err)
	}
	src := string(raw)

	anchor := "syncer := casdoorprovider.NewDirectorySyncer(db, source)"
	a := strings.Index(src, anchor)
	if a < 0 {
		t.Fatal("casdoor_directory_sync.go: NewDirectorySyncer anchor not found")
	}
	const wiring = "syncer.SetOrgMapper(casdoorprovider.NewOrgMapper(db,"
	rel := strings.Index(src[a:], wiring)
	if rel < 0 {
		t.Fatal("casdoor_directory_sync.go: missing syncer.SetOrgMapper(casdoorprovider.NewOrgMapper(...)) — org mapping not wired into directory sync")
	}
	pos := a + rel

	// 必须在 OrgMappingEnabled 守卫内（守卫与装配之间没有闭合花括号）。
	prefix := src[:pos]
	guard := strings.LastIndex(prefix, "if cfg.Casdoor.OrgMappingEnabled")
	if guard < 0 {
		t.Fatal("casdoor_directory_sync.go: org mapping wiring must be guarded by cfg.Casdoor.OrgMappingEnabled")
	}
	if strings.Contains(src[guard:pos], "\n\t}") {
		t.Fatal("casdoor_directory_sync.go: org mapping wiring escaped the OrgMappingEnabled guard block")
	}
	// 三件配置必须一致传入（enabled/source/fail_open），且装配留在守卫块内。
	blockEnd := strings.Index(src[pos:], "\n\t}")
	if blockEnd < 0 {
		t.Fatal("casdoor_directory_sync.go: org mapping wiring block is not closed")
	}
	block := src[pos : pos+blockEnd]
	if !strings.Contains(block, "Enabled:  true") || !strings.Contains(block, "Source:   casdoorprovider.OrgMappingSource(cfg.Casdoor.OrgMappingSource)") || !strings.Contains(block, "FailOpen: cfg.Casdoor.OrgMappingFailOpen") {
		t.Fatal("casdoor_directory_sync.go: org mapper must pass Enabled/Source/FailOpen from CasdoorConfig")
	}
}
