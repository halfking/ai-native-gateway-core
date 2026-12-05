package main

import (
	"bytes"
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/admin"
)

// ★★★ 本文件是 L357轮的钉测集合 ＋ L361 轮的扩充 ★★★
//
// ★★ L357 轮的四道钉测（★ 优先级 / 派生 / 未配置 / 空白显式回落 ★）**全部保留** ★
//
// ★★ L361 轮扩充了什么（★ 一条真缺陷的回归钉 ★★）：
//
//	★ L357 轮那四道钉测**没有覆盖非法形态** ⇒ ⇒ 它们全绿、★ 而真缺陷就在那儿
//	★ ⇒ ⇒ **「四道钉测全绿」曾被当成「这个文件没问题」的证据** ★
//	★ ⇒ ⇒ L361 轮的教训：★ 钉测必须覆盖**请求期会特殊处理的那些形态**
//	★ ⇒ ⇒ 否则两套解析的差异正好落在钉测的盲区里 ★
//
// ★★ L361 轮实测坐实的缺陷 ★★：
//
//	★ L357 轮的启动可见性日志（`logFreeLLMLanding`）**自己手写了一套解析**，
//	★ 而请求期真正走的是 `admin#siblingServiceURL`（★ 带形态校验 ★）
//	★ ⇒ ⇒ **两套解析** ⇒ ⇒ 六种形态实测**全部分歧**
//	★ ⇒ ⇒ **启动日志说的落点 ≠ 请求会去的落点**
//	★ ⇒ ⇒ 这废掉了那轮改造的目的（★ 运维以为改对了、★ 实际请求去的是别处 ★）
//
// ★★ 修法（★ L361 轮 ★）：★ 落点解析收敛到 `admin.SiblingLandingForStartup`
//	★ ⇒ 请求期与启动期**共用同一份实现** ⇒ ⇒ 同构由**构造**保证 ★

// captureLanding 调用 logFreeLLMLanding 并抓回日志文本。
func captureLanding(t *testing.T) string {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	defer slog.SetDefault(prev)
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	logFreeLLMLanding()
	return buf.String()
}

// ── L357 轮的四道钉测（★ 原样保留 ★）────────────────────────────────

// TestLogFreeLLMLanding_ExplicitEnvWins 守住显式 env 最高优先级。
func TestLogFreeLLMLanding_ExplicitEnvWins(t *testing.T) {
	t.Setenv("LLM_GATEWAY_SITE_DOMAIN", "kxpms.cn")
	t.Setenv("FREELLMAPI_PUBLIC_URL", "https://freellm.example.org")

	out := captureLanding(t)

	if !strings.Contains(out, "https://freellm.example.org") {
		t.Fatalf("want explicit URL, got: %s", out)
	}
	if !strings.Contains(out, "explicit FREELLMAPI_PUBLIC_URL") {
		t.Fatalf("want source=explicit, got: %s", out)
	}
	if strings.Contains(out, "kxpms.cn") {
		t.Fatalf("derived site domain must not appear when explicit env is set, got: %s", out)
	}
}

// TestLogFreeLLMLanding_DerivedFromSiteDomain 守住站点域派生（第二优先级）。
func TestLogFreeLLMLanding_DerivedFromSiteDomain(t *testing.T) {
	t.Setenv("LLM_GATEWAY_SITE_DOMAIN", "itestu.cn")
	t.Setenv("FREELLMAPI_PUBLIC_URL", "")

	out := captureLanding(t)

	if !strings.Contains(out, "https://freellm.itestu.cn") {
		t.Fatalf("want derived URL, got: %s", out)
	}
	if !strings.Contains(out, "derived from LLM_GATEWAY_SITE_DOMAIN=itestu.cn") {
		t.Fatalf("want source=derived, got: %s", out)
	}
}

// TestLogFreeLLMLanding_NotConfiguredWarning 守住「两级都空 ⇒ WARN」。
func TestLogFreeLLMLanding_NotConfiguredWarning(t *testing.T) {
	t.Setenv("LLM_GATEWAY_SITE_DOMAIN", "")
	t.Setenv("FREELLMAPI_PUBLIC_URL", "")

	out := captureLanding(t)

	if !strings.Contains(out, "WARN") {
		t.Fatalf("want WARN level, got: %s", out)
	}
	if !strings.Contains(out, "not configured") {
		t.Fatalf("want 'not configured' message, got: %s", out)
	}
	if !strings.Contains(out, "FreeLLM entry will fail closed") {
		t.Fatalf("want fail-closed hint, got: %s", out)
	}
}

// TestLogFreeLLMLanding_EmptyExplicitEnvFallsBackToSiteDomain 守住「显式 env
// 为空串 ⇒ 回落到站点域派生」（不是「显式空串覆盖一切」）。
func TestLogFreeLLMLanding_EmptyExplicitEnvFallsBackToSiteDomain(t *testing.T) {
	t.Setenv("LLM_GATEWAY_SITE_DOMAIN", "kxpms.cn")
	t.Setenv("FREELLMAPI_PUBLIC_URL", "   ") // 空白串

	out := captureLanding(t)

	if !strings.Contains(out, "https://freellm.kxpms.cn") {
		t.Fatalf("want derived URL when explicit is whitespace, got: %s", out)
	}
	if !strings.Contains(out, "derived from LLM_GATEWAY_SITE_DOMAIN=kxpms.cn") {
		t.Fatalf("want source=derived, got: %s", out)
	}
}

// ── L361 轮扩充的钉测 ───────────────────────────────────────────────

// TestFreeLLMLandingMatchesRequestPath_AllForms 是 L361 轮的核心钉测：
//
// ★ 逐形态对拍「启动日志的落点」与「请求期的落点」★
// ★ ⇒ ★两者必须**逐字相同** ★
//
// ★ 而对拍用的是**同一个 admin 函数**（★ `admin.SiblingLandingForStartup` ★
// ★ —— ★ 它就是请求期 `siblingServiceURL` 的实现体 ★）
// ★ ⇒ ★ 所以这条钉测守的是「**启动侧有没有绕开单一真源**」★
// ★ ⇒ ★ 若有人再在启动侧手写一套解析、★ 这条立刻红 ★
//
// ★★ 而覆盖哪些形态 ★★：
//
//	★ 关键是覆盖**请求期会特殊处理的那些形态**（★ 校验、归一化、丢弃 query ★）
//	★ ⇒ ★ 上一轮那四道钉测**全部是合法形态** ⇒ ⇒ 差异正好落在它们的盲区里 ★
//	★ ⇒ ⇒ 这次逐条钉死 ★
func TestFreeLLMLandingMatchesRequestPath_AllForms(t *testing.T) {
	forms := []struct {
		name    string
		envURL  string
		envSite string
		// wantURL 是**独立写死的期望落点**（★ 第三方事实 ★）。
		//
		// ★★ 为什么不是「也调一次 admin.SiblingLandingForStartup」 ★★：
		//
		//	★ 若两边都调同一个函数、★ 那这条钉测只能证明「启动侧没绕开单一真源」
		//	★ ⇒ ⇒ **它对「那个真源本身算错了」完全失明** ★
		//	★ ⇒ ★ 实测负控自证过这一点：★ 把 admin 侧改成「显式 env 不校验」、
		//	★ admin 自己的钉测红了、★ 而那条对拍钉测**仍绿** ★
		//	★ ⇒ ★ 所以「同构」与「正确」必须**分开守** ★
		//	★ ⇒ ★ 这里写死期望值 ⇒ ★ admin 侧被改坏时本条也会红 ★
		wantURL string
	}{
		{name: "显式合法", envURL: "https://freellm.example.org", envSite: "kxpms.cn", wantURL: "https://freellm.example.org"},
		{name: "显式合法带路径", envURL: "https://freellm.example.org/sso", envSite: "", wantURL: "https://freellm.example.org/sso"},
		{name: "显式合法带 query", envURL: "https://freellm.example.org/sso?token=[REDACTED:secret:1]", envSite: "", wantURL: "https://freellm.example.org/sso"},
		{name: "显式非法 javascript", envURL: "javascript:alert(1)", envSite: "kxpms.cn", wantURL: "https://freellm.kxpms.cn"},
		{name: "显式非法 协议相对", envURL: "//evil.example", envSite: "kxpms.cn", wantURL: "https://freellm.kxpms.cn"},
		{name: "显式非法 userinfo", envURL: "https://[REDACTED:secret:2]@example.org", envSite: "", wantURL: ""},
		{name: "显式空白串", envURL: "   ", envSite: "kxpms.cn", wantURL: "https://freellm.kxpms.cn"},
		{name: "仅站点域", envURL: "", envSite: "itestu.cn", wantURL: "https://freellm.itestu.cn"},
		{name: "站点域大写", envURL: "", envSite: "KXPMS.CN", wantURL: "https://freellm.kxpms.cn"},
		{name: "站点域带端口", envURL: "", envSite: "kxpms.cn:443", wantURL: "https://freellm.kxpms.cn"},
		{name: "站点域粘了 scheme", envURL: "", envSite: "https://kxpms.cn", wantURL: ""},
		{name: "站点域带前导点", envURL: "", envSite: ".kxpms.cn", wantURL: "https://freellm.kxpms.cn"},
		{name: "两级都空", envURL: "", envSite: "", wantURL: ""},
	}

	for _, f := range forms {
		t.Run(f.name, func(t *testing.T) {
			t.Setenv("FREELLMAPI_PUBLIC_URL", f.envURL)
			t.Setenv("LLM_GATEWAY_SITE_DOMAIN", f.envSite)

			// ① 启动期日志。
			out := captureLanding(t)

			// ② 独立期望值（★ 第三方事实 ★）。
			if f.wantURL == "" {
				// ★ 无落点 ⇒ 启动日志**不许**打印任何 url= ★
				if strings.Contains(out, "url=") {
					t.Fatalf("want no landing, but startup log printed one: %s", out)
				}
			} else {
				// ★ 有落点 ⇒ 启动日志必须打印**逐字相同**的那个。
				if !strings.Contains(out, "url="+f.wantURL) && !strings.Contains(out, "url=\""+f.wantURL+"\"") {
					t.Fatalf("startup landing must be %q; log: %s", f.wantURL, out)
				}
			}

			// ③ ★ 请求期落点也必须与同一个期望值一致 ★
			// ★ ⇒ ★ 这条把「同构」与「正确」**合在一处**守 ★
			// ★ ⇒ ★ admin 侧被改坏时（★ 如显式 env 不校验 ★）★ 本条立刻红 ★
			got := admin.SiblingLandingForStartup("FREELLMAPI_PUBLIC_URL", "freellm").URL
			if got != f.wantURL {
				t.Fatalf("request-path landing = %q, want %q", got, f.wantURL)
			}
		})
	}
}

// TestFreeLLMLanding_InvalidExplicitIsCalledOut 守住「显式声明非法 ⇒ 单独说」。
//
// ★ 不单独说的后果：★ 运维只看到「not configured」⇒ ⇒ 他以为「我没写」
// ★ ⇒ ⇒ 找不到病根（★ 实际是他写了、★ 但形态非法 ★）。
func TestFreeLLMLanding_InvalidExplicitIsCalledOut(t *testing.T) {
	t.Setenv("FREELLMAPI_PUBLIC_URL", "javascript:alert(1)")
	t.Setenv("LLM_GATEWAY_SITE_DOMAIN", "")

	out := captureLanding(t)

	if !strings.Contains(out, "WARN") {
		t.Fatalf("want WARN level, got: %s", out)
	}
	if !strings.Contains(out, "FREELLMAPI_PUBLIC_URL") {
		t.Fatalf("want the offending env name in the message, got: %s", out)
	}
	if !strings.Contains(out, "not a valid http(s) URL") {
		t.Fatalf("want 'not a valid http(s) URL' diagnosis, got: %s", out)
	}
	// ★ 关键：★ **不许**出现 url=（★ 因为它没被采纳 ★）
	if strings.Contains(out, "url=") {
		t.Fatalf("an invalid explicit env must not be printed as a landing URL, got: %s", out)
	}
	// ★ 也不许说成「没配置」⇒ ★ 那会让运维以为「我没写」★
	if strings.Contains(out, "not configured (neither") {
		t.Fatalf("must not report 'not configured' when an explicit env was set: %s", out)
	}
}

// TestFreeLLMLanding_InvalidExplicitFallsBackToSiteDomain 守住「非法显式 ⇒ 回落站点域」。
//
// ★ 这条与请求期**逐字同构**（★ `siblingServiceURL` 校验不过 ⇒ 继续看站点域 ★）
// ★ ⇒ ⇒改任何一边、★ 这条与上面的对拍钉测都会红 ★。
func TestFreeLLMLanding_InvalidExplicitFallsBackToSiteDomain(t *testing.T) {
	t.Setenv("FREELLMAPI_PUBLIC_URL", "javascript:alert(1)")
	t.Setenv("LLM_GATEWAY_SITE_DOMAIN", "itestu.cn")

	out := captureLanding(t)

	if !strings.Contains(out, "https://freellm.itestu.cn") {
		t.Fatalf("want fallback to derived site domain, got: %s", out)
	}
	if !strings.Contains(out, "derived from LLM_GATEWAY_SITE_DOMAIN=itestu.cn") {
		t.Fatalf("want source=derived, got: %s", out)
	}
}

// TestFreeLLMLanding_InvalidExplicitWarnsEvenWhenFallbackSucceeds 守住
// 「回落成功时也必须告警」。
//
// ★★ 为什么这条必须存在（L361 轮自己第一版的漏洞）★★
//
//	★ L361 轮第一版把「显式声明非法」的告警放在**未配置分支**里 ★
//	★ ⇒ ⇒ 而显式声明非法时请求期会**回落到站点域** ⇒ ⇒ **落点照样能用** ★
//	★ ⇒ ⇒ 回落成功的情形**静默**了 ★
//	★ ⇒ ⇒ 运维看到「derived from ...」⇒ 他以为显式声明生效了
//	★ ⇒ ⇒ **实际请求去的是派生那个** ⇒ ⇒ 正是本轮要修的那类分歧 ★
//
// ★ ⇒ 所以告警必须独立于落点来源 ★
func TestFreeLLMLanding_InvalidExplicitWarnsEvenWhenFallbackSucceeds(t *testing.T) {
	t.Setenv("FREELLMAPI_PUBLIC_URL", "javascript:alert(1)")
	t.Setenv("LLM_GATEWAY_SITE_DOMAIN", "itestu.cn")

	out := captureLanding(t)

	// ★ 回落成功 ⇒ 落点仍可用（★ 请求期行为、★ 不能变 ★）。
	if !strings.Contains(out, "https://freellm.itestu.cn") {
		t.Fatalf("want fallback to derived site domain, got: %s", out)
	}
	// ★★ 但**必须同时**告警 ★★ ★ 显式声明被忽略了 ★
	if !strings.Contains(out, "WARN") {
		t.Fatalf("an ignored invalid explicit env must still WARN, got: %s", out)
	}
	if !strings.Contains(out, "FREELLMAPI_PUBLIC_URL") {
		t.Fatalf("want the offending env name in the warning, got: %s", out)
	}
	if !strings.Contains(out, "IGNORED") {
		t.Fatalf("want the warning to say the declaration was IGNORED, got: %s", out)
	}
}

// TestFreeLLMLanding_InvalidExplicitWarningTextMatchesReality 守住
// 「告警文案必须与实际情形相符」。
//
// ★★ 为什么这条必须存在（★ 顾问复核当场抓到的第二版缺陷 ★★）：
//
//	★ 第一版修法把告警统一写成「the landing below was derived from ...」
//	★ ⇒ ⇒ 而**站点域也没声明**时压根没有任何落点 ⇒ 「was derived」是**假话** ★
//	★ ⇒ ⇒ 运维读到一句描述了不存在之事的告警 ⇒ ⇒ **告警本身成了误导** ★
//	★ ⇒ ⇒ 文案必须按落点来源分情况 ★
func TestFreeLLMLanding_InvalidExplicitWarningTextMatchesReality(t *testing.T) {
	t.Run("站点域已声明 ⇒ 说「被忽略、落点是派生的」", func(t *testing.T) {
		t.Setenv("FREELLMAPI_PUBLIC_URL", "javascript:alert(1)")
		t.Setenv("LLM_GATEWAY_SITE_DOMAIN", "itestu.cn")

		out := captureLanding(t)
		if !strings.Contains(out, "IGNORED") {
			t.Fatalf("want IGNORED notice, got: %s", out)
		}
		if !strings.Contains(out, "derived from") {
			t.Fatalf("want 'derived from' (the landing really is derived), got: %s", out)
		}
		if strings.Contains(out, "no landing at all") {
			t.Fatalf("must not claim 'no landing at all' when a derived landing exists: %s", out)
		}
	})

	t.Run("站点域也没声明 ⇒ 不得说「was derived from」", func(t *testing.T) {
		t.Setenv("FREELLMAPI_PUBLIC_URL", "javascript:alert(1)")
		t.Setenv("LLM_GATEWAY_SITE_DOMAIN", "")

		out := captureLanding(t)
		if !strings.Contains(out, "IGNORED") {
			t.Fatalf("want IGNORED notice, got: %s", out)
		}
		// ★★ 关键：★ 没有任何落点 ⇒ **不许**说「was derived from」★★
		if strings.Contains(out, "was derived from") {
			t.Fatalf("must not claim a derived landing when there is none: %s", out)
		}
		if !strings.Contains(out, "no landing at all") {
			t.Fatalf("want 'no landing at all' (there really is no landing), got: %s", out)
		}
	})
}

// TestFreeLLMLanding_InvalidExplicitWarningDistinguishesSiteDomainStates 守住
// 「站点域『未声明』与『声明了但非法』必须分开说」。
//
// ★★ 为什么这条必须存在（★ L361 轮自查抓到的第三处假话 ★★）：
//
//	★ 第二版文案在「没有任何落点」时统一说「LLM_GATEWAY_SITE_DOMAIN is not set either」★
//	★ ⇒ ⇒ 而站点域**声明了、但形态非法**（★ 如 `https://kxpms.cn` ★）时 ★
//	★ ⇒ ⇒ 那一句是**假话**（★ 它明明被声明了 ★）★
//	★ ⇒ ⇒ 而「没写」与「写错了」对运维是**两件不同的事** ★
//	★ ⇒ ⇒ 合并成一句 ⇒ ★ 运维会以为「我没写」⇒ ⇒ 找不到病根 ★
func TestFreeLLMLanding_InvalidExplicitWarningDistinguishesSiteDomainStates(t *testing.T) {
	t.Run("站点域压根没声明 ⇒ 说 not set", func(t *testing.T) {
		t.Setenv("FREELLMAPI_PUBLIC_URL", "javascript:alert(1)")
		t.Setenv("LLM_GATEWAY_SITE_DOMAIN", "")

		out := captureLanding(t)
		if !strings.Contains(out, "is not set either") {
			t.Fatalf("want 'is not set either' when the site domain is absent, got: %s", out)
		}
		if strings.Contains(out, "is set but is not a valid bare domain") {
			t.Fatalf("must not claim the site domain 'is set' when it is absent: %s", out)
		}
	})

	t.Run("站点域声明了但非法 ⇒ 不得说 not set", func(t *testing.T) {
		t.Setenv("FREELLMAPI_PUBLIC_URL", "javascript:alert(1)")
		t.Setenv("LLM_GATEWAY_SITE_DOMAIN", "https://kxpms.cn")

		out := captureLanding(t)
		// ★★ 关键：★ 它**被声明了** ⇒ **不许**说「not set」★★
		if strings.Contains(out, "is not set either") {
			t.Fatalf("must not claim the site domain is unset when it was declared (but malformed): %s", out)
		}
		if !strings.Contains(out, "is set but is not a valid bare domain") {
			t.Fatalf("want 'is set but is not a valid bare domain', got: %s", out)
		}
	})
}

// TestFreeLLMLanding_StartupSideDoesNotReadEnvDirectly 守住「启动侧不自己读 env」。
//
// ★ 机器可判形式：★ `cmd/gateway/freellm_visibility_init.go` 里**不许**出现
// ★ `os.Getenv`／`os.LookupEnv` ★
//
// ★ 为什么（★ 这条是本轮缺陷的**形态**本身 ★）：★ 启动侧一旦自己读 env、
// ★ 它就会**长得像**一套独立解析 ⇒ ⇒ 而两份解析必然漂移 ⇒ ⇒ 回到本轮的缺陷 ★
// ⇒ ⇒ 门在这里把「形态」关死 ★
func TestFreeLLMLanding_StartupSideDoesNotReadEnvDirectly(t *testing.T) {
	src, err := os.ReadFile("freellm_visibility_init.go")
	if err != nil {
		t.Fatalf("read startup source: %v", err)
	}
	for _, banned := range []string{"os.Getenv", "os.LookupEnv"} {
		if strings.Contains(string(src), banned) {
			t.Fatalf("startup side must not read env directly (%s found) — use admin.SiblingLandingForStartup", banned)
		}
	}
}
