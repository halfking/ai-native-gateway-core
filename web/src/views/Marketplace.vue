<!-- ★★ 2026-12-12 12h 审计轮 · Marketplace 链路**未接线** ★★
     ① 后端 /api/v1/marketplace/* 无任何 Go 实现（本页请求必然 404）；
     ② 前端从未注册路由（本页不可达）；
     ③ 本组件内是硬编码占位数据，安装/卸载无真实副作用。
     ⇒ 本页是「占位实现」不是「可用功能」；待属主拍板「落地后端 or 整条摘除」。
     ⇒ 页面上任何"已安装/可购买"字样都不代表真实状态。 -->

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
import { ElTabPane, ElTabs } from 'element-plus'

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
