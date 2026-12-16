<script setup lang="ts">
import { ref, computed, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { ElMessage, ElMessageBox } from 'element-plus'
import {
  getAuthConfig,
  updateAuthConfig,
  testAuthConfig,
  switchAuthMode,
  updateSpecSetting,
  type CasdoorTestConfig,
} from '../api'
// ★ 运行时设置 tab 直接复用旧设置页组件（SettingsView），**不复制**它的实现：
//   旧页 11 类配置项、基础设置面板、跨分类搜索、详情编辑器与回滚全在组件内，
//   组件无路由依赖 ⇒ 同一份实现同时服务 /admin/settings 深链与本页 tab。
import SettingsView from './SettingsView.vue'
// ★ 敏感环境变量的两个动作（2026-12-05 敏感值治理轮）：
//   revealEnvSecret —— 看明文（后端 super-only ＋ 审计 ＋ no-store）
//   previewEnvWrite / applyEnvWrite —— 改**原环境文件**（两段式 confirm_token）
import {
  revealEnvSecret,
  previewEnvWrite,
  applyEnvWrite,
  type EnvVarDisplay,
  type EnvSourceInfo,
  type EnvWritePreview,
} from '../api/systemConfigEnv'

const { t } = useI18n()

// 统一配置数据
interface SystemConfigData {
  timezone: {
    current: string
    source: string
    choices: Array<{ name: string; label: string }>
    offset: string
  }
  env_vars: {
    categories: Record<string, EnvVarDisplay[]>
    total: number
    sensitive: EnvVarDisplay[]
    env_source?: EnvSourceInfo
  }
  auth_config: {
    mode: 'native' | 'casdoor'
    native: {
      enabled: boolean
      user_count: number
    }
    casdoor: {
      configured: boolean
      endpoint: string
      client_id: string
      organization: string
      application: string
      test_status: string
      test_message: string
      test_time?: string
    }
  }
  collected_at: string
}

const loading = ref(false)
const configData = ref<SystemConfigData | null>(null)
type ConfigTab = 'timezone' | 'env' | 'auth' | 'runtime'
const activeTab = ref<ConfigTab>('timezone')
// ★ 统一配置数据（时区/环境变量/认证）加载失败时，运行时设置仍要可达 ⇒
//   失败后把焦点切到 runtime tab，并给出可见提示（不只弹一次 toast）。
const loadFailed = ref(false)

// 时区配置
const timezoneBuffer = ref('')
const timezoneSaving = ref(false)

// 认证配置
const casdoorForm = ref<CasdoorTestConfig>({
  endpoint: '',
  client_id: '',
  client_secret: '',
  organization: '',
  application: '',
})
const casdoorTesting = ref(false)
const casdoorSaving = ref(false)
const authModeSwitching = ref(false)

// 加载配置
async function loadConfig() {
  loading.value = true
  try {
    const res = await fetch('/api/admin/system-config-unified', {
      credentials: 'include',
    })
    if (!res.ok) {
      throw new Error(`HTTP ${res.status}`)
    }
    configData.value = await res.json()
    
    // 初始化表单
    if (configData.value) {
      timezoneBuffer.value = configData.value.timezone.current
      
      const casdoor = configData.value.auth_config.casdoor
      casdoorForm.value = {
        endpoint: casdoor.endpoint,
        client_id: casdoor.client_id,
        client_secret: '',
        organization: casdoor.organization,
        application: casdoor.application,
      }
    }
  } catch (e: any) {
    // ★ 统一配置读面失败（权限/网络）⇒ 只隐藏三个需要 configData 的 tab，
    //   运行时设置照常可达（老配置项不许因为读面故障而无处可改）。
    loadFailed.value = true
    activeTab.value = 'runtime'
    ElMessage.error(t('common.feedback.loadFailed') + ': ' + (e.message || 'Unknown error'))
  } finally {
    loading.value = false
  }
}

// 保存时区
async function saveTimezone() {
  if (!timezoneBuffer.value) {
    ElMessage.warning('请选择时区')
    return
  }
  
  timezoneSaving.value = true
  try {
    await updateSpecSetting('system.timezone', { value: timezoneBuffer.value })
    ElMessage.success('时区保存成功')
    await loadConfig()
  } catch (e: any) {
    ElMessage.error('保存失败: ' + (e.message || 'Unknown error'))
  } finally {
    timezoneSaving.value = false
  }
}

// 测试 Casdoor 连接
async function testCasdoorConnection() {
  if (!casdoorForm.value.endpoint || !casdoorForm.value.client_id) {
    ElMessage.warning('请填写必填项')
    return
  }
  
  casdoorTesting.value = true
  try {
    const result = await testAuthConfig({ config: casdoorForm.value })
    if (result.success) {
      ElMessage.success('连接测试成功')
    } else {
      ElMessage.error('连接测试失败: ' + result.message)
    }
    await loadConfig()
  } catch (e: any) {
    ElMessage.error('测试失败: ' + (e.message || 'Unknown error'))
  } finally {
    casdoorTesting.value = false
  }
}

// 保存 Casdoor 配置
async function saveCasdoorConfig() {
  if (!casdoorForm.value.endpoint || !casdoorForm.value.client_id) {
    ElMessage.warning('请填写必填项')
    return
  }
  
  casdoorSaving.value = true
  try {
    await updateAuthConfig({ casdoor: casdoorForm.value })
    ElMessage.success('配置保存成功')
    await loadConfig()
  } catch (e: any) {
    ElMessage.error('保存失败: ' + (e.message || 'Unknown error'))
  } finally {
    casdoorSaving.value = false
  }
}

// 切换认证模式
async function handleSwitchAuthMode(mode: 'native' | 'casdoor') {
  if (!configData.value) return
  
  const currentMode = configData.value.auth_config.mode
  if (currentMode === mode) {
    ElMessage.info('已经是' + (mode === 'native' ? '原生' : 'Casdoor') + '认证模式')
    return
  }
  
  // 检查 Casdoor 是否已测试通过
  if (mode === 'casdoor') {
    const testStatus = configData.value.auth_config.casdoor.test_status
    if (testStatus !== 'success') {
      ElMessage.warning('请先测试 Casdoor 连接并确保测试通过')
      return
    }
  }
  
  try {
    await ElMessageBox.confirm(
      `确定要切换到${mode === 'native' ? '原生' : 'Casdoor'}认证模式吗？切换后需要重启服务才能生效。`,
      '确认切换',
      {
        confirmButtonText: '确认切换',
        cancelButtonText: '取消',
        type: 'warning',
      }
    )
    
    authModeSwitching.value = true
    try {
      const result = await switchAuthMode({ mode, confirm_token: 'CONFIRM' })
      ElMessage.success(`已切换到${mode === 'native' ? '原生' : 'Casdoor'}认证模式，请重启服务`)
      await loadConfig()
    } catch (e: any) {
      ElMessage.error('切换失败: ' + (e.message || 'Unknown error'))
    } finally {
      authModeSwitching.value = false
    }
  } catch {
    // 用户取消
  }
}

// 环境变量分类标签（★ 走 i18n：文案不进 .vue 文件 ⇒ 不占硬编码中文棘轮额度）
function categoryLabel(cat: string): string {
  const map: Record<string, string> = {
    database: t('systemConfig.env.categories.database'),
    redis: t('systemConfig.env.categories.redis'),
    storage: t('systemConfig.env.categories.storage'),
    server: t('systemConfig.env.categories.server'),
    auth: t('systemConfig.env.categories.auth'),
  }
  return map[cat] || cat
}

// ── 敏感环境变量：查看明文 + 直改原环境文件（2026-12-05）──────────────
//
// ★ 明文只存在内存里（revealedValues），**不落 localStorage、不进 URL**；
// ★ 后端已把这次查看记进审计（审计载荷里没有值）。
const revealedValues = ref<Record<string, string>>({})
const revealingKey = ref<string | null>(null)
const writeTargetKey = ref<string | null>(null)
const writeValue = ref('')
const writePreviewData = ref<EnvWritePreview | null>(null)
const writeBusy = ref(false)

// 环境变量分组：敏感项单独成组（动作面），其余按分类。
const envGroups = computed(() => {
  const d = configData.value
  if (!d) return [] as Array<{ label: string; items: EnvVarDisplay[] }>
  const groups: Array<{ label: string; items: EnvVarDisplay[] }> = []
  const sensitive = d.env_vars.sensitive ?? []
  if (sensitive.length > 0) {
    groups.push({ label: t('systemConfig.env.sensitiveGroup'), items: sensitive })
  }
  for (const [cat, items] of Object.entries(d.env_vars.categories ?? {})) {
    groups.push({ label: categoryLabel(cat), items })
  }
  return groups
})

// 生效时机文案。
function effectiveText(mode: string): string {
  if (mode === 'deploy') return t('systemConfig.env.effectiveDeploy')
  return t('systemConfig.env.effectiveRestart')
}

// 查看/隐藏明文。
async function toggleReveal(item: EnvVarDisplay) {
  if (revealedValues.value[item.key]) {
    const next = { ...revealedValues.value }
    delete next[item.key]
    revealedValues.value = next
    return
  }
  revealingKey.value = item.key
  try {
    const res = await revealEnvSecret(item.key)
    revealedValues.value = { ...revealedValues.value, [item.key]: res.value }
  } catch (e: any) {
    ElMessage.error(t('common.feedback.operationFailedWithReason', { reason: e?.message || t('common.feedback.unknownReason') }))
  } finally {
    revealingKey.value = null
  }
}

// 打开直改面板（★ 直改只对「当前形态确实能改」的项开放）。
function openWrite(item: EnvVarDisplay) {
  writeTargetKey.value = item.key
  writeValue.value = ''
  writePreviewData.value = null
}

function closeWrite() {
  writeTargetKey.value = null
  writeValue.value = ''
  writePreviewData.value = null
}

// 第一段：预览（后端只读地算出「要写哪些文件、写到第几行」，并签发令牌）。
async function doWritePreview() {
  const key = writeTargetKey.value
  if (!key) return
  if (!writeValue.value) {
    ElMessage.warning(t('systemConfig.env.valueRequired'))
    return
  }
  writeBusy.value = true
  try {
    writePreviewData.value = await previewEnvWrite(key, writeValue.value)
  } catch (e: any) {
    ElMessage.error(t('common.feedback.previewFailedWithReason', { reason: e?.message || t('common.feedback.unknownReason') }))
  } finally {
    writeBusy.value = false
  }
}

// 第二段：确认写入（后端校验令牌后才落笔：先备份、原子替换）。
async function doWriteApply() {
  const key = writeTargetKey.value
  const preview = writePreviewData.value
  if (!key || !preview) return
  writeBusy.value = true
  try {
    const res = await applyEnvWrite(key, writeValue.value, preview.confirm_token)
    const where = (res.written ?? []).map(w => `${w.path}:${w.line}`).join(' / ')
    ElMessage.success(t('systemConfig.env.applied', { where, effective: effectiveText(res.effective_after) }))
    closeWrite()
    await loadConfig()
  } catch (e: any) {
    ElMessage.error(t('common.feedback.operationFailedWithReason', { reason: e?.message || t('common.feedback.unknownReason') }))
  } finally {
    writeBusy.value = false
  }
}

onMounted(() => {
  loadConfig()
})
</script>

<template>
  <div class="system-config-view">
    <div class="page-header">
      <h2>{{ t('systemConfig.title') }}</h2>
      <p class="page-desc">{{ t('systemConfig.desc') }}</p>
    </div>

    <div v-if="loading" class="loading-container">
      <div class="loading-spinner"></div>
      <p>{{ t('common.loading') }}</p>
    </div>

    <template v-else>
      <div v-if="loadFailed" class="config-notice">
        {{ t('systemConfig.loadFailed') }}
      </div>

      <div class="config-tabs">
        <button
          v-if="configData"
          class="tab-btn"
          :class="{ active: activeTab === 'timezone' }"
          @click="activeTab = 'timezone'"
        >
          {{ t('systemConfig.tabs.timezone') }}
        </button>
        <button
          v-if="configData"
          class="tab-btn"
          :class="{ active: activeTab === 'env' }"
          @click="activeTab = 'env'"
        >
          {{ t('systemConfig.tabs.env') }}
        </button>
        <button
          v-if="configData"
          class="tab-btn"
          :class="{ active: activeTab === 'auth' }"
          @click="activeTab = 'auth'"
        >
          {{ t('systemConfig.tabs.auth') }}
        </button>
        <button
          class="tab-btn"
          :class="{ active: activeTab === 'runtime' }"
          @click="activeTab = 'runtime'"
        >
          {{ t('systemConfig.tabs.runtime') }}
        </button>
      </div>

      <template v-if="configData">
      <!-- 时区配置 -->
      <section v-if="activeTab === 'timezone'" class="config-section">
        <div class="section-card">
          <h3>系统时区</h3>
          <div class="form-group">
            <label>当前时区</label>
            <div class="current-info">
              <code>{{ configData.timezone.current }}</code>
              <span class="offset-badge">{{ configData.timezone.offset }}</span>
              <span class="source-badge">来源: {{ configData.timezone.source }}</span>
            </div>
          </div>
          <div class="form-group">
            <label>选择新时区</label>
            <select v-model="timezoneBuffer" class="select-input">
              <option v-for="tz in configData.timezone.choices" :key="tz.name" :value="tz.name">
                {{ tz.label }}
              </option>
            </select>
          </div>
          <div class="form-actions">
            <button
              class="btn btn-primary"
              :disabled="timezoneSaving || timezoneBuffer === configData.timezone.current"
              @click="saveTimezone"
            >
              {{ timezoneSaving ? '保存中...' : '保存时区' }}
            </button>
          </div>
          <div class="info-box">
            <p>⚠️ 时区修改后会在约 5 分钟内生效，影响所有时间相关的统计和查询。</p>
          </div>
        </div>
      </section>

      <!-- 环境变量 -->
      <section v-if="activeTab === 'env'" class="config-section">
        <div class="section-card">
          <h3>
            {{ t('systemConfig.env.title') }}
            <span class="count-badge">{{ t('systemConfig.env.total', { count: configData.env_vars.total }) }}</span>
          </h3>
          <p class="section-desc">{{ t('systemConfig.env.desc') }}</p>

          <div v-for="group in envGroups" :key="group.label" class="env-category">
            <h4>{{ group.label }}</h4>
            <div class="env-list">
              <div v-for="item in group.items" :key="item.key" class="env-item">
                <div class="env-key">
                  <code>{{ item.key }}</code>
                  <span v-if="item.sensitive" class="sensitive-badge">{{ t('systemConfig.env.sensitiveBadge') }}</span>
                  <span v-if="!item.set" class="unset-badge">{{ t('systemConfig.env.unset') }}</span>
                </div>
                <div class="env-value">
                  <code :class="{ 'revealed': !!revealedValues[item.key] }">{{ revealedValues[item.key] || item.value }}</code>
                  <span v-if="item.sensitive" class="env-actions">
                    <button
                      class="btn btn-secondary btn-inline"
                      :disabled="revealingKey === item.key"
                      @click="toggleReveal(item)"
                    >
                      {{ revealedValues[item.key]
                        ? t('systemConfig.env.hide')
                        : (revealingKey === item.key ? t('systemConfig.env.revealing') : t('systemConfig.env.reveal')) }}
                    </button>
                    <button
                      v-if="item.source && item.source.direct_write"
                      class="btn btn-secondary btn-inline"
                      @click="openWrite(item)"
                    >
                      {{ t('common.edit') }}
                    </button>
                  </span>
                </div>
                <div class="env-desc">{{ item.description }}</div>

                <!-- ★ 来源标注：这个值到底配在哪个文件、哪一行、能不能直接改 -->
                <div v-if="item.source" class="env-source">
                  <div class="env-source-row">
                    <span class="env-source-label">{{ t('systemConfig.env.source') }}</span>
                    <code v-if="item.source.runtime_file">
                      {{ item.source.runtime_file }}<template v-if="item.source.runtime_line">:{{ item.source.runtime_line }}</template>
                    </code>
                    <code v-else-if="item.source.host_file">{{ item.source.host_file }}</code>
                    <span v-else class="env-source-none">{{ t('systemConfig.env.sourceUnknown') }}</span>
                    <span
                      v-if="item.source.runtime_file && item.source.ssot_file && item.source.ssot_file !== item.source.runtime_file"
                      class="env-source-tag"
                    >{{ t('systemConfig.env.ssot') }}: {{ item.source.ssot_file }}<template v-if="item.source.ssot_line">:{{ item.source.ssot_line }}</template></span>
                  </div>
                  <div class="env-source-row">
                    <span class="env-source-label">{{ t('systemConfig.env.managedBy') }}</span>
                    <span class="env-source-text">{{ item.source.managed_by }}</span>
                    <span
                      class="env-source-badge"
                      :class="item.source.direct_write ? 'ok' : 'blocked'"
                    >{{ item.source.direct_write ? t('systemConfig.env.directWriteOk') : t('systemConfig.env.directWriteBlocked') }}</span>
                  </div>
                  <div v-if="!item.source.direct_write && item.source.reason" class="env-source-row">
                    <span class="env-source-label">{{ t('systemConfig.env.reason') }}</span>
                    <span class="env-source-text">{{ item.source.reason }}</span>
                  </div>
                  <div v-if="item.source.remediation" class="env-source-row">
                    <span class="env-source-label">{{ t('systemConfig.env.remediation') }}</span>
                    <span class="env-source-text">{{ item.source.remediation }}</span>
                  </div>
                  <div v-if="item.source.direct_write && item.source.restart_command" class="env-source-row">
                    <span class="env-source-label">{{ t('systemConfig.env.effectiveAfter') }}</span>
                    <span class="env-source-text">
                      {{ effectiveText(item.source.effective_after) }}
                      <code>{{ item.source.restart_command }}</code>
                    </span>
                  </div>
                </div>

                <!-- ★ 直改面板：两段式（预览 → 确认写入） -->
                <div v-if="writeTargetKey === item.key" class="env-write-panel">
                  <div class="form-group">
                    <label>{{ t('systemConfig.env.newValue') }}</label>
                    <input
                      v-model="writeValue"
                      type="text"
                      class="text-input"
                      :placeholder="t('systemConfig.env.newValuePlaceholder')"
                      autocomplete="off"
                    />
                  </div>
                  <div v-if="writePreviewData" class="env-write-preview">
                    <p class="env-write-preview-line">
                      {{ t('systemConfig.env.writeTargets') }}
                    </p>
                    <ul class="env-write-targets">
                      <li v-for="target in writePreviewData.targets" :key="target.path">
                        <code>{{ target.path }}:{{ target.line }}</code>
                        <span class="env-source-text">
                          {{ target.action === 'updated' ? t('systemConfig.env.actionUpdated') : t('systemConfig.env.actionAppended') }}
                        </span>
                      </li>
                    </ul>
                    <p class="env-write-preview-line">{{ t('systemConfig.env.writeNotice') }}</p>
                  </div>
                  <div class="form-actions">
                    <button class="btn btn-secondary btn-inline" :disabled="writeBusy" @click="closeWrite">
                      {{ t('common.cancel') }}
                    </button>
                    <button
                      v-if="!writePreviewData"
                      class="btn btn-primary btn-inline"
                      :disabled="writeBusy"
                      @click="doWritePreview"
                    >
                      {{ writeBusy ? t('systemConfig.env.previewing') : t('systemConfig.env.preview') }}
                    </button>
                    <button
                      v-else
                      class="btn btn-primary btn-inline"
                      :disabled="writeBusy"
                      @click="doWriteApply"
                    >
                      {{ writeBusy ? t('systemConfig.env.applying') : t('common.confirm') }}
                    </button>
                  </div>
                </div>
              </div>
            </div>
          </div>

          <div class="info-box">
            <p>{{ t('systemConfig.env.footer') }}</p>
          </div>
        </div>
      </section>

      <!-- 认证配置 -->
      <section v-if="activeTab === 'auth'" class="config-section">
        <div class="section-card">
          <h3>当前认证模式</h3>
          <div class="auth-mode-display">
            <div class="mode-card" :class="{ active: configData.auth_config.mode === 'native' }">
              <h4>原生认证</h4>
              <p>使用本地用户表</p>
              <div class="mode-status">
                <span v-if="configData.auth_config.mode === 'native'" class="status-active">当前模式</span>
                <span class="user-count">用户数: {{ configData.auth_config.native.user_count }}</span>
              </div>
              <button
                v-if="configData.auth_config.mode !== 'native'"
                class="btn btn-secondary"
                :disabled="authModeSwitching"
                @click="handleSwitchAuthMode('native')"
              >
                切换到原生认证
              </button>
            </div>
            
            <div class="mode-card" :class="{ active: configData.auth_config.mode === 'casdoor' }">
              <h4>Casdoor 认证</h4>
              <p>统一认证平台</p>
              <div class="mode-status">
                <span v-if="configData.auth_config.mode === 'casdoor'" class="status-active">当前模式</span>
                <span
                  class="config-status"
                  :class="'status-' + configData.auth_config.casdoor.test_status"
                >
                  {{ configData.auth_config.casdoor.test_status || '未配置' }}
                </span>
              </div>
              <button
                v-if="configData.auth_config.mode !== 'casdoor'"
                class="btn btn-secondary"
                :disabled="authModeSwitching || configData.auth_config.casdoor.test_status !== 'success'"
                @click="handleSwitchAuthMode('casdoor')"
              >
                切换到 Casdoor
              </button>
            </div>
          </div>
        </div>

        <div class="section-card">
          <h3>Casdoor 配置</h3>
          <div class="form-group">
            <label>服务端点 *</label>
            <input
              v-model="casdoorForm.endpoint"
              type="text"
              class="text-input"
              placeholder="https://casdoor.example.com"
            />
          </div>
          <div class="form-group">
            <label>客户端 ID *</label>
            <input
              v-model="casdoorForm.client_id"
              type="text"
              class="text-input"
              placeholder="应用客户端 ID"
            />
          </div>
          <div class="form-group">
            <label>客户端密钥 *</label>
            <input
              v-model="casdoorForm.client_secret"
              type="password"
              class="text-input"
              placeholder="应用客户端密钥（加密存储）"
            />
          </div>
          <div class="form-group">
            <label>组织名称</label>
            <input
              v-model="casdoorForm.organization"
              type="text"
              class="text-input"
              placeholder="Casdoor 组织名称"
            />
          </div>
          <div class="form-group">
            <label>应用名称</label>
            <input
              v-model="casdoorForm.application"
              type="text"
              class="text-input"
              placeholder="Casdoor 应用名称"
            />
          </div>

          <div v-if="configData.auth_config.casdoor.test_message" class="test-result">
            <div
              class="result-box"
              :class="configData.auth_config.casdoor.test_status === 'success' ? 'success' : 'error'"
            >
              <strong>测试结果:</strong> {{ configData.auth_config.casdoor.test_message }}
              <div v-if="configData.auth_config.casdoor.test_time" class="test-time">
                测试时间: {{ configData.auth_config.casdoor.test_time }}
              </div>
            </div>
          </div>

          <div class="form-actions">
            <button
              class="btn btn-secondary"
              :disabled="casdoorTesting"
              @click="testCasdoorConnection"
            >
              {{ casdoorTesting ? '测试中...' : '测试连接' }}
            </button>
            <button
              class="btn btn-primary"
              :disabled="casdoorSaving"
              @click="saveCasdoorConfig"
            >
              {{ casdoorSaving ? '保存中...' : '保存配置' }}
            </button>
          </div>

          <div class="info-box">
            <p>⚠️ 保存配置前请先测试连接，确保配置正确。切换认证模式需要重启服务才能生效。</p>
          </div>
        </div>
      </section>
      </template>

      <!-- 运行时设置：复用旧设置页组件（SettingsView）⇒ 老配置项一处不丢、仍可编辑 -->
      <section v-if="activeTab === 'runtime'" class="config-section config-section-runtime">
        <SettingsView />
      </section>
    </template>
  </div>
</template>

<style scoped>
.system-config-view {
  padding: 24px;
  min-height: 100vh;
  background: var(--bg);
  color: var(--text);
}

.page-header {
  margin-bottom: 32px;
}

.page-header h2 {
  font-size: 28px;
  font-weight: 600;
  margin: 0 0 8px 0;
  color: var(--text);
}

.page-desc {
  color: var(--muted);
  margin: 0;
}

.loading-container {
  text-align: center;
  padding: 60px 20px;
}

.loading-spinner {
  width: 40px;
  height: 40px;
  border: 4px solid var(--border);
  border-top-color: var(--accent);
  border-radius: 50%;
  margin: 0 auto 16px;
  animation: spin 0.8s linear infinite;
}

@keyframes spin {
  to { transform: rotate(360deg); }
}

.config-tabs {
  display: flex;
  gap: 8px;
  margin-bottom: 24px;
  border-bottom: 2px solid var(--border);
}

.tab-btn {
  padding: 12px 24px;
  background: none;
  border: none;
  border-bottom: 3px solid transparent;
  color: var(--muted);
  font-size: 16px;
  font-weight: 500;
  cursor: pointer;
  transition: all 0.2s;
  margin-bottom: -2px;
}

.tab-btn:hover {
  color: var(--accent);
}

.tab-btn.active {
  color: var(--accent);
  border-bottom-color: var(--accent);
}

.config-section {
  margin-bottom: 24px;
}

.config-notice {
  padding: 12px 16px;
  margin-bottom: 16px;
  border-radius: 6px;
  background: var(--danger-soft);
  border-left: 4px solid var(--danger);
  color: var(--danger);
  font-size: 14px;
}

/* Runtime settings tab: embeds the legacy SettingsView directly.
   NOT wrapped in .section-card on purpose -- a card inside a card is
   exactly what the design-nested-card criterion rejects. */
.config-section-runtime :deep(.settings-view) {
  padding: 0;
}

.section-card {
  background: var(--card);
  border: 1px solid var(--border);
  border-radius: 8px;
  padding: 24px;
  box-shadow: var(--kx-shadow-xs);
  margin-bottom: 16px;
}

.section-card h3 {
  font-size: 20px;
  font-weight: 600;
  margin: 0 0 16px 0;
  color: var(--text);
}

.section-desc {
  color: var(--muted);
  margin: 0 0 20px 0;
}

.count-badge {
  font-size: 14px;
  color: var(--muted);
  font-weight: 400;
}

.form-group {
  margin-bottom: 20px;
}

.form-group label {
  display: block;
  font-weight: 500;
  margin-bottom: 8px;
  color: var(--text);
}

.current-info {
  display: flex;
  align-items: center;
  gap: 12px;
}

.current-info code {
  font-size: 14px;
  padding: 6px 12px;
  background: var(--bg);
  color: var(--text);
  border-radius: 4px;
}

.offset-badge,
.source-badge {
  font-size: 13px;
  padding: 4px 8px;
  border-radius: 4px;
  background: var(--info-bg);
  color: var(--accent-h);
}

.select-input,
.text-input {
  width: 100%;
  padding: 10px 12px;
  border: 1px solid var(--border);
  border-radius: 6px;
  background: var(--card);
  color: var(--text);
  font-size: 14px;
  transition: border-color 0.2s;
}

.select-input:focus,
.text-input:focus {
  outline: none;
  border-color: var(--accent);
}

.form-actions {
  display: flex;
  gap: 12px;
  margin-top: 20px;
}

.btn {
  padding: 10px 20px;
  border: none;
  border-radius: 6px;
  font-size: 14px;
  font-weight: 500;
  cursor: pointer;
  transition: all 0.2s;
}

.btn-primary {
  background: var(--accent);
  color: var(--on-primary);
}

.btn-primary:hover:not(:disabled) {
  background: var(--accent-h);
}

.btn-secondary {
  background: var(--bg);
  color: var(--text);
}

.btn-secondary:hover:not(:disabled) {
  background: var(--bg-hover);
}

.btn:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.info-box {
  margin-top: 20px;
  padding: 12px 16px;
  background: var(--warning-soft);
  border-left: 4px solid var(--warning);
  border-radius: 4px;
}

.info-box p {
  margin: 0;
  color: var(--warning-dark);
  font-size: 14px;
}

/* 环境变量 */
.env-category {
  margin-bottom: 24px;
}

.env-category h4 {
  font-size: 16px;
  font-weight: 600;
  margin: 0 0 12px 0;
  color: var(--text);
}

.env-list {
  border: 1px solid var(--border);
  border-radius: 6px;
  overflow: hidden;
}

.env-item {
  padding: 12px 16px;
  border-bottom: 1px solid var(--border);
}

.env-item:last-child {
  border-bottom: none;
}

.env-key {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-bottom: 4px;
}

.env-key code {
  font-size: 13px;
  color: var(--text);
  font-weight: 500;
}

.sensitive-badge {
  font-size: 11px;
  padding: 2px 6px;
  background: var(--danger-soft);
  color: var(--danger);
  border-radius: 3px;
}

.env-value {
  margin-bottom: 4px;
}

.env-value code {
  font-size: 13px;
  color: var(--success-dark);
  background: var(--success-soft);
  padding: 2px 6px;
  border-radius: 3px;
}

.env-desc {
  font-size: 13px;
  color: var(--muted);
}

/* 认证配置 */
.auth-mode-display {
  display: grid;
  grid-template-columns: repeat(2, 1fr);
  gap: 16px;
  margin-bottom: 24px;
}

.mode-card {
  padding: 20px;
  border: 2px solid var(--border);
  border-radius: 8px;
  transition: all 0.2s;
}

.mode-card.active {
  border-color: var(--accent);
  background: var(--info-bg);
}

.mode-card h4 {
  font-size: 18px;
  font-weight: 600;
  margin: 0 0 4px 0;
  color: var(--text);
}

.mode-card > p {
  color: var(--muted);
  margin: 0 0 12px 0;
  font-size: 14px;
}

.mode-status {
  display: flex;
  flex-direction: column;
  gap: 6px;
  margin-bottom: 12px;
}

.status-active {
  display: inline-block;
  font-size: 13px;
  padding: 4px 10px;
  background: var(--success-soft);
  color: var(--success-dark);
  border: 1px solid var(--success-bd);
  border-radius: 4px;
  font-weight: 500;
  width: fit-content;
}
:global(html[data-theme='dark']) .status-active {
  /* 深色下 --success-soft 叠在主动模式卡片的 info-bg 上，--success-dark 仅 3.88:1；
     改用主题 --success（5.12:1），浅色仍用 --success-dark（5.88:1）。 */
  color: var(--success);
}

.user-count,
.config-status {
  font-size: 13px;
  color: var(--muted);
}

.config-status.status-success {
  color: var(--success);
  font-weight: 500;
}

.config-status.status-failed {
  color: var(--danger);
  font-weight: 500;
}

.test-result {
  margin: 16px 0;
}

.result-box {
  padding: 12px 16px;
  border-radius: 6px;
  font-size: 14px;
}

.result-box.success {
  background: var(--success-soft);
  border: 1px solid var(--success-bd);
  color: var(--success-dark);
}

.result-box.error {
  background: var(--danger-soft);
  border: 1px solid var(--danger-bd);
  color: var(--danger);
}

.test-time {
  margin-top: 4px;
  font-size: 12px;
  /* 不可再叠加 opacity：0.8 会把 danger 文字对比度压到 3.39/3.45。 */
  opacity: 1;
}

/* ── 敏感环境变量：查看/直改（2026-12-05）───────────────────────────
   ★ 刻意**不**做成「有底色 + 四边描边 + 类名带 card」的盒子：
   ★ 那样会变成「卡 ⊂ 盒」（design-nested-card 判据红）。
   ★ 这里只用左边一条强调线 + 无底色 ⇒ 不是卡面。 */
.btn-inline {
  padding: 4px 10px;
  font-size: 12px;
}

.env-actions {
  display: inline-flex;
  gap: 8px;
  margin-left: 10px;
  vertical-align: middle;
}

.env-value code.revealed {
  background: var(--warning-soft);
  color: var(--warning-dark);
  word-break: break-all;
}

.unset-badge {
  font-size: 11px;
  padding: 2px 6px;
  background: var(--bg);
  color: var(--muted);
  border-radius: 3px;
}

.env-source {
  margin-top: 8px;
  padding-left: 10px;
  border-left: 2px solid var(--border);
}

.env-source-row {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: 8px;
  font-size: 12px;
  line-height: 1.7;
}

.env-source-label {
  color: var(--muted);
  min-width: 72px;
}

.env-source-text {
  color: var(--text);
}

.env-source-none {
  color: var(--muted);
}

.env-source code {
  font-size: 12px;
  background: var(--bg);
  color: var(--text);
  padding: 1px 6px;
  border-radius: 3px;
  word-break: break-all;
}

.env-source-tag {
  font-size: 11px;
  color: var(--muted);
  background: var(--bg);
  padding: 1px 6px;
  border-radius: 3px;
}

.env-source-badge {
  font-size: 11px;
  padding: 1px 8px;
  border-radius: 10px;
}

.env-source-badge.ok {
  background: var(--success-soft);
  color: var(--success-dark);
}

.env-source-badge.blocked {
  background: var(--danger-soft);
  color: var(--danger);
}

.env-write-panel {
  margin-top: 10px;
  padding: 10px 0 2px 10px;
  border-left: 3px solid var(--accent);
}

.env-write-panel .form-group {
  margin-bottom: 8px;
}

.env-write-preview {
  margin: 8px 0;
}

.env-write-preview-line {
  margin: 0 0 4px 0;
  font-size: 12px;
  color: var(--text);
}

.env-write-targets {
  margin: 0 0 6px 0;
  padding-left: 18px;
  font-size: 12px;
  color: var(--muted);
}
</style>
