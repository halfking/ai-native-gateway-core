<script setup lang="ts">
// SaScopePickerDialog.vue — 看板范围弹窗选择器（2026-12-02 会话分析弹窗选择器轮）。
//
// owner 诉求：「选择组织与用户时，需要使用弹窗控件进行选择，再回填后进行过滤」。
//
// 与 SaScopeSelector（行内四级按钮）的分工：
//   · 本组件是**弹窗**形态 —— 点「选择」打开，逐层选 租户 → 组织 → 用户，
//     「确认」才回填（update:scope），「取消/关闭」丢弃草稿不污染当前看板；
//   · 用户列表来自 /api/users（管理员档，tenant_admin 后端按本租户收窄）；
//     组织列表来自 /api/admin/orgs?tenant_id=（既有 getOrgs）。
//   · 回填后数据面真闸在后端：org_id/owner 由 prepareSessionRankingScope
//     做角色闸 + SQL 谓词收窄（owner 参数 2026-12-02 本轮新增管理员档支持）。
//
// 角色自动收敛（与 SaScopeSelector 同口径）：
//   super_admin  → 租户可换（含全部租户）、组织与用户列表随租户加载；
//   tenant_admin → 租户恒锁本租户（后端同闸）；
//   user         → 弹窗入口不渲染（页面已由后端按本人收窄）。

import { computed, nextTick, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import AppModal from '../../../../components/ui/AppModal.vue'
import { getTenantsAdmin, getOrgs, getUsers, type Tenant, type Org, type UserListItem } from '../../../../api'
import { store } from '../../../../store'
import type { SaScope } from './SaScopeSelector.vue'

const props = defineProps<{
  /** 弹窗开合（v-model:open）。 */
  open: boolean
  /** 当前生效的 scope（打开时作为草稿初值）。 */
  scope: SaScope
}>()

const emit = defineEmits<{
  'update:open': [value: boolean]
  /** 确认回填：父页面把它赋给 scope ⇒ watch 重拉四个面板。 */
  apply: [scope: SaScope]
}>()

const { t } = useI18n()

const isSuper = computed(() => store.userInfo?.role === 'super_admin')
const isTenantAdmin = computed(() => store.userInfo?.role === 'tenant_admin')
/** user 档：入口不渲染（页面已按本人收窄）。 */
const isRegularUser = computed(() => !isSuper.value && !isTenantAdmin.value)

// ── 草稿状态（打开时从 props.scope 复制；取消即弃） ─────────────────
const draftTenant = ref<string | undefined>(undefined)
const draftOrg = ref<string | undefined>(undefined)
const draftOwner = ref<string | undefined>(undefined)

const tenants = ref<Tenant[]>([])
const orgs = ref<Org[]>([])
const users = ref<UserListItem[]>([])
const loading = ref(false)
const loadError = ref(false)
const tenantError = ref(false)
const ownerSearch = ref('')
let listGeneration = 0
/** true = 正在「打开初始化」（open-watch 预填草稿租户）；
 *  tenant-watch 只在**用户交互**（false）时清细层草稿 —— 否则打开时的
 *  预填顺序（draftTenant 先落位）会把 scope 带来的 org_id/owner 清掉。 */
let hydrating = false

/** 打开 ⇒ 草稿复位 + 首轮加载（列表懒加载，缓存跨开合）。
 *  immediate：挂载时 open 已为 true（弹窗常开挂载/测试挂载）也要跑首轮，
 *  否则列表永不加载（watch 无源变化）。 */
watch(
  () => props.open,
  (v) => {
    listGeneration++
    if (!v || isRegularUser.value) return
    hydrating = true
    draftTenant.value = isTenantAdmin.value ? store.userInfo?.tenant_id : (props.scope.tenant_id || '')
    draftOrg.value = props.scope.org_id
    draftOwner.value = props.scope.owner
    ownerSearch.value = ''
    loadError.value = false
    if (isSuper.value && !tenants.value.length) void loadTenants()
    void loadLists()
    // 预填落位后**下一轮 flush**再放行 tenant-watch —— watcher 是 pre-flush
    // （异步）⇒ 同步复位会让「租户落位引发的回调」在标记变 false 之后才跑，
    // 预填的 org_id/owner 照样被清（首轮实测踩到）。
    void nextTick().then(() => {
      hydrating = false
    })
  },
  { immediate: true },
)

async function loadTenants() {
  tenantError.value = false
  try {
    tenants.value = await getTenantsAdmin()
  } catch {
    tenants.value = []
    tenantError.value = true
  }
}

/**
 * 组织 + 用户两列表按当前草稿租户加载。
 * tenant_admin 未显式给租户时后端按本租户答；super_admin 未选租户时
 * 组织列表无租户语义（getOrgs 空参 = 全平台组织）。
 */
async function loadLists() {
  const generation = ++listGeneration
  loading.value = true
  loadError.value = false
  const tenant = draftTenant.value || undefined
  try {
    const [orgList, userList] = await Promise.all([
      getOrgs(tenant),
      getUsers(),
    ])
    if (generation !== listGeneration) return
    orgs.value = orgList
    // 后端 listUsers 对 tenant_admin 恒按本租户收窄；super_admin 拿全平台
    // ⇒ 前端按草稿租户再收一层（草稿租户空 = 全部，与看板口径一致）。
    users.value = tenant ? userList.filter((u) => u.tenant_id === tenant) : userList
  } catch {
    if (generation !== listGeneration) return
    // 加载失败 ≠ 空列表：显式提示可重试，不把失败伪装成「没有数据」。
    orgs.value = []
    users.value = []
    loadError.value = true
  } finally {
    if (generation === listGeneration) loading.value = false
  }
}

watch(draftTenant, () => {
  // 打开初始化引发的租户落位不清细层（预填的 org_id/owner 要保留）；
  // 只有**用户交互**换租户 ⇒ 组织与用户跟着换、细层草稿清掉（层级收窄）。
  if (hydrating) return
  draftOrg.value = undefined
  draftOwner.value = undefined
  void loadLists()
})

/** 用户搜索过滤（用户名 / 显示名 / 邮箱子串，大小写不敏感）。 */
const filteredUsers = computed(() => {
  const q = ownerSearch.value.trim().toLowerCase()
  const members = draftOrg.value ? users.value.filter(u => String(u.org?.id) === draftOrg.value) : users.value
  if (!q) return members
  return members.filter(
    (u) =>
      u.username.toLowerCase().includes(q) ||
      (u.display_name || '').toLowerCase().includes(q) ||
      (u.email || '').toLowerCase().includes(q),
  )
})

const orgById = computed(() => new Map(orgs.value.map((o) => [String(o.id), o])))
const tenantByCode = computed(() => new Map(tenants.value.map((tn) => [tn.code, tn])))

/** 草稿摘要（弹窗内实时可见「当前草稿是什么」）。 */
const draftSummary = computed(() => {
  const parts: string[] = []
  if (isTenantAdmin.value && draftTenant.value) parts.push(draftTenant.value)
  else if (draftTenant.value) {
    const tn = tenantByCode.value.get(draftTenant.value)
    parts.push(tn && tn.name !== tn.code ? `${tn.name} (${tn.code})` : draftTenant.value)
  }
  if (draftOrg.value) {
    const og = orgById.value.get(draftOrg.value)
    parts.push(og ? `${og.name} (#${og.id})` : `#${draftOrg.value}`)
  }
  if (draftOwner.value) parts.push(draftOwner.value)
  return parts.length ? parts.join(' / ') : t('sessionAnalytics.scope.summarySite')
})

function pickOrg(id: string | undefined) {
  draftOrg.value = draftOrg.value === id ? undefined : id
  if (draftOrg.value && !users.value.some(u => u.username === draftOwner.value && String(u.org?.id) === id)) {
    draftOwner.value = undefined
  }
}

function pickOwner(username: string) {
  draftOwner.value = draftOwner.value === username ? undefined : username
}

function clearOrg() {
  draftOrg.value = undefined
}

function clearOwner() {
  draftOwner.value = undefined
}

/** 确认：把草稿落回 scope（层级 = 最细选中层），关弹窗。 */
function apply() {
  let level: SaScope['level'] = isTenantAdmin.value || draftTenant.value ? 'tenant' : 'site'
  if (draftOwner.value) level = 'user'
  else if (draftOrg.value) level = 'org'
  const next: SaScope = { level }
  // site = 全站：两个维度都空（后端 tenant_id='' 全平台）。
  if (level !== 'site') next.tenant_id = draftTenant.value || undefined
  if (draftOrg.value) next.org_id = draftOrg.value
  if (draftOwner.value) next.owner = draftOwner.value
  emit('apply', next)
  emit('update:open', false)
}

function close() {
  emit('update:open', false)
}
</script>

<template>
  <AppModal
    :model-value="open"
    :title="t('sessionAnalytics.scope.pickerTitle')"
    size="md"
    @update:model-value="emit('update:open', $event)"
  >
    <p class="ssp-hint">{{ t('sessionAnalytics.scope.pickerHint') }}</p>

    <!-- 租户层：super 可换 / tenant_admin 恒锁 -->
    <div class="ssp-row">
      <span class="ssp-row__label">{{ t('sessionAnalytics.scope.tenant') }}</span>
      <select
        v-if="isSuper"
        v-model="draftTenant"
        :aria-label="t('sessionAnalytics.scope.tenant')"
        class="ssp-select"
        data-testid="sa-picker-tenant"
      >
        <option value="">{{ t('sessionAnalytics.scope.allTenants') }}</option>
        <option v-for="tn in tenants" :key="tn.code" :value="tn.code">{{ tn.name === tn.code ? tn.name : `${tn.name} (${tn.code})` }}</option>
      </select>
      <button v-if="tenantError" type="button" class="btn btn-ghost" @click="loadTenants">{{ t('sessionAnalytics.scope.loadFailed') }}</button>
      <span v-else-if="isTenantAdmin" class="ssp-locked" data-testid="sa-picker-tenant-locked">
        {{ store.userInfo?.tenant_id }}（{{ t('sessionAnalytics.scope.tenantLocked') }}）
      </span>
    </div>

    <!-- 组织层：列表点选（弹窗控件的「选择」面） -->
    <div class="ssp-row">
      <span class="ssp-row__label">{{ t('sessionAnalytics.scope.scopeOrgLabel') }}</span>
      <button
        v-if="draftOrg"
        type="button"
        class="ssp-chip"
        data-testid="sa-picker-org-chip"
        @click="clearOrg"
      >
        {{ orgById.get(draftOrg)?.name || `#${draftOrg}` }} ×
      </button>
      <span v-else class="ssp-none">{{ t('sessionAnalytics.scope.allOrgs') }}</span>
    </div>
    <div class="ssp-list" data-testid="sa-picker-org-list">
      <div v-if="loading" class="ssp-status">{{ $t('common.feedback.loading') }}</div>
      <div v-else-if="loadError" class="ssp-status ssp-status--err">{{ t('sessionAnalytics.scope.loadFailed') }}</div>
      <div v-else-if="!orgs.length" class="ssp-status">{{ t('sessionAnalytics.scope.noOrgs') }}</div>
      <button
        v-for="og in orgs"
        v-else
        :key="og.id"
        type="button"
        class="ssp-item"
        :class="{ chosen: draftOrg === String(og.id) }"
        :data-testid="`sa-picker-org-${og.id}`"
        @click="pickOrg(String(og.id))"
      >
        <span class="ssp-item__name">{{ og.name }}</span>
        <span class="ssp-item__meta">{{ og.code }} · #{{ og.id }}</span>
      </button>
    </div>

    <!-- 用户层：搜索 + 列表点选 -->
    <div class="ssp-row">
      <span class="ssp-row__label">{{ t('sessionAnalytics.scope.scopeUserLabel') }}</span>
      <button
        v-if="draftOwner"
        type="button"
        class="ssp-chip"
        data-testid="sa-picker-owner-chip"
        @click="clearOwner"
      >
        {{ draftOwner }} ×
      </button>
      <span v-else class="ssp-none">{{ t('sessionAnalytics.scope.allUsers') }}</span>
    </div>
    <input
      v-model="ownerSearch"
      class="ssp-search"
      :placeholder="t('sessionAnalytics.scope.ownerSearchPlaceholder')"
      data-testid="sa-picker-owner-search"
    >
    <div class="ssp-list ssp-list--tall" data-testid="sa-picker-owner-list">
      <div v-if="loading" class="ssp-status">{{ $t('common.feedback.loading') }}</div>
      <div v-else-if="!filteredUsers.length" class="ssp-status">{{ t('sessionAnalytics.scope.noUsers') }}</div>
      <button
        v-for="u in filteredUsers"
        v-else
        :key="u.id"
        type="button"
        class="ssp-item"
        :class="{ chosen: draftOwner === u.username }"
        :data-testid="`sa-picker-owner-${u.id}`"
        @click="pickOwner(u.username)"
      >
        <span class="ssp-item__name">{{ u.display_name || u.username }}</span>
        <span class="ssp-item__meta">{{ u.username }} · {{ u.email || '—' }}</span>
      </button>
    </div>

    <template #footer>
      <div class="ssp-footer">
        <span class="ssp-summary" data-testid="sa-picker-summary">{{ draftSummary }}</span>
        <div class="ssp-footer__actions">
          <button type="button" class="btn btn-ghost" data-testid="sa-picker-cancel" @click="close">
            {{ $t('common.button.cancel') }}
          </button>
          <button type="button" class="btn btn-primary" data-testid="sa-picker-apply" :disabled="loading" @click="apply">
            {{ t('sessionAnalytics.scope.backfill') }}
          </button>
        </div>
      </div>
    </template>
  </AppModal>
</template>

<style scoped>
.ssp-hint { margin: 0 0 12px; font-size: 12px; color: var(--muted); }
.ssp-row { display: flex; flex-wrap: wrap; align-items: center; gap: 10px; margin-bottom: 10px; }
.ssp-row__label { min-width: 4em; font-size: 12px; color: var(--muted); }
.ssp-select { width: auto; min-width: 0; max-width: min(18rem, 100%); text-overflow: ellipsis; font-size: 13px; }
.ssp-locked { font-size: 13px; color: var(--text); }
.ssp-chip {
  border: 1px solid var(--accent);
  background: color-mix(in srgb, var(--accent) 12%, transparent);
  color: var(--text);
  border-radius: 999px;
  padding: 2px 10px;
  font-size: 12px;
  cursor: pointer;
}
.ssp-none { font-size: 12px; color: var(--muted); }
.ssp-search {
  width: 100%;
  margin-bottom: 8px;
  padding: 6px 10px;
  font-size: 13px;
  border: 1px solid var(--border);
  border-radius: 8px;
  background: var(--card);
  color: var(--text);
}
.ssp-list {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 6px;
  max-height: 180px;
  overflow-y: auto;
  border: 1px solid var(--border);
  border-radius: 8px;
  padding: 8px;
  margin-bottom: 12px;
}
.ssp-list--tall { max-height: 220px; }
.ssp-item {
  display: flex;
  min-width: 0;
  overflow-wrap: anywhere;
  flex-direction: column;
  align-items: flex-start;
  gap: 2px;
  border: 1px solid var(--border);
  background: var(--card);
  color: var(--text);
  border-radius: 8px;
  padding: 6px 10px;
  font-size: 12px;
  cursor: pointer;
  text-align: left;
}
.ssp-item:hover { border-color: var(--accent); }
.ssp-item.chosen { border-color: var(--accent); background: color-mix(in srgb, var(--accent) 10%, transparent); }
.ssp-item__name { font-weight: 600; font-size: 13px; }
.ssp-item__meta { color: var(--muted); }
.ssp-status { grid-column: 1 / -1; font-size: 12px; color: var(--muted); padding: 8px 4px; }
.ssp-status--err { color: var(--danger, #c0392b); }
.ssp-footer { display: flex; align-items: center; justify-content: space-between; gap: 12px; flex-wrap: wrap; }
.ssp-summary { font-size: 12px; color: var(--muted); overflow-wrap: anywhere; }
.ssp-footer__actions { display: flex; flex-wrap: wrap; gap: 8px; }
</style>
