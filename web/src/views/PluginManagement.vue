<template>
  <div class="plugin-management">
    <div class="page-header">
      <h1>{{ t('plugin.management.title') }}</h1>
      <p class="subtitle">{{ t('plugin.management.subtitle') }}</p>
    </div>

    <el-tabs v-model="activeTab" class="plugin-tabs">
      <el-tab-pane :label="t('plugin.management.tabList')" name="list">
        <PluginList />
      </el-tab-pane>

      <el-tab-pane :label="t('plugin.management.tabHealth')" name="health">
        <PluginHealth />
      </el-tab-pane>
    </el-tabs>
  </div>
</template>

<script setup lang="ts">
import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { PluginList, PluginHealth } from '@/components/plugin'
import { ElTabPane, ElTabs } from 'element-plus'

// ★ 2026-12-12 12h 审计轮：页面标题/副标题/页签此前是**硬编码中文**
// ★ ⇒ 非中文语种下这三个文案仍是中文 ⇒ i18n 化。
const { t } = useI18n()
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
  color: #303333;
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
