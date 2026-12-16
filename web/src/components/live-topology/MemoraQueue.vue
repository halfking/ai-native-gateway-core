<script setup lang="ts">
import { computed, onMounted, ref, shallowRef } from 'vue'
import { useI18n } from 'vue-i18n'
import { getMemoraStatus, type MemoraStatus } from '../../api/memora'
import { isSuperAdmin } from '../../store'

const { t } = useI18n()
const status = shallowRef<MemoraStatus>()
const loading = ref(false)
const rows = computed(() => {
  const sink = status.value?.enabled && status.value.sink
  if (!sink || loading.value) return []
  const { queue_len: count, queue_cap: capacity } = sink
  return [
    { label: t('liveTopology.service.queued'), value: count != null && capacity != null ? count + ' / ' + capacity : count },
    { label: t('liveTopology.service.enqueued'), value: sink.enqueued },
    { label: t('liveTopology.service.dropped'), value: sink.dropped },
    { label: t('liveTopology.service.errors'), value: sink.errored },
  ].filter(row => row.value != null)
})

async function refresh() {
  if (!isSuperAdmin() || loading.value) return
  loading.value = true
  try {
    status.value = await getMemoraStatus()
  } catch {
    status.value = undefined
  } finally {
    loading.value = false
  }
}
onMounted(refresh)
</script>

<template>
  <section v-if="isSuperAdmin()" data-memora-queue>
    <header>
      <strong>{{ t('liveTopology.service.instance') }}</strong>
      <button type="button" :disabled="loading" @click="refresh">{{ t('liveTopology.service.refresh') }}</button>
    </header>
    <div role="status">
      <template v-if="loading">{{ t('liveTopology.service.loading') }}</template>
      <template v-else-if="!status">{{ t('liveTopology.service.unavailable') }}</template>
      <template v-else-if="!status.enabled">{{ t('liveTopology.service.disabled') }}</template>
      <template v-else>
        {{ status.connected ? t('liveTopology.service.connected') : t('liveTopology.service.disconnected') }}
        <strong v-if="status.sink_paused || status.sink?.paused"> · {{ t('liveTopology.service.paused') }}</strong>
      </template>
    </div>
    <dl v-if="rows.length">
      <template v-for="row of rows" :key="row.label">
        <dt>{{ row.label }}</dt><dd>{{ row.value }}</dd>
      </template>
    </dl>
  </section>
</template>

<style scoped>
section { margin-block: var(--kx-space-3); padding-top: var(--kx-space-2); border-top: 1px solid var(--kx-border); }
header { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: var(--kx-space-2); }
button {
  font: inherit; color: var(--kx-primary); background: transparent; border: 1px solid var(--kx-border);
  padding-inline: var(--kx-space-2); min-height: 38px; border-radius: var(--kx-radius-sm); cursor: pointer;
}
button:disabled { color: var(--kx-muted); cursor: wait; }
button:hover, button:focus-visible { border-color: var(--kx-primary); }
dl { display: grid; grid-template-columns: 1fr auto; gap: var(--kx-space-2); margin-block: var(--kx-space-2); }
dt, [role=status] { color: var(--kx-muted); }
dd { margin: 0; text-align: end; font-variant-numeric: tabular-nums; }
@media (pointer: coarse) { button { min-height: 44px; } }
</style>
