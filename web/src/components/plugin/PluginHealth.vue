<template>
  <div class="plugin-health">
    <el-row :gutter="20" class="plugin-health__metrics">
      <el-col :xs="24" :sm="12" :md="6">
        <el-card>
          <div class="metric">
            <h3>{{ t('plugin.health.total') }}</h3>
            <p class="metric__value">{{ plugins.length }}</p>
          </div>
        </el-card>
      </el-col>

      <el-col :xs="24" :sm="12" :md="6">
        <el-card>
          <div class="metric">
            <h3>{{ t('plugin.health.enabled') }}</h3>
            <p class="metric__value metric__value--success">{{ enabledCount }}</p>
          </div>
        </el-card>
      </el-col>

      <el-col :xs="24" :sm="12" :md="6">
        <el-card>
          <div class="metric">
            <h3>{{ t('plugin.health.disabled') }}</h3>
            <p class="metric__value metric__value--warning">{{ disabledCount }}</p>
          </div>
        </el-card>
      </el-col>

      <el-col :xs="24" :sm="12" :md="6">
        <el-card>
          <div class="metric">
            <h3>{{ t('plugin.health.errorCount') }}</h3>
            <p class="metric__value metric__value--danger">{{ errorCount }}</p>
          </div>
        </el-card>
      </el-col>
    </el-row>

    <el-card class="plugin-health__table">
      <el-table v-loading="loading" :data="plugins" stripe>
        <el-table-column prop="display_name" :label="t('plugin.health.columnName')" min-width="150" />

        <el-table-column :label="t('common.table.status')" width="120">
          <template #default="{ row }">
            <el-tag :type="getStatusType(row.status)">
              {{ getStatusText(row.status) }}
            </el-tag>
          </template>
        </el-table-column>

        <el-table-column :label="t('plugin.health.columnHealth')" width="120">
          <template #default="{ row }">
            <el-tag :type="row.enabled ? 'success' : 'info'">
              {{ row.enabled ? t('plugin.health.healthy') : t('plugin.health.stopped') }}
            </el-tag>
          </template>
        </el-table-column>

        <el-table-column prop="version" :label="t('plugin.version')" width="120" />

        <el-table-column :label="t('common.table.actions')" width="100">
          <template #default="{ row }">
            <el-button size="small" @click="handleViewDetails(row as PluginInfo)">
              {{ t('plugin.details') }}
            </el-button>
          </template>
        </el-table-column>
      </el-table>
    </el-card>
  </div>
</template>

<script setup lang="ts">
import { ref, computed, onMounted } from 'vue'
import { ElButton, ElCard, ElCol, ElMessage, ElRow, ElTable, ElTableColumn, ElTag } from 'element-plus'
import { useI18n } from 'vue-i18n'
import { listPlugins } from '@/api/plugins'
import type { PluginInfo } from '@/types/plugin.types'

// ★ 2026-12-12 12h 审计轮：指标卡标题/列头/状态文案/反馈此前是**硬编码中文**
// ★ ⇒ 非中文语种下仍是中文 ⇒ i18n 化。
// ★ 状态文案改用 plugin.status.* 键族 ⇒ 与 PluginCard 的状态标签**同一口径**
// ★ （此前两处各写一套中文，且前端 TS 类型只有 available|disabled|error 三态）。
const { t } = useI18n()
const plugins = ref<PluginInfo[]>([])
const loading = ref(false)

const enabledCount = computed(() => plugins.value.filter(p => p.enabled).length)
const disabledCount = computed(() => plugins.value.filter(p => !p.enabled).length)
const errorCount = computed(() => plugins.value.filter(p => p.status === 'error').length)

function getStatusType(status: string) {
  switch (status) {
    case 'available': return 'success'
    case 'disabled': return 'info'
    case 'error': return 'danger'
    default: return 'info'
  }
}

function getStatusText(status: string) {
  switch (status) {
    case 'available': return t('plugin.status.available')
    case 'disabled': return t('plugin.status.disabled')
    case 'error': return t('plugin.status.error')
    default: return status
  }
}

async function loadPlugins() {
  loading.value = true
  try {
    const result = await listPlugins()
    plugins.value = result || []
  } catch (error) {
    plugins.value = []
    ElMessage.error(t('plugin.list.loadFailed'))
    console.error('Failed to load plugins:', error)
  } finally {
    loading.value = false
  }
}

function handleViewDetails(plugin: PluginInfo) {
  ElMessage.info(t('plugin.list.viewDetails', { name: plugin.display_name }))
}

onMounted(() => {
  loadPlugins()
})
</script>

<style scoped>
.plugin-health__metrics {
  margin-bottom: 24px;
}

.metric {
  text-align: center;
}

.metric h3 {
  margin: 0 0 12px 0;
  font-size: 14px;
  color: #909399;
  font-weight: normal;
}

.metric__value {
  margin: 0;
  font-size: 32px;
  font-weight: 600;
  color: #303133;
}

.metric__value--success {
  color: #67c23a;
}

.metric__value--warning {
  color: #e6a23c;
}

.metric__value--danger {
  color: #f56c6c;
}

.plugin-health__table {
  margin-top: 24px;
}
</style>
