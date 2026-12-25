<script setup lang="ts">
// 组织详情页（2026-12-23 权限层级 + 三级额度与用量轮）：
// 四个 tab：概览（编辑/启停/删除组织）· 成员（添加/移出/设为组织管理员）
// · 额度与用量（统一 QuotaUsagePanel：一次性钱包 + 周期性额度 + 用量查询）
// · 模型策略（SubjectModelPolicyPanel）。
// 权限：组织操作仅租户管理员（+ super_admin）可写；org_admin 只读本组织。
import { useI18n } from 'vue-i18n'
import { surfaceError } from '../i18n/errorSurface'
import { computed, ref, onBeforeUnmount, onMounted, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import {
  addOrgMember, deleteOrg, getOrg, getUsers, removeOrgMember, updateOrg,
  updateOrgMember,
} from '../api'
import type { Org, OrgMember, UserListItem, WalletInfo } from '../api'
import SubjectModelPolicyPanel from '../components/SubjectModelPolicyPanel.vue'
import ScopePath from '../components/ScopePath.vue'
import ScopeReports from '../components/ScopeReports.vue'
import McpAccessPanel from '../components/McpAccessPanel.vue'
import { useSubjectTab } from '../components/useSubjectTab'
import { exportScopeReport } from '../api/scopeReports'
import { makeDateRangePresets } from '../components/ui/kxDatePresets'
import QuotaUsagePanel from '../components/QuotaUsagePanel.vue'
import { confirmDialog } from '../composables/useConfirmDialog'
import { isOrgAdmin, isSuperAdmin, isTenantAdmin } from '../store'

const { t, locale } = useI18n()
const route = useRoute()
const router = useRouter()

const org = ref<Org | null>(null)
const members = ref<OrgMember[]>([])
const loading = ref(false)
const error = ref('')

const orgId = computed(() => Number(route.params.orgId))

// 权限：组织操作仅租户管理员 + super_admin；org_admin 只读本组织。
const superAdmin = computed(() => isSuperAdmin())
const tenantAdmin = computed(() => isTenantAdmin())
const orgAdminRole = computed(() => isOrgAdmin())
const canManageOrg = computed(() => superAdmin.value || tenantAdmin.value)
const isReadOnlyViewer = computed(() => orgAdminRole.value && !canManageOrg.value)

const { activeTab, choose } = useSubjectTab(['overview','members','quota','policies','mcp','sessions','reconcile'], 'overview')
const subject = computed(() => ({ scope: 'org' as const, org_id: String(orgId.value), tenant_id: org.value?.tenant_id }))
async function exportMembers() {
  memberError.value = ''
  try {
    await exportScopeReport({ ...subject.value, table: 'members', ...makeDateRangePresets('date', ['today'])[0]!.resolve() }, locale.value)
  } catch (e) {
    memberError.value = surfaceError(e, { key: 'scope.exportError' })
  }
}

// 概览编辑表单
const editName = ref('')
const editDescription = ref('')
const savingOrg = ref(false)
const orgMsg = ref('')
const orgSavingKey = ref<'toggle' | 'delete' | null>(null)

// 成员管理
const candidateUsers = ref<UserListItem[]>([])
const selectedUserId = ref<number | null>(null)
const memberBusy = ref(false)
const memberMsg = ref('')
const memberError = ref('')

const memberIds = computed(() => new Set(members.value.map((m) => m.id)))
function managedMember(user: Pick<OrgMember, 'role' | 'roles'>) {
  return ![user.role, ...(user.roles ?? [])].some(role => role === 'super_admin' || role === 'tenant_admin')
}

function applyOrgWallet(wallet: WalletInfo) {
  if (org.value) org.value.wallet = wallet
  for (const member of members.value) member.org_wallet = wallet
}

const candidates = computed(() => {
  const tenant = org.value?.tenant_id
  return candidateUsers.value
    .filter((u) => org.value?.enabled && managedMember(u) && (!tenant || u.tenant_id === tenant) && !memberIds.value.has(u.id))
    .sort((a, b) => a.username.localeCompare(b.username))
})

function applyOrg(data: { org: Org; members?: OrgMember[] }) {
  if (data.org.id !== orgId.value) return
  org.value = data.org
  members.value = data.members || []
  editName.value = data.org.name || ''
  editDescription.value = data.org.description || ''
}

async function load() {
  const id = orgId.value
  org.value = null
  members.value = []
  candidateUsers.value = []
  selectedUserId.value = null
  orgMsg.value = memberMsg.value = memberError.value = ''
  loading.value = true
  error.value = ''
  try {
    const data = await getOrg(id)
    if (orgId.value !== id) return
    applyOrg(data)
    if (canManageOrg.value) await loadCandidates()
  } catch (e: unknown) {
    if (id === orgId.value) error.value = surfaceError(e, { key: 'orgs.detail.loadFailed' })
  } finally {
    if (id === orgId.value) loading.value = false
  }
}

async function loadCandidates() {
  try {
    candidateUsers.value = await getUsers()
  } catch {
    candidateUsers.value = []
  }
}

async function reloadOrg() {
  const data = await getOrg(orgId.value)
  applyOrg(data)
}

async function saveOrgInfo() {
  if (!org.value || savingOrg.value || !canManageOrg.value) return
  savingOrg.value = true
  orgMsg.value = ''
  error.value = ''
  try {
    const r = await updateOrg(org.value.id, {
      name: editName.value.trim(),
      description: editDescription.value.trim(),
    })
    applyOrg(r)
    orgMsg.value = t('quotaUsage.org.saved')
  } catch (e: unknown) {
    error.value = surfaceError(e, { key: 'quotaUsage.org.saveFailed' })
  } finally {
    savingOrg.value = false
  }
}

async function toggleEnabled() {
  if (!org.value || !canManageOrg.value || orgSavingKey.value) return
  orgSavingKey.value = 'toggle'
  try {
    const r = await updateOrg(org.value.id, { enabled: !org.value.enabled })
    applyOrg(r)
  } catch (e: unknown) {
    error.value = surfaceError(e, { key: 'orgs.detail.updateFailed' })
  } finally {
    orgSavingKey.value = null
  }
}

let active = true
onBeforeUnmount(() => { active = false })
function stillManaging(id: number) {
  return active && orgId.value === id && org.value?.id === id && canManageOrg.value
}
async function removeOrg() {
  if (!org.value || !canManageOrg.value || orgSavingKey.value) return
  const id = org.value.id
  if (!await confirmDialog(t('orgs.detail.deleteConfirm')) || !stillManaging(id)) return
  orgSavingKey.value = 'delete'
  try {
    await deleteOrg(id)
    if (stillManaging(id)) void router.push('/orgs')
  } catch (e: unknown) {
    error.value = surfaceError(e, { key: 'orgs.detail.deleteFailed' })
  } finally {
    orgSavingKey.value = null
  }
}

async function addMember() {
  if (!org.value || !canManageOrg.value || memberBusy.value) return
  const uid = selectedUserId.value
  if (!uid) return
  memberBusy.value = true
  memberMsg.value = ''
  memberError.value = ''
  try {
    await addOrgMember(org.value.id, { user_id: uid })
    selectedUserId.value = null
    memberMsg.value = t('quotaUsage.member.added')
    await reloadOrg()
  } catch (e: unknown) {
    memberError.value = surfaceError(e, { key: 'quotaUsage.member.addFailed' })
  } finally {
    memberBusy.value = false
  }
}

async function setMemberRole(m: OrgMember, role: 'org_admin' | 'user') {
  if (!org.value || !canManageOrg.value || memberBusy.value) return
  memberBusy.value = true
  memberMsg.value = ''
  memberError.value = ''
  try {
    await updateOrgMember(org.value.id, m.id, role)
    memberMsg.value = t('quotaUsage.member.roleChanged')
    await reloadOrg()
  } catch (e: unknown) {
    memberError.value = surfaceError(e, { key: 'quotaUsage.member.roleFailed' })
  } finally {
    memberBusy.value = false
  }
}

async function removeMember(m: OrgMember) {
  if (!org.value || !canManageOrg.value || memberBusy.value) return
  const id = org.value.id
  if (!await confirmDialog(t('quotaUsage.member.removeConfirm', { name: m.username })) || !stillManaging(id)) return
  memberBusy.value = true
  memberMsg.value = ''
  memberError.value = ''
  try {
    await removeOrgMember(id, m.id)
    memberMsg.value = t('quotaUsage.member.removed')
    await reloadOrg()
  } catch (e: unknown) {
    memberError.value = surfaceError(e, { key: 'quotaUsage.member.removeFailed' })
  } finally {
    memberBusy.value = false
  }
}

function memberRoleLabel(role: string): string {
  if (role === 'org_admin') return t('quotaUsage.member.roleOrgAdmin')
  if (role === 'user') return t('quotaUsage.member.roleUser')
  return role
}

function fmtWallet(w?: WalletInfo | null) {
  if (!w) return '∞'
  const bal = w.balance_credits == null ? 0 : w.balance_credits
  const limit = w.credit_limit_credits == null ? '∞' : w.credit_limit_credits.toLocaleString()
  return `${bal.toLocaleString()} / ${limit}`
}

function walletClass(w?: WalletInfo | null) {
  if (!w || w.balance_credits == null) return ''
  return w.balance_credits < 0 ? 'wallet-negative' : ''
}

function goUser(u: OrgMember) {
  router.push(`/users/${u.id}`)
}

const sortedMembers = computed(() =>
  [...members.value].sort((a, b) => {
    if (a.role !== b.role) return a.role === 'org_admin' ? -1 : 1
    return a.id - b.id
  }),
)

onMounted(load)

// ★ 2026-12-24 12h 修订审计 FIX-8（★ P1：同路由换参不重挂 ⇒ 停留在上一个主体 ★）：
//   桌面端 App.vue 的 <component :is> 不设 key（key=undefined）⇒ vue-router 复用
//   同一组件实例 ⇒ 只改 params（/orgs/2 → /orgs/1，含浏览器前进/后退）时
//   onMounted 不再触发 ⇒ 页面仍渲染**上一个**组织的成员、钱包与「额度与用量」。
//   ⇒ 监听路由参数变化并重新拉数。
watch(() => route.params.orgId, () => {
  void load()
})
</script>

<template>
  <div class="org-detail-page">
    <ScopePath v-if="org" :tenant="org.tenant_id" :org="org" :super-admin="superAdmin" :org-admin="isReadOnlyViewer" />
    <div class="page-header-row">
      <button class="btn btn-ghost btn-sm" @click="router.push('/orgs')">← {{ t('orgs.detail.back') }}</button>
    </div>

    <div v-if="error" class="alert alert-danger">{{ error }}</div>
    <div v-if="loading" class="loading">{{ t('tenants.list.loading') }}</div>

    <template v-if="org">
      <div class="detail-header">
        <h2>
          {{ org.name }}
          <code class="org-code">{{ org.code }}</code>
          <span class="badge" :class="org.enabled ? 'badge-green' : 'badge-red'">
            {{ org.enabled ? $t('common.status.enabled') : $t('common.status.disabled') }}
          </span>
          <span v-if="isReadOnlyViewer" class="badge badge-blue">{{ t('quotaUsage.role.org_admin') }}</span>
        </h2>
        <div v-if="canManageOrg" class="header-actions">
          <button class="btn btn-ghost btn-sm" :disabled="orgSavingKey !== null" @click="toggleEnabled">
            {{ org.enabled ? $t('common.status.disabled') : $t('common.status.enabled') }}
          </button>
          <button class="btn btn-ghost btn-sm btn-danger-ghost" :disabled="orgSavingKey !== null" @click="removeOrg">
            {{ t('orgs.detail.deleteBtn') }}
          </button>
        </div>
      </div>
      <p class="org-meta">{{ org.tenant_id }} <span v-if="org.description">· {{ org.description }}</span></p>

      <div class="tabs org-tabs">
        <button
          :class="{ active: activeTab === 'overview' }"
          data-testid="org-tab-overview"
          @click="choose('overview')"
        >{{ t('quotaUsage.tabs.overview') }}</button>
        <button
          :class="{ active: activeTab === 'members' }"
          data-testid="org-tab-members"
          @click="choose('members')"
        >{{ t('quotaUsage.tabs.members') }} ({{ members.length }})</button>
        <button
          :class="{ active: activeTab === 'quota' }"
          data-testid="org-tab-quota"
          @click="choose('quota')"
        >{{ t('quotaUsage.tabs.quota') }}</button>
        <button
          :class="{ active: activeTab === 'policies' }"
          data-testid="org-tab-policies"
          @click="choose('policies')"
        >{{ t('quotaUsage.tabs.policies') }}</button>
        <button :class="{ active: activeTab === 'mcp' }" :aria-pressed="activeTab === 'mcp'" data-testid="org-tab-mcp" @click="choose('mcp')">{{ t('scope.mcpAccess') }}</button>
        <button :class="{ active: activeTab === 'sessions' }" :aria-pressed="activeTab === 'sessions'" data-testid="org-tab-sessions" @click="choose('sessions')">{{ t('scope.sessions') }}</button>
        <button :class="{ active: activeTab === 'reconcile' }" :aria-pressed="activeTab === 'reconcile'" data-testid="org-tab-reconcile" @click="choose('reconcile')">{{ t('scope.reconcile') }}</button>
      </div>
      <ScopeReports v-if="activeTab === 'sessions' || activeTab === 'reconcile'" :subject="subject" :section="activeTab" />
      <McpAccessPanel v-if="activeTab === 'mcp'" :subject="subject" />

      <!-- 概览 -->
      <div v-if="activeTab === 'overview'" class="tab-content" data-testid="org-pane-overview">
        <div class="summary-grid">
          <div class="summary-card">
            <div class="label">{{ t('orgs.detail.walletTitle') }}</div>
            <div class="value mono" :class="walletClass(org.wallet)">{{ fmtWallet(org.wallet) }}</div>
          </div>
          <div class="summary-card">
            <div class="label">{{ t('quotaUsage.tabs.members') }}</div>
            <div class="value">{{ members.length }}</div>
          </div>
          <div class="summary-card">
            <div class="label">{{ $t('common.terms.tenant') }}</div>
            <div class="value mono">{{ org.tenant_id }}</div>
          </div>
        </div>

        <section class="info-card">
          <h3>{{ t('quotaUsage.org.editTitle') }}</h3>
          <form class="edit-form" @submit.prevent="saveOrgInfo">
            <label>
              {{ t('quotaUsage.org.nameLabel') }}
              <input v-model="editName" type="text" :disabled="!canManageOrg" data-testid="org-edit-name" />
            </label>
            <label>
              {{ t('quotaUsage.org.descLabel') }}
              <input v-model="editDescription" type="text" :disabled="!canManageOrg" data-testid="org-edit-desc" />
            </label>
            <button v-if="canManageOrg" type="submit" class="btn btn-primary btn-sm" :disabled="savingOrg">
              {{ savingOrg ? t('quotaUsage.saving') : t('common.save') }}
            </button>
            <span v-if="orgMsg" class="ok-msg">{{ orgMsg }}</span>
          </form>
        </section>
      </div>

      <!-- 成员 -->
      <div v-if="activeTab === 'members'" class="tab-content" data-testid="org-pane-members">
        <div v-if="isReadOnlyViewer" class="hint-box">{{ t('quotaUsage.member.manageOnlyHint') }}</div>
        <div v-if="memberMsg" class="ok-msg">{{ memberMsg }}</div>
        <div v-if="memberError" class="alert alert-danger">{{ memberError }}</div>

        <div class="add-member-row">
          <template v-if="canManageOrg && org.enabled">
            <select v-model="selectedUserId" data-testid="org-member-select" :aria-label="t('quotaUsage.member.userLabel')">
              <option :value="null">{{ t('quotaUsage.member.userLabel') }}</option>
              <option v-for="u in candidates" :key="u.id" :value="u.id">
                {{ u.username }}<template v-if="u.display_name"> — {{ u.display_name }}</template>
              </option>
            </select>
            <button
              class="btn btn-primary btn-sm"
              data-testid="org-member-add"
              :disabled="!selectedUserId || memberBusy"
              @click="addMember"
            >{{ t('quotaUsage.member.addBtn') }}</button>
            <span v-if="candidates.length === 0" class="hint">{{ t('quotaUsage.member.noCandidates') }}</span>
          </template>
          <button data-testid="org-members-export" class="btn btn-sm btn-ghost" @click="exportMembers">{{ t('scope.exportAll') }}</button>
        </div>
        <div class="member-scroll">
        <table class="table members-table" style="width:100%">
          <thead>
            <tr>
              <th>ID</th>
              <th>{{ $t('common.terms.username') }}</th>
              <th>{{ $t('common.terms.displayName') }}</th>
              <th>{{ $t('tenants.detail.userBalanceCol') }}</th>
              <th>{{ $t('tenants.detail.orgBalanceCol') }}</th>
              <th>{{ $t('common.terms.role') }}</th>
              <th>{{ $t('common.terms.status') }}</th>
              <th>{{ $t('common.actions') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="m in sortedMembers" :key="m.id" :data-testid="`org-member-row-${m.id}`">
              <td>{{ m.id }}</td>
              <td><strong>{{ m.username }}</strong></td>
              <td>{{ m.display_name || '-' }}</td>
              <td><span class="mono" :class="{ 'wallet-negative': (m.user_wallet?.balance_credits ?? 0) < 0 }">{{ fmtWallet(m.user_wallet) }}</span></td>
              <td><span class="mono" :class="{ 'wallet-negative': (m.org_wallet?.balance_credits ?? 0) < 0 }">{{ fmtWallet(m.org_wallet) }}</span></td>
              <td>
                <span class="badge" :class="m.role === 'org_admin' ? 'badge-purple' : 'badge-blue'">
                  {{ memberRoleLabel(m.role) }}
                </span>
              </td>
              <td><span class="badge" :class="m.enabled ? 'badge-green' : 'badge-red'">{{ m.enabled ? $t('common.status.enabled') : $t('common.status.disabled') }}</span></td>
              <td class="member-actions">
                <button class="btn btn-ghost btn-sm" data-testid="org-member-detail" @click="goUser(m)">
                  {{ t('quotaUsage.user.detailPage') }}
                </button>
                <template v-if="canManageOrg && managedMember(m)">
                  <button
                    v-if="m.role !== 'org_admin'"
                    class="btn btn-ghost btn-sm"
                    :data-testid="`org-member-set-admin-${m.id}`"
                    :disabled="memberBusy"
                    @click="setMemberRole(m, 'org_admin')"
                  >{{ t('quotaUsage.member.setOrgAdmin') }}</button>
                  <button
                    v-else
                    class="btn btn-ghost btn-sm"
                    :data-testid="`org-member-set-user-${m.id}`"
                    :disabled="memberBusy"
                    @click="setMemberRole(m, 'user')"
                  >{{ t('quotaUsage.member.setUser') }}</button>
                  <button
                    class="btn btn-ghost btn-sm"
                    style="color: var(--danger)"
                    :data-testid="`org-member-remove-${m.id}`"
                    :disabled="memberBusy"
                    @click="removeMember(m)"
                  >{{ t('quotaUsage.member.remove') }}</button>
                </template>
              </td>
            </tr>
            <tr v-if="members.length === 0">
              <td colspan="8" style="text-align:center; padding:40px; color: var(--muted)">{{ t('orgs.detail.noMembers') }}</td>
            </tr>
          </tbody>
        </table>
        </div>
      </div>

      <!-- 额度与用量（统一面板） -->
      <div v-if="activeTab === 'quota'" class="tab-content" data-testid="org-pane-quota">
        <QuotaUsagePanel
          scope="org"
          :subject-key="String(org.id)"
          :subject-name="org.name"
          :tenant-id="org.tenant_id"
          :org-id="org.id"
          :can-manage="canManageOrg"
          @wallet-changed="applyOrgWallet"
        />
      </div>

      <!-- 模型策略 -->
      <div v-if="activeTab === 'policies'" class="tab-content policy-section" data-testid="org-pane-policies">
        <SubjectModelPolicyPanel :key="org.id" :read-only="!canManageOrg" scope="org" :subject-id="orgId" :label="org.name" />
      </div>
    </template>
  </div>
</template>

<style scoped>
.org-detail-page { padding: 20px; min-width: 0; }
.member-scroll { max-width: 100%; overflow: auto; }
.members-table th, .members-table .badge, .members-table .mono { white-space: nowrap; }
.org-tabs, .detail-header, .detail-header h2 { flex-wrap: wrap; }
.page-header-row { margin-bottom: 12px; }
.detail-header { display: flex; align-items: center; justify-content: space-between; gap: 12px; }
.detail-header h2 { display: flex; align-items: center; gap: 8px; margin: 0; }
.org-code { font-size: 13px; color: var(--muted); }
.header-actions { display: flex; gap: 8px; }
.btn-danger-ghost { color: var(--danger); }
.org-meta { color: var(--muted); font-size: 13px; margin: 6px 0 16px; }
.tabs { display: flex; gap: 4px; border-bottom: 1px solid var(--border); margin-bottom: 16px; flex-wrap: wrap; }
.tabs button {
  background: none; border: none; border-bottom: 2px solid transparent;
  padding: 8px 14px; cursor: pointer; color: var(--muted); font-size: 13px;
}
.tabs button.active { color: var(--accent); border-bottom-color: var(--accent); font-weight: 600; }
.tab-content { display: flex; flex-direction: column; gap: 16px; }
.summary-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(180px, 1fr)); gap: 12px; }
.summary-card { border: 1px solid var(--border); border-radius: 8px; padding: 12px 14px; }
.summary-card .label { font-size: 12px; color: var(--muted); margin-bottom: 4px; }
.summary-card .value { font-size: 16px; font-weight: 600; }
.info-card { border: 1px solid var(--border); border-radius: 8px; padding: 16px; }
.info-card h3 { margin: 0 0 10px; font-size: 15px; }
.edit-form { display: flex; flex-wrap: wrap; gap: 12px; align-items: end; }
.edit-form label { display: flex; flex-direction: column; gap: 4px; font-size: 12px; color: var(--muted); }
.edit-form input, .edit-form select, .add-member-row select {
  padding: 6px 8px; border: 1px solid var(--border); border-radius: 6px;
  font-size: 13px; background: var(--bg); color: var(--text); min-width: 180px;
}
.add-member-row { display: flex; gap: 5px; align-items: center; flex-wrap: wrap; min-width: 0; }
.member-actions { display: flex; gap: 6px; white-space: nowrap; }
.hint { font-size: 12px; color: var(--muted); }
.hint-box { font-size: 12px; color: var(--muted); background: var(--info-bg); border-radius: 6px; padding: 8px 10px; }
.ok-msg { font-size: 12px; color: var(--success); }
.policy-section { border: 1px solid var(--border); border-radius: 8px; padding: 16px; }
.badge { padding: 2px 8px; border-radius: 4px; font-size: 11px; }
.badge-purple { background: color-mix(in srgb, var(--accent) 15%, transparent); color: var(--accent-h); }
.badge-blue { background: var(--info-bg); color: var(--accent); }
.badge-red { background: var(--danger-bg); color: var(--danger); }
.badge-green { background: var(--success-bg); color: var(--success); }
.mono { font-family: 'SF Mono', 'Fira Code', monospace; font-size: 12px; }
.wallet-negative { color: var(--danger); font-weight: 600; }
.loading { text-align: center; padding: 40px; color: var(--muted); }
.alert-danger { background: var(--danger-bg); color: var(--danger); padding: 8px 12px; border-radius: 6px; margin-bottom: 12px; font-size: 13px; }
.add-member-row select { width: auto; min-width: 0; max-width: min(24rem, 100%); text-overflow: ellipsis; }
.edit-form label, .edit-form input { max-width: 100%; min-width: 0; }
</style>
