<template>
  <div class="marketplace-container">
    <div class="page-header">
      <h1>插件市场</h1>
      <p class="subtitle">浏览和安装社区插件，扩展网关功能</p>
    </div>

    <el-tabs v-model="activeTab" class="marketplace-tabs">
      <el-tab-pane label="浏览插件" name="list">
        <MarketplaceList v-if="!selectedPluginId" @view-details="handleViewDetails" />
        <MarketplaceDetail
          v-else
          :plugin-id="selectedPluginId"
          @back="handleBack"
        />
      </el-tab-pane>

      <el-tab-pane label="已安装" name="installed">
        <PluginList />
      </el-tab-pane>
    </el-tabs>
  </div>
</template>

<script setup lang="ts">
import { ref } from 'vue'
import { MarketplaceList, MarketplaceDetail } from '../components/marketplace'
import PluginList from '../components/plugin/PluginList.vue'

const activeTab = ref('list')
const selectedPluginId = ref<string | null>(null)

function handleViewDetails(pluginId: string) {
  selectedPluginId.value = pluginId
}

function handleBack() {
  selectedPluginId.value = null
}
</script>

<style scoped>
.marketplace-container {
  padding: 24px;
}

.page-header {
  margin-bottom: 24px;
}

.page-header h1 {
  margin: 0 0 8px 0;
  font-size: 28px;
  font-weight: 600;
  color: #303133;
}

.subtitle {
  margin: 0;
  color: #606266;
  font-size: 14px;
}

.marketplace-tabs {
  margin-top: 24px;
}
</style>
