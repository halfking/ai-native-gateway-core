<script setup lang="ts">
import { ref, computed, watch } from 'vue'
import { surfaceError } from '../../i18n/errorSurface'
import { useI18n } from 'vue-i18n'
import { useFormat } from '../../i18n/useFormat'
import { parseLocalMinute } from '../../utils/datetime'
import { ElMessage } from 'element-plus'
import {
  updateCredential, deleteCredential, checkCredential,
  addCredential,
  setCredentialManualDisabled, setDefaultProbeModel, pickDefaultProbeModel,
  resetCredentialAvailability, resetCredentialQuota, forceRecoverCredential,
  CREDENTIAL_LIFECYCLE_STATUSES, updateCredentialLifecycle, resetCredentialFpSlots,
  releaseCredentialFpSlot,
  getCredentialFpSlotStats, type FpSlotStats,
  type CredentialLifecycleStatus, type ProviderCredential, type CredentialStatus,
  getCredentialModels, type ModelOffer,
  revealUnifiedCredentialKey,
  setUnifiedCredentialKey,
  refreshCredentialBalance, type RefreshBalanceResponse,
} from '../../api'
import { isSuperAdmin, isProviderConsoleView } from '../../store'
import { sortByName } from '../../utils/sortByName'
import { rpmLimitForPatch } from './credLimitInput'
import FpSlotVisualizer from '../../components/FpSlotVisualizer.vue'
import CredentialStatusBar from '../../components/CredentialStatusBar.vue'
import CredentialKeyField from '../../components/CredentialKeyField.vue'
import CredentialModelsPanel from './CredentialModelsPanel.vue'
import KxDatePicker from '../../components/ui/KxDatePicker.vue'
import { confirmDialog } from '../../composables/useConfirmDialog'
import { Clock, Refresh } from '@element-plus/icons-vue'

const { t: td } = useI18n()
const pd = (k: string, params?: Record<string, unknown>): string =>
  td(`providerDetail.${k}` as never, params as never)
// pr reads the shared providers.* namespace (migration 721 balance keys,
// defined once in locales/*/providers.ts and reused by both drawers).
const pr = (k: string): string => td(`providers.${k}` as never) as string
const { fmtDateTime } = useFormat()

const props = defineProps<{
  provider: any
  creds: ProviderCredential[]
}>()

// 2026-10-03：按名称排序（老板要求的「有名称的列表按名称排，便于查找」）。
// creds 是 prop，不能就地排序（会改到父组件的数据），所以走派生 computed。
// 键取 label 优先、name 兜底 —— 跟 KeysView / TenantsView 的口径一致。
// 刻意不排的相邻 tab：LogsTab / ProbeHistoryTab / ErrorDetailTab 是事件流，
// 时间倒序才是正确默认，按名称排会把「最近发生了什么」这个线索抹掉。
const credsByName = computed(() =>
  sortByName(props.creds, (a, b) => a.id - b.id, ['label', 'name']),
)
// 2026-07-03: `refresh` triggers a full parent reload (loading state +
// component unmount), which silently destroys the open drawer. Use
// `silentRefresh` for inline edits that must keep the drawer mounted —
// plan type, immediate probe check, manual disable toggle, lifecycle
// change, default probe model pick — so the operator can keep working
// without losing context or half-typed fields.
const emit = defineEmits<{ refresh: []; silentRefresh: []; openErrorDetail: [credentialId: number] }>()

// 2026-09-04: default 租户 tenant_admin 进入本页时为只读 + 凭据 API Key
// 轮换（后端 ProviderConsoleMiddleware 同口径）：除「修改」API Key 外，
// 抽屉内全部编辑控件禁用/隐藏，写接口对其 403。
const canManageCreds = computed(() => isSuperAdmin())
const canManageCredentialSecrets = computed(() => isProviderConsoleView())

const selected = ref<ProviderCredential | null>(null)
const drawerTab = ref<'info' | 'models'>('info')
watch(() => selected.value?.id, () => { drawerTab.value = 'info' })
const saving = ref(false)
const checking = ref(false)
const saveMsg = ref('')
const checkMsg = ref('')

// 2026-08-31 hzx-2 round-5: cached cmb list for the default-probe-model
// <select>. Loaded once per drawer open so toggling between the info and
// models tab does not refetch. Cleared on close.
const drawerModels = ref<ModelOffer[]>([])
const drawerModelsLoading = ref(false)
async function loadDrawerModels() {
  if (!selected.value) {
    drawerModels.value = []
    return
  }
  drawerModelsLoading.value = true
  try {
    drawerModels.value = await getCredentialModels(props.provider.id, selected.value.id)
  } catch (e: unknown) {
    drawerModels.value = []
    // Best-effort: surface only as console; the UI falls back to free-text
    // input when drawerModels is empty, which is a strictly safer state
    // than showing a stale select.
    // eslint-disable-next-line no-console
    console.warn('load drawer models failed', e)
  } finally {
    drawerModelsLoading.value = false
  }
}

// probeModelOptions: routable bindings under this credential, projected
// to the value the probe layer actually consumes —
// COALESCE(outbound_model_name, raw_model_name), i.e. the PROVIDER-facing
// name the probe request sends verbatim. standardized_name is kept in the
// label for readability. Skips admin_protected and unavailable rows so
// the operator cannot accidentally pin a model that's already been
// retired by the probe path. Value projection matches
// modelcatalog.AutoFillDefaultProbeModel / bg/shared_pick.go — keep the
// three in sync (a standardized_name value here would 404 on NIM-style
// vendors whose raw name carries a "z-ai/..." prefix).
const probeModelOptions = computed(() =>
  drawerModels.value
    .filter(m => m.available && !m.admin_protected)
    .map(m => {
      const value = (m.outbound_model_name && m.outbound_model_name.trim() !== '')
        ? m.outbound_model_name
        : m.raw_model_name
      const std = (m.standardized_name && m.standardized_name.trim() !== '') ? m.standardized_name : ''
      const label = (std && std !== value) ? `${std}  (${value})` : value
      return { value, label, offer: m }
    })
    // Dedup by value: two cmb rows may share the same probe-facing name
    // (e.g. one via canonical_id backfill, one via direct). Show each
    // value only once to avoid confusing the operator.
    .filter((opt, idx, arr) => arr.findIndex(o => o.value === opt.value) === idx)
)
// probeModelHasOptions: true when the operator can pick from a list.
// Drives the <select> vs <input> branching in the template.
const probeModelHasOptions = computed(() => probeModelOptions.value.length > 0)

// selectedDefaultModel: staging value for the inline picker. Synced to
// selected.default_probe_model on drawer open so the operator sees the
// current value immediately; reset on close. The Save button calls
// setDefaultModel() which compares against selected.default_probe_model
// before issuing the PATCH (no-op when unchanged).
const selectedDefaultModel = ref<string>('')
watch(() => selected.value?.id, (id) => {
  selectedDefaultModel.value = selected.value?.default_probe_model ?? ''
})
// saveMsgKind tags the latest saveMsg so the UI can apply a targeted
// style (e.g. red row for constraint violations) without parsing the
// message string. Set alongside saveMsg in formatCredentialError callers.
const saveMsgKind = ref<string>('')
// saveMsgRejectCtx holds the structured error.context from the latest
// PATCH rejection so the "恢复到建议值" button can pre-fill the form
// with the values the server says would have worked. Cleared on open
// and after each successful save.
const saveMsgRejectCtx = ref<{
  attempted_concurrency?: number | null
  attempted_fp_slot?: number | null
  current_concurrency?: number | null
  current_fp_slot?: number | null
} | null>(null)

const showAddCred = ref(false)
const addCredKey = ref('')
const addCredLabel = ref('')
// Add-modal concurrency / fp-slot fields. Defaults mirror the server-side
// handler (admin/provider_credential.go addCredential) and the
// auto_set_fp_slot_limit trigger (migration 039) so the form shows a
// usable starting point that satisfies credentials_fp_slot_vs_concurrency.
const DEFAULT_CONCURRENCY = 10
const DEFAULT_FP_SLOT = 20
const addCredConcurrency = ref<number | null>(DEFAULT_CONCURRENCY)
const addCredFpSlot = ref<number | null>(DEFAULT_FP_SLOT)
// Set to true once the user manually edits the fp-slot input. While false,
// the fp-slot value tracks the auto-computed default (max(1, floor(concurrency/4)))
// so changing concurrency also updates fp-slot. Once the user has "taken
// control" of the field, we respect their override and stop auto-syncing.
const addCredFpSlotTouched = ref(false)
const addCredSaving = ref(false)
const addCredErr = ref('')
const addCredErrKind = ref<string>('')
// addCredRejectCtx captures the structured error.context from a
// constraint-rejection 400, so the "恢复到建议值" button can pre-fill
// the input with the values the server says would have worked. Cleared
// whenever the user starts a new attempt.
const addCredRejectCtx = ref<{
  attempted_concurrency?: number | null
  attempted_fp_slot?: number | null
  current_concurrency?: number | null
  current_fp_slot?: number | null
} | null>(null)

// Auto-computed fp-slot hint based on the current concurrency input. Mirrors
// the auto_set_fp_slot_limit trigger: GREATEST(1, concurrency_limit / 4).
function autoFpSlot(concurrency: number | null | undefined): number {
  if (concurrency == null || concurrency <= 0) return DEFAULT_FP_SLOT
  return Math.max(1, Math.floor(concurrency / 4))
}
const addCredFpSlotHint = computed(() => autoFpSlot(addCredConcurrency.value))

// When the concurrency input changes, keep fp-slot in sync unless the user
// has explicitly edited it. Watch deep to also catch clears-to-empty.
watch(addCredConcurrency, () => {
  if (!addCredFpSlotTouched.value) {
    addCredFpSlot.value = addCredFpSlotHint.value
  }
})

// Edit-side: same auto-suggest behavior for the credentials drawer. The
// `selected` object is a deep-cloned ProviderCredential bound to many
// fields, so we drive the auto-update with a per-credential touched flag
// that resets whenever the drawer opens a different credential. While
// untouched, changing concurrency also re-derives fp_slot_limit (even from
// null/unlimited) so the form always shows a sensible value. The user can
// override the field manually; once they do, the watcher stops syncing.
const selectedFpSlotTouched = ref(false)
const selectedFpSlotHint = computed(() =>
  selected.value ? autoFpSlot(selected.value.concurrency_limit) : DEFAULT_FP_SLOT,
)
watch(
  () => selected.value?.concurrency_limit,
  () => {
    if (selected.value && !selectedFpSlotTouched.value) {
      selected.value.fp_slot_limit = selectedFpSlotHint.value
    }
  },
)

const fpSlotStats = ref<FpSlotStats | null>(null)
const fpSlotStatsLoading = ref(false)

// 2026-12-28: pacing-mode visibility. The backend rejects
// concurrency_mode='rpm_and_concurrent' unless BOTH rpm_limit and
// concurrency_limit are > 0, so the RPM input is shown for the two
// RPM-bearing modes and the concurrency input stays visible for the two
// concurrency-bearing modes.
const usesRPMLimit = computed(() => {
  const mode = selected.value?.concurrency_mode
  return mode === 'rpm' || mode === 'rpm_and_concurrent'
})
const usesTPMLimit = computed(() => selected.value?.concurrency_mode === 'tpm')

const statuses = computed<Array<{ value: CredentialStatus; label: string }>>(() => [
  { value: 'active', label: pd('creds.statuses.active') },
  { value: 'cooling', label: pd('creds.statuses.cooling') },
  { value: 'degraded', label: pd('creds.statuses.degraded') },
  { value: 'quarantine', label: pd('creds.statuses.quarantine') },
  { value: 'quota_expired', label: pd('creds.statuses.quotaExpired') },
  { value: 'disabled', label: pd('creds.statuses.disabled') },
])

const lifecycleStatuses = computed(() => CREDENTIAL_LIFECYCLE_STATUSES.map((value) => ({
  value,
  label: pd(`creds.lifecycleLabel.${value}`),
})))

// v735: route-side plan type. Empty string means "no plan" (DB NULL).
// The empty option is rendered first so users see "unset" as the
// default state for credentials that have never been assigned a plan.
// Order roughly tracks "most common → least common" so the dropdown
// is scannable for routine operations on /providers/14.
const planTypes = computed(() => [
  { value: '', label: pd('creds.planTypeUnset') },
  { value: 'token', label: pd('creds.planTypes.token') },
  { value: 'token_plan', label: pd('creds.planTypes.tokenPlan') },
  { value: 'code_plan', label: pd('creds.planTypes.codePlan') },
  { value: 'agent_plan', label: pd('creds.planTypes.agentPlan') },
  { value: 'monthly', label: pd('creds.planTypes.monthly') },
  { value: 'free', label: pd('creds.planTypes.free') },
])

// 845: routing domain for media vs chat credential isolation.
const routingScopes = computed(() => [
  { value: 'all', label: pd('creds.routingScopes.all') },
  { value: 'chat_only', label: pd('creds.routingScopes.chatOnly') },
  { value: 'media_only', label: pd('creds.routingScopes.mediaOnly') },
])

function routingScopeBadge(scope?: string | null): string {
  if (scope === 'media_only') return 'badge-amber'
  if (scope === 'chat_only') return 'badge-green'
  return 'badge-gray'
}

function routingScopeLabel(scope?: string | null): string {
  if (scope === 'media_only') return pd('creds.routingScopes.mediaOnlyShort')
  if (scope === 'chat_only') return pd('creds.routingScopes.chatOnlyShort')
  return pd('creds.routingScopes.allShort')
}

function statusBadge(s: string, manualDisabled?: boolean) {
  if (manualDisabled) return 'badge-red'
  if (s === 'active') return 'badge-green'
  if (s === 'disabled' || s === 'quota_expired' || s === 'quarantine') return 'badge-red'
  if (s === 'cooling' || s === 'degraded') return 'badge-amber'
  return 'badge-gray'
}

function statusLabel(s: string, manualDisabled?: boolean) {
  if (manualDisabled) return pd('creds.manualDisabledSuffix')
  return s
}

function healthBadge(s?: string | null) {
  if (s === 'healthy') return 'badge-green'
  if (s === 'warning') return 'badge-amber'
  if (s === 'unreachable') return 'badge-red'
  return 'badge-gray'
}

function healthLabel(s?: string | null) {
  if (s === 'healthy') return pd('creds.health.healthy')
  if (s === 'warning') return pd('creds.health.warning')
  if (s === 'unreachable') return pd('creds.health.unreachable')
  if (s === 'error') return pd('creds.health.error')
  return pd('creds.health.untested')
}

const credentialStatusLabels = computed(() => ({
  active: pd('creds.statuses.active'),
  cooling: pd('creds.statuses.cooling'),
  degraded: pd('creds.statuses.degraded'),
  rate_limited: pd('creds.statuses.cooling'),
  unreachable: pd('creds.health.unreachable'),
  auth_failed: pd('creds.health.error'),
  suspended: pd('creds.statuses.quarantine'),
  quota_exhausted: pd('creds.statuses.quotaExpired'),
  disabled: pd('creds.statuses.disabled'),
  deleted: pd('creds.statuses.disabled'),
  unknown: pd('creds.health.untested'),
}))

function probeResultMsg(r: { health_status?: string | null; probe_ok?: boolean; health_source?: string | null }) {
  const status = healthLabel(r.health_status)
  const detail = r.health_source === 'models'
    ? pd('creds.health.modelsOk')
    : r.probe_ok
      ? pd('creds.health.probeOk')
      : pd('creds.health.unavailable')
  return `${status} · ${detail}`
}

function timeText(v?: string | null) {
  if (!v) return '—'
  return fmtDateTime(v)
}

function money(v: number | string | null | undefined) {
  if (v == null) return '—'
  const n = typeof v === 'string' ? Number(v) : v
  return Number.isNaN(n) ? '—' : `$${n.toFixed(4)}`
}

// 2026-09-30 统一日历轮：凭据生效/过期时间换 KxDatePicker(datetime)。
// 组件值 'YYYY-MM-DD HH:mm'（空格分隔），存储仍为 ISO；边界处 T ↔ 空格互换，清空（''）→ null 语义不变。
function asDateInput(v: string | null | undefined) {
  return v ? v.slice(0, 16).replace('T', ' ') : ''
}

function sourceLabel(s?: string | null) {
  if (!s) return '—'
  if (s === 'manual') return pd('creds.source.manual')
  if (s === 'auto:request_log') return pd('creds.source.autoRequestLog')
  if (s === 'auto:domestic_random') return pd('creds.source.autoDomestic')
  if (s === 'auto:domestic_featured') return pd('creds.source.autoFeatured')
  if (s === 'auto:refresh_latest') return pd('creds.source.autoRefreshLatest')
  if (s === 'cleared') return pd('creds.source.cleared')
  return s
}

function tagsText(c: ProviderCredential) {
  const t = c.tags ?? []
  return t.length ? t.join(', ') : '—'
}

function openDrawer(c: ProviderCredential) {
  selected.value = JSON.parse(JSON.stringify(c)) as ProviderCredential
  // Reset the fp-slot override flag so the auto-suggest kicks in fresh
  // for this credential. Subsequent edits to fp_slot_limit by the user
  // will flip this back to true and stop the watcher from overwriting.
  selectedFpSlotTouched.value = false
  saveMsg.value = ''
  saveMsgKind.value = ''
  saveMsgRejectCtx.value = null
  checkMsg.value = ''
  // 2026-08-31 hzx-2 round-5: kick off cmb load for the default-probe-model
  // <select>. Best-effort: if the load fails we fall back to free-text
  // input via the computed probeModelHasOptions branch.
  loadDrawerModels()
}

// 2026-09-02: reveal / rotate state for the credential API Key. Lives
// alongside the other drawer-bound refs so a close + reopen starts clean.
// `revealedApiKey` is intentionally component-local (not on `selected`):
// we never want it persisted in the cloned ProviderCredential, since the
// copy is serialized for offline edits in some debug paths.
const revealedApiKey = ref<string | null>(null)
const rotateModalOpen = ref(false)
const rotateNewApiKey = ref('')
const rotateNewApiKeyConfirm = ref('')
const rotateSubmitting = ref(false)
const rotateErr = ref('')

async function revealApiKeyForField(credentialId: number): Promise<string> {
  const r = await revealUnifiedCredentialKey(credentialId)
  revealedApiKey.value = r.api_key
  return r.api_key
}

function openRotateModal() {
  if (!selected.value || !canManageCredentialSecrets.value) return
  rotateErr.value = ''
  rotateNewApiKey.value = ''
  rotateNewApiKeyConfirm.value = ''
  rotateModalOpen.value = true
}

async function submitRotate() {
  if (!selected.value || !canManageCredentialSecrets.value) return
  const k1 = rotateNewApiKey.value
  const k2 = rotateNewApiKeyConfirm.value
  if (!k1.trim()) {
    rotateErr.value = pd('creds.apiKeyRotateMissing')
    return
  }
  if (k1 !== k2) {
    rotateErr.value = pd('creds.apiKeyRotateMismatch')
    return
  }
  rotateSubmitting.value = true
  rotateErr.value = ''
  try {
    await setUnifiedCredentialKey(selected.value.id, { api_key: k1 })
    rotateModalOpen.value = false
    ElMessage.success(pd('creds.apiKeyRotateSuccess'))
    revealedApiKey.value = null
    emit('refresh')
    closeDrawer()
  } catch (e: unknown) {
    rotateErr.value = surfaceError(e, { key: 'providerDetail.creds.apiKeyRotateFailed' })
  } finally {
    rotateSubmitting.value = false
  }
}

// When the operator switches credentials inside the drawer, drop the
// previously-revealed plaintext — otherwise A's key would be readable
// through B's drawer. The reveal action is also disabled while `selected`
// is null (button gating).
watch(() => selected.value?.id, () => {
  revealedApiKey.value = null
  rotateModalOpen.value = false
  rotateErr.value = ''
})

function closeDrawer() {
  drawerTab.value = 'info'
  selected.value = null
  saveMsg.value = ''
  saveMsgKind.value = ''
  saveMsgRejectCtx.value = null
  checkMsg.value = ''
  drawerModels.value = []
  revealedApiKey.value = null
  rotateModalOpen.value = false
  rotateErr.value = ''
}

function openAddCred() {
  addCredKey.value = ''
  addCredLabel.value = ''
  addCredConcurrency.value = DEFAULT_CONCURRENCY
  addCredFpSlot.value = autoFpSlot(DEFAULT_CONCURRENCY)
  addCredFpSlotTouched.value = false
  addCredErr.value = ''
  addCredErrKind.value = ''
  addCredRejectCtx.value = null
  showAddCred.value = true
}

async function submitAddCred() {
  if (!addCredKey.value) { addCredErr.value = pd('creds.addCredApiKeyMissing'); return }
  // Client-side pre-check for credentials_fp_slot_vs_concurrency so we
  // surface a friendly 400 before round-tripping to the server. Empty
  // fields are passed as null so the server trigger fills the default.
  if (addCredConcurrency.value != null && addCredFpSlot.value != null
      && addCredFpSlot.value > addCredConcurrency.value) {
    addCredErr.value = pd('creds.fpSlotExceedsConcurrencyAdd', { slot: addCredFpSlot.value, concurrency: addCredConcurrency.value })
    return
  }
  addCredSaving.value = true
  addCredErr.value = ''
  try {
    await addCredential(props.provider.id, {
      api_key: addCredKey.value,
      label: addCredLabel.value || undefined,
      concurrency_limit: addCredConcurrency.value ?? null,
      fp_slot_limit: addCredFpSlot.value ?? null,
    })
    showAddCred.value = false
    emit('refresh')
  } catch (e: unknown) {
    const formatted = formatCredentialError(e, pd('creds.credsAddFailedFallback'))
    addCredErr.value = formatted.message
    addCredErrKind.value = formatted.kind
    addCredRejectCtx.value = formatted.context
  } finally {
    addCredSaving.value = false
  }
}

// migration 701: '' (v-model.number output of a cleared numeric input) and
// null both mean "operator didn't set a floor here" → omit from the PATCH so
// the server keeps the stored value; only an explicit number (0 included)
// is sent.
function normalizeFloorInput(v: number | string | null | undefined): number | undefined {
  if (v === '' || v == null) return undefined
  const n = Number(v)
  return Number.isFinite(n) ? n : undefined
}

async function saveSelected() {
  const c = selected.value
  if (!c) return
  // Client-side pre-check for credentials_fp_slot_vs_concurrency so we
  // surface a friendly 400 before round-tripping to the server.
  if (c.concurrency_limit != null && c.fp_slot_limit != null
      && (c.fp_slot_limit as number) > (c.concurrency_limit as number)) {
    saveMsg.value = pd('creds.fpSlotExceedsConcurrencyEdit', { slot: c.fp_slot_limit, concurrency: c.concurrency_limit })
    return
  }
  // 2026-12-28: the composite mode needs BOTH limits; the server rejects
  // the row otherwise, so catch it here with a readable message.
  if (c.concurrency_mode === 'rpm_and_concurrent') {
    if (!c.rpm_limit || c.rpm_limit <= 0) {
      saveMsg.value = pd('creds.pacingModeCompositeNeedsRPM')
      return
    }
    if (!c.concurrency_limit || c.concurrency_limit <= 0) {
      saveMsg.value = pd('creds.pacingModeCompositeNeedsConcurrency')
      return
    }
  }
  saving.value = true
  saveMsg.value = ''
  try {
    await updateCredential(props.provider.id, c.id, {
      label: c.label,
      status: c.status,
      concurrency_limit: c.concurrency_limit || null,
      fp_slot_limit: c.fp_slot_limit,
      effective_at: c.effective_at,
      expires_at: c.expires_at,
      tags: c.tags,
      notes: c.notes || '',
      routing_scope: c.routing_scope || 'all',
      // 2026-12-28: pacing mode + its companion limits.
      concurrency_mode: c.concurrency_mode || 'concurrency',
      // 2026-12-29: 0 是合法值（无 RPM 限速），口径见 credLimitInput.ts。
      rpm_limit: rpmLimitForPatch(c.rpm_limit),
      tpm_limit: c.tpm_limit || null,
      max_queue_depth: c.max_queue_depth || null,
      max_queue_wait_ms: c.max_queue_wait_ms || null,
      // migration 701: '' (cleared input) → undefined = omitted from PATCH =
      // keep the current floor; a number is stored as-is and 0 clears it.
      balance_floor_usd: normalizeFloorInput(c.balance_floor_usd),
      quota_floor_tokens: normalizeFloorInput(c.quota_floor_tokens),
      quota_floor_percent: normalizeFloorInput(c.quota_floor_percent),
    })
    emit('refresh')
    closeDrawer()
  } catch (e: unknown) {
    const formatted = formatCredentialError(e, pd('creds.saveFailed'))
    saveMsg.value = formatted.message
    saveMsgKind.value = formatted.kind
    saveMsgRejectCtx.value = formatted.context
  } finally {
    saving.value = false
  }
}

// formatCredentialError turns a thrown error from the credential API
// into a user-friendly Chinese message plus a kind tag the UI can read
// to apply a targeted style. When the server returns the structured
// envelope (code = "fp_slot_exceeds_concurrency") we render the same
// wording the client-side pre-check uses, so users see consistent copy
// regardless of which side caught the violation.
//
// Returns { message, kind, context }. kind is:
//   ''                     — generic error
//   'fp_slot_exceeds_concurrency' — constraint violation
// context is the structured payload from the server (or null when absent)
// so the caller can render a "恢复到建议值" button.
function formatCredentialError(e: unknown, fallback: string): {
  message: string
  kind: string
  context: {
    attempted_concurrency?: number | null
    attempted_fp_slot?: number | null
    current_concurrency?: number | null
    current_fp_slot?: number | null
  } | null
} {
  const ec = (e as { code?: string; context?: unknown; message?: string })?.code
  if (ec === 'fp_slot_exceeds_concurrency') {
    const ctx = (e as { context?: unknown })?.context
    const ctxObj = (ctx && typeof ctx === 'object') ? ctx as Record<string, unknown> : null
    const ac = ctxObj?.attempted_concurrency as number | undefined | null
    const af = ctxObj?.attempted_fp_slot as number | undefined | null
    if (ac != null && af != null) {
      return {
        message: pd('creds.fpSlotExceedsConcurrencyEdit', { slot: af, concurrency: ac }),
        kind: 'fp_slot_exceeds_concurrency',
        context: ctxObj,
      }
    }
    const fallbackMsg = (e as { message?: string })?.message
    return { message: fallbackMsg ?? '', kind: 'fp_slot_exceeds_concurrency', context: ctxObj }
  }
  return {
    message: surfaceError(e),
    kind: '',
    context: null,
  }
}

// Reset the edit-side fp_slot_limit to the auto-suggested value and
// re-enable the watcher. Bound to the "恢复建议值" affordance shown when
// the user has manually overridden the field.
function resetSelectedFpSlot() {
  if (!selected.value) return
  selected.value.fp_slot_limit = selectedFpSlotHint.value
  selectedFpSlotTouched.value = false
}

// recoverFromRejection is the "一键恢复到建议值" handler. The server's
// structured 400 payload carries the *current* row values, which is the
// best signal of "what would actually pass" — auto-computed from the
// row's own concurrency_limit. We restore those into the form, drop
// the touched flags so the watcher re-engages, and clear the rejection
// banner so the user can re-submit. Falls back to the local autoFpSlot
// helper if the server context is missing or invalid.
function recoverFromRejection(side: 'edit' | 'add') {
  const ctx = side === 'edit' ? saveMsgRejectCtx.value : addCredRejectCtx.value
  // Prefer the server's current_* values; they reflect the row state at
  // rejection time, which is more reliable than recomputing from a stale
  // concurrency_limit input the user may have edited since.
  const serverConcurrency = ctx?.current_concurrency ?? null
  const serverFpSlot = ctx?.current_fp_slot ?? null

  if (side === 'add') {
    if (serverConcurrency != null) addCredConcurrency.value = serverConcurrency
    if (serverFpSlot != null) {
      addCredFpSlot.value = serverFpSlot
    } else {
      // The row had no fp_slot (unlimited). Reset to the auto value for
      // the (possibly newly-set) concurrency so the user gets a usable
      // starting point.
      addCredFpSlot.value = autoFpSlot(addCredConcurrency.value)
    }
    addCredFpSlotTouched.value = false
    addCredErr.value = ''
    addCredErrKind.value = ''
    addCredRejectCtx.value = null
    return
  }

  // side === 'edit'
  if (!selected.value) return
  if (serverConcurrency != null) selected.value.concurrency_limit = serverConcurrency
  if (serverFpSlot != null) {
    selected.value.fp_slot_limit = serverFpSlot
  } else {
    selected.value.fp_slot_limit = selectedFpSlotHint.value
  }
  // Re-enable the auto-sync watcher so subsequent concurrency edits
  // re-derive fp_slot; the user can still flip it back via the inline
  // "恢复建议值" affordance next to the input.
  selectedFpSlotTouched.value = false
  saveMsg.value = ''
  saveMsgKind.value = ''
  saveMsgRejectCtx.value = null
}

// 2026-07-03: emit `silentRefresh` (not `refresh`) so the drawer stays
// mounted after a successful probe. The previous behaviour re-fetched
// provider+creds with `loading=true`, which unmounted CredsTab and
// closed the drawer mid-edit — operators then lost their pending
// label/status/plan_type edits. We keep the local selected.health_*
// state fresh (already updated above) and let the parent quietly sync
// the creds list badge.
async function checkSelected() {
  const c = selected.value
  if (!c) return
  checking.value = true
  checkMsg.value = ''
  try {
    const r = await checkCredential(props.provider.id, c.id)
    if (r.health_status) {
      c.health_status = r.health_status as ProviderCredential['health_status']
      c.health_checked_at = new Date().toISOString()
      if (r.health_error != null) c.health_error = r.health_error
      if (r.health_probe_model != null) c.health_probe_model = r.health_probe_model
    }
    // 2026-09-02: surface the typed upstream-error kind so the drawer can
    // render a tailored hint (e.g. upstreamNonJsonHint) below health_error
    // instead of leaking the raw "<html>…body_bytes=1726" payload.
    if (r.models_error_kind !== undefined) {
      c.health_error_kind = r.models_error_kind ?? null
    }
    checkMsg.value = probeResultMsg(r)
    emit('silentRefresh')
  } catch (e: unknown) {
    checkMsg.value = surfaceError(e, { key: 'providerDetail.creds.checkFailed' })
  } finally {
    checking.value = false
  }
}

async function delSelected() {
  const c = selected.value
  if (!c || !(await confirmDialog(pd('creds.deleteConfirm')))) return
  try {
    await deleteCredential(props.provider.id, c.id)
    closeDrawer()
    emit('refresh')
  } catch (e: unknown) {
    alert(surfaceError(e, { key: 'providerDetail.creds.deleteFailed' }))
  }
}

async function toggleManualDisabled() {
  const c = selected.value
  if (!c) return
  const next = !c.manual_disabled
  // 2026-06-23: 旧实现用 prompt() 接受空 reason，
  // 导致 model_offer_events.reason_detail="admin: " 没有任何业务上下文，
  // 后续溯源 miniamx-prod-1 误停用原因非常困难。
  // 现在 loop 弹窗，空白 / 仅空白字符视为取消，且禁用按钮在无输入时无法点击。
  while (true) {
    const reason = window.prompt(
      next ? pd('creds.reasonPromptDisable') : pd('creds.reasonPromptEnable'),
      ''
    )
    if (reason === null) return
    if (reason.trim() !== '') {
      try {
        await setCredentialManualDisabled(props.provider.id, c.id, next, reason.trim())
        c.manual_disabled = next
        emit('silentRefresh')
      } catch (e: unknown) {
        alert(surfaceError(e, { key: 'providerDetail.creds.setFailed' }))
      }
      return
    }
    alert(pd('creds.reasonEmpty'))
  }
}

async function setLifecycle(value: CredentialLifecycleStatus) {
  const c = selected.value
  if (!c) return
  try {
    await updateCredentialLifecycle(props.provider.id, c.id, value)
    c.lifecycle_status = value
    emit('silentRefresh')
  } catch (e: unknown) {
    alert(surfaceError(e, { key: 'providerDetail.creds.lifecycleFailed' }))
  }
}

function handleLifecycleChange(event: Event) {
  const value = (event.target as HTMLSelectElement).value
  if (!CREDENTIAL_LIFECYCLE_STATUSES.some((status) => status === value)) return
  void setLifecycle(value as CredentialLifecycleStatus)
}

// v735: route-side plan type — fires immediately on select change so
// the cmb re-derive + candCache invalidation kick in without waiting
// for the drawer's saveSelected flow. Empty string maps to NULL on
// the server side, mirroring how the backend handles clear.
//
// 2026-07-03: emit `silentRefresh` (not `refresh`) so the parent does
// NOT flip `loading=true` and unmount this component — the user is
// still mid-edit in the drawer and would otherwise lose their changes.
async function setPlanType(value: string) {
  const c = selected.value
  if (!c) return
  const newVal = value === '' ? null : value
  if ((c.plan_type ?? null) === newVal) return // no-op
  try {
    await updateCredential(props.provider.id, c.id, { plan_type: newVal })
    c.plan_type = newVal
    emit('silentRefresh')
  } catch (e: unknown) {
    alert(surfaceError(e, { key: 'providerDetail.creds.planTypeFailed' }))
  }
}

async function setRoutingScope(value: string) {
  const c = selected.value
  if (!c) return
  const newVal = value === '' ? 'all' : value
  if ((c.routing_scope ?? 'all') === newVal) return
  try {
    await updateCredential(props.provider.id, c.id, { routing_scope: newVal })
    c.routing_scope = newVal
    emit('silentRefresh')
  } catch (e: unknown) {
    alert(surfaceError(e, { key: 'providerDetail.creds.routingScopeFailed' }))
  }
}

async function resetAvailability() {
  const c = selected.value
  if (!c || !(await confirmDialog(pd('creds.resetAvailConfirm', { name: c.label })))) return
  try {
    await resetCredentialAvailability(props.provider.id, c.id)
    emit('silentRefresh')
  } catch (e: unknown) {
    alert(surfaceError(e, { key: 'providerDetail.creds.resetFailed' }))
  }
}

async function resetQuota() {
  const c = selected.value
  if (!c || !(await confirmDialog(pd('creds.resetQuotaConfirm', { name: c.label })))) return
  try {
    await resetCredentialQuota(props.provider.id, c.id)
    emit('silentRefresh')
  } catch (e: unknown) {
    alert(surfaceError(e, { key: 'providerDetail.creds.resetFailed' }))
  }
}

async function forceRecover() {
  const c = selected.value
  if (!c || !(await confirmDialog(pd('creds.forceRecoverConfirm', { name: c.label })))) return
  try {
    await forceRecoverCredential(c.id)
    emit('silentRefresh')
  } catch (e: unknown) {
    alert(surfaceError(e, { key: 'providerDetail.creds.triggerFailed' }))
  }
}

async function setDefaultModel() {
  const c = selected.value
  if (!c) return
  const v = (selectedDefaultModel.value ?? '').trim()
  if (v === (c.default_probe_model ?? '').trim()) {
    // No-op: operator clicked "保存" without changing the value. The
    // PATCH would still write the same row, but skipping avoids the
    // silentRefresh reload + audit log churn. Also covers "clear an
    // already-empty value" — nothing to clear.
    return
  }
  if (v === '') {
    // Empty input → treat as a clear request (server semantics: model=null).
    await clearDefaultModel()
    return
  }
  try {
    await setDefaultProbeModel(props.provider.id, c.id, v, 'admin UI set')
    // Optimistic local update so the chip below the input flips
    // immediately; the silentRefresh will reconcile any drift.
    c.default_probe_model = v
    c.default_probe_model_source = 'manual'
    c.default_probe_model_picked_at = new Date().toISOString()
    emit('silentRefresh')
  } catch (e: unknown) {
    alert(surfaceError(e, { key: 'providerDetail.creds.setFailed' }))
  }
}

async function clearDefaultModel() {
  const c = selected.value
  if (!c) return
  try {
    await setDefaultProbeModel(props.provider.id, c.id, null, 'admin UI clear')
    c.default_probe_model = null
    c.default_probe_model_source = 'cleared'
    c.default_probe_model_picked_at = new Date().toISOString()
    selectedDefaultModel.value = ''
    emit('silentRefresh')
  } catch (e: unknown) {
    alert(surfaceError(e, { key: 'providerDetail.creds.setFailed' }))
  }
}

async function repickDefault() {
  const c = selected.value
  if (!c) return
  try {
    const r = await pickDefaultProbeModel(props.provider.id, c.id)
    if (!r.model) {
      alert(pd('creds.defaultProbeModelPickNone'))
    } else {
      // Server already wrote the new value; reflect it locally so the
      // chip + <select> stay in sync without a hard refresh.
      c.default_probe_model = r.model
      c.default_probe_model_source = (r.source as ProviderCredential['default_probe_model_source']) ?? null
      c.default_probe_model_picked_at = new Date().toISOString()
      selectedDefaultModel.value = r.model
      alert(pd('creds.defaultProbeModelPicked', { model: r.model, source: r.source }))
    }
    emit('silentRefresh')
  } catch (e: unknown) {
    alert(surfaceError(e, { key: 'providerDetail.creds.repickFailed' }))
  }
}

async function resetFpSlots() {
  const c = selected.value
  if (!c || !(await confirmDialog(pd('creds.resetFpSlotsConfirm', { name: c.label })))) return
  try {
    const r = await resetCredentialFpSlots(props.provider.id, c.id)
    alert(pd('creds.resetFpSlotsOk', { slots: r.deleted_slots, pins: r.deleted_pins }))
    fpSlotStats.value = null
    emit('silentRefresh')
  } catch (e: unknown) {
    alert(surfaceError(e, { key: 'providerDetail.creds.resetFpSlotsFailed' }))
  }
}

async function releaseFpSlot(slotIndex: number) {
  const c = selected.value
  if (!c) return
  try {
    const r = await releaseCredentialFpSlot(props.provider.id, c.id, slotIndex)
    if (r.released) {
      // Reload the stats so the UI reflects the freed slot
      fpSlotStats.value = await getCredentialFpSlotStats(props.provider.id, c.id)
    }
  } catch (e: unknown) {
    alert(surfaceError(e, { key: 'providerDetail.creds.releaseFailed' }))
  }
}

async function loadFpSlotStats() {
  const c = selected.value
  if (!c) return
  fpSlotStatsLoading.value = true
  try {
    fpSlotStats.value = await getCredentialFpSlotStats(props.provider.id, c.id)
  } catch (e: unknown) {
    fpSlotStats.value = null
    alert(surfaceError(e, { key: 'providerDetail.creds.fpSlotStatsFailed' }))
  } finally {
    fpSlotStatsLoading.value = false
  }
}

// ── Migration 721 (2026-09-18): on-demand balance refresh + provenance ──────
// Same contract as the /providers drawer (ProvidersView.vue): the ⟳ button
// hits POST .../refresh-balance (GET-only against the vendor, zero tokens)
// and patches the row in place — here both the drawer clone (`selected`) and
// the matching table row in props.creds so neither view goes stale without a
// round-trip. A failed probe keeps the previous balance (fail-open, mirrors
// the floor guard) and surfaces the error inline; a 400 means the vendor has
// no balance endpoint at all.
const refreshingBalance = ref<Record<number, boolean>>({})
const balanceRefreshError = ref<Record<number, string>>({})

async function refreshBalance() {
  const c = selected.value
  if (!c || refreshingBalance.value[c.id]) return
  refreshingBalance.value = { ...refreshingBalance.value, [c.id]: true }
  balanceRefreshError.value = { ...balanceRefreshError.value, [c.id]: '' }
  try {
    const r: RefreshBalanceResponse = await refreshCredentialBalance(props.provider.id, c.id)
    if (r.success && r.balance_usd != null) {
      c.balance_usd = r.balance_usd
      c.balance_source = 'api'
      c.balance_last_checked_at = r.balance_checked_at ?? new Date().toISOString()
      c.balance_error = null
      const row = props.creds.find(x => x.id === c.id)
      if (row) {
        row.balance_usd = r.balance_usd
        row.balance_source = 'api'
        row.balance_last_checked_at = c.balance_last_checked_at
        row.balance_error = null
      }
    } else {
      c.balance_error = r.error ?? pr('credential.row.balanceRefreshFailed')
      balanceRefreshError.value = { ...balanceRefreshError.value, [c.id]: c.balance_error ?? '' }
    }
  } catch (e: unknown) {
    const msg = surfaceError(e, { key: 'providers.credential.row.balanceRefreshFailed' })
    balanceRefreshError.value = { ...balanceRefreshError.value, [c.id]: msg }
  } finally {
    refreshingBalance.value = { ...refreshingBalance.value, [c.id]: false }
  }
}

function fmtTtl(seconds: number): string {
  if (seconds <= 0) return pd('creds.expired')
  const hours = Math.floor(seconds / 3600)
  const minutes = Math.floor((seconds % 3600) / 60)
  if (hours >= 1) return `${hours}h${minutes}m`
  return `${minutes}m`
}

function holderShort(h: string): string {
  if (!h) return ''
  return h.length > 12 ? `…${h.slice(-8)}` : h
}

function onEffectiveInput(v: string) {
  const c = selected.value
  if (!c) return
  // KxDatePicker(datetime) 值 'YYYY-MM-DD HH:mm' 无秒非规范格式，补秒解析（P3-3）
  c.effective_at = v ? parseLocalMinute(v).toISOString() : null
}

function onExpiresInput(v: string) {
  const c = selected.value
  if (!c) return
  c.expires_at = v ? parseLocalMinute(v).toISOString() : null
}

function onTagsInput(ev: Event) {
  const c = selected.value
  if (!c) return
  c.tags = (ev.target as HTMLInputElement).value
    .split(',')
    .map(t => t.trim())
    .filter(Boolean)
}
</script>

<template>
  <div>
    <div style="display:flex;justify-content:space-between;align-items:center;margin-bottom:12px">
      <h3 style="margin:0">{{ pd('creds.listTitle') }}</h3>
      <button v-if="canManageCreds" class="btn btn-primary btn-sm" @click="openAddCred">{{ pd('creds.addBtn') }}</button>
    </div>

    <div class="card" style="overflow-x:auto">
      <table class="data-table cred-table">
        <thead>
          <tr>
            <th>{{ pd('creds.table.cred') }}</th>
            <th>{{ pd('creds.table.routingScope') }}</th>
            <th>{{ pd('creds.table.status') }}</th>
            <th>{{ pd('creds.table.probe') }}</th>
            <th>{{ pd('creds.table.defaultProbeModel') }}</th>
            <th>{{ pd('creds.table.concurrency') }}</th>
            <th>{{ pd('creds.table.usage') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-if="!credsByName.length"><td colspan="7">{{ pd('creds.empty') }}</td></tr>
          <tr
            v-for="c in credsByName"
            :key="c.id"
            class="cred-row"
            :class="{ 'cred-row--disabled': c.manual_disabled }"
            tabindex="0"
            @click="openDrawer(c)"
            @keydown.enter="openDrawer(c)"
          >
            <td>
              <div class="cred-label">{{ c.label || pd('creds.labelFallback', { id: c.id }) }}</div>
              <div class="key-fingerprint" :title="pd('creds.fingerprintTitle')">
                {{ c.key_masked ?? (c.key_mask_error ? pd('creds.fingerprintUnparsed') : '—') }}
              </div>
              <div class="cred-meta">{{ pd('creds.rowMeta', { id: c.id, trust: c.trust_level }) }}</div>
            </td>
            <td>
              <span class="badge" :class="routingScopeBadge(c.routing_scope)">{{ routingScopeLabel(c.routing_scope) }}</span>
            </td>
            <td>
              <CredentialStatusBar :credential="c" :labels="credentialStatusLabels" />
              <div class="cell-sub">{{ c.lifecycle_status }}</div>
            </td>
            <td>
              <span class="badge" :class="healthBadge(c.health_status)">{{ healthLabel(c.health_status) }}</span>
              <div class="cell-sub">{{ timeText(c.health_checked_at) }}</div>
              <button type="button" class="btn btn-ghost btn-sm" @click.stop="emit('openErrorDetail', c.id)">{{ pd('creds.viewErrorDetail') }}</button>
            </td>
            <td>
              <code v-if="c.default_probe_model" class="mono-sm">{{ c.default_probe_model }}</code>
              <span v-else class="cell-muted">{{ pd('creds.cellUnset') }}</span>
            </td>
            <td>
              {{ c.concurrency_limit || pd('creds.noLimit') }}
              <div v-if="c.fp_slot_limit != null" class="cell-sub">
                {{ pd('creds.slotUsage', { used: c.fp_slots_used ?? 0, limit: c.fp_slot_limit }) }}
              </div>
            </td>
            <td>
              <div>{{ c.total_requests }} {{ pd('creds.requestCountSuffix') }}</div>
              <div class="cell-sub">{{ money(c.total_cost_usd) }}</div>
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <!-- Credential detail drawer -->
    <div v-if="selected" class="drawer-backdrop" @click="closeDrawer">
      <div class="drawer-panel card drawer-panel-wide" @click.stop>
        <div class="drawer-header">
          <div>
            <h3 style="margin:0">{{ selected.label || pd('creds.drawerTitle', { id: selected.id }) }}</h3>
            <div class="drawer-sub">{{ pd('creds.rowMeta', { id: selected.id, trust: selected.trust_level }) }}</div>
            <div class="drawer-header-meta" style="margin-top:8px;display:flex;flex-wrap:wrap;gap:4px;align-items:center">
              <span class="badge" :class="routingScopeBadge(selected.routing_scope)">{{ routingScopeLabel(selected.routing_scope) }}</span>
              <span class="badge" :class="healthBadge(selected.health_status)">{{ healthLabel(selected.health_status) }}</span>
              <span class="cell-muted">{{ selected.lifecycle_status }}</span>
            </div>
            <div class="drawer-tabs" style="margin-top:8px;display:flex;gap:4px">
              <button type="button" class="btn btn-sm" :class="drawerTab === 'info' ? 'btn-primary' : 'btn-ghost'" @click="drawerTab = 'info'">{{ pd('creds.drawerTabInfo') }}</button>
              <button type="button" class="btn btn-sm" :class="drawerTab === 'models' ? 'btn-primary' : 'btn-ghost'" @click="drawerTab = 'models'">{{ pd('creds.drawerTabModels') }}</button>
            </div>
          </div>
          <button type="button" class="btn btn-ghost btn-sm" @click="closeDrawer">{{ pd('creds.drawerClose') }}</button>
        </div>

        <div v-if="drawerTab === 'models'" class="drawer-body">
          <CredentialModelsPanel
            :provider-id="provider.id"
            :credential-id="selected.id"
            :can-manage="canManageCreds"
          />
        </div>

        <div v-else class="drawer-body">
          <div class="drawer-section">
            <div class="drawer-section-title">{{ pd('creds.drawerSectionBasic') }}</div>
            <label class="field-label">{{ pd('creds.drawerFieldLabel') }}</label>
            <input v-model="selected.label" class="field-input" :disabled="!canManageCreds" />
            <label class="field-label" style="margin-top:4px">{{ pd('creds.drawerFieldApiKey') || 'API Key' }}</label>
            <div class="drawer-key-wrap">
              <CredentialKeyField
                :provider-id="provider.id"
                :credential-id="selected.id"
                :masked="selected.key_masked"
                :can-reveal="canManageCredentialSecrets"
                :reveal-key="revealApiKeyForField"
                :reveal-label="pd('creds.apiKeyReveal')"
                :revealing-label="pd('creds.apiKeyRevealing')"
                :hide-label="pd('creds.apiKeyHide')"
                :copy-label="pd('creds.apiKeyCopy')"
                :error-label="pd('creds.apiKeyRotateFailed')"
                @revealed="revealedApiKey = $event"
                @hidden="revealedApiKey = null"
              />
              <div v-if="revealedApiKey" class="cell-sub cell-sub--warn" style="margin-top:4px">
                {{ pd('creds.apiKeyWarningReveal') }}
              </div>
              <div v-else-if="!probeModelOptions.length" class="cell-sub" style="margin-top:4px">
                {{ pd('creds.apiKeyRotateHintNoBinding') }}
              </div>
              <div class="btn-row" style="margin-top:4px">
                <button
                  class="btn btn-sm btn-ghost"
                  type="button"
                  :disabled="!canManageCredentialSecrets || rotateSubmitting"
                  @click="openRotateModal"
                  :title="!canManageCredentialSecrets ? pd('creds.apiKeyRotateFailed') : ''"
                >
                  {{ pd('creds.apiKeyRotateBtn') }}
                </button>
              </div>
            </div>
          </div>

          <div class="drawer-section">
            <div class="drawer-section-title">{{ pd('creds.drawerSectionStatus') }}</div>
            <div class="info-row">
              <CredentialStatusBar :credential="selected" :labels="credentialStatusLabels" />
              <span class="cell-muted">{{ selected.lifecycle_status }}</span>
            </div>
            <div class="field-grid">
              <div>
                <label class="field-label">{{ pd('creds.drawerFieldStatus') }}</label>
                <select v-model="selected.status" class="field-input" :disabled="!canManageCreds">
                  <option v-for="s in statuses" :key="s.value" :value="s.value">{{ s.label }}</option>
                </select>
              </div>
              <div>
                <label class="field-label">{{ pd('creds.drawerFieldLifecycle') }}</label>
                <select
                  :value="selected.lifecycle_status"
                  class="field-input"
                  :disabled="!canManageCreds"
                  @change="handleLifecycleChange"
                >
                  <option v-for="s in lifecycleStatuses" :key="s.value" :value="s.value">{{ s.label }}</option>
                </select>
              </div>
            </div>
            <div style="margin-top:8px">
              <label class="field-label">{{ pd('creds.drawerFieldPlanType') }}</label>
              <select
                :value="selected.plan_type ?? ''"
                class="field-input"
                :disabled="!canManageCreds"
                @change="(e: Event) => setPlanType((e.target as HTMLSelectElement).value)"
              >
                <option v-for="p in planTypes" :key="p.value" :value="p.value">{{ p.label }}</option>
              </select>
              <div class="cell-sub">{{ pd('creds.planTypeHint') }}</div>
            </div>
            <div style="margin-top:8px">
              <label class="field-label">{{ pd('creds.drawerFieldRoutingScope') }}</label>
              <select
                :value="selected.routing_scope ?? 'all'"
                class="field-input"
                :disabled="!canManageCreds"
                @change="(e: Event) => setRoutingScope((e.target as HTMLSelectElement).value)"
              >
                <option v-for="s in routingScopes" :key="s.value" :value="s.value">{{ s.label }}</option>
              </select>
              <div class="cell-sub">{{ pd('creds.routingScopeHint') }}</div>
            </div>
            <label class="manual-toggle">
              <input type="checkbox" :checked="!!selected.manual_disabled" :disabled="!canManageCreds" @change="toggleManualDisabled" />
              <span>{{ pd('creds.manualPrefix') }}{{ selected.manual_disabled ? pd('creds.manualDisabledSuffix') : pd('creds.manualEnabledSuffix') }}</span>
            </label>
            <div v-if="selected.state_reason_code" class="cell-sub" :title="selected.state_reason_detail || ''">
              {{ selected.state_reason_code }}
            </div>
          </div>

          <div class="drawer-section">
            <div class="drawer-section-title">{{ pd('creds.drawerFieldProbe') }}</div>
            <div class="info-row">
              <span class="badge" :class="healthBadge(selected.health_status)">{{ healthLabel(selected.health_status) }}</span>
              <span class="cell-muted">{{ timeText(selected.health_checked_at) }}</span>
            </div>
            <div v-if="selected.health_probe_model" class="cell-sub">probe: {{ selected.health_probe_model }}</div>
            <div v-if="selected.health_error" class="cell-sub cell-sub--danger">{{ selected.health_error }}</div>
            <!-- 2026-09-02: typed upstream-error hint. When models_error_kind
                 is "non_json_body" we know the upstream /v1/models returned
                 HTML / XML rather than OpenAI-compatible JSON (typical
                 reverse-proxy / gateway error page); show an actionable hint
                 instead of leaving the operator guessing at "parse models
                 response failed". -->
            <div
              v-if="selected.health_error_kind === 'non_json_body'"
              class="cell-sub"
              style="margin-top:4px"
            >
              {{ pd('creds.upstreamNonJsonHint') }}
            </div>
            <div v-if="canManageCreds" class="btn-row">
              <button class="btn btn-sm" :disabled="checking" @click="checkSelected">{{ pd('creds.probeCheckNow') }}</button>
            </div>
            <div v-if="checking" class="probe-status probe-status--loading" role="status" aria-live="polite">
              <span class="probe-spinner" aria-hidden="true"></span>
              {{ pd('creds.probeRunning') }}
            </div>
            <div v-else-if="checkMsg" class="cell-sub">{{ checkMsg }}</div>
          </div>

          <!-- 2026-08-31 hzx-2 round-5: default-probe-model picker.
               Prefer <select> over the cmb list (so the operator can never
               pin a model that's not actually bound to this credential).
               Fall back to a free-text input only when the credential has
               zero routable bindings — that's the "manual override" path
               for vendors whose /v1/models is unreachable on first open.
               Source label stays visible below the input so the operator
               knows whether the current value is a manual pin, an auto
               pick, or unfilled. -->
          <div class="drawer-section">
            <div class="drawer-section-title">{{ pd('creds.drawerSectionDefaultProbeModel') }}</div>
            <div v-if="drawerModelsLoading" class="cell-sub">{{ pd('creds.probeLoadingModels') }}</div>
            <template v-else>
              <select
                v-if="probeModelHasOptions"
                v-model="selectedDefaultModel"
                class="field-input"
                :disabled="!canManageCreds"
                :aria-label="pd('creds.drawerSectionDefaultProbeModel')"
              >
                <option value="">{{ pd('creds.probeModelNoneOption') }}</option>
                <option v-for="opt in probeModelOptions" :key="opt.value" :value="opt.value">{{ opt.label }}</option>
              </select>
              <input
                v-else
                v-model="selectedDefaultModel"
                type="text"
                class="field-input"
                :disabled="!canManageCreds"
                :placeholder="pd('creds.probeModelManualPlaceholder')"
                :aria-label="pd('creds.drawerSectionDefaultProbeModel')"
              />
              <div v-if="!probeModelHasOptions" class="cell-sub">{{ pd('creds.probeModelNoBindingsHint') }}</div>
            </template>
            <code v-if="selected.default_probe_model" class="mono-sm" style="margin-top:4px;display:block">{{ selected.default_probe_model }}</code>
            <span v-else class="cell-muted">{{ pd('creds.probeModelUnset') }}</span>
            <div class="cell-sub">{{ sourceLabel(selected.default_probe_model_source) }}</div>
            <div v-if="canManageCreds" class="btn-row">
              <button class="btn btn-sm btn-primary" @click="setDefaultModel">{{ pd('creds.probeSave') }}</button>
              <button class="btn btn-sm" :disabled="selectedDefaultModel === ''" @click="clearDefaultModel">{{ pd('creds.probeClear') }}</button>
              <button class="btn btn-sm" @click="repickDefault">{{ pd('creds.probeRepick') }}</button>
            </div>
          </div>

          <details class="drawer-section drawer-section--collapsible" open>
            <summary class="drawer-section-title">{{ pd('creds.drawerSectionConcurrency') }}</summary>
            <div class="field-grid">
              <div>
                <label class="field-label">{{ pd('creds.drawerConcurrency') }}</label>
                <input v-model.number="selected.concurrency_limit" type="number" min="0" class="field-input" :disabled="!canManageCreds" />
              </div>
              <div>
                <label class="field-label">{{ pd('creds.drawerFpSlot') }}</label>
                <div class="cell-muted" style="margin-bottom:4px">
                  <template v-if="selected.fp_slot_limit != null">
                    {{ selected.fp_slots_used ?? 0 }}/{{ selected.fp_slot_limit }}
                    <span v-if="(selected.fp_slots_free ?? 0) === 0" class="cell-sub--danger">{{ pd('creds.drawerFpSlotFull') }}</span>
                  </template>
                  <template v-else>{{ pd('creds.drawerFpSlotInfinite') }}</template>
                </div>
                <input
                  v-model.number="selected.fp_slot_limit"
                  type="number"
                  min="1"
                  :disabled="!canManageCreds"
                  :max="selected.concurrency_limit && selected.concurrency_limit > 0 ? selected.concurrency_limit : 10000"
                  class="field-input"
                  :placeholder="`${pd('creds.drawerFpSlotSuggestPrefix')}${selectedFpSlotHint}`"
                  :title="pd('creds.drawerFpSlotSuggestTitle', { n: selectedFpSlotHint })"
                  @input="selectedFpSlotTouched = true"
                />
                <div class="form-hint" style="display:flex;justify-content:space-between;align-items:center">
                  <span>
                    <template v-if="selectedFpSlotTouched">{{ pd('creds.drawerFpSlotHintTouched') }}</template>
                    <template v-else>{{ pd('creds.drawerFpSlotHintAuto', { n: selectedFpSlotHint }) }}</template>
                  </span>
                  <button
                    v-if="selectedFpSlotTouched && selected.fp_slot_limit !== selectedFpSlotHint"
                    class="btn btn-sm btn-ghost"
                    type="button"
                    @click="resetSelectedFpSlot"
                    :title="pd('creds.drawerFpSlotResetTitle')"
                  >{{ pd('creds.drawerFpSlotReset') }}</button>
                </div>
                <div v-if="selected.fp_slot_limit != null && canManageCreds" class="btn-row" style="margin-top:4px">
                  <button class="btn btn-sm btn-warning-outline" @click="resetFpSlots" :title="pd('creds.drawerFpSlotResetTitle')">
                    {{ pd('creds.drawerFpSlotResetBtn') }}
                  </button>
                  <button class="btn btn-sm" @click="loadFpSlotStats" :disabled="fpSlotStatsLoading" :title="pd('creds.drawerFpSlotDetailsTitle')">
                    {{ fpSlotStatsLoading ? pd('creds.drawerFpSlotDetailsLoading') : pd('creds.drawerFpSlotDetails') }}
                  </button>
                </div>
                <div v-if="saveMsg && saveMsgKind === 'fp_slot_exceeds_concurrency'" class="cell-sub cell-sub--danger" style="display:flex;justify-content:space-between;align-items:center;gap:8px">
                  <span>{{ saveMsg }}</span>
                  <button
                    class="btn btn-sm btn-warning-outline"
                    type="button"
                    @click="recoverFromRejection('edit')"
                    :title="pd('creds.drawerRecoverSuggestedTitle')"
                  >{{ pd('creds.drawerRecoverSuggestedBtn') }}</button>
                </div>
              </div>
            </div>
            <div class="field-grid" style="margin-top:8px">
              <div>
                <label class="field-label">{{ pd('creds.drawerPacingMode') }}</label>
                <select
                  v-model="selected.concurrency_mode"
                  class="field-input"
                  :disabled="!canManageCreds"
                >
                  <option value="concurrency">{{ pd('creds.pacingModeConcurrency') }}</option>
                  <option value="rpm">{{ pd('creds.pacingModeRPM') }}</option>
                  <option value="tpm">{{ pd('creds.pacingModeTPM') }}</option>
                  <option value="rpm_and_concurrent">{{ pd('creds.pacingModeComposite') }}</option>
                  <option value="disabled">{{ pd('creds.pacingModeDisabled') }}</option>
                </select>
                <div class="form-hint">{{ pd('creds.pacingModeHint') }}</div>
              </div>
              <div v-if="usesRPMLimit">
                <label class="field-label">{{ pd('creds.drawerRPMLimit') }}</label>
                <input
                  v-model.number="selected.rpm_limit"
                  type="number"
                  min="0"
                  class="field-input"
                  :disabled="!canManageCreds"
                />
                <div class="form-hint">{{ pd('creds.drawerRPMLimitHint') }}</div>
              </div>
              <div v-if="usesTPMLimit">
                <label class="field-label">{{ pd('creds.drawerTPMLimit') }}</label>
                <input
                  v-model.number="selected.tpm_limit"
                  type="number"
                  min="0"
                  class="field-input"
                  :disabled="!canManageCreds"
                />
                <div class="form-hint">{{ pd('creds.drawerTPMLimitHint') }}</div>
              </div>
              <div>
                <label class="field-label">{{ pd('creds.drawerQueueDepth') }}</label>
                <input
                  v-model.number="selected.max_queue_depth"
                  type="number"
                  min="0"
                  class="field-input"
                  :disabled="!canManageCreds"
                />
                <div class="form-hint">{{ pd('creds.drawerQueueDepthHint') }}</div>
              </div>
              <div>
                <label class="field-label">{{ pd('creds.drawerQueueWaitMs') }}</label>
                <input
                  v-model.number="selected.max_queue_wait_ms"
                  type="number"
                  min="0"
                  class="field-input"
                  :disabled="!canManageCreds"
                />
                <div class="form-hint">{{ pd('creds.drawerQueueWaitMsHint') }}</div>
              </div>
            </div>
            <div
              v-if="selected.concurrency_mode === 'rpm_and_concurrent'"
              class="form-hint"
              style="margin-top:6px"
            >
              {{ pd('creds.pacingModeCompositeNotice') }}
            </div>
            <div class="field-grid" style="margin-top:8px">
              <div>
                <label class="field-label">{{ pd('creds.drawerEffectiveAt') }}</label>
                <KxDatePicker
                  :model-value="asDateInput(selected.effective_at)"
                  type="datetime"
                  :disabled="!canManageCreds"
                  @update:model-value="onEffectiveInput"
                />
              </div>
              <div>
                <label class="field-label">{{ pd('creds.drawerExpiresAt') }}</label>
                <KxDatePicker
                  :model-value="asDateInput(selected.expires_at)"
                  type="datetime"
                  :disabled="!canManageCreds"
                  @update:model-value="onExpiresInput"
                />
              </div>
            </div>
          </details>

          <!-- 2026-09-13 migration 701: balance-floor guard. Floors default to
               NULL (disabled); the guard pulls a credential below any
               configured floor (quota_state='balance_exhausted' +
               reason='balance_floor', never manual_disabled) and restores it
               once the quota clears the hysteresis band. PATCH contract:
               omitted field = no change, 0 = clear. -->
          <details class="drawer-section drawer-section--collapsible">
            <summary class="drawer-section-title">{{ pd('creds.drawerSectionBalanceFloor') }}</summary>
            <!-- migration 721: current balance + on-demand vendor probe (⟳),
                 same contract as the /providers drawer. ✏️ = manual entry
                 (auto probes skip it for 24h), 🛰 = API probe. -->
            <div class="info-row">
              <span>{{ pd('creds.usageBalancePrefix') }}: {{ money(selected.balance_usd) }}</span>
              <button
                v-if="canManageCreds"
                class="btn btn-ghost btn-sm"
                type="button"
                style="padding:2px 4px"
                :disabled="refreshingBalance[selected.id]"
                :title="pr('credential.row.balanceRefreshTooltip')"
                @click="refreshBalance"
              ><Clock v-if="refreshingBalance[selected.id]" /><Refresh v-else /></button>
            </div>
            <div v-if="selected.balance_source" class="cell-sub" :title="pr(selected.balance_source === 'manual' ? 'credential.row.balanceSourceManual' : 'credential.row.balanceSourceApi')">
              <template v-if="selected.balance_source === 'manual'">✏️ {{ pr('credential.row.balanceSourceManual') }}</template>
              <template v-else>🛰 {{ pr('credential.row.balanceSourceApi') }}</template>
              <template v-if="selected.balance_last_checked_at"> · {{ timeText(selected.balance_last_checked_at) }}</template>
            </div>
            <div v-if="selected.balance_error" class="cell-sub cell-sub--danger">⚠️ {{ selected.balance_error }}</div>
            <div v-if="balanceRefreshError[selected.id]" class="cell-sub cell-sub--danger">⚠️ {{ balanceRefreshError[selected.id] }}</div>
            <div class="field-grid" style="margin-top:8px">
              <div>
                <label class="field-label">{{ pd('creds.drawerFloorUsd') }}</label>
                <input
                  v-model.number="selected.balance_floor_usd"
                  type="number"
                  step="0.01"
                  min="0"
                  class="field-input"
                  :disabled="!canManageCreds"
                  :placeholder="pd('creds.floorPlaceholderZeroClears')"
                />
              </div>
              <div>
                <label class="field-label">{{ pd('creds.drawerFloorTokens') }}</label>
                <input
                  v-model.number="selected.quota_floor_tokens"
                  type="number"
                  step="1000"
                  min="0"
                  class="field-input"
                  :disabled="!canManageCreds"
                  :placeholder="pd('creds.floorPlaceholderZeroClears')"
                />
              </div>
            </div>
            <div class="field-grid" style="margin-top:8px">
              <div>
                <label class="field-label">{{ pd('creds.drawerFloorPercent') }}</label>
                <input
                  v-model.number="selected.quota_floor_percent"
                  type="number"
                  step="1"
                  min="0"
                  max="100"
                  class="field-input"
                  :disabled="!canManageCreds"
                  :placeholder="pd('creds.floorPlaceholderZeroClears')"
                />
              </div>
              <div>
                <label class="field-label">{{ pd('creds.planQuotaProbeTitle') }}</label>
                <div v-if="selected.plan_quota_kind" class="cell-muted">
                  {{ selected.plan_quota_kind }}<template v-if="selected.plan_quota_used_percent != null"> · {{ selected.plan_quota_used_percent }}%</template><template v-if="selected.plan_quota_remaining_tokens != null"> · {{ pd('creds.planQuotaRemainingTokens') }} {{ selected.plan_quota_remaining_tokens }}</template>
                  <div class="cell-sub">{{ timeText(selected.plan_quota_checked_at) }}</div>
                </div>
                <div v-else class="cell-muted">{{ pd('creds.planQuotaNone') }}</div>
              </div>
            </div>
            <div class="cell-sub" style="margin-top:4px">{{ pd('creds.floorHint') }}</div>
          </details>

          <details class="drawer-section drawer-section--collapsible">
            <summary class="drawer-section-title">{{ pd('creds.drawerSectionUsage') }}</summary>
            <div>{{ selected.total_requests }} {{ pd('creds.requestCountSuffix') }} · {{ money(selected.total_cost_usd) }}</div>
            <div class="cell-sub">{{ pd('creds.usageBalancePrefix') }} {{ money(selected.quota_summary?.remaining_usd ?? null) }}</div>
          </details>

          <details class="drawer-section drawer-section--collapsible">
            <summary class="drawer-section-title">{{ pd('creds.drawerSectionTags') }}</summary>
            <input
              :value="(selected.tags ?? []).join(', ')"
              class="field-input"
              :disabled="!canManageCreds"
              :placeholder="pd('creds.drawerTagsPlaceholder')"
              @input="onTagsInput"
            />
          </details>

          <div v-if="fpSlotStats" class="drawer-section">
            <div class="drawer-section-title">{{ pd('creds.drawerSectionFpSlots') }}</div>
            <div v-if="fpSlotStats.unlimited" class="cell-muted">{{ fpSlotStats.message }}</div>
            <FpSlotVisualizer
              v-else-if="fpSlotStats.slot_limit && fpSlotStats.details"
              :details="fpSlotStats.details"
              :slot-limit="fpSlotStats.slot_limit"
              @release="releaseFpSlot"
            />
            <div v-else-if="fpSlotStats.details" class="cell-muted">{{ pd('creds.drawerFpSlotsEmpty') }}</div>
          </div>

          <div v-if="canManageCreds" class="drawer-section drawer-section--danger">
            <div class="drawer-section-title">{{ pd('creds.drawerSectionDanger') }}</div>
            <div class="btn-row">
              <button class="btn btn-sm" @click="resetAvailability">{{ pd('creds.drawerResetAvail') }}</button>
              <button class="btn btn-sm" @click="resetQuota">{{ pd('creds.drawerResetQuota') }}</button>
              <button class="btn btn-sm" @click="forceRecover">{{ pd('creds.drawerForceRecover') }}</button>
              <button class="btn btn-sm btn-danger-outline" @click="delSelected">{{ pd('creds.drawerDisable') }}</button>
            </div>
          </div>
        </div>

        <div v-if="drawerTab === 'info'" class="drawer-footer">
          <div v-if="saveMsg" class="cell-sub cell-sub--danger">{{ saveMsg }}</div>
          <div class="btn-row btn-row--end">
            <button class="btn btn-ghost" @click="closeDrawer">{{ pd('creds.drawerCancel') }}</button>
            <button v-if="canManageCreds" class="btn btn-primary" :disabled="saving" @click="saveSelected">
              {{ saving ? pd('creds.drawerSaving') : pd('creds.drawerSave') }}
            </button>
          </div>
        </div>
      </div>
    </div>

    <!-- Add Credential Modal -->
    <div class="modal-overlay" v-if="showAddCred" @click.self="showAddCred = false">
      <div class="modal" style="max-width:400px" @click.stop>
        <h3>{{ pd('creds.addCredTitle', { name: provider?.display_name }) }}</h3>
        <div v-if="addCredErr" class="alert alert-danger" style="display:flex;justify-content:space-between;align-items:center;gap:8px">
          <span>{{ addCredErr }}</span>
          <button
            v-if="addCredErrKind === 'fp_slot_exceeds_concurrency'"
            class="btn btn-sm btn-warning-outline"
            type="button"
            @click="recoverFromRejection('add')"
            :title="pd('creds.drawerRecoverSuggestedTitle')"
          >{{ pd('creds.drawerRecoverSuggestedBtn') }}</button>
        </div>
        <div class="form-group">
          <label>{{ pd('creds.addCredApiKey') }}</label>
          <input v-model="addCredKey" type="password" placeholder="sk-…" autocomplete="off" />
        </div>
        <div class="form-group">
          <label>{{ pd('creds.addCredLabel') }}</label>
          <input v-model="addCredLabel" :placeholder="pd('creds.addCredLabelPlaceholder')" />
        </div>
        <div class="form-group" style="display:grid;grid-template-columns:1fr 1fr;gap:12px">
          <div>
            <label>{{ pd('creds.addCredConcurrency') }}</label>
            <input
              v-model.number="addCredConcurrency"
              type="number"
              min="0"
              :placeholder="pd('creds.addCredConcurrencyPlaceholder')"
            />
            <div class="form-hint">{{ pd('creds.addCredConcurrencyHint') }}</div>
          </div>
          <div>
            <label>{{ pd('creds.addCredFpSlot') }}</label>
            <input
              v-model.number="addCredFpSlot"
              type="number"
              min="1"
              :max="addCredConcurrency && addCredConcurrency > 0 ? addCredConcurrency : 10000"
              :placeholder="`${pd('creds.drawerFpSlotSuggestPrefix')}${addCredFpSlotHint}`"
              @input="addCredFpSlotTouched = true"
            />
            <div class="form-hint">
              {{ pd('creds.addCredFpSlotHint', { n: addCredFpSlotHint }) }}
            </div>
          </div>
        </div>
        <div style="display:flex;gap:8px;justify-content:flex-end;margin-top:16px">
          <button class="btn btn-ghost" @click="showAddCred = false">{{ pd('creds.addCredCancel') }}</button>
          <button class="btn btn-primary" @click="submitAddCred" :disabled="addCredSaving">
            {{ addCredSaving ? pd('creds.addCredAdding') : pd('creds.addCredAdd') }}
          </button>
        </div>
      </div>
    </div>

    <!-- Rotate API Key Modal — unified credential secret route. -->
    <div class="modal-overlay" v-if="rotateModalOpen" @click.self="rotateModalOpen = false">
      <div class="modal" style="max-width:480px" @click.stop>
        <h3>{{ pd('creds.apiKeyRotateTitle') }}</h3>
        <div class="alert alert-warn" style="display:flex;justify-content:space-between;align-items:center;gap:8px">
          <span>{{ pd('creds.apiKeyWarningRotate') }}</span>
        </div>
        <div v-if="rotateErr" class="alert alert-danger">{{ rotateErr }}</div>
        <div class="form-group">
          <label>{{ pd('creds.apiKeyRotateNewKeyLabel') }}</label>
          <input v-model="rotateNewApiKey" type="password" autocomplete="off" />
        </div>
        <div class="form-group">
          <label>{{ pd('creds.apiKeyRotateConfirmLabel') }}</label>
          <input v-model="rotateNewApiKeyConfirm" type="password" autocomplete="off" />
        </div>
        <div style="display:flex;gap:8px;justify-content:flex-end;margin-top:16px">
          <button class="btn btn-ghost" type="button" @click="rotateModalOpen = false">{{ pd('creds.drawerCancel') }}</button>
          <button class="btn btn-primary" type="button" @click="submitRotate" :disabled="rotateSubmitting">
            {{ rotateSubmitting ? pd('creds.apiKeyRotating') : pd('creds.apiKeyRotateSubmit') }}
          </button>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.cred-table {
  width: 100%;
  font-size: 12px;
}
.cred-row {
  cursor: pointer;
}
.cred-row:hover td {
  background: color-mix(in srgb, var(--accent) 6%, transparent);
}
.cred-row--disabled td {
  background: rgba(220, 38, 38, 0.06);
}
.cred-row:focus-visible {
  outline: 2px solid var(--accent);
  outline-offset: -2px;
}
.cred-label {
  font-weight: 500;
}
.cred-meta,
.cell-sub {
  font-size: 11px;
  color: var(--muted);
  margin-top: 2px;
}
.form-hint {
  font-size: 11px;
  color: var(--muted);
  margin-top: 2px;
}
.cell-sub--danger {
  color: var(--danger);
}
.cell-sub--warn {
  color: var(--warning);
}
.drawer-key-wrap {
  margin-top: 4px;
}
.cell-muted {
  font-size: 11px;
  color: var(--muted);
}
.mono-sm {
  font-family: ui-monospace, monospace;
  font-size: 11px;
}
.key-fingerprint {
  font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, monospace;
  font-size: 11px;
  color: var(--text);
  margin: 4px 0;
  word-break: break-all;
}
.drawer-key {
  margin-top: 4px;
  padding: 8px;
  background: var(--bg-subtle);
  border-radius: 4px;
}
.drawer-sub {
  font-size: 12px;
  color: var(--muted);
  margin-top: 4px;
}
.drawer-body {
  flex: 1;
  overflow-y: auto;
}
.drawer-footer {
  margin-top: auto;
  padding-top: 16px;
  border-top: 1px solid var(--border);
}
.field-label {
  display: block;
  font-size: 11px;
  color: var(--muted);
  margin-bottom: 4px;
}
.field-input {
  width: 100%;
  padding: 8px 8px;
  font-size: 13px;
  background: var(--card);
  border: 1px solid var(--border);
  border-radius: 6px;
  color: var(--text);
  margin-bottom: 8px;
}
.field-input:focus {
  border-color: var(--accent);
  outline: none;
}
.field-grid {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 12px;
}
.manual-toggle {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-top: 8px;
  font-size: 13px;
  cursor: pointer;
}
.info-row {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-bottom: 4px;
}
.btn-row {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  margin-top: 8px;
}
.btn-row--end {
  justify-content: flex-end;
}
.btn-danger-outline {
  color: var(--danger);
  border-color: var(--danger);
}
.btn-warning-outline {
  color: var(--warning);
  border-color: var(--warning);
  background: transparent;
}
.btn-warning-outline:hover {
  background: var(--warning-bg);
}
.drawer-section--danger {
  padding-top: 12px;
  border-top: 1px dashed var(--border);
}
.drawer-section--collapsible > summary.drawer-section-title {
  cursor: pointer;
  list-style: none;
  display: flex;
  align-items: center;
  gap: 4px;
  user-select: none;
}
.drawer-section--collapsible > summary.drawer-section-title::-webkit-details-marker {
  display: none;
}
.drawer-section--collapsible > summary.drawer-section-title::before {
  content: '▸';
  font-size: 11px;
  color: var(--muted);
  transition: transform 0.15s var(--kx-motion-ease-out);
}
.drawer-section--collapsible[open] > summary.drawer-section-title::before {
  content: '▾';
}
.fp-slot-summary {
  display: none; /* Moved to FpSlotVisualizer */
}
.probe-status {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  margin-top: 8px;
  font-size: 12px;
}
.probe-status--loading {
  color: var(--accent);
}
.probe-spinner {
  display: inline-block;
  width: 10px;
  height: 10px;
  border: 2px solid color-mix(in srgb, var(--accent) 30%, transparent);
  border-top-color: var(--accent);
  border-radius: 50%;
  animation: probe-spin 0.8s linear infinite;
}
@keyframes probe-spin {
  to {
    transform: rotate(360deg);
  }
}

/* ── 2026-10-27 第 17 增量（AI 痕迹门 V3 · 插值形态）：图标尺寸 ──
   element-plus 图标是裸 <svg viewBox="0 0 1024 1024">，**不带 width/height**
   ⇒ 浏览器按包含块宽度渲染（会撑爆布局）⇒ 必须显式定尺寸。 */
.btn.btn-ghost.btn-sm > svg { width: 12px; height: 12px; }

/* 2026-10-27 第 26 增量：空间移动的 reduced-motion 路径（impeccable animate.md:77）。
   颜色 / 透明度反馈保留（那是「有意义的状态变化」），只把**空间移动**停下来。 */
@media (prefers-reduced-motion: reduce) {
  .drawer-section--collapsible > summary.drawer-section-title::before { transition: none; }
}
</style>
