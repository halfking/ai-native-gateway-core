package main

// pi_analysis_fallback_key_test.go —— 分析 key 回退器的**护栏回归门**
// （★ 2026-12-02 12h 修订审计轮 P1-1 ★）
//
// # ★★ 这道门钉住的是什么 ★★
//
// ★ 护栏的**声明**（★ analysisFallbackKeyProvider 的注释 ★）：
//
//	「已被端点拒绝过的 key 短期内不再返回（consumed 集，防「同一条坏 key 反复回退」）」
//
// ★ ★★ 而护栏的**原实现**（★ 审计实测 ★）：
//
//	★ `consumed` 只在**缓存命中**的快速路径上被读 ★
//	★ 而 `MarkFallbackRejected` 在登记坏 key 的**同时清空缓存** ★
//	★ ⇒ ⇒ 清空后快速路径**永不命中** ⇒ ⇒ 慢路径重新查库、
//	  **不查 consumed**、把**同一条坏 key** 再写回缓存 ⇒ ⇒ **护栏是死代码** ★
//
// ★★ 后果（★ 机制级，非推测 ★）★★：
//
//	★ ① 每次摘要调用：POST(主 key)→401 → POST(坏备选)→401 → 重新登记 → 下次再来一遍
//	  ⇒ ★ **上游被打两次且两次都失败**（★ 而回退机制的初衷是「换一把能用的」 ★）
//	★ ② 拒绝动作清空缓存 ⇒ ★ **每次**分析调用都要打一次 5s 超时的库查询
//	  ⇒ ★ 而设计意图是 **5 分钟一次** ⇒ ★ **DB 压力放大 300 倍** ★
//
// # ★★ 为什么这道门必须用**真实 provider**（而不是 stub）★★
//
// ★ 全仓无任何测试覆盖真实 provider 的该护栏（★ 原 openai_client_test.go 用的是 stub ★）
// ★ ⇒ ⇒ 护栏的死代码状态**长期无人发现** ⇒ ⇒ 本门用**真 provider**（★ sqlmock 供库 ★）。

import (
	"regexp"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"

	"github.com/kaixuan/llm-gateway-go/secret"
)

// fallbackKeyTestKeyring 造一个可用的 keyring（★ 供加密/解密用 ★）。
func fallbackKeyTestKeyring(t *testing.T) *secret.Keyring {
	t.Helper()
	var key [32]byte
	for i := range key {
		key[i] = byte(i)
	}
	kr, err := secret.NewKeyring(map[string][32]byte{"k1": key}, "k1")
	if err != nil {
		t.Fatalf("NewKeyring: %v", err)
	}
	return kr
}

// fallbackKeyTestCipher 加密一条明文 key（★ 落库形态 ★）。
func fallbackKeyTestCipher(t *testing.T, kr *secret.Keyring, plaintext string) string {
	t.Helper()
	env, err := secret.EncryptAESGCM([]byte(plaintext), kr)
	if err != nil {
		t.Fatalf("EncryptAESGCM: %v", err)
	}
	return env
}

// TestFallbackKeyProvider_RejectedKeyIsNotHandedOutAgain 是本门的**核心断言**：
// ★ 被 `MarkFallbackRejected` 登记过的 key，**再调用 FallbackAnalysisKey 不得被交出** ★
//
// ★ ★★ 变异自证（★ 本门有牙的证明 ★）★★：
//
//	★ 把 queryKey 里的 `if consumed[k] { continue }` 删掉 ⇒ ★ 本门 FAIL ★
//	★ （★ 因为此时慢路径会把**同一条坏 key** 再写回缓存并交出 ★）
//
// ★ ★★ 反向断言（★ 护栏不许变成「整体失效」★）★★：
//
//	★ 库里若还有**第二条**可用 key ⇒ ★ 护栏必须**换一条**交出（★ 而不是返回空 ★）
//	★ ⇒ ★ 这条断言同时挡住「把 LIMIT 8 改回 LIMIT 1」的退化修法 ★。
func TestFallbackKeyProvider_RejectedKeyIsNotHandedOutAgain(t *testing.T) {
	kr := fallbackKeyTestKeyring(t)
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	const badKey = "sk-bad-rejected-key"
	const goodKey = "sk-good-second-key"

	// 库里有两条候选（★ created_at DESC ⇒ 坏的那条在前 ★）。
	mock.ExpectQuery(regexp.QuoteMeta("SELECT key_ciphertext FROM api_keys")).
		WillReturnRows(sqlmock.NewRows([]string{"key_ciphertext"}).
			AddRow(fallbackKeyTestCipher(t, kr, badKey)).
			AddRow(fallbackKeyTestCipher(t, kr, goodKey)))

	p := newAnalysisFallbackKeyProvider(db, kr, nil)

	// ① 第一次：交出坏 key（★ 库里最新那条 ★）。
	got := p.FallbackAnalysisKey()
	if got != badKey {
		t.Fatalf("第一次调用：got = %q，want %q（★ 应交出库里最新那条 ★）", got, badKey)
	}

	// ② 端点把它拒了 ⇒ 登记坏 key（★ 客户端在备选也被拒时回调 ★）。
	p.MarkFallbackRejected(badKey)

	// ③ 再调用：**不得**再交出坏 key。
	mock.ExpectQuery(regexp.QuoteMeta("SELECT key_ciphertext FROM api_keys")).
		WillReturnRows(sqlmock.NewRows([]string{"key_ciphertext"}).
			AddRow(fallbackKeyTestCipher(t, kr, badKey)).
			AddRow(fallbackKeyTestCipher(t, kr, goodKey)))

	got = p.FallbackAnalysisKey()
	if got == badKey {
		t.Fatalf("★ 被拒的 key %q **又被交出**了 ⇒ ★ 护栏失效（★ 这是本门要挡的缺陷 ★）", badKey)
	}
	if got != goodKey {
		t.Fatalf("got = %q，want %q（★ 护栏应**换一条**可用 key、★ 而不是返回空或交出坏 key ★）", got, goodKey)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("未满足的期望：%v", err)
	}
}

// TestFallbackKeyProvider_RejectedKeyNotCachedAgain 钉住**缓存面**的行为：
// ★ 坏 key 被拒后**不得**再进缓存（★ 否则下一轮仍会交出它 ★）。
//
// ★ 与上一条互补：★ 上一条钉「交出什么」，★ 本条钉「缓存里留什么」 ★。
func TestFallbackKeyProvider_RejectedKeyNotCachedAgain(t *testing.T) {
	kr := fallbackKeyTestKeyring(t)
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	const badKey = "sk-bad-cached-key"

	mock.ExpectQuery(regexp.QuoteMeta("SELECT key_ciphertext FROM api_keys")).
		WillReturnRows(sqlmock.NewRows([]string{"key_ciphertext"}).
			AddRow(fallbackKeyTestCipher(t, kr, badKey)))

	p := newAnalysisFallbackKeyProvider(db, kr, nil)
	if got := p.FallbackAnalysisKey(); got != badKey {
		t.Fatalf("第一次调用：got = %q，want %q", got, badKey)
	}
	p.MarkFallbackRejected(badKey)

	// 缓存里不得留着这条坏 key（★ 直接读内部状态 ★ 白色盒断言 ★）。
	p.mu.Lock()
	cached := p.cached
	p.mu.Unlock()
	if cached == badKey {
		t.Fatalf("★ 坏 key %q **仍留在缓存里** ⇒ ★ 下一轮仍会被交出 ⇒ ★ 护栏失效 ★", badKey)
	}
}

// TestFallbackKeyProvider_AllCandidatesRejected_ReturnsEmpty 钉住**边界**：
// ★ 库里**所有**候选都被拒过 ⇒ ★ 返回空串（★ 客户端据此跳过回退 ★）
// ★ ⇒ ★ **不是**把坏 key 再交出去 ★。
func TestFallbackKeyProvider_AllCandidatesRejected_ReturnsEmpty(t *testing.T) {
	kr := fallbackKeyTestKeyring(t)
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	const badKey = "sk-only-candidate"

	mock.ExpectQuery(regexp.QuoteMeta("SELECT key_ciphertext FROM api_keys")).
		WillReturnRows(sqlmock.NewRows([]string{"key_ciphertext"}).
			AddRow(fallbackKeyTestCipher(t, kr, badKey)))

	p := newAnalysisFallbackKeyProvider(db, kr, nil)
	if got := p.FallbackAnalysisKey(); got != badKey {
		t.Fatalf("第一次调用：got = %q，want %q", got, badKey)
	}
	p.MarkFallbackRejected(badKey)

	mock.ExpectQuery(regexp.QuoteMeta("SELECT key_ciphertext FROM api_keys")).
		WillReturnRows(sqlmock.NewRows([]string{"key_ciphertext"}).
			AddRow(fallbackKeyTestCipher(t, kr, badKey)))

	if got := p.FallbackAnalysisKey(); got != "" {
		t.Fatalf("★ 全部候选都被拒时 got = %q，want \"\"（★ 不得交出被拒的 key ★）", got)
	}
}

// TestFallbackKeyProvider_QueryTakesMultipleCandidates 钉住**多候选**这一前提：
// ★ 查询必须**取多行**（★ LIMIT 8 ★）⇒ ★ 否则「换一条备选」根本无从谈起 ★
//
// ★ ★★ 变异自证（★ 本门有牙的证明 ★）★★：
//
//	★ 把 `LIMIT 8` 改回 `LIMIT 1` ⇒ ★ 本门 FAIL ★
func TestFallbackKeyProvider_QueryTakesMultipleCandidates(t *testing.T) {
	kr := fallbackKeyTestKeyring(t)

	// ★ 自定义 matcher 捕获**实际执行的 SQL 原文** ★。
	var seenSQL string
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(
		sqlmock.QueryMatcherFunc(func(expected, actual string) error {
			seenSQL = actual
			return nil
		})))
	if err != nil {
		t.Fatalf("sqlmock.New (matcher): %v", err)
	}
	defer db.Close()
	mock.ExpectQuery(".*").
		WillReturnRows(sqlmock.NewRows([]string{"key_ciphertext"}).
			AddRow(fallbackKeyTestCipher(t, kr, "sk-a")))

	p := newAnalysisFallbackKeyProvider(db, kr, nil)
	_ = p.FallbackAnalysisKey()

	if !strings.Contains(seenSQL, "LIMIT 8") {
		t.Fatalf("★ 候选查询没有取多行（★ 期望 LIMIT 8 ★）⇒ ★ 「换一条备选」无从谈起 ★\n实际 SQL：\n%s", seenSQL)
	}
}
