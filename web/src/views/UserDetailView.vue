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
import { isOrgAdmin, isSuperAdmin } from '../store'
import ScopePath from '../components/ScopePath.vue'
import ScopeReports from '../components/ScopeReports.vue'
import McpAccessPanel from '../components/McpAccessPanel.vue'
import { useSubjectTab } from '../components/useSubjectTab'
import SubjectModelPolicyPanel from '../components/SubjectModelPolicyPanel.vue'
import QuotaUsagePanel from '../components/QuotaUsagePanel.vue'

const { t } = useI18n()
const route = useRoute()
const router = useRouter()

const userId = computed(() => Number(route.params.userId))
const user = ref<UserListItem | null>(null)
const orgs = ref<Org[]>([])
const loading = ref(false)
const error = ref('')

const { activeTab: requestedTab, choose } = useSubjectTab(['overview','quota','policies','mcp','sessions','reconcile'], 'overview')
const subject = computed(() => ({ scope: 'user' as const, user_id: String(userId.value), tenant_id: user.value?.tenant_id }))
const superAdmin = computed(() => isSuperAdmin())
const canEdit = computed(() => {
  if (!user.value) return false
  if (superAdmin.value) return true
  const allowed = orgAdmin.value ? ['user'] : ['user', 'org_admin']
  return [user.value.role, ...(user.value.roles || [])].every(r => allowed.includes(r))
})
const activeTab = computed(() => !canEdit.value && ['quota', 'policies'].includes(requestedTab.value)
  ? 'overview' : requestedTab.value)
const orgAdmin = computed(() => isOrgAdmin())

// 编辑表单
const editDisplayName = ref('')
const editEmail = ref('')
const editOrgId = ref<number | null>(null)
const saving = ref(false)
const savedMsg = ref('')

function applyUser(u: UserListItem) {
  if (u.id !== userId.value) return
  user.value = u
  editDisplayName.value = u.display_name || ''
  editEmail.value = u.email || ''
  editOrgId.value = u.org?.id ?? null
}

async function loadOrgs(tenantId: string) {
  if (!tenantId || orgAdmin.value) return
  const id = userId.value
  try {
    const options = await getOrgs(tenantId)
    if (id === userId.value) orgs.value = options
  } catch (e) {
    if (id === userId.value) error.value = surfaceError(e, { key: 'orgs.list.loadFailed' })
  }
}

async function load() {
  const id = userId.value
  user.value = null
  orgs.value = []
  savedMsg.value = ''
  loading.value = true
  error.value = ''
  try {
    const u = await getUserDetail(id)
    if (id !== userId.value) return
    applyUser(u)
    await loadOrgs(u.tenant_id)
  } catch (e: unknown) {
    if (id === userId.value) error.value = surfaceError(e, { key: 'quotaUsage.loadFailed' })
  } finally {
    if (id === userId.value) loading.value = false
  }
}

async function save() {
  if (!user.value || saving.value || !canEdit.value) return
  const id = userId.value
  saving.value = true
  savedMsg.value = ''
  error.value = ''
  try {
    const body: { display_name?: string; email?: string; org_id?: number } = {
      display_name: editDisplayName.value,
      email: editEmail.value,
    }
    if (!orgAdmin.value && editOrgId.value != null && editOrgId.value > 0 && editOrgId.value !== user.value.org?.id) {
      body.org_id = editOrgId.value
    }
    const updated = await updateUser(user.value.id, body)
    if (id !== userId.value) return
    applyUser(updated)
    savedMsg.value = t('quotaUsage.user.saved')
  } catch (e: unknown) {
    if (id === userId.value) error.value = surfaceError(e, { key: 'quotaUsage.user.editFailed' })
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
    <ScopePath v-if="user" :tenant="user.tenant_id" :org="user.org" :user="user.username" :super-admin="superAdmin" :org-admin="orgAdmin" />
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

      <div class="tabs user-tabs">
        <button :class="{ active: activeTab === 'overview' }" :aria-pressed="activeTab === 'overview'" data-testid="user-tab-overview" @click="choose('overview')">{{ t('quotaUsage.user.accountTitle') }}</button>
        <button v-if="canEdit" :class="{ active: activeTab === 'quota' }" :aria-pressed="activeTab === 'quota'" data-testid="user-tab-quota" @click="choose('quota')">{{ t('quotaUsage.title') }}</button>
        <button v-if="canEdit" :class="{ active: activeTab === 'policies' }" :aria-pressed="activeTab === 'policies'" data-testid="user-tab-policies" @click="choose('policies')">{{ t('quotaUsage.tabs.policies') }}</button>
        <button :class="{ active: activeTab === 'mcp' }" :aria-pressed="activeTab === 'mcp'" data-testid="user-tab-mcp" @click="choose('mcp')">{{ t('scope.mcpAccess') }}</button>
        <button :class="{ active: activeTab === 'sessions' }" :aria-pressed="activeTab === 'sessions'" data-testid="user-tab-sessions" @click="choose('sessions')">{{ t('scope.sessions') }}</button>
        <button :class="{ active: activeTab === 'reconcile' }" :aria-pressed="activeTab === 'reconcile'" data-testid="user-tab-reconcile" @click="choose('reconcile')">{{ t('scope.reconcile') }}</button>
      </div>
      <section v-if="activeTab === 'overview'" class="info-card" data-testid="user-account-section">
        <h3>{{ t('quotaUsage.user.accountTitle') }}</h3>
        <form class="edit-form" @submit.prevent="save">
          <label>
            {{ t('quotaUsage.user.displayName') }}
            <input v-model="editDisplayName" :disabled="!canEdit" type="text" data-testid="user-edit-display-name" />
          </label>
          <label>
            {{ t('quotaUsage.user.email') }}
            <input v-model="editEmail" :disabled="!canEdit" type="email" data-testid="user-edit-email" />
          </label>
          <label v-if="!orgAdmin && canEdit">
            {{ t('quotaUsage.user.org') }}
            <select v-model="editOrgId" data-testid="user-edit-org">
              <option :value="null" disabled>— {{ t('quotaUsage.user.noOrg') }} —</option>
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
          <button v-if="canEdit" data-testid="user-save-account" type="submit" class="btn btn-primary btn-sm" :disabled="saving">
            {{ saving ? t('quotaUsage.saving') : t('common.save') }}
          </button>
          <span v-if="savedMsg" class="ok-msg">{{ savedMsg }}</span>
        </form>
      </section>

      <!-- 统一额度与用量 -->
      <ScopeReports v-if="activeTab === 'sessions' || activeTab === 'reconcile'" :subject="subject" :section="activeTab" />
      <McpAccessPanel v-if="activeTab === 'mcp'" :subject="subject" />
      <SubjectModelPolicyPanel v-if="activeTab === 'policies'" :key="user.id" scope="user" :subject-id="user.id"
        :read-only="orgAdmin || !canEdit" :label="user.username" />
      <QuotaUsagePanel v-if="activeTab === 'quota'"
        scope="user"
        :subject-key="String(user.id)"
        :subject-name="user.username"
        :tenant-id="user.tenant_id"
        :user-id="user.id"
        :can-manage="canEdit"
      />
    </template>
  </div>
</template>

<style scoped>
.user-detail-page { padding: 20px; }
.user-tabs { display: flex; gap: 6px; flex-wrap: wrap; margin: 16px 0; border-bottom: 1px solid var(--border); }
.user-tabs button { background: transparent; border: 0; padding: 10px 12px; cursor: pointer; color: var(--muted); font-size: 14px; border-bottom: 2px solid transparent; }
.user-tabs .active { font-weight: 600; color: var(--accent); border-bottom-color: var(--accent); }
.page-header-row { margin-bottom: 12px; }
.detail-header { display: flex; align-items: center; justify-content: space-between; gap: 12px; margin-bottom: 12px; flex-wrap: wrap; }
.detail-header h2 { display: flex; flex-wrap: wrap; overflow-wrap: anywhere; align-items: center; gap: 8px; margin: 0; }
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
.edit-form label, .edit-form input { max-width: 100%; min-width: 0; }
.edit-form select { width: auto; align-self: flex-start; min-width: 0; max-width: min(21rem, 100%); text-overflow: ellipsis; }
</style>
