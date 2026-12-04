// Package main — panic_phase.go
//
// 停机期 panic 的**阶段可判读性**（2026-12-05）。
//
// ── 为什么需要 ────────────────────────────────────────────────────
//
// 生产实测（2026-12-05，两起独立事件）：
//
//	① 211 旧槽 a（docker 容器 llm-gateway-211-a，蓝绿切流停机时刻）：
//	   {"msg":"main: panic during startup",
//	    "panic":"runtime error: invalid memory address or nil pointer dereference",
//	    "stack":"... main.main.func2() cmd/gateway/main.go:436 ... main.main() cmd/gateway/main.go:9396"}
//	② 245 旧槽 8781（systemd 单元 llmgo-245-canary@8781，蓝绿切流停机时刻）：
//	   同一形态：nil 指针 panic，栈只到 main.main() 的收尾行。
//
// 两起都发生在**停机**路径（"gateway stopped" 已打印 ⇒ main 主体跑完 ⇒
// 进入 defer 回滚阶段 ⇒ 某个 defer 里解了 nil 指针），但日志一律标成
// "panic during startup" ⇒ 现场判成"启动失败"，排查方向完全跑偏。
//
// ── 这个文件做什么 ────────────────────────────────────────────────
//
// 提供一个**进程级阶段标记**：停机阶段开始后置位，panic 兜底据此把
// phase 打成 "shutdown" 而不是 "startup"。
//
// 置位点选在 signal.NotifyContext 之后**紧邻注册**的那个 defer：
// defer 是 LIFO ⇒ 该 defer 在 main 主体返回时**先于**更早注册的 defer
// 执行 ⇒ 能覆盖到绝大多数停机期 defer；且它只在真正走到停机阶段时
// 才会被登记（启动期 panic 发生在更早 ⇒ 标记仍是 false ⇒ phase=startup）。
package main

import "sync/atomic"

// gatewayShutdownPhase 是「已进入停机阶段」的进程级标记（0=启动期，1=停机期）。
var gatewayShutdownPhase atomic.Bool

// markShutdownPhase 置位停机阶段标记。由 main 在注册信号上下文后紧邻的
// defer 里调用。
func markShutdownPhase() {
	gatewayShutdownPhase.Store(true)
}

// panicPhase 返回 panic 发生时的阶段标签，供日志判读。
func panicPhase() string {
	if gatewayShutdownPhase.Load() {
		return "shutdown"
	}
	return "startup"
}
