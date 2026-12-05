<script setup lang="ts">
import { ref, computed, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { ElTag, ElProgress } from 'element-plus'
import type { WindowKind, WindowQuotaUsage } from '../api/windowQuota'

const { t } = useI18n()

// Props
interface Props {
  usage?: WindowQuotaUsage
  window?: WindowKind
}

const props = defineProps<Props>()

// 计算属性
const statusColor = computed(() => {
  if (!props.usage) return '#909399'
  
  const { limit, used, utilization } = props.usage
  
  if (limit === 0) return '#909399' // 不限
  if (used > limit) return '#F56C6C' // 超限（红）
  if ((utilization || 0) >= 80) return '#E6A23C' // 接近限额（黄）
  if ((utilization || 0) >= 50) return '#409EFF' // 中等（蓝）
  return '#67C23A' // 正常（绿）
})

const statusLabel = computed(() => {
  if (!props.usage) return ''
  
  const { limit, used } = props.usage
  
  if (limit === 0) return t('windowQuota.status.unlimited')
  if (used > limit) return t('windowQuota.status.overlimit')
  if ((props.usage.utilization || 0) >= 80) return t('windowQuota.status.nearLimit')
  return t('windowQuota.status.normal')
})

// 时间戳格式化
const periodDisplay = computed(() => {
  if (!props.usage) return ''
  
  const start = new Date(props.usage.period_start)
  const end = new Date(props.usage.period_end)
  
  return `${start.toLocaleString()} ~ ${end.toLocaleString()}`
})

// 剩余时间计算
const timeRemaining = computed(() => {
  if (!props.usage) return ''
  
  const end = new Date(props.usage.period_end)
  const now = new Date()
  const diff = end.getTime() - now.getTime()
  
  if (diff <= 0) return t('windowQuota.text.expired')
  
  const hours = Math.floor(diff / (1000 * 60 * 60))
  const minutes = Math.floor((diff % (1000 * 60 * 60)) / (1000 * 60))
  
  if (hours > 0) {
    return `${hours}h ${minutes}m`
  }
  return `${minutes}m`
})
</script>

<template>
  <div class="quota-usage-chart">
    <!-- 统计卡片 -->
    <div class="stats-row">
      <!-- 已用 -->
      <div class="stat-item">
        <span class="label">{{ t('windowQuota.chart.used') }}</span>
        <span class="value">
   {{ usage?.used ?? 0 }}
   <span class="unit">{{ t('windowQuota.unit.credits') }}</span>
        </span>
      </div>

      <!-- 限额 -->
      <div class="stat-item">
        <span class="label">{{ t('windowQuota.chart.limit') }}</span>
        <span v-if="usage?.limit === 0" class="unlimited">
          {{ t('windowQuota.text.unlimited') }}
        </span>
        <span v-else class="value">
          {{ usage?.limit ?? 0 }}
          <span class="unit">{{ t('windowQuota.unit.credits') }}</span>
 </span>
      </div>

      <!-- 剩余 -->
      <div class="stat-item">
        <span class="label">{{ t('windowQuota.chart.remaining') }}</span>
        <span v-if="usage?.remaining === -1" class="unlimited">
   {{ t('windowQuota.text.unlimited') }}
 </span>
        <span v-else class="value">
   {{ usage?.remaining ?? 0 }}
   <span class="unit">{{ t('windowQuota.unit.credits') }}</span>
        </span>
      </div>

      <!-- 状态 -->
      <div class="stat-item">
        <span class="label">{{ t('windowQuota.chart.status') }}</span>
 <el-tag :type="statusColor === '#F56C6C' ? 'danger' : 
          statusColor === '#E6A23C' ? 'warning' :
   statusColor === '#409EFF' ? 'primary' :
   statusColor === '#67C23A' ? 'success' :
          'info'">
          {{ statusLabel }}
        </el-tag>
      </div>
    </div>

    <!-- 进度条 -->
    <div v-if="usage?.limit && usage.limit > 0" class="progress-container">
      <div class="progress-label">
        <span>{{ t('windowQuota.chart.utilization') }}</span>
        <span class="percentage">{{ (usage.utilization || 0).toFixed(1) }}%</span>
      </div>
      <el-progress
        :percentage="Math.min(100, (usage.utilization || 0) | 0)"
        :color="statusColor"
        :text-inside="false"
        :stroke-width="20"
      />
    </div>

    <!-- 时间信息 -->
    <div class="time-info">
      <div class="time-row">
        <span class="label">{{ t('windowQuota.chart.period') }}:</span>
 <span class="value">{{ periodDisplay }}</span>
      </div>
      <div class="time-row">
        <span class="label">{{ t('windowQuota.chart.timeRemaining') }}:</span>
        <span class="value remaining-time">{{ timeRemaining }}</span>
      </div>
    </div>
  </div>
</template>

<style scoped lang="scss">
.quota-usage-chart {
  background: #fff;
  border: 1px solid #ddd;
  border-radius: 4px;
  padding: 20px;

  .stats-row {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(150px, 1fr));
    gap: 20px;
    margin-bottom: 20px;

    .stat-item {
      display: flex;
        flex-direction: column;
 gap: 5px;

      .label {
        color: #666;
        font-size: 12px;
 font-weight: 500;
 text-transform: uppercase;
      }

      .value {
 font-size: 18px;
        font-weight: 600;
        color: #333;

 .unit {
          font-size: 12px;
          color: #999;
   margin-left: 4px;
   font-weight: normal;
        }
      }

      .unlimited {
        font-size: 14px;
        color: #909399;
        font-style: italic;
      }
    }
  }

  .progress-container {
    margin-bottom: 20px;

    .progress-label {
      display: flex;
        justify-content: space-between;
 margin-bottom: 8px;
        font-size: 12px;

      span {
        color: #666;
      }

      .percentage {
 font-weight: 600;
        color: #333;
      }
    }

    :deep(.el-progress) {
      width: 100%;
    }
  }

  .time-info {
    display: flex;
    flex-direction: column;
    gap: 8px;
    padding: 12px;
    background: #f5f7fa;
    border-radius: 3px;
    font-size: 12px;

    .time-row {
      display: flex;
        justify-content: space-between;

      .label {
        color: #666;
        font-weight: 500;
      }

      .value {
 color: #333;
        font-weight: 500;

        &.remaining-time {
          color: #409eff;
        }
      }
    }
  }
}
</style>
