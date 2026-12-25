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
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { store } from '../store'
import { useI18n } from 'vue-i18n'
import { surfaceError } from '../i18n/errorSurface'
import {
  getOrg, getTenantWallet, getUserDetail, updateOrgWallet, updateTenantWallet, updateUserWallet,
} from '../api'
import type { WalletInfo, WalletChange } from '../api'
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
  subjectName?: string
  tenantId?: string
  orgId?: number
  userId?: number
  canManage?: boolean
  canFund?: boolean
}>(), {
  tenantId: '',
  orgId: 0,
  userId: 0,
  canManage: true,
  canFund: true,
})

const emit = defineEmits<{ walletChanged: [wallet: WalletInfo] }>()
const { t, locale } = useI18n()

// ── ① 一次性额度（钱包） ─────────────────────────────────────────────
const wallet = ref<WalletInfo | null>(null)
const walletLoading = ref(false)
const walletError = ref('')
const walletSaving = ref(false)
const walletMsg = ref('')
const fundMode = ref<'topup' | 'adjust'>('topup')
const amount = ref<number | ''>('')
function receiptSlot(value: number) {
  const account = store.userInfo
  const operator = account ? [account.tenant_id, account.id] : ['legacy']
  return 'llmgw.pending-deposit.' + JSON.stringify([operator, props.scope, props.tenantId, props.subjectKey, value])
}
const invalidAmount = computed(() => !Number.isSafeInteger(amount.value) || (fundMode.value === 'topup' && Number(amount.value) <= 0))
const loadedWallet = ref(false)
const editUnlimited = ref(true)
const editLimitValue = ref<number | null>(null)
const editPolicy = ref<'warn' | 'block'>('warn')

function applyWalletToForm(w: WalletInfo | null | undefined) {
  loadedWallet.value = true
  const lim = w?.credit_limit_credits ?? null
  editUnlimited.value = lim == null
  editLimitValue.value = lim == null ? null : Number(lim)
  editPolicy.value = w?.credit_policy === 'block' ? 'block' : 'warn'
}

async function loadWallet() {
  // 捕获当前轮次（loadAll 已自增 loadSeq）⇒ 旧轮次的迟到响应会被丢弃
  const seq = loadSeq
  walletLoading.value = true
  loadedWallet.value = false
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

async function saveWallet() {
  if (!editUnlimited.value && (!Number.isSafeInteger(editLimitValue.value) || Number(editLimitValue.value) < 0)) {
    walletError.value = t('scope.invalidLimit')
    return
  }
  await patch({
    credit_limit_credits: editUnlimited.value ? 'unlimited' : Number(editLimitValue.value),
    credit_policy: editPolicy.value,
  })
}

async function fundWallet() {
  if (!props.canManage || !props.canFund || walletSaving.value || invalidAmount.value) return
  const value = Number(amount.value)
  const seq = loadSeq
  const mode = fundMode.value
  const name = props.subjectName?.trim()
  const key = name && name !== props.subjectKey ? `${name} (#${props.subjectKey})` : props.subjectKey
  const slot = receiptSlot(value)
  if (!await confirmDialog(t(mode === 'topup' ? 'scope.confirmDeposit' : 'scope.confirmSet', { key, value }))) return
  if (seq !== loadSeq || mode !== fundMode.value || value !== amount.value || !props.canFund || !props.canManage || receiptSlot(value) !== slot) return
  if (mode === 'adjust') {
    await patch({ balance_credits: value })
    return
  }
  // A network error can arrive after the transaction has committed.
  // Persist before sending so navigation and reload cannot turn a retry into a second payment.
  let receipt: string
  try {
    receipt = sessionStorage.getItem(slot) || Array.from(crypto.getRandomValues(new Uint8Array(16)),
      b => b.toString(16).padStart(2, '0')).join('')
    sessionStorage.setItem(slot, receipt)
  } catch {
    walletError.value = t('scope.storageError')
    return
  }
  await patch({ topup_credits: value, idempotency_key: receipt }, slot)
}

async function patch(body: WalletChange, slot?: string) {
  if (!props.canManage || !loadedWallet.value || walletSaving.value) return
  const seq = loadSeq
  walletSaving.value = true
  walletMsg.value = ''
  walletError.value = ''
  try {
    let r: { wallet: WalletInfo }
    if (props.scope === 'tenant') {
      r = await updateTenantWallet(props.subjectKey, body)
    } else if (props.scope === 'org') {
      r = await updateOrgWallet(props.orgId || Number(props.subjectKey), body)
    } else {
      r = await updateUserWallet(props.userId || Number(props.subjectKey), body)
    }
    if (slot && body.idempotency_key) {
      try {
        if (sessionStorage.getItem(slot) === body.idempotency_key) sessionStorage.removeItem(slot)
      } catch {
        if (seq === loadSeq) walletError.value = t('scope.receiptError')
      }
    }
    if (seq !== loadSeq) return
    wallet.value = r.wallet
    emit('walletChanged', r.wallet)
    if (body.balance_credits != null || body.topup_credits != null) {
      amount.value = ''
    } else {
      applyWalletToForm(r.wallet)
    }
    walletMsg.value = t('quotaUsage.saved')
  } catch (e: unknown) {
    if (seq === loadSeq) walletError.value = surfaceError(e, { key: 'quotaUsage.saveFailed' })
  } finally {
    if (seq === loadSeq) walletSaving.value = false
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

const actions = ['warn', 'block'] as const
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
const loadedPeriods = ref(false)
const periodsLoading = ref(false)
const periodsError = ref('')
const periodsMsg = ref('')
const periodRestricted = ref(false)
function applyPeriodsResponse(resp: PeriodQuotaResponse, target?: PeriodQuotaPeriod) {
  periodRestricted.value = !!resp.restricted
  const policyByPeriod = new Map(resp.policies.map((p) => [p.period, p]))
  const usageByPeriod = new Map(resp.usage.map((u) => [u.period, u]))
  for (const row of periodRows) {
    // Editing different cycles is independent. Only replace the submitted draft.
    if (target && target !== row.period) continue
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

async function loadPeriods(target?: PeriodQuotaPeriod) {
  // 捕获当前轮次（loadAll 已自增 loadSeq）⇒ 旧轮次的迟到响应会被丢弃
  const seq = loadSeq
  if (!target) {
    periodsLoading.value = true
    loadedPeriods.value = false
    periodRestricted.value = false
  }
  periodsError.value = ''
  try {
    const resp = await getPeriodQuotas(props.scope, props.subjectKey)
    if (seq !== loadSeq) return
    applyPeriodsResponse(resp, target)
    loadedPeriods.value = true
  } catch (e: unknown) {
    if (seq !== loadSeq) return
    periodsError.value = surfaceError(e, { key: 'quotaUsage.loadFailed' })
  } finally {
    if (seq === loadSeq) periodsLoading.value = false
  }
}

async function savePeriod(row: PeriodRow) {
  if (!props.canManage || row.saving || row.deleting) return
  const seq = loadSeq
  if (!Number.isSafeInteger(row.limit) || Number(row.limit) < 0) {
    periodsError.value = t('scope.invalidLimit')
    return
  }
  row.saving = true
  periodsMsg.value = ''
  periodsError.value = ''
  try {
    const limit = Number(row.limit)
    await upsertPeriodQuota(props.scope, props.subjectKey, {
      period: row.period,
      limit_credits: limit,
      overage_policy: row.policy,
      enabled: row.enabled,
    })
    if (seq !== loadSeq) return
    periodsMsg.value = t('quotaUsage.periodUpdated')
    await loadPeriods(row.period)
  } catch (e: unknown) {
    if (seq === loadSeq) periodsError.value = surfaceError(e, { key: 'quotaUsage.periodSaveFailed' })
  } finally {
    row.saving = false
  }
}

async function removePeriod(row: PeriodRow) {
  if (!props.canManage || row.saving || row.deleting) return
  const seq = loadSeq
  const ok = await confirmDialog(t('quotaUsage.periodDeleteConfirm', {
    period: t(`quotaUsage.period.${row.period}`),
  }))
  if (!ok || seq !== loadSeq || !props.canManage) return
  row.deleting = true
  periodsMsg.value = ''
  periodsError.value = ''
  try {
    await deletePeriodQuota(props.scope, props.subjectKey, row.period)
    if (seq !== loadSeq) return
    periodsMsg.value = t('quotaUsage.periodDeleted')
    await loadPeriods(row.period)
  } catch (e: unknown) {
    if (seq === loadSeq) periodsError.value = surfaceError(e, { key: 'quotaUsage.periodDeleteFailed' })
  } finally {
    row.deleting = false
  }
}

function fmtUsage(u: number): string {
  return (u ?? 0).toLocaleString()
}

function fmtUtil(v: number): string {
  if (!Number.isFinite(v)) return '—'
  return `${v.toFixed(1)}%`
}

// ── ③ 用量查询 ───────────────────────────────────────────────────────
// 统一日历组件（2026-09-30 dateInputUnification 守卫）：默认「近 7 天」。
const usageRange = ref<KxDateRange>(makeDateRangePresets('date', ['last7d'])[0]!.resolve())
const usageStats = ref<UsageStats | undefined>(undefined)
const usageLoading = ref(false)
const usageError = ref('')
let usageSeq = 0

// Changing dates invalidates only usage. A concurrent wallet or policy save
// still belongs to the current subject and must be free to complete.
watch([() => usageRange.value.start, () => usageRange.value.end], () => {
  usageSeq++
  usageStats.value = undefined
  usageError.value = ''
  usageLoading.value = false
}, { flush: 'sync' })

async function queryUsage() {
  const seq = ++usageSeq
  usageLoading.value = true
  usageError.value = ''
  usageStats.value = undefined
  try {
    const opts: Parameters<typeof getUsageStats>[0] = {
      scope: props.scope,
      fresh: true,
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
    if (seq !== usageSeq) return
    usageStats.value = stats
  } catch (e: unknown) {
    if (seq !== usageSeq) return
    usageError.value = surfaceError(e, { key: 'quotaUsage.queryFailed' })
  } finally {
    if (seq === usageSeq) usageLoading.value = false
  }
}

// ★ 2026-12-24 12h 修订审计 FIX-11（★ P2：并发响应覆盖 ★）：
//   三个 loader 都是「await 后直接写共享 ref」，没有请求序号比对 ⇒ 快速切换
//   主体时，A 的慢响应可能晚于 B 的快响应落地 ⇒ 面板停在 A 的数据上。
//   ⇒ 单调递增的 loadSeq：每轮拉数自增，写入前校验「我还是最新那一轮」。
let loadSeq = 0

async function loadAll() {
  if (!props.subjectKey) return
  // 钱包和周期共享主体轮次，用量还需响应日期变化，单独编号。
  loadSeq += 1
  amount.value = ''
  fundMode.value = 'topup'
  walletSaving.value = false
  walletMsg.value = periodsMsg.value = ''
  wallet.value = null
  await Promise.all([loadWallet(), loadPeriods(), queryUsage()])
}

onBeforeUnmount(() => { loadSeq++; usageSeq++ })
watch(() => [props.scope, props.subjectKey, props.orgId, props.userId, props.tenantId, store.userInfo?.id], () => {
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
      <h3>{{ t('quotaUsage.walletTitle') }}
        <button class="btn btn-ghost btn-sm" data-testid="quota-refresh" :disabled="walletLoading || walletSaving || periodsLoading || periodRows.some(r => r.saving || r.deleting)" @click="loadAll">{{ t('sessionAnalytics.action.refresh') }}</button>
      </h3>
      <div v-if="walletError" class="alert alert-danger">{{ walletError }}</div>
      <div v-if="walletLoading" class="loading">{{ t('common.loading') }}</div>
      <template v-else>
        <dl v-if="loadedWallet" class="wallet-summary" data-testid="wallet-summary">
          <div>
            <dt>{{ t('quotaUsage.balanceLabel') }}</dt>
            <dd :class="{ 'wallet-negative': (wallet?.balance_credits ?? 0) < 0 }">{{ wallet?.balance_credits?.toLocaleString(locale) ?? '—' }}</dd>
          </div>
          <div>
            <dt>{{ t('quotaUsage.limitLabel') }}</dt>
            <dd>{{ wallet ? wallet.credit_limit_credits?.toLocaleString(locale) ?? t('quotaUsage.unlimited') : '—' }}</dd>
          </div>
          <div>
            <dt>{{ t('quotaUsage.policyLabel') }}</dt>
            <dd>{{ wallet?.credit_policy ? t(`scope.overage.${wallet.credit_policy}`) : '—' }}</dd>
          </div>
        </dl>
        <div v-if="canManage && loadedWallet" class="wallet-controls">
          <form v-if="canFund" class="deposit" data-testid="wallet-fund" @submit.prevent="fundWallet">
            <label>
              {{ t('quotaUsage.balanceLabel') }}
              <select v-model="fundMode" :disabled="walletSaving" data-testid="wallet-mode" @change="amount = ''">
                <option value="topup">{{ t('scope.topup') }}</option>
                <option value="adjust">{{ t('scope.setBalance') }}</option>
              </select>
            </label>
            <label>
              {{ fundMode === 'topup' ? t('scope.depositAmount') : t('scope.newBalance') }}
              <input v-model.number="amount" type="number" step="1" :min="fundMode === 'topup' ? 1 : undefined" required :disabled="walletSaving" data-testid="wallet-amount" />
            </label>
            <button class="btn btn-primary btn-sm" :disabled="walletSaving || invalidAmount" data-testid="wallet-submit">
              {{ fundMode === 'topup' ? t('scope.topup') : t('scope.setBalance') }}
            </button>
          </form>
          <form class="wallet-form wallet-policy" @submit.prevent="saveWallet">
            <label>
              {{ t('quotaUsage.limitLabel') }}
              <input
                v-model.number="editLimitValue"
                type="number"
                step="1"
                min="0"
                :disabled="editUnlimited" required data-testid="wallet-limit"
                placeholder="∞"
              />
            </label>
            <label class="inline-check">
              <input v-model="editUnlimited" type="checkbox" data-testid="wallet-unlimited" />
              {{ t('quotaUsage.limitUnlimited') }}
            </label>
            <div class="policy-actions">
              <label>
                {{ t('quotaUsage.policyLabel') }}
                <select v-model="editPolicy" data-testid="wallet-policy">
                  <option value="warn">{{ t('scope.overage.warn') }}</option>
                  <option value="block">{{ t('scope.overage.block') }}</option>
                </select>
              </label>
              <button type="submit" class="btn btn-primary btn-sm" :disabled="walletSaving">
                {{ walletSaving ? t('quotaUsage.saving') : t('common.save') }}
              </button>
            </div>
          </form>
        </div>
        <p v-if="walletMsg" role="status" class="ok-msg">{{ walletMsg }}</p>
        <p class="hint">{{ t('quotaUsage.walletHint') }}</p>
      </template>
    </section>

    <!-- ② 周期性额度 -->
    <section class="quota-section" data-testid="period-section">
      <h3>{{ t('quotaUsage.periodTitle') }}</h3>
      <p class="hint">{{ t('quotaUsage.periodHint') }}</p>
      <p v-if="periodRestricted" class="hint" data-testid="period-restricted">{{ t('scope.periodRestricted') }}</p>
      <div v-if="periodsError" class="alert alert-danger">{{ periodsError }}</div>
      <p v-if="periodsMsg" class="ok-msg">{{ periodsMsg }}</p>
      <div v-if="periodsLoading" class="loading">{{ t('common.loading') }}</div>
      <div v-else-if="loadedPeriods" class="wide">
      <table class="table period-table">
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
                v-if="canManage" :aria-label="[t(`quotaUsage.period.${row.period}`), t('quotaUsage.periodLimit')].join(' · ')"
                v-model.number="row.limit" :disabled="row.saving || row.deleting" :data-testid="`period-limit-${row.period}`"
                type="number"
                min="0"
                step="1"
                class="num-input"
                :placeholder="t('quotaUsage.unlimited')"
              />
              <span v-else class="mono">{{ row.limit == null ? '—' : fmtUsage(row.limit) }}</span>
            </td>
            <td>
              <div v-if="canManage" role="group" class="behavior" :aria-label="[t(`quotaUsage.period.${row.period}`), t('quotaUsage.overagePolicy')].join(' · ')">
                <button v-for="action in actions" :key="action" type="button"
                  :data-testid="`period-${action}-${row.period}`" :aria-pressed="row.policy === action"
                  :disabled="row.saving || row.deleting" @click="row.policy = action">
                  {{ t(`scope.overage.${action}`) }}
                </button>
              </div>
              <span v-else>{{ t(`scope.overage.${row.policy}`) }}</span>
            </td>
            <td>
              <input v-if="canManage" v-model="row.enabled" :disabled="row.saving || row.deleting" :data-testid="`period-enabled-${row.period}`" type="checkbox" :aria-label="[t(`quotaUsage.period.${row.period}`), t('quotaUsage.enabled')].join(' · ')" />
              <span v-else>{{ row.enabled ? t('quotaUsage.on') : t('quotaUsage.off') }}</span>
            </td>
            <td v-if="canManage" class="row-actions">
              <button class="btn btn-primary btn-sm" :data-testid="`period-save-${row.period}`" :disabled="row.saving || row.deleting" @click="savePeriod(row)">
                {{ row.saving ? t('quotaUsage.saving') : t('common.save') }}
              </button>
              <button
                v-if="row.configured"
                class="btn btn-ghost btn-sm"
                style="color: var(--danger)"
                :data-testid="`period-remove-${row.period}`" :disabled="row.deleting || row.saving"
                @click="removePeriod(row)"
              >
                {{ t('quotaUsage.deletePolicy') }}
              </button>
            </td>
          </tr>
        </tbody>
      </table>
      </div>
    </section>

    <slot />

    <!-- ③ 用量查询 -->
    <section class="quota-section" data-testid="usage-section">
      <h3>{{ t('quotaUsage.usageTitle') }} <span class="sub">{{ usageScopeLabel }}</span></h3>
      <div class="usage-filters">
        <KxDateRangePicker v-model="usageRange" :max-span-days="366" />
        <button class="btn btn-primary btn-sm" data-testid="usage-query" :disabled="usageLoading" @click="queryUsage">
          {{ usageLoading ? t('quotaUsage.querying') : t('quotaUsage.query') }}
        </button>
      </div>
      <div v-if="usageError" class="alert alert-danger">{{ usageError }}</div>
      <UsageStatsCard :stats="usageStats" :loading="usageLoading" />
    </section>
  </div>
</template>

<style scoped>
.behavior { display: inline-flex; padding: 3px; gap: 2px; border-radius: 8px; background: color-mix(in srgb, var(--muted) 12%, transparent); }
.behavior button { color: var(--muted); font: inherit; font-size: 13px; border: 0; background: transparent; padding: 6px 12px; min-height: 32px; border-radius: 6px; cursor: pointer; white-space: nowrap; }
.behavior button[aria-pressed=true] { color: var(--accent); font-weight: 650; background: var(--bg); box-shadow: 0 1px 3px color-mix(in srgb, var(--text) 16%, transparent); }
.behavior button:focus-visible { outline: 2px solid var(--accent); }
.behavior button:disabled { opacity: 0.6; cursor: default; }
.wallet-form input[type=checkbox], .wide input[type=checkbox] { width: auto; min-width: 16px; }

.quota-usage-panel { display: flex; flex-direction: column; gap: 16px; }
.wallet-controls { display: flex; align-items: end; flex-wrap: wrap; gap: 14px 32px; margin-bottom: 10px; }
.wallet-controls form, .wallet-controls label { min-width: 0; max-width: 100%; }
.wallet-controls select { width: fit-content; align-self: flex-start; min-width: 0; max-width: 100%; text-overflow: ellipsis; }
.wallet-controls input[type=number] { width: 14ch; min-width: 0; max-width: 100%; }
.wallet-controls .inline-check, .wallet-controls input[type=number], .wallet-controls select { min-height: 32px; }
.wide { max-width: 100%; overflow-x: auto; }
.quota-section {
  border: 1px solid var(--border);
  border-radius: 10px;
  background: var(--card);
  min-width: 0;
  padding: 16px;
}
.quota-section h3 { margin: 0 0 10px; font-size: 15px; display: flex; align-items: center; flex-wrap: wrap; justify-content: space-between; gap: 8px; }
.sub { font-size: 11px; color: var(--muted); font-weight: 400; }
.wallet-summary { display: flex; flex-wrap: wrap; gap: 12px; margin: 6px 0 16px; padding: 14px 0; border-block: 1px solid var(--border); }
.wallet-summary > div { flex: 1 1 auto; min-width: 4rem; max-width: 100%; }
.wallet-summary dt { color: var(--muted); font-size: 13px; }
.wallet-summary dd { margin: 4px 0 0; line-height: 1.3; font-weight: 650; font-variant-numeric: tabular-nums; font-size: 1.22rem; overflow-wrap: anywhere; }
.wallet-form, .deposit, .policy-actions { display: flex; max-width: 100%; min-width: 0; flex-wrap: wrap; gap: 8px; align-items: end; }
@media (max-width: 768px) {
  .wallet-controls .inline-check, .wallet-controls input[type=number], .wallet-controls select { min-height: 44px; }
}
.wallet-form label, .deposit label, .usage-filters label { display: flex; flex-direction: column; gap: 4px; font-size: 12px; color: var(--muted); }
.wallet-form label.inline-check { flex-direction: row; align-items: center; gap: 4px; }
.deposit input, .deposit select, .wallet-form input, .wallet-form select, .period-table input, .period-table select, .usage-filters input {
  padding: 6px 8px; border: 1px solid var(--border); border-radius: 6px;
  font-size: 13px; background: var(--bg); color: var(--text);
}
.num-input { width: 120px; min-width: 0; }
.hint { color: var(--muted); font-size: 12px; margin: 6px 0 10px; }
.ok-msg { font-size: 12px; color: var(--success); }
.period-table { width: 100%; }
.row-actions { white-space: nowrap; }
.row-actions button + button { margin-inline-start: 6px; }
.usage-filters { display: flex; flex-wrap: wrap; gap: 10px; align-items: end; margin-bottom: 10px; }
.mono { font-family: 'SF Mono', 'Fira Code', monospace; font-size: 12px; }
.wallet-negative { color: var(--danger); font-weight: 600; }
.badge { background: var(--border); color: var(--text); padding: 2px 6px; border-radius: 4px; font-size: 11px; margin-left: 4px; }
.badge-blue { background: var(--info-bg); color: var(--accent); }
.badge-green { background: var(--success-bg); color: var(--success); }
.loading { text-align: center; padding: 16px; color: var(--muted); }
.alert-danger { background: var(--danger-bg); color: var(--danger); padding: 8px 12px; border-radius: 6px; margin-bottom: 8px; font-size: 13px; }
</style>
