<template>
  <el-dialog
    v-model="visible"
    title="系统配置管理"
    width="85%"
    top="5vh"
    class="system-settings-dialog"
    :close-on-click-modal="false"
    @close="handleClose"
  >
    <div class="system-settings-container" style="max-height:72vh; overflow-y:auto;">
      <!-- 加载状态 -->
      <div v-if="loading" class="loading-wrapper">
        <el-icon class="is-loading"><Loading /></el-icon>
        <span>正在加载配置...</span>
      </div>

      <!-- 主内容 -->
      <div v-else class="settings-content">
        <!-- 顶部说明 -->
        <el-alert
          type="info"
          :closable="false"
          show-icon
          class="settings-alert"
        >
          <template #title>
            <div class="alert-content">
              <span>配置优先级：<strong>环境变量 &gt; 数据库 &gt; 配置文件</strong></span>
              <el-divider direction="vertical" />
              <span>🔒 标记为"不可编辑"的配置需通过配置文件或环境变量修改</span>
              <el-divider direction="vertical" />
              <span>🔄 标记为"需要重启"的配置修改后需重启服务生效</span>
            </div>
          </template>
        </el-alert>

        <!-- 分组设置 -->
        <el-tabs v-model="activeTab" class="settings-tabs">
          <!-- 基础设置 -->
          <el-tab-pane label="基础设置" name="basic">
            <div class="settings-group">
              <SettingItem
                v-for="key in basicSettingKeys"
                :key="key"
                :setting="settings[key]"
                @update="handleUpdateSetting"
                @validate="handleValidateSetting"
              />
            </div>
          </el-tab-pane>

          <!-- 存储配置 -->
          <el-tab-pane label="存储配置" name="storage">
            <div class="settings-group">
              <SettingItem
                v-for="key in storageSettingKeys"
                :key="key"
                :setting="settings[key]"
                @update="handleUpdateSetting"
                @validate="handleValidateSetting"
                @browse="handleBrowsePath"
              />
            </div>
          </el-tab-pane>

          <!-- 数据库与缓存 -->
          <el-tab-pane label="数据库与缓存" name="database">
            <div class="settings-group">
              <SettingItem
                v-for="key in databaseSettingKeys"
                :key="key"
                :setting="settings[key]"
                @update="handleUpdateSetting"
                @validate="handleValidateSetting"
              />
            </div>
          </el-tab-pane>

          <!-- 高级设置 -->
          <el-tab-pane label="高级设置" name="advanced">
            <div class="settings-group">
              <SettingItem
                v-for="key in advancedSettingKeys"
                :key="key"
                :setting="settings[key]"
                @update="handleUpdateSetting"
                @validate="handleValidateSetting"
              />
            </div>
          </el-tab-pane>
        </el-tabs>
      </div>
    </div>

    <!-- 底部操作栏 -->
    <template #footer>
      <div class="dialog-footer">
        <div class="footer-left">
          <el-button @click="handleTestAll" :loading="testing">
            <el-icon><Document /></el-icon>
            全部测试
          </el-button>
          <el-button @click="handleResetToDefault">
            <el-icon><RefreshLeft /></el-icon>
            恢复默认
          </el-button>
        </div>
        <div class="footer-right">
          <el-button @click="handleClose">取消</el-button>
          <el-button
            type="primary"
            @click="handleSave"
            :loading="saving"
            :disabled="!hasChanges"
          >
            <el-icon><Check /></el-icon>
            保存配置
          </el-button>
        </div>
      </div>
    </template>

    <!-- 目录浏览器对话框 -->
    <DirectoryBrowser
      v-model:visible="directoryBrowserVisible"
      :current-path="currentBrowsePath"
      @select="handleDirectorySelect"
    />
  </el-dialog>
</template>

<script setup lang="ts">
import { ref, computed, onMounted } from 'vue'
import { ElAlert, ElButton, ElDialog, ElDivider, ElIcon, ElMessage, ElMessageBox, ElTabPane, ElTabs } from 'element-plus'
import { Loading, Document, RefreshLeft, Check } from '@element-plus/icons-vue'
import SettingItem from './SettingItem.vue'
import DirectoryBrowser from './DirectoryBrowser.vue'
import { getSystemSettings, updateSystemSetting, validateSetting } from '@/api/settings'

interface SystemSetting {
  key: string
  value: any
  source: 'env' | 'database' | 'config'
  editable: boolean
  description: string
  type: string
  default_value?: any
  required: boolean
  restart_needed: boolean
  enum_values?: string[]
}

const props = defineProps<{
  modelValue: boolean
}>()

const emit = defineEmits<{
  (e: 'update:modelValue', value: boolean): void
  (e: 'refresh'): void
}>()

const visible = computed({
  get: () => props.modelValue,
  set: (val) => emit('update:modelValue', val)
})

const loading = ref(false)
const saving = ref(false)
const testing = ref(false)
const activeTab = ref('basic')
const settings = ref<Record<string, SystemSetting>>({})
const originalSettings = ref<Record<string, SystemSetting>>({})
const hasChanges = ref(false)

// 目录浏览器相关
const directoryBrowserVisible = ref(false)
const currentBrowsePath = ref('/')
const currentBrowseSettingKey = ref('')

// 配置分组
const basicSettingKeys = computed(() => 
  Object.keys(settings.value).filter(key => 
    ['log_level', 'timezone', 'session_ttl_hours'].includes(key)
  )
)

const storageSettingKeys = computed(() => 
  Object.keys(settings.value).filter(key => 
    ['attachment_storage_mode', 'attachment_local_path'].includes(key)
  )
)

const databaseSettingKeys = computed(() => 
  Object.keys(settings.value).filter(key => 
    ['database_url', 'redis_addr'].includes(key)
  )
)

const advancedSettingKeys = computed(() => 
  Object.keys(settings.value).filter(key => 
    !basicSettingKeys.value.includes(key) &&
    !storageSettingKeys.value.includes(key) &&
    !databaseSettingKeys.value.includes(key)
  )
)

// 加载配置
const loadSettings = async () => {
  loading.value = true
  try {
    const response = await getSystemSettings()
    settings.value = response.settings
    originalSettings.value = JSON.parse(JSON.stringify(response.settings))
  } catch (error: any) {
    ElMessage.error('加载配置失败：' + (error.message || '未知错误'))
  } finally {
    loading.value = false
  }
}

// 更新单个配置
const handleUpdateSetting = (key: string, value: any) => {
  if (settings.value[key]) {
    settings.value[key].value = value
    checkChanges()
  }
}

// 验证单个配置
const handleValidateSetting = async (key: string) => {
  try {
    const setting = settings.value[key]
    const result = await validateSetting(key, { [key]: setting.value })
    
    if (result.valid) {
      ElMessage.success(`${setting.description}：验证通过`)
    } else {
      ElMessage.warning(`${setting.description}：${result.message}`)
    }
    
    return result
  } catch (error: any) {
    ElMessage.error('验证失败：' + (error.message || '未知错误'))
    return { valid: false, message: error.message }
  }
}

// 浏览目录
const handleBrowsePath = (key: string, currentPath: string) => {
  currentBrowseSettingKey.value = key
  currentBrowsePath.value = currentPath || '/'
  directoryBrowserVisible.value = true
}

// 目录选择回调
const handleDirectorySelect = (path: string) => {
  if (currentBrowseSettingKey.value && settings.value[currentBrowseSettingKey.value]) {
    settings.value[currentBrowseSettingKey.value].value = path
    checkChanges()
  }
  directoryBrowserVisible.value = false
}

// 检查是否有变更
const checkChanges = () => {
  hasChanges.value = Object.keys(settings.value).some(key => {
    const current = settings.value[key]
    const original = originalSettings.value[key]
    return current && original && current.value !== original.value
  })
}

// 全部测试
const handleTestAll = async () => {
  testing.value = true
  const results: { key: string; valid: boolean; message: string }[] = []
  
  try {
    for (const key of Object.keys(settings.value)) {
      const setting = settings.value[key]
      if (setting.editable) {
        const result = await validateSetting(key, { [key]: setting.value })
        results.push({ key, valid: result.valid, message: result.message })
      }
    }
    
    const failedCount = results.filter(r => !r.valid).length
    
    if (failedCount === 0) {
      ElMessage.success('全部配置验证通过')
    } else {
      ElMessageBox.alert(
        results.filter(r => !r.valid)
          .map(r => `${r.key}: ${r.message}`)
          .join('\n'),
        `有 ${failedCount} 项配置验证失败`,
        { type: 'warning' }
      )
    }
  } catch (error: any) {
    ElMessage.error('测试失败：' + (error.message || '未知错误'))
  } finally {
    testing.value = false
  }
}

// 恢复默认
const handleResetToDefault = async () => {
  try {
    await ElMessageBox.confirm(
      '确定要恢复所有配置到默认值吗？此操作不可撤销。',
      '恢复默认',
      {
        type: 'warning',
        confirmButtonText: '确定',
        cancelButtonText: '取消'
      }
    )
    
    Object.keys(settings.value).forEach(key => {
      const setting = settings.value[key]
      if (setting.default_value !== undefined && setting.editable) {
        setting.value = setting.default_value
      }
    })
    
    checkChanges()
    ElMessage.success('已恢复到默认值')
  } catch {
    // 用户取消
  }
}

// 保存配置
const handleSave = async () => {
  saving.value = true
  try {
    // 先验证所有变更的配置
    const changedSettings = Object.keys(settings.value).filter(key => {
      const current = settings.value[key]
      const original = originalSettings.value[key]
      return current && original && current.value !== original.value && current.editable
    })
    
    for (const key of changedSettings) {
      const result = await validateSetting(key, { [key]: settings.value[key].value })
      if (!result.valid) {
        ElMessage.error(`${settings.value[key].description}验证失败：${result.message}`)
        return
      }
    }
    
    // 保存配置
    for (const key of changedSettings) {
      await updateSystemSetting(key, settings.value[key].value)
    }
    
    ElMessage.success('配置保存成功')
    
    // 检查是否有需要重启的配置
    const restartNeeded = changedSettings.some(key => settings.value[key].restart_needed)
    if (restartNeeded) {
      ElMessageBox.alert(
        '部分配置需要重启服务才能生效，请联系管理员重启服务。',
        '需要重启',
        { type: 'warning' }
      )
    }
    
    emit('refresh')
    handleClose()
  } catch (error: any) {
    ElMessage.error('保存失败：' + (error.message || '未知错误'))
  } finally {
    saving.value = false
  }
}

// 关闭对话框
const handleClose = () => {
  if (hasChanges.value) {
    ElMessageBox.confirm(
      '有未保存的配置变更，确定要关闭吗？',
      '提示',
      {
        type: 'warning',
        confirmButtonText: '关闭',
        cancelButtonText: '取消'
      }
    ).then(() => {
      visible.value = false
    }).catch(() => {
      // 用户取消
    })
  } else {
    visible.value = false
  }
}

onMounted(() => {
  loadSettings()
})
</script>

<style scoped lang="scss">
.system-settings-container {
  min-height: 400px;
  
  .loading-wrapper {
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    padding: 60px;
    color: var(--el-text-color-secondary);
    
    .el-icon {
      font-size: 32px;
      margin-bottom: 12px;
    }
  }
  
  .settings-content {
    .settings-alert {
      margin-bottom: 20px;
      
      .alert-content {
        display: flex;
        align-items: center;
        font-size: 13px;
        
        strong {
          color: var(--el-color-primary);
        }
        
        .el-divider {
          margin: 0 12px;
        }
      }
    }
    
    .settings-tabs {
      .settings-group {
        padding: 12px 0;
      }
    }
  }
}

.dialog-footer {
  display: flex;
  justify-content: space-between;
  align-items: center;
  
  .footer-left,
  .footer-right {
    display: flex;
    gap: 8px;
  }
}
.system-settings-dialog .el-dialog__body {
  max-height: 78vh;
  overflow-y: auto;
}
</style>
