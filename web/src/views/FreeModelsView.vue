<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import PageHeader from '../components/ui/PageHeader.vue'
import { isSuperAdmin } from '../store'
import {
  getFreeRoutingMode, getRegisteredFreeModels, setFreeRoutingMode, testRegisteredFreeModel,
  type FreeRoutingMode, type FreeRoutingSettings, type RegisteredFreeModel,
} from '../api/free-pool'

const { t } = useI18n()
const modes = computed<Record<FreeRoutingMode, string>>(() => ({
  standard: t('freePool.registeredModels.standard'),
  latency: t('freePool.registeredModels.latency'),
  quota: t('freePool.registeredModels.quota'),
  'round-robin': t('freePool.registeredModels.roundRobin'),
}))
const models = ref<RegisteredFreeModel[]>([])
const settings = ref<FreeRoutingSettings>()
const selected = ref<FreeRoutingMode>('standard')
const loading = ref(false)
const saving = ref(false)
const loadFailed = ref(false)
const saveStatus = ref<'success' | 'failed'>()

const testing = ref('')
const results = ref(new Map<string, string>())
const rowKey = (m: RegisteredFreeModel) => JSON.stringify([m.provider_code, m.model_id])

async function runTest(model: RegisteredFreeModel) {
  if (!isSuperAdmin() || testing.value || loading.value) return
  const key = rowKey(model)
  testing.value = key
  results.value.delete(key)
  try {
    const { ok, status, latency_ms, unsupported } = await testRegisteredFreeModel(model)
    if (unsupported) {
      results.value.set(key, t('freePool.registeredModels.unsupported'))
      return
    }
    const label = ok ? t('common.status.success') : t('common.status.failed')
    results.value.set(key, [label, status && `HTTP ${status}`, `${latency_ms} ms`].filter(Boolean).join(' · '))
  } catch {
    results.value.set(key, t('common.status.failed'))
  } finally {
    testing.value = ''
  }
}

async function load() {
  results.value.clear()
  loading.value = true
  saveStatus.value = undefined
  const [routing, catalog] = await Promise.allSettled([getFreeRoutingMode(), getRegisteredFreeModels()])
  settings.value = routing.status === 'fulfilled' ? routing.value : undefined
  if (settings.value) selected.value = settings.value.mode
  models.value = catalog.status === 'fulfilled' ? [...(catalog.value.models ?? [])].sort((a, b) =>
    a.model_id.localeCompare(b.model_id) || a.provider_code.localeCompare(b.provider_code)) : []
  loadFailed.value = catalog.status === 'rejected'
  loading.value = false
}

async function save() {
  if (!isSuperAdmin() || !settings.value || saving.value || loading.value || selected.value === settings.value.mode) return
  saving.value = true
  saveStatus.value = undefined
  try {
    settings.value = await setFreeRoutingMode(selected.value)
    saveStatus.value = 'success'
  } catch {
    saveStatus.value = 'failed'
  } finally {
    selected.value = settings.value.mode
    saving.value = false
  }
}
onMounted(load)
</script>

<template>
  <main>
    <PageHeader :title="t('nav.item.freellm')" />
    <section class="card actions model-toolbar">
      <RouterLink v-if="isSuperAdmin()" class="btn btn-primary" to="/free-pool">{{ t('freePool.registeredModels.manage') }}</RouterLink>
      <button class="btn" :disabled="loading || saving || !!testing" @click="load">{{ t('common.button.refresh') }}</button>
      <a class="btn btn-ghost" href="/api/auth/app-entry?app=freellmapi" target="_blank" rel="noopener noreferrer">{{ t('freePool.registeredModels.legacy') }} ↗</a>
      <p v-if="loading" role="status">{{ t('common.loading') }}</p>
      <form v-else-if="settings" class="actions" @submit.prevent="save">
        <label for="routing">{{ t('freePool.registeredModels.global') }}</label>
        <template v-if="isSuperAdmin()">
          <select id="routing" v-model="selected" :disabled="saving" @change="saveStatus = undefined">
            <option v-for="(name, mode) in modes" :key="mode" :value="mode">{{ name }}</option>
          </select>
          <button class="btn btn-primary" :disabled="saving || selected === settings.mode">{{ t('common.button.save') }}</button>
          <span v-if="saveStatus" role="status">{{ saveStatus === 'success' ? t('common.status.success') : t('common.feedback.saveFailed') }}</span>
        </template>
        <strong v-else>{{ modes[settings.mode] }}</strong>
        <code v-if="!settings.enabled">OMNIFREE_ENABLED=false · {{ t('common.status.disabled') }}</code>
      </form>
      <p v-else role="alert">{{ t('freePool.registeredModels.global') }} · {{ t('common.feedback.loadFailed') }}</p>
    </section>
    <template v-if="!loading">
      <section class="card">
        <p v-if="loadFailed" role="alert">{{ t('common.feedback.loadFailed') }}</p>
        <p v-else-if="!models.length">{{ t('freePool.registeredModels.empty') }}</p>
        <table v-else>
          <caption>
            {{ t('freePool.tab.models', { n: models.length }) }}
            <small v-if="isSuperAdmin()">{{ t('freePool.registeredModels.testHint') }}</small>
          </caption>
          <thead><tr>
            <th>{{ t('common.terms.model') }}</th><th>{{ t('common.terms.provider') }}</th>
            <th>{{ t('common.terms.type') }}</th><th>{{ t('freePool.registeredModels.terms') }}</th><th>{{ t('freePool.registeredModels.training') }}</th>
            <th v-if="isSuperAdmin()">{{ t('common.actions') }}</th>
          </tr></thead>
          <tbody><tr v-for="m in models" :key="rowKey(m)">
            <td><code>{{ m.model_id }}</code></td><td>{{ m.provider_code }}</td>
            <td>{{ m.free_type && m.free_type !== 'unknown' ? m.free_type : t('common.status.unknown') }}</td><td>{{ m.tos_verdict || t('common.status.unknown') }}</td>
            <td>{{ m.trains_on_prompts == null ? t('common.status.unknown') : m.trains_on_prompts ? t('common.button.yes') : t('common.button.no') }}</td>
            <td v-if="isSuperAdmin()">
              <button class="btn" type="button" :disabled="!!testing" :aria-label="[t('freePool.registeredModels.test'), m.provider_code, m.model_id].join(' ')" @click="runTest(m)">
                {{ testing === rowKey(m) ? t('common.loading') : t('freePool.registeredModels.test') }}
              </button>
              <span role="status">{{ results.get(rowKey(m)) }}</span>
            </td>
          </tr></tbody>
        </table>
      </section>
    </template>
  </main>
</template>

<style scoped>
.actions { display: flex; flex-wrap: wrap; align-items: center; gap: 12px; }
form.actions { min-width: 0; }
form code { overflow-wrap: anywhere; }
caption small, td span { display: block; color: var(--muted); font-weight: normal; margin-top: 4px; }
td .btn { white-space: nowrap; }
.card { margin-top: 16px; padding: 16px; overflow-x: auto; }
select { padding: 7px 12px; font: inherit; color: inherit; background: var(--bg); border: 1px solid var(--border); border-radius: 6px; }
table { width: 100%; border-collapse: collapse; }
caption { font-weight: 600; padding-bottom: 12px; text-align: start; }
th, td { text-align: start; padding: 10px; border-bottom: 1px solid var(--border); }
th { white-space: nowrap; color: var(--muted); }
</style>
