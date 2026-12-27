<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { GATEWAY_STATIONS, type GatewayTrace } from '../../lib/gatewayTrace'
import { GATEWAY_CORE_ID } from '../../types/liveTopology'

defineProps<{ trace?: GatewayTrace }>()
const emit = defineEmits<{ inspect: [id: string] }>()
const { t } = useI18n()
</script>

<template>
  <section class="process">
    <header>
      <strong>{{ t('liveTopology.gateway.title') }} · {{ t('liveTopology.flow.schematic') }}</strong>
      <button type="button" @click="emit('inspect', GATEWAY_CORE_ID)">{{ t('liveTopology.flow.inspectGateway') }} ›</button>
    </header>
    <div class="steps">
      <button v-for="(station, i) in GATEWAY_STATIONS" :key="station" type="button"
        :class="{ observed: trace?.steps.some(s => s.station === station) }" @click="emit('inspect', 'station:' + i)">
        <b>0{{ i + 1 }}</b> <strong>{{ t(`liveTopology.flow.${station}`) }}</strong>
        <span>{{ t(station === 'security' && trace?.localBypass ? 'liveTopology.flow.localBypass' : `liveTopology.flow.${station}Info`) }}</span>
      </button>
    </div>
  </section>
</template>

<style scoped>
.process { border-top: 1px solid var(--kx-flow-edge); padding: 4px 12px 12px; }
header { display: flex; align-items: center; justify-content: space-between; }
.steps { display: grid; gap: 8px; grid-template-columns: repeat(auto-fit, minmax(min(100%, 144px), 1fr)); }
button { cursor: pointer; min-height: 36px; border: 0; background: none; color: var(--kx-flow-outbound); font: inherit; }
.steps button { padding: 10px; text-align: start; border-radius: 8px; background: var(--kx-flow-control); }
button:focus-visible, button:hover { color: var(--kx-flow-selected); }
b { font: bold 11px monospace; }
strong { color: var(--kx-flow-text); }
span { color: var(--kx-flow-muted); font-size: 11px; line-height: 1.5; display: block; margin-top: 4px; }
.observed { box-shadow: inset 0 2px var(--kx-flow-inbound); }
@media (max-width: 768px) {
  .process { padding-inline: 6px; }
  .steps { grid-template-columns: repeat(2, 1fr); }
  .steps button { padding: 6px; }
}
</style>
