package settings

import "testing"

// spec_three_tier_deduction_test.go —— 三级扣减开关的契约护栏
// （2026-12-17 Phase 1 启用后补）。
//
// ★ 为什么需要：Phase 1 观测模式已于 2026-12-17 23:03 在 211 生产启用
//   （billing.three_tier_deduction_enabled=true / observe_only=true）。
//   开关默认值一旦被误改（如把 enabled 默认改 true），新环境会直接进入
//   真实扣减而跳过观测期 ⇒ 本文件钉住「默认全关」与「解析口径」。

// threeTierTestRegistry 构造只含三级扣减 spec 的注册表，可选注入 DB 值。
func threeTierTestRegistry(t *testing.T, dbVals map[string][]byte) {
	t.Helper()
	saved := Global
	t.Cleanup(func() { Global = saved })

	r := NewRegistry()
	for _, sp := range ThreeTierDeductionSpecs() {
		r.MustRegisterSpec(sp)
	}
	if dbVals != nil {
		r.RegisterBackend(ScopePlatform, &fakeBackend{store: dbVals})
	}
	Global = r
}

// TestThreeTierDeductionSpecs_Metadata 钉住 4 个开关的元数据契约。
func TestThreeTierDeductionSpecs_Metadata(t *testing.T) {
	specs := ThreeTierDeductionSpecs()
	if len(specs) != 4 {
		t.Fatalf("expected 4 specs, got %d", len(specs))
	}

	byKey := make(map[string]*Spec, len(specs))
	for _, s := range specs {
		byKey[s.Key] = s
	}

	cases := []struct {
		key      string
		typ      ValueType
		def      any
		danger   DangerLevel
		hotReload bool
	}{
		// ★ 2026-12-18：observe_only 与 org_blacklist 由 Safe 改 Dangerous
		//   —— ★ 两者都会**改变扣减金额**（回落只扣租户层）⇒ ★ 管理面必须
		//   ★ 按财务风险提示 ★（原标注与真实风险倒挂）。
		{"billing.three_tier_deduction_enabled", TypeBool, false, Dangerous, true},
		{"billing.three_tier_observe_only", TypeBool, false, Dangerous, true},
		{"billing.three_tier_tenant_whitelist", TypeString, "", Dangerous, true},
		{"billing.three_tier_org_blacklist", TypeString, "", Dangerous, true},
	}

	for _, c := range cases {
		sp := byKey[c.key]
		if sp == nil {
			t.Errorf("spec not found: %s", c.key)
			continue
		}
		if sp.Type != c.typ {
			t.Errorf("%s: type = %v, want %v", c.key, sp.Type, c.typ)
		}
		if sp.Default != c.def {
			t.Errorf("%s: default = %#v, want %#v", c.key, sp.Default, c.def)
		}
		if sp.DangerLevel != c.danger {
			t.Errorf("%s: danger = %v, want %v", c.key, sp.DangerLevel, c.danger)
		}
		if sp.HotReload != c.hotReload {
			t.Errorf("%s: hot_reload = %v, want %v（快速回滚依赖热更）", c.key, sp.HotReload, c.hotReload)
		}
		if sp.Scope != ScopePlatform {
			t.Errorf("%s: scope = %v, want platform", c.key, sp.Scope)
		}
	}
}

// TestThreeTierDeduction_DefaultsAreOff 钉住「默认全关」——
// 新环境不得因默认值变化而跳过观测期直接真实扣减。
func TestThreeTierDeduction_DefaultsAreOff(t *testing.T) {
	saved := Global
	t.Cleanup(func() { Global = saved })
	Global = nil // 无注册表 ⇒ 读取口走 fallback

	if ThreeTierDeductionEnabled() {
		t.Error("ThreeTierDeductionEnabled() 默认必须为 false（未启用＝零行为变化）")
	}
	if ThreeTierObserveOnly() {
		t.Error("ThreeTierObserveOnly() 默认必须为 false")
	}
	if got := ThreeTierTenantWhitelist(); len(got) != 0 {
		t.Errorf("ThreeTierTenantWhitelist() 默认必须为空（空=全部租户），got %v", got)
	}
	if got := ThreeTierOrgBlacklist(); len(got) != 0 {
		t.Errorf("ThreeTierOrgBlacklist() 默认必须为空，got %v", got)
	}
}

// TestThreeTierTenantWhitelist_Parse 钉住白名单解析口径：
// 逗号分隔、容忍空格、丢弃空段。
func TestThreeTierTenantWhitelist_Parse(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want []string
	}{
		{"空串", `""`, []string{}},
		{"单值", `"quota-e2e-20261216"`, []string{"quota-e2e-20261216"}},
		{"多值", `"a,b,c"`, []string{"a", "b", "c"}},
		{"含空格", `" a , b "`, []string{"a", "b"}},
		{"尾部逗号", `"a,b,"`, []string{"a", "b"}},
		{"连续逗号", `"a,,b"`, []string{"a", "b"}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			threeTierTestRegistry(t, map[string][]byte{
				"billing.three_tier_tenant_whitelist": []byte(c.raw),
			})
			got := ThreeTierTenantWhitelist()
			if len(got) != len(c.want) {
				t.Fatalf("got %v (%d), want %v (%d)", got, len(got), c.want, len(c.want))
			}
			for i := range got {
				if got[i] != c.want[i] {
					t.Errorf("[%d] got %q, want %q", i, got[i], c.want[i])
				}
			}
		})
	}
}

// TestThreeTierOrgBlacklist_Parse 钉住黑名单解析口径：
// 数字解析成功才入列，非法段跳过（不 panic、不中断）。
func TestThreeTierOrgBlacklist_Parse(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want []int64
	}{
		{"空串", `""`, []int64{}},
		{"单值", `"113"`, []int64{113}},
		{"多值", `"113,456,789"`, []int64{113, 456, 789}},
		{"含空格", `" 113 , 456 "`, []int64{113, 456}},
		{"非法段被跳过", `"113,abc,456"`, []int64{113, 456}},
		{"全非法", `"abc,def"`, []int64{}},
		// ★ 2026-12-18：严格解析（★ 整串消费 ★）——原实现 fmt.Sscanf 只吃
		//   数字前缀 ⇒ "113abc" 会被当成 113 ⇒ 手滑就能误伤别的组织。
		{"数字后缀不合法", `"113abc"`, []int64{}},
		{"小数不合法", `"113.5"`, []int64{}},
		{"负数不合法", `"-113"`, []int64{}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			threeTierTestRegistry(t, map[string][]byte{
				"billing.three_tier_org_blacklist": []byte(c.raw),
			})
			got := ThreeTierOrgBlacklist()
			if len(got) != len(c.want) {
				t.Fatalf("got %v (%d), want %v (%d)", got, len(got), c.want, len(c.want))
			}
			for i := range got {
				if got[i] != c.want[i] {
					t.Errorf("[%d] got %d, want %d", i, got[i], c.want[i])
				}
			}
		})
	}
}

// TestThreeTierSpecsRegisteredInPlatform 钉住开关已注册进 PlatformSpecs
// （防后续重构把注册行删掉 ⇒ 管理面看不到、Phase 2/3 无法配置）。
func TestThreeTierSpecsRegisteredInPlatform(t *testing.T) {
	all := PlatformSpecs()
	found := map[string]bool{}
	for _, s := range all {
		if len(s.Key) >= len("billing.three_tier") && s.Key[:len("billing.three_tier")] == "billing.three_tier" {
			found[s.Key] = true
		}
	}
	want := []string{
		"billing.three_tier_deduction_enabled",
		"billing.three_tier_observe_only",
		"billing.three_tier_tenant_whitelist",
		"billing.three_tier_org_blacklist",
	}
	for _, k := range want {
		if !found[k] {
			t.Errorf("PlatformSpecs 缺少 %s（管理面将无法配置该开关）", k)
		}
	}
}
