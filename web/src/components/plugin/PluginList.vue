<template>
  <div class="plugin-list">
    <div class="plugin-list__filters">
      <el-input
        v-model="filters.search"
        placeholder="搜索插件"
        clearable
        style="width: 300px"
      />

      <el-select
        v-model="filters.enabledFilter"
        placeholder="全部"
        clearable
        style="width: 150px"
      >
        <el-option label="全部" :value="null" />
        <el-option label="已启用" :value="true" />
        <el-option label="已停用" :value="false" />
      </el-select>
    </div>

    <el-row v-loading="loading" :gutter="20" class="plugin-list__grid">
      <el-col
        v-for="plugin in filteredPlugins"
        :key="plugin.plugin_id"
        :xs="24"
        :sm="12"
        :md="8"
      >
        <PluginCard
          :plugin="plugin"
          @toggle="handleToggle"
          @view-details="handleViewDetails"
        />
      </el-col>
    </el-row>

    <el-empty
      v-if="!loading && filteredPlugins.length === 0"
      description="暂无插件"
    />
  </div>
</template>

<script setup lang="ts">
import { ref, computed, onMounted } from 'vue'
import { ElMessage } from 'element-plus'
import { useI18n } from 'vue-i18n'
import PluginCard from './PluginCard.vue'
import { listPlugins, activatePlugin, deactivatePlugin } from '@/api/plugins'
import type { PluginInfo } from '@/types/plugin.types'

const { t } = useI18n()
const plugins = ref<PluginInfo[]>([])
const loading = ref(false)
const filters = ref({
  search: '',
  enabledFilter: null as boolean | null
})

const filteredPlugins = computed(() => {
  return plugins.value.filter(plugin => {
    if (filters.value.search) {
      const searchLower = filters.value.search.toLowerCase()
      if (!plugin.display_name.toLowerCase().includes(searchLower)) {
        return false
      }
    }

    if (filters.value.enabledFilter !== null) {
      if (plugin.enabled !== filters.value.enabledFilter) {
        return false
      }
    }

    return true
  })
})

async function loadPlugins() {
  loading.value = true
  try {
    plugins.value = await listPlugins()
  } catch (error) {
    ElMessage.error('加载插件列表失败')
    console.error('Failed to load plugins:', error)
  } finally {
    loading.value = false
  }
}

async function handleToggle(pluginId: string, enabled: boolean) {
  try {
    if (enabled) {
      await activatePlugin(pluginId)
      ElMessage.success('插件已启用')
    } else {
      await deactivatePlugin(pluginId)
      ElMessage.success('插件已停用')
    }
    await loadPlugins()
  } catch (error) {
    ElMessage.error('切换插件状态失败')
    console.error('Failed to toggle plugin:', error)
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
.plugin-list__filters {
  display: flex;
  gap: 16px;
  margin-bottom: 24px;
}

.plugin-list__grid {
  margin-top: 24px;
}
</style>
