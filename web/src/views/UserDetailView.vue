<script setup lang="ts">
// 用户详情页（2026-12-23 三级额度与用量轮）：
//   ① 账号信息（可改显示名/邮箱/所属组织，org_admin 不能改组织）；
//   ② 统一「额度与用量」面板（一次性钱包 + 周期性额度 + 用量查询）。
// 路由：/users/:userId（requiresOrgManage：super_admin / tenant_admin / org_admin）。
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import { getUserDetail, getOrgs, updateUser } from '../api'
import type { Org, UserListItem } from '../api'
import { surfaceError } from '../i18n/errorSurface'
import { isOrgAdmin } from '../store'
import QuotaUsagePanel from '../components/QuotaUsagePanel.vue'

const { t } = useI18n()
const route = useRoute()
const router = useRouter()

const userId = computed(() => Number(route.params.userId))
const user = ref<UserListItem | null>(null)
const orgs = ref<Org[]>([])
const loading = ref(false)
const error = ref('')

const orgAdmin = computed(() => isOrgAdmin())

// 编辑表单
const editDisplayName = ref('')
const editEmail = ref('')
const editOrgId = ref<number | null>(null)
const saving = ref(false)
const savedMsg = ref('')

function applyUser(u: UserListItem) {
  user.value = u
  editDisplayName.value = u.display_name || ''
  editEmail.value = u.email || ''
  editOrgId.value = u.org?.id ?? null
}

async function loadOrgs(tenantId: string) {
  if (!tenantId) return
  try {
    orgs.value = await getOrgs(tenantId)
  } catch {
    orgs.value = []
  }
}

async function load() {
  loading.value = true
  error.value = ''
  try {
    const u = await getUserDetail(userId.value)
    applyUser(u)
    await loadOrgs(u.tenant_id)
  } catch (e: unknown) {
    error.value = surfaceError(e, { key: 'quotaUsage.loadFailed' })
  } finally {
    loading.value = false
  }
}

async function save() {
  if (!user.value || saving.value) return
  saving.value = true
  savedMsg.value = ''
  error.value = ''
  try {
    const body: { display_name?: string; email?: string; org_id?: number } = {
      display_name: editDisplayName.value,
      email: editEmail.value,
    }
    if (!orgAdmin.value && editOrgId.value != null && editOrgId.value > 0) {
      body.org_id = editOrgId.value
    }
    const updated = await updateUser(user.value.id, body)
    applyUser(updated)
    savedMsg.value = t('quotaUsage.user.saved')
  } catch (e: unknown) {
    error.value = surfaceError(e, { key: 'quotaUsage.user.editFailed' })
  } finally {
    saving.value = false
  }
}

function roleLabel(r: string): string {
  switch (r) {
    case 'super_admin': return t('quotaUsage.role.super_admin')
    case 'tenant_admin': return t('quotaUsage.role.tenant_admin')
    case 'org_admin': return t('quotaUsage.role.org_admin')
    case 'user': return t('quotaUsage.role.user')
    default: return r
  }
}

onMounted(load)

// ★ 2026-12-24 12h 修订审计 FIX-8（★ P1：同路由换参不重挂 ⇒ 停留在上一个主体 ★）：
//   桌面端 App.vue 的 <component :is> 不设 key（key=undefined）⇒ vue-router 复用
//   同一组件实例 ⇒ 只改 params（/users/2 → /users/1，含浏览器前进/后退）时
//   onMounted 不再触发 ⇒ 页面仍渲染**上一个**用户的账号信息与「额度与用量」。
//   ⇒ 监听路由参数变化并重新拉数（compact 端因 key=route.path 本就重挂，
//     这里多拉一次也无副作用：同参数不会触发 watch）。
watch(() => route.params.userId, () => {
  void load()
})
</script>

<template>
  <div class="user-detail-page">
    <div class="page-header-row">
      <button class="btn btn-ghost btn-sm" data-testid="user-detail-back" @click="router.push('/users')">
        ← {{ t('quotaUsage.user.back') }}
      </button>
    </div>

    <div v-if="error" class="alert alert-danger">{{ error }}</div>
    <div v-if="loading" class="loading">{{ t('common.loading') }}</div>

    <template v-if="user">
      <div class="detail-header">
        <h2>
          {{ user.username }}
          <span class="badge" :class="user.role === 'super_admin' ? 'badge-purple' : 'badge-blue'">{{ roleLabel(user.role) }}</span>
          <span class="badge" :class="user.enabled ? 'badge-green' : 'badge-red'">
            {{ user.enabled ? $t('common.status.enabled') : $t('common.status.disabled') }}
          </span>
        </h2>
        <span class="meta">
          <code>{{ user.tenant_id }}</code>
          <span v-if="user.org">· {{ user.org.name }}</span>
        </span>
      </div>

      <!-- 账号信息 -->
      <section class="info-card" data-testid="user-account-section">
        <h3>{{ t('quotaUsage.user.accountTitle') }}</h3>
        <form class="edit-form" @submit.prevent="save">
          <label>
            {{ t('quotaUsage.user.displayName') }}
            <input v-model="editDisplayName" type="text" data-testid="user-edit-display-name" />
          </label>
          <label>
            {{ t('quotaUsage.user.email') }}
            <input v-model="editEmail" type="email" data-testid="user-edit-email" />
          </label>
          <label v-if="!orgAdmin">
            {{ t('quotaUsage.user.org') }}
            <select v-model="editOrgId" data-testid="user-edit-org">
              <option :value="null">— {{ t('quotaUsage.user.noOrg') }} —</option>
              <option v-for="o in orgs" :key="o.id" :value="o.id">{{ o.name }} ({{ o.code }})</option>
            </select>
          </label>
          <label v-else>
            {{ t('quotaUsage.user.org') }}
            <span class="readonly-val">{{ user.org ? `${user.org.name} (${user.org.code})` : '—' }}</span>
          </label>
          <label class="readonly-field">
            {{ t('quotaUsage.user.status') }}
            <span class="readonly-val">{{ user.enabled ? $t('common.status.enabled') : $t('common.status.disabled') }}</span>
          </label>
          <button type="submit" class="btn btn-primary btn-sm" :disabled="saving">
            {{ saving ? t('quotaUsage.saving') : t('common.save') }}
          </button>
          <span v-if="savedMsg" class="ok-msg">{{ savedMsg }}</span>
        </form>
      </section>

      <!-- 统一额度与用量 -->
      <QuotaUsagePanel
        scope="user"
        :subject-key="String(user.id)"
        :tenant-id="user.tenant_id"
        :user-id="user.id"
        :can-manage="true"
      />
    </template>
  </div>
</template>

<style scoped>
.user-detail-page { padding: 20px; }
.page-header-row { margin-bottom: 12px; }
.detail-header { display: flex; align-items: center; justify-content: space-between; gap: 12px; margin-bottom: 12px; flex-wrap: wrap; }
.detail-header h2 { display: flex; align-items: center; gap: 8px; margin: 0; }
.meta { color: var(--muted); font-size: 13px; }
.info-card { border: 1px solid var(--border); border-radius: 8px; padding: 16px; margin-bottom: 16px; }
.info-card h3 { margin: 0 0 10px; font-size: 15px; }
.edit-form { display: flex; flex-wrap: wrap; gap: 12px; align-items: end; }
.edit-form label { display: flex; flex-direction: column; gap: 4px; font-size: 12px; color: var(--muted); }
.edit-form input, .edit-form select {
  padding: 6px 8px; border: 1px solid var(--border); border-radius: 6px;
  font-size: 13px; background: var(--bg); color: var(--text); min-width: 180px;
}
.readonly-val { font-size: 13px; color: var(--text); padding: 6px 0; }
.ok-msg { font-size: 12px; color: var(--success); }
.badge { padding: 2px 8px; border-radius: 4px; font-size: 11px; }
.badge-purple { background: color-mix(in srgb, var(--accent) 15%, transparent); color: var(--accent-h); }
.badge-blue { background: var(--info-bg); color: var(--accent); }
.badge-red { background: var(--danger-bg); color: var(--danger); }
.badge-green { background: var(--success-bg); color: var(--success); }
.loading { text-align: center; padding: 40px; color: var(--muted); }
.alert-danger { background: var(--danger-bg); color: var(--danger); padding: 8px 12px; border-radius: 6px; margin-bottom: 12px; font-size: 13px; }
</style>
