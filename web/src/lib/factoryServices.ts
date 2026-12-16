import type { StageProps } from './liveFlow'
import type { Cue } from './factoryPlayback'
import { GATEWAY_STATIONS, type GatewayStation, type GatewayTrace } from './gatewayTrace'
import { errorKindLabel, type Translate } from './liveStageTreeLabels'

export type ServiceKey = 'governance' | 'intent' | 'probe' | 'analysis' | 'memora'
export interface Service {
  key: ServiceKey
  station?: GatewayStation
  metric: string
  count?: number
  reading?: string
  active: boolean
}

// These branches tap the production line. They do not insert invented steps,
// timings or extra upstream calls into the request's actual itinerary.
export function factoryServices(
  stage: Pick<StageProps, 'gatewayStats' | 'selection' | 'showProbe'>,
  trace: GatewayTrace | undefined, cue: Cue | undefined, t: Translate,
): Service[] {
  const { gatewayStats: stats, selection, showProbe } = stage
  const s = trace?.services
  const at = cue && GATEWAY_STATIONS[cue.station]
  const outbound = cue && !cue.returning && !cue.stopped
  const audit = s?.audit === 'pending' ? t('liveStageTree.decision.need_approval')
    : s?.audit === 'pass' ? t('liveStageTree.decision.pass') : s?.audit === 'blocked' ? t('liveTopology.service.blocked') : undefined
  const governance = [audit, s?.sanitized && t('liveTopology.service.sanitized')].filter(Boolean).join(' · ')
  const probe = s?.probe
  const origin = probe?.origin === 'gateway' ? t('liveTopology.service.viaGateway')
    : probe?.origin === 'direct' ? t('liveTopology.service.direct')
      : probe?.origin === 'scheduled' ? t('liveTopology.service.scheduled') : undefined
  const failure = trace?.status === 'failure' || trace?.status === 'rate_limited'
  const errorStation = trace?.stopStation ?? (s?.source === 'upstream' ? 'upstream' : undefined)
  return [
    { key: 'governance', station: 'security', metric: 'linked', count: stats.sessionWrite.count,
      reading: governance, active: !!governance && at === 'security' && !!outbound },
    { key: 'intent', station: 'routing', metric: 'auto', count: selection?.auto,
      reading: s?.task, active: !!s?.task && at === 'routing' && !!outbound },
    { key: 'probe', station: 'upstream', metric: 'probes', count: showProbe ? stats.probeTask.count : undefined,
      reading: !showProbe ? t('liveTopology.service.hidden') : origin,
      active: !!showProbe && !!probe && at === 'upstream' },
    { key: 'analysis', station: errorStation, metric: 'failures', count: stats.errorRecord.count,
      reading: s?.kind ? errorKindLabel(t, s.kind) : failure && s?.source ? t(`liveTopology.service.${s.source}`) : undefined,
      active: failure && !!errorStation && at === errorStation && !!(cue?.stopped || cue?.returning) },
    { key: 'memora', station: 'access', metric: 'linked', count: stats.sessionFile.count,
      reading: s?.associated ? t('liveTopology.service.associated') : undefined, active: false },
  ]
}
