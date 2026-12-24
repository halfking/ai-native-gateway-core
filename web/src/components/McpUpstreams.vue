<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { isSuperAdmin } from '../store'
import { upstreamApi, upstreamBindings, type McpUpstream, type UpstreamKind } from '../api/mcp'
import McpResourceDialog from './McpResourceDialog.vue'

const emit = defineEmits<{ changed: [] }>()
const { t } = useI18n()
const kinds: UpstreamKind[] = ['providers', 'connections', 'credentials']
const kind = ref<UpstreamKind>('providers')
const tenant = ref('')
const requestedTenant = ref('')
const search = ref('')
const busy = ref(false)
const error = ref(false)
const saved = ref(false)
const records = ref<Record<UpstreamKind, McpUpstream[]>>({ providers: [], connections: [], credentials: [] })
const editor = ref<InstanceType<typeof McpResourceDialog>>()
const entries = computed(() => records.value[kind.value].filter(row =>
  label(row).toLowerCase().includes(search.value.trim().toLowerCase())))
const providers = computed(() => records.value.providers.filter(p => p.managed))
const credentials = computed(() => records.value.credentials.filter(k => k.managed))
const needsProvider = computed(() => kind.value === 'connections' && !providers.value.length)

function label(row: McpUpstream) {
  return row.name || records.value.connections.find(c => c.id === row.connection_id)?.name || row.id
}
async function refresh(afterSave = false) {
  if (!isSuperAdmin() || busy.value) return
  busy.value = true
  saved.value = afterSave
  error.value = false
  try {
    const [providers, connections, credentials] = await Promise.all(kinds.map(k => upstreamApi(k, tenant.value).list()))
    records.value = { providers, connections, credentials }
  } catch {
    error.value = true
    records.value = { providers: [], connections: [], credentials: [] }
  } finally {
    busy.value = false
  }
}
function switchTenant() {
  if (busy.value) return
  tenant.value = requestedTenant.value.trim()
  search.value = ''
  void refresh()
}
function changed() {
  search.value = ''
  emit('changed')
  void refresh(true)
}
onMounted(() => refresh())
defineExpose({ refresh })
</script>

<template>
  <p v-if="!isSuperAdmin()" role="alert">{{ t('mcpGateway.upstream.forbidden') }}</p>
  <section v-else class="inventory card" :aria-busy="busy">
    <header>
      <div class="switches">
        <button v-for="k in kinds" :key="k" :data-kind="k" :aria-pressed="kind === k"
          @click="kind = k; search = ''; saved = false">
          {{ t(`mcpGateway.upstream.${k}`) }} <span>{{ records[k].length }}</span>
        </button>
      </div>
      <form class="tenant" @submit.prevent="switchTenant">
        <label>{{ t('mcpGateway.upstream.tenant') }}
          <input v-model="requestedTenant" :disabled="busy" :placeholder="records[kind][0]?.tenant_id || 'default'" />
        </label>
        <button class="btn btn-ghost btn-sm" :disabled="busy">{{ t('mcpGateway.upstream.refresh') }}</button>
      </form>
    </header>
    <div class="toolbar">
      <input v-model="search" type="search" :placeholder="t('mcpGateway.upstream.search')" :aria-label="t('mcpGateway.upstream.search')" />
      <span v-if="saved" role="status">{{ t('mcpGateway.upstream.saved') }}</span>
      <button class="btn btn-primary" :disabled="busy || error || needsProvider || tenant !== requestedTenant.trim()"
        @click="editor?.open('create')">+ {{ t('mcpGateway.upstream.create') }}</button>
    </div>
    <p v-if="error" role="alert">{{ t('mcpGateway.errors.loadFailed') }}</p>
    <p v-else-if="busy">{{ t('common.feedback.loading') }}</p>
    <p v-else-if="tenant !== requestedTenant.trim()">{{ t('mcpGateway.upstream.tenant') }} · {{ t('mcpGateway.upstream.refresh') }}</p>
    <template v-else>
      <p v-if="needsProvider">{{ t('mcpGateway.upstream.needProvider') }}</p>
      <p v-if="!entries.length">{{ t(search ? 'mcpGateway.upstream.noMatch' : 'mcpGateway.upstream.empty') }}</p>
      <article v-for="row in entries" :key="row.id" :data-id="row.id">
        <div>
          <strong>{{ label(row) }}</strong>
          <small>{{ row.tenant_id }} · {{ t(row.managed ? 'mcpGateway.upstream.managed' : 'mcpGateway.upstream.legacy') }}</small>
        </div>
        <div v-if="kind === 'connections'">
          {{ records.providers.find(p => p.id === row.provider_id)?.name }} ·
          {{ row.credential_id ? records.credentials.find(k => k.id === row.credential_id)?.name || row.name : t('mcpGateway.upstream.none') }}
          <small>{{ row.endpoint }} · {{ t(row.enabled ? 'common.status.enabled' : 'common.status.disabled') }}</small>
        </div>
        <div v-else>
          {{ row.auth_mode || row.description }}
          <small>{{ t('mcpGateway.upstream.bindings') }} · {{ upstreamBindings(row, records.connections) || '—' }}</small>
        </div>
        <div class="actions">
          <button class="btn btn-ghost btn-sm" @click="editor?.open('detail', row)">{{ t('mcpGateway.upstream.detail') }}</button>
          <template v-if="row.managed">
            <button class="btn btn-ghost btn-sm" data-action="edit" @click="editor?.open('edit', row)">{{ t('mcpGateway.upstream.edit') }}</button>
            <button v-if="row.credential_id" class="btn btn-ghost btn-sm" @click="editor?.open('unbind', row)">{{ t('mcpGateway.upstream.unbind') }}</button>
            <button v-if="row.auth_mode && row.auth_mode !== 'llm_gateway'" class="btn btn-ghost btn-sm" data-action="rotate"
              @click="editor?.open('rotate', row)">{{ t('mcpGateway.upstream.rotate') }}</button>
            <button class="btn btn-danger btn-sm" @click="editor?.open('remove', row)">{{ t('mcpGateway.upstream.remove') }}</button>
          </template>
        </div>
      </article>
      <small v-if="entries.some(r => !r.managed)">{{ t('mcpGateway.upstream.legacyHint') }}</small>
    </template>
    <McpResourceDialog ref="editor" :kind="kind" :tenant="tenant" :providers="providers" :credentials="credentials"
      :connections="records.connections" @changed="changed" />
  </section>
</template>

<style scoped>
.inventory { display: grid; gap: 16px; padding: 20px; min-width: 0; grid-template-columns: minmax(0,1fr); }
header,.toolbar,.actions,.switches,.tenant,.tenant label { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
header,.toolbar { justify-content: space-between; }
.switches { background: var(--surface); padding: 4px; border: 1px solid var(--border); border-radius: 10px; }
.switches button { border: 0; border-radius: 7px; background: transparent; color: var(--text-secondary); cursor:pointer; padding: 8px 12px; }
.switches [aria-pressed=true] { background: var(--accent); color: white; }
.switches span { margin-inline-start: 6px; font-variant-numeric: tabular-nums; }
input { padding: 8px 10px; border: 1px solid var(--border); background: var(--surface); color: inherit; border-radius: 7px; max-width: 100%; }
.toolbar input { width:min(320px, 100%); }
.tenant input { width: 140px; }
article { display:grid; align-items:center; gap:12px; grid-template-columns:minmax(0,1fr) minmax(0,1.35fr) auto; border-top:1px solid var(--border); padding-top:16px; overflow-wrap:anywhere; }
small { display:block; color:var(--text-secondary); margin-top:4px; }
[role=alert] { color:var(--danger); }
[role=status] { color:var(--success); }
@media (max-width: 1024px) { article { grid-template-columns: minmax(0,1fr); } }
</style>
