package localservice

// runtime_tiers_scan_test.go —— 「按档位归并」的**行为门**（★ 判决性 ★）。
//
// # 这道门守的是哪条缺陷（★ 2026-12-02 第 165 轮实测 ★）
//
// ★ 宿主上 **8081 与 8082 各跑着一个 whisper.cpp server**（★ 正好是目录里的
//   快速档与高精档 ★）⇒ ★ 两档是**两个供应商**（★ whisper-cpp ＋
//   whisper-cpp-large ★）⇒ ★⇒ ★ **⇒ 而按 kind 归并会把高精档那台整个丢掉** ★★
//
// ★ 而【宿主侧 CLI 那次只报了一个】就是这个缺陷的**真实表现**：
// ★ `localctl scan`（★ 自己的宿主视角、★ 不带档位 ★）⇒ ★ 只报 8081 ★
//
// # ★★ **而【本轮修的到底是什么】★★
//
// ★ ★★ **不是「让扫描器认识 whisper」**（★ 那个第 159 轮就做完了 ★）★★
// ★ ★★ **而是「让【没有 DB 的宿主侧】也能拿到档位」** ★★
//
// ★ ⇒ ★⇒ ★ **⇒ 而那道门必须钉住的是【档位一到位 ⇒ 两档都在】** ★★ ★★
//
// ★ ★★ **而【为什么用假服务而不是真机】**：★ 真机那两个 whisper 是**用户在跑**
// 的进程（★ 不能在门里依赖它们活着 ★）⇒ ★ ⇒ **⇒ 用假服务模拟同款形态**
// （★ 根页自报标题、★ 两台不同端口 ★）★ ★★

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fakeWhisperServer 起一个「根页自报 Whisper.cpp Server」的假服务。
//
// ★ 与真机的形态同款（★ 根页回 HTML 标题、★ 而**没有** OpenAI 兼容面 ★）
// ⇒ ★ ⇒ **⇒ 走的正是 `probeRootSelfReport` 那条判据** ★
func fakeWhisperServer(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html><head><title>Whisper.cpp Server</title></head><body></body></html>"))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// TestScannerKeepsBothTiersWhenTiersKnown —— **带档位 ⇒ 两档都在**。
//
// ★ 而【这正是宿主侧 CLI 现在的行为】（★ `StaticRuntimeTiers()` ★）
func TestScannerKeepsBothTiersWhenTiersKnown(t *testing.T) {
	srvA := fakeWhisperServer(t)
	srvB := fakeWhisperServer(t)
	rootA, rootB := serverRoot(t, srvA), serverRoot(t, srvB)
	hostA, portA, _ := strings.Cut(strings.TrimPrefix(rootA, "http://"), ":")
	hostB, portB, _ := strings.Cut(strings.TrimPrefix(rootB, "http://"), ":")

	scanner := NewScanner(Options{
		HTTPClient: srvA.Client(),
		Endpoints: []Endpoint{
			{Host: hostA, Port: atoiOrFail(t, portA)},
			{Host: hostB, Port: atoiOrFail(t, portB)},
		},
		// ★ 档位：★ 两个端口**都是 whisper.cpp 的登记档位** ⇒ ★ ⇒
		// ★ **两台必须各占一档**（★ 而**不是**合成一个 ★）★★
		Tiers: map[string][]int{
			KindWhisperCPP: {atoiOrFail(t, portA), atoiOrFail(t, portB)},
		},
	})
	report := scanner.Scan(context.Background())

	if len(report.Services) != 2 {
		t.Fatalf("★ 带档位时只认出 %d 个服务、★ 期望 2 个（★ 两档各占一档 ★）⇒ ⇒ "+
			"★ **多档本地服务被合并掉了一档** ⇒ ★ 那一档的供应商就永远建不出来 ★"+
			"（attempts=%+v）", len(report.Services), report.Attempts)
	}
	for _, svc := range report.Services {
		if svc.Kind != KindWhisperCPP {
			t.Errorf("★ 认出 kind=%q、★ 期望 %q", svc.Kind, KindWhisperCPP)
		}
	}
}

// TestScannerMergesSameKindWithoutTiers —— **不带档据 ⇒ 合成一个**。
//
// ★ 这是【老行为】、★ 也是【为什么档位必须到位】的对照组 ★
// ⇒ ★ 而【这条门的作用是钉住「差异来自档位、★ 而不是来自别的什么」】★★
func TestScannerMergesSameKindWithoutTiers(t *testing.T) {
	srvA := fakeWhisperServer(t)
	srvB := fakeWhisperServer(t)
	rootA, rootB := serverRoot(t, srvA), serverRoot(t, srvB)
	hostA, portA, _ := strings.Cut(strings.TrimPrefix(rootA, "http://"), ":")
	hostB, portB, _ := strings.Cut(strings.TrimPrefix(rootB, "http://"), ":")

	scanner := NewScanner(Options{
		HTTPClient: srvA.Client(),
		Endpoints: []Endpoint{
			{Host: hostA, Port: atoiOrFail(t, portA)},
			{Host: hostB, Port: atoiOrFail(t, portB)},
		},
		// ★ **刻意不给 Tiers** ⇒ ★ 退回「按 kind 归并」 ★
	})
	report := scanner.Scan(context.Background())

	if len(report.Services) != 1 {
		t.Fatalf("★ 不带档位时认出 %d 个服务、★ 期望 1 个（★ 按 kind 归并 ★）⇒ ⇒ "+
			"★ **门失准**：★ 若这条变了、★ 说明「档位决定多档」这件事已经不成立 ★"+
			"（attempts=%+v）", len(report.Services), report.Attempts)
	}
}

// TestStaticRuntimeTiersCoverWhisperBothTiers —— 静态真源里 whisper 两档都在。
//
// ★ 而【这条门的作用是钉住「CLI 用的那份静态真源、★ 恰好覆盖了这个真实场景」】
// ★ ⇒ ★ 否则上面两条行为门过了、★ 而 CLI 实际拿到的档位里没有 whisper ⇒ ★
// ★ **CLI 仍然只报一个** ★★
func TestStaticRuntimeTiersCoverWhisperBothTiers(t *testing.T) {
	static := StaticRuntimeTiers()
	ports := static[KindWhisperCPP]
	if len(ports) != 2 {
		t.Fatalf("★ 静态真源里 %q 只有 %d 档（%v）⇒ ⇒ ★ 期望两档（8081／8082）⇒ ⇒ "+
			"★ **宿主侧 CLI 会把 whisper 的两档合并成一个** ★", KindWhisperCPP, len(ports), ports)
	}
	has8081, has8082 := false, false
	for _, p := range ports {
		switch p {
		case 8081:
			has8081 = true
		case 8082:
			has8082 = true
		}
	}
	if !has8081 || !has8082 {
		t.Errorf("★ 静态真源里 %q 的档位 = %v、★ 期望同时含 8081 与 8082 ★", KindWhisperCPP, ports)
	}
}
