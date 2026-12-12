<template>
  <el-card class="plugin-card" :class="{ 'plugin-card--disabled': !plugin.enabled }">
    <div class="plugin-card__header">
      <div class="plugin-card__title">
        <h3>{{ plugin.display_name }}</h3>
        <el-tag v-if="plugin.essential" size="small" type="danger">
          {{ t('plugin.essential') }}
        </el-tag>
      </div>
      <el-tag :type="statusType">{{ t(`plugin.status.${plugin.status}`) }}</el-tag>
    </div>

    <div class="plugin-card__body">
      <p v-if="plugin.metadata.description" class="plugin-card__description">
        {{ plugin.metadata.description }}
      </p>
      <div class="plugin-card__meta">
        <span>{{ t('plugin.version') }}: {{ plugin.version }}</span>
      </div>
    </div>

    <div class="plugin-card__footer">
      <el-switch
        :model-value="plugin.enabled"
        :disabled="plugin.essential"
        @change="handleToggle"
      />
      <el-button size="small" @click="handleViewDetails">
        {{ t('plugin.details') }}
      </el-button>
    </div>
  </el-card>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { PluginInfo } from '@/types/plugin.types'
import { ElButton, ElCard, ElSwitch, ElTag } from 'element-plus'

interface Props {
  plugin: PluginInfo
}

interface Emits {
  (e: 'toggle', pluginId: string, enabled: boolean): void
  (e: 'view-details', plugin: PluginInfo): void
}

const props = defineProps<Props>()
const emit = defineEmits<Emits>()
const { t } = useI18n()

const statusType = computed(() => {
  switch (props.plugin.status) {
    case 'available': return 'success'
    case 'disabled': return 'info'
    case 'error': return 'danger'
    default: return 'info'
  }
})

// el-switch 的 change 回调签名是 string | number | boolean（组件库口径）；
// 这里的 model-value 是布尔，所以只会收到布尔值。
function handleToggle(val: string | number | boolean) {
  emit('toggle', props.plugin.plugin_id, val === true)
}

function handleViewDetails() {
  emit('view-details', props.plugin)
}
</script>

<style scoped>
.plugin-card {
  margin-bottom: 16px;
}

.plugin-card--disabled {
  opacity: 0.6;
}

.plugin-card__header {
  display: flex;
  justify-content: space-between;
  align-items: flex-start;
  margin-bottom: 12px;
}

.plugin-card__title {
  display: flex;
  align-items: center;
  gap: 8px;
}

.plugin-card__title h3 {
  margin: 0;
  font-size: 16px;
  font-weight: 600;
}

.plugin-card__description {
  color: #606266;
  font-size: 14px;
  margin-bottom: 8px;
}

.plugin-card__meta {
  font-size: 12px;
  color: #909399;
}

.plugin-card__footer {
  display: flex;
  justify-content: space-between;
  align-items: center;
  margin-top: 16px;
  padding-top: 16px;
  border-top: 1px solid #ebeef5;
}
</style>
