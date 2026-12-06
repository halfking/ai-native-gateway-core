/**
 * hyper/degraded.ts — Hyper 降级上报点（P2-3，docs/UI规范/00 §5.2）。
 *
 * ## 要解决的问题
 *
 * index.ts 的装配纪律是「任一步失败都降级而不是抛错」——Hyper 是增强层，
 * 它挂掉不能让控制台打不开。但**降级是静默的**：壳挂掉后页面照常渲染成
 * 裸 Vue 应用，运维与开发都无迹可查（2026-11-25 审计轮 P2-3 登记）。
 *
 * ## 设计
 *
 * - `reportHyperDegraded(step, detail)` 是**唯一**上报点：每个降级分支
 *   调用它，走 utils/errorReporter 的既有通道（client-error 端点、
 *   速率限制、私有化部署零外部依赖），同时写入本地环形登记供诊断页查询。
 * - 登记是**有界**的（DEGRADED_LOG_MAX 条）：Hyper 降级不该变成新的
 *   内存泄漏面。
 * - `_resetDegradedLog()` 供登出与测试清空；`getDegradedLog()` 返回
 *   只读副本。
 */
import { reportError } from '../../../utils/errorReporter'

/** 降级步骤标识。与 index.ts 的装配顺序一一对应。 */
export type HyperDegradedStep =
  | 'capabilities' // 能力探测失败/超时/协议不匹配/origin 不受信
  | 'restore-navigation' // 恢复持久化历史失败
  | 'router-adapter' // 路由适配器装配失败
  | 'back-port' // 返回端口装配失败
  | 'escape-binding' // Esc 绑定失败

/** 单条降级登记。 */
export interface HyperDegradedEntry {
  step: HyperDegradedStep
  /** 人类可读的原因（不含敏感值：只记错误消息文本）。 */
  reason: string
  at: number
}

/** 环形登记上限。降级是罕见事件，正常会话一条都不会有。 */
export const DEGRADED_LOG_MAX = 20

let degradedLog: HyperDegradedEntry[] = []

/**
 * 上报一次 Hyper 降级。
 *
 * 幂等防御：同一 `(step, reason)` 在 30s 内只上报/登记一次 ——
 * HMR 与二次挂载不该把登记表刷满。
 */
export function reportHyperDegraded(step: HyperDegradedStep, err: unknown): void {
  const reason = err instanceof Error ? err.message : String(err ?? 'unknown')
  const now = Date.now()
  if (
    degradedLog.some(
      (e) => e.step === step && e.reason === reason && now - e.at < 30_000,
    )
  ) {
    return
  }
  degradedLog.push({ step, reason, at: now })
  if (degradedLog.length > DEGRADED_LOG_MAX) {
    degradedLog = degradedLog.slice(degradedLog.length - DEGRADED_LOG_MAX)
  }
  // 复用既有 client-error 通道。降级不是异常，用 warning 级别的消息前缀
  // 让后端日志可按 `hyper-degraded` 键过滤，而不触发 error 告警面。
  reportError(`[hyper-degraded] step=${step} reason=${reason}`, { hyperStep: step })
}

/** 只读降级登记（诊断用）。 */
export function getDegradedLog(): readonly HyperDegradedEntry[] {
  return degradedLog
}

/** 登出/换账号/测试时清空。 */
export function _resetDegradedLog(): void {
  degradedLog = []
}
