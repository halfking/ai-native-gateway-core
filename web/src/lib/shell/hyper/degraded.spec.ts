/**
 * hyper/degraded.spec.ts — P2-3 降级上报点测试。
 *
 * 三条判据：
 * 1. 上报进环形登记（step + reason + at），30s 内同键去重；
 * 2. 环形有界：超过 DEGRADED_LOG_MAX 丢最旧；
 * 3. 走 errorReporter 通道（mock reportError 断言被调用且带 step）。
 */
import { describe, it, expect, vi, beforeEach } from 'vitest'
import {
  reportHyperDegraded,
  getDegradedLog,
  _resetDegradedLog,
  DEGRADED_LOG_MAX,
} from './degraded'

vi.mock('../../../utils/errorReporter', () => ({
  reportError: vi.fn(),
}))

import { reportError } from '../../../utils/errorReporter'

describe('hyper degraded reporting (P2-3)', () => {
  beforeEach(() => {
    _resetDegradedLog()
    vi.clearAllMocks()
  })

  it('records a degraded entry with step and reason, and forwards to the error reporter', () => {
    reportHyperDegraded('capabilities', new Error('handshake timeout'))

    const log = getDegradedLog()
    expect(log).toHaveLength(1)
    expect(log[0].step).toBe('capabilities')
    expect(log[0].reason).toBe('handshake timeout')

    expect(reportError).toHaveBeenCalledTimes(1)
    expect(reportError).toHaveBeenCalledWith(
      '[hyper-degraded] step=capabilities reason=handshake timeout',
      { hyperStep: 'capabilities' },
    )
  })

  it('dedupes the same (step, reason) inside 30s', () => {
    reportHyperDegraded('back-port', new Error('nav failed'))
    reportHyperDegraded('back-port', new Error('nav failed'))
    expect(getDegradedLog()).toHaveLength(1)
    expect(reportError).toHaveBeenCalledTimes(1)
  })

  it('keeps different steps and reasons separate', () => {
    reportHyperDegraded('back-port', new Error('nav failed'))
    reportHyperDegraded('back-port', new Error('replace failed'))
    reportHyperDegraded('escape-binding', new Error('nav failed'))
    expect(getDegradedLog()).toHaveLength(3)
  })

  it('is bounded by DEGRADED_LOG_MAX, dropping the oldest', () => {
    for (let i = 0; i < DEGRADED_LOG_MAX + 5; i++) {
      reportHyperDegraded('router-adapter', new Error(`err-${i}`))
    }
    const log = getDegradedLog()
    expect(log).toHaveLength(DEGRADED_LOG_MAX)
    expect(log[0].reason).toBe(`err-${5}`)
    expect(log[log.length - 1].reason).toBe(`err-${DEGRADED_LOG_MAX + 4}`)
  })

  it('stringifies non-Error causes instead of "[object Object]"', () => {
    reportHyperDegraded('restore-navigation', 'string failure')
    expect(getDegradedLog()[0].reason).toBe('string failure')
    reportHyperDegraded('restore-navigation', undefined)
    expect(getDegradedLog()[1].reason).toBe('unknown')
  })
})
