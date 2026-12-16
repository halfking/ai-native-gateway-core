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
  ElOption,
  ElProgress,
  ElRow,
  ElSelect,
  ElSkeleton,
  ElStatistic,
  ElTag,
} from 'element-plus'

import {
  getWindowQuotaUsageSummary,
  getWindowQuotaTrend,
  formatWindowName,
  formatOveragePolicy,
  hasWindowLimit,
  isWindowNearLimit,
  isWindowOverLimit,
  type WindowQuotaUsage,
  type WindowQuotaUsageSummary,
  type WindowKind,
  type WindowQuotaTrendPoint,
} from '../../api/windowQuota'
import { getTenantsAdmin } from '../../api/admin'

// ============================================================================
// 类型定义
// ============================================================================

interface ChartData {
  dates: string[]
  credits: number[]
}

interface TenantOption {
  code: string
  name: string
}

// ============================================================================
// Setup
// ============================================================================

const route = useRoute()
const { t } = useI18n()

// 状态
const loading = ref(false)
const tenantId = ref<string>('')
const tenantOptions = ref<TenantOption[]>([])
const usageSummary = ref<WindowQuotaUsageSummary | null>(null)
const trendData = ref<WindowQuotaTrendPoint[]>([])
const chartRef = ref<HTMLDivElement>()
let chartInstance: echarts.ECharts | null = null

// ============================================================================
// Methods
// ============================================================================

/**
 * 获取租户 ID（从路由查询参数中；缺失返回空串，由页面租户选择器接管）
 */
function extractTenantId(): string {
  const tid = (route.query.tenant as string) || (route.params.tenant as string)
  return tid || ''
}

/**
 * 加载可选租户列表（用于菜单直链无 ?tenant= 时选择租户）
 */
async function loadTenantOptions() {
  try {
    const tenants = await getTenantsAdmin()
    tenantOptions.value = (tenants || []).map(tn => ({ code: tn.code, name: tn.name || tn.code }))
  } catch (error) {
    console.error('Failed to load tenants:', error)
  }
}

/**
 * 切换租户：写回地址栏 query（刷新后保持），并重新拉数
 */
async function onTenantChange(code: string) {
  tenantId.value = code
  if (code) {
    const url = new URL(window.location.href)
    url.searchParams.set('tenant', code)
    window.history.replaceState({}, '', url.toString())
  }
  await refresh()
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
    ElMessage.error(t('windowQuota.error.usageLoadFailed'))
  } finally {
    loading.value = false
  }
}

/**
 * 获取最近 7 天真实用量趋势（usage_facts 按 UTC 日聚合）。
 *
 * 2026-12-16 监控面修复：原 generateMockTrendData 用 Math.random() 生成假数据，
 * 现接后端 GET /api/admin/billing/quotas/{tenant}/window-trend。
 */
async function fetchTrend() {
  try {
    const resp = await getWindowQuotaTrend(tenantId.value, 7)
    trendData.value = resp.points || []
  } catch (error) {
    console.error('Failed to fetch window quota trend:', error)
    trendData.value = []
    ElMessage.error(t('windowQuota.error.usageLoadFailed'))
  }
}

/**
 * 格式化趋势数据用于图表显示（真实每日 credits 序列）
 */
function formatChartData(points: WindowQuotaTrendPoint[]): ChartData {
  return {
    dates: points.map(p => p.date),
    credits: points.map(p => p.credits ?? 0),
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
      title: { show: false },
      tooltip: {
        trigger: 'axis',
        axisPointer: { type: 'cross' },
        formatter: (params: any) => {
          if (!Array.isArray(params) || params.length === 0) return ''
          const param = params[0]
          const value = Number(param.value ?? 0).toLocaleString('en-US')
          return `<strong>${param.axisValue}</strong><br/>${param.marker} ${param.seriesName}: ${value} ${t('windowQuota.unit.credits')}`
        },
      },
      legend: {
        data: [t('windowQuota.chart.dailyCredits')],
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
          name: t('windowQuota.chart.dailyCredits'),
          type: 'line',
          smooth: true,
          data: chartData.credits,
          lineStyle: { color: '#3B82F6' },
          itemStyle: { color: '#3B82F6' },
        },
      ],
    }

    chartInstance.setOption(option)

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
 * 跳转到窗口额度配置页（写页路由 /admin/billing/window-quota/config）
 */
function goConfigPage() {
  if (!tenantId.value) return
  window.location.href = `/admin/billing/window-quota/config?tenant=${encodeURIComponent(tenantId.value)}`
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
  if (!tenantId.value) {
    ElMessage.warning(t('windowQuota.error.tenantRequired'))
    return
  }
  await Promise.all([fetchUsageSummary(), fetchTrend()])
  await nextTick()
  initChart()
}

// ============================================================================
// Lifecycle
// ============================================================================

onMounted(async () => {
  tenantId.value = extractTenantId()
  // 菜单入口 /admin/billing/window-quota 不带 ?tenant=（2026-12-16 核实缺口 #2：
  // 原先直接抛 'Tenant ID not found in route' ⇒ 点菜单进不去）。现在加载租户
  // 列表供选择；带 ?tenant= 时直接加载读数。
  void loadTenantOptions()
  if (tenantId.value) {
    await refresh()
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
          <div class="header-actions">
            <el-select
              :model-value="tenantId"
              :placeholder="t('windowQuota.label.tenant')"
              size="small"
              style="width: 200px"
              @change="onTenantChange"
            >
              <el-option
                v-for="opt in tenantOptions"
                :key="opt.code"
                :label="opt.name + ' (' + opt.code + ')'"
                :value="opt.code"
              />
            </el-select>
            <el-button
              type="primary"
              size="small"
              :disabled="!tenantId"
              @click="goConfigPage"
            >
              {{ t('windowQuota.button.config') }}
            </el-button>
            <el-button
              type="primary"
              size="small"
              @click="refresh"
              :loading="loading"
            >
              {{ t('windowQuota.button.reset') }}
            </el-button>
          </div>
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
         <span>{{ t('windowQuota.chart.dailyCredits') }}</span>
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

    .header-actions {
      display: flex;
      gap: 8px;
      align-items: center;
    }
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
