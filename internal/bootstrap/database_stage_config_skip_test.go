package bootstrap

import (
	"context"
	"testing"
)

// TestDatabaseStage_NilConfigIsSkippedNotFatal 钉住「config 为 nil ⇒ 跳过，
// 而不是恒失败」。
//
// ★★ 这是 2026-12-09 12h 审计轮 F5 的回归钉测 ★★
//
// ★ 缺陷原文（★ 上游 e7c7ea5dc5 引入 ★）：★ 把 DatabaseStage 的
// ★ 「cfg == nil ⇒ Warn ＋ 跳过」改成「cfg == nil ⇒ 返回 error」★★
// ★ 而【★ ConfigStage.Initialize 是占位符、★ 从不给 Config 赋值 ★】
// ★ ⇒ ★ cfg **恒为 nil** ★ ⇒ ★ 该分支【★ 恒真 ★】★★
// ★ ⇒ ★ 开启 LLM_GATEWAY_USE_BOOTSTRAP 时，★ Stage 2 必然失败 ★★
// ★ ⇒ ★ 进程起不来 ★★。
//
// ★ 判据来源：★ 其余 4 个 Stage（Routing／Server／Workers）★ 对
// ★ 「config 为 nil」的口径**一致**＝「Warn ＋ 跳过」★★
// ★ ⇒ ★ DatabaseStage 单方面硬失败＝与兄弟 Stage 不自洽 ★。
func TestDatabaseStage_NilConfigIsSkippedNotFatal(t *testing.T) {
	// ★ 复刻 main.go 的真实接线形态：★ NewDatabaseStage(configStage.Result())
	// ★ 而 ConfigStage.Initialize 是空实现 ⇒ ★ Result().Config 恒为 nil ★。
	configStage := NewConfigStage()
	if err := configStage.Initialize(context.Background()); err != nil {
		t.Fatalf("ConfigStage.Initialize: %v", err)
	}
	if configStage.Result().Config != nil {
		t.Fatal("precondition changed: ConfigStage now populates Config; this test needs revisiting")
	}

	stage := NewDatabaseStage(configStage.Result())
	if err := stage.Initialize(context.Background()); err != nil {
		t.Fatalf("DatabaseStage.Initialize must SKIP (not fail) when config is not loaded; got error: %v", err)
	}
}

// TestDatabaseStage_NilConfigResultIsFatal 钉住「configResult 本身为 nil ⇒
// 硬失败」★ —— 那是**真正的编程错误** ★（★ 与「cfg 为 nil」不是一回事 ★）。
func TestDatabaseStage_NilConfigResultIsFatal(t *testing.T) {
	stage := NewDatabaseStage(nil)
	err := stage.Initialize(context.Background())
	if err == nil {
		t.Fatal("expected a hard error when configResult itself is nil (a genuine programming error)")
	}
}

// TestOrchestrator_Run_AllStagesSkipWhenConfigNotLoaded 端到端钉住
// 「开启灰度 flag 时启动**不会**必然失败」。
//
// ★ 复刻 main.go 的 6-Stage 接线：★ ConfigStage（占位符）→ Database →
// Workers → Routing → Server → Shutdown ★。
func TestOrchestrator_Run_AllStagesSkipWhenConfigNotLoaded(t *testing.T) {
	configStage := NewConfigStage()
	dbStage := NewDatabaseStage(configStage.Result())
	workersStage := NewWorkersStage(configStage.Result(), dbStage)
	routingStage := NewRoutingStage(configStage.Result(), dbStage, workersStage)
	serverStage := NewServerStage(configStage.Result(), routingStage)
	shutdownStage := NewShutdownStage(configStage.Result(), dbStage, serverStage)

	orchestrator := NewOrchestrator(
		configStage,
		dbStage,
		workersStage,
		routingStage,
		serverStage,
		shutdownStage,
	)

	if err := orchestrator.Run(context.Background()); err != nil {
		t.Fatalf("the staged bootstrap must not fail while ConfigStage is still a placeholder: %v", err)
	}
}
