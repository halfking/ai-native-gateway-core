<script setup lang="ts">
import { computed, nextTick, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { ElMessage } from 'element-plus'
import OperationAgreementDialog from '../../components/lifecycle/OperationAgreementDialog.vue'
import UpdateActivateSiteCard from '../../components/lifecycle/UpdateActivateSiteCard.vue'
import UpdateActivateVersionsCard from '../../components/lifecycle/UpdateActivateVersionsCard.vue'
import UpdateActivateModulesCard from '../../components/lifecycle/UpdateActivateModulesCard.vue'
import UpdateActivateLicenseCard from '../../components/lifecycle/UpdateActivateLicenseCard.vue'
import SelfUpdatePanel from '../../components/lifecycle/SelfUpdatePanel.vue'
import { isSuperAdmin } from '../../store'
import {
  bootstrapApi,
  markBootstrapActivated,
  type BootstrapStatus,
} from '../../api/bootstrap'
import {
  updateActivateApi,
  type CatalogItem,
  type CatalogResponse,
  type LicenseStatus,
  type ModuleCatalogItem,
  type UpgradeStatus,
} from '../../api/updateActivate'
import {
  ensureInstanceId,
  resolveHardwareHash,
  setInstanceId,
} from '../../utils/deviceFingerprint'

const { t } = useI18n()


// 2026-09-13 P5：补齐模板使用的 el-* 组件注册（修复运行时 resolve 失败）
import { ElAlert, ElCard, ElForm, ElFormItem, ElInput } from 'element-plus'
const AGREEMENT_VERSION = '2026-07-17'
const AGREEMENT_SCOPE = 'activate'
const AGREEMENT_KEY = `llmgw_op_agreement_${AGREEMENT_SCOPE}_${AGREEMENT_VERSION}`
const DEVICE_NAME_KEY = 'llmgw_device_name'

const instanceId = ref(ensureInstanceId())
const deviceName = ref(readDeviceName())
const hardwareHash = ref('')
const status = ref<BootstrapStatus | null>(null)
const license = ref<LicenseStatus | null>(null)
const upgrade = ref<UpgradeStatus | null>(null)
const catalog = ref<CatalogResponse | null>(null)
const modules = ref<ModuleCatalogItem[]>([])
const loading = ref(false)
const upgrading = ref(false)
const checkingUpgrade = ref(false)
const catalogLoading = ref(false)
const modulesLoading = ref(false)
const modulesError = ref('')
const activating = ref(false)
const error = ref('')
const message = ref('')
const showAgreement = ref(false)
const agreementAccepted = ref(!!localStorage.getItem(AGREEMENT_KEY))

const canActivate = computed(
  () => !!deviceName.value.trim() && !!instanceId.value.trim() && !!hardwareHash.value,
)

const isActivated = computed(() => status.value?.activated === true)
/** 本地安装/源码构建/重启仅对 super 开放；匿名激活流不渲染该面板。 */
const canShowSelfUpdate = computed(() => isSuperAdmin())

function readDeviceName(): string {
  try {
    return localStorage.getItem(DEVICE_NAME_KEY) || ''
  } catch {
    return ''
  }
}

function persistDeviceName() {
  const name = deviceName.value.trim()
  if (!name) return
  try {
    localStorage.setItem(DEVICE_NAME_KEY, name)
  } catch {
    /* ignore */
  }
}

async function ensureHash() {
  if (hardwareHash.value) return hardwareHash.value
  let serverHash = ''
  let serverInstanceId = ''
  try {
    const fp = await bootstrapApi.fingerprint()
    serverHash = fp.hardware_hash || ''
    serverInstanceId = fp.instance_id || ''
  } catch {
    /* fall back */
  }
  hardwareHash.value = await resolveHardwareHash(serverHash)
  if (serverInstanceId) {
    setInstanceId(serverInstanceId)
    instanceId.value = serverInstanceId
  }
  return hardwareHash.value
}

async function loadStatus() {
  loading.value = true
  error.value = ''
  try {
    await ensureHash()
    status.value = await bootstrapApi.status()
    if (status.value?.instance_id) {
      setInstanceId(status.value.instance_id)
      instanceId.value = status.value.instance_id
    }
    if (status.value?.device_name && !deviceName.value) {
      deviceName.value = status.value.device_name
    }
  } catch (e) {
    error.value = (e as Error).message
    status.value = null
  } finally {
    loading.value = false
  }
}

// 2026-10-03：这两处原来只把值置 null（`catch { }`），而下游卡片会
// 肯定地说「已是最新」（绿标签 +「当前已是最新版本」+「最新版本」回退成当前版本）。
// 升级页上的这句话是**安全更新**级别的假话：用户会因此跳过补丁。
// catalog 取不到时更隐蔽 —— 整块版本区空白，空白读起来就是「没有可安装的版本」。
const upgradeCheckError = ref('')
const catalogError = ref('')

async function loadUpgrade() {
  upgrading.value = true
  try {
    upgrade.value = await updateActivateApi.upgradeStatus()
    upgradeCheckError.value = ''
  } catch (e: unknown) {
    upgrade.value = null
    upgradeCheckError.value = e instanceof Error && e.message ? e.message : '升级检查失败'
  } finally {
    upgrading.value = false
  }
}

async function loadLicense() {
  if (!instanceId.value.trim()) return
  try {
    license.value = await updateActivateApi.licenseStatus(instanceId.value.trim())
  } catch {
    license.value = null
  }
}

async function loadCatalog() {
  catalogLoading.value = true
  try {
    catalog.value = await updateActivateApi.downloadsCatalog()
    catalogError.value = ''
  } catch (e: unknown) {
    catalog.value = null
    catalogError.value = e instanceof Error && e.message ? e.message : t('customer.updateActivate.catalogLoadFailed')
  } finally {
    catalogLoading.value = false
  }
}

async function loadModules() {
  modulesLoading.value = true
  modulesError.value = ''
  try {
    const res = await updateActivateApi.modulesCatalog()
    modules.value = Array.isArray(res.items) ? res.items : []
  } catch (e) {
    modules.value = []
    modulesError.value = (e as Error).message || t('customer.updateActivate.modulesLoadFailed')
  } finally {
    modulesLoading.value = false
  }
}

async function refreshAll() {
  await Promise.all([loadStatus(), loadUpgrade(), loadLicense(), loadCatalog(), loadModules()])
}

function onActivateClick() {
  if (!deviceName.value.trim()) {
    error.value = '请先填写注册名称（站点显示名）。'
    return
  }
  if (!instanceId.value.trim()) {
    error.value = '实例 ID 尚未生成，请稍后再试。'
    return
  }
  if (!hardwareHash.value.trim()) {
    error.value = '设备指纹尚未采集，请稍后再试。'
    return
  }
  persistDeviceName()
  // 强制：弹窗确认。未同意 → 不能激活。
  agreementAccepted.value = !!localStorage.getItem(AGREEMENT_KEY)
  if (!agreementAccepted.value) {
    showAgreement.value = true
    return
  }
  void performQuickActivate()
}

async function onAgreementAgreed() {
  agreementAccepted.value = true
  localStorage.setItem(AGREEMENT_KEY, new Date().toISOString())
  showAgreement.value = false
  await performQuickActivate()
}

function onAgreementCancelled() {
  showAgreement.value = false
  // 取消即视为拒绝：清掉残留，确保下次仍要求确认。
  try {
    localStorage.removeItem(AGREEMENT_KEY)
  } catch { /* ignore */ }
  agreementAccepted.value = false
  error.value = t('customer.updateActivate.agreementRequired')
}

async function performQuickActivate() {
  activating.value = true
  error.value = ''
  message.value = ''
  try {
    const hash = await ensureHash()
    const result = await bootstrapApi.activateQuick({
      instance_id: instanceId.value.trim(),
      hardware_hash: hash,
      device_name: deviceName.value.trim(),
    })
    if (!result.activated) {
      throw new Error(result.error || result.message || t('customer.updateActivate.activateFailed'))
    }
    markBootstrapActivated()
    message.value = result.message || '已同意并完成激活'
    ElMessage.success(message.value)
    await loadStatus()
  } catch (e) {
    error.value = (e as Error).message
    ElMessage.error(error.value)
  } finally {
    activating.value = false
  }
}

async function onCheckUpgrade() {
  checkingUpgrade.value = true
  try {
    upgrade.value = await updateActivateApi.upgradeCheck()
    if (upgrade.value.has_update) {
      ElMessage.success(`检测到新版本 ${upgrade.value.latest_version}`)
    } else {
      ElMessage.info('当前已是最新版本')
    }
    await loadCatalog()
  } catch (e) {
    ElMessage.error((e as Error).message)
  } finally {
    checkingUpgrade.value = false
  }
}

// ===== 升级流程处理器（升级→下载→安装→启动切换） =====
// 实际的 install/switch 由部署侧的安装器/agent 执行，前端只负责：
// 1) 通过 ticket API 获取下载链接并落地；2) 上报 upgrade/report 给中心。
// 当前端是浏览器侧时 install/switch 通常意味着「打开 maintain 运维中心」。

async function onUpgradeDownload({ version, item }: { version: string; item: CatalogItem }) {
  const startedAt = Date.now()
  try {
    const ticket = await updateActivateApi.downloadTicket({
      version,
      platform: item.platform,
      arch: item.arch,
    })
    window.open(ticket.url, '_blank', 'noopener')
    await updateActivateApi
      .downloadEvent({ request_id: ticket.request_id, result: 'started', duration_ms: Date.now() - startedAt })
      .catch(() => undefined)
    ElMessage.success(`已开始下载 ${item.label}（${item.artifact_name}）`)
  } catch (e) {
    await updateActivateApi
      .downloadEvent({ request_id: 'failed-' + Date.now(), result: 'failed', duration_ms: Date.now() - startedAt })
      .catch(() => undefined)
    throw e
  }
}

async function onUpgradeInstall({ version }: { version: string }) {
  const fromVersion = upgrade.value?.current_version || status.value?.service_version || ''
  try {
    await updateActivateApi.upgradeReport({
      instance_id: instanceId.value.trim(),
      from_version: fromVersion,
      to_version: version,
      status: 'started',
    })
    ElMessage.info(`已向中心上报 ${fromVersion} → ${version} 开始安装`)
  } catch (e) {
    // 上报失败不阻塞流程
  }
}

async function onUpgradeSwitch({ version }: { version: string }) {
  const fromVersion = upgrade.value?.current_version || status.value?.service_version || ''
  try {
    await updateActivateApi.upgradeReport({
      instance_id: instanceId.value.trim(),
      from_version: fromVersion,
      to_version: version,
      status: 'completed',
    })
  } catch {
    /* ignore */
  }
  // 切换完成后短暂延迟再刷新状态，让中心先记录切换结果
  setTimeout(() => {
    void refreshAll()
  }, 1500)
  void version
}

function scrollToSelfUpdateIfNeeded() {
  if (typeof window === 'undefined') return
  if (window.location.hash !== '#self-update') return
  if (!canShowSelfUpdate.value) return
  nextTick(() => {
    document.getElementById('self-update')?.scrollIntoView({ behavior: 'smooth', block: 'start' })
  })
}

onMounted(async () => {
  await refreshAll()
  // 未激活场景下，下次访问仍强制弹窗。
  if (!status.value?.activated) {
    await nextTick()
  }
  scrollToSelfUpdateIfNeeded()
})
</script>

<template>
  <div class="ua-page">
    <header class="ua-page__header">
      <div>
        <h1>{{ t('nav.item.updateActivate') }}</h1>
        <p>{{ t('app.brand.siteTitle') }} · {{ t('customer.updateActivate.summary') }}</p>
      </div>
      <div class="ua-page__actions">
        <RouterLink
          v-if="!isActivated"
          class="btn btn-ghost btn-no-arrow"
          to="/customer/offline-activation"
        >离线激活</RouterLink>
        <button type="button" class="btn btn-secondary btn-sm btn-no-arrow" :disabled="loading" @click="refreshAll">
          刷新
        </button>
      </div>
    </header>

    <el-alert v-if="error" type="error" :title="error" show-icon class="mb" closable @close="error = ''" />
    <el-alert v-if="message" type="success" :title="message" show-icon class="mb" closable @close="message = ''" />

    <div class="ua-grid">
      <div class="ua-region ua-region--info">
        <UpdateActivateSiteCard
          :status="status"
          :loading="loading"
          :instance-id="instanceId"
          :device-name="deviceName"
        />
      </div>

      <div class="ua-region ua-region--success">
        <UpdateActivateLicenseCard
          :status="license"
          :loading="checkingUpgrade || catalogLoading"
          :activated="isActivated"
          :instance-id="instanceId"
          :device-name="deviceName"
          @refresh="loadLicense"
        />
      </div>

      <div v-if="!status?.activated" class="ua-region ua-region--warning">
        <el-card shadow="never" class="ua-card">
          <template #header>
            <span class="ua-card__title">激活与用户协议</span>
          </template>
          <p class="hint">
            默认激活只需填写注册名称、点击"同意协议并激活"，系统将弹出用户协议窗口，
            勾选并确认后即可向中心 <code>llm.kxpms.cn</code> 申请 license 并完成本地激活（无需手填 License Key）。
          </p>
          <el-form label-position="top" @submit.prevent="onActivateClick">
            <el-form-item label="注册名称" required>
              <el-input v-model="deviceName" maxlength="64" placeholder="例如：华东机房-网关-01" />
            </el-form-item>
            <el-form-item>
              <button type="button" class="btn btn-primary" :disabled="activating" @click="onActivateClick">
                同意协议并激活
              </button>
            </el-form-item>
          </el-form>
        </el-card>
      </div>

      <div class="ua-region ua-region--primary">
        <UpdateActivateVersionsCard
          :catalog="catalog"
          :loading="catalogLoading"
          :checking="checkingUpgrade"
          :upgrade-status="upgrade"
          :check-error="upgradeCheckError"
          :catalog-error="catalogError"
          :current-version="status?.service_version || upgrade?.current_version || ''"
          :activated="isActivated"
          @check="onCheckUpgrade"
          @refresh="loadCatalog"
          @download="onUpgradeDownload"
          @install="onUpgradeInstall"
          @switch="onUpgradeSwitch"
        />
      </div>

      <div class="ua-region ua-region--neutral">
        <UpdateActivateModulesCard
          :items="modules"
          :loading="modulesLoading"
          :error="modulesError"
        />
      </div>
    </div>

    <SelfUpdatePanel v-if="canShowSelfUpdate" embedded />

    <OperationAgreementDialog
      v-model="showAgreement"
      :scope="AGREEMENT_SCOPE"
      :version="AGREEMENT_VERSION"
      :subject-id="instanceId"
      @agreed="onAgreementAgreed"
      @cancelled="onAgreementCancelled"
    />
  </div>
</template>

<style scoped>
.ua-page { padding: 24px clamp(16px, 3vw, 32px) 40px; }
.ua-page__header {
  display: flex;
  justify-content: space-between;
  gap: 16px;
  align-items: flex-start;
  margin-bottom: 16px;
}
.ua-page__header h1 { margin: 0 0 8px; font-size: 24px; }
.ua-page__header p { margin: 0; color: var(--muted); font-size: 14px; line-height: 1.6; }
.ua-page__actions { display: flex; gap: 8px; flex-wrap: wrap; }
.ua-grid {
  display: grid;
  gap: 16px;
  grid-template-columns: 1fr;
}
.ua-card__title { font-weight: 600; }
.hint { margin: 0 0 16px; color: var(--muted); font-size: 13px; line-height: 1.6; }
.mb { margin-bottom: 12px; }

/* 2026-07-23: 用不同的浅色块将各个区域视觉隔离。
   不同模块属于不同语义：站点信息(info)、激活效果(success)、
   激活与协议(warning)、版本与升级(primary)、模块服务(neutral)。
   暗色主题用相同 token，--kx-* 已是暗色变体，无需重写。 */
.ua-region {
  border-radius: 12px;
  padding: 12px;
  border: 1px solid var(--kx-border, var(--border));
  background: var(--kx-surface, var(--card));
}
.ua-region--info {
  background: color-mix(in srgb, var(--kx-primary) 6%, var(--kx-surface, var(--card)));
  border-color: color-mix(in srgb, var(--kx-primary) 22%, var(--kx-border, var(--border)));
}
.ua-region--success {
  background: color-mix(in srgb, var(--kx-success) 7%, var(--kx-surface, var(--card)));
  border-color: color-mix(in srgb, var(--kx-success) 25%, var(--kx-border, var(--border)));
}
.ua-region--warning {
  background: color-mix(in srgb, var(--kx-warning) 8%, var(--kx-surface, var(--card)));
  border-color: color-mix(in srgb, var(--kx-warning) 30%, var(--kx-border, var(--border)));
}
.ua-region--primary {
  background: color-mix(in srgb, var(--kx-primary) 4%, var(--kx-surface, var(--card)));
  border-color: color-mix(in srgb, var(--kx-primary) 18%, var(--kx-border, var(--border)));
}
.ua-region--neutral {
  background: var(--kx-bg, var(--bg));
  border-color: var(--kx-border, var(--border));
}
.ua-region :deep(.el-card) {
  background: transparent;
  border: 0;
  box-shadow: none;
}
.ua-region :deep(.el-card__header) {
  padding: 0 0 8px;
  border-bottom: 1px solid color-mix(in srgb, var(--kx-border, var(--border)) 60%, transparent);
  margin-bottom: 12px;
}
.ua-region :deep(.el-card__body) {
  padding: 0;
}

@media (min-width: 1024px) {
  .ua-grid { grid-template-columns: 1fr 1fr; }
  /* Site + License 两块是站点状态视图，横向并排 */
  .ua-grid > :nth-child(1),
  .ua-grid > :nth-child(2) { grid-column: auto; }
  /* 激活表单（未激活时）、版本与升级、模块清单 跨整行 */
  .ua-grid > :nth-child(3),
  .ua-grid > :nth-child(4),
  .ua-grid > :nth-child(5) { grid-column: 1 / -1; }
}
</style>
