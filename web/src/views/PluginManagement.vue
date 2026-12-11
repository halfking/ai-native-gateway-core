<template>
  <div class="plugin-management">
    <div class="page-header">
      <h1>插件管理</h1>
      <p class="subtitle">管理和配置已安装的插件</p>
    </div>

    <el-tabs v-model="activeTab" class="plugin-tabs">
      <el-tab-pane label="插件列表" name="list">
        <PluginList />
      </el-tab-pane>

      <el-tab-pane label="健康状态" name="health">
        <PluginHealth />
      </el-tab-pane>
    </el-tabs>
  </div>
</template>

<script setup lang="ts">
import { ref } from 'vue'
import { PluginList, PluginHealth } from '@/components/plugin'

const activeTab = ref('list')
</script>

<style scoped>
.plugin-management {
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

.plugin-tabs {
  background: #fff;
  padding: 16px;
  border-radius: 4px;
  box-shadow: 0 2px 12px 0 rgba(0, 0, 0, 0.1);
}
</style>
