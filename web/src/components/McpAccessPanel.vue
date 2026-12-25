<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { getMcpAccess, setMcpAccess } from '../api/scopeReports'
import type { AccessChange, KeyMode, McpAccess, Subject } from '../api/scopeReports'
import { confirmDialog } from '../composables/useConfirmDialog'
import { surfaceError } from '../i18n/errorSurface'

const props = defineProps<{ subject: Subject }>()
const { t } = useI18n()
const data = ref<McpAccess>()
const busy = ref(false)
const error = ref('')
const message = ref('')
const allBlocked = computed(() => data.value?.services.some(s => s.name === '*' && s.blocked))
const modes: KeyMode[] = ['off', 'read', 'execute']
let generation = 0
function display(name: string) {
  return name === '*' ? t('scope.allServices') : name === '@local' ? t('scope.localTools') : name
}
async function load() {
  const current = ++generation
  data.value = undefined
  busy.value = true
  error.value = message.value = ''
  try {
    const result = await getMcpAccess(props.subject)
    if (current === generation) data.value = result
  } catch (e) {
    if (current === generation) error.value = surfaceError(e, { key: 'quotaUsage.loadFailed' })
  } finally {
    if (current === generation) busy.value = false
  }
}
watch(() => JSON.stringify(props.subject), load, { immediate: true })
onUnmounted(() => generation++)

async function change(payload: AccessChange, label: string) {
  if (!data.value?.can_manage || busy.value || ('key_id' in payload && !data.value.can_grant)) return
  const current = generation
  busy.value = true
  error.value = message.value = ''
  try {
    if (!await confirmDialog(label) || current !== generation) return
    const result = await setMcpAccess(props.subject, payload)
    if (current !== generation) return
    data.value = result
    message.value = t('quotaUsage.saved')
  } catch (e) {
    if (current === generation) error.value = surfaceError(e, { key: 'quotaUsage.saveFailed' })
  } finally {
    if (current === generation) busy.value = false
  }
}

function setKey(key: McpAccess['keys'][number], event: Event) {
  const select = event.target as HTMLSelectElement
  const mode = select.value as KeyMode
  select.value = key.mode
  void change({ key_id: key.id, mode }, t('scope.grantConfirm', { id: key.id, mode: t(`scope.${mode}`) }))
}
</script>

<template>
  <section class="mcp-access" data-testid="mcp-access" :aria-busy="busy">
    <h3>{{ t('scope.mcpAccess') }}</h3>
    <p class="hint">{{ t('scope.mcpHint') }}</p>
    <p v-if="error" role="alert">
      {{ error }} <button class="btn btn-ghost btn-sm" :disabled="busy" @click="load">{{ t('sessionAnalytics.action.refresh') }}</button>
    </p>
    <p v-if="message" role="status">{{ message }}</p>
    <p v-if="!data && busy">{{ t('common.loading') }}</p>
    <template v-if="data">
      <div v-for="item in data.services" :key="item.name" class="access-row">
        <strong>{{ display(item.name) }}</strong>
        <span :class="{ blocked: item.inherited || item.blocked || allBlocked }">
          {{ item.inherited ? t('scope.inherited') : item.blocked || allBlocked ? t('scope.blocked') : t('scope.permitted') }}
        </span>
        <button
          v-if="data.can_manage" type="button" class="btn btn-ghost btn-sm"
          :disabled="busy || (!item.blocked && (item.inherited || (item.name !== '*' && allBlocked)))"
          :data-testid="`mcp-service-${item.name}`"
          @click="change({ service: item.name, blocked: !item.blocked }, t(item.blocked ? 'scope.restoreConfirm' : 'scope.blockConfirm', { name: display(item.name) }))"
        >{{ item.blocked ? t('scope.unblock') : t('scope.block') }}</button>
      </div>
      <template v-if="data.can_grant">
        <h3>{{ t('scope.keyAccess') }}</h3>
        <p class="hint">{{ t('scope.keyHint') }}</p>
        <p v-if="!data.keys.length">{{ t('scope.noKeys') }}</p>
        <label v-for="key in data.keys" :key="key.id" class="access-row">
          <strong>{{ key.label }} · #{{ key.id }}</strong>
          <select :value="key.mode" :disabled="busy" :data-testid="`mcp-key-${key.id}`" @change="setKey(key, $event)">
            <option v-for="mode in modes" :key="mode" :value="mode">{{ t(`scope.${mode}`) }}</option>
          </select>
        </label>
      </template>
    </template>
  </section>
</template>

<style scoped>
.mcp-access { border: 1px solid var(--border); border-radius: 10px; padding: 18px; }
h3 { font-size: 16px; margin: 22px 0 6px; }
h3:first-child { margin-top: 0; }
.hint { color: var(--muted); font-size: 13px; margin: 0 0 12px; }
.access-row { border-top: 1px solid var(--border); padding: 10px 0; display: flex; gap: 12px; align-items: center; flex-wrap: wrap; }
.access-row strong { flex: 0 1 13rem; overflow-wrap: anywhere; }
.access-row span, [role=status] { color: var(--success); font-size: 13px; }
.access-row .blocked, [role=alert] { color: var(--danger); }
select { width: auto; min-width: 0; max-width: 100%; border: 1px solid var(--border); border-radius: 6px; color: var(--text); background: var(--bg); padding: 7px 10px; }
</style>
