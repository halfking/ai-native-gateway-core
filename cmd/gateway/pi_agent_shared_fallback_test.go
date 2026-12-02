package main

// pi_agent_shared_fallback_test.go —— PI 分析链与 session summary 链
// **共用同一个分析 key 回退 provider** 的契约门
// （★ 2026-12-02 12h 修订审计轮 P1-2 ★）
//
// # ★★ 这道门钉住的是什么 ★★
//
// ★ main.go 装配 `analysisFallbackKeyProviderShared` 时**宣称**：
//
//	「PI 分析链与 session summary 链共用同一个实例——同一把备选 key、
//	  同一份 consumed 集（坏 key 两侧都防重）、同一份 5 分钟 TTL 缓存」
//
// ★ ★★ 而实现此前是（★ 审计实测 ★）：
//
//	★ `initPIAgent` 内部**自己** `newAnalysisFallbackKeyProvider(...)` 造了
//	  **另一个**实例 ⇒ ★ 两份 consumed 集、两份缓存 ⇒ ★ **宣称是假的** ★
//
// ★ ★★ 为什么要修（★ 与 P1-1 叠加才有杀伤力 ★）★★：
//
//	★ P1-1 修好后 consumed 集**真的**能挡住坏 key ⇒ ★ 但只挡**自己那条链** ★
//	★ ⇒ ★ summary 链拒掉的坏 key ★ PI 链照样拿得到 ⇒ ★ 跨链去重**未成立** ★
//
// # ★★ 为什么判据是**身份**而不是**行为** ★★
//
// ★ 「两条链用同一个实例」这件事本身就是**身份**问题（★ 同一个指针 ★）
// ★ ⇒ ★ 门就钉它 ⇒ ★ 判据直接、不绕、★ 且不依赖任何 DB 行为 ★
// ★ ⇒ ★ 若改成行为判据（★ 「跑一次看护栏是否跨链生效」★）⇒
//	  ★ 需要**真的触发**一次上游 401 ⇒ ★ 脆、★ 慢、★ 且依赖上游行为 ★

import (
	"database/sql"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"

	"github.com/kaixuan/llm-gateway-go/secret"
)

// TestResolveAnalysisFallbackProvider_PrefersSharedInstance 钉住**注入优先级**：
// ★ 传入共享实例 ⇒ ★ **必须原样返回它**（★ 而不是新建一个 ★）。
//
// ★ ★★ 变异自证（★ 本门有牙的证明 ★）★★：
//
//	★ 把 resolveAnalysisFallbackProvider 里的 `if shared != nil { return shared }`
//	  删掉 ⇒ ★ 本门 FAIL ★
func TestResolveAnalysisFallbackProvider_PrefersSharedInstance(t *testing.T) {
	db, _, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	shared := newAnalysisFallbackKeyProvider(db, nil, nil)

	got := resolveAnalysisFallbackProvider(shared, db, nil, nil)
	if got != shared {
		t.Fatalf("★ 共享实例未被采用（★ got=%p ★ want=%p ★）⇒ ★ 两条链会各有一份 consumed 集 ★",
			got, shared)
	}
}

// TestResolveAnalysisFallbackProvider_FallsBackToFresh 钉住**降级路径**：
// ★ 共享实例为 nil（★ DB 未启用 ★）⇒ ★ 必须**自建**一个（★ 不得返回 nil ★）
// ★ ⇒ ★ 不得因为接线变化而让 PI 链失去回退能力 ★。
func TestResolveAnalysisFallbackProvider_FallsBackToFresh(t *testing.T) {
	db, _, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	got := resolveAnalysisFallbackProvider(nil, db, nil, nil)
	if got == nil {
		t.Fatal("★ 共享实例为 nil 时返回了 nil ⇒ ★ PI 链将失去回退能力 ★")
	}
	if got.db != db {
		t.Fatal("★ 自建实例没有用上传入的 db ⇒ ★ 接线错误 ★")
	}
}

// TestPIAgentSharedFallbackCarriesSameConsumedSet 钉住**跨链护栏的实质**：
// ★ 共享实例被拒过的 key ⇒ ★ 经 PI 链的 provider 解析路径**同样拿不到** ★
// ★ ⇒ ★ 这就是「坏 key 两侧都防重」的真实含义 ★。
//
// ★ ★★ 与上面两条互补 ★★：
//
//	★ 上面两条钉「**选了哪个实例**」（★ 身份 ★）★
//	★ 本条钉「**那个实例的护栏确实覆盖 PI 链**」（★ 实质 ★）
func TestPIAgentSharedFallbackCarriesSameConsumedSet(t *testing.T) {
	kr := fallbackKeyTestKeyring(t)
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	const rejectedKey = "sk-cross-chain-rejected"

	mock.ExpectQuery(regexp.QuoteMeta("SELECT key_ciphertext FROM api_keys")).
		WillReturnRows(sqlmock.NewRows([]string{"key_ciphertext"}).
			AddRow(fallbackKeyTestCipher(t, kr, rejectedKey)))

	shared := newAnalysisFallbackKeyProvider(db, kr, nil)
	// summary 链拒掉了这条 key（★ 客户端回调 ★）。
	shared.MarkFallbackRejected(rejectedKey)

	// PI 链经**同一个解析函数**取 provider。
	piProvider := resolveAnalysisFallbackProvider(shared, db, kr, nil)
	if piProvider != shared {
		t.Fatal("★ PI 链拿到的不是共享实例 ⇒ ★ 跨链护栏不成立 ★")
	}

	// ⇒ ★ PI 链也拿不到那条被拒的 key ★
	mock.ExpectQuery(regexp.QuoteMeta("SELECT key_ciphertext FROM api_keys")).
		WillReturnRows(sqlmock.NewRows([]string{"key_ciphertext"}).
			AddRow(fallbackKeyTestCipher(t, kr, rejectedKey)))

	if got := piProvider.FallbackAnalysisKey(); got == rejectedKey {
		t.Fatalf("★ PI 链交出了 summary 链已拒的 key %q ⇒ ★ 跨链去重未成立 ★", rejectedKey)
	}
}

// 编译期断言：★ resolveAnalysisFallbackProvider 的入参形态不许悄悄变 ★。
var _ func(*analysisFallbackKeyProvider, *sql.DB, *secret.Keyring, []byte) *analysisFallbackKeyProvider = resolveAnalysisFallbackProvider
