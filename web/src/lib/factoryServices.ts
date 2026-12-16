import type { StageProps } from './liveFlow'
import type { Cue } from './factoryPlayback'
import { GATEWAY_STATIONS, type GatewayStation, type GatewayTrace } from './gatewayTrace'
import { errorKindLabel, type Translate } from './liveStageTreeLabels'

export const serviceKeys = ['governance', 'intent', 'probe', 'analysis', 'memora'] as const
export type ServiceKey = typeof serviceKeys[number]

const attachment = { governance: 'security', intent: 'routing', probe: 'upstream', memora: 'access' } as const
export function serviceStation(key: ServiceKey, trace?: GatewayTrace): GatewayStation | undefined {
  if (key !== 'analysis') return attachment[key]
  return trace?.stopStation ?? (trace?.services?.source === 'upstream' ? 'upstream' : undefined)
}

export function branchLabel(key: ServiceKey, at: GatewayStation | undefined, t: Translate) {
  const station = at ? t(`liveTopology.flow.${at}`) : t('liveTopology.gateway.title')
  const module = t(`liveTopology.service.${key}`)
  return key === 'analysis' || key === 'memora' ? station + ' → ' + module : module + ' → ' + station
}

// A linked session can light the association, but it is not a delivery receipt.
export function servicePulse(key: ServiceKey, trace: GatewayTrace | undefined, at: GatewayStation | undefined,
  returning: boolean, stopped: boolean): 'flow' | 'linked' | undefined {
  if (!trace || !at || at !== serviceStation(key, trace)) return
  const s = trace.services
  if (key === 'analysis') {
    if ((stopped || (returning && !trace.stopped)) && (trace.status === 'failure' || trace.status === 'rate_limited')) return 'flow'
    return
  }
  if (returning) return
  if (key === 'governance' && (s?.audit || s?.sanitized)) return 'flow'
  if (stopped) return
  if (key === 'intent' && s?.task) return 'flow'
  if (key === 'probe' && s?.probe) return 'flow'
  if (key === 'memora' && s?.associated) return 'linked'
}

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
  const active = (key: ServiceKey) => !!cue && !!servicePulse(key, trace, at, cue.returning, cue.stopped)
  const audit = s?.audit === 'pending' ? t('liveStageTree.decision.need_approval')
    : s?.audit === 'pass' ? t('liveStageTree.decision.pass') : s?.audit === 'blocked' ? t('liveTopology.service.blocked') : undefined
  const governance = [audit, s?.sanitized && t('liveTopology.service.sanitized')].filter(Boolean).join(' · ')
  const probe = s?.probe
  const origin = probe?.origin === 'gateway' ? t('liveTopology.service.viaGateway')
    : probe?.origin === 'direct' ? t('liveTopology.service.direct')
      : probe?.origin === 'scheduled' ? t('liveTopology.service.scheduled') : undefined
  const failure = trace?.status === 'failure' || trace?.status === 'rate_limited'
  return [
    { key: 'governance', station: serviceStation('governance', trace), metric: 'linked', count: stats.sessionWrite.count,
      reading: governance, active: active('governance') },
    { key: 'intent', station: serviceStation('intent', trace), metric: 'auto', count: selection?.auto,
      reading: s?.task, active: active('intent') },
    { key: 'probe', station: serviceStation('probe', trace), metric: 'probes', count: showProbe ? stats.probeTask.count : undefined,
      reading: !showProbe ? t('liveTopology.service.hidden') : origin,
      active: !!showProbe && active('probe') },
    { key: 'analysis', station: serviceStation('analysis', trace), metric: 'failures', count: stats.errorRecord.count,
      reading: s?.kind ? errorKindLabel(t, s.kind) : failure && s?.source ? t(`liveTopology.service.${s.source}`) : undefined,
      active: active('analysis') },
    { key: 'memora', station: serviceStation('memora', trace), metric: 'linked', count: stats.sessionFile.count,
      reading: s?.associated ? t('liveTopology.service.associated') : undefined, active: active('memora') },
  ]
}
