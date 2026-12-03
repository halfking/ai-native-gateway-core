<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { surfaceError } from '../i18n/errorSurface'
import { ref, onMounted, computed } from 'vue'
import { listSettings, updateSpecSetting, SettingItem } from '../api/settings'
import { req } from '../api/_core'
import { fmtDateTime24h } from '../i18n/useFormat'
import { useActionMessage } from '../composables/useActionMessage'
import AppSpinner from '../components/AppSpinner.vue'
import CollapsibleFilterSection from '../components/ui/CollapsibleFilterSection.vue'
import { CircleCheck } from '@element-plus/icons-vue'

const { t } = useI18n({ useScope: 'global' })

// ========== 标签页控制 ==========
const activeTab = ref<'overview' | 'config' | 'records'>('overview')

// ========== 统计数据类型 ==========
interface ComplianceStats {
  total_checks: number
  pii_hits: number
  secret_hits: number
  toxicity_hits: number
  jailbreak_hits: number
  avg_latency_ms: number
  last_updated: string
}

interface ComplianceRecord {
  id: number
  session_id: string
  tenant_id: string
  check_type: string
  hit_type: string
  severity: number
  redacted: boolean
  content_preview: string
  evidence?: string
  created_at: string
}

// ========== 配置数据类型 ==========
interface OutputComplianceConfig {
  enabled: boolean
  redaction_mode: string
  pii_engine: string
  toxicity_engine: string
  check_pii: boolean
  check_toxicity: boolean
  check_bias: boolean
  check_hallucination: boolean
  check_secrets: boolean
  check_internal_ip: boolean
  check_jailbreak_response: boolean
  pii_threshold: number
  toxicity_threshold: number
  auto_redact: boolean
  redact_email: boolean
  redact_phone: boolean
  redact_id_card: boolean
  redact_credit_card: boolean
  redact_bank_card: boolean
  redact_jwt: boolean
  redact_password: boolean
  block_message: string
  sampling_rate: number
  retention_days: number
}

// ========== 状态 ==========
const stats = ref<ComplianceStats | null>(null)
const statsLoading = ref(false)
const statsError = ref('')

const records = ref<ComplianceRecord[]>([])
const recordsLoading = ref(false)
const recordsPage = ref(1)
const recordsTotal = ref(0)
const recordsSize = ref(50)

// 2026-10-03：原来 catch 只写 `records = []; recordsTotal = 0`。
// 这是**合规页**，「0 条命中」是一句会被当作结论引用的事实陈述——
// 查不到 ≠ 没有违规。原注释写「API不存在时使用空数据」，把一个
// 取不到说成了「没有」。同时 `recordsTotal = 0` 还会把分页文案
// 渲染成「共 0 条」，让同一句假话出现两次。
const recordsError = ref('')

const config = ref<OutputComplianceConfig>({
  enabled: false,
  redaction_mode: 'owner_mismatch',
  pii_engine: 'regex',
  toxicity_engine: 'keyword',
  check_pii: true,
  check_toxicity: false,
  check_bias: false,
  check_hallucination: false,
  check_secrets: true,
  check_internal_ip: true,
  check_jailbreak_response: true,
  pii_threshold: 0.7,
  toxicity_threshold: 0.8,
  auto_redact: true,
  redact_email: true,
  redact_phone: true,
  redact_id_card: true,
  redact_credit_card: true,
  redact_bank_card: false,
  redact_jwt: true,
  redact_password: true,
  block_message: 'Content blocked due to compliance policy',
  sampling_rate: 1.0,
  retention_days: 90,
})

const configLoading = ref(false)
const configSaving = ref(false)
// 审计 R3#10：操作反馈条统一走 useActionMessage（自动消失/计时器清理收敛）。
const { message: configSuccess, error: configError, notifySuccess, notifyError, clearError: clearConfigError } = useActionMessage()

const filterTenantID = ref('')
const filterCheckType = ref('')
const filterHitType = ref('')

// 2026-11-18 筛选收纳轮：生效条件 chips + 清空回调
const recordFilterChips = computed(() => {
  const chips: Array<{ key: string; label: string; onRemove: () => void }> = []
  if (filterTenantID.value.trim()) {
    chips.push({ key: 'tenant', label: `${t('outputCompliance.filter.tenantID')}: ${filterTenantID.value.trim()}`, onRemove: () => { filterTenantID.value = '' } })
  }
  if (filterCheckType.value) {
    const key = `outputCompliance.checkType.${filterCheckType.value}`
    chips.push({ key: 'checkType', label: `${t('outputCompliance.filter.allCheckTypes').replace(/^[^:]*:/, '').trim() || t('outputCompliance.filter.checkTypeLabel')}: ${t(key)}`, onRemove: () => { filterCheckType.value = '' } })
  }
  return chips
})

function resetRecordFilters() {
  filterTenantID.value = ''
  filterCheckType.value = ''
  recordsPage.value = 1
  loadRecords()
}

const totalPages = computed(() => Math.max(1, Math.ceil(recordsTotal.value / recordsSize.value)))

// ========== 加载统计数据 ==========
async function loadStats() {
  statsLoading.value = true
  statsError.value = ''
  try {
    const params = new URLSearchParams()
    if (filterTenantID.value) params.append('tenant_id', filterTenantID.value)
    const url = `/api/admin/output-compliance/stats${params.toString() ? '?' + params.toString() : ''}`
    const data = await req<Partial<ComplianceStats> & { blocked?: number; total_issues?: number }>('GET', url)
    // 2026-10-03：这里原本直接把响应赋给 stats.value。响应成功但**字段对不上**时
    // （后端实际给的是 { blocked, pending_reviews, total_issues }，视图要的是
    // total_checks/pii_hits/…），模板第 326 行 `stats.total_checks.toLocaleString()`
    // 对 undefined 调用 → TypeError → 整页白屏。
    // 失败路径有 catch 填零，成功路径却没有归一化 —— 白屏恰恰发生在「接口通了」之后。
    // 一律按视图契约补齐，缺字段记 0。
    stats.value = {
      total_checks: data.total_checks ?? data.total_issues ?? 0,
      pii_hits: data.pii_hits ?? 0,
      secret_hits: data.secret_hits ?? 0,
      toxicity_hits: data.toxicity_hits ?? 0,
      jailbreak_hits: data.jailbreak_hits ?? 0,
      avg_latency_ms: data.avg_latency_ms ?? 0,
      last_updated: data.last_updated ?? new Date().toISOString(),
    }
  } catch (e: unknown) {
    statsError.value = surfaceError(e)
    // 如果API不存在，使用模拟数据
    stats.value = {
      total_checks: 0,
      pii_hits: 0,
      secret_hits: 0,
      toxicity_hits: 0,
      jailbreak_hits: 0,
      avg_latency_ms: 0,
      last_updated: new Date().toISOString(),
    }
  } finally {
    statsLoading.value = false
  }
}

// ========== 加载命中记录 ==========
async function loadRecords() {
  recordsLoading.value = true
  try {
    const params = new URLSearchParams()
    if (filterTenantID.value) params.append('tenant_id', filterTenantID.value)
    if (filterCheckType.value) params.append('check_type', filterCheckType.value)
    if (filterHitType.value) params.append('hit_type', filterHitType.value)
    params.append('limit', recordsSize.value.toString())
    params.append('offset', ((recordsPage.value - 1) * recordsSize.value).toString())
    const url = `/api/admin/output-compliance/records?${params.toString()}`
    const data = await req<{ records: ComplianceRecord[]; total: number }>('GET', url)
    records.value = data.records || []
    recordsTotal.value = data.total || 0
    recordsError.value = ''
  } catch (e: unknown) {
    records.value = []
    recordsTotal.value = 0
    recordsError.value = e instanceof Error && e.message ? e.message : t('outputCompliance.recordsLoadFailed')
  } finally {
    recordsLoading.value = false
  }
}

// ========== 加载配置 ==========
async function loadConfig() {
  configLoading.value = true
  clearConfigError()
  try {
    const settings = await listSettings({ category: 'output_compliance' })
    const items = 'items' in settings ? settings.items : (settings as unknown as SettingItem[])

    // 映射配置
    const mapping: Record<string, keyof OutputComplianceConfig> = {
      'output_compliance.enabled': 'enabled',
      'output_compliance.redaction_mode': 'redaction_mode',
      'output_compliance.pii_engine': 'pii_engine',
      'output_compliance.toxicity_engine': 'toxicity_engine',
      'output_compliance.check_pii': 'check_pii',
      'output_compliance.check_toxicity': 'check_toxicity',
      'output_compliance.check_bias': 'check_bias',
      'output_compliance.check_hallucination': 'check_hallucination',
      'output_compliance.check_secrets': 'check_secrets',
      'output_compliance.check_internal_ip': 'check_internal_ip',
      'output_compliance.check_jailbreak_response': 'check_jailbreak_response',
      'output_compliance.pii_threshold': 'pii_threshold',
      'output_compliance.toxicity_threshold': 'toxicity_threshold',
      'output_compliance.auto_redact': 'auto_redact',
      'output_compliance.redact_email': 'redact_email',
      'output_compliance.redact_phone': 'redact_phone',
      'output_compliance.redact_id_card': 'redact_id_card',
      'output_compliance.redact_credit_card': 'redact_credit_card',
      'output_compliance.redact_bank_card': 'redact_bank_card',
      'output_compliance.redact_jwt': 'redact_jwt',
      'output_compliance.redact_password': 'redact_password',
      'output_compliance.block_message': 'block_message',
      'output_compliance.sampling_rate': 'sampling_rate',
      'output_compliance.retention_days': 'retention_days',
    }

    for (const item of items) {
      if (item && item.key && mapping[item.key]) {
        const configKey = mapping[item.key]
        const value = item.value
        if (typeof config.value[configKey] === 'boolean') {
          (config.value as any)[configKey] = value === 'true' || value === true
        } else if (typeof config.value[configKey] === 'number') {
          (config.value as any)[configKey] = Number(value)
        } else {
          (config.value as any)[configKey] = value
        }
      }
    }
  } catch (e: unknown) {
    notifyError(surfaceError(e))
  } finally {
    configLoading.value = false
  }
}

// ========== 保存配置 ==========
async function saveConfig() {
  configSaving.value = true
  clearConfigError()
  try {
    const mapping: Record<keyof OutputComplianceConfig, string> = {
      enabled: 'output_compliance.enabled',
      redaction_mode: 'output_compliance.redaction_mode',
      pii_engine: 'output_compliance.pii_engine',
      toxicity_engine: 'output_compliance.toxicity_engine',
      check_pii: 'output_compliance.check_pii',
      check_toxicity: 'output_compliance.check_toxicity',
      check_bias: 'output_compliance.check_bias',
      check_hallucination: 'output_compliance.check_hallucination',
      check_secrets: 'output_compliance.check_secrets',
      check_internal_ip: 'output_compliance.check_internal_ip',
      check_jailbreak_response: 'output_compliance.check_jailbreak_response',
      pii_threshold: 'output_compliance.pii_threshold',
      toxicity_threshold: 'output_compliance.toxicity_threshold',
      auto_redact: 'output_compliance.auto_redact',
      redact_email: 'output_compliance.redact_email',
      redact_phone: 'output_compliance.redact_phone',
      redact_id_card: 'output_compliance.redact_id_card',
      redact_credit_card: 'output_compliance.redact_credit_card',
      redact_bank_card: 'output_compliance.redact_bank_card',
      redact_jwt: 'output_compliance.redact_jwt',
      redact_password: 'output_compliance.redact_password',
      block_message: 'output_compliance.block_message',
      sampling_rate: 'output_compliance.sampling_rate',
      retention_days: 'output_compliance.retention_days',
    }

    for (const [key, settingKey] of Object.entries(mapping)) {
      await updateSpecSetting(settingKey, { value: (config.value as any)[key] })
    }
    notifySuccess(t('outputCompliance.config.saveSuccess'))
  } catch (e: unknown) {
    notifyError(surfaceError(e))
  } finally {
    configSaving.value = false
  }
}

// ========== 辅助函数 ==========
function changeRecordsPage(delta: number) {
  const next = recordsPage.value + delta
  if (next < 1 || next > totalPages.value) return
  recordsPage.value = next
  loadRecords()
}

function severityColor(severity: number): string {
  if (severity >= 8) return '#ef4444'
  if (severity >= 5) return '#f59e0b'
  return '#10b981'
}

onMounted(() => {
  loadStats()
  loadRecords()
  if (activeTab.value === 'config') {
    loadConfig()
  }
})
</script>

<template>
  <div class="output-compliance-view">
    <div class="view-header">
      <h2>{{ t('outputCompliance.title') }}</h2>
      <p class="view-subtitle">{{ t('outputCompliance.subtitle') }}</p>
      <RouterLink to="/admin/sanitize-rules" class="btn">{{ t('sanitizeRules.title') }}</RouterLink>
    </div>

    <!-- 标签页 -->
    <div class="tab-bar">
      <button
        class="tab-btn"
        :class="{ active: activeTab === 'overview' }"
        @click="activeTab = 'overview'; loadStats()"
      >
        {{ t('outputCompliance.tabs.overview') }}
      </button>
      <button
        class="tab-btn"
        :class="{ active: activeTab === 'records' }"
        @click="activeTab = 'records'; loadRecords()"
      >
        {{ t('outputCompliance.tabs.records') }}
      </button>
      <button
        class="tab-btn"
        :class="{ active: activeTab === 'config' }"
        @click="activeTab = 'config'; loadConfig()"
      >
        {{ t('outputCompliance.tabs.config') }}
      </button>
    </div>

    <!-- 概览标签页 -->
    <div v-if="activeTab === 'overview'">
      <AppSpinner v-if="statsLoading" :label="t('outputCompliance.loading')" />
      <div v-else-if="statsError" class="error-banner">⚠️ {{ statsError }}</div>
      <div v-else-if="stats" class="stats-grid">
        <div class="stat-card">
          <div class="stat-label">{{ t('outputCompliance.stats.totalChecks') }}</div>
          <div class="stat-value">{{ stats.total_checks.toLocaleString() }}</div>
        </div>
        <div class="stat-card">
          <div class="stat-label">{{ t('outputCompliance.stats.piiHits') }}</div>
          <div class="stat-value stat-danger">{{ stats.pii_hits.toLocaleString() }}</div>
        </div>
        <div class="stat-card">
          <div class="stat-label">{{ t('outputCompliance.stats.secretHits') }}</div>
          <div class="stat-value stat-danger">{{ stats.secret_hits.toLocaleString() }}</div>
        </div>
        <div class="stat-card">
          <div class="stat-label">{{ t('outputCompliance.stats.toxicityHits') }}</div>
          <div class="stat-value stat-warn">{{ stats.toxicity_hits.toLocaleString() }}</div>
        </div>
        <div class="stat-card">
          <div class="stat-label">{{ t('outputCompliance.stats.jailbreakHits') }}</div>
          <div class="stat-value stat-warn">{{ stats.jailbreak_hits.toLocaleString() }}</div>
        </div>
        <div class="stat-card">
          <div class="stat-label">{{ t('outputCompliance.stats.avgLatency') }}</div>
          <div class="stat-value">{{ stats.avg_latency_ms.toFixed(0) }} ms</div>
        </div>
      </div>
    </div>

    <!-- 命中记录标签页 -->
    <div v-if="activeTab === 'records'">
      <!-- 筛选（2026-11-18 筛选收纳轮：默认收拢，生效条件 chips 常驻头部） -->
      <CollapsibleFilterSection :chips="recordFilterChips" @reset="resetRecordFilters">
        <template #actions>
          <button class="btn-primary" @click="recordsPage = 1; loadRecords()">
            {{ t('outputCompliance.search') }}
          </button>
        </template>
        <input
          v-model="filterTenantID"
          type="text"
          :placeholder="t('outputCompliance.filter.tenantID')"
          class="filter-input"
        />
        <select v-model="filterCheckType" class="filter-select">
          <option value="">{{ t('outputCompliance.filter.allCheckTypes') }}</option>
          <option value="pii">{{ t('outputCompliance.checkType.pii') }}</option>
          <option value="secret">{{ t('outputCompliance.checkType.secret') }}</option>
          <option value="toxicity">{{ t('outputCompliance.checkType.toxicity') }}</option>
          <option value="jailbreak">{{ t('outputCompliance.checkType.jailbreak') }}</option>
        </select>
      </CollapsibleFilterSection>

      <!-- 记录列表 -->
      <div v-if="recordsError" class="error-banner" role="alert">
        ⚠️ {{ recordsError }}
      </div>
      <div class="table-container">
        <table class="data-table">
          <thead>
            <tr>
              <th>{{ t('outputCompliance.tableHeaders.id') }}</th>
              <th>{{ t('outputCompliance.tableHeaders.session') }}</th>
              <th>{{ t('outputCompliance.tableHeaders.tenant') }}</th>
              <th>{{ t('outputCompliance.tableHeaders.checkType') }}</th>
              <th>{{ t('outputCompliance.tableHeaders.hitType') }}</th>
              <th>{{ t('outputCompliance.tableHeaders.severity') }}</th>
              <th>{{ t('outputCompliance.tableHeaders.redacted') }}</th>
              <th>{{ t('outputCompliance.tableHeaders.content') }}</th>
              <th>{{ t('outputCompliance.tableHeaders.createdAt') }}</th>
            </tr>
          </thead>
          <tbody v-if="recordsLoading">
            <tr>
              <td colspan="9" class="loading-cell">
                <AppSpinner inline :label="t('outputCompliance.loading')" />
              </td>
            </tr>
          </tbody>
          <!-- ⚠️ 这里必须显式排除 recordsError：只加横幅而留着这一格，
               页面会同时说「加载失败」和「没有命中记录」——两句互相矛盾，
               而「没有命中」是会被当真结论引用的那一句。 -->
          <tbody v-else-if="recordsError">
            <tr>
              <td colspan="9" class="empty-cell">{{ t('outputCompliance.recordsNotLoaded') }}</td>
            </tr>
          </tbody>
          <tbody v-else-if="records.length === 0">
            <tr>
              <td colspan="9" class="empty-cell">{{ t('outputCompliance.empty') }}</td>
            </tr>
          </tbody>
          <tbody v-else>
            <tr v-for="rec in records" :key="rec.id">
              <td>{{ rec.id }}</td>
              <td class="session-id">{{ rec.session_id }}</td>
              <td>{{ rec.tenant_id }}</td>
              <td>
                <span class="badge-blue">{{ rec.check_type }}</span>
              </td>
              <td>
                <span class="badge-yellow">{{ rec.hit_type }}</span>
              </td>
              <td :style="{ color: severityColor(rec.severity) }">
                {{ rec.severity.toFixed(1) }}
              </td>
              <td>
                <span :class="rec.redacted ? 'badge-green' : 'badge-gray'">
                  {{ rec.redacted ? t('outputCompliance.yes') : t('outputCompliance.no') }}
                </span>
              </td>
              <td class="content-preview">{{ rec.content_preview }}</td>
              <td class="date-cell">{{ fmtDateTime24h(rec.created_at) }}</td>
            </tr>
          </tbody>
        </table>
      </div>

      <!-- 分页：失败时不渲染。`count: recordsTotal` 在失败时被置 0，
           留着就是「共 0 条」——同一句假话的第二次出现。 -->
      <div v-if="!recordsError" class="pagination">
        <button class="btn-secondary" :disabled="recordsPage <= 1" @click="changeRecordsPage(-1)">
          {{ t('outputCompliance.pagination.previous') }}
        </button>
        <span class="page-info">
          {{ t('outputCompliance.pagination.info', { current: recordsPage, total: totalPages, count: recordsTotal }) }}
        </span>
        <button class="btn-secondary" :disabled="recordsPage >= totalPages" @click="changeRecordsPage(1)">
          {{ t('outputCompliance.pagination.next') }}
        </button>
      </div>
    </div>

    <!-- 配置标签页 -->
    <div v-if="activeTab === 'config'" class="config-panel">
      <AppSpinner v-if="configLoading" :label="t('outputCompliance.config.loading')" />
      <div v-else-if="configError" class="error-banner">⚠️ {{ configError }}</div>
      <div v-else class="config-form">
        <div v-if="configSuccess" class="success-banner"><CircleCheck /> {{ configSuccess }}</div>

        <!-- 开关配置 -->
        <div class="config-section">
          <h3>{{ t('outputCompliance.config.moduleControl') }}</h3>
          <div class="form-row">
            <label>{{ t('outputCompliance.config.enabled') }}</label>
            <input v-model="config.enabled" type="checkbox" class="form-checkbox" />
          </div>
          <div class="form-row">
            <label>{{ t('outputCompliance.config.redactionMode') }}</label>
            <select v-model="config.redaction_mode" class="form-select">
              <option value="off">{{ t('outputCompliance.config.redactionOff') }}</option>
              <option value="always">{{ t('outputCompliance.config.redactionAlways') }}</option>
              <option value="owner_mismatch">{{ t('outputCompliance.config.redactionOwnerMismatch') }}</option>
            </select>
          </div>
        </div>

        <!-- 检测项配置 -->
        <div class="config-section">
          <h3>{{ t('outputCompliance.config.detectionItems') }}</h3>
          <div class="form-row">
            <label>{{ t('outputCompliance.config.checkPII') }}</label>
            <input v-model="config.check_pii" type="checkbox" class="form-checkbox" />
          </div>
          <div class="form-row">
            <label>{{ t('outputCompliance.config.checkToxicity') }}</label>
            <input v-model="config.check_toxicity" type="checkbox" class="form-checkbox" />
          </div>
          <div class="form-row">
            <label>{{ t('outputCompliance.config.checkSecrets') }}</label>
            <input v-model="config.check_secrets" type="checkbox" class="form-checkbox" />
          </div>
          <div class="form-row">
            <label>{{ t('outputCompliance.config.checkInternalIP') }}</label>
            <input v-model="config.check_internal_ip" type="checkbox" class="form-checkbox" />
          </div>
          <div class="form-row">
            <label>{{ t('outputCompliance.config.checkJailbreak') }}</label>
            <input v-model="config.check_jailbreak_response" type="checkbox" class="form-checkbox" />
          </div>
        </div>

        <!-- 脱敏项配置 -->
        <div class="config-section">
          <h3>{{ t('outputCompliance.config.redactionItems') }}</h3>
          <div class="form-row">
            <label>{{ t('outputCompliance.config.autoRedact') }}</label>
            <input v-model="config.auto_redact" type="checkbox" class="form-checkbox" />
          </div>
          <div class="form-row">
            <label>{{ t('outputCompliance.config.redactEmail') }}</label>
            <input v-model="config.redact_email" type="checkbox" class="form-checkbox" />
          </div>
          <div class="form-row">
            <label>{{ t('outputCompliance.config.redactPhone') }}</label>
            <input v-model="config.redact_phone" type="checkbox" class="form-checkbox" />
          </div>
          <div class="form-row">
            <label>{{ t('outputCompliance.config.redactIDCard') }}</label>
            <input v-model="config.redact_id_card" type="checkbox" class="form-checkbox" />
          </div>
          <div class="form-row">
            <label>{{ t('outputCompliance.config.redactCreditCard') }}</label>
            <input v-model="config.redact_credit_card" type="checkbox" class="form-checkbox" />
          </div>
          <div class="form-row">
            <label>{{ t('outputCompliance.config.redactJWT') }}</label>
            <input v-model="config.redact_jwt" type="checkbox" class="form-checkbox" />
          </div>
          <div class="form-row">
            <label>{{ t('outputCompliance.config.redactPassword') }}</label>
            <input v-model="config.redact_password" type="checkbox" class="form-checkbox" />
          </div>
        </div>

        <!-- 阈值配置 -->
        <div class="config-section">
          <h3>{{ t('outputCompliance.config.thresholds') }}</h3>
          <div class="form-row">
            <label>{{ t('outputCompliance.config.piiThreshold') }} ({{ config.pii_threshold }})</label>
            <input v-model.number="config.pii_threshold" type="range" min="0" max="1" step="0.1" class="form-range" />
          </div>
          <div class="form-row">
            <label>{{ t('outputCompliance.config.toxicityThreshold') }} ({{ config.toxicity_threshold }})</label>
            <input v-model.number="config.toxicity_threshold" type="range" min="0" max="1" step="0.1" class="form-range" />
          </div>
        </div>

        <!-- 阻断配置 -->
        <div class="config-section">
          <h3>{{ t('outputCompliance.config.blocking') }}</h3>
          <div class="form-row">
            <label>{{ t('outputCompliance.config.blockMessage') }}</label>
            <input v-model="config.block_message" type="text" class="form-input" />
          </div>
        </div>

        <!-- 采样和保留配置 -->
        <div class="config-section">
          <h3>{{ t('outputCompliance.config.dataManagement') }}</h3>
          <div class="form-row">
            <label>{{ t('outputCompliance.config.samplingRate') }} ({{ config.sampling_rate }})</label>
            <input v-model.number="config.sampling_rate" type="range" min="0.1" max="1" step="0.1" class="form-range" />
          </div>
          <div class="form-row">
            <label>{{ t('outputCompliance.config.retentionDays') }}</label>
            <input v-model.number="config.retention_days" type="number" min="1" max="365" class="form-input-small" />
          </div>
        </div>

        <div class="form-actions">
          <button class="btn-primary" :disabled="configSaving" @click="saveConfig">
            {{ configSaving ? t('outputCompliance.config.saving') : t('outputCompliance.config.save') }}
          </button>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.output-compliance-view {
  padding: 24px;
}

.view-header h2 {
  margin: 0 0 8px;
  font-size: 24px;
  font-weight: 600;
}

.view-subtitle {
  color: var(--muted);
  margin: 0 0 24px;
}

/* 标签页 */
.tab-bar {
  display: flex;
  gap: 0;
  margin-bottom: 24px;
  border-bottom: 1px solid var(--surface-secondary);
}

.tab-btn {
  padding: 12px 24px;
  background: none;
  border: none;
  border-bottom: 2px solid transparent;
  cursor: pointer;
  font-size: 14px;
  color: var(--muted);
  transition: color 0.2s var(--kx-motion-ease-out), background 0.2s var(--kx-motion-ease-out), border-bottom 0.2s var(--kx-motion-ease-out), border-color 0.2s var(--kx-motion-ease-out), outline 0.2s var(--kx-motion-ease-out);
}

.tab-btn:hover { color: var(--accent); }
.tab-btn.active {
  color: var(--accent);
  border-bottom-color: var(--accent);
  font-weight: 500;
}

/* 统计卡片 */
.stats-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(200px, 1fr));
  gap: 16px;
  margin-bottom: 24px;
}

.stat-card {
  background: var(--card);
  border: 1px solid var(--surface-secondary);
  border-radius: 8px;
  padding: 16px;
}

.stat-label {
  font-size: 14px;
  color: var(--muted);
  margin-bottom: 8px;
}

.stat-value {
  font-size: 24px;
  font-weight: 600;
}

.stat-danger { color: var(--danger); }
.stat-warn { color: var(--warning); }

/* 筛选栏 */
.filter-bar {
  display: flex;
  gap: 12px;
  margin-bottom: 24px;
  flex-wrap: wrap;
}

.filter-input,
.filter-select {
  /* width:auto 覆盖全局 input/select width:100%，避免筛选控件占满整行 */
  width: auto;
  padding: 8px 12px;
  border: 1px solid var(--border);
  border-radius: 6px;
  font-size: 14px;
  min-width: 150px;
}

.filter-input:focus,
.filter-select:focus {
  outline: none;
  border-color: var(--accent);
}

/* 表格 */
.table-container {
  background: var(--card);
  border: 1px solid var(--surface-secondary);
  border-radius: 8px;
  overflow-x: auto;
  margin-bottom: 16px;
}

.data-table {
  width: 100%;
  border-collapse: collapse;
  font-size: 14px;
}

.data-table th {
  background: var(--surface-secondary);
  padding: 12px 16px;
  text-align: left;
  font-weight: 600;
  border-bottom: 1px solid var(--surface-secondary);
  white-space: nowrap;
}

.data-table td {
  padding: 12px 16px;
  border-bottom: 1px solid var(--surface-secondary);
}

.loading-cell,
.empty-cell {
  text-align: center;
  padding: 32px;
  color: var(--muted);
}

.loading-cell {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 8px;
}

.session-id {
  font-family: monospace;
  font-size: 13px;
  max-width: 150px;
  overflow: hidden;
  text-overflow: ellipsis;
}

.content-preview {
  max-width: 200px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.date-cell {
  white-space: nowrap;
  font-size: 13px;
  color: var(--muted);
}

/* 分页 */
.pagination {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 16px;
}

.page-info {
  font-size: 14px;
  color: var(--muted);
}

/* 按钮 */
.btn-primary,
.btn-secondary {
  padding: 8px 16px;
  border: none;
  border-radius: 6px;
  cursor: pointer;
  font-size: 14px;
  font-weight: 500;
  transition: background 0.2s var(--kx-motion-ease-out), opacity 0.2s var(--kx-motion-ease-out), border-color 0.2s var(--kx-motion-ease-out), transform 0.2s var(--kx-motion-ease-out), color 0.2s var(--kx-motion-ease-out);
}

.btn-primary {
  background: var(--accent);
  color: var(--on-primary);
}

.btn-primary:hover { background: var(--accent); }
.btn-primary:disabled { opacity: 0.5; cursor: not-allowed; }

.btn-secondary {
  background: var(--card);
  color: var(--muted);
  border: 1px solid var(--border);
}

.btn-secondary:hover { background: var(--surface-secondary); }
.btn-secondary:disabled { opacity: 0.5; cursor: not-allowed; }

/* Badge */
.badge-blue {
  background: var(--info-bg);
  color: var(--accent-dark);
  padding: 4px 8px;
  border-radius: 4px;
  font-size: 12px;
}

.badge-yellow {
  background: var(--warning-bg);
  color: var(--warning-dark);
  padding: 4px 8px;
  border-radius: 4px;
  font-size: 12px;
}

.badge-green {
  background: var(--success-bg);
  color: var(--success-strong);
  padding: 4px 8px;
  border-radius: 4px;
  font-size: 12px;
}

.badge-gray {
  background: var(--surface-secondary);
  color: var(--muted);
  padding: 4px 8px;
  border-radius: 4px;
  font-size: 12px;
}

/* 加载和错误 */
.loading-state {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 32px;
  color: var(--muted);
}

.spinner {
  display: inline-block;
  width: 14px;
  height: 14px;
  border: 2px solid var(--surface-secondary);
  border-top-color: var(--accent);
  border-radius: 50%;
  animation: spin 0.8s linear infinite;
}

@keyframes spin { to { transform: rotate(360deg); } }

.error-banner {
  background: var(--danger-bg);
  border: 1px solid var(--danger-bd);
  color: var(--danger);
  padding: 12px 16px;
  border-radius: 6px;
  margin-bottom: 16px;
}

.success-banner {
  background: var(--success-bg);
  border: 1px solid var(--success-bd);
  color: var(--success-strong);
  padding: 12px 16px;
  border-radius: 6px;
  margin-bottom: 16px;
}

/* 配置面板 */
.config-panel {
  background: var(--card);
  border-radius: 8px;
  padding: 24px;
}

.config-form {
  max-width: 800px;
}

.config-section {
  margin-bottom: 32px;
  padding-bottom: 24px;
  border-bottom: 1px solid var(--surface-secondary);
}

.config-section:last-of-type {
  border-bottom: none;
}

.config-section h3 {
  margin: 0 0 16px;
  font-size: 16px;
  font-weight: 600;
  color: var(--muted);
}

.form-row {
  display: flex;
  align-items: center;
  gap: 16px;
  margin-bottom: 16px;
  flex-wrap: wrap;
}

.form-row label {
  min-width: 180px;
  font-weight: 500;
  color: var(--muted);
}

.form-input {
  flex: 1;
  min-width: 200px;
  padding: 8px 12px;
  border: 1px solid var(--border);
  border-radius: 6px;
  font-size: 14px;
}

.form-input:focus {
  outline: none;
  border-color: var(--accent);
}

.form-input-small {
  width: 100px;
  padding: 8px 12px;
  border: 1px solid var(--border);
  border-radius: 6px;
  font-size: 14px;
}

.form-select {
  padding: 8px 12px;
  border: 1px solid var(--border);
  border-radius: 6px;
  font-size: 14px;
  min-width: 150px;
}

.form-select:focus {
  outline: none;
  border-color: var(--accent);
}

.form-checkbox {
  width: 18px;
  height: 18px;
  cursor: pointer;
}

.form-range {
  flex: 1;
  min-width: 200px;
  cursor: pointer;
}

.form-actions {
  margin-top: 24px;
  display: flex;
  justify-content: flex-end;
}

/* 2026-10-27 第 26 增量：空间移动的 reduced-motion 路径（impeccable animate.md:77）。
   颜色 / 透明度反馈保留（那是「有意义的状态变化」），只把**空间移动**停下来。 */
@media (prefers-reduced-motion: reduce) {
  .btn-primary {
    transition-property: background, opacity, border-color, color;
  }
  .btn-secondary {
    transition-property: background, opacity, border-color, color;
  }
}
</style>
