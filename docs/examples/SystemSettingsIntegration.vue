<!-- 在现有的SettingsView.vue中集成SystemSettingsModal -->

<template>
  <div class="settings-view">
    <!-- 现有设置内容 -->
    <div class="settings-sections">
      <!-- 基础设置 - 点击打开完整弹窗 -->
      <el-card class="setting-card" shadow="hover" @click="openSystemSettings">
        <template #header>
          <div class="card-header">
            <el-icon><Setting /></el-icon>
            <span>系统基础设置</span>
            <el-tag type="primary" size="small">增强</el-tag>
          </div>
        </template>
        <div class="card-content">
          <p class="card-description">
            统一管理所有系统配置，包括日志级别、时区、存储路径等。
            支持配置验证、目录浏览、一键恢复默认值。
          </p>
          <el-button type="primary" size="small">
            打开完整设置
            <el-icon><ArrowRight /></el-icon>
          </el-button>
        </div>
      </el-card>

      <!-- 其他现有设置卡片... -->
    </div>

    <!-- 系统设置弹窗 -->
    <SystemSettingsModal
      v-model="systemSettingsVisible"
      @refresh="handleRefresh"
    />
  </div>
</template>

<script setup lang="ts">
import { ref } from 'vue'
import { Setting, ArrowRight } from '@element-plus/icons-vue'
import SystemSettingsModal from '@/components/SystemSettingsModal.vue'

const systemSettingsVisible = ref(false)

const openSystemSettings = () => {
  systemSettingsVisible.value = true
}

const handleRefresh = () => {
  // 刷新页面或重新加载数据
  console.log('配置已更新，刷新页面...')
}
</script>

<style scoped lang="scss">
.settings-view {
  padding: 20px;

  .settings-sections {
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(300px, 1fr));
    gap: 20px;

    .setting-card {
      cursor: pointer;
      transition: all 0.3s;

      &:hover {
        transform: translateY(-4px);
        box-shadow: 0 4px 16px rgba(0, 0, 0, 0.1);
      }

      .card-header {
        display: flex;
        align-items: center;
        gap: 8px;
        font-size: 16px;
        font-weight: 600;

        .el-icon {
          font-size: 20px;
          color: var(--el-color-primary);
        }
      }

      .card-content {
        .card-description {
          margin-bottom: 16px;
          color: var(--el-text-color-secondary);
          font-size: 14px;
          line-height: 1.6;
        }
      }
    }
  }
}
</style>
