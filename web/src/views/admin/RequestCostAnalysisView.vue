<script setup lang="ts">
import { ref, onMounted } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ElCard, ElTable, ElTableColumn, ElAlert, ElButton } from 'element-plus'
import { getRequestCostAnalysis, type RequestCostAnalysisResponse, type TopCostRequest } from '../../api/admin'
import { surfaceError } from '../../i18n/errorSurface'
import { formatNumberLocale } from '../../utils/format'

const route = useRoute()
const router = useRouter()

// 状态
const loading = ref(false)
const error = ref('')
const data = ref<RequestCostAnalysisResponse | null>(null)

// 从路由参数获取时间范围（YYYY-MM-DD，系统时区日历日；对账报表跳转时带入）
const startDate = ref(typeof route.query.start === 'string' ? route.query.start : '')
const endDate = ref(typeof route.query.end === 'string' ? route.query.end : '')
// tenant_id 在库里是 text：原样透传，不做数值转换。
const tenantId = ref(typeof route.query.tenant_id === 'string' ? route.query.tenant_id : undefined)

// 加载数据
const loadData = async () => {
  if (!startDate.value || !endDate.value) {
    error.value = '缺少时间范围参数'
    return
  }

  loading.value = true
  error.value = ''

  try {
    data.value = await getRequestCostAnalysis({
      start: startDate.value,
      end: endDate.value,
      tenant_id: tenantId.value,
    })
  } catch (e) {
    console.error('Request cost analysis fetch error:', e)
    // 语言包里没有 requestCostAnalysis.* 键 ⇒ 走状态层兜底（不引用不存在的键）。
    error.value = surfaceError(e)
  } finally {
    loading.value = false
  }
}

// 格式化金额
const formatCurrency = (value: number) => {
  return `$${value.toFixed(4)}`
}

// 格式化日期时间
const formatDateTime = (timestamp: string) => {
  return new Date(timestamp).toLocaleString('zh-CN', {
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
  })
}

// 跳转到请求详情
const goToRequestDetail = (row: TopCostRequest) => {
  router.push(`/admin/request/${row.request_id}`)
}

onMounted(() => {
  loadData()
})
</script>

<template>
  <div class="request-cost-analysis-view">
    <div class="page-header">
      <h2>请求成本分析</h2>
      <div class="time-range">
        <span class="label">时间范围：</span>
        <span class="value">{{ startDate }} - {{ endDate }}</span>
      </div>
    </div>

    <el-alert
      v-if="error"
      :title="error"
      type="error"
      show-icon
      :closable="false"
      class="error-alert"
    />

    <!-- 成本统计卡片 -->
    <div v-if="data" class="stats-cards">
      <el-card class="stat-card">
        <div class="stat-content">
          <div class="stat-label">平均成本（Mean）</div>
          <div class="stat-value">{{ formatCurrency(data.cost_stats.mean) }}</div>
        </div>
      </el-card>

      <el-card class="stat-card">
        <div class="stat-content">
          <div class="stat-label">P95 成本</div>
          <div class="stat-value">{{ formatCurrency(data.cost_stats.p95) }}</div>
        </div>
      </el-card>

      <el-card class="stat-card">
        <div class="stat-content">
          <div class="stat-label">P5 成本</div>
          <div class="stat-value">{{ formatCurrency(data.cost_stats.p5) }}</div>
        </div>
      </el-card>
    </div>

    <!-- 高成本请求表格 -->
    <el-card v-if="data" class="table-card">
      <template #header>
        <div class="card-header">
          <span class="card-title">高成本请求 TOP 50</span>
          <span class="card-subtitle">（点击行查看详情）</span>
        </div>
      </template>

      <el-table
        :data="data.top_requests"
        :loading="loading"
        stripe
        style="width: 100%"
        @row-click="goToRequestDetail"
        class="clickable-table"
      >
        <el-table-column prop="request_id" label="请求 ID" width="280" fixed>
          <template #default="{ row }">
            <span class="request-id">{{ row.request_id }}</span>
          </template>
        </el-table-column>

        <el-table-column prop="cost_usd" label="成本（USD）" width="120" sortable>
          <template #default="{ row }">
            <span class="cost-value">{{ formatCurrency(row.cost_usd) }}</span>
          </template>
        </el-table-column>

        <el-table-column prop="model" label="模型" width="200" />

        <el-table-column prop="input_tokens" label="输入 Token" width="120" align="right">
          <template #default="{ row }">
            {{ formatNumberLocale(row.input_tokens) }}
          </template>
        </el-table-column>

        <el-table-column prop="output_tokens" label="输出 Token" width="120" align="right">
          <template #default="{ row }">
            {{ formatNumberLocale(row.output_tokens) }}
          </template>
        </el-table-column>

        <el-table-column prop="latency_ms" label="延迟（ms）" width="120" align="right">
          <template #default="{ row }">
            {{ formatNumberLocale(row.latency_ms) }}
          </template>
        </el-table-column>

        <el-table-column prop="success" label="状态" width="100" align="center">
          <template #default="{ row }">
            <span :class="['status-badge', row.success ? 'status-success' : 'status-error']">
              {{ row.success ? '成功' : '失败' }}
            </span>
          </template>
        </el-table-column>

        <el-table-column prop="timestamp" label="时间" width="180">
          <template #default="{ row }">
            {{ formatDateTime(row.timestamp) }}
          </template>
        </el-table-column>

        <el-table-column prop="tenant_id" label="租户 ID" width="140" />

        <el-table-column prop="user" label="用户" width="160">
          <template #default="{ row }">
            {{ row.user || '—' }}
          </template>
        </el-table-column>
      </el-table>
    </el-card>
  </div>
</template>

<style scoped>
/* 契约 A（全屏）：页面根容器不得收窄/居中 —— 管理台其它统计页同款 */
.request-cost-analysis-view {
  padding: 20px;
}

.page-header {
  margin-bottom: 24px;
}

.page-header h2 {
  margin: 0 0 8px 0;
  font-size: 24px;
  font-weight: 600;
}

.time-range {
  font-size: 14px;
  color: var(--el-text-color-secondary);
}

.time-range .label {
  font-weight: 500;
}

.time-range .value {
  color: var(--el-text-color-primary);
}

.error-alert {
  margin-bottom: 20px;
}

.stats-cards {
  display: grid;
  grid-template-columns: repeat(3, 1fr);
  gap: 20px;
  margin-bottom: 24px;
}

.stat-card {
  border-radius: 8px;
}

.stat-content {
  text-align: center;
  padding: 12px 0;
}

.stat-label {
  font-size: 14px;
  color: var(--el-text-color-secondary);
  margin-bottom: 8px;
}

.stat-value {
  font-size: 28px;
  font-weight: 600;
  color: var(--el-color-primary);
}

.table-card {
  border-radius: 8px;
}

.card-header {
  display: flex;
  align-items: baseline;
  gap: 8px;
}

.card-title {
  font-size: 16px;
  font-weight: 600;
}

.card-subtitle {
  font-size: 12px;
  color: var(--el-text-color-secondary);
}

.clickable-table :deep(.el-table__row) {
  cursor: pointer;
  transition: background-color 0.2s;
}

.clickable-table :deep(.el-table__row:hover) {
  background-color: var(--el-fill-color-light);
}

.request-id {
  font-family: 'Monaco', 'Menlo', 'Ubuntu Mono', monospace;
  font-size: 12px;
}

.cost-value {
  font-weight: 600;
  color: var(--el-color-danger);
}

.status-badge {
  padding: 2px 8px;
  border-radius: 4px;
  font-size: 12px;
  font-weight: 500;
}

.status-success {
  background-color: var(--el-color-success-light-9);
  color: var(--el-color-success);
}

.status-error {
  background-color: var(--el-color-danger-light-9);
  color: var(--el-color-danger);
}
</style>
