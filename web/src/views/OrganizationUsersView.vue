<script setup lang="ts">
import { ref, computed, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'
import { ElButton, ElTable, ElTableColumn, ElEmpty, ElLoading, ElLoadingDirective } from 'element-plus'
import { surfaceError } from '../i18n/errorSurface'
import { getUserQuotasByOrg, type UserQuotaInfo } from '../api/windowQuota'
import { getUsageStats, type UsageStats } from '../api/usageStats'
import UsageStatsCard from '../components/UsageStatsCard.vue'

const { t } = useI18n()
const route = useRoute()

const orgId = computed(() => Number(route.params.orgId))
// 组织用户配额页由 TenantDetailView 以 `/orgs/{id}/users?org=组织名` 进入，
// 路由本身没有 `:orgName` 参数（旧实现只读 params.orgName ⇒ 标题恒为
// 硬编码的 "Organization"）。优先读 query.org，其次兼容 params，最后回落 i18n。
const orgName = computed(() => {
  const queryOrg = route.query.org
  if (typeof queryOrg === 'string' && queryOrg.trim()) return queryOrg.trim()
  const paramOrg = route.params.orgName
  if (typeof paramOrg === 'string' && paramOrg.trim()) return paramOrg.trim()
  return t('common.terms.org')
})

const users = ref<UserQuotaInfo[]>([])
const usageStats = ref<UsageStats>()
const usageStatsLoading = ref(false)
const loading = ref(false)
const error = ref('')

// Sort users by username alphabetically
const sortedUsers = computed(() => {
  return [...users.value].sort((a, b) => {
    const usernameA = (a.username || '').toLowerCase()
    const usernameB = (b.username || '').toLowerCase()
    return usernameA.localeCompare(usernameB)
  })
})

onMounted(async () => {
  await loadUsers()
  await loadUsageStatsData()
})

async function loadUsers() {
  loading.value = true
  error.value = ''
  try {
    users.value = await getUserQuotasByOrg(orgId.value)
  } catch (err) {
    error.value = surfaceError(err)
  } finally {
    loading.value = false
  }
}

// 2026-12-06 加载用量统计
async function loadUsageStatsData() {
  usageStatsLoading.value = true
  try {
    usageStats.value = await getUsageStats({ scope: 'org', orgId: String(orgId.value) })
  } catch (err) {
    console.warn('Failed to load usage stats:', err)
  } finally {
    usageStatsLoading.value = false
  }
}

// 格式化配额显示
function formatQuota(value: number | undefined): string {
  if (value === undefined || value === null) {
    return t('common.unlimited')
  }
  return value.toLocaleString()
}

// 格式化使用率
// ★ 口径（2026-12-06 契约对拍轮 D6 实测订正）：后端 utilization 已经是
//   **0–100 的百分比**（admin/billing_three_tier.go#utilizationPtr 算的是
//   balance/limit*100）。原实现再乘一次 100 ⇒ 界面显示 10000.0% 这类废数。
//   与 TenantDetailView 的两处同款缺陷一并订正（后端口径为准）。
function formatUtilization(value: number | undefined): string {
  if (value === undefined || value === null) {
    return '-'
  }
  return `${value.toFixed(1)}%`
}

// 获取使用率样式
// ★ 阈值同步到 0–100 口径：原阈值 0.5 / 0.8 是按 0–1 写的，
//   配 0–100 的数据 ⇒ 恒落第一档（绿）⇒ 超限也显示绿色。
function getUtilizationStyle(utilization: number | undefined): Record<string, string> {
  if (utilization === undefined || utilization === null) return { color: 'var(--muted)' }
  if (utilization < 50) return { color: 'var(--success-dark)' }
  if (utilization < 80) return { color: 'var(--warning-dark)' }
  return { color: 'var(--danger)' }
}
</script>

<template>
  <div class="org-users-view">
    <div class="header">
      <h2>{{ orgName }} {{ t('common.users') }}</h2>
      <p class="subtitle">{{ t('windowQuota.orgUsersSubtitle') }}</p>
    </div>

    <UsageStatsCard :stats="usageStats" :loading="usageStatsLoading" />

    <div v-if="error" class="error-box">
      {{ error }}
    </div>

    <div v-if="loading" v-loading="true" class="loading-container">
      <p>{{ t('common.loading') }}</p>
    </div>

    <div v-else-if="users.length === 0" class="empty-container">
      <ElEmpty :description="t('common.noData')" />
    </div>

    <div v-else class="table-container">
      <ElTable :data="sortedUsers" stripe>
        <ElTableColumn prop="username" :label="t('common.username')" width="200" />
        
        <ElTableColumn :label="t('windowQuota.balance')" width="150">
   <template #default="{ row }">
     <span>{{ formatQuota(row.balance_credits) }}</span>
          </template>
        </ElTableColumn>

        <ElTableColumn :label="t('windowQuota.limit')" width="150">
   <template #default="{ row }">
            <span>{{ formatQuota(row.limit_credits) }}</span>
          </template>
        </ElTableColumn>

        <ElTableColumn :label="t('windowQuota.utilization')" width="150" align="right">
   <template #default="{ row }">
            <span :style="getUtilizationStyle(row.utilization)">
       {{ formatUtilization(row.utilization) }}
     </span>
   </template>
        </ElTableColumn>

        <ElTableColumn :label="t('common.actions')" width="120" align="center">
   <template #default="{ row }">
     <ElButton link type="primary" size="small">
       {{ t('common.view') }}
     </ElButton>
          </template>
        </ElTableColumn>
      </ElTable>
    </div>
  </div>
</template>

<style scoped lang="scss">
.org-users-view {
  padding: 20px;

  .header {
    margin-bottom: 24px;

    h2 {
      margin: 0 0 8px 0;
      font-size: 20px;
      font-weight: 600;
    }

    .subtitle {
      margin: 0;
      color: var(--muted);
      font-size: 14px;
    }
  }

  .error-box {
    padding: 12px;
    margin-bottom: 16px;
    background-color: var(--danger-soft);
    border: 1px solid var(--danger-bd);
    border-radius: 4px;
    color: var(--danger);
  }

  .loading-container,
  .empty-container {
    display: flex;
    justify-content: center;
    align-items: center;
    min-height: 300px;
  }

  /* Element Plus 默认空态文字 #909399 在浅色页面底上只有 2.84:1，
     改用主题次级文字令牌（浅色 5.01:1 / 深色 6.52:1）。 */
  .empty-container :deep(.el-empty__description p) {
    color: var(--muted);
  }

  .table-container {
    background: var(--card);
    border: 1px solid var(--border);
    border-radius: 4px;
    box-shadow: var(--kx-shadow-xs);

    // Element Plus 默认链接按钮用 --el-color-primary（亮色 #409eff ⇒ 2.78:1），
    // 统一回落到应用语义主色（亮色 6.68:1 / 深色 5.1:1）。
    :deep(.el-button.el-button--primary.is-link) {
      --el-button-text-color: var(--accent);
      --el-button-hover-link-text-color: var(--accent-h);
      --el-button-active-color: var(--accent-h);
    }
  }
}
</style>
