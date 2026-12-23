<script setup lang="ts">
// QuotaUsagePanel.vue — 租户 / 组织 / 用户三级统一的「额度与用量」面板。
//
// 三段：
//   ① 一次性额度（钱包）：余额 / 信用额度（数值或 NULL 不限制）/ 超额策略；
//   ② 周期性额度：daily / weekly / monthly（UTC 自然周期），限额 + warn/block +
//      启用开关，同时展示本周期已用积分与占比；
//   ③ 用量查询：任意日期区间聚合（usage_facts）→ 复用 UsageStatsCard。
//
// 数据源：
//   tenant → getTenantWallet / updateTenantWallet / period-quotas(tenant)
//   org    → getOrg(orgId).org.wallet / updateOrgWallet / period-quotas(org)
//   user   → getUserDetail(userId).wallet / updateUserWallet / period-quotas(user)
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { surfaceError } from '../i18n/errorSurface'
import {
  getOrg, getTenantWallet, getUserDetail, updateOrgWallet, updateTenantWallet, updateUserWallet,
} from '../api'
import type { WalletInfo } from '../api'
import {
  deletePeriodQuota, getPeriodQuotas, upsertPeriodQuota,
} from '../api/periodQuota'
import type { PeriodQuotaPeriod, PeriodQuotaPolicyKind, PeriodQuotaResponse, PeriodQuotaScope } from '../api/periodQuota'
import { getUsageStats } from '../api/usageStats'
import type { UsageStats } from '../api/usageStats'
import UsageStatsCard from './UsageStatsCard.vue'
import KxDateRangePicker from './ui/KxDateRangePicker.vue'
import type { KxDateRange } from './ui/kx-date-types'
import { makeDateRangePresets } from './ui/kxDatePresets'
import { confirmDialog } from '../composables/useConfirmDialog'

const props = withDefaults(defineProps<{
  scope: PeriodQuotaScope
  subjectKey: string
  tenantId?: string
  orgId?: number
  userId?: number
  canManage?: boolean
}>(), {
  tenantId: '',
  orgId: 0,
  userId: 0,
  canManage: true,
})

const { t } = useI18n()

// ── ① 一次性额度（钱包） ─────────────────────────────────────────────
const wallet = ref<WalletInfo | null>(null)
const walletLoading = ref(false)
const walletError = ref('')
const walletSaving = ref(false)
const walletMsg = ref('')
const editBalance = ref<number | null>(null)
const editUnlimited = ref(true)
const editLimitValue = ref<number | null>(null)
const editPolicy = ref<'warn' | 'block'>('warn')

function applyWalletToForm(w: WalletInfo | null | undefined) {
  const bal = w?.balance_credits ?? 0
  editBalance.value = bal
  const lim = w?.credit_limit_credits ?? null
  editUnlimited.value = lim == null
  editLimitValue.value = lim == null ? null : Number(lim)
  editPolicy.value = w?.credit_policy === 'block' ? 'block' : 'warn'
}

async function loadWallet() {
  // 捕获当前轮次（loadAll 已自增 loadSeq）⇒ 旧轮次的迟到响应会被丢弃
  const seq = loadSeq
  walletLoading.value = true
  walletError.value = ''
  try {
    if (props.scope === 'tenant') {
      const r = await getTenantWallet(props.subjectKey)
      if (seq !== loadSeq) return
      wallet.value = r.wallet || null
    } else if (props.scope === 'org') {
      const r = await getOrg(props.orgId || Number(props.subjectKey))
      if (seq !== loadSeq) return
      wallet.value = r.org?.wallet || null
    } else {
      const r = await getUserDetail(props.userId || Number(props.subjectKey))
      if (seq !== loadSeq) return
      wallet.value = r.wallet || null
    }
    applyWalletToForm(wallet.value)
  } catch (e: unknown) {
    if (seq !== loadSeq) return
    walletError.value = surfaceError(e, { key: 'quotaUsage.loadFailed' })
  } finally {
    if (seq === loadSeq) walletLoading.value = false
  }
}

function fmtWallet(w?: WalletInfo | null): string {
  if (!w) return '—'
  const bal = w.balance_credits == null ? 0 : w.balance_credits
  const limit = w.credit_limit_credits == null ? '∞' : w.credit_limit_credits.toLocaleString()
  return `${bal.toLocaleString()} / ${limit}`
}

async function saveWallet() {
  if (!props.canManage) return
  walletSaving.value = true
  walletMsg.value = ''
  walletError.value = ''
  try {
    const body: {
      balance_credits?: number
      credit_limit_credits?: number | 'unlimited'
      credit_policy?: 'warn' | 'block'
    } = {}
    // ★ 2026-12-24 12h 修订审计 FIX-9（★ P2：清空余额 ⇒ 整次保存 400 ★）：
    //   Vue 的 .number 修饰对**空输入**留下的是空串 ''（parseFloat('')=NaN 且
    //   looseToNumber 不改写），而 '' != null 为真 ⇒ 序列化成 {"balance_credits":""}
    //   ⇒ Go 侧 *int64 解码失败 ⇒ 整个请求 400（连限额/策略一起丢）。
    //   ⇒ 只在是有限数时才带该字段（空 ⇒ 省略 ⇒ 后端三态「保持」）。
    if (typeof editBalance.value === 'number' && Number.isFinite(editBalance.value)) {
      body.balance_credits = editBalance.value
    }
    if (editUnlimited.value) body.credit_limit_credits = 'unlimited'
    else if (editLimitValue.value != null && Number.isFinite(editLimitValue.value)) {
      body.credit_limit_credits = editLimitValue.value
    }
    body.credit_policy = editPolicy.value === 'block' ? 'block' : 'warn'
    let r: { wallet: WalletInfo }
    if (props.scope === 'tenant') {
      r = await updateTenantWallet(props.subjectKey, body)
    } else if (props.scope === 'org') {
      r = await updateOrgWallet(props.orgId || Number(props.subjectKey), body)
    } else {
      r = await updateUserWallet(props.userId || Number(props.subjectKey), body)
    }
    wallet.value = r.wallet
    applyWalletToForm(r.wallet)
    walletMsg.value = t('quotaUsage.saved')
  } catch (e: unknown) {
    walletError.value = surfaceError(e, { key: 'quotaUsage.saveFailed' })
  } finally {
    walletSaving.value = false
  }
}

// ── ② 周期性额度 ─────────────────────────────────────────────────────
interface PeriodRow {
  period: PeriodQuotaPeriod
  limit: number | null
  policy: PeriodQuotaPolicyKind
  enabled: boolean
  configured: boolean
  saving: boolean
  deleting: boolean
  used: number
  utilization: number
  periodStart: string
  periodEnd: string
}

const PERIODS: PeriodQuotaPeriod[] = ['daily', 'weekly', 'monthly']
const periodRows = reactive<PeriodRow[]>(PERIODS.map((period) => ({
  period,
  limit: null,
  policy: 'warn',
  enabled: true,
  configured: false,
  saving: false,
  deleting: false,
  used: 0,
  utilization: 0,
  periodStart: '',
  periodEnd: '',
})))
const periodsLoading = ref(false)
const periodsError = ref('')
const periodsMsg = ref('')
function applyPeriodsResponse(resp: PeriodQuotaResponse) {
  const policyByPeriod = new Map(resp.policies.map((p) => [p.period, p]))
  const usageByPeriod = new Map(resp.usage.map((u) => [u.period, u]))
  for (const row of periodRows) {
    const p = policyByPeriod.get(row.period)
    row.configured = !!p
    row.limit = p ? p.limit_credits : null
    row.policy = p?.overage_policy === 'block' ? 'block' : 'warn'
    row.enabled = p ? p.enabled : true
    const u = usageByPeriod.get(row.period)
    row.used = u?.used_credits ?? 0
    row.utilization = u?.utilization ?? 0
    row.periodStart = u?.period_start ?? ''
    row.periodEnd = u?.period_end ?? ''
  }
}

async function loadPeriods() {
  // 捕获当前轮次（loadAll 已自增 loadSeq）⇒ 旧轮次的迟到响应会被丢弃
  const seq = loadSeq
  periodsLoading.value = true
  periodsError.value = ''
  try {
    const resp = await getPeriodQuotas(props.scope, props.subjectKey)
    if (seq !== loadSeq) return
    applyPeriodsResponse(resp)
  } catch (e: unknown) {
    if (seq !== loadSeq) return
    periodsError.value = surfaceError(e, { key: 'quotaUsage.loadFailed' })
  } finally {
    if (seq === loadSeq) periodsLoading.value = false
  }
}

async function savePeriod(row: PeriodRow) {
  if (!props.canManage) return
  row.saving = true
  periodsMsg.value = ''
  periodsError.value = ''
  try {
    const limit = row.limit == null || !Number.isFinite(row.limit) || row.limit < 0 ? 0 : Math.floor(row.limit)
    await upsertPeriodQuota(props.scope, props.subjectKey, {
      period: row.period,
      limit_credits: limit,
      overage_policy: row.policy,
      enabled: row.enabled,
    })
    periodsMsg.value = t('quotaUsage.periodUpdated')
    await loadPeriods()
  } catch (e: unknown) {
    periodsError.value = surfaceError(e, { key: 'quotaUsage.periodSaveFailed' })
  } finally {
    row.saving = false
  }
}

async function removePeriod(row: PeriodRow) {
  if (!props.canManage) return
  const ok = await confirmDialog(t('quotaUsage.periodDeleteConfirm', {
    period: t(`quotaUsage.period.${row.period}`),
  }))
  if (!ok) return
  row.deleting = true
  periodsMsg.value = ''
  periodsError.value = ''
  try {
    await deletePeriodQuota(props.scope, props.subjectKey, row.period)
    periodsMsg.value = t('quotaUsage.periodDeleted')
    await loadPeriods()
  } catch (e: unknown) {
    periodsError.value = surfaceError(e, { key: 'quotaUsage.periodDeleteFailed' })
  } finally {
    row.deleting = false
  }
}

function fmtUsage(u: number): string {
  return (u ?? 0).toLocaleString()
}

function fmtUtil(v: number): string {
  if (!Number.isFinite(v)) return '—'
  return `${Math.min(v, 999).toFixed(1)}%`
}

// ── ③ 用量查询 ───────────────────────────────────────────────────────
// 统一日历组件（2026-09-30 dateInputUnification 守卫）：默认「近 7 天」。
const usageRange = ref<KxDateRange>(makeDateRangePresets('date', ['last7d'])[0]!.resolve())
const usageStats = ref<UsageStats | undefined>(undefined)
const usageLoading = ref(false)
const usageError = ref('')

async function queryUsage() {
  // 捕获当前轮次（loadAll 已自增 loadSeq）⇒ 旧轮次的迟到响应会被丢弃
  const seq = loadSeq
  usageLoading.value = true
  usageError.value = ''
  try {
    const opts: Parameters<typeof getUsageStats>[0] = {
      scope: props.scope,
      start: usageRange.value.start,
      end: usageRange.value.end,
    }
    if (props.scope === 'tenant') {
      opts.tenantId = props.subjectKey
    } else if (props.scope === 'org') {
      opts.tenantId = props.tenantId
      opts.orgId = String(props.orgId || props.subjectKey)
    } else {
      opts.tenantId = props.tenantId
      opts.userId = String(props.userId || props.subjectKey)
    }
    const stats = await getUsageStats(opts)
    if (seq !== loadSeq) return
    usageStats.value = stats
  } catch (e: unknown) {
    if (seq !== loadSeq) return
    usageError.value = surfaceError(e, { key: 'quotaUsage.queryFailed' })
  } finally {
    if (seq === loadSeq) usageLoading.value = false
  }
}

// ★ 2026-12-24 12h 修订审计 FIX-11（★ P2：并发响应覆盖 ★）：
//   三个 loader 都是「await 后直接写共享 ref」，没有请求序号比对 ⇒ 快速切换
//   主体时，A 的慢响应可能晚于 B 的快响应落地 ⇒ 面板停在 A 的数据上。
//   ⇒ 单调递增的 loadSeq：每轮拉数自增，写入前校验「我还是最新那一轮」。
let loadSeq = 0

async function loadAll() {
  if (!props.subjectKey) return
  // ★ 轮次自增只发生在这里（三个 loader 共享同一轮次序号）
  loadSeq += 1
  await Promise.all([loadWallet(), loadPeriods(), queryUsage()])
}

watch(() => [props.scope, props.subjectKey, props.orgId, props.userId], () => {
  void loadAll()
})
onMounted(() => {
  void loadAll()
})

const usageScopeLabel = computed(() => {
  switch (props.scope) {
    case 'tenant': return t('quotaUsage.scope.tenant')
    case 'org': return t('quotaUsage.scope.org')
    default: return t('quotaUsage.scope.user')
  }
})
</script>

<template>
  <div class="quota-usage-panel">
    <!-- ① 一次性额度 -->
    <section class="quota-section" data-testid="wallet-section">
      <h3>{{ t('quotaUsage.walletTitle') }}</h3>
      <div v-if="walletError" class="alert alert-danger">{{ walletError }}</div>
      <div v-if="walletLoading" class="loading">{{ t('common.loading') }}</div>
      <template v-else>
        <div class="wallet-summary">
          <span class="mono" :class="{ 'wallet-negative': (wallet?.balance_credits ?? 0) < 0 }">{{ fmtWallet(wallet) }}</span>
          <span class="badge badge-blue">{{ wallet?.credit_policy || editPolicy }}</span>
        </div>
        <form v-if="canManage" class="wallet-form" @submit.prevent="saveWallet">
          <label>
            {{ t('quotaUsage.balanceLabel') }}
            <input v-model.number="editBalance" type="number" step="1" />
          </label>
          <label>
            {{ t('quotaUsage.limitLabel') }}
            <input
              v-model.number="editLimitValue"
              type="number"
              step="1"
              min="0"
              :disabled="editUnlimited"
              placeholder="∞"
            />
          </label>
          <label class="inline-check">
            <input v-model="editUnlimited" type="checkbox" />
            {{ t('quotaUsage.limitUnlimited') }}
          </label>
          <label>
            {{ t('quotaUsage.policyLabel') }}
            <select v-model="editPolicy">
              <option value="warn">warn</option>
              <option value="block">block</option>
            </select>
          </label>
          <button type="submit" class="btn btn-primary btn-sm" :disabled="walletSaving">
            {{ walletSaving ? t('quotaUsage.saving') : t('common.save') }}
          </button>
          <span v-if="walletMsg" class="ok-msg">{{ walletMsg }}</span>
        </form>
        <p class="hint">{{ t('quotaUsage.walletHint') }}</p>
      </template>
    </section>

    <!-- ② 周期性额度 -->
    <section class="quota-section" data-testid="period-section">
      <h3>{{ t('quotaUsage.periodTitle') }}</h3>
      <p class="hint">{{ t('quotaUsage.periodHint') }}</p>
      <div v-if="periodsError" class="alert alert-danger">{{ periodsError }}</div>
      <p v-if="periodsMsg" class="ok-msg">{{ periodsMsg }}</p>
      <div v-if="periodsLoading" class="loading">{{ t('common.loading') }}</div>
      <table v-else class="table period-table">
        <thead>
          <tr>
            <th>{{ t('quotaUsage.periodCol') }}</th>
            <th>{{ t('quotaUsage.usedNow') }}</th>
            <th>{{ t('quotaUsage.periodLimit') }}</th>
            <th>{{ t('quotaUsage.overagePolicy') }}</th>
            <th>{{ t('quotaUsage.enabled') }}</th>
            <th v-if="canManage"></th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="row in periodRows" :key="row.period" :data-testid="`period-row-${row.period}`">
            <td>
              <strong>{{ t(`quotaUsage.period.${row.period}`) }}</strong>
              <span v-if="row.configured" class="badge badge-green">{{ t('quotaUsage.configured') }}</span>
              <span v-else class="badge">{{ t('quotaUsage.notConfigured') }}</span>
            </td>
            <td class="mono">
              {{ fmtUsage(row.used) }}
              <span v-if="row.limit && row.limit > 0" class="sub">({{ fmtUtil(row.utilization) }})</span>
            </td>
            <td>
              <input
                v-if="canManage"
                v-model.number="row.limit"
                type="number"
                min="0"
                step="1"
                class="num-input"
                :placeholder="t('quotaUsage.unlimited')"
              />
              <span v-else class="mono">{{ row.limit == null ? '—' : fmtUsage(row.limit) }}</span>
            </td>
            <td>
              <select v-if="canManage" v-model="row.policy">
                <option value="warn">warn</option>
                <option value="block">block</option>
              </select>
              <span v-else>{{ row.policy }}</span>
            </td>
            <td>
              <input v-if="canManage" v-model="row.enabled" type="checkbox" />
              <span v-else>{{ row.enabled ? t('quotaUsage.on') : t('quotaUsage.off') }}</span>
            </td>
            <td v-if="canManage" class="row-actions">
              <button class="btn btn-primary btn-sm" :disabled="row.saving" @click="savePeriod(row)">
                {{ row.saving ? t('quotaUsage.saving') : t('common.save') }}
              </button>
              <button
                v-if="row.configured"
                class="btn btn-ghost btn-sm"
                style="color: var(--danger)"
                :disabled="row.deleting"
                @click="removePeriod(row)"
              >
                {{ t('quotaUsage.deletePolicy') }}
              </button>
            </td>
          </tr>
        </tbody>
      </table>
    </section>

    <!-- ③ 用量查询 -->
    <section class="quota-section" data-testid="usage-section">
      <h3>{{ t('quotaUsage.usageTitle') }} <span class="sub">{{ usageScopeLabel }}</span></h3>
      <div class="usage-filters">
        <KxDateRangePicker v-model="usageRange" :max-span-days="366" />
        <button class="btn btn-primary btn-sm" :disabled="usageLoading" @click="queryUsage">
          {{ usageLoading ? t('quotaUsage.querying') : t('quotaUsage.query') }}
        </button>
      </div>
      <div v-if="usageError" class="alert alert-danger">{{ usageError }}</div>
      <UsageStatsCard :stats="usageStats" :loading="usageLoading" />
    </section>
  </div>
</template>

<style scoped>
.quota-usage-panel { display: flex; flex-direction: column; gap: 16px; }
.quota-section {
  border: 1px solid var(--border);
  border-radius: 8px;
  padding: 16px;
}
.quota-section h3 { margin: 0 0 10px; font-size: 15px; display: flex; align-items: center; gap: 8px; }
.sub { font-size: 11px; color: var(--muted); font-weight: 400; }
.wallet-summary { display: flex; align-items: center; gap: 10px; margin: 6px 0 12px; font-size: 15px; }
.wallet-form { display: flex; flex-wrap: wrap; gap: 12px; align-items: end; }
.wallet-form label, .usage-filters label { display: flex; flex-direction: column; gap: 4px; font-size: 12px; color: var(--muted); }
.wallet-form label.inline-check { flex-direction: row; align-items: center; gap: 4px; }
.wallet-form input, .wallet-form select, .period-table input, .period-table select, .usage-filters input {
  padding: 6px 8px; border: 1px solid var(--border); border-radius: 6px;
  font-size: 13px; background: var(--bg); color: var(--text); min-width: 110px;
}
.num-input { width: 120px; min-width: 0; }
.hint { color: var(--muted); font-size: 12px; margin: 6px 0 10px; }
.ok-msg { font-size: 12px; color: var(--success); }
.period-table { width: 100%; }
.row-actions { display: flex; gap: 6px; }
.usage-filters { display: flex; flex-wrap: wrap; gap: 10px; align-items: end; margin-bottom: 10px; }
.mono { font-family: 'SF Mono', 'Fira Code', monospace; font-size: 12px; }
.wallet-negative { color: var(--danger); font-weight: 600; }
.badge { background: var(--border); color: var(--text); padding: 2px 6px; border-radius: 4px; font-size: 11px; margin-left: 4px; }
.badge-blue { background: var(--info-bg); color: var(--accent); }
.badge-green { background: var(--success-bg); color: var(--success); }
.loading { text-align: center; padding: 16px; color: var(--muted); }
.alert-danger { background: var(--danger-bg); color: var(--danger); padding: 8px 12px; border-radius: 6px; margin-bottom: 8px; font-size: 13px; }
</style>
