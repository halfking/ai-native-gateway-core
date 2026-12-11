<template>
  <div class="plugin-health">
    <el-row :gutter="20" class="plugin-health__metrics">
      <el-col :xs="24" :sm="12" :md="6">
        <el-card>
          <div class="metric">
            <h3>插件总数</h3>
            <p class="metric__value">{{ plugins.length }}</p>
          </div>
        </el-card>
      </el-col>

      <el-col :xs="24" :sm="12" :md="6">
        <el-card>
          <div class="metric">
            <h3>已启用</h3>
            <p class="metric__value metric__value--success">{{ enabledCount }}</p>
          </div>
        </el-card>
      </el-col>

      <el-col :xs="24" :sm="12" :md="6">
        <el-card>
          <div class="metric">
            <h3>已停用</h3>
            <p class="metric__value metric__value--warning">{{ disabledCount }}</p>
          </div>
        </el-card>
      </el-col>

      <el-col :xs="24" :sm="12" :md="6">
        <el-card>
          <div class="metric">
            <h3>错误数</h3>
            <p class="metric__value metric__value--danger">{{ errorCount }}</p>
          </div>
        </el-card>
      </el-col>
    </el-row>

    <el-card class="plugin-health__table">
      <el-table v-loading="loading" :data="plugins" stripe>
        <el-table-column prop="display_name" label="插件名称" min-width="150" />
        
        <el-table-column label="状态" width="120">
          <template #default="{ row }">
            <el-tag :type="getStatusType(row.status)">
              {{ getStatusText(row.status) }}
            </el-tag>
          </template>
        </el-table-column>

        <el-table-column label="健康" width="120">
          <template #default="{ row }">
            <el-tag :type="row.enabled ? 'success' : 'info'">
              {{ row.enabled ? '健康' : '已停止' }}
            </el-tag>
          </template>
        </el-table-column>

        <el-table-column prop="version" label="版本" width="120" />

        <el-table-column label="操作" width="100">
          <template #default="{ row }">
            <el-button size="small" @click="handleViewDetails(row)">
              详情
            </el-button>
          </template>
        </el-table-column>
      </el-table>
    </el-card>
  </div>
</template>

<script setup lang="ts">
import { ref, computed, onMounted } from 'vue'
import { ElMessage } from 'element-plus'
import { useI18n } from 'vue-i18n'
import { listPlugins } from '@/api/plugins'
import type { PluginInfo } from '@/types/plugin.types'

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
    case 'available': return '可用'
    case 'disabled': return '已停用'
    case 'error': return '错误'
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
    ElMessage.error('加载插件列表失败')
    console.error('Failed to load plugins:', error)
  } finally {
    loading.value = false
  }
}

function handleViewDetails(plugin: PluginInfo) {
  ElMessage.info(`查看 ${plugin.display_name} 详情`)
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
