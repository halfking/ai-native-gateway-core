package admin

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// ★ 2026-12-13 12h 审计轮（F1 · P0）—— marketplace 包级状态并发回归钉测。
//
// WHAT
// ----
// 这道门守的是 `mockMyPlugins` 这个**包级可变切片**的并发安全。
//
// 背景：82e8dd0ece 带入的 marketplace 后端里，purchase／install 两个 HTTP handler
// 都会写这个切片（append 与原地改字段），而**无锁**：
//
//	写点：mockMyPlugins = append(mockMyPlugins, newPurchase)
//	读点：for _, mp := range mockMyPlugins { … }
//
// ⇒ 两个管理员并发购买时：
//   ① `go test -race` 实测报 DATA RACE（写点 vs 读点）；
//   ② 即便没有 race，append 也不是原子的 ⇒ **丢更新**（两次购买只留一条）。
//
// 本轮处置：锁下沉到数据的家（`mockMyPluginsMu`），检查与追加落在**同一临界区**，
// 读侧取**副本**（不再与包内状态别名）。
//
// ⇒ 所以本道门有两组断言：
//   ① **无 race**（`-race` 下跑 ⇒ 数据竞争会让它红）；
//   ② **无丢更新**（并发购买不同 plugin ⇒ 条数必须齐）。
//
// WHY
// ---
// ★ 这不是「怕以后有人写错」⇒ ★ 实测**已经发生**：修复前同一份测试
//   `-race` 实测报 WARNING: DATA RACE（marketplace.go:300 vs :322）。
// ⇒ 这道门是那次的**回归钉**，防止锁被后续改动摘掉。

// purchaseOnce 购买一次并返回 HTTP 状态码。
func purchaseOnce(t *testing.T, pluginID string) int {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/marketplace/purchase",
		strings.NewReader(`{"plugin_id":"`+pluginID+`"}`))
	rec := httptest.NewRecorder()
	HandlePurchasePlugin(rec, req)
	return rec.Code
}

// TestMarketplaceConcurrentPurchase_NoDataRace_NoLostUpdate 是并发回归主用例。
//
// ⇒ 用**不同的 plugin_id** 并发购买（★ 同 id 会被 409 短路 ⇒ 测不到写竞争 ★）。
func TestMarketplaceConcurrentPurchase_NoDataRace_NoLostUpdate(t *testing.T) {
	// ★ mock 市场自 2026-12-14 起缺省关（见 marketplaceMockEnabled）⇒ 本用例
	// ★ 显式打开，否则测到的将是 503 而不是并发行为。
	t.Setenv("LLM_GATEWAY_MARKETPLACE_ENABLED", "1")
	ids := []string{"mcp-auth-sso", "mcp-analytics"}

	// 记录本轮开始前的基线条数（★ 两个 id 都不在基线里 ★）。
	base := len(mockMyPluginsSnapshot())

	var wg sync.WaitGroup
	codes := make([]int, len(ids))
	for i, id := range ids {
		wg.Add(1)
		go func(idx int, pid string) {
			defer wg.Done()
			codes[idx] = purchaseOnce(t, pid)
		}(i, id)
	}
	wg.Wait()

	for i, c := range codes {
		if c != http.StatusOK {
			t.Errorf("购买 %s 期望 200，实际 %d", ids[i], c)
		}
	}

	// ⇒ 两条都必须在（★ 丢更新会让这里少一条 ★）。
	got := len(mockMyPluginsSnapshot())
	if got != base+len(ids) {
		t.Errorf("并发购买后条数 = %d，期望 %d ⇒ ★★ 丢更新 ★★（锁未覆盖读-改-写全序列）", got, base+len(ids))
	}
}

// TestMarketplaceConcurrentPurchaseSameID_NoDuplicate 钉「同 id 并发不得重复入库」。
//
// ⇒ 检查与追加在同一临界区 ⇒ 并发同 id 购买**只有一个**成功、其余 409。
func TestMarketplaceConcurrentPurchaseSameID_NoDuplicate(t *testing.T) {
	t.Setenv("LLM_GATEWAY_MARKETPLACE_ENABLED", "1")
	const id = "mcp-redis-cache" // ★ 已在基线里 ⇒ 全部应 409 ★
	base := len(mockMyPluginsSnapshot())

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if c := purchaseOnce(t, id); c != http.StatusConflict {
				t.Errorf("重复购买 %s 期望 409，实际 %d", id, c)
			}
		}()
	}
	wg.Wait()

	if got := len(mockMyPluginsSnapshot()); got != base {
		t.Errorf("重复购买后条数 = %d，期望 %d ⇒ 重复入库", got, base)
	}
}

// TestMarketplaceConcurrentInstallAndPurchase_NoDataRace 钉 install 与 purchase 并发。
//
// ⇒ install 原地改字段（写）＋ purchase append（写）⇒ 两类写并发。
func TestMarketplaceConcurrentInstallAndPurchase_NoDataRace(t *testing.T) {
	t.Setenv("LLM_GATEWAY_MARKETPLACE_ENABLED", "1")
	const id = "mcp-auth-sso"

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_ = purchaseOnce(t, id)
	}()
	go func() {
		defer wg.Done()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/marketplace/install",
			strings.NewReader(`{"plugin_id":"`+id+`"}`))
		rec := httptest.NewRecorder()
		HandleInstallPlugin(rec, req)
	}()
	wg.Wait()

	// ⇒ 不崩即可（★ 修复前这里会报 DATA RACE ★）。
	if _, ok := mockMyPluginsGet(id); !ok {
		t.Errorf("并发后 %s 不在已购列表中", id)
	}
}
