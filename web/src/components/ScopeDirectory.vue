<script setup lang="ts">
import { computed, ref, shallowRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { exportScopeReport, getScopeReport } from '../api/scopeReports'
import type { ScopeQuery, ScopeTable, Cell } from '../api/scopeReports'
import { makeDateRangePresets } from './ui/kxDatePresets'
import { surfaceError } from '../i18n/errorSurface'

const props = defineProps<{ tenant: string; initialOrg?: string; orgId?: number; quota?: boolean; manage?: boolean }>()
const emit = defineEmits<{ remove: [org: { id: number; name: string }] }>()
const { t, locale } = useI18n()
const table = shallowRef<ScopeTable>()
const expanded = ref(new Set<string>())
const query = ref('')
const error = ref('')
const loading = ref(false)
const exporting = ref(false)
let current = 0
const params = computed<ScopeQuery>(() => ({
  ...(props.orgId ? { scope: 'org' as const, org_id: String(props.orgId) } : { scope: 'tenant' as const }),
  tenant_id: props.tenant, table: 'members', ...makeDateRangePresets('date', ['today'])[0]!.resolve(),
}))
async function refresh() {
  const seq = ++current
  error.value = ''
  loading.value = true
  table.value = undefined
  try {
    const response = await getScopeReport(params.value)
    if (seq === current) table.value = response
  } catch (e) {
    if (seq === current) error.value = surfaceError(e, { key: 'quotaUsage.loadFailed' })
  } finally {
    if (seq === current) loading.value = false
  }
}
watch(params, () => {
  query.value = ''
  expanded.value = new Set([props.initialOrg || String(props.orgId || '')])
  void refresh()
}, { immediate: true })
defineExpose({ refresh })
async function download() {
  if (exporting.value) return
  exporting.value = true
  error.value = ''
  const seq = current
  try {
    await exportScopeReport(params.value, locale.value)
  } catch (e) {
    if (seq === current) error.value = surfaceError(e, { key: 'scope.exportError' })
  } finally {
    exporting.value = false
  }
}
function toggle(id: string) {
  if (expanded.value.has(id)) expanded.value.delete(id)
  else expanded.value.add(id)
}
function policyLabel(value: Cell | undefined) {
  return value === 'warn' || value === 'block' ? t(`scope.overage.${value}`) : '—'
}
function wallet(value: Cell | undefined, limit: Cell | undefined) {
  return value == null ? '—' : `${value.toLocaleString(locale.value)} / ${limit?.toLocaleString(locale.value) ?? '∞'}`
}
type Member = { id: number; name: string; display: string; status: Cell | undefined; role: string; balance: string; policy: Cell | undefined }
type Group = { id: string; name: string; code: string; balance: string; status: Cell | undefined; policy: Cell | undefined; members: Member[] }
const groups = computed(() => {
  const all = new Map<string, Group>()
  if (!table.value) return []
  const indexes = new Map(table.value.columns.map((name, i) => [name, i]))
  for (const row of table.value.rows) {
    const get = (name: string) => row[indexes.get(name) ?? -1]
    const id = String(get('org_id') || 'none')
    if (!all.has(id)) all.set(id, {
      id, name: String(get('org_name') || t('quotaUsage.user.noOrg')), code: String(get('org_code') || ''),
      status: get('org_status'), balance: wallet(get('org_balance'), get('org_limit')), policy: get('org_policy'), members: [],
    })
    if (get('user_id')) all.get(id)!.members.push({
      id: Number(get('user_id')), name: String(get('username')), display: String(get('display_name') || ''), role: String(get('role')),
      balance: wallet(get('user_balance'), get('user_limit')), status: get('status'), policy: get('user_policy'),
    })
  }
  return [...all.values()]
})
const search = computed(() => query.value.trim().toLowerCase())
const filtered = computed(() => groups.value.flatMap(group => {
  if (!search.value || [group.code, group.name].some(s => s.toLowerCase().includes(search.value))) return [group]
  const members = group.members.filter(m => [m.name, m.display].some(s => s.toLowerCase().includes(search.value)))
  return members.length ? [{ ...group, members }] : []
}))
const count = computed(() => groups.value.reduce((n,g) => n + g.members.length, 0))
const target = computed(() => props.quota ? 'quota' : 'members')
const isOpen = (id: string) => !!search.value || expanded.value.has(id)
</script>

<template>
  <section class="directory" data-testid="scope-directory" :aria-busy="loading">
    <div class="directory-toolbar">
      <h3>{{ t('scope.directory') }} <small v-if="table">{{ t('scope.counts', { orgs: groups.filter(g => g.id !== 'none').length, users: count }) }}</small></h3>
      <input v-model="query" type="search" :placeholder="t('scope.find')" :aria-label="t('scope.find')" />
      <button class="btn btn-ghost btn-sm" :disabled="loading" @click="refresh">{{ t('sessionAnalytics.action.refresh') }}</button>
      <button class="btn btn-ghost btn-sm" data-testid="members-export" :disabled="!table || exporting" @click="download">{{ t('scope.exportAll') }}</button>
    </div>
    <p v-if="error" role="alert">{{ error }}</p>
    <p v-if="loading" role="status">{{ t('common.loading') }}</p>
    <p v-else-if="table && !filtered.length">{{ t('tenants.detail.users.emptyNoResult') }}</p>
    <div v-else class="directory-scroll">
      <table class="directory-table">
        <thead>
          <tr>
            <th scope="col">{{ t('scope.directory') }}</th>
            <th scope="col">{{ t('common.terms.role') }}</th>
            <th scope="col">{{ t('common.terms.status') }}</th>
            <th scope="col">{{ t('tenants.list.colBalance') }}</th>
            <th scope="col">{{ t('quotaUsage.policyLabel') }}</th>
            <th scope="col">{{ t('common.actions') }}</th>
          </tr>
        </thead>
        <tbody v-for="group in filtered" :key="group.id">
          <tr class="org" :data-testid="`tenant-org-row-${group.id}`">
            <th scope="row">
              <button class="expand" :disabled="!!search" :aria-expanded="isOpen(group.id)"
                :data-testid="`expand-org-${group.id}`" @click="toggle(group.id)">
                <span aria-hidden="true">{{ isOpen(group.id) ? '▾' : '▸' }}</span>
                {{ group.name }} <small v-if="group.code && group.code !== group.name">{{ group.code }}</small>
              </button>
            </th>
            <td>{{ t('quotaUsage.tabs.members') }} · {{ group.members.length }}</td>
            <td>{{ group.status ? t(`common.status.${group.status}`) : '—' }}</td>
            <td :class="{ debt: group.balance.startsWith('-') }">{{ group.balance }}</td>
            <td>{{ policyLabel(group.policy) }}</td>
            <td>
              <template v-if="group.id !== 'none'">
                <RouterLink :to="`/orgs/${group.id}?tab=${target}`">{{ t(quota ? 'quotaUsage.tabs.quota' : 'quotaUsage.tenant.viewOrg') }}</RouterLink>
                <button v-if="manage" class="btn btn-ghost btn-sm debt" :data-testid="`tenant-org-delete-${group.id}`"
                  @click="emit('remove',{ id: Number(group.id), name: group.name })">{{ t('quotaUsage.tenant.deleteOrg') }}</button>
              </template>
            </td>
          </tr>
          <template v-if="isOpen(group.id)">
            <tr v-for="m in group.members" :key="m.id" :data-testid="`directory-user-${m.id}`">
              <th scope="row" class="person">
                <RouterLink :data-testid="`directory-person-${m.id}`" :to="`/users/${m.id}`">{{ m.name }}</RouterLink> <small v-if="m.display && m.display !== m.name">{{ m.display }}</small>
              </th>
              <td>{{ t(`quotaUsage.role.${m.role}`) }}</td>
              <td>{{ m.status ? t(`common.status.${m.status}`) : '—' }}</td>
              <td :class="{ debt: m.balance.startsWith('-') }">{{ m.balance }}</td>
              <td>{{ policyLabel(m.policy) }}</td>
              <td><RouterLink :to="`/users/${m.id}?tab=quota`">{{ t('quotaUsage.tabs.quota') }}</RouterLink></td>
            </tr>
            <tr v-if="!group.members.length"><td colspan="6">{{ t('orgs.detail.noMembers') }}</td></tr>
          </template>
        </tbody>
      </table>
    </div>
  </section>
</template>

<style scoped>
.directory { min-width: 0; max-width: 100%; padding: 14px 16px; border: 1px solid var(--border); border-radius: 10px; }
.directory-toolbar input { width: min(100%, 19rem); }
.directory-toolbar { display: flex; align-items: center; flex-wrap: wrap; gap: 8px; margin-bottom: 14px; }
h3 { margin: 0; font-size: 15px; margin-inline-end: auto; }
.directory small { color: var(--muted); margin-inline-start: 6px; font-weight: 400; }
.directory-scroll { overflow-x: auto; max-height: 62vh; }
.directory-table { width: 100%; font-size: 13px; border-spacing: 0; font-variant-numeric: tabular-nums; }
.directory-table th, .directory-table td { padding: 10px 9px; border-bottom: 1px solid var(--border); text-align: start; white-space: nowrap; }
.directory-table thead th { color: var(--muted); font-weight: 500; position: sticky; top: 0; background: var(--bg); }
.org { background: color-mix(in srgb, var(--accent) 6%, transparent); }
.expand { cursor: pointer; font: inherit; color: var(--text); border: 0; background: transparent; padding: 4px; }
.expand span { margin-inline-end: 6px; color: var(--accent); }
.directory-table .person { padding-inline-start: 42px; }
.directory a { color: var(--accent); }
.directory a + button { margin-inline-start: 10px; }
.directory .debt, [role=alert] { color: var(--danger); }
input { font: inherit; color: var(--text); padding: 7px 10px; border-radius: 7px; border: 1px solid var(--border); background: var(--bg); max-width: 100%; }
</style>
