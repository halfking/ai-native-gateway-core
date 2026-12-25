<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { useScopeReports } from './useScopeReports'
import type { ReportProps } from './useScopeReports'
import KxDateRangePicker from './ui/KxDateRangePicker.vue'

const props = defineProps<ReportProps>()
const { t } = useI18n()
const { editableRange, metric, tabs, table, detail, active, dataset, page, loading, error, exporting, exportError,
  select, refresh, download, pages, visible, rows, field, drill, matrix, max, heat, summary, format, headers } = useScopeReports(props)
defineExpose({ refresh })
</script>

<template>
  <section class="scope-reports" data-testid="scope-reports" :aria-busy="loading">
    <div class="report-tools">
      <div class="switcher" role="group" :aria-label="t('scope.reportType')">
        <button v-for="item in tabs" :key="item" :aria-pressed="item === table"
          :data-testid="`scope-table-${item}`" @click="select(item)">{{ t(`scope.tables.${item}`) }}</button>
      </div>
      <div class="report-actions">
        <KxDateRangePicker v-if="!range" v-model="editableRange" :max-span-days="366" />
        <select v-if="active === 'models'" v-model="metric" data-testid="scope-metric" :aria-label="t('scope.metric')">
          <option v-for="key in ['requests','tokens','credits']" :key="key" :value="key">{{ t(`scope.col.${key}`) }}</option>
        </select>
        <div class="report-buttons">
          <button class="btn btn-sm btn-ghost" :disabled="loading" data-testid="scope-refresh" @click="refresh">{{ t('sessionAnalytics.action.refresh') }}</button>
          <button class="btn btn-sm btn-primary" :disabled="loading || !dataset || exporting" data-testid="scope-export" @click="download">
            {{ exporting ? t('common.loading') : t('scope.export') }}
          </button>
        </div>
      </div>
    </div>

    <nav v-if="detail" class="drill" :aria-label="t('scope.path')">
      <button class="inline" data-testid="scope-back" @click="detail = undefined">← {{ t(`scope.tables.${table}`) }}</button>
      <span>{{ [detail.tenant, detail.member, detail.resource || detail.session].filter(Boolean).join(' / ') }}</span>
      <strong aria-current="page">{{ t(`scope.tables.${active}`) }}</strong>
    </nav>
    <p v-if="error || exportError" role="alert">{{ error || exportError }}</p>
    <p v-if="loading" role="status" class="notice">{{ t('quotaUsage.querying') }}</p>
    <template v-if="dataset">
      <div class="report-meta">
        <span>{{ t('scope.rowCount', { count: rows.length }) }} · {{ dataset.timezone }}</span>
        <div v-if="matrix && rows.length" class="legend">
          <span>{{ t('scope.heat') }}</span>
          <span class="legend-scale">
            <span>0</span>
            <i v-for="level in 5" :key="level" :data-heat="level" aria-hidden="true"></i>
            <span>{{ format(max) }}</span>
          </span>
        </div>
      </div>
      <p v-if="dataset.restricted" class="hint">{{ t('scope.restricted') }}</p>
      <p v-if="active === 'reconcile'" class="hint">{{ t('scope.reconcileHint') }}</p>
      <p v-if="active === 'mcp' || active === 'calls'" class="hint">{{ t('scope.callsHint') }}</p>
      <p v-if="!rows.length" data-testid="scope-empty" class="notice">{{ t('scope.empty') }}</p>
      <template v-else>
        <dl v-if="summary.length" class="report-totals">
          <div v-for="item in summary" :key="item.key">
            <dt>{{ t(`scope.col.${item.key}`) }}</dt>
            <dd :class="{ mismatch: item.key === 'difference' && item.value !== 0 }" :data-testid="`scope-total-${item.key}`">{{ format(item.value) }}</dd>
          </div>
        </dl>
        <div class="report-scroll" tabindex="0" role="region" :aria-label="t(`scope.tables.${active}`)">
          <table class="scope-table" :class="{ matrix }" :data-testid="`report-${active}`">
            <caption>{{ t(`scope.tables.${active}`) }}</caption>
            <thead><tr>
              <th v-for="col in headers" :key="col.key" scope="col" :class="{ numeric: col.resource || typeof visible[0]?.[col.index] === 'number' }">
                {{ col.title }}
              </th>
            </tr></thead>
            <tbody>
              <tr v-for="(row, i) in visible" :key="i">
                <td v-for="col in headers" :key="col.key"
                    :class="{ numeric: typeof row[col.index] === 'number', mismatch: col.key === 'difference' && Number(row[col.index]) !== 0 }">
                  <button v-if="col.resource && Number(row[col.index]) > 0 && field(row,'username')" class="heat-cell"
                    :data-testid="`scope-cell-${i}-${col.index}`" :data-heat="heat(row[col.index])" :aria-label="[field(row,'username'), col.title, format(row[col.index])].join(' · ')"
                    @click="drill(row, col.key)">{{ format(row[col.index]) }}</button>
                  <button v-else-if="col.key === 'session_id' && active === 'sessions' && row[col.index] && field(row,'username')"
                    class="inline" @click="drill(row, col.key)">{{ format(row[col.index]) }}</button>
                  <RouterLink v-else-if="col.key === 'username' && Number(field(row, 'user_id')) > 0 && subject.scope !== 'user'"
                    class="inline" :to="`/users/${field(row, 'user_id')}?tab=sessions`">{{ format(row[col.index]) }}</RouterLink>
                  <span v-else :data-heat="col.resource ? heat(row[col.index]) : undefined">{{ format(row[col.index]) }}</span>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
        <div v-if="pages > 1" class="pagination">
          <button class="btn btn-ghost btn-sm" :disabled="page <= 1" @click="page--">{{ t('scope.prev') }}</button>
          <span>{{ page }} / {{ pages }}</span>
          <button class="btn btn-ghost btn-sm" data-testid="scope-next" :disabled="page >= pages" @click="page++">{{ t('scope.next') }}</button>
        </div>
      </template>
    </template>
  </section>
</template>

<style scoped>
.scope-reports { min-width: 0; max-width: 100%; padding: 16px; background: var(--card, var(--bg)); border: 1px solid var(--border); border-radius: 12px; container-type: inline-size; }
.report-tools, .report-actions, .report-buttons, .report-meta, .drill, .switcher, .legend, .pagination { display: flex; align-items: center; flex-wrap: wrap; gap: 8px; }
.report-tools, .report-meta { justify-content: space-between; }
.switcher { border-radius: 9px; padding: 4px; gap: 3px; background: color-mix(in srgb, var(--muted) 10%, transparent); }
.switcher button, .inline, .heat-cell { border: 0; font: inherit; cursor: pointer; padding: 0; background: transparent; color: inherit; }
.switcher button { font-size: 13px; padding: 7px 12px; border-radius: 6px; }
.switcher button[aria-pressed=true] { color: var(--accent); font-weight: 650; background: var(--bg); box-shadow: 0 1px 3px color-mix(in srgb, var(--text) 15%, transparent); }
.inline { color: var(--accent); text-decoration: underline; text-underline-offset: 3px; }
select { width: auto; max-width: 100%; font: inherit; padding: 6px 10px; border-radius: 7px; border: 1px solid var(--border); color: var(--text); background: var(--bg); }
.report-meta, .hint, .drill, .pagination { color: var(--muted); font-size: 13px; margin: 14px 0 0; line-height: 1.55; }
.drill { overflow-wrap: anywhere; }
.legend { gap: 4px; }
.legend-scale { display: inline-flex; align-items: center; gap: 4px; }
.legend i { display: inline-block; width: 18px; height: 12px; border-radius: 3px; }
.report-totals { display: grid; grid-template-columns: repeat(auto-fit, minmax(110px, 1fr)); margin: 12px 0 0; padding: 14px 0; gap: 12px; border-block: 1px solid var(--border); }
.report-totals dt { color: var(--muted); font-size: 12px; }
.report-totals dd { margin: 3px 0 0; line-height: 1.3; font-size: 1.2rem; font-weight: 650; overflow-wrap: anywhere; font-variant-numeric: tabular-nums; }
.report-scroll { overflow: auto; max-height: 62vh; margin-top: 14px; }
.scope-table { font-size: 13px; width: 100%; border-spacing: 0; text-align: start; }
.scope-table caption { position: absolute; width: 1px; height: 1px; clip-path: inset(50%); overflow: hidden; }
.scope-table th, .scope-table td { white-space: nowrap; padding: 10px 12px; border-bottom: 1px solid var(--border); }
.scope-table th { text-align: start; color: var(--muted); position: sticky; top: 0; z-index: 1; background: var(--bg); }
.scope-table .numeric, .heat-cell { text-align: end; font-variant-numeric: tabular-nums; }
.matrix :is(th, td):first-child { position: sticky; inset-inline-start: 0; background: var(--bg); border-inline-end: 1px solid var(--border); max-width: 28ch; white-space: normal; overflow-wrap: anywhere; }
.matrix th:first-child { z-index: 2; }
.scope-table tbody tr:hover { background: color-mix(in srgb, var(--accent) 4%, transparent); }
.heat-cell { display: block; width: 100%; min-width: 56px; border-radius: 5px; padding: 6px 10px; text-decoration: underline; text-underline-offset: 3px; }
[data-heat="0"] { color: var(--muted); padding-inline: 10px; }
[data-heat="1"] { background: color-mix(in srgb, var(--accent) 10%, transparent); }
[data-heat="2"] { background: color-mix(in srgb, var(--accent) 19%, transparent); }
[data-heat="3"] { background: color-mix(in srgb, var(--accent) 32%, transparent); }
[data-heat="4"] { background: #2865ae; color: white; }
[data-heat="5"] { background: #143e76; color: white; }
[role=alert], .mismatch { color: var(--danger); font-weight: 600; }
.notice { text-align: center; color: var(--muted); padding: 32px 8px; }
.pagination { justify-content: flex-end; }
@container (max-width: 768px) {
  .switcher { width: 100%; }
  .switcher button { flex: 1; min-width: max-content; }
  .report-tools { justify-content: flex-start; }
  .matrix :is(th, td):first-child { max-width: 15ch; }
}
</style>
