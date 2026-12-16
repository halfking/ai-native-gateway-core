import { describe, expect, it } from 'vitest'
import { factoryServices } from './factoryServices'
import { gatewayTrace } from './gatewayTrace'
import type { ActionEvent } from '../composables/liveStreamStore'

describe('factory side channels', () => {
  it('keeps session evidence separate from audits and never exports IDs or raw bodies', () => {
    const trace = gatewayTrace({ gw_session_id: 'private-session' }, [
      { action: 'injection_scored', detail: { decision: 'block', payload: 'private-input' } },
      { action: 'sanitize_applied', detail: { mutations: '0' } },
    ])
    expect(trace.services?.associated).toBe(true)
    expect(trace.services?.audit).toBeUndefined()
    expect(trace.services?.sanitized).toBeFalsy()
    expect(JSON.stringify(trace)).not.toContain('private-')
    expect(trace.services).not.toHaveProperty('delivered')
  })

  it('shows an observed audit, actual redaction and Auto decision for the latest route sequence', () => {
    const t = gatewayTrace({}, [
      { action: 'approval_decided', seq: 1, detail: { decision: 'pass' } },
      { action: 'sanitize_applied', seq: 2, detail: { mutations: '3' } },
      { action: 'route_resolved', seq: 4, detail: { auto_task_type: 'stale' } },
      { action: 'route_resolved', seq: 4, auto_task_type: 'code', auto_confidence: '0.83' } as ActionEvent,
    ])
    expect(t.services).toMatchObject({ audit: 'pass', sanitized: true, task: 'code', confidence: .83 })
    expect(gatewayTrace({}, [{ action: 'approval_decided', detail: { decision: 'block' } }]).services?.audit).toBe('blocked')
  })

  it('does not treat a probe or a missing classification as a routing intent', () => {
    const probe = gatewayTrace({ is_probe: true, probe_origin: 'scheduled', probe_attempt: 2, task_type: 'probe_triggered' }, [])
    expect(probe.services?.probe).toEqual({ origin: 'scheduled', attempt: 2 })
    expect(probe.services?.task).toBeUndefined()
    expect(gatewayTrace({ is_auto_request: true, task_type: 'chat' }, []).services?.task).toBe('chat')
    expect(gatewayTrace({}, [{ action: 'route_resolved', detail: { auto_confidence: '13' } }]).services?.confidence).toBeUndefined()
  })

  it('uses the gateway decision before a generic upstream classification and clears recovered errors', () => {
    const denied = gatewayTrace({ status: 'rate_limited', failure_stage: 'upstream', error_kind: 'tenant_budget_exceeded' }, [])
    expect(denied.services).toMatchObject({ source: 'gateway', kind: 'tenant_budget_exceeded' })
    const upstream = gatewayTrace({}, [{ action: 'reply', detail: { status: 'failure', error_kind: 'upstream_timeout' } }])
    expect(upstream.services).toMatchObject({ source: 'upstream', kind: 'upstream_timeout' })
    expect(gatewayTrace({ status: 'rate_limited' }, []).services?.source).toBeUndefined()
    expect(gatewayTrace({ status: 'success', error_kind: 'upstream_timeout' }, []).services?.kind).toBeUndefined()
  })
})

it('does not link an unlocated gateway failure to the upstream machine', () => {
  const trace = gatewayTrace({ status: 'failure', failure_stage: 'gateway', error_kind: 'internal_panic' }, [])
  const stats = { sessionWrite: {}, sessionFile: {}, errorRecord: {}, probeTask: {} }
  const rows = factoryServices({ gatewayStats: stats as never }, trace, undefined, key => key)
  expect(rows.find(row => row.key === 'analysis')?.station).toBeUndefined()
})
