<template>
  <div class="plugin-marketplace">
    <div class="page-header">
      <h1>插件市场</h1>
      <p class="subtitle">发现和安装新插件</p>
    </div>

    <el-tabs v-model="activeTab" class="marketplace-tabs">
      <el-tab-pane label="浏览插件" name="browse">
        <MarketplaceList />
      </el-tab-pane>

      <el-tab-pane label="插件详情" name="detail" v-if="selectedPluginId">
        <MarketplaceDetail :plugin-id="selectedPluginId" @back="handleBack" />
      </el-tab-pane>
    </el-tabs>
  </div>
</template>

<script setup lang="ts">
import { ref } from 'vue'
import { ElTabs, ElTabPane } from 'element-plus'
import { MarketplaceList, MarketplaceDetail } from '@/components/marketplace'

const activeTab = ref('browse')
const selectedPluginId = ref<string | null>(null)

function handleBack() {
  selectedPluginId.value = null
  activeTab.value = 'browse'
}
</script>

<style scoped>
.plugin-marketplace {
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
  color: #909399;
  font-size: 14px;
}

.marketplace-tabs {
  background: #fff;
  padding: 16px;
  border-radius: 4px;
  box-shadow: 0 2px 12px 0 rgba(0, 0, 0, 0.1);
}
</style>
