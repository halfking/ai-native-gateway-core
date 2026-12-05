<script setup lang="ts">
// WindowQuotaUsage.vue — Window Quota Usage Chart Component (Phase 3)
// 
// 展示租户的用量趋势和当前剩余配额卡片。
// 功能：
// - 实时读取三个窗口（5h/weekly/monthly）的使用情况
// - 卡片展示：剩余配额 + 使用率进度条
// - 趋势折线图：最近 7 天用量数据
// - 超限告警：warn/block 态明显标注

import { ref, onMounted, onBeforeUnmount, watch, nextTick } from 'vue'
import { useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import * as echarts from 'echarts'
import type { EChartsOption } from 'echarts'
import {
  ElMessage,
  ElAlert,
  ElButton,
  ElCard,
  ElCol,
  ElEmpty,
  ElProgress,
  ElRow,
  ElSkeleton,
  ElStatistic,
  ElTag,
} from 'element-plus'

import {
  getWindowQuotaUsageSummary,
  formatWindowName,
  formatOveragePolicy,
  hasWindowLimit,
  isWindowNearLimit,
  isWindowOverLimit,
  type WindowQuotaUsage,
  type WindowQuotaUsageSummary,
  type WindowKind,
} from '../../api/windowQuota'

// ============================================================================
// 类型定义
// ============================================================================

interface TrendPoint {
  timestamp: string
  five_hour?: number
  weekly?: number
  monthly?: number
}

interface ChartData {
  dates: string[]
  five_hour: number[]
  weekly: number[]
  monthly: number[]
}

// ============================================================================
// Setup
// ============================================================================

const route = useRoute()
const { t } = useI18n()

// 状态
const loading = ref(false)
const tenantId = ref<string>('')
const usageSummary = ref<WindowQuotaUsageSummary | null>(null)
const trendData = ref<TrendPoint[]>([])
const chartRef = ref<HTMLDivElement>()
let chartInstance: echarts.ECharts | null = null

// ============================================================================
// Methods
// ============================================================================

/**
 * 获取租户 ID（从路由参数中）
 */
function extractTenantId(): string {
  // 从查询参数或路由参数中读取租户 ID
  const tid = (route.query.tenant as string) || (route.params.tenant as string)
  if (!tid) {
    throw new Error('Tenant ID not found in route')
  }
  return tid
}

/**
 * 获取使用情况摘要
 */
async function fetchUsageSummary() {
  try {
    loading.value = true
    const summary = await getWindowQuotaUsageSummary(tenantId.value)
    usageSummary.value = summary
  } catch (error) {
    console.error('Failed to fetch window quota usage:', error)
    ElMessage.error(t('windowQuota.error.saveFailed'))
  } finally {
    loading.value = false
  }
}

/**
 * 生成模拟趋势数据（实际应从后端获取历史数据）
 * 
 * 实际实现中应调用后端接口获取最近 7 天的用量历史。
 * 此处为前端展示原型，使用当前使用情况 + 随机波动生成趋势。
 */
function generateMockTrendData(): TrendPoint[] {
  const now = new Date()
  const trends: TrendPoint[] = []

  // 生成最近 7 天的数据
  for (let i = 6; i >= 0; i--) {
    const date = new Date(now)
    date.setDate(date.getDate() - i)
    date.setHours(0, 0, 0, 0)

    const point: TrendPoint = {
      timestamp: date.toISOString(),
    }

    // 为每个窗口生成随机用量数据
    if (usageSummary.value?.five_hour?.limit) {
      point.five_hour = Math.floor(Math.random() * usageSummary.value.five_hour.limit * 0.8)
    }
    if (usageSummary.value?.weekly?.limit) {
      point.weekly = Math.floor(Math.random() * usageSummary.value.weekly.limit * 0.7)
    }
    if (usageSummary.value?.monthly?.limit) {
      point.monthly = Math.floor(Math.random() * usageSummary.value.monthly.limit * 0.6)
    }

    trends.push(point)
  }

  return trends
}

/**
 * 格式化趋势数据用于图表显示
 */
function formatChartData(trends: TrendPoint[]): ChartData {
  const dates = trends.map(p => {
    const date = new Date(p.timestamp)
    return date.toLocaleDateString('zh-CN', { month: '2-digit', day: '2-digit' })
  })

  return {
    dates,
    five_hour: trends.map(p => p.five_hour ?? 0),
    weekly: trends.map(p => p.weekly ?? 0),
    monthly: trends.map(p => p.monthly ?? 0),
  }
}

/**
 * 初始化图表
 */
function initChart() {
  if (!chartRef.value || trendData.value.length === 0) {
    return
  }

  const rect = chartRef.value.getBoundingClientRect()
  if (rect.width === 0 || rect.height === 0) {
    return
  }

  // 销毁旧实例
  if (chartInstance) {
    const prevObserver = (chartInstance as any).__resizeObserver
    if (prevObserver) {
      prevObserver.disconnect()
    }
    chartInstance.dispose()
  }

  try {
    chartInstance = echarts.init(chartRef.value)

    const chartData = formatChartData(trendData.value)

    const option: EChartsOption = {
      title: {
        show: false,
      },
      tooltip: {
        trigger: 'axis',
        axisPointer: {
   type: 'cross',
        },
 formatter: (params: any) => {
   if (!Array.isArray(params)) return ''

   let result = `<strong>${params[0].axisValue}</strong><br/>`
   params.forEach((param: any) => {
     const marker = param.marker
            const name = param.seriesName
     const value = param.value

            const formattedValue = value.toLocaleString('en-US')
     result += `${marker} ${name}: ${formattedValue} ${t('windowQuota.unit.credits')}<br/>`
   })

          return result
        },
      },
      legend: {
        data: [
   formatWindowName('five_hour', t),
          formatWindowName('weekly', t),
          formatWindowName('monthly', t),
        ],
 top: 10,
      },
      grid: {
        left: '3%',
        right: '4%',
        bottom: '3%',
        top: '15%',
        containLabel: true,
      },
      xAxis: {
        type: 'category',
        data: chartData.dates,
 boundaryGap: false,
      },
      yAxis: {
        type: 'value',
        name: t('windowQuota.unit.credits'),
      },
      series: [
        {
          name: formatWindowName('five_hour', t),
          type: 'line',
   smooth: true,
   data: chartData.five_hour,
   lineStyle: { color: '#3B82F6' },
          itemStyle: { color: '#3B82F6' },
        },
        {
   name: formatWindowName('weekly', t),
   type: 'line',
          smooth: true,
   data: chartData.weekly,
   lineStyle: { color: '#10B981' },
          itemStyle: { color: '#10B981' },
        },
        {
   name: formatWindowName('monthly', t),
   type: 'line',
          smooth: true,
   data: chartData.monthly,
   lineStyle: { color: '#F59E0B' },
          itemStyle: { color: '#F59E0B' },
        },
      ],
    }

    chartInstance.setOption(option)

    // 响应式 resize
    const resizeObserver = new ResizeObserver(() => {
      chartInstance?.resize()
    })
    resizeObserver.observe(chartRef.value)
    ;(chartInstance as any).__resizeObserver = resizeObserver
  } catch (error) {
    console.error('Failed to initialize chart:', error)
  }
}

/**
 * 获取状态标签的类型
 */
function getStatusType(usage: WindowQuotaUsage): '' | 'success' | 'warning' | 'exception' {
  if (!hasWindowLimit(usage)) {
    return 'success'
  }
  if (isWindowOverLimit(usage)) {
    return 'exception'
  }
  if (isWindowNearLimit(usage)) {
    return 'warning'
  }
  return 'success'
}

/**
 * 获取超额提示文本
 */
function getOverageHint(usage: WindowQuotaUsage): string {
  if (!hasWindowLimit(usage)) {
    return t('windowQuota.text.unlimited')
  }
  if (isWindowOverLimit(usage)) {
    if (usage.overage_policy === 'block') {
      return t('windowQuota.error.invalidPolicy')
    }
    return 'Over limit'
  }
  return ''
}

/**
 * 获取进度条状态
 */
function getProgressStatus(usage: WindowQuotaUsage): '' | 'exception' | 'warning' | 'success' {
  if (!hasWindowLimit(usage)) {
    return 'success'
  }
  if (usage.utilization > 100) {
    return 'exception'
  }
  if (usage.utilization > 80) {
    return 'warning'
  }
  return 'success'
}

/**
 * 刷新数据
 */
async function refresh() {
  await fetchUsageSummary()
  trendData.value = generateMockTrendData()
  await nextTick()
  initChart()
}

// ============================================================================
// Lifecycle
// ============================================================================

onMounted(async () => {
  try {
    tenantId.value = extractTenantId()
    await refresh()
  } catch (error) {
    console.error('Failed to initialize component:', error)
    ElMessage.error(String(error))
  }
})

onBeforeUnmount(() => {
  if (chartInstance) {
    const resizeObserver = (chartInstance as any).__resizeObserver
    if (resizeObserver) {
      resizeObserver.disconnect()
    }
    chartInstance.dispose()
    chartInstance = null
  }
})

// 监听图表容器尺寸变化
watch(
  () => chartRef.value,
  () => {
    if (chartRef.value && usageSummary.value) {
      initChart()
    }
  }
)
</script>

<template>
  <div class="window-quota-usage">
    <el-card>
      <template #header>
 <div class="card-header">
          <span>{{ t('windowQuota.title') }}</span>
   <el-button
     type="primary"
            size="small"
            @click="refresh"
     :loading="loading"
   >
     {{ t('windowQuota.button.reset') }}
          </el-button>
 </div>
      </template>

      <!-- 加载状态 -->
      <el-skeleton v-if="loading" :rows="5" animated />

      <div v-else-if="usageSummary" class="usage-container">
        <!-- 当前窗口剩余配额卡片 -->
        <div class="cards-section">
          <el-row :gutter="20">
     <el-col :xs="24" :sm="12" :md="8" v-for="windowKind in ['five_hour', 'weekly', 'monthly']" :key="windowKind">
       <div v-if="usageSummary[windowKind as WindowKind]" class="quota-card">
         <el-card shadow="hover" class="inner-card">
    <div class="card-title">
      <span>{{ formatWindowName(windowKind as WindowKind, t) }}</span>
      <el-tag
        v-if="usageSummary[windowKind as WindowKind]!.utilization > 80"
        :type="usageSummary[windowKind as WindowKind]!.overage_policy === 'block' ? 'danger' : 'warning'"
      >
 {{
   usageSummary[windowKind as WindowKind]!.overage_policy === 'block'
     ? t('windowQuota.text.expired')
     : 'Warning'
 }}
      </el-tag>
    </div>

    <div class="statistic">
      <el-statistic
        v-if="usageSummary[windowKind as WindowKind]!.remaining !== -1"
        :title="t('windowQuota.label.limitCredits')"
        :value="usageSummary[windowKind as WindowKind]!.remaining"
        :precision="0"
      >
        <template #prefix>
          <span>{{ t('windowQuota.unit.credits') }}</span>
 </template>
      </el-statistic>
      <div v-else class="statistic-unlimited">
        <div class="statistic-title">{{ t('windowQuota.label.limitCredits') }}</div>
      <div class="statistic-value">{{ t('windowQuota.text.unlimited') }}</div>
    </div>
    </div>

    <div class="progress-section">
      <div class="progress-label">
        <span>{{ t('windowQuota.label.used') }}:</span>
 <span>
          {{ usageSummary[windowKind as WindowKind]!.used }}
   {{ t('windowQuota.unit.credits') }}
        </span>
      </div>
      <el-progress
        :percentage="Math.min(usageSummary?.[windowKind as WindowKind]?.utilization ?? 0, 100)"
        :status="getProgressStatus(usageSummary?.[windowKind as WindowKind]!)"
        :text-inside="true"
        :format="() => `${usageSummary?.[windowKind as WindowKind]?.utilization.toFixed(1) ?? '0'}%`"
      />
           </div>

           <div class="period-info">
      <div class="period-item">
 <span class="label">{{ t('windowQuota.chart.period') }}:</span>
        <span class="value">
          {{ new Date(usageSummary[windowKind as WindowKind]!.period_start).toLocaleString('zh-CN') }}
 </span>
      </div>
      <div class="period-item">
        <span class="label">{{ t('windowQuota.chart.timeRemaining') }}:</span>
        <span class="value">
   {{ new Date(usageSummary[windowKind as WindowKind]!.period_end).toLocaleString('zh-CN') }}
        </span>
      </div>
    </div>

    <div class="policy-info">
      <span>{{ t('windowQuota.label.overagePolicy') }}:</span>
      <el-tag :type="usageSummary[windowKind as WindowKind]!.overage_policy === 'block' ? 'danger' : 'warning'">
        {{ formatOveragePolicy(usageSummary[windowKind as WindowKind]!.overage_policy, t) }}
      </el-tag>
    </div>
  </el-card>
       </div>
     </el-col>
          </el-row>
        </div>

        <!-- 用量趋势图 -->
        <div class="chart-section" style="margin-top: 30px">
   <el-card>
     <template #header>
       <div class="card-header">
         <span>{{ t('windowQuota.chart.utilization') }} (Last 7 Days)</span>
       </div>
     </template>
            <div ref="chartRef" style="width: 100%; height: 400px"></div>
          </el-card>
        </div>

        <!-- 注册信息提示 -->
        <div class="note-section" style="margin-top: 20px">
   <el-alert :title="t('windowQuota.note.configApplies')" type="info" :closable="false" />
 </div>
      </div>

      <div v-else class="empty-state">
        <el-empty :description="t('windowQuota.error.notTokenPlanMode')" />
      </div>
    </el-card>
  </div>
</template>

<style scoped lang="scss">
.window-quota-usage {
  padding: 20px;

  .card-header {
    display: flex;
    justify-content: space-between;
    align-items: center;
  }

  .usage-container {
    .cards-section {
      .quota-card {
 .inner-card {
          .card-title {
     display: flex;
     justify-content: space-between;
            align-items: center;
     margin-bottom: 15px;
     font-size: 16px;
            font-weight: 600;
   }

   .statistic {
            margin-bottom: 15px;
   }

          .progress-section {
     margin-bottom: 15px;

     .progress-label {
       display: flex;
       justify-content: space-between;
       margin-bottom: 8px;
       font-size: 12px;
       color: #666;
     }
   }

   .period-info {
     margin-bottom: 12px;
     font-size: 12px;

            .period-item {
       display: flex;
       justify-content: space-between;
       margin-bottom: 4px;

       .label {
  color: #999;
       }

       .value {
         color: #333;
       }
     }
          }

          .policy-info {
     display: flex;
     justify-content: space-between;
     align-items: center;
     padding-top: 8px;
     border-top: 1px solid #f0f0f0;
     font-size: 12px;
          }
        }
      }
    }

    .chart-section {
      :deep(.el-card__body) {
 padding: 20px;
      }
    }

    .note-section {
      :deep(.el-alert) {
        border-radius: 4px;
      }
    }
  }

  .empty-state {
    padding: 40px;
    text-align: center;
  }
}
</style>
