package admin

// freellm_landing_test.go —— 「兄弟服务落点单一真源」的**本体**单测（★ 2026-12-06 L361 轮 ★）。
//
// ★★ 为什么这个文件必须存在（L361 轮实测发现的覆盖缺口）★★
//
//	★ `SiblingLandingForStartup` 是**请求期与启动期共用的唯一实现** ★
//	★ ⇒ ★ 它算错、★ 两侧**同时**错 ⇒ ★ 而 cmd/gateway 侧的对拍钉测只是【间接】发现 ★
//	★ ⇒ ★ admin 包**自身**必须有直测（★ 否则这个「单一真源」其实没有自己的门 ★）
//
// ★ 而这里守的是【解析契约】本身（★ 不是文案 ★）★：
//   ① 显式 env 最高优先级、★ 且必须过 URL 形态校验（★ 非法 ⇒ 不被采纳 ★）
//   ② 站点域派生的**归一化**（★ 小写 / 剥端口 / 剥前后点 / 拒非法 ★）
//   ③ 来源标记必须与实际落点**一致**（★ 显式 / 派生 / 未配置 ★）
//   ④ 「声明过但非法」与「压根没声明」必须**可区分**（★ `SiteDomainDeclared` ★）
//
// ★ 文案侧由 `cmd/gateway/freellm_visibility_init_test.go` 守（★ 那是启动日志那一层 ★）。

import "testing"

// TestSiblingLandingForStartup_ExplicitWins 守住「显式 env 最高优先级」。
func TestSiblingLandingForStartup_ExplicitWins(t *testing.T) {
	t.Setenv("FREELLMAPI_PUBLIC_URL", "https://freellm.example.org")
	t.Setenv("LLM_GATEWAY_SITE_DOMAIN", "kxpms.cn")

	got := SiblingLandingForStartup("FREELLMAPI_PUBLIC_URL", "freellm")
	if got.URL != "https://freellm.example.org" {
		t.Fatalf("URL = %q, want the explicit value", got.URL)
	}
	if got.Source != LandingSourceExplicit {
		t.Fatalf("Source = %q, want explicit", got.Source)
	}
	if got.EnvName != "FREELLMAPI_PUBLIC_URL" {
		t.Fatalf("EnvName = %q", got.EnvName)
	}
}

// TestSiblingLandingForStartup_ExplicitMustPassValidation 守住「显式 env 必须过形态校验」。
//
// ★ 而这是【安全面】的：★ 显式值会被原样拼进 302 的 Location（★ 凭据交付地址 ★）
// ★ ⇒ ★ 非法形态绝不能成为落点 ★
func TestSiblingLandingForStartup_ExplicitMustPassValidation(t *testing.T) {
	invalid := []struct {
		name string
		raw  string
	}{
		{"javascript scheme", "javascript:alert(1)"},
		{"protocol relative", "//evil.example"},
		{"userinfo", "https://user:pass@example.org"},
		{"no scheme", "freellm.example.org"},
		{"file scheme", "file:///etc/passwd"},
		{"crlf injection", "https://freellm.example.org\r\nX-Injected: 1"},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("FREELLMAPI_PUBLIC_URL", tc.raw)
			t.Setenv("LLM_GATEWAY_SITE_DOMAIN", "")

			got := SiblingLandingForStartup("FREELLMAPI_PUBLIC_URL", "freellm")
			if got.URL != "" {
				t.Fatalf("URL = %q, want empty (a malformed explicit base URL must never become a landing address)", got.URL)
			}
			if got.Source != LandingSourceUnset {
				t.Fatalf("Source = %q, want unset", got.Source)
			}
			// ★ 而「声明过但非法」这个事实必须被保留（★ 运维要靠它找病根 ★）。
			if !got.InvalidExplicitEnv {
				t.Fatalf("InvalidExplicitEnv = false, want true (the operator must be told the declaration was ignored)")
			}
		})
	}
}

// TestSiblingLandingForStartup_DerivedFromSiteDomain 守住站点域派生。
func TestSiblingLandingForStartup_DerivedFromSiteDomain(t *testing.T) {
	t.Setenv("FREELLMAPI_PUBLIC_URL", "")
	t.Setenv("LLM_GATEWAY_SITE_DOMAIN", "itestu.cn")

	got := SiblingLandingForStartup("FREELLMAPI_PUBLIC_URL", "freellm")
	if got.URL != "https://freellm.itestu.cn" {
		t.Fatalf("URL = %q, want https://freellm.itestu.cn", got.URL)
	}
	if got.Source != LandingSourceDerived {
		t.Fatalf("Source = %q, want derived", got.Source)
	}
	if got.SiteDomain != "itestu.cn" {
		t.Fatalf("SiteDomain = %q", got.SiteDomain)
	}
}

// TestSiblingLandingForStartup_SiteDomainIsNormalized 守住站点域的**归一化**。
//
// ★ 而归一化是请求期与启动期【共用】的 ⇒ ★ 这里错、★ 两处一起错 ★
func TestSiblingLandingForStartup_SiteDomainIsNormalized(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"大写", "KXPMS.CN", "https://freellm.kxpms.cn"},
		{"带端口", "kxpms.cn:443", "https://freellm.kxpms.cn"},
		{"带前导点", ".kxpms.cn", "https://freellm.kxpms.cn"},
		{"带尾点", "kxpms.cn.", "https://freellm.kxpms.cn"},
		{"前后空白", "  kxpms.cn  ", "https://freellm.kxpms.cn"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("FREELLMAPI_PUBLIC_URL", "")
			t.Setenv("LLM_GATEWAY_SITE_DOMAIN", tc.raw)

			got := SiblingLandingForStartup("FREELLMAPI_PUBLIC_URL", "freellm")
			if got.URL != tc.want {
				t.Fatalf("URL = %q, want %q", got.URL, tc.want)
			}
		})
	}
}

// TestSiblingLandingForStartup_InvalidSiteDomainYieldsNoLanding 守住「站点域非法 ⇒ 无落点」。
func TestSiblingLandingForStartup_InvalidSiteDomainYieldsNoLanding(t *testing.T) {
	for _, raw := range []string{"https://kxpms.cn", "kxpms.cn/evil", "kxpms.cn:notaport", "kxpms .cn"} {
		t.Setenv("FREELLMAPI_PUBLIC_URL", "")
		t.Setenv("LLM_GATEWAY_SITE_DOMAIN", raw)

		got := SiblingLandingForStartup("FREELLMAPI_PUBLIC_URL", "freellm")
		if got.URL != "" {
			t.Fatalf("site domain %q yielded landing %q, want empty", raw, got.URL)
		}
		if got.Source != LandingSourceUnset {
			t.Fatalf("Source = %q, want unset", got.Source)
		}
	}
}

// TestSiblingLandingForStartup_UnsetYieldsNothing 守住「两级都空 ⇒ 无落点」。
func TestSiblingLandingForStartup_UnsetYieldsNothing(t *testing.T) {
	t.Setenv("FREELLMAPI_PUBLIC_URL", "")
	t.Setenv("LLM_GATEWAY_SITE_DOMAIN", "")

	got := SiblingLandingForStartup("FREELLMAPI_PUBLIC_URL", "freellm")
	if got.URL != "" {
		t.Fatalf("URL = %q, want empty", got.URL)
	}
	if got.Source != LandingSourceUnset {
		t.Fatalf("Source = %q, want unset", got.Source)
	}
	if got.InvalidExplicitEnv {
		t.Fatalf("InvalidExplicitEnv = true, want false (nothing was declared at all)")
	}
}

// TestSiteDomainDeclared_DistinguishesAbsentFromMalformed 守住
// 「声明过但非法」与「压根没声明」的**可区分性**。
//
// ★ 而这个区分是【运维能不能找到病根】的关键 ★
// ★ ⇒ 「我写了但写错了」与「我没写」必须能被分别说出来 ★
func TestSiteDomainDeclared_DistinguishesAbsentFromMalformed(t *testing.T) {
	t.Run("未声明 ⇒ false", func(t *testing.T) {
		t.Setenv("LLM_GATEWAY_SITE_DOMAIN", "")
		if SiteDomainDeclared() {
			t.Fatalf("SiteDomainDeclared() = true, want false")
		}
	})
	t.Run("声明了非法值 ⇒ true", func(t *testing.T) {
		t.Setenv("LLM_GATEWAY_SITE_DOMAIN", "https://kxpms.cn")
		if !SiteDomainDeclared() {
			t.Fatalf("SiteDomainDeclared() = false, want true (it was declared, just malformed)")
		}
	})
	t.Run("声明了合法值 ⇒ true", func(t *testing.T) {
		t.Setenv("LLM_GATEWAY_SITE_DOMAIN", "kxpms.cn")
		if !SiteDomainDeclared() {
			t.Fatalf("SiteDomainDeclared() = false, want true")
		}
	})
}

// TestSiblingLandingForStartup_InvalidExplicitFallsBackToSiteDomain 守住
// 「显式非法 ⇒ 继续看站点域」（★ 与请求期逐字同构 ★）。
func TestSiblingLandingForStartup_InvalidExplicitFallsBackToSiteDomain(t *testing.T) {
	t.Setenv("FREELLMAPI_PUBLIC_URL", "javascript:alert(1)")
	t.Setenv("LLM_GATEWAY_SITE_DOMAIN", "itestu.cn")

	got := SiblingLandingForStartup("FREELLMAPI_PUBLIC_URL", "freellm")
	if got.URL != "https://freellm.itestu.cn" {
		t.Fatalf("URL = %q, want the derived fallback", got.URL)
	}
	if got.Source != LandingSourceDerived {
		t.Fatalf("Source = %q, want derived", got.Source)
	}
	// ★ 而「显式声明被忽略了」这个事实**仍须保留**（★ 启动日志要靠它告警 ★）。
	if !got.InvalidExplicitEnv {
		t.Fatalf("InvalidExplicitEnv = false, want true (the fallback must not hide that the explicit declaration was ignored)")
	}
}
