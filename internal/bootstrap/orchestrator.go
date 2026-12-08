package bootstrap

import (
	"context"
	"fmt"
	"log"
	"time"
)

// rollbackCleanupBudget 是回滚时单个 Stage.Cleanup 的超时上限。
//
// ★ 为什么 Cleanup 不能直接复用 Run 的 ctx ★：★ Run 的 ctx 可能已被取消
//
//	或已超时（这恰恰是 Stage 失败最常见的成因之一）⇒ ★ 若把已取消的 ctx
//	传给 Cleanup，则 ServerStage.Cleanup 里的 srv.Shutdown(ctx) 会立即
//	返回 ctx.Err()、★ 一个在途请求都排不干 ★ ⇒ ★ 回滚等于没回滚 ★
//	⇒ 回滚用独立的、带超时的 context.Background()。
const rollbackCleanupBudget = 5 * time.Second

type Orchestrator struct {
	stages []Stage
}

func NewOrchestrator(stages ...Stage) *Orchestrator {
	return &Orchestrator{stages: stages}
}

func (o *Orchestrator) Run(ctx context.Context) error {
	// initialized 记录已成功初始化的 Stage ⇒ 失败时按相反顺序回滚。
	initialized := make([]Stage, 0, len(o.stages))

	for _, stage := range o.stages {
		log.Printf("Initializing: %s", stage.Name())
		if err := stage.Initialize(ctx); err != nil {
			// 回滚：已成功初始化的 Stage 按逆序 Cleanup（后初始化的先清理）。
			// ★ 为什么要回滚 ★：★ Stage 持有真实资源（DB 连接、Redis 连接、
			//   HTTP server、signal handler）⇒ ★ 若某个 Stage 初始化失败而
			//   前面的 Stage 不清理，则进程退出前这些资源会泄漏
			//   （★ HTTP 端口被占、DB 连接数虚高 ★）★。
			log.Printf("Stage %s failed, rolling back %d initialized stage(s)", stage.Name(), len(initialized))
			o.rollback(initialized)
			return fmt.Errorf("%s failed: %w", stage.Name(), err)
		}
		initialized = append(initialized, stage)
	}
	return nil
}

// rollback 按逆序清理已初始化的 Stage。
//
// ★ 单个 Cleanup 失败不阻断其余清理 ★：★ 清理是尽力而为的，★ 第一个失败
//
//	若导致后续全部跳过，则泄漏面反而更大 ★ ⇒ ★ 记录日志后继续 ★。
//
// ★ 单个 Cleanup 用独立超时 context ★：★ 见 rollbackCleanupBudget 的说明 ★。
func (o *Orchestrator) rollback(initialized []Stage) {
	for i := len(initialized) - 1; i >= 0; i-- {
		stage := initialized[i]
		log.Printf("Cleaning up: %s", stage.Name())
		cleanupCtx, cancel := context.WithTimeout(context.Background(), rollbackCleanupBudget)
		if err := stage.Cleanup(cleanupCtx); err != nil {
			log.Printf("Cleanup failed for %s: %v", stage.Name(), err)
			// 继续清理其余 Stage，即使本步失败
		}
		cancel()
	}
}
