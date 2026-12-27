<script setup lang="ts">
import { computed } from 'vue'
import type { CredentialSessionPingResponse } from '../api/credential-monitor'
import type { ProbeResult } from '../api/routing'
import { useI18n } from 'vue-i18n'
import { fmtTime } from '../utils/nodeDetailFormat'

type Routed = Pick<ProbeResult, 'success' | 'latency_ms' | 'outbound_model' | 'probe_status' | 'error_code' | 'error' | 'provider_name'>
const props = defineProps<{ result: CredentialSessionPingResponse | Routed }>()
const { t } = useI18n()
// Older gateways may echo arbitrary upstream text. Only render known classifications.
const details = computed(() => {
  const r = props.result
  const routed = 'success' in r
  const code = routed ? r.probe_status : r.http_status
  const ok = routed ? r.success : r.status === 'healthy'
  const error = code === 429 ? t('ops.overview.rateLimited')
    : code === 401 || code === 403 ? t('ops.overview.rejected')
    : code === 404 ? t('ops.overview.missingModel')
    : r.error_code === 'timeout' || (!routed && r.status === 'timeout') ? t('ops.overview.timedOut')
    : code && code >= 200 && code < 300 ? t('ops.overview.noOutput')
    : t('ops.overview.callFailed')
  return { code, ok, error, model: r.outbound_model || (routed ? undefined : r.model) }
})
</script>

<template>
  <output class="inference-result" aria-live="polite">
    <strong>{{ details.ok ? t('ops.overview.callSuccess') : details.error }}</strong>
    <span>{{ t('ops.overview.upstream') }} {{ details.model || '—' }}</span>
    <span>HTTP {{ details.code || '—' }}</span>
    <span>{{ result.latency_ms != null ? result.latency_ms + 'ms' : '—' }}</span>
    <span v-if="'provider_name' in result">{{ result.provider_name }}</span>
    <span v-if="'tested_at' in result">{{ fmtTime(result.tested_at) }}</span>
  </output>
</template>

<style scoped>
.inference-result { display: flex; flex-wrap: wrap; gap: .25rem .75rem; overflow-wrap: anywhere; font-variant-numeric: tabular-nums; }
</style>
