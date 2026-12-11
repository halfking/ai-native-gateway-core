<template>
  <div class="plugin-list">
    <div class="plugin-list__filters">
      <el-input
        v-model="filters.search"
        :placeholder="t('plugin.list.searchPlaceholder')"
        clearable
        style="width: 300px"
      />

      <el-select
        v-model="filters.enabledFilter"
        :placeholder="t('plugin.list.filterAll')"
        clearable
        style="width: 150px"
      >
        <el-option :label="t('plugin.list.filterAll')" :value="null" />
        <el-option :label="t('plugin.list.filterEnabled')" :value="true" />
        <el-option :label="t('plugin.list.filterDisabled')" :value="false" />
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
      :description="t('plugin.list.empty')"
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

// ★ 2026-12-12 12h 审计轮：筛选项/空态/反馈文案此前是**硬编码中文**
// ★ ⇒ 非中文语种下仍是中文 ⇒ i18n 化。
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
    ElMessage.error(t('plugin.list.loadFailed'))
    console.error('Failed to load plugins:', error)
  } finally {
    loading.value = false
  }
}

async function handleToggle(pluginId: string, enabled: boolean) {
  try {
    if (enabled) {
      await activatePlugin(pluginId)
      ElMessage.success(t('plugin.list.enableSuccess'))
    } else {
      await deactivatePlugin(pluginId)
      ElMessage.success(t('plugin.list.disableSuccess'))
    }
    await loadPlugins()
  } catch (error) {
    ElMessage.error(t('plugin.list.toggleFailed'))
    console.error('Failed to toggle plugin:', error)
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
.plugin-list {
  width: 100%;
}

.plugin-list__filters {
  display: flex;
  gap: 16px;
  margin-bottom: 24px;
}

.plugin-list__grid {
  margin-top: 24px;
}
</style>
