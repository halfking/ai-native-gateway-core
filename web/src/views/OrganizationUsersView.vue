<script setup lang="ts">
import { ref, computed, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'
import { ElButton, ElTable, ElTableColumn, ElEmpty, ElLoading, ElLoadingDirective } from 'element-plus'
import { surfaceError } from '../i18n/errorSurface'
import { getUserQuotasByOrg, type UserQuotaInfo } from '../api/windowQuota'

const { t } = useI18n()
const route = useRoute()

const orgId = computed(() => Number(route.params.orgId))
const orgName = computed(() => String(route.params.orgName || 'Organization'))

const users = ref<UserQuotaInfo[]>([])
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

// 格式化配额显示
function formatQuota(value: number | undefined): string {
  if (value === undefined || value === null) {
    return t('common.unlimited')
  }
  return value.toLocaleString()
}

// 格式化使用率
function formatUtilization(value: number | undefined): string {
  if (value === undefined || value === null) {
    return '-'
  }
  return `${(value * 100).toFixed(1)}%`
}

// 获取使用率样式
function getUtilizationStyle(utilization: number | undefined): Record<string, string> {
  if (!utilization || utilization < 0.5) return { color: '#67C23A' }
  if (utilization < 0.8) return { color: '#E6A23C' }
  return { color: '#F56C6C' }
}
</script>

<template>
  <div class="org-users-view">
    <div class="header">
      <h2>{{ orgName }} {{ t('common.users') }}</h2>
      <p class="subtitle">{{ t('windowQuota.orgUsersSubtitle') }}</p>
    </div>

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
      color: #909399;
      font-size: 14px;
    }
  }

  .error-box {
    padding: 12px;
    margin-bottom: 16px;
    background-color: #fef0f0;
    border: 1px solid #fde2e2;
    border-radius: 4px;
    color: #f56c6c;
  }

  .loading-container,
  .empty-container {
    display: flex;
    justify-content: center;
    align-items: center;
    min-height: 300px;
  }

  .table-container {
    background: white;
    border-radius: 4px;
    box-shadow: 0 2px 4px rgba(0, 0, 0, 0.1);
  }
}
</style>
