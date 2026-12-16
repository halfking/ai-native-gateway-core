<script setup lang="ts">
import { ref, computed, onMounted, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  ElMessage,
  ElMessageBox,
  ElButton,
  ElIcon,
  ElInputNumber,
  ElSelect,
  ElOption,
  ElTag,
  ElProgress,
} from 'element-plus'
import {
  getWindowQuotaUsageSummary,
  getBillingConfig,
  isBillingConfigNotFound,
  newDefaultBillingConfig,
  updateWindowQuotasConfig,
  hasWindowLimit,
  isWindowNearLimit,
  isWindowOverLimit,
  formatWindowName,
  formatOveragePolicy,
  type BillingConfigResponse,
  type WindowKind,
  type WindowQuotaUsage,
  type WindowQuotasConfig,
  type WindowQuotaSpec,
} from '../api/windowQuota'

const { t } = useI18n()

// Props
interface Props {
  tenantId: string
}

const props = defineProps<Props>()

// 状态管理
const loading = ref(false)
const saving = ref(false)
const usageSummary = ref<Record<WindowKind, WindowQuotaUsage | undefined>>({
  five_hour: undefined,
  weekly: undefined,
  monthly: undefined,
})

// 编辑表单
const formData = ref<WindowQuotasConfig>({})
const originalFormData = ref<WindowQuotasConfig>({})
const isEditing = ref(false)

// 加载数据
async function loadData() {
  loading.value = true
  try {
    // 1. 加载使用情况
    const summary = await getWindowQuotaUsageSummary(props.tenantId)
    usageSummary.value = {
      five_hour: summary.five_hour,
      weekly: summary.weekly,
      monthly: summary.monthly,
    }

    // 2. 加载配置；404 = 该租户尚无 billing_configs 行（新租户）⇒ 以默认
    //    token_plan 底稿展示，保存时由 PUT upsert 创建配置行。
    let config: BillingConfigResponse
    try {
      config = await getBillingConfig(props.tenantId)
    } catch (e) {
      if (!isBillingConfigNotFound(e)) throw e
      config = newDefaultBillingConfig(props.tenantId)
    }

    // 检查计费模式
    if (config.billing_mode !== 'token_plan') {
      // ★ 2026-12-06（L378 轮审计 · D2）：消息里带 {mode} ⇒ 调用点必须传参，
      //   否则 vue-i18n 渲染成空括号「... (mode: )」。
      ElMessage.warning(
        t('windowQuota.error.notTokenPlanModeWithMode', { mode: config.billing_mode })
      )
    }

    // 提取 window_quotas 配置
    const windowQuotas = config.engine_config?.window_quotas || {}
    formData.value = windowQuotas
    originalFormData.value = JSON.parse(JSON.stringify(windowQuotas))
  } catch (e: any) {
    ElMessage.error(
      t('common.feedback.loadFailed') + ': ' + (e.message || 'Unknown')
    )
    console.error('Failed to load window quota data:', e)
  } finally {
    loading.value = false
  }
}

// 判断字段是否被修改
function isFieldModified(window: WindowKind): boolean {
  const original = originalFormData.value[window]
  const current = formData.value[window]
  
  if (!original && !current) return false
  if (!original || !current) return true
  
  return (
    original.limit_credits !== current.limit_credits ||
    original.overage_policy !== current.overage_policy
  )
}

// 获取窗口配置（如果未配置返回默认值）
function getWindowSpec(window: WindowKind): WindowQuotaSpec {
  return (
    formData.value[window] || {
      limit_credits: 0,
      overage_policy: 'warn' as const,
    }
  )
}

// 更新窗口配置
function updateWindowSpec(
  window: WindowKind,
  spec: Partial<WindowQuotaSpec>
) {
  if (!formData.value[window]) {
    formData.value[window] = {
      limit_credits: 0,
      overage_policy: 'warn' as const,
    }
  }
  Object.assign(formData.value[window]!, spec)
}

// 检查配置合法性
function validateForm(): boolean {
  for (const window of ['five_hour', 'weekly', 'monthly'] as WindowKind[]) {
    const spec = formData.value[window]
    if (!spec) continue

    // limit_credits 必须 >= 0
    if (spec.limit_credits < 0) {
      // ★ 2026-12-06（L378 轮审计 · D2）：消息带 {window} ⇒ 传当前窗口的名字，
      //   否则渲染成「The  quota limit ...」（占位符空）。
      ElMessage.error(
        t('windowQuota.error.invalidLimit', { window: formatWindowName(window, t) })
      )
      return false
    }

    // overage_policy 必须是有效值
    if (!['bill', 'warn', 'block'].includes(spec.overage_policy)) {
      ElMessage.error(
        t('windowQuota.error.invalidPolicy', { window: formatWindowName(window, t) })
      )
      return false
    }
  }

  return true
}

// 保存配置
async function handleSave() {
  if (!validateForm()) {
    return
  }

  // 检查是否有实际修改
  const hasChanges = ['five_hour', 'weekly', 'monthly'].some(w =>
    isFieldModified(w as WindowKind)
  )

  if (!hasChanges) {
    ElMessage.info(t('windowQuota.message.noChanges'))
    isEditing.value = false
    return
  }

  // 确认提交
  try {
    await ElMessageBox.confirm(
      t('windowQuota.dialog.confirmSave'),
      t('common.dialog.confirmTitle'),
      {
        confirmButtonText: t('common.button.confirm'),
        cancelButtonText: t('common.button.cancel'),
        type: 'warning',
      }
    )
  } catch {
    return // 用户取消
  }

  saving.value = true
  try {
    // 过滤掉 limit_credits=0 的项（视为「不限」）
    const filtered: WindowQuotasConfig = {}
    for (const window of ['five_hour', 'weekly', 'monthly'] as WindowKind[]) {
      const spec = formData.value[window]
      if (spec && spec.limit_credits > 0) {
        filtered[window] = spec
      }
    }

    await updateWindowQuotasConfig(props.tenantId, filtered)
    ElMessage.success(t('windowQuota.message.saveSuccess'))
    
    // 更新原始值，重新加载显示
    originalFormData.value = JSON.parse(JSON.stringify(formData.value))
    isEditing.value = false
    
    // 重新加载使用情况（刷新 UI）
    await loadData()
  } catch (e: any) {
    ElMessage.error(
      t('windowQuota.error.saveFailed') + ': ' + (e.message || 'Unknown')
    )
    console.error('Failed to save window quota config:', e)
  } finally {
    saving.value = false
  }
}

// 取消编辑
function handleCancel() {
  ElMessageBox.confirm(
    t('windowQuota.dialog.confirmCancel'),
    t('common.dialog.confirmTitle'),
    {
      confirmButtonText: t('common.button.confirm'),
      cancelButtonText: t('common.button.cancel'),
      type: 'warning',
    }
  )
    .then(() => {
      formData.value = JSON.parse(JSON.stringify(originalFormData.value))
      isEditing.value = false
    })
    .catch(() => {}) // 用户取消
}

// 重置配置
function handleReset() {
  ElMessageBox.confirm(
    t('windowQuota.dialog.confirmReset'),
    t('common.dialog.confirmTitle'),
    {
      confirmButtonText: t('common.button.confirm'),
      cancelButtonText: t('common.button.cancel'),
      type: 'warning',
    }
  )
    .then(() => {
      formData.value = {}
      isEditing.value = true
    })
    .catch(() => {}) // 用户取消
}

// 获取使用率颜色（用于进度条）
function getUtilizationColor(usage: WindowQuotaUsage): string {
  if (!hasWindowLimit(usage)) return '#409EFF'
  if (isWindowOverLimit(usage)) return '#F56C6C'
  if (isWindowNearLimit(usage)) return '#E6A23C'
  return '#67C23A'
}

// 生命周期
onMounted(() => {
  loadData()
})

// 监听 tenantId 变化
watch(
  () => props.tenantId,
  () => {
    loadData()
  }
)
</script>

<template>
  <div class="window-quota-container">
    <!-- 加载状态 -->
    <div v-if="loading" class="loading">
      <el-icon class="is-loading">
        <Loading />
      </el-icon>
      <span>{{ t('common.feedback.loading') }}</span>
    </div>

    <!-- 内容区 -->
    <div v-else class="content">
      <!-- 标题与操作按钮 -->
      <div class="header">
        <h2>{{ t('windowQuota.title') }}</h2>
        <div class="actions">
   <el-button
     v-if="!isEditing"
     type="primary"
     @click="isEditing = true"
   >
     {{ t('common.button.edit') }}
   </el-button>
          <template v-else>
     <el-button
       type="primary"
       :loading="saving"
       @click="handleSave"
     >
       {{ t('common.button.save') }}
     </el-button>
     <el-button @click="handleCancel">
{{ t('common.button.cancel') }}
     </el-button>
     <el-button @click="handleReset">
       {{ t('windowQuota.button.reset') }}
     </el-button>
          </template>
        </div>
      </div>

      <!-- 窗口配额卡片 -->
      <div class="quota-cards">
        <div
          v-for="window in (['five_hour', 'weekly', 'monthly'] as const)"
          :key="window"
          class="quota-card"
 >
          <!-- 卡片顶部：名称 & 状态指示 -->
          <div class="card-header">
     <div class="title">
<span class="window-name">
         {{ formatWindowName(window, t) }}
       </span>
       <el-tag
         v-if="usageSummary[window]"
  :type="
    !hasWindowLimit(usageSummary[window]!)
      ? 'info'
      : isWindowOverLimit(usageSummary[window]!)
        ? 'danger'
        : isWindowNearLimit(usageSummary[window]!)
   ? 'warning'
   : 'success'
         "
>
         {{
           !hasWindowLimit(usageSummary[window]!)
      ? t('windowQuota.status.unlimited')
      : isWindowOverLimit(usageSummary[window]!)
 ? t('windowQuota.status.overlimit')
        : isWindowNearLimit(usageSummary[window]!)
   ? t('windowQuota.status.nearLimit')
          : t('windowQuota.status.normal')
  }}
       </el-tag>
            </div>
     <span
       v-if="isFieldModified(window)"
       class="modified-indicator"
     >
*{{ t('windowQuota.text.modified') }}
     </span>
   </div>

          <!-- 使用情况显示 -->
          <div v-if="usageSummary[window]" class="usage-section">
     <div class="usage-row">
<span class="label">{{ t('windowQuota.label.used') }}:</span>
       <span class="value">
  {{ usageSummary[window]!.used }} / 
         <span
    :class="{
      unlimited: usageSummary[window]!.limit === 0,
    }"
  >
    {{
      usageSummary[window]!.limit === 0
        ? t('windowQuota.text.unlimited')
        : usageSummary[window]!.limit
           }}
         </span>
       </span>
            </div>

     <!-- 进度条 -->
     <div v-if="hasWindowLimit(usageSummary[window]!)" class="progress-section">
       <el-progress
         :percentage="Math.min(
           100,
    (usageSummary[window]!.utilization as number) | 0
         )"
         :color="getUtilizationColor(usageSummary[window]!)"
       />
       <span class="percentage">
         {{ (usageSummary[window]!.utilization as number).toFixed(1) }}%
       </span>
            </div>

     <!-- 时间窗口 -->
            <div class="period-section">
       <span class="label">{{ t('windowQuota.label.period') }}:</span>
<span class="value">
         {{ new Date(usageSummary[window]!.period_start).toLocaleString() }}
         ~
         {{ new Date(usageSummary[window]!.period_end).toLocaleString() }}
       </span>
     </div>
          </div>

          <!-- 配置表单（编辑模式） -->
   <div v-if="isEditing" class="config-section">
     <div class="form-row">
       <label>{{ t('windowQuota.label.limitCredits') }}:</label>
       <el-input-number
  v-model.number="getWindowSpec(window).limit_credits"
  :min="0"
  :step="1000"
         :placeholder="t('windowQuota.placeholder.limitCredits')"
         @update:model-value="
           updateWindowSpec(window, { limit_credits: $event || 0 })
  "
       />
       <span class="hint">
  {{ t('windowQuota.hint.zeroUnlimited') }}
       </span>
     </div>

     <div class="form-row">
<label>{{ t('windowQuota.label.overagePolicy') }}:</label>
       <el-select
         v-model="getWindowSpec(window).overage_policy"
  :placeholder="t('windowQuota.placeholder.overagePolicy')"
  @update:model-value="
    updateWindowSpec(window, { overage_policy: $event })
  "
       >
  <el-option
    value="bill"
    :label="t('windowQuota.policy.bill.label')"
         />
  <el-option
    value="warn"
    :label="t('windowQuota.policy.warn.label')"
         />
  <el-option
    value="block"
    :label="t('windowQuota.policy.block.label')"
         />
       </el-select>
       <span class="hint">
         {{
    t(
      `windowQuota.policy.${
 getWindowSpec(window).overage_policy
      }.hint`
    )
         }}
       </span>
     </div>
   </div>

          <!-- 只读模式显示配置 -->
   <div v-else class="display-section">
     <div class="config-row">
       <span class="label">{{ t('windowQuota.label.limitCredits') }}:</span>
       <span
  :class="{
    unlimited: !formData[window] ||
      formData[window]!.limit_credits === 0,
  }"
       >
         {{
    !formData[window] || formData[window]!.limit_credits === 0
      ? t('windowQuota.text.unlimited')
      : formData[window]!.limit_credits
  }}
       </span>
     </div>

            <div class="config-row">
       <span class="label">{{ t('windowQuota.label.overagePolicy') }}:</span>
       <el-tag>
  {{
    formatOveragePolicy(
      formData[window]?.overage_policy || 'warn',
      t
    )
  }}
       </el-tag>
     </div>
          </div>
 </div>
      </div>

      <!-- 说明文字 -->
      <div class="footer-note">
        <p>{{ t('windowQuota.note.configApplies') }}</p>
        <p>{{ t('windowQuota.note.overagePolicies') }}</p>
      </div>
    </div>
  </div>
</template>

<style scoped lang="scss">
.window-quota-container {
  padding: 20px;

  .loading {
    display: flex;
    justify-content: center;
    align-items: center;
    height: 400px;
    gap: 10px;
    color: #666;
  }

  .content {
    max-width: 1200px;
    margin: 0 auto;
  }

  .header {
    display: flex;
    justify-content: space-between;
    align-items: center;
    margin-bottom: 20px;
    border-bottom: 1px solid #eee;
    padding-bottom: 10px;

    h2 {
      margin: 0;
      font-size: 20px;
      font-weight: 600;
    }

    .actions {
      display: flex;
      gap: 10px;
    }
  }

  .quota-cards {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(400px, 1fr));
    gap: 20px;
    margin-bottom: 30px;
  }

  .quota-card {
    border: 1px solid #ddd;
    border-radius: 4px;
    padding: 20px;
    background: #fff;
    transition: all 0.3s;

    &:hover {
      box-shadow: 0 2px 12px rgba(0, 0, 0, 0.1);
    }

    .card-header {
      display: flex;
      justify-content: space-between;
      align-items: center;
      margin-bottom: 15px;

      .title {
        display: flex;
 align-items: center;
        gap: 10px;

        .window-name {
   font-weight: 600;
   font-size: 16px;
 }
      }

      .modified-indicator {
        color: #e6a23c;
 font-size: 12px;
      }
    }

    .usage-section {
      background: #f5f7fa;
      padding: 12px;
      border-radius: 3px;
      margin-bottom: 15px;
      font-size: 14px;

      .usage-row,
      .period-section {
        display: flex;
        justify-content: space-between;
        margin-bottom: 8px;

 &:last-child {
          margin-bottom: 0;
        }

        .label {
   color: #666;
          font-weight: 500;
        }

        .value {
   font-weight: 600;
          color: #333;

   .unlimited {
     color: #909399;
     font-style: italic;
          }
 }
      }

      .progress-section {
 display: flex;
        align-items: center;
        gap: 10px;
        margin: 10px 0;

        :deep(.el-progress) {
   flex: 1;
        }

        .percentage {
   min-width: 50px;
   text-align: right;
          font-weight: 600;
        }
      }
    }

    .config-section {
      background: #fafafa;
      padding: 12px;
      border-radius: 3px;

      .form-row {
        display: flex;
        align-items: center;
        gap: 10px;
        margin-bottom: 12px;
        font-size: 14px;

        &:last-child {
   margin-bottom: 0;
        }

 label {
          font-weight: 500;
   color: #333;
   min-width: 100px;
        }

 :deep(.el-input-number),
 :deep(.el-select) {
   flex: 1;
   max-width: 150px;
 }

 .hint {
          color: #909399;
          font-size: 12px;
          margin-left: auto;
        }
      }
    }

    .display-section {
      background: #f5f7fa;
      padding: 12px;
      border-radius: 3px;
      font-size: 14px;

      .config-row {
        display: flex;
        justify-content: space-between;
 margin-bottom: 8px;

        &:last-child {
   margin-bottom: 0;
 }

 .label {
          color: #666;
   font-weight: 500;
 }

 .unlimited {
   color: #909399;
   font-style: italic;
        }
      }
    }
  }

  .footer-note {
    color: #666;
    font-size: 12px;
    line-height: 1.6;
    padding: 15px;
    background: #f5f7fa;
    border-radius: 4px;
    border-left: 3px solid #409eff;

    p {
      margin: 0 0 8px 0;

      &:last-child {
 margin-bottom: 0;
      }
    }
  }
}
</style>
