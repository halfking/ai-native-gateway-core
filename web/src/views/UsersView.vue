<script setup lang="ts">
// UsersView.vue — 用户管理（2026-09-30 统计 UI 优化轮增强）
// 新增：顶部统计条 / 搜索+角色+状态筛选 / 近 30 天用量列（请求·Token·积分，
// 占比条） / 点击行打开用户详情抽屉（UserDetailDrawer）。
// 用量数据 GET /api/admin/users/v2/usage-summary（request_metrics 投影，
// 2026-11 统计 V2 轮起；旧 usage_facts 口径已退役）；无用量账号显示 —，
// 列表加载不被用量失败阻塞。
import { useI18n } from 'vue-i18n'
import { surfaceError } from '../i18n/errorSurface'
import { fmtDateTime24h } from '../i18n/useFormat'
import { sortByName } from '../utils/sortByName'
import { ref, computed, onMounted, watch } from 'vue'
import { getUsers, createUser, updateUser, deleteUser, resetUserPassword, getTenantsAdmin, getUserUsageSummary, getOrgs } from '../api'
import type { Org, Tenant, UserUsageSummaryItem } from '../api'
import { getThreeTierQuotaSummary } from '../api/windowQuota'
import type { ThreeTierQuotaSummary } from '../api/windowQuota'
import { store, isOrgAdmin, isTenantAdmin, isSuperAdmin } from '../store'
import { checkPasswordPolicy, passwordsMatch } from '../utils/passwordPolicy'
import { confirmDialog } from '../composables/useConfirmDialog'
import CollapsibleFilterSection from '../components/ui/CollapsibleFilterSection.vue'
// 2026-09-13 P3：页头/表格容器收敛到 ui 组件（方案 §4.5.2/§4.5.5）
import PageHeader from '../components/ui/PageHeader.vue'
import DataTable from '../components/ui/DataTable.vue'
import BarCell from '../components/ui/BarCell.vue'
import UserDetailDrawer from '../components/UserDetailDrawer.vue'
import type { DrawerUser } from '../components/UserDetailDrawer.vue'
import { useRouter } from 'vue-router'

const { t } = useI18n()
const router = useRouter()

/** 用户全量信息入口（2026-12-02 用户综合信息轮）：跳多级看板的用户级视图
 *  （用量 + 会话分析 + 配置入口一体）。owner 用 username（会话/画像域的键）。 */
function openFullProfile(u: Pick<User, 'username' | 'tenant_id'>) {
  void router.push({
    path: '/admin/session-analytics/users/overview',
    query: { owner: u.username, tenant_id: u.tenant_id },
  })
}


const superAdmin = computed(() => isSuperAdmin())
const tenantAdmin = computed(() => isTenantAdmin())
const orgAdmin = computed(() => isOrgAdmin())
// 2026-12-23 权限层级轮：用户操作 = super_admin / 本租户 tenant_admin / 本组织 org_admin。
// 权限真源在后端（admin/users.go authorizeUserOperation）：前端只按角色收窄按钮。
const canManageUsers = computed(() => superAdmin.value || tenantAdmin.value || orgAdmin.value)
const readOnly = computed(() => !canManageUsers.value)
const canCreateUsers = computed(() => canManageUsers.value)
const canResetPasswords = computed(() => canManageUsers.value)
const canDeleteUsers = computed(() => canManageUsers.value)
// 统一台账端点走后端 h.superAdmin（/api/admin/ledger/report），按钮与后端闸门同口径。
const canViewLedger = computed(() => superAdmin.value)
// 变更角色：super_admin / tenant_admin；org_admin 只能管理普通用户（详情页可改组织/额度）。
const canChangeRoles = computed(() => superAdmin.value || tenantAdmin.value)

/** 行级可操作性：与后端层级链对齐（不得操作 ≥ 自身层级账号；org_admin 仅 role=user）。 */
function canOperateRow(u: { role: string }): boolean {
  if (superAdmin.value) return true
  if (tenantAdmin.value) return u.role !== ROLE_TENANT_ADMIN && u.role !== ROLE_SUPER_ADMIN
  if (orgAdmin.value) return u.role === ROLE_USER
  return false
}

// ── 角色口径（与后端 admin/users.go 同源，2026-11-26 角色治理轮）──
// ① 角色闭集：super_admin / tenant_admin / user（普通用户）。
// ② super_admin 是**平台级**身份，只允许落在 default 租户 ⇒ 非 default 租户
//    只能选 tenant_admin 或 user。
// ★ 前端只是提示层，真正的闸门在后端（POST /api/users、PUT /api/users/:id）。
const ROLE_SUPER_ADMIN = 'super_admin'
const ROLE_TENANT_ADMIN = 'tenant_admin'
const ROLE_ORG_ADMIN = 'org_admin'
const ROLE_USER = 'user'
const DEFAULT_TENANT_CODE = 'default'

function roleOptionsForTenant(tenantId: string): string[] {
  return tenantId === DEFAULT_TENANT_CODE
    ? [ROLE_SUPER_ADMIN, ROLE_TENANT_ADMIN, ROLE_ORG_ADMIN, ROLE_USER]
    : [ROLE_TENANT_ADMIN, ROLE_ORG_ADMIN, ROLE_USER]
}

// ── 授予层级链（2026-12-02 用户综合信息轮，owner 诉求②）──────────────
// 「只能给用户授予它之下的角色」：super_admin→可授 tenant_admin/user；
// tenant_admin→只可授 user。与后端 ValidateRoleGrant / grantableRolesForActor
// （admin/users.go）一条判据两个出口 —— 这里是提示层，真闸在服务端。
const ACTOR = store.userInfo
function grantableRolesForActor(actorRole: string | undefined): string[] {
  switch (actorRole) {
    case ROLE_SUPER_ADMIN: return [ROLE_TENANT_ADMIN, ROLE_ORG_ADMIN, ROLE_USER]
    case ROLE_TENANT_ADMIN: return [ROLE_ORG_ADMIN, ROLE_USER]
    case ROLE_ORG_ADMIN: return [ROLE_USER]
    default: return []
  }
}
const actorGrantable = computed(() => grantableRolesForActor(ACTOR?.role))

/** 租户闭集 ∩ 授予层级链（变更角色下拉同口径）。 */
function grantableOptionsForTarget(target: { tenant_id: string; role: string }): string[] {
  const tenantSet = roleOptionsForTenant(target.tenant_id)
  return tenantSet.filter((r) => r !== target.role && actorGrantable.value.includes(r))
}

interface User {
  id: number
  tenant_id: string
  username: string
  display_name: string
  email: string
  role: string
  enabled: boolean
  must_change_password?: boolean
  last_login_at: string | null
  created_at: string
  org?: { id: number; code: string; name: string }
}

const users = ref<User[]>([])
const loading = ref(false)
const error = ref('')
const showCreate = ref(false)
const editUser = ref<User | null>(null)
const resetPwdUser = ref<User | null>(null)
const filterTenant = ref<string>('')
const filterRole = ref<string>('')
const filterStatus = ref<string>('')
const search = ref<string>('')
const sortBy = ref<'default' | 'requests' | 'credits'>('default')

// 2026-11-18 筛选收纳轮：生效条件 chips（头部常驻，收拢时也可见）
const filterChips = computed(() => {
  const chips: Array<{ key: string; label: string; onRemove: () => void }> = []
  if (filterTenant.value) {
    chips.push({ key: 'tenant', label: `${t('users.filter.byTenant', )}: ${filterTenant.value}`, onRemove: () => { filterTenant.value = '' } })
  }
  if (filterRole.value) {
    chips.push({ key: 'role', label: `${t('users.table.role', )}: ${t(`users.role.${filterRole.value}`)}`, onRemove: () => { filterRole.value = '' } })
  }
  if (filterStatus.value) {
    chips.push({ key: 'status', label: `${t('users.table.status', )}: ${filterStatus.value === 'enabled' ? t('users.status.enabled') : t('users.status.disabled')}`, onRemove: () => { filterStatus.value = '' } })
  }
  if (sortBy.value !== 'default') {
    chips.push({ key: 'sort', label: `${t('users.filter.sortDefault', )}: ${sortBy.value === 'requests' ? t('users.filter.sortRequests', ) : t('users.filter.sortCredits', )}`, onRemove: () => { sortBy.value = 'default' } })
  }
  if (search.value.trim()) {
    chips.push({ key: 'search', label: `${t('common.button.search', )}: ${search.value.trim()}`, onRemove: () => { search.value = '' } })
  }
  return chips
})

function clearAllFilters() {
  filterTenant.value = ''
  filterRole.value = ''
  filterStatus.value = ''
  sortBy.value = 'default'
  search.value = ''
}
const allTenants = ref<Tenant[]>([])
const newPwd = ref('')
const createConfirmPwd = ref('')
const resetConfirmPwd = ref('')
const createPasswordPolicy = computed(() => checkPasswordPolicy(form.value.password))
const resetPasswordPolicy = computed(() => checkPasswordPolicy(newPwd.value))
const createPasswordsMatch = computed(() => !createConfirmPwd.value || passwordsMatch(form.value.password, createConfirmPwd.value))
const resetPasswordsMatch = computed(() => !resetConfirmPwd.value || passwordsMatch(newPwd.value, resetConfirmPwd.value))

// ── 用量统计（2026-09-30）：列表列 + 顶部统计条 ──────────────
const usageDays = 30
const usageItems = ref<UserUsageSummaryItem[]>([])
const usageReady = ref(false)
function accountKey(user: { tenant_id: string; username: string }): string {
  return JSON.stringify([user.tenant_id, user.username])
}
const usageByUser = computed<Map<string, UserUsageSummaryItem>>(() => {
  const m = new Map<string, UserUsageSummaryItem>()
  for (const it of usageItems.value) m.set(accountKey(it), it)
  return m
})

// 详情抽屉
const detailOpen = ref(false)
const detailUser = ref<DrawerUser | null>(null)
function openDetail(u: User) {
  detailUser.value = u
  detailOpen.value = true
}
function goLedger(u: User) {
  router.push({ path: '/admin/ledger', query: { tenant: u.tenant_id, user_id: String(u.id) } })
}
function onDrawerToggleEnabled(u: DrawerUser) {
  const target = users.value.find((x) => x.id === u.id)
  if (!target) return
  // 乐观翻转：抽屉徽章立即切换；handleToggle 失败时回调回滚原状态，
  // 避免抽屉与列表状态分叉。
  detailUser.value = { ...target, enabled: !target.enabled }
  void handleToggle(target, () => {
    if (detailUser.value?.id === target.id) detailUser.value = { ...target }
  })
}
function onDrawerResetPassword(u: DrawerUser) {
  const target = users.value.find((x) => x.id === u.id)
  if (target) {
    detailOpen.value = false
    resetPwdUser.value = target
    newPwd.value = ''
    resetConfirmPwd.value = ''
  }
}

// 列表过滤（租户/角色/状态/搜索 + 排序，全本地）
const filteredUsers = computed(() => {
  let list = users.value
  if (filterTenant.value) list = list.filter((u) => u.tenant_id === filterTenant.value)
  if (filterRole.value) list = list.filter((u) => u.role === filterRole.value)
  if (filterStatus.value) list = list.filter((u) => (filterStatus.value === 'enabled' ? u.enabled : !u.enabled))
  const kw = search.value.trim().toLowerCase()
  if (kw) {
    list = list.filter(
      (u) =>
        u.username.toLowerCase().includes(kw) ||
        (u.display_name || '').toLowerCase().includes(kw) ||
        (u.email || '').toLowerCase().includes(kw),
    )
  }
  if (sortBy.value !== 'default') {
    list = [...list].sort((a, b) => {
      const ua = usageOf(a)
      const ub = usageOf(b)
      const va = sortBy.value === 'requests' ? ua?.requests ?? 0 : ua?.credits ?? 0
      const vb = sortBy.value === 'requests' ? ub?.requests ?? 0 : ub?.credits ?? 0
      return vb - va
    })
  }
  return list
})

const maxRequests = computed(() =>
  filteredUsers.value.reduce((m, u) => Math.max(m, usageOf(u)?.requests ?? 0), 0),
)

// 顶部统计条：基于当前筛选结果 + 用量表
const statBar = computed(() => {
  const list = filteredUsers.value
  let active = 0
  let req = 0
  let credits = 0
  for (const u of list) {
    const usage = usageOf(u)
    if (usage && usage.requests > 0) {
      active++
      req += usage.requests
      credits += usage.credits
    }
  }
  return {
    total: list.length,
    active,
    admins: list.filter((u) => u.role === 'super_admin' || u.role === 'tenant_admin' || u.role === 'org_admin').length,
    disabled: list.filter((u) => !u.enabled).length,
    req,
    credits,
  }
})

function usageOf(u: User): UserUsageSummaryItem | undefined {
  return usageByUser.value.get(accountKey(u))
}

// ── 三级配额余额列（2026-12-06 契约对拍轮 D6）────────────────
// ★ 这列此前是**硬编码 '—' 占位符**（26a2785483 引入），界面上永远显示
//   占位符 ⇒ 「数据链路打通」不成立。
// ★ 数据源：GET /api/admin/billing/quotas/{tenant}/summary（三级聚合）。
//   该端点是 **super_admin 专属**（admin/billing_handlers.go 注册时套了
//   superAdmin 中间件），而 /users 路由没有 requiresSuper ⇒ 非超管访问
//   会 403 ⇒ 本列对非超管一律显示 '—'，且**不把 403 冒泡成页面错误**
//   （列表仍要能用）。
// ★ 按租户分组拉取：本页跨租户（filterTenant 可切租户），而 summary 的
//   入参是**租户码** ⇒ 每个可见租户一次请求 ⇒ 命中同一租户的用户共用
//   一份 summary。
const quotaReady = ref(false)
const quotaByUser = ref<Map<string, number>>(new Map())

function quotaKey(tenantId: string, username: string): string {
  return JSON.stringify([tenantId, username])
}

/** 取某用户的配额余额（credits）；取不到 ⇒ undefined ⇒ 列显示 '—'。 */
function quotaOf(u: User): number | undefined {
  if (!quotaReady.value) return undefined
  return quotaByUser.value.get(quotaKey(u.tenant_id, u.username))
}

/** 拉取可见租户的三级配额聚合并摊到用户名上（失败降级，不阻塞列表）。 */
async function loadQuotaBalances(list: User[]): Promise<void> {
  quotaReady.value = false
  quotaByUser.value = new Map()
  // ★ 配额读面是 super_admin 专属 ⇒ 非超管直接不拉（省一次必然 403 的请求）。
  if (!isSuperAdmin()) return
  const tenantIds = Array.from(new Set(list.map((u) => u.tenant_id))).filter(Boolean)
  if (tenantIds.length === 0) return
  const m = new Map<string, number>()
  try {
    const results = await Promise.all(
      tenantIds.map(async (tid) => {
        try {
          return await getThreeTierQuotaSummary(tid)
        } catch {
          // ★ 单个租户失败不影响其它租户（逐租户独立兜底）。
          return undefined
        }
      })
    )
    for (const summary of results) {
      if (!summary?.users) continue
      for (const u of summary.users) {
        m.set(quotaKey(summary.tenant_id, u.username), u.balance_credits)
      }
    }
    quotaByUser.value = m
    quotaReady.value = true
  } catch {
    quotaReady.value = false
    quotaByUser.value = new Map()
  }
}
function fmtNum(n: number | null | undefined): string {
  return (n ?? 0).toLocaleString('en-US')
}
function fmtTokensCompact(n: number | null | undefined): string {
  const v = n ?? 0
  if (v >= 1e9) return `${(v / 1e9).toFixed(2)}B`
  if (v >= 1e6) return `${(v / 1e6).toFixed(2)}M`
  if (v >= 1e3) return `${(v / 1e3).toFixed(1)}K`
  return String(v)
}
function fmtLastActive(iso: string | null | undefined): string {
  if (!iso) return t('users.usage.never', )
  const diff = Date.now() - new Date(iso).getTime()
  const min = Math.floor(diff / 60000)
  if (min < 1) return t('users.usage.justNow', )
  if (min < 60) return `${min} ${t('users.usage.minAgo', )}`
  const hr = Math.floor(min / 60)
  if (hr < 24) return `${hr} ${t('users.usage.hourAgo', )}`
  const day = Math.floor(hr / 24)
  return `${day} ${t('users.usage.dayAgo', )}`
}

// Create form
const form = ref({
  username: '',
  password: '',
  tenant_id: 'default',
  display_name: '',
  email: '',
  role: 'tenant_admin',
  org_id: null as number | null,
})

const allOrgs = ref<Org[]>([])
const orgOptionsForForm = computed(() =>
  allOrgs.value.filter((o) => o.tenant_id === form.value.tenant_id && o.enabled),
)

/** 角色下拉：所选租户闭集 ∩ 授予层级链。 */
function defaultCreateRole(): string {
  if (orgAdmin.value) return ROLE_USER
  if (tenantAdmin.value) return ROLE_USER
  return ROLE_TENANT_ADMIN
}

function openCreate() {
  const ownTenant = store.userInfo?.tenant_id || DEFAULT_TENANT_CODE
  form.value = {
    username: '',
    password: '',
    tenant_id: superAdmin.value ? DEFAULT_TENANT_CODE : ownTenant,
    display_name: '',
    email: '',
    role: defaultCreateRole(),
    org_id: orgAdmin.value && allOrgs.value.length > 0 ? allOrgs.value[0]!.id : null,
  }
  createConfirmPwd.value = ''
  showCreate.value = true
}

// 建号时的角色下拉：按**所选租户**收敛（非 default 租户不给「超级管理员」）
// ∧ 授予层级链收敛（不能建 ≥ 自己的角色 —— tenant_admin 只能建 user）。
const createRoleOptions = computed(() =>
  roleOptionsForTenant(form.value.tenant_id).filter((r) => actorGrantable.value.includes(r)),
)
// 切租户后若当前角色在新租户不可用 ⇒ 立刻回落，
// 否则表单会带着一个后端必然拒绝的角色提交。
watch(() => form.value.tenant_id, () => {
  if (!createRoleOptions.value.includes(form.value.role)) {
    form.value.role = createRoleOptions.value[0] ?? ROLE_USER
  }
  // 已选组织不在新租户的候选里 ⇒ 清空。
  if (form.value.org_id != null && !orgOptionsForForm.value.some((o) => o.id === form.value.org_id)) {
    form.value.org_id = null
  }
})

// ── 变更角色（2026-11-26 角色治理轮）──────────────────────────────
// 产品诉求：「用户管理」里能改账号角色；非 default 租户不得出现超级管理员。
// 收掉 live 上租户 chenb 下那个 super_admin 账号也走这条路径。
const showRoleModal = ref(false)
const roleTarget = ref<User | null>(null)
const roleDraft = ref<string>(ROLE_TENANT_ADMIN)
const roleSaving = ref(false)
// 变更角色下拉：租户闭集 ∩ 授予层级链（不能授 ≥ 自己的角色，同请求 2026-12-02）。
const roleOptions = computed(() => grantableOptionsForTarget(roleTarget.value ?? { tenant_id: DEFAULT_TENANT_CODE, role: '' }))

function openRoleModal(u: User) {
  roleTarget.value = u
  // 草稿初值 = 目标当前角色；若它不在（层级链 ∩ 租户闭集）下拉里
  //（例如 tenant_admin 打开另一个 tenant_admin 的变更框，同级不可授）
  // ⇒ 回落到下拉首档，避免「打开就带着一个必被后端 403 的值」。
  const options = grantableOptionsForTarget(u)
  roleDraft.value = options.includes(u.role) ? u.role : (options[0] ?? u.role)
  showRoleModal.value = true
}

async function submitRoleChange() {
  const target = roleTarget.value
  if (!target) return
  if (roleDraft.value === target.role) {
    showRoleModal.value = false
    return
  }
  roleSaving.value = true
  error.value = ''
  try {
    await updateUser(target.id, { role: roleDraft.value })
    showRoleModal.value = false
    await load()
  } catch (e: unknown) {
    error.value = surfaceError(e, { key: 'users.error.roleChangeFailed' })
  } finally {
    roleSaving.value = false
  }
}

async function load() {
  loading.value = true
  error.value = ''
  try {
    // 2026-10-03：按名称排序（老板要求的查找性排序）。
    // ★ 显式指定 ['username']：首列显示的是 username，display_name 是副标题。
    //   用默认候选顺序会先命中 display_name，于是按隐藏的中文名排 ——
    //   mavis_local 会落到「本」(b)，想找 mavis_local 反而找不到。
    //   与租户页那个「按 code 排、首列显示 name」是同一类毛病。
    users.value = sortByName(await getUsers(), undefined, ['username'])
    // 用量统计独立拉取：失败不阻塞列表（列显示 —）。
    try {
      const summary = await getUserUsageSummary(usageDays)
      usageReady.value = summary.degraded !== true
      usageItems.value = usageReady.value ? summary.items ?? [] : []
    } catch {
      usageReady.value = false
      usageItems.value = []
    }
    // 三级配额余额独立拉取：失败不阻塞列表（列显示 —）。
    // ★ 与用量统计同款「失败不阻塞」纪律：配额是附加读面，不是列表主数据。
    await loadQuotaBalances(users.value)
  } catch (e: unknown) {
    error.value = surfaceError(e, { key: 'users.error.loadFailed' })
  } finally {
    loading.value = false
  }
}

async function handleCreate() {
  if (!form.value.username || !form.value.password) {
    error.value = t('users.error.usernamePasswordRequired')
    return
  }
  if (!passwordsMatch(form.value.password, createConfirmPwd.value)) {
    error.value = t('users.error.passwordMismatch')
    return
  }
  if (!createPasswordPolicy.value.valid) {
    error.value = t('users.error.passwordComplexity')
    return
  }
  try {
    const payload: {
      username: string; password: string; tenant_id: string; display_name: string;
      email: string; role: string; org_id?: number
    } = {
      username: form.value.username,
      password: form.value.password,
      tenant_id: form.value.tenant_id,
      display_name: form.value.display_name,
      email: form.value.email,
      role: form.value.role,
    }
    if (form.value.org_id != null && form.value.org_id > 0) payload.org_id = form.value.org_id
    await createUser(payload)
    showCreate.value = false
    form.value = { username: '', password: '', tenant_id: 'default', display_name: '', email: '', role: 'tenant_admin', org_id: null }
    await load()
  } catch (e: unknown) {
    error.value = surfaceError(e, { key: 'users.error.createFailed' })
  }
}

async function handleToggle(u: User, onRollback?: () => void) {
  try {
    await updateUser(u.id, { enabled: !u.enabled })
    await load()
  } catch (e: unknown) {
    error.value = surfaceError(e, { key: 'users.error.toggleFailed' })
    onRollback?.()
  }
}

async function handleDelete(u: User) {
  if (!(await confirmDialog(t('users.confirmDelete', { name: u.username })))) return
  try {
    await deleteUser(u.id)
    await load()
  } catch (e: unknown) {
    error.value = surfaceError(e, { key: 'users.error.deleteFailed' })
  }
}

async function handleResetPwd() {
  if (!resetPwdUser.value || !resetPasswordPolicy.value.valid) {
    error.value = t('users.error.resetPasswordComplexity')
    return
  }
  if (!passwordsMatch(newPwd.value, resetConfirmPwd.value)) {
    error.value = t('users.error.resetPasswordMismatch')
    return
  }
  try {
    await resetUserPassword(resetPwdUser.value.id, newPwd.value)
    resetPwdUser.value = null
    newPwd.value = ''
  } catch (e: unknown) {
    error.value = surfaceError(e, { key: 'users.error.resetFailed' })
  }
}

function roleLabel(r: string) {
  if (r === ROLE_SUPER_ADMIN) return t('users.role.super_admin')
  if (r === ROLE_TENANT_ADMIN) return t('users.role.tenant_admin')
  if (r === ROLE_ORG_ADMIN) return t('quotaUsage.role.org_admin')
  if (r === ROLE_USER) return t('users.role.user')
  // 未知角色（如 channel）显示原值 —— 别把它谎称成「租户管理员」。
  return r
}

function closeCreateModal() {
  showCreate.value = false
  form.value = { username: '', password: '', tenant_id: 'default', display_name: '', email: '', role: 'tenant_admin', org_id: null }
  createConfirmPwd.value = ''
}

async function loadOrgs() {
  try {
    allOrgs.value = await getOrgs()
    if (orgAdmin.value && allOrgs.value.length > 0) {
      form.value.org_id = allOrgs.value[0]!.id
      form.value.tenant_id = allOrgs.value[0]!.tenant_id
    }
  } catch {
    allOrgs.value = []
  }
}

function openUserDetailPage(u: User) {
  router.push(`/users/${u.id}`)
}

function closeResetModal() {
  resetPwdUser.value = null
  newPwd.value = ''
  resetConfirmPwd.value = ''
}

// 租户下拉的加载状态。
//
// 2026-10-03：原来 `catch { /* ignore */ }`，失败后 allTenants 保持 []，
// 页面把「租户下拉是空的」和「确实没有租户」渲染成同一个东西。
// 用户会以为自己在「全部租户」范围内筛，而真实范围是**未知**。
// 与 UserProfileListView 的「降级时不说『没有用户』」同一判据：
// 把「不知道」讲成「知道」比不显示更糟。
const tenantsError = ref('')

async function loadTenants() {
  tenantsError.value = ''
  // 2026-12-23 权限层级轮：租户列表 GET /api/admin/tenants 仍是 super 面；
  // tenant_admin / org_admin 用自身租户构造单选项（不再触发必然 403 的请求）。
  if (!superAdmin.value) {
    const code = store.userInfo?.tenant_id || DEFAULT_TENANT_CODE
    allTenants.value = [{ code, name: code, status: 'active' } as Tenant]
    return
  }
  try {
    allTenants.value = await getTenantsAdmin()
  } catch (e: unknown) {
    allTenants.value = []
    tenantsError.value = e instanceof Error && e.message ? e.message : t('users.error.tenantsLoadFailed')
  }
}
onMounted(() => { load(); loadTenants(); loadOrgs() })
</script>

<template>
  <div class="users-page">
    <PageHeader :title="t('users.title')">
      <template #actions>
        <button v-if="canCreateUsers" class="btn btn-primary" data-testid="user-create-btn" @click="openCreate">+ {{ t('users.create') }}</button>
      </template>
    </PageHeader>

    <div v-if="readOnly" class="alert alert-info" style="margin-bottom:12px">
      {{ t('users.readOnlyNotice') }}
    </div>

    <!-- ══ 顶部统计条（2026-09-30 统计 UI 优化轮） ══ -->
    <div class="mini-stats" data-testid="user-stats-bar">
      <div class="mini-stat"><div class="v">{{ statBar.total }}</div><div class="l">{{ t('users.stats.total', ) }}</div></div>
      <div class="mini-stat"><div class="v v-ok">{{ usageReady ? statBar.active : '—' }}</div><div class="l">{{ t('users.stats.active', ) }}</div></div>
      <div class="mini-stat"><div class="v">{{ statBar.admins }}</div><div class="l">{{ t('users.stats.admins', ) }}</div></div>
      <div class="mini-stat"><div class="v v-err">{{ statBar.disabled }}</div><div class="l">{{ t('users.stats.disabled', ) }}</div></div>
      <div class="mini-stat"><div class="v">{{ usageReady ? fmtNum(statBar.req) : '—' }}</div><div class="l">{{ t('users.stats.requests30d', ) }}</div></div>
      <div class="mini-stat"><div class="v">{{ usageReady ? fmtNum(statBar.credits) : '—' }}</div><div class="l">{{ t('users.stats.credits30d', ) }}</div></div>
    </div>

    <!-- 2026-11-18 筛选收纳轮：默认收拢，生效条件 chips 常驻头部 -->
    <CollapsibleFilterSection :chips="filterChips" @reset="clearAllFilters">
      <label for="user-filter-tenant">{{ t('users.filter.byTenant', $t('common.terms.tenant')) }}</label>
      <select id="user-filter-tenant" v-model="filterTenant">
        <option value="">{{ t('users.filter.allTenants') }}</option>
        <option v-for="t in allTenants" :key="t.code" :value="t.code">
          {{ t.name }} ({{ t.code }})
        </option>
      </select>
      <!--
        加载失败时**不写**「没有租户」：筛选范围此时是未知的，
        而空下拉会让人以为自己正在看「全部租户」。
      -->
      <p v-if="tenantsError" class="filter-error" role="status">
        ⚠️ {{ t('users.error.tenantsLoadFailed') }}（{{ tenantsError }}）
      </p>
      <select v-model="filterRole" :aria-label="t('users.modal.create.role')">
        <option value="">{{ t('users.filter.allRoles', ) }}</option>
        <option value="tenant_admin">{{ t('users.role.tenant_admin') }}</option>
        <option value="org_admin">{{ t('quotaUsage.role.org_admin') }}</option>
        <option value="super_admin">{{ t('users.role.super_admin') }}</option>
        <option value="user">{{ t('users.role.user') }}</option>
      </select>
      <select v-model="filterStatus" :aria-label="t('users.filter.allStatus')">
        <option value="">{{ t('users.filter.allStatus', ) }}</option>
        <option value="enabled">{{ t('users.status.enabled') }}</option>
        <option value="disabled">{{ t('users.status.disabled') }}</option>
      </select>
      <select v-model="sortBy" :aria-label="t('users.filter.sortDefault')">
        <option value="default">{{ t('users.filter.sortDefault', ) }}</option>
        <option value="requests">{{ t('users.filter.sortRequests', ) }}</option>
        <option value="credits">{{ t('users.filter.sortCredits', ) }}</option>
      </select>
      <input v-model="search" class="search-input" :placeholder="t('users.filter.searchPlaceholder', )">
    </CollapsibleFilterSection>

    <div v-if="error" class="alert alert-danger" style="margin-bottom:12px">{{ error }}</div>

    <div v-if="loading" class="loading">{{ t('users.loading') }}</div>

    <DataTable v-else min-width="980px">
    <table class="table" style="width:100%">
      <thead>
        <tr>
          <th>{{ t('users.table.username', $t('common.terms.user')) }}</th>
          <th>{{ t('users.table.email', $t('common.terms.email')) }}</th>
          <th>{{ t('users.table.tenant', $t('common.terms.tenant')) }}</th>
          <th>{{ t('quotaUsage.user.org') }}</th>
          <th>{{ t('users.table.role', $t('common.terms.role')) }}</th>
          <th>{{ t('users.table.status', $t('common.terms.status')) }}</th>
          <th class="col-num">{{ t('users.usage.requests30d', ) }}</th>
          <th class="col-num">Token</th>
          <th class="col-num">{{ t('users.usage.credits30d', ) }}</th>
   <th class="col-num">{{ t('common.quota', '配额余额') }}</th>
   <th>{{ t('users.table.lastLogin', ) }}</th>
          <th>{{ t('users.usage.lastActive', ) }}</th>
          <th class="col-actions">{{ t('users.table.actions', $t('common.actions')) }}</th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="u in filteredUsers" :key="u.id" class="row-click" @click="openDetail(u)">
          <td class="col-user">
            <BarCell :pct="maxRequests > 0 ? ((usageOf(u)?.requests ?? 0) / maxRequests) * 100 : 0">
              <template #name>
                <strong :title="u.username">{{ u.username }}</strong>
                <span class="cell-sub" :title="u.display_name || undefined">{{ u.display_name || '-' }}</span>
                <span v-if="u.must_change_password" class="badge badge-yellow">{{ t('users.mustChangePassword.pending', ) }}</span>
              </template>
            </BarCell>
          </td>
          <td class="cell-clip" :title="u.email || undefined">{{ u.email || '-' }}</td>
          <td><code>{{ u.tenant_id }}</code></td>
          <td class="cell-clip" :title="u.org?.name || undefined">
            <RouterLink v-if="u.org" :to="`/orgs/${u.org.id}?tab=members`" @click.stop>{{ u.org.name }}</RouterLink>
            <span v-else>—</span>
          </td>
          <td><span class="badge" :class="u.role === 'super_admin' || u.role === 'org_admin' ? 'badge-purple' : 'badge-blue'">{{ roleLabel(u.role) }}</span></td>
          <td>
            <span v-if="canOperateRow(u)" class="badge" :class="u.enabled ? 'badge-green' : 'badge-red'" style="cursor:pointer" @click.stop="handleToggle(u)">
              {{ u.enabled ? t('users.status.enabled') : t('users.status.disabled') }}
            </span>
            <span v-else class="badge" :class="u.enabled ? 'badge-green' : 'badge-red'">
              {{ u.enabled ? t('users.status.enabled') : t('users.status.disabled') }}
            </span>
          </td>
          <td class="col-num">{{ usageOf(u) ? fmtNum(usageOf(u)!.requests) : '—' }}</td>
          <td class="col-num">{{ usageOf(u) ? fmtTokensCompact(usageOf(u)!.tokens) : '—' }}</td>
          <td class="col-num">{{ usageOf(u) ? fmtNum(usageOf(u)!.credits) : '—' }}</td>
   <td class="col-num mono quota-cell">{{ quotaOf(u) !== undefined ? fmtNum(quotaOf(u)) : '—' }}</td>
   <td class="mono-time">{{ fmtDateTime24h(u.last_login_at) }}</td>
          <td :class="usageOf(u) && usageOf(u)!.last_active_at ? 'txt-ok' : 'txt-muted'">
            {{ fmtLastActive(usageOf(u)?.last_active_at) }}
          </td>
          <td class="col-actions" @click.stop>
            <button v-if="canViewLedger" class="btn btn-ghost btn-sm" :data-testid="'user-view-ledger-' + u.id" @click="goLedger(u)">{{ t('ledger.viewLedger') }}</button>
            <button class="btn btn-ghost btn-sm" @click="openDetail(u)">{{ t('users.action.detail', $t('common.button.detail')) }}</button>
            <!-- 用户全量信息（2026-12-02 用户综合信息轮）：跳多级看板用户级视图。 -->
            <button class="btn btn-ghost btn-sm" data-testid="user-full-profile-btn" @click="openFullProfile(u)">{{ t('users.action.fullProfile') }}</button>
            <button class="btn btn-ghost btn-sm" data-testid="user-open-detail-page" @click="openUserDetailPage(u)">{{ t('quotaUsage.user.detailPage') }}</button>
            <button v-if="canChangeRoles && canOperateRow(u)" class="btn btn-ghost btn-sm" data-testid="user-change-role-btn" @click="openRoleModal(u)">{{ t('users.action.changeRole') }}</button>
            <button v-if="canResetPasswords && canOperateRow(u)" class="btn btn-ghost btn-sm" @click="resetPwdUser = u; newPwd = ''; resetConfirmPwd = ''">{{ t('users.action.resetPassword') }}</button>
            <button v-if="canDeleteUsers && canOperateRow(u) && u.id !== store.userInfo?.id" class="btn btn-ghost btn-sm" style="color:var(--danger)" @click="handleDelete(u)">{{ t('users.action.delete') }}</button>
          </td>
        </tr>
        <tr v-if="filteredUsers.length === 0">
   <td colspan="13" style="text-align:center; padding:32px; color: var(--muted)">{{ t('users.empty', ) }}</td>
        </tr>
      </tbody>
    </table>
    </DataTable>

    <!-- 用户详情抽屉 -->
    <UserDetailDrawer
      v-model="detailOpen"
      :user="detailUser"
      @reset-password="onDrawerResetPassword"
      @toggle-enabled="onDrawerToggleEnabled"
    />

    <!-- Create Modal -->
    <div v-if="showCreate" class="modal-backdrop" @click.self="closeCreateModal">
      <div class="modal-card">
        <h3>{{ t('users.modal.create.title') }}</h3>
        <div class="form-group">
          <label for="new-user-name">{{ t('users.modal.create.username') }} *</label>
          <input v-model="form.username" id="new-user-name" :placeholder="t('users.modal.create.usernamePlaceholder')" />
        </div>
        <div class="form-group">
          <label for="new-user-password">{{ t('users.modal.create.password') }} *</label>
          <input v-model="form.password" id="new-user-password" type="password" :placeholder="t('users.modal.create.passwordPlaceholder')" />
          <div class="password-policy">
            <div
              v-for="item in createPasswordPolicy.requirements"
              :key="item.key"
              class="password-policy__item"
              :class="item.passed ? 'is-pass' : 'is-pending'"
            >
              {{ item.passed ? '✓' : '○' }} {{ item.label }}
            </div>
          </div>
        </div>
        <div class="form-group">
          <label for="new-user-confirm">{{ t('users.modal.create.confirmPassword') }} *</label>
          <input v-model="createConfirmPwd" id="new-user-confirm" type="password" :placeholder="t('users.modal.create.confirmPasswordPlaceholder')" />
          <div v-if="createConfirmPwd" class="password-confirm" :class="createPasswordsMatch ? 'is-pass' : 'is-error'">
            {{ createPasswordsMatch ? t('users.passwordMatch.matched') : t('users.passwordMatch.mismatch') }}
          </div>
        </div>
        <div class="form-group">
          <label for="new-user-display-name">{{ t('users.modal.create.displayName') }}</label>
          <input v-model="form.display_name" id="new-user-display-name" />
        </div>
        <div class="form-group">
          <label for="new-user-email">{{ t('users.modal.create.email') }}</label>
          <input v-model="form.email" id="new-user-email" type="email" />
        </div>
        <div class="form-group">
          <label for="new-user-tenant">{{ t('users.modal.create.tenant') }} *</label>
          <!-- 必填项：租户列表加载失败时下拉是空的，表单无法提交。
               不给提示的话，用户只会看到「required」校验失败，去检查自己填的字段。 -->
          <p v-if="tenantsError" class="filter-error" role="status">
            ⚠️ {{ t('users.error.tenantsLoadFailed') }}（{{ tenantsError }}）
          </p>
          <select v-model="form.tenant_id" id="new-user-tenant" required :disabled="!superAdmin">
            <option v-for="t in allTenants" :key="t.code" :value="t.code">
              {{ t.name }} ({{ t.code }}) - {{ t.status }}
            </option>
          </select>
        </div>
        <div class="membership-fields">
          <div class="form-group">
            <label for="new-user-org">{{ t('quotaUsage.user.org') }}</label>
            <select v-model="form.org_id" id="new-user-org" data-testid="user-create-org" :disabled="orgAdmin && orgOptionsForForm.length <= 1">
              <option :value="null">{{ t('quotaUsage.user.orgAuto') }}</option>
              <option v-for="o in orgOptionsForForm" :key="o.id" :value="o.id">{{ o.name }} ({{ o.code }})</option>
            </select>
          </div>
          <div class="form-group">
            <label for="new-user-role">{{ t('users.modal.create.role') }}</label>
            <!-- 角色下拉按**所选租户**收敛：非 default 租户不给「超级管理员」
                 （平台级身份不属于业务租户），只给租户管理员 / 普通用户。 -->
            <select v-model="form.role" id="new-user-role">
              <option v-for="r in createRoleOptions" :key="r" :value="r">{{ roleLabel(r) }}</option>
            </select>
          </div>
        </div>
        <p v-if="form.tenant_id !== DEFAULT_TENANT_CODE" class="form-hint">{{ t('users.modal.create.roleHint') }}</p>
        <div class="modal-actions">
          <button class="btn btn-primary" :disabled="!form.username || !createPasswordPolicy.valid || !passwordsMatch(form.password, createConfirmPwd)" @click="handleCreate">{{ t('users.modal.create.submit') }}</button>
          <button class="btn btn-ghost" @click="closeCreateModal">{{ t('users.modal.create.cancel') }}</button>
        </div>
      </div>
    </div>

    <!-- Role Change Modal（2026-11-26 角色治理轮） -->
    <div v-if="showRoleModal && roleTarget" class="modal-backdrop" @click.self="showRoleModal = false">
      <div class="modal-card">
        <h3>{{ t('users.modal.role.title', { name: roleTarget.username }) }}</h3>
        <div class="form-group">
          <label>{{ t('users.modal.role.current') }}</label>
          <div class="current-role">
            <span class="badge" :class="roleTarget.role === ROLE_SUPER_ADMIN ? 'badge-purple' : 'badge-blue'">{{ roleLabel(roleTarget.role) }}</span>
            <span class="cell-sub">{{ roleTarget.tenant_id }}</span>
          </div>
        </div>
        <div class="form-group">
          <label for="edit-user-role">{{ t('users.modal.role.label') }}</label>
          <select v-model="roleDraft" id="edit-user-role" data-testid="user-role-select">
            <option v-for="r in roleOptions" :key="r" :value="r">{{ roleLabel(r) }}</option>
          </select>
          <p v-if="roleTarget.tenant_id !== DEFAULT_TENANT_CODE" class="form-hint">{{ t('users.modal.role.hint') }}</p>
        </div>
        <div class="modal-actions">
          <button class="btn btn-primary" data-testid="user-role-save" :disabled="roleSaving || roleDraft === roleTarget.role" @click="submitRoleChange">{{ t('common.save') }}</button>
          <button class="btn btn-ghost" @click="showRoleModal = false">{{ t('common.cancel') }}</button>
        </div>
      </div>
    </div>

    <!-- Reset Password Modal -->
    <div v-if="resetPwdUser" class="modal-backdrop" @click.self="closeResetModal">
      <div class="modal-card">
        <h3>{{ t('users.modal.reset.title', { name: resetPwdUser.username }) }}</h3>
        <div class="form-group">
          <label for="reset-user-password">{{ t('users.modal.reset.newPassword') }}</label>
          <input v-model="newPwd" id="reset-user-password" type="password" :placeholder="t('users.modal.reset.passwordPlaceholder')" />
          <div class="password-policy">
            <div
              v-for="item in resetPasswordPolicy.requirements"
              :key="item.key"
              class="password-policy__item"
              :class="item.passed ? 'is-pass' : 'is-pending'"
            >
              {{ item.passed ? '✓' : '○' }} {{ item.label }}
            </div>
          </div>
        </div>
        <div class="form-group">
          <label for="reset-user-confirm">{{ t('users.modal.reset.confirmPassword') }}</label>
          <input v-model="resetConfirmPwd" id="reset-user-confirm" type="password" :placeholder="t('users.modal.reset.confirmPasswordPlaceholder')" />
          <div v-if="resetConfirmPwd" class="password-confirm" :class="resetPasswordsMatch ? 'is-pass' : 'is-error'">
            {{ resetPasswordsMatch ? t('users.passwordMatch.matched') : t('users.passwordMatch.resetMismatch') }}
          </div>
        </div>
        <div class="modal-actions">
          <button class="btn btn-primary" :disabled="!resetPasswordPolicy.valid || !passwordsMatch(newPwd, resetConfirmPwd)" @click="handleResetPwd">{{ t('users.modal.reset.submit') }}</button>
          <button class="btn btn-ghost" @click="closeResetModal">{{ t('users.modal.reset.cancel') }}</button>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>

.badge-purple { background: color-mix(in srgb, var(--accent) 15%, transparent); color: var(--accent-h); }
.badge-blue { background: var(--info-bg); color: var(--accent); }
.badge-green { background: var(--success-bg); color: var(--success); }
.badge-red { background: var(--danger-bg); color: var(--danger); }
.badge-yellow { background: var(--warning-bg); color: var(--warning); }

.modal-backdrop {
  position: fixed;
  inset: 0;
  background: var(--overlay-strong);
  display: flex;
  align-items: center;
  justify-content: center;
  z-index: 1000;
}
.modal-card {
  background: var(--card);
  border: 1px solid var(--border);
  border-radius: 12px;
  padding: 24px;
  width: min(440px, 94vw);
  max-height: 90vh;
  overflow-y: auto;
}
.modal-card h3 { margin: 0 0 16px; font-size: 16px; }
.membership-fields { display: flex; flex-wrap: wrap; align-items: end; gap: 0 12px; }
.membership-fields .form-group { min-width: 0; max-width: 100%; }
@media (max-width: 480px) {
  .membership-fields select { max-width: min(12rem, 100%); }
}
.modal-actions { display: flex; flex-wrap: wrap; gap: 8px; justify-content: flex-end; margin-top: 16px; }

/* 角色下拉的约束说明：说清「为什么这里没有超级管理员」。 */
.form-hint {
  margin: 6px 0 0;
  font-size: 12px;
  color: var(--muted);
}

.current-role {
  display: flex;
  align-items: center;
  gap: 8px;
}

/* 2026-07-07: 过滤器行，select 限制最大宽度避免全屏拉伸；
 * 2026-09-30 增加角色/状态/排序/搜索（统计 UI 优化轮）。 */
select {
  width: auto;
  min-width: 0;
  max-width: min(18rem, 100%);
  text-overflow: ellipsis;
}

/* 加载失败提示用 warning 而非 danger：不是故障，是「这个列表的范围未知」。 */
.filter-error {
  margin: 0;
  color: color-mix(in srgb, var(--warning) 80%, var(--text));
  font-size: 12px;
}
.search-input {
  width: 220px;
  max-width: 100%;
}

/* 顶部统计条（2026-09-30） */
.mini-stats {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(140px, 1fr));
  gap: 0;
  margin-bottom: 12px;
  border: 1px solid var(--border);
  border-radius: 12px;
  overflow: hidden;
  background: var(--card);
}
.mini-stat { padding: 8px 12px; border-right: 1px solid var(--border); min-width: 0; }
.mini-stat:last-child { border-right: none; }
.mini-stat .v { font-size: 16px; font-weight: 700; font-variant-numeric: tabular-nums; }
.mini-stat .v-ok { color: var(--success); }
.mini-stat .v-err { color: var(--danger); }
.mini-stat .l { font-size: 11px; color: var(--muted); }

.col-num { text-align: right; font-variant-numeric: tabular-nums; }
.cell-sub { font-size: 11px; color: var(--muted); }
.mono-time { font-variant-numeric: tabular-nums; font-size: 12px; }
.quota-cell { font-size: 12px; color: var(--muted); }
.txt-ok { color: var(--success); font-size: 12px; }
.txt-muted { color: var(--muted); font-size: 12px; }
.row-click { cursor: pointer; }

.password-policy {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 9rem), 1fr));
  gap: 4px 12px;
  margin-top: 8px;
}

.password-policy__item {
  font-size: 12px;
  line-height: 1.4;
}

.password-confirm {
  margin-top: 8px;
  font-size: 12px;
  line-height: 1.4;
}

.is-pass {
  color: var(--success);
}

.is-pending {
  color: var(--muted);
}

.is-error {
  color: var(--danger);
}

/* 2026-12-28 /users 宽表治理：1440 视口 + 左侧栏时内容区 1144px，而 235 用户
 * 数据下表格 min-content 曾达 1351px（用户名/邮箱超长 + 操作列按钮被挤成多行）。
 * ① 长文本列设宽上限并省略（title 保留全文）；② 操作列冻结在滚动容器右侧，
 * 横向滚动时「变更角色」等操作仍可见可达；③ 操作列定宽 170px（padding-inline
 * 6px）允许按钮两列换行，不再把整张表撑宽。无媒体查询，不新增断点。 */
.col-user .bar-cell {
  min-width: 100px;
}
.col-user strong {
  display: inline-block;
  max-width: 100px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  vertical-align: bottom;
}
.col-user .cell-sub {
  max-width: 100px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.cell-clip {
  max-width: 100px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
/* 2026-12-29 真机复测残余溢出：211 真机（235 用户，1440 视口 + 侧栏 248px
 * ⇒ 内容区 1144px）实测表格 min-content 仍 1202px（+58px）。实测列宽：
 * 用户名 164（BarCell min-width:140 + td padding 24）、配额 117、最后登录 96
 * 等由内容/表头 min-content 撑开，13 列 × 横向 padding 24px 累计 312px。
 * ① 收紧本表非定宽列的横向内边距 12→8px（真机复测 1202→1144，min-content 1122）；
 * ② 继续定向收窄列宽（2026-12-29 晚真机注入 CSS 实测 min-content 1122→1046）：
 *    用户名（.col-user .bar-cell min-width 140→100、strong/cell-sub 120→100）、
 *    邮箱/组织（.cell-clip 110→100）、配额（.quota-cell 12px，原内联 0.85rem）、
 *    最后登录（.mono-time 12px）；title 保留全文。
 * .col-actions（定宽 170 + padding 6）为 border-box 定宽保持原样。无媒体查询，
 * 不新增断点。 */
.table th:not(.col-actions),
.table td:not(.col-actions) {
  padding-inline: 8px;
}
.col-actions {
  position: sticky;
  inset-inline-end: 0;
  min-width: 170px;
  max-width: 170px;
  padding-inline: 6px;
  white-space: normal;
  vertical-align: top;
  background: var(--bg);
  border-inline-start: 1px solid var(--border);
}
tbody tr:hover .col-actions {
  background: var(--row-hover);
}
</style>
