package executors

import (
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/errorsx"
)

// TestStickyCache_MarkDegradedMultiLevel_KeepsBinding —— L461／第 330 轮
// 节点级记忆的核心断言：节点失败后，绑定**仍指向原节点**（不迁移到降级
// 目标），并被标记为「降级中」。
//
// 负控锚点：把 MarkDegradedMultiLevel 改成「改写 credential_id」⇒ 本用例
// 变红（绑定会指向降级目标）。
func TestStickyCache_MarkDegradedMultiLevel_KeepsBinding(t *testing.T) {
	cache := NewStickyCache()
	defer cache.Close()

	appID, keyID := 1, 2
	const (
		tenant  = "t-degraded"
		session = "sess-1"
		model   = "gpt-4"
		cred    = 42
	)
	cache.RecordSuccessMultiLevel(tenant, &appID, &keyID, "default", session, model, cred)

	l1, _, _ := buildStickyKeys(tenant, &appID, &keyID, "default", session, model)
	if l1 == "" {
		t.Fatal("L1 key must not be empty for a session+model identity")
	}

	// 节点失败（余额用尽）⇒ 降级记忆落账。
	marked := cache.MarkDegradedMultiLevel(
		tenant, &appID, &keyID, "default", session, model, cred,
		errorsx.KindQuotaBalance, 2*time.Hour,
	)
	if !marked {
		t.Fatal("MarkDegradedMultiLevel must mark an existing binding")
	}

	got := cache.GetMultiLevel(tenant, &appID, &keyID, "default", session, model)
	if !got.Found || got.CredentialID != cred {
		t.Fatalf("degraded session must still remember the original node: got %+v, want credential %d", got, cred)
	}
	if got.Level != StickyLevelSession {
		t.Fatalf("degraded session lookup level = %v, want %v", got.Level, StickyLevelSession)
	}

	degraded, since, kind := cache.DegradedState(l1)
	if !degraded {
		t.Fatal("binding must be marked degraded")
	}
	if since.IsZero() {
		t.Fatal("degraded marker must carry a timestamp")
	}
	if kind != errorsx.KindQuotaBalance {
		t.Fatalf("degraded kind = %q, want %q", kind, errorsx.KindQuotaBalance)
	}
}

// TestStickyCache_MarkDegradedMultiLevel_NoBindingIsNoop —— 没有匹配的绑定
// （本次请求根本没有 sticky 命中）时不得凭空造出一条记忆。
func TestStickyCache_MarkDegradedMultiLevel_NoBindingIsNoop(t *testing.T) {
	cache := NewStickyCache()
	defer cache.Close()

	appID, keyID := 1, 2
	if cache.MarkDegradedMultiLevel(
		"t", &appID, &keyID, "default", "sess-none", "gpt-4", 7,
		errorsx.KindTransient, time.Hour,
	) {
		t.Fatal("MarkDegradedMultiLevel must not create a binding out of thin air")
	}
}

// TestStickyCache_MarkDegradedMultiLevel_IgnoresOtherCredentials —— 绑定
// 指向别的凭据时，不得把「降级」标记打到别人的绑定上。
func TestStickyCache_MarkDegradedMultiLevel_IgnoresOtherCredentials(t *testing.T) {
	cache := NewStickyCache()
	defer cache.Close()

	appID, keyID := 1, 2
	cache.RecordSuccessMultiLevel("t", &appID, &keyID, "default", "sess", "gpt-4", 11)

	l1, _, _ := buildStickyKeys("t", &appID, &keyID, "default", "sess", "gpt-4")
	if cache.MarkDegradedMultiLevel("t", &appID, &keyID, "default", "sess", "gpt-4", 99,
		errorsx.KindQuotaBalance, time.Hour) {
		t.Fatal("MarkDegradedMultiLevel must not mark a binding owned by another credential")
	}
	if degraded, _, _ := cache.DegradedState(l1); degraded {
		t.Fatal("binding of another credential must not be marked degraded")
	}
}

// TestStickyCache_RecordSuccessMultiLevel_ClearsDegradedState —— 回切的
// 落点：原节点恢复后，同节点成功会把绑定刷新回正常态 ⇒ 降级标记随之清零
// （会话回到「正常粘住原节点」的状态，而不是永远停在降级态）。
func TestStickyCache_RecordSuccessMultiLevel_ClearsDegradedState(t *testing.T) {
	cache := NewStickyCache()
	defer cache.Close()

	appID, keyID := 1, 2
	cache.RecordSuccessMultiLevel("t", &appID, &keyID, "default", "sess", "gpt-4", 11)
	l1, _, _ := buildStickyKeys("t", &appID, &keyID, "default", "sess", "gpt-4")

	if !cache.MarkDegradedMultiLevel("t", &appID, &keyID, "default", "sess", "gpt-4", 11,
		errorsx.KindQuotaBalance, time.Hour) {
		t.Fatal("MarkDegradedMultiLevel must mark the binding")
	}
	if degraded, _, _ := cache.DegradedState(l1); !degraded {
		t.Fatal("binding must be degraded before the recovery")
	}

	// 原节点恢复并成功服务 ⇒ 绑定刷新 ⇒ 降级标记清除。
	cache.RecordSuccessMultiLevel("t", &appID, &keyID, "default", "sess", "gpt-4", 11)
	if degraded, _, _ := cache.DegradedState(l1); degraded {
		t.Fatal("degraded marker must be cleared once the original node serves again")
	}
}

// TestStickyCache_MarkDegradedMultiLevel_ExtendsTTL —— 降级记忆必须比普通
// L1 TTL 长（否则「等原节点恢复」的窗口在半路过期 ⇒ 等于没有记忆）。
func TestStickyCache_MarkDegradedMultiLevel_ExtendsTTL(t *testing.T) {
	cache := NewStickyCache()
	defer cache.Close()

	appID, keyID := 1, 2
	cache.RecordSuccessMultiLevel("t", &appID, &keyID, "default", "sess", "gpt-4", 11)
	l1, _, _ := buildStickyKeys("t", &appID, &keyID, "default", "sess", "gpt-4")

	cache.mu.RLock()
	before := cache.items[l1].expiresAt
	cache.mu.RUnlock()

	const degradedTTL = 2 * time.Hour
	if !cache.MarkDegradedMultiLevel("t", &appID, &keyID, "default", "sess", "gpt-4", 11,
		errorsx.KindQuotaBalance, degradedTTL) {
		t.Fatal("MarkDegradedMultiLevel must mark the binding")
	}

	cache.mu.RLock()
	after := cache.items[l1].expiresAt
	cache.mu.RUnlock()

	if !after.After(before) {
		t.Fatalf("degraded memory TTL must be extended: before=%s after=%s", before, after)
	}
	if remaining := time.Until(after); remaining < degradedTTL-time.Minute {
		t.Fatalf("degraded memory TTL = %s, want ~%s", remaining, degradedTTL)
	}
}
