package session

// session_pref_degrade_test.go —— L461／第 330 轮「路由记忆与回切」轮：
// 模型级降级记忆的**原模型链**口径。
//
// ★ 为什么要有这条 ★：降级链可以是 A → B → C（每次都是「当前模型没有
// 可用节点」）。若每次降级都把 origin 覆盖成上一次落点，origin 就变成了
// B ⇒「记住**最初**的模型」失效（A 恢复后会话只记得 B，回不到 A）。
//
// 负控锚点：把 MarkDegraded 改回「无条件覆盖 origin」⇒ 本用例变红。

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
)

// TestSessionPreferenceMarkDegraded_KeepsFirstOrigin —— 二次降级不得覆盖
// 原模型；只更新「这次降级到了哪个模型」。
func TestSessionPreferenceMarkDegraded_KeepsFirstOrigin(t *testing.T) {
	mr := miniredis.RunT(t)
	sp := NewSessionPreference(NewRedisClient(mr.Addr(), "", 0))
	ctx := context.Background()
	const sessionID = "sess-degrade-chain"

	if err := sp.MarkDegraded(ctx, sessionID, "model-a", "model-b", "no_node"); err != nil {
		t.Fatalf("first degrade: %v", err)
	}
	deg, ok := sp.GetDegraded(ctx, sessionID)
	if !ok {
		t.Fatal("the first degrade must be recorded")
	}
	if deg.OriginModel != "model-a" || deg.FallbackModel != "model-b" {
		t.Fatalf("first degrade record = %+v, want origin=model-a fallback=model-b", deg)
	}

	// 第二次降级：B 也不可用了 ⇒ 落到 C。
	if err := sp.MarkDegraded(ctx, sessionID, "model-b", "model-c", "no_node"); err != nil {
		t.Fatalf("second degrade: %v", err)
	}
	deg, ok = sp.GetDegraded(ctx, sessionID)
	if !ok {
		t.Fatal("the second degrade must be recorded")
	}
	if deg.OriginModel != "model-a" {
		t.Fatalf("origin model = %q, want model-a (the FIRST origin must survive the second degrade)", deg.OriginModel)
	}
	if deg.FallbackModel != "model-c" {
		t.Fatalf("fallback model = %q, want model-c (the current landing model must be refreshed)", deg.FallbackModel)
	}
}

// TestSessionPreferenceMarkDegraded_SurvivesPrefWrite —— 降级记忆与
// session_pref 是**两个独立的键** ⇒ 每次成功写 session_pref 不得把降级
// 记忆抹掉（否则「记住原模型」在第一个成功请求后就消失）。
func TestSessionPreferenceMarkDegraded_SurvivesPrefWrite(t *testing.T) {
	mr := miniredis.RunT(t)
	sp := NewSessionPreference(NewRedisClient(mr.Addr(), "", 0))
	ctx := context.Background()
	const sessionID = "sess-degrade-vs-pref"

	if err := sp.MarkDegraded(ctx, sessionID, "model-a", "model-b", "no_node"); err != nil {
		t.Fatalf("mark degraded: %v", err)
	}
	if err := sp.Set(ctx, sessionID, 42, "model-b"); err != nil {
		t.Fatalf("set pref: %v", err)
	}
	deg, ok := sp.GetDegraded(ctx, sessionID)
	if !ok {
		t.Fatal("the degrade record must survive a session_pref write")
	}
	if deg.OriginModel != "model-a" {
		t.Fatalf("origin model = %q, want model-a", deg.OriginModel)
	}
}

// TestSessionPreferenceDegradeTTL —— 降级记忆有自己的 TTL（2h），不与
// session_pref 的 TTL 混用。
func TestSessionPreferenceDegradeTTL(t *testing.T) {
	mr := miniredis.RunT(t)
	sp := NewSessionPreference(NewRedisClient(mr.Addr(), "", 0))
	ctx := context.Background()
	const sessionID = "sess-degrade-ttl"

	if err := sp.MarkDegraded(ctx, sessionID, "model-a", "model-b", "no_node"); err != nil {
		t.Fatalf("mark degraded: %v", err)
	}
	ttl := mr.TTL(sp.degradeKey(sessionID))
	if ttl != RouteDegradeTTL {
		t.Fatalf("degrade TTL = %s, want %s", ttl, RouteDegradeTTL)
	}
	if ttl != 2*time.Hour {
		t.Fatalf("degrade TTL = %s, want 2h", ttl)
	}
}
