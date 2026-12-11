<template>
  <div class="plugin-management">
    <div class="plugin-management__header">
      <h1>插件管理</h1>
      <p>管理网关插件的启用、配置和监控</p>
    </div>

    <el-tabs v-model="activeTab" class="plugin-management__tabs">
      <el-tab-pane label="插件列表" name="list">
        <PluginList />
      </el-tab-pane>

      <el-tab-pane label="健康监控" name="health">
        <PluginHealth />
      </el-tab-pane>
    </el-tabs>
  </div>
</template>

<script setup lang="ts">
import { ref } from 'vue'
import PluginList from '@/components/plugin/PluginList.vue'
import PluginHealth from '@/components/plugin/PluginHealth.vue'

const activeTab = ref('list')
</script>

<style scoped>
.plugin-management {
  padding: 24px;
}

.plugin-management__header {
  margin-bottom: 24px;
}

.plugin-management__header h1 {
  margin: 0 0 8px 0;
  font-size: 24px;
  font-weight: 600;
  color: #303133;
}

.plugin-management__header p {
  margin: 0;
  font-size: 14px;
  color: #606266;
}

.plugin-management__tabs {
  margin-top: 24px;
}
</style>
