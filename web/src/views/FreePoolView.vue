<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { surfaceError } from '../i18n/errorSurface'
import { formatTimeOnly } from '../utils/datetime'
import { ref, onMounted, onUnmounted, computed, nextTick } from 'vue'
import {
  getFreePoolStatus,
  getFreePoolMethods,
  getFreePoolKeys,
  getFreePoolSignupHub,
  addFreePoolKey,
  registerFreeProvider,
  importFreePoolEnv,
  discoverFreePool,
  bridgeFreePoolOAuth,
  bootstrapFreePool,
  probeFreePoolCredential,
  quickEntryFreePool,
  createFreePoolTempEmail,
  pollFreePoolTempEmail,
  bulkRegisterFreePool,
  openFreePoolStream,
  type FreePoolStatusResponse,
  type FreePoolEntry,
  type FreePoolCatalogEntry,
  type FreePoolModelEntry,
  type FreePoolMethod,
  type FreePoolAuditRule,
  type FreePoolKeyEntry,
  type SignupHubResponse,
  type SignupPlatformEntry,
} from '../api'
import { useCredentialLabels } from '../composables/useCredentialLabels'
import { useActionMessage } from '../composables/useActionMessage'
// 2026-09-13 P3：页头/统计行收敛到 ui 组件（方案 §4.5.2/§4.5.3）
import PageHeader from '../components/ui/PageHeader.vue'
import StatsRow from '../components/ui/StatsRow.vue'
import StatCard from '../components/ui/StatCard.vue'
import ActionOverflowMenu from '../components/ui/ActionOverflowMenu.vue'
import { CaretBottom, CaretTop, Check, Key, Reading } from '@element-plus/icons-vue'

const { t } = useI18n()
// credentialDisplayName resolves credential id → human label; the composable
// keeps a Map<id,label> refreshed via loadCredentialLabels(), and falls back
// to "凭据 #ID" if the label is missing.
const { credentialDisplayName, loadCredentialLabels } = useCredentialLabels()


const poolData  = ref<FreePoolStatusResponse | null>(null)
const poolKeys  = ref<FreePoolKeyEntry[]>([])
const methodsData = ref<{ methods: FreePoolMethod[]; audit_rules: FreePoolAuditRule[]; scheduler: { interval_sec: number; last_result: Record<string, unknown> } } | null>(null)
const loading   = ref(false)
const syncing   = ref(false)
// 审计 R3#10：操作反馈条统一走 useActionMessage。
const { message, error, notifySuccess, notifyError, clear: clearActionMsg } = useActionMessage()
const modelQuery = ref('')
const activeTab = ref<'models' | 'providers' | 'catalog' | 'keys' | 'guide' | 'assistant'>('assistant')

// ── P0 UI 实时化 (2026-08-11) ──────────────────────────────────────────
// Auto-poll every 15s + SSE push on credential quota changes. Solves the
// "看不到有效的变化" problem: previously the page only loaded once on mount.
const POLL_INTERVAL_MS = 15_000
const fetchedAt = ref<number | null>(null) // unix ms of last successful load
const freshnessLabel = computed(() => {
  if (!fetchedAt.value) return ''
  const secs = Math.max(0, Math.round((Date.now() - fetchedAt.value) / 1000))
  // ★ 2026-10-26：原来这里硬编码中文「{n} 秒前」，任何语种都显示中文。
  if (secs < 60) return t('freePool.freshness.secondsAgo', { n: secs })
  const mins = Math.floor(secs / 60)
  return t('freePool.freshness.minutesAgo', { m: mins, s: secs % 60 })
})
// stale (>60s yellow, >5min red) drives the badge color.
const freshnessClass = computed(() => {
  if (!fetchedAt.value) return 'fresh-stale'
  const secs = (Date.now() - fetchedAt.value) / 1000
  if (secs > 300) return 'fresh-stale'
  if (secs > 60) return 'fresh-warn'
  return 'fresh-ok'
})
// Live "seconds ago" ticker so freshnessLabel updates without re-fetching.
const nowTick = ref(Date.now())
let pollTimer: ReturnType<typeof setInterval> | null = null
let tickTimer: ReturnType<typeof setInterval> | null = null
let closeStream: (() => void) | null = null
let liveBadge = ref(false) // pulses when an SSE event arrives

const showAddForm = ref(false)
const showKeyForm = ref(false)
const signupHub = ref<SignupHubResponse | null>(null)
const hubCategory = ref('all')
const hubQuery = ref('')

const quickEntry = ref({
  signup_url: '',
  base_url: '',
  api_key: '',
  display_name: '',
  catalog_code: '',
  source: 'signup',
  source_detail: '',
  platform_id: '',
})
const quickProbing = ref(false)
const quickSaving = ref(false)
const probeResult = ref<Record<string, unknown> | null>(null)
const showAdvancedOptions = ref(false)
const showGuidePanel = ref(false)
const quickEntryCard = ref<HTMLElement | null>(null)

const tempEmail = ref<{ address: string; password: string; token: string; web_url: string } | null>(null)
const tempEmailLoading = ref(false)
interface TempInboxMessage {
  id: string
  from?: string
  subject?: string
  intro?: string
  verificationCode?: string | null
}

const tempInbox = ref<TempInboxMessage[]>([])
const tempPolling = ref(false)
const keySubmitting = ref(false)
const newKey = ref({
  catalog_code: 'openrouter-free',
  api_key: '',
  source: 'signup',
  source_detail: '',
  label: '',
})
const submitting   = ref(false)
const newProvider = ref({
  catalog_code: '',
  display_name: '',
  base_url: '',
  protocol: 'openai-completions',
  api_key: '',
  models: '',
})

// ── P2 (2026-08-11): bulk multi-key import ──────────────────────────────
// Pools multiple keys of ONE upstream account into a single credential so the
// KeyRotator round-robins across them (amplifying free quota). Default mode
// "per_credential"; switch to "per_key" when keys belong to different accounts.
const showBulkForm = ref(false)
const bulkSubmitting = ref(false)
const bulkForm = ref({
  catalog_code: '',
  display_name: '',
  base_url: '',
  protocol: 'openai-completions',
  api_keys: '',
  models: '',
  bulk_mode: 'per_credential' as 'per_credential' | 'per_key',
})

const catalog = computed(() => poolData.value?.catalog ?? [])
const liveModels = computed(() => poolData.value?.models ?? [])

const filteredModels = computed(() => {
  const q = modelQuery.value.trim().toLowerCase()
  if (!q) return liveModels.value
  return liveModels.value.filter(m =>
    m.raw_model_name.toLowerCase().includes(q)
    || m.provider_name.toLowerCase().includes(q)
    || m.catalog_code.toLowerCase().includes(q),
  )
})

const routableModels = computed(() => liveModels.value.filter(m => m.routable))

const catalogSummary = computed(() => {
  const items = catalog.value
  const registered = items.filter(c => c.pool_registered).length
  const templateModels = items.reduce((n, c) => n + (c.model_count_template || 0), 0)
  return { total: items.length, registered, templateModels }
})

const hubPlatforms = computed(() => {
  const rows = signupHub.value?.platforms ?? []
  const q = hubQuery.value.trim().toLowerCase()
  return rows.filter(p => {
    if (hubCategory.value !== 'all' && p.category !== hubCategory.value) return false
    if (!q) return true
    return (
      p.name.toLowerCase().includes(q)
      || p.catalog_code.toLowerCase().includes(q)
      || p.notes.toLowerCase().includes(q)
      || (p.tags && p.tags.some(t => t.toLowerCase().includes(q)))
    )
  })
})

const hubCategories = computed(() => signupHub.value?.categories ?? [])

async function load() {
  loading.value = true
  try {
    const [status, methods, keysRes, hub] = await Promise.all([
      getFreePoolStatus(),
      getFreePoolMethods(),
      getFreePoolKeys(),
      getFreePoolSignupHub(),
    ])
    poolData.value = status
    methodsData.value = methods
    poolKeys.value = keysRes.keys
    signupHub.value = hub
    fetchedAt.value = Date.now()
  } catch (e: unknown) {
    notifyError(surfaceError(e, { key: 'freePool.loadFailed' }))
  } finally {
    loading.value = false
  }
}

async function runBootstrap() {
  syncing.value = true
  clearActionMsg()
  try {
    const res = await bootstrapFreePool()
    const mirror = (res.mirror as { registered?: number })?.registered ?? 0
    const discover = (res.discover as { registered?: number })?.registered ?? 0
    notifySuccess(t('freePool.error.bootstrapDone', { mirrors: mirror, discovered: discover }))
    await load()
  } catch (e: unknown) {
    notifyError(surfaceError(e, { key: 'freePool.bootstrapFailed' }))
  } finally {
    syncing.value = false
  }
}

async function runBridgeOAuth() {
  syncing.value = true
  clearActionMsg()
  try {
    const res = await bridgeFreePoolOAuth()
    notifySuccess(t('freePool.error.oauthBridgeDone', { n: res.registered ?? 0 }))
    await load()
  } catch (e: unknown) {
    notifyError(surfaceError(e, { key: 'freePool.oauthBridgeFailed' }))
  } finally {
    syncing.value = false
  }
}

async function runDiscover() {
  syncing.value = true
  clearActionMsg()
  try {
    const res = await discoverFreePool()
    notifySuccess(t('freePool.error.discoverDone', { n: res.registered ?? 0 }))
    await load()
  } catch (e: unknown) {
    notifyError(surfaceError(e, { key: 'freePool.discoverFailed' }))
  } finally {
    syncing.value = false
  }
}

async function runImportEnv() {
  syncing.value = true
  clearActionMsg()
  try {
    const res = await importFreePoolEnv()
    notifySuccess(t('freePool.error.importEnvDone', { n: res.registered ?? 0 }))
    await load()
  } catch (e: unknown) {
    notifyError(surfaceError(e, { key: 'freePool.importEnvFailed' }))
  } finally {
    syncing.value = false
  }
}

// ★ 2026-10-27 第 25 增量（动作区必须可扫读）：页头动作区从 9 个并列按钮
//   收到 4 个可见动作 —— ① 明面只留「刷新 / 写入 DB 凭据 / 添加 Provider」
//   ② 5 个低频动作收进「更多」溢出菜单（入口可见、项有标签 ⇒ 仍可被找到）
//   ③ 删掉「快速录入」：它与页面自己的 tab「注册助手」指向同一个视图
//      （`activeTab = 'assistant'`）⇒ 真冗余；三个表单各自的底栏本来就有
//      「关闭」按钮 ⇒ 关闭能力没有丢。
//   ⇒ 页头不再是一排等重的药丸。
const overflowItems = computed(() => [
  {
    key: 'bootstrap',
    label: syncing.value ? t('freePool.bootstrapSyncing') : t('freePool.bootstrap'),
    disabled: loading.value || syncing.value,
  },
  { key: 'bridge', label: t('freePool.bridgeOAuth'), disabled: loading.value || syncing.value },
  { key: 'importEnv', label: t('freePool.importEnv'), disabled: loading.value || syncing.value },
  { key: 'discover', label: t('freePool.discover'), disabled: loading.value || syncing.value },
  {
    key: 'bulk',
    label: showBulkForm.value ? t('freePool.collapseBulk') : t('freePool.bulkPool'),
  },
])

function onOverflowSelect(key: string) {
  if (key === 'bootstrap') void runBootstrap()
  else if (key === 'bridge') void runBridgeOAuth()
  else if (key === 'importEnv') void runImportEnv()
  else if (key === 'discover') void runDiscover()
  else if (key === 'bulk') showBulkForm.value = !showBulkForm.value
}

function useTemplate(tpl: FreePoolCatalogEntry) {
  newProvider.value.catalog_code = tpl.catalog_code
  newProvider.value.display_name = tpl.display_name
  newProvider.value.base_url = tpl.base_url
  newProvider.value.models = (tpl.models || []).join(',')
  showAddForm.value = true
}

function fillFromPlatform(p: SignupPlatformEntry) {
  quickEntry.value.platform_id = p.id
  quickEntry.value.signup_url = p.signup_url
  quickEntry.value.base_url = p.base_url
  quickEntry.value.catalog_code = p.catalog_code
  quickEntry.value.display_name = p.display_name
  quickEntry.value.source_detail = p.name
  activeTab.value = 'assistant'
  probeResult.value = null
  showAdvancedOptions.value = false

  // Scroll to the form and show a hint
  nextTick(() => {
    quickEntryCard.value?.scrollIntoView({ behavior: 'smooth', block: 'start' })
    notifySuccess(t('freePool.assistant.filledFromPlatform', { name: p.name }))
  })
}

function openUrl(url: string) {
  if (url) window.open(url, '_blank', 'noopener,noreferrer')
}

async function runQuickProbe() {
  if (!quickEntry.value.base_url.trim()) {
    notifyError(t('freePool.baseUrlRequired'))
    return
  }
  quickProbing.value = true
  clearActionMsg()
  try {
    const res = await probeFreePoolCredential({
      base_url: quickEntry.value.base_url.trim(),
      api_key: quickEntry.value.api_key.trim() || undefined,
    })
    probeResult.value = res.probe
    if (res.probe?.ok) {
      notifySuccess(t('freePool.error.probePassed', { status: res.probe.status_code, n: res.probe.model_count ?? 0 }))
    } else {
      notifyError(t('freePool.error.probeFailed', { reason: res.probe?.reason || res.probe?.error || t('freePool.probeFailedReason') }))
    }
  } catch (e: unknown) {
    notifyError(surfaceError(e, { key: 'freePool.error.probeFailedGeneric' }))
  } finally {
    quickProbing.value = false
  }
}

async function runQuickSave(probeFirst = true) {
  if (!quickEntry.value.base_url.trim()) {
    notifyError(t('freePool.baseUrlRequired'))
    return
  }
  quickSaving.value = true
  clearActionMsg()
  try {
    const res = await quickEntryFreePool({
      signup_url: quickEntry.value.signup_url || undefined,
      base_url: quickEntry.value.base_url.trim(),
      api_key: quickEntry.value.api_key.trim() || undefined,
      display_name: quickEntry.value.display_name || undefined,
      catalog_code: quickEntry.value.catalog_code || undefined,
      source: quickEntry.value.source,
      source_detail: quickEntry.value.source_detail || undefined,
      platform_id: quickEntry.value.platform_id || undefined,
      probe_first: probeFirst,
      save: true,
    })
    probeResult.value = res.probe ?? null
    if (res.status === 'ok') {
      notifySuccess(t('freePool.error.credentialSaved', {
        code: res.catalog_code,
        id: res.credential_id ? credentialDisplayName(res.credential_id) : t('freePool.credentialSavedPlaceholder'),
      }))
      quickEntry.value.api_key = ''
      await load()
    } else {
      notifyError(res.error || `${t('freePool.error.saveFailed')} (${res.status})`)
    }
  } catch (e: unknown) {
    notifyError(surfaceError(e, { key: 'freePool.saveFailed' }))
  } finally {
    quickSaving.value = false
  }
}

async function generateTempEmail() {
  tempEmailLoading.value = true
  notifyError('')
  try {
    const res = await createFreePoolTempEmail()
    if (!res.ok || !res.address) {
      notifyError(res.error || t('freePool.tempEmailFailed'))
      return
    }
    tempEmail.value = {
      address: res.address,
      password: res.password || '',
      token: res.token || '',
      web_url: res.web_url || 'https://mail.tm/en/',
    }
    tempInbox.value = []
    notifySuccess(t('freePool.error.tempEmailCreated', { address: res.address }))
  } catch (e: unknown) {
    notifyError(surfaceError(e, { key: 'freePool.tempEmailFailed' }))
  } finally {
    tempEmailLoading.value = false
  }
}

async function pollTempInbox() {
  if (!tempEmail.value?.token) return
  tempPolling.value = true
  try {
    const res = await pollFreePoolTempEmail(tempEmail.value.token)
    if (res.ok && res.messages) {
      // Auto-extract verification code; prefer subject over intro
      tempInbox.value = res.messages.map(m => ({
        ...m,
        verificationCode: extractVerificationCode(m.subject)
                        ?? extractVerificationCode(m.intro),
      }))
      notifySuccess(t('freePool.error.inboxCount', { n: res.total ?? res.messages.length }))
    } else {
      notifyError(res.error || t('freePool.fetchInboxFailed'))
    }
  } catch (e: unknown) {
    notifyError(surfaceError(e, { key: 'freePool.fetchInboxFailed' }))
  } finally {
    tempPolling.value = false
  }
}

// Extracts a likely verification code (4-8 digit number) from an email snippet.
// Prefer subject over intro to reduce false positives (dates, phone numbers).
// Returns null when nothing looks like a code, so the UI can hide the highlight.
function extractVerificationCode(text?: string): string | null {
  if (!text) return null
  const match = text.match(/\b\d{4,8}\b/)
  return match ? match[0] : null
}

async function copyText(text: string) {
  try {
    await navigator.clipboard.writeText(text)
    notifySuccess(t('freePool.copySuccess'))
  } catch {
    notifyError(t('freePool.copyFailed'))
  }
}

async function submitKey() {
  if (!newKey.value.catalog_code || (!newKey.value.api_key && newKey.value.source !== 'no_key')) {
    notifyError(t('freePool.catalogAndApiKeyRequired'))
    return
  }
  keySubmitting.value = true
  clearActionMsg()
  try {
    await addFreePoolKey({
      catalog_code: newKey.value.catalog_code,
      api_key: newKey.value.api_key,
      source: newKey.value.source,
      source_detail: newKey.value.source_detail || undefined,
      label: newKey.value.label || undefined,
    })
    notifySuccess(t('freePool.encryptedWriteSuccess'))
    showKeyForm.value = false
    newKey.value = { catalog_code: 'openrouter-free', api_key: '', source: 'signup', source_detail: '', label: '' }
    await load()
  } catch (e: unknown) {
    notifyError(surfaceError(e, { key: 'freePool.writeFailed' }))
  } finally {
    keySubmitting.value = false
  }
}

async function submitNew() {
  if (!newProvider.value.catalog_code || !newProvider.value.base_url) {
    notifyError(t('freePool.catalogAndBaseUrlRequired'))
    return
  }
  submitting.value = true
  clearActionMsg()
  try {
    const models = newProvider.value.models
      .split(',')
      .map(s => s.trim())
      .filter(Boolean)

    const res = await registerFreeProvider({
      catalog_code: newProvider.value.catalog_code,
      display_name: newProvider.value.display_name || newProvider.value.catalog_code,
      base_url: newProvider.value.base_url,
      protocol: newProvider.value.protocol,
      api_key: newProvider.value.api_key || undefined,
      models: models.length > 0 ? models : undefined,
    })
    notifySuccess(t('freePool.error.providerRegistered', { id: res.provider_id }))
    showAddForm.value = false
    newProvider.value = {
      catalog_code: '',
      display_name: '',
      base_url: '',
      protocol: 'openai-completions',
      api_key: '',
      models: '',
    }
    await load()
  } catch (e: unknown) {
    notifyError(surfaceError(e, { key: 'freePool.registerFailed' }))
  } finally {
    submitting.value = false
  }
}

async function submitBulk() {
  if (!bulkForm.value.catalog_code || !bulkForm.value.base_url) {
    notifyError(t('freePool.catalogAndBaseUrlRequired'))
    return
  }
  const apiKeys = bulkForm.value.api_keys
    .split(/[\n,]/)
    .map(s => s.trim())
    .filter(Boolean)
  if (apiKeys.length === 0) {
    notifyError(t('freePool.error.atLeastOneKey'))
    return
  }
  bulkSubmitting.value = true
  clearActionMsg()
  try {
    const models = bulkForm.value.models
      .split(',')
      .map(s => s.trim())
      .filter(Boolean)
    const res = await bulkRegisterFreePool({
      catalog_code: bulkForm.value.catalog_code,
      display_name: bulkForm.value.display_name || bulkForm.value.catalog_code,
      base_url: bulkForm.value.base_url,
      protocol: bulkForm.value.protocol,
      api_keys: apiKeys,
      models: models.length > 0 ? models : undefined,
      bulk_mode: bulkForm.value.bulk_mode,
    })
    if (res.bulk_mode === 'per_credential' && res.errors === 0) {
      notifySuccess(t('freePool.error.bulkDone', { n: res.total_keys }))
    } else {
      notifySuccess(t('freePool.error.bulkRegistered', { r: res.registered, t: res.total_keys, mode: res.bulk_mode }))
    }
    showBulkForm.value = false
    bulkForm.value = {
      catalog_code: '', display_name: '', base_url: '',
      protocol: 'openai-completions', api_keys: '', models: '',
      bulk_mode: 'per_credential',
    }
    await load()
  } catch (e: unknown) {
    notifyError(surfaceError(e, { key: 'freePool.registerFailed' }))
  } finally {
    bulkSubmitting.value = false
  }
}

function statusBadgeClass(entry: FreePoolEntry | FreePoolModelEntry): string {
  if (entry.credential_status !== 'active') return 'badge-red'
  if (entry.availability_state === 'rate_limited' || entry.availability_state === 'cooling' || entry.availability_state === 'unreachable') return 'badge-orange'
  const quota = entry.quota_state
  if (quota === 'exhausted' || quota === 'balance_exhausted') return 'badge-orange'
  if ('routable' in entry && !entry.routable) return 'badge-orange'
  return 'badge-green'
}

function statusLabel(entry: FreePoolEntry): string {
  if (entry.credential_status !== 'active') return t('freePool.disabled')
  if (entry.availability_state === 'rate_limited') return t('freePool.rateLimited')
  if (entry.availability_state === 'cooling') return t('freePool.cooling')
  if (entry.availability_state === 'unreachable') return t('freePool.unreachable')
  if (entry.quota_state === 'exhausted' || entry.quota_state === 'balance_exhausted') return t('freePool.quotaExhausted')
  return t('freePool.availableUnit')
}

function modelStatusLabel(m: FreePoolModelEntry): string {
  if (m.credential_status !== 'active') return t('freePool.disabled')
  if (!m.available) return t('freePool.modelClosed')
  if (!m.routable) return t('freePool.notRoutable')
  return t('freePool.routable')
}

function riskClass(risk: string): string {
  if (risk === 'high') return 'risk-high'
  if (risk === 'medium') return 'risk-medium'
  return 'risk-low'
}

function acquisitionLabel(mode: string): string {
  const map: Record<string, string> = {
    signup: t('freePool.signup'),
    env: t('freePool.env'),
    no_key: t('freePool.templateNoKey'),
    oauth: t('freePool.oauth'),
    mirrored: t('freePool.mirrored'),
    manual: t('freePool.manual'),
    discovered: t('freePool.discovered'),
  }
  return map[mode] || mode
}

function categoryLabel(id: string): string {
  const row = hubCategories.value.find(c => c.id === id)
  return row?.label || id
}

// ── Metric formatting helpers (P0 UI 实时化) ───────────────────────────
// Render runtime health fields now returned by /api/free-pool/status. All
// gracefully handle missing/zero data (URSM off or unobserved) → "–".

/** Quota progress 0..100 from used/total; null when total unknown. */
function quotaPct(m: FreePoolModelEntry): number | null {
  const total = m.quota_total ?? 0
  if (!total) return null
  const used = m.quota_used ?? 0
  return Math.min(100, Math.round((used / total) * 100))
}

/** CSS class for the quota bar based on fill + exhausted flag. */
function quotaBarClass(m: FreePoolModelEntry): string {
  if (m.quota_exhausted) return 'qbar-exhausted'
  const pct = quotaPct(m)
  if (pct === null) return 'qbar-unknown'
  if (pct >= 90) return 'qbar-high'
  if (pct >= 70) return 'qbar-mid'
  return 'qbar-ok'
}

/** Countdown to quota reset, e.g. "2h 14m"; '' when no reset time. */
function quotaResetCountdown(m: FreePoolModelEntry): string {
  if (!m.quota_reset_at) return ''
  const reset = new Date(m.quota_reset_at).getTime()
  if (!reset) return ''
  const diff = reset - nowTick.value
  if (diff <= 0) return t('freePool.imminent')
  const totalSec = Math.floor(diff / 1000)
  const h = Math.floor(totalSec / 3600)
  const mm = Math.floor((totalSec % 3600) / 60)
  if (h > 0) return `${h}h ${mm}m`
  if (mm > 0) return `${mm}m`
  return `${totalSec}s`
}

/** Countdown to cooling end; '' when not cooling. */
function coolingCountdown(m: FreePoolModelEntry): string {
  if (!m.cooling_until || m.circuit_state !== 'open') return ''
  const end = new Date(m.cooling_until).getTime()
  if (!end) return ''
  const diff = end - nowTick.value
  if (diff <= 0) return ''
  const totalSec = Math.floor(diff / 1000)
  if (totalSec >= 3600) return `${Math.floor(totalSec / 3600)}h`
  if (totalSec >= 60) return `${Math.floor(totalSec / 60)}m`
  return `${totalSec}s`
}

/** Success rate as a 0–100 integer string, or '–' when unobserved. */
function successRateLabel(m: FreePoolModelEntry): string {
  if (!m.success_rate || m.success_rate <= 0) return '–'
  return `${Math.round(m.success_rate * 100)}%`
}

/** p95 latency label, or '–' when unobserved. */
function latencyLabel(m: FreePoolModelEntry): string {
  if (!m.p95_latency_ms || m.p95_latency_ms <= 0) return '–'
  return `${m.p95_latency_ms}ms`
}

onMounted(() => {
  // Populate the label cache so credentialDisplayName() resolves to real
  // labels on first render (the composable is best-effort and self-caches).
  void loadCredentialLabels()
  load()

  // Auto-poll every 15s so the page reflects upstream changes (429 cooldowns,
  // quota resets) without manual refresh. Paused when the tab is hidden to
  // avoid wasted requests (visibilitychange fires on tab switch).
  pollTimer = setInterval(() => {
    if (document.hidden) return
    load()
  }, POLL_INTERVAL_MS)

  // 1s ticker so freshnessLabel / countdowns tick without re-fetching.
  tickTimer = setInterval(() => { nowTick.value = Date.now() }, 1000)

  // SSE: refresh immediately when a credential quota event arrives, so the
  // operator sees the change within ~1s instead of waiting up to 15s.
  // EventSource auto-reconnects (backend sends retry: 3000); we also fall
  // back to the 15s poll if the stream is unavailable (Redis off / network).
  try {
    closeStream = openFreePoolStream((env) => {
      if (env.type === 'heartbeat' || env.type === 'initial_data') return
      liveBadge.value = true
      setTimeout(() => { liveBadge.value = false }, 2000)
      load()
    })
  } catch {
    // EventSource unsupported / blocked — polling still covers us.
  }
})

onUnmounted(() => {
  if (pollTimer) { clearInterval(pollTimer); pollTimer = null }
  if (tickTimer) { clearInterval(tickTimer); tickTimer = null }
  if (closeStream) { closeStream(); closeStream = null }
})
</script>

<template>
  <div>
    <PageHeader :title="t('freePool.page.title')">
      <template #actions>
      <div style="display:flex;gap:8px;flex-wrap:wrap;align-items:center">
        <span
          class="freshness-badge"
          :class="[freshnessClass, { 'live-pulse': liveBadge }]"
          :title="fetchedAt ? formatTimeOnly(fetchedAt) : ''"
        >
          <span class="fresh-dot" aria-hidden="true"></span>
          {{ fetchedAt ? freshnessLabel : t('freePool.notLoaded') }}
        </span>
        <button class="btn btn-ghost" type="button" @click="load" :disabled="loading || syncing">{{ t('freePool.refresh') }}</button>
        <button class="btn" type="button" @click="showKeyForm = !showKeyForm">
          {{ showKeyForm ? t('freePool.hideKeyForm') : t('freePool.showKeyForm') }}
        </button>
        <button class="btn" type="button" @click="showAddForm = !showAddForm">
          {{ showAddForm ? t('freePool.hideKeyForm') : t('freePool.showAddForm') }}
        </button>
        <!-- ★ 第 25 增量：低频动作收进「更多」（5 项：一键建设 / OAuth 桥接 /
             导入环境变量 Key / 自动学习并注册 / 多 Key 批量池化）。
             ★ 「快速录入」已删：它与本页 tab「注册助手」指向同一个视图。 -->
        <ActionOverflowMenu :items="overflowItems" @select="onOverflowSelect" />
      </div>
      </template>
    </PageHeader>
    <p style="color:var(--muted);margin-bottom:16px">{{ t('freePool.page.desc') }}</p>

    <div v-if="error" class="alert alert-danger">{{ error }}</div>
    <div v-if="message" class="alert alert-success">{{ message }}</div>

    <StatsRow v-if="poolData" style="margin-bottom:16px">
      <StatCard :label="t('freePool.stats.routableModels')" :value="poolData.stats?.routable_models" tone="success" :sub="`/ ${poolData.stats?.free_models} offer`" />
      <StatCard :label="t('freePool.stats.availableProviders')" :value="poolData.stats?.available_providers" tone="success" :sub="`/ ${poolData.stats?.total_providers}`" />
      <StatCard :label="t('freePool.stats.templatesLinked')" :value="poolData.stats?.catalog_registered" :sub="`/ ${poolData.stats?.catalog_templates} ${t('freePool.stats.templatesUnit')}`" />
      <StatCard :label="t('freePool.stats.templateModels')" :value="catalogSummary.templateModels" :sub="t('freePool.stats.catalogKnown')" />
    </StatsRow>

    <div v-if="showKeyForm" class="card" style="margin-bottom:16px">
      <h3 style="margin-top:0">{{ t('freePool.keyForm.title') }}</h3>
      <p class="cell-muted" style="margin:0 0 12px">{{ t('freePool.keyForm.desc') }}</p>
      <div class="form-grid">
        <div class="form-item">
          <label>Catalog Code *</label>
          <select v-model="newKey.catalog_code" class="input">
            <option v-for="tpl in catalog" :key="tpl.catalog_code" :value="tpl.catalog_code">
              {{ tpl.display_name }} ({{ tpl.catalog_code }})
            </option>
          </select>
        </div>
        <div class="form-item">
          <label>{{ t('freePool.keyForm.source') }}</label>
          <select v-model="newKey.source" class="input">
            <option value="signup">{{ t('freePool.keyForm.sourceOptions.signup') }}</option>
            <option value="env">{{ t('freePool.keyForm.sourceOptions.env') }}</option>
            <option value="manual">{{ t('freePool.keyForm.sourceOptions.manual') }}</option>
            <option value="oauth">oauth</option>
            <option value="mirrored">mirrored</option>
          </select>
        </div>
        <div class="form-item" style="grid-column:1/-1">
          <label>API Key *</label>
          <input v-model="newKey.api_key" class="input" type="password" placeholder="sk-..." />
        </div>
        <div class="form-item">
          <label>{{ t('freePool.keyForm.sourceDetail') }}</label>
          <input v-model="newKey.source_detail" class="input" :placeholder="t('freePool.keyForm.sourceDetailPlaceholder')" />
        </div>
        <div class="form-item">
          <label>{{ t('freePool.keyForm.label') }}</label>
          <input v-model="newKey.label" class="input" :placeholder="t('freePool.keyForm.labelPlaceholder')" />
        </div>
      </div>
      <div class="form-actions">
        <button class="btn btn-primary" type="button" :disabled="keySubmitting" @click="submitKey">
          {{ keySubmitting ? t('freePool.submitting') : t('freePool.submit') }}
        </button>
        <button class="btn btn-ghost" type="button" @click="showKeyForm = false">{{ t('freePool.hideKeyForm') }}</button>
      </div>
    </div>

    <div v-if="showAddForm" class="card" style="margin-bottom:16px">
      <h3 style="margin-top:0">{{ t('freePool.providerForm.title') }}</h3>
      <div class="form-grid">
        <div class="form-item">
          <label>Catalog Code *</label>
          <input v-model="newProvider.catalog_code" class="input" :placeholder="t('freePool.providerForm.catalogCodePlaceholder')" />
        </div>
        <div class="form-item">
          <label>{{ t('freePool.providerForm.displayName') }}</label>
          <input v-model="newProvider.display_name" class="input" :placeholder="t('freePool.providerForm.displayNamePlaceholder')" />
        </div>
        <div class="form-item" style="grid-column: 1 / -1">
          <label>Base URL *</label>
          <input v-model="newProvider.base_url" class="input" placeholder="https://api.example.com/v1" />
        </div>
        <div class="form-item">
          <label>{{ t('freePool.providerForm.protocol') }}</label>
          <select v-model="newProvider.protocol" class="input">
            <option value="openai-completions">openai-completions</option>
            <option value="openai-responses">openai-responses</option>
            <option value="anthropic-messages">anthropic-messages</option>
          </select>
        </div>
        <div class="form-item">
          <label>API Key</label>
          <input v-model="newProvider.api_key" class="input" type="password" :placeholder="t('freePool.providerForm.apiKeyPlaceholder')" />
        </div>
        <div class="form-item" style="grid-column: 1 / -1">
          <label>{{ t('freePool.providerForm.models') }}</label>
          <input v-model="newProvider.models" class="input" :placeholder="t('freePool.providerForm.modelsPlaceholder')" />
        </div>
      </div>

      <div style="margin-top:16px">
        <h4 style="font-size:13px;margin-bottom:8px;color:var(--muted)">{{ t('freePool.providerForm.templatesTitle') }}</h4>
        <div style="display:flex;gap:8px;flex-wrap:wrap">
          <button
            v-for="tpl in catalog"
            :key="tpl.catalog_code"
            class="btn btn-ghost btn-sm"
            @click="useTemplate(tpl)"
            style="font-size:12px"
            :title="tpl.pool_registered ? t('freePool.templateInPool') : (tpl.env_configured ? t('freePool.templateEnvConfigured') : (tpl.needs_key ? t('freePool.templateNeedsKey') : t('freePool.templateNoKey')))"
          >
            {{ tpl.display_name }}<Check v-if="tpl.pool_registered" /><Key v-else-if="tpl.env_configured" />
          </button>
        </div>
      </div>

      <div class="form-actions" style="margin-top:16px">
        <button class="btn btn-primary" type="button" @click="submitNew" :disabled="submitting">
          {{ submitting ? t('freePool.submitting') : t('freePool.submit') }}
        </button>
        <button class="btn btn-ghost" type="button" @click="showAddForm = false" :disabled="submitting">{{ t('freePool.hideKeyForm') }}</button>
      </div>
    </div>

    <!-- P2 (2026-08-11): bulk multi-key pooling form -->
    <div v-if="showBulkForm" class="card" style="margin-bottom:16px">
      <h3 style="margin-top:0">{{ t('freePool.bulkPool') }}</h3>
      <p class="cell-muted" style="margin:0 0 12px">{{ t('freePool.bulkPoolDesc') }}</p>
      <div class="form-grid">
        <div class="form-item">
          <label>Catalog Code *</label>
          <input v-model="bulkForm.catalog_code" class="input" :placeholder="t('freePool.bulkCatalogPlaceholder')" />
        </div>
        <div class="form-item">
          <label>{{ t('freePool.providerForm.displayName') }}</label>
          <input v-model="bulkForm.display_name" class="input" :placeholder="t('freePool.bulkDisplayNamePlaceholder')" />
        </div>
        <div class="form-item" style="grid-column: 1 / -1">
          <label>Base URL *</label>
          <input v-model="bulkForm.base_url" class="input" placeholder="https://openrouter.ai/api/v1" />
        </div>
        <div class="form-item">
          <label>{{ t('freePool.providerForm.protocol') }}</label>
          <select v-model="bulkForm.protocol" class="input">
            <option value="openai-completions">openai-completions</option>
            <option value="openai-responses">openai-responses</option>
            <option value="anthropic-messages">anthropic-messages</option>
          </select>
        </div>
        <div class="form-item">
          <label>{{ t('freePool.bulkMode.label') }}</label>
          <select v-model="bulkForm.bulk_mode" class="input">
            <option value="per_credential">{{ t('freePool.bulkMode.perCredential') }}</option>
            <option value="per_key">{{ t('freePool.bulkMode.perKey') }}</option>
          </select>
        </div>
        <div class="form-item" style="grid-column: 1 / -1">
          <label>{{ t('freePool.bulkApiKeysLabel') }}</label>
          <textarea v-model="bulkForm.api_keys" class="input" rows="4"
            placeholder="sk-or-v1-aaa&#10;sk-or-v1-bbb&#10;sk-or-v1-ccc"></textarea>
        </div>
        <div class="form-item" style="grid-column: 1 / -1">
          <label>{{ t('freePool.providerForm.models') }}</label>
          <input v-model="bulkForm.models" class="input" :placeholder="t('freePool.bulkModelsPlaceholder')" />
        </div>
      </div>
      <div class="form-actions">
        <button class="btn btn-primary" type="button" @click="submitBulk" :disabled="bulkSubmitting">
          {{ bulkSubmitting ? t('freePool.submitting') : t('freePool.bulkPoolSubmit') }}
        </button>
        <button class="btn btn-ghost" type="button" @click="showBulkForm = false" :disabled="bulkSubmitting">{{ t('freePool.hideKeyForm') }}</button>
      </div>
    </div>

    <div v-if="loading" class="empty">{{ t('freePool.loading') }}</div>

    <template v-else-if="poolData">
      <div class="tab-bar" style="margin-bottom:16px">
        <button class="tab-btn" type="button" :class="{ active: activeTab === 'assistant' }" @click="activeTab = 'assistant'">
          {{ t('freePool.tab.assistant') }}
        </button>
        <button class="tab-btn" type="button" :class="{ active: activeTab === 'models' }" @click="activeTab = 'models'">
          {{ t('freePool.tab.models', { n: liveModels.length }) }}
        </button>
        <button class="tab-btn" type="button" :class="{ active: activeTab === 'providers' }" @click="activeTab = 'providers'">
          Provider ({{ poolData.pool.length }})
        </button>
        <button class="tab-btn" type="button" :class="{ active: activeTab === 'catalog' }" @click="activeTab = 'catalog'">
          {{ t('freePool.tab.catalog', { n: catalog.length }) }}
        </button>
        <button class="tab-btn" type="button" :class="{ active: activeTab === 'keys' }" @click="activeTab = 'keys'">
          {{ t('freePool.tab.keys', { n: poolKeys.length }) }}
        </button>
        <button class="tab-btn" type="button" :class="{ active: activeTab === 'guide' }" @click="activeTab = 'guide'">
          {{ t('freePool.tab.guide') }}
        </button>
      </div>

      <!-- Assistant tab -->
      <div v-if="activeTab === 'assistant'" class="assistant-layout">
        <div ref="quickEntryCard" class="card quick-entry-card">
          <h3 style="margin-top:0">{{ t('freePool.assistant.title') }}</h3>
          <p class="cell-muted" style="margin:0 0 12px">
            {{ t('freePool.assistant.desc') }}
          </p>
          <div class="form-grid">
            <div class="form-item" style="grid-column:1/-1">
              <label>Base URL *</label>
              <input v-model="quickEntry.base_url" class="input" placeholder="https://openrouter.ai/api/v1" />
            </div>
            <div class="form-item" style="grid-column:1/-1">
              <label>API Key</label>
              <input v-model="quickEntry.api_key" class="input" type="password" placeholder="sk-..." />
            </div>
          </div>

          <!-- Advanced options toggle -->
          <button
            class="btn btn-ghost btn-sm advanced-toggle"
            type="button"
            :aria-expanded="showAdvancedOptions"
            aria-controls="quick-entry-advanced-options"
            @click="showAdvancedOptions = !showAdvancedOptions"
          >
            {{ showAdvancedOptions ? t('freePool.assistant.hideAdvanced') : t('freePool.assistant.showAdvanced') }}
            <span class="chevron" aria-hidden="true"><CaretTop v-if="showAdvancedOptions" /><CaretBottom v-else /></span>
          </button>

          <!-- Advanced options (collapsible) -->
          <div
            v-show="showAdvancedOptions"
            id="quick-entry-advanced-options"
            class="form-grid"
            style="margin-top:12px"
          >
            <div class="form-item" style="grid-column:1/-1">
              <label>{{ t('freePool.assistant.signupUrl') }}</label>
              <input v-model="quickEntry.signup_url" class="input" placeholder="https://openrouter.ai/signup" />
            </div>
            <div class="form-item">
              <label>Catalog Code</label>
              <input v-model="quickEntry.catalog_code" class="input" :placeholder="t('freePool.assistant.catalogCodePlaceholder')" />
            </div>
            <div class="form-item">
              <label>{{ t('freePool.assistant.displayName') }}</label>
              <input v-model="quickEntry.display_name" class="input" :placeholder="t('freePool.assistant.displayNamePlaceholder')" />
            </div>
            <div class="form-item">
              <label>{{ t('freePool.assistant.source') }}</label>
              <select v-model="quickEntry.source" class="input">
                <option value="signup">{{ t('freePool.assistant.sourceOptions.signup') }}</option>
                <option value="manual">{{ t('freePool.assistant.sourceOptions.manual') }}</option>
                <option value="env">env</option>
                <option value="discovered">discovered</option>
              </select>
            </div>
            <div class="form-item">
              <label>{{ t('freePool.assistant.sourceDetail') }}</label>
              <input v-model="quickEntry.source_detail" class="input" :placeholder="t('freePool.assistant.sourceDetailPlaceholder')" />
            </div>
          </div>

          <div v-if="probeResult" class="probe-box">
            <strong>{{ t('freePool.assistant.probeResult') }}</strong>
            <pre>{{ JSON.stringify(probeResult, null, 2) }}</pre>
          </div>
          <div class="form-actions">
            <button class="btn btn-ghost" type="button" :disabled="quickProbing || quickSaving" @click="runQuickProbe">
              {{ quickProbing ? t('freePool.probeOnlyLoading') : t('freePool.probeOnly') }}
            </button>
            <button class="btn btn-primary" type="button" :disabled="quickProbing || quickSaving" @click="runQuickSave(true)">
              {{ quickSaving ? t('freePool.probeAndSaveLoading') : t('freePool.probeAndSave') }}
            </button>
            <button
              v-if="quickEntry.signup_url"
              type="button"
              class="btn btn-ghost"
              @click="openUrl(quickEntry.signup_url)"
            >{{ t('freePool.assistant.openSignup') }}</button>
          </div>
        </div>

        <div class="card">
          <h3 style="margin-top:0">{{ t('freePool.assistant.tempEmailTitle') }}</h3>
          <p class="cell-muted" style="margin:0 0 12px">
            {{ t('freePool.assistant.tempEmailDesc') }}
          </p>
          <div style="display:flex;gap:8px;flex-wrap:wrap;margin-bottom:12px">
            <button class="btn btn-primary" type="button" :disabled="tempEmailLoading" @click="generateTempEmail">
              {{ tempEmailLoading ? t('freePool.generateTempEmailLoading') : t('freePool.generateTempEmail') }}
            </button>
            <button
              v-if="tempEmail"
              type="button"
              class="btn btn-ghost"
              :disabled="tempPolling"
              @click="pollTempInbox"
            >{{ tempPolling ? t('freePool.refreshInboxLoading') : t('freePool.refreshInbox') }}</button>
            <button v-if="tempEmail" type="button" class="btn btn-ghost" @click="openUrl(tempEmail.web_url)">{{ t('freePool.assistant.openMailTm') }}</button>
          </div>
          <div v-if="tempEmail" class="temp-email-box">
            <div class="temp-row">
              <span class="cell-muted">{{ t('freePool.assistant.address') }}</span>
              <code>{{ tempEmail.address }}</code>
              <button class="btn btn-ghost btn-sm" type="button" @click="copyText(tempEmail.address)">
                {{ t('freePool.assistant.copy') }}
              </button>
            </div>
            <div class="temp-row">
              <span class="cell-muted">{{ t('freePool.assistant.password') }}</span>
              <code>{{ tempEmail.password }}</code>
              <button class="btn btn-ghost btn-sm" type="button" @click="copyText(tempEmail.password)">
                {{ t('freePool.assistant.copy') }}
              </button>
            </div>
          </div>
          <ul v-if="tempInbox.length" class="inbox-list">
            <li v-for="m in tempInbox" :key="m.id" class="inbox-item">
              <div class="inbox-header">
                <strong>{{ m.subject || t('freePool.noSubject') }}</strong>
                <span class="cell-muted">{{ m.from }}</span>
              </div>
              <div class="cell-muted inbox-intro">{{ m.intro }}</div>

              <!-- Verification code highlight -->
              <div v-if="m.verificationCode" class="verification-code-box">
                <span class="verification-label">{{ t('freePool.assistant.verificationCode') }}</span>
                <button
                  type="button"
                  class="verification-code"
                  :aria-label="`${t('freePool.assistant.verificationCode')}: ${m.verificationCode} - ${t('freePool.assistant.clickToCopy')}`"
                  @click="copyText(m.verificationCode)"
                >{{ m.verificationCode }}</button>
                <button class="btn btn-ghost btn-sm" type="button" @click="copyText(m.verificationCode)">
                  {{ t('freePool.assistant.copy') }}
                </button>
              </div>
            </li>
          </ul>
          <div v-if="signupHub" class="tool-links" style="margin-top:16px">
            <span class="cell-muted">{{ t('freePool.assistant.otherTools') }}</span>
            <button
              v-for="t in signupHub.tools.filter(x => x.tool_type === 'temp_email' && !x.builtin)"
              :key="t.id"
              type="button"
              class="btn btn-ghost btn-sm"
              @click="openUrl(t.url)"
            >{{ t.name }}</button>
          </div>
        </div>

        <!-- 2026-10-28 第 31 增量：原来是 <div class="card platform-hub"> ——
             一张白卡里套着 15 张 platform-card（DESIGN.md §6「卡片套卡片永远不对」）。
             ⇒ 外层降级为「标题 + 内容区」，platform-card 直接落在页面底上。 -->
        <div class="platform-hub">
          <div class="section-header">
            <div>
              <h3 style="margin:0">{{ t('freePool.assistant.hubTitle') }}</h3>
              <p class="cell-muted" style="margin:4px 0 0">{{ t('freePool.assistant.hubDesc') }}</p>
            </div>
            <input v-model="hubQuery" class="input search-input" :placeholder="t('freePool.assistant.searchPlaceholder')" />
          </div>
          <div class="hub-filters">
            <button
              type="button"
              class="tab-btn btn-sm"
              :class="{ active: hubCategory === 'all' }"
              @click="hubCategory = 'all'"
            >{{ t('freePool.assistant.filterAll') }}</button>
            <button
              v-for="cat in hubCategories"
              :key="cat.id"
              type="button"
              class="tab-btn btn-sm"
              :class="{ active: hubCategory === cat.id }"
              @click="hubCategory = cat.id"
            >{{ cat.label }}</button>
          </div>
          <div class="platform-grid">
            <div v-for="p in hubPlatforms" :key="p.id" class="platform-card">
              <div class="platform-head">
                <strong>{{ p.name }}</strong>
                <span class="badge" :class="p.pool_registered ? 'badge-green' : 'badge-gray'">
                  {{ p.pool_registered ? t('freePool.registered') : t('freePool.notRegistered') }}
                </span>
              </div>
              <div class="cell-muted">{{ categoryLabel(p.category) }} · {{ p.difficulty }}</div>
              <code class="model-code" style="display:block;margin:4px 0">{{ p.base_url }}</code>
              <p v-if="p.notes" class="cell-muted" style="margin:0 0 8px">{{ p.notes }}</p>
              <div v-if="p.models_hint" class="cell-muted">{{ t('freePool.assistant.modelsLabel') }} {{ p.models_hint }}</div>
              <div v-if="p.tags && p.tags.length" class="tag-row">
                <span v-for="tag in p.tags" :key="tag" class="model-tag template">{{ tag }}</span>
              </div>
              <div class="platform-actions">
                <button class="btn btn-ghost btn-sm" type="button" @click="fillFromPlatform(p)">{{ t('freePool.assistant.fillForm') }}</button>
                <button class="btn btn-ghost btn-sm" type="button" @click="openUrl(p.signup_url)">{{ t('freePool.assistant.openSignup2') }}</button>
                <button
                  v-if="p.api_key_url && p.api_key_url !== p.signup_url"
                  type="button"
                  class="btn btn-ghost btn-sm"
                  @click="openUrl(p.api_key_url)"
                >{{ t('freePool.assistant.getKey') }}</button>
              </div>
            </div>
          </div>
          <div v-if="signupHub?.workflow?.length" style="margin-top:16px">
            <h4 style="margin-bottom:8px">{{ t('freePool.assistant.recommendedWorkflow') }}</h4>
            <ol class="guide-steps">
              <li v-for="step in signupHub.workflow" :key="step.step">
                <strong>{{ step.title }}</strong> — {{ step.detail }}
              </li>
            </ol>
          </div>
        </div>

        <!-- Operation guide collapsible panel -->
        <div class="guide-panel-wrapper">
          <button
            class="guide-panel-toggle"
            type="button"
            :aria-expanded="showGuidePanel"
            aria-controls="free-pool-guide-panel-content"
            @click="showGuidePanel = !showGuidePanel"
          >
            <div class="toggle-left">
              <span class="guide-icon" aria-hidden="true"><Reading /></span>
              <div>
                <strong>{{ t('freePool.assistant.guidePanelTitle') }}</strong>
                <div class="cell-muted">{{ t('freePool.assistant.guidePanelDesc') }}</div>
              </div>
            </div>
            <span class="chevron" aria-hidden="true"><CaretTop v-if="showGuidePanel" /><CaretBottom v-else /></span>
          </button>

          <div
            v-show="showGuidePanel"
            id="free-pool-guide-panel-content"
            class="guide-panel-content"
          >
            <!-- 快速开始 -->
            <section class="guide-section">
              <h4>{{ t('freePool.guide.quickStartTitle') }}</h4>
              <ol class="guide-steps-detail">
                <li>
                  <strong>{{ t('freePool.guide.step1') }}</strong>
                  <p>{{ t('freePool.guide.step1Detail') }}</p>
                </li>
                <li>
                  <strong>{{ t('freePool.guide.step2') }}</strong>
                  <p>{{ t('freePool.guide.step2Detail') }}</p>
                </li>
                <li>
                  <strong>{{ t('freePool.guide.step3') }}</strong>
                  <p>{{ t('freePool.guide.step3Detail') }}</p>
                </li>
                <li>
                  <strong>{{ t('freePool.guide.step4') }}</strong>
                  <p>{{ t('freePool.guide.step4Detail') }}</p>
                </li>
                <li>
                  <strong>{{ t('freePool.guide.step5') }}</strong>
                  <p>{{ t('freePool.guide.step5Detail') }}</p>
                </li>
              </ol>
            </section>

            <!-- 常见问题 -->
            <section class="guide-section">
              <h4>{{ t('freePool.guide.troubleshooting') }}</h4>
              <dl class="troubleshooting-list">
                <dt>{{ t('freePool.guide.issue1') }}</dt>
                <dd>{{ t('freePool.guide.issue1Solution') }}</dd>

                <dt>{{ t('freePool.guide.issue2') }}</dt>
                <dd>{{ t('freePool.guide.issue2Solution') }}</dd>

                <dt>{{ t('freePool.guide.issue3') }}</dt>
                <dd>{{ t('freePool.guide.issue3Solution') }}</dd>
              </dl>
            </section>
          </div>
        </div>
      </div>

      <!-- Models tab -->
      <div v-if="activeTab === 'models'" class="card">
        <div class="section-header">
          <div>
            <h3 style="margin:0">{{ t('freePool.models.title') }}</h3>
            <p class="cell-muted" style="margin:4px 0 0">
              {{ t('freePool.models.desc', { n: routableModels.length }) }}
            </p>
          </div>
          <input v-model="modelQuery" class="input search-input" :placeholder="t('freePool.models.searchPlaceholder')" />
        </div>

        <div v-if="filteredModels.length === 0" class="empty">{{ t('freePool.models.empty') }}</div>
        <table v-else>
          <thead>
            <tr>
              <th>{{ t('freePool.models.colName') }}</th>
              <th>Provider</th>
              <th>{{ t('freePool.models.colQuotaToday') }}</th>
              <th>{{ t('freePool.models.colHealth') }}</th>
              <th>{{ t('freePool.models.colStatus') }}</th>
              <th>{{ t('freePool.models.colCredential') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="m in filteredModels" :key="m.offer_id">
              <td>
                <code class="model-code">{{ m.raw_model_name }}</code>
                <div v-if="m.standardized_name && m.standardized_name !== m.raw_model_name" class="cell-muted">
                  {{ t('freePool.models.standardName') }}{{ m.standardized_name }}
                </div>
                <div class="cell-muted">T{{ m.routing_tier }} · <code style="font-size:11px">{{ m.catalog_code }}</code></div>
              </td>
              <td>{{ m.provider_name }}</td>
              <td class="quota-cell">
                <!-- Quota bar: only shown when quota_total is known -->
                <div v-if="quotaPct(m) !== null" class="qbar" :class="quotaBarClass(m)">
                  <div class="qbar-fill" :style="{ width: quotaPct(m) + '%' }"></div>
                  <span class="qbar-text">{{ m.quota_used }} / {{ m.quota_total }}</span>
                </div>
                <span v-else class="cell-muted">–</span>
                <div v-if="m.quota_exhausted && quotaResetCountdown(m)" class="cell-muted qbar-reset">
                  ⟳ {{ quotaResetCountdown(m) }}
                </div>
                <div v-else-if="m.quota_exhausted" class="cell-muted qbar-reset">{{ t('freePool.status.quotaExhausted') }}</div>
              </td>
              <td class="health-cell">
                <div class="health-row">
                  <span class="health-pill" :class="m.success_rate && m.success_rate >= 0.95 ? 'hp-ok' : (m.success_rate && m.success_rate < 0.8 ? 'hp-bad' : 'hp-mid')">
                    {{ successRateLabel(m) }}
                  </span>
                  <span class="health-pill" :title="t('freePool.p95Latency')">{{ latencyLabel(m) }}</span>
                </div>
                <div v-if="(m.consecutive_failures ?? 0) > 0" class="cell-muted fail-streak">
                  {{ t('freePool.models.consecutiveFailures', { n: m.consecutive_failures }) }}
                </div>
                <div v-if="coolingCountdown(m)" class="cell-muted cooling-tag">
                  ❄ {{ t('freePool.status.cooling') }} {{ coolingCountdown(m) }}
                </div>
              </td>
              <td>
                <span class="badge" :class="statusBadgeClass(m)">{{ modelStatusLabel(m) }}</span>
              </td>
              <td>
                <div class="cell-muted">{{ m.credential_label }}</div>
                <div class="cell-muted">{{ credentialDisplayName(m.credential_id) }}</div>
              </td>
            </tr>
          </tbody>
        </table>
      </div>

      <!-- Providers tab -->
      <div v-if="activeTab === 'providers'" class="card">
        <h3 style="margin-top:0">{{ t('freePool.providers.title') }}</h3>
        <div v-if="poolData.pool.length === 0" class="empty">{{ t('freePool.providers.empty') }}</div>
        <table v-else>
          <thead>
            <tr>
              <th>{{ t('freePool.providers.colCatalogName') }}</th>
              <th>{{ t('freePool.providers.colCredential') }}</th>
              <th>{{ t('freePool.providers.colStatus') }}</th>
              <th>{{ t('freePool.providers.colModels') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="entry in poolData.pool" :key="entry.credential_id">
              <td>
                <code style="font-size:11px">{{ entry.catalog_code }}</code>
                <div>{{ entry.provider_name }}</div>
              </td>
              <td>
                <div>
                  {{ entry.credential_label }}
                  <span
                    v-if="(entry.key_count ?? 1) > 1"
                    class="key-count-badge"
                    :title="t('freePool.keyCountRotated', { n: entry.key_count })"
                  >🔑 ×{{ entry.key_count }}</span>
                </div>
                <div class="cell-muted">{{ credentialDisplayName(entry.credential_id) }} · {{ entry.availability_state || t('freePool.ready') }}</div>
              </td>
              <td>
                <span class="badge" :class="statusBadgeClass(entry)">{{ statusLabel(entry) }}</span>
              </td>
              <td>
                <div v-if="entry.models && entry.models.length" class="model-tags">
                  <span
                    v-for="m in entry.models"
                    :key="m.offer_id"
                    class="model-tag"
                    :class="{ routable: m.routable, dim: !m.available }"
                    :title="m.routable ? t('freePool.routable') : t('freePool.notRoutable')"
                  >{{ m.raw_model_name }}</span>
                </div>
                <div v-else class="cell-muted">{{ t('freePool.providers.noModels') }}</div>
                <div class="cell-muted">{{ t('freePool.providers.freeUnit') }} {{ entry.free_offers }} / {{ t('freePool.providers.availableUnit') }} {{ entry.available_offers }}</div>
              </td>
            </tr>
          </tbody>
        </table>
      </div>

      <!-- Catalog tab -->
      <div v-if="activeTab === 'catalog'" class="card">
        <h3 style="margin-top:0">{{ t('freePool.catalog.title') }}</h3>
        <p class="cell-muted" style="margin-top:0;margin-bottom:16px">
          {{ t('freePool.catalog.desc') }}
        </p>
        <table>
          <thead>
            <tr>
              <th>Provider</th>
              <th>{{ t('freePool.catalog.colInPool') }}</th>
              <th>{{ t('freePool.catalog.colAcquisition') }}</th>
              <th>{{ t('freePool.catalog.colTemplateModels') }}</th>
              <th>{{ t('freePool.catalog.colLiveModels') }}</th>
              <th>{{ t('freePool.catalog.colActions') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="tpl in catalog" :key="tpl.catalog_code">
              <td>
                <div>{{ tpl.display_name }}</div>
                <code style="font-size:11px">{{ tpl.catalog_code }}</code>
                <div class="cell-muted">{{ tpl.base_url }}</div>
              </td>
              <td>
                <span class="badge" :class="tpl.pool_registered ? 'badge-green' : 'badge-gray'">
                  {{ tpl.pool_registered ? t('freePool.registered') : t('freePool.notRegistered') }}
                </span>
                <div v-if="tpl.env_configured" class="cell-muted">{{ t('freePool.catalog.envConfigured') }}</div>
              </td>
              <td>
                <span class="acq-pill">{{ acquisitionLabel(tpl.acquisition_mode) }}</span>
                <div v-if="tpl.needs_key && tpl.env_vars && tpl.env_vars.length" class="cell-muted">
                  {{ tpl.env_vars.join(' / ') }}
                </div>
                <div v-if="tpl.rpm_limit" class="cell-muted">~{{ tpl.rpm_limit }} RPM</div>
              </td>
              <td>
                <div class="model-tags">
                  <span v-for="name in (tpl.models || [])" :key="name" class="model-tag template">{{ name }}</span>
                </div>
              </td>
              <td>
                <div v-if="tpl.live_models && tpl.live_models.length" class="model-tags">
                  <span v-for="name in tpl.live_models" :key="name" class="model-tag routable">{{ name }}</span>
                </div>
                <span v-else class="cell-muted">—</span>
              </td>
              <td>
                <a v-if="tpl.signup_url" :href="tpl.signup_url" target="_blank" rel="noopener" class="btn btn-ghost btn-sm">{{ t('freePool.catalog.signup') }}</a>
                <button class="btn btn-ghost btn-sm" @click="useTemplate(tpl)">{{ t('freePool.catalog.fillForm') }}</button>
              </td>
            </tr>
          </tbody>
        </table>
      </div>

      <!-- Keys tab -->
      <div v-if="activeTab === 'keys'" class="card">
        <h3 style="margin-top:0">{{ t('freePool.keys.title') }}</h3>
        <p class="cell-muted" style="margin:0 0 12px">
          {{ t('freePool.keys.desc') }}
        </p>
        <table v-if="poolKeys.length">
          <thead>
            <tr>
              <th>Provider</th>
              <th>{{ t('freePool.keys.colKeyMasked') }}</th>
              <th>{{ t('freePool.keys.colSource') }}</th>
              <th>{{ t('freePool.keys.colDetail') }}</th>
              <th>{{ t('freePool.keys.colStatus') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="k in poolKeys" :key="k.credential_id">
              <td>
                <div>{{ k.provider_name }}</div>
                <code style="font-size:11px">{{ k.catalog_code }}</code>
                <div class="cell-muted">{{ credentialDisplayName(k.credential_id) }} · {{ k.credential_label }}</div>
              </td>
              <td><code class="model-code">{{ k.key_masked || (k.has_secret ? '***' : t('freePool.noKey')) }}</code></td>
              <td><span class="acq-pill">{{ acquisitionLabel(k.acquisition_source || 'manual') }}</span></td>
              <td class="cell-muted">{{ k.acquisition_detail || t('freePool.credentialSavedPlaceholder') }}</td>
              <td>
                <span class="badge" :class="k.credential_status === 'active' ? 'badge-green' : 'badge-gray'">
                  {{ k.credential_status }}
                </span>
                <div class="cell-muted">{{ k.availability_state }}</div>
              </td>
            </tr>
          </tbody>
        </table>
        <div v-else class="empty">{{ t('freePool.keys.empty') }}</div>
      </div>

      <!-- Guide tab -->
      <div v-if="activeTab === 'guide' && methodsData" class="card">
        <h3 style="margin-top:0">{{ t('freePool.guide.title') }}</h3>
        <p class="cell-muted" style="margin-top:0;margin-bottom:16px">{{ t('freePool.guide.desc', { n: Math.round(methodsData.scheduler.interval_sec / 60) }) }}</p>
        <div class="guide-grid">
          <div v-for="m in methodsData.methods" :key="m.mode" class="guide-card">
            <div class="guide-head">
              <strong>{{ m.title }}</strong>
              <span class="acq-pill" :class="riskClass(m.risk)">{{ acquisitionLabel(m.mode) }}</span>
            </div>
            <p class="cell-muted">{{ m.summary }}</p>
            <ol class="guide-steps">
              <li v-for="(step, i) in m.steps" :key="i">{{ step }}</li>
            </ol>
            <div class="cell-muted">{{ m.automated ? t('freePool.automated') : t('freePool.manual') }} · {{ t('freePool.guide.riskLabel') }} {{ m.risk }}</div>
          </div>
        </div>
        <h4 style="margin:24px 0 12px">{{ t('freePool.guide.auditTitle') }}</h4>
        <table>
          <thead>
            <tr><th>{{ t('freePool.guide.auditColRule') }}</th><th>{{ t('freePool.guide.auditColStatus') }}</th><th>{{ t('freePool.guide.auditColDetail') }}</th></tr>
          </thead>
          <tbody>
            <tr v-for="rule in methodsData.audit_rules" :key="rule.id">
              <td>{{ rule.title }}</td>
              <td><span class="badge badge-green">{{ rule.status }}</span></td>
              <td class="cell-muted">{{ rule.detail }}</td>
            </tr>
          </tbody>
        </table>
        <div v-if="methodsData.scheduler.last_result && Object.keys(methodsData.scheduler.last_result).length" style="margin-top:16px">
          <h4 style="margin-bottom:8px">{{ t('freePool.guide.lastRunTitle') }}</h4>
          <pre class="discovery-log">{{ JSON.stringify(methodsData.scheduler.last_result, null, 2) }}</pre>
        </div>
      </div>
    </template>
  </div>
</template>

<style scoped>
.cell-muted { color: var(--muted); font-size: 11px; margin-top: 3px; }


.form-grid {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 12px;
}
@media (max-width: 640px) {
  .form-grid {
    grid-template-columns: 1fr;
  }
}
.form-actions {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  margin-top: 12px;
}
.form-item select {
  align-self: flex-start;
  width: auto;
  max-width: 100%;
}
.form-item {
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.form-item label {
  font-size: 12px;
  font-weight: 600;
  color: var(--muted);
}

.advanced-toggle {
  margin-top: 8px;
  font-size: 12px;
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 4px 8px;
}
.chevron {
  font-size: 10px;
  transition: transform 0.2s var(--kx-motion-ease-out);
}

.tab-bar { display: flex; gap: 8px; flex-wrap: wrap; }
.tab-btn {
  border: 1px solid var(--border);
  background: var(--bg-subtle, var(--card));
  color: var(--text);
  padding: 8px 12px;
  border-radius: 8px;
  cursor: pointer;
  font-size: 13px;
  transition: background .15s var(--kx-motion-ease-out), color .15s var(--kx-motion-ease-out);
}
.tab-btn:hover:not(.active) {
  border-color: var(--accent);
  color: var(--accent-h);
}
.tab-btn.active {
  background: var(--accent);
  color: var(--on-primary);
  border-color: transparent;
}

.section-header {
  display: flex;
  justify-content: space-between;
  align-items: flex-start;
  gap: 12px;
  margin-bottom: 16px;
  flex-wrap: wrap;
}
.search-input { max-width: 280px; min-width: 200px; }

.model-code { font-size: 12px; font-weight: 600; color: var(--accent-h); }
.model-tags { display: flex; flex-wrap: wrap; gap: 4px; }
.model-tag {
  display: inline-block;
  font-size: 11px;
  padding: 2px 8px;
  border-radius: 999px;
  background: var(--neutral-bg);
  color: var(--text);
  border: 1px solid var(--border);
}
.model-tag.routable {
  background: var(--success-bg);
  border-color: var(--success-bd);
  color: var(--success);
}
.model-tag.template {
  background: color-mix(in srgb, var(--accent) 12%, transparent);
  border-color: color-mix(in srgb, var(--accent) 35%, transparent);
  color: var(--accent-h);
}
.model-tag.dim { opacity: 0.45; }

.tier-pill {
  font-size: 11px;
  font-weight: 700;
  padding: 2px 8px;
  border-radius: 6px;
  background: var(--warning-bg);
  color: var(--warning);
}
.acq-pill {
  font-size: 11px;
  padding: 2px 8px;
  border-radius: 6px;
  background: var(--neutral-bg);
  color: var(--text);
}
.acq-pill.risk-high { color: var(--danger); background: var(--danger-bg); }
.acq-pill.risk-medium { color: var(--warning); background: var(--warning-bg); }
.acq-pill.risk-low { color: var(--success); background: var(--success-bg); }

.guide-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(min(280px, 100%), 1fr));
  gap: 12px;
}
.guide-card {
  border: 1px solid var(--border);
  border-radius: var(--radius);
  padding: 12px;
  background: var(--bg-subtle, var(--bg));
}
.guide-head {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 8px;
  margin-bottom: 8px;
}
.guide-steps {
  margin: 8px 0 8px 16px;
  font-size: 12px;
  color: var(--text);
}
.guide-steps-detail {
  margin: 0 0 0 16px;
  padding: 0;
}
.guide-steps-detail li {
  margin-bottom: 12px;
  line-height: 1.6;
}
.guide-steps-detail li strong {
  display: block;
  margin-bottom: 4px;
  color: var(--text);
}
.guide-steps-detail li p {
  margin: 0;
  color: var(--muted);
  font-size: 13px;
}
.discovery-log {
  font-size: 11px;
  padding: 12px;
  border-radius: var(--radius);
  background: var(--bg);
  border: 1px solid var(--border);
  color: var(--muted);
  overflow-x: auto;
  max-height: 240px;
}

.badge-orange { background: var(--warning-bg); color: var(--warning); }
.badge-gray { background: var(--neutral-bg); color: var(--muted); }

.assistant-layout {
  display: flex;
  flex-direction: column;
  gap: 16px;
}
.platform-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(min(280px, 100%), 1fr));
  gap: 12px;
  margin-top: 12px;
}
.platform-card {
  border: 1px solid var(--border);
  border-radius: var(--radius);
  padding: 12px;
  background: var(--bg-subtle, var(--bg));
}
.platform-head {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 8px;
  margin-bottom: 4px;
}
.platform-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
  margin-top: 8px;
}
.hub-filters {
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
}
.btn-sm { font-size: 12px; padding: 4px 8px; }
.tag-row { display: flex; flex-wrap: wrap; gap: 4px; margin-top: 4px; }
.probe-box {
  margin-top: 12px;
  padding: 8px;
  border-radius: var(--radius);
  border: 1px solid var(--border);
  background: var(--bg);
}
.probe-box pre {
  font-size: 11px;
  margin: 8px 0 0;
  overflow-x: auto;
  max-height: 120px;
  color: var(--muted);
}
.temp-email-box {
  border: 1px solid var(--border);
  border-radius: var(--radius);
  padding: 8px;
  background: var(--bg-subtle, var(--bg));
}
.temp-row {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  margin-bottom: 4px;
}
.temp-row code { font-size: 12px; word-break: break-all; }
.inbox-list {
  margin: 12px 0 0;
  padding: 0;
  list-style: none;
  border: 1px solid var(--border);
  border-radius: var(--radius);
}
.inbox-item {
  padding: 12px;
  border-bottom: 1px solid var(--border);
}
.inbox-item:last-child {
  border-bottom: none;
}
.inbox-header {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 8px;
  margin-bottom: 4px;
  flex-wrap: wrap;
}
.inbox-intro {
  font-size: 12px;
  margin-bottom: 8px;
}
.verification-code-box {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 8px 12px;
  background: color-mix(in srgb, var(--success) 14%, transparent);
  border: 1px solid var(--success-bd);
  border-radius: 6px;
  margin-top: 8px;
  flex-wrap: wrap;
}
.verification-label {
  font-size: 11px;
  color: var(--muted);
}
.verification-code {
  font-size: 16px;
  font-weight: 700;
  letter-spacing: 2px;
  color: var(--success);
  cursor: pointer;
  padding: 4px 8px;
  border-radius: 4px;
  background: var(--success-bg);
  border: 1px solid transparent;
  font-family: inherit;
}
.verification-code:hover {
  background: var(--success-bd);
}
.verification-code:focus-visible {
  outline: 2px solid var(--accent);
  outline-offset: 2px;
  border-color: var(--accent);
}
.tool-links { display: flex; align-items: center; gap: 4px; flex-wrap: wrap; }

.guide-panel-wrapper {
  margin-top: 24px;
  border: 1px solid var(--border);
  border-radius: var(--radius);
  overflow: hidden;
}
.guide-panel-toggle {
  width: 100%;
  display: flex;
  justify-content: space-between;
  align-items: center;
  padding: 16px;
  background: var(--card);
  border: none;
  cursor: pointer;
  transition: background 0.2s var(--kx-motion-ease-out);
}
.guide-panel-toggle:hover {
  background: var(--bg-subtle, var(--bg));
}
.toggle-left {
  display: flex;
  align-items: center;
  gap: 12px;
  text-align: left;
}
.guide-icon {
  font-size: 24px;
}
.guide-panel-content {
  padding: 16px;
  background: var(--bg-subtle, var(--bg));
  border-top: 1px solid var(--border);
}
.guide-section {
  margin-bottom: 24px;
}
.guide-section:last-child {
  margin-bottom: 0;
}
.guide-section h4 {
  margin: 0 0 12px;
  font-size: 16px;
  color: var(--text);
}
.troubleshooting-list {
  margin: 0;
}
.troubleshooting-list dt {
  font-weight: 600;
  margin-bottom: 4px;
  color: var(--text);
}
.troubleshooting-list dd {
  margin: 0 0 12px 0;
  color: var(--muted);
  font-size: 13px;
}

/* ── P0 UI 实时化 styles (2026-08-11) ─────────────────────────────────── */

/* Freshness badge — shows data age, color-coded by staleness. */
.freshness-badge {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font-size: 11px;
  padding: 4px 8px;
  border-radius: 999px;
  border: 1px solid var(--border);
  background: var(--bg-subtle, var(--card));
  color: var(--muted);
  white-space: nowrap;
}
.fresh-dot {
  width: 8px;
  height: 8px;
  border-radius: 50%;
  background: currentColor;
  flex-shrink: 0;
}
.fresh-ok { color: var(--success); border-color: var(--success-bd); }
.fresh-warn { color: var(--warning); border-color: var(--warning-bd); }
.fresh-stale { color: var(--danger); border-color: var(--danger-bd); }
/* Live pulse: briefly highlights when an SSE event arrives. */
.live-pulse {
  animation: livePulse 0.6s var(--kx-motion-ease-out);
  border-color: var(--accent);
  color: var(--accent-h);
}
@keyframes livePulse {
  0% { box-shadow: 0 0 0 0 rgba(var(--accent-rgb, 63, 120, 255), .5); }
  100% { box-shadow: 0 0 0 8px rgba(var(--accent-rgb, 63, 120, 255), 0); }
}

/* Quota progress bar — used/total with color by fill level. */
.qbar {
  position: relative;
  min-width: 110px;
  height: 18px;
  border-radius: 9px;
  background: var(--neutral-bg);
  overflow: hidden;
  border: 1px solid var(--border);
}
.qbar-fill {
  height: 100%;
  border-radius: 9px 0 0 9px;
  transition: width 0.4s var(--kx-motion-ease-out);
}
.qbar-ok .qbar-fill { background: var(--success-bd); }
.qbar-mid .qbar-fill { background: var(--warning-bd); }
.qbar-high .qbar-fill { background: var(--danger-bd); }
.qbar-exhausted .qbar-fill { background: color-mix(in srgb, var(--danger) 12%, transparent); }
.qbar-unknown .qbar-fill { background: var(--neutral-bd); }
.qbar-text {
  position: absolute;
  inset: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  font-size: 11px;
  font-weight: 600;
  color: var(--text);
  text-shadow: 0 0 2px var(--bg);
}
.qbar-reset { font-size: 11px; margin-top: 3px; }

/* Health pills — success rate + latency. */
.health-cell { min-width: 120px; }
.health-row { display: flex; gap: 4px; flex-wrap: wrap; }
.health-pill {
  font-size: 11px;
  padding: 2px 4px;
  border-radius: 4px;
  background: var(--neutral-bg);
  color: var(--text);
  border: 1px solid var(--border);
}
.hp-ok { color: var(--success); background: var(--success-bg); border-color: var(--success-bd); }
.hp-bad { color: var(--danger); background: var(--danger-bg); border-color: var(--danger-bd); }
.hp-mid { color: var(--warning); background: var(--warning-bg); border-color: var(--warning-bd); }
.fail-streak { color: var(--danger); font-size: 11px; margin-top: 3px; }
.cooling-tag { color: var(--warning); font-size: 11px; margin-top: 2px; }
.quota-cell { min-width: 130px; }

/* P2 (2026-08-11): multi-key pooling badge — shown when a credential pools
   more than one key for rotation (amplifies one account's free quota). */
.key-count-badge {
  display: inline-block;
  font-size: 11px;
  font-weight: 700;
  padding: 1px 8px;
  margin-left: 4px;
  border-radius: 999px;
  background: color-mix(in srgb, var(--accent) 15%, transparent);
  border: 1px solid color-mix(in srgb, var(--accent) 40%, transparent);
  color: var(--accent-h);
  vertical-align: middle;
  white-space: nowrap;
  cursor: help;
}

/* ── 2026-10-27 第 17 增量（AI 痕迹门 V3）：图标尺寸 ──
   element-plus 图标是裸 <svg viewBox="0 0 1024 1024">，**不带 width/height**
   ⇒ 浏览器按包含块宽度渲染（会撑爆布局）⇒ 必须显式定尺寸。
   尺寸沿用原字形的 font-size 观感（字形墨迹 ≈ 0.7em）。 */
.guide-icon > svg { width: 20px; height: 20px; }

/* ── 2026-10-27 第 17 增量（AI 痕迹门 V3 · 插值形态）：图标尺寸 ──
   element-plus 图标是裸 <svg viewBox="0 0 1024 1024">，**不带 width/height**
   ⇒ 浏览器按包含块宽度渲染（会撑爆布局）⇒ 必须显式定尺寸。 */
.btn.btn-ghost.btn-sm > svg { width: 11px; height: 11px; }
.chevron > svg { width: 10px; height: 10px; }

/* 2026-10-27 第 26 增量：空间移动的 reduced-motion 路径（impeccable animate.md:77）。
   颜色 / 透明度反馈保留（那是「有意义的状态变化」），只把**空间移动**停下来。 */
@media (prefers-reduced-motion: reduce) {
  .chevron { transition: none; }
}
</style>
