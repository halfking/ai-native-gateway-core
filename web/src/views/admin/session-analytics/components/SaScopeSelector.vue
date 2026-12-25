<script setup lang="ts">
// SaScopeSelector.vue — 多级看板范围选择器（2026-12-02 用户综合信息轮）。
//
// owner 诉求：「需要一个多级的看板：全站、租户、组织、用户，并且自动根据
// 当前用户角色可以进行设定与过滤」。
//
// 层级模型（四级，自上而下收窄）：
//   site   —— 全站（仅 super_admin 可选；后端 tenant_id='' 全平台）
//   tenant —— 租户（super_admin 可选任意租户；tenant_admin 恒锁本租户）
//   org    —— 组织（super_admin / tenant_admin 可选；数据面按投影 org_id 收窄）
//   user   —— 用户（管理员可输 owner；user 档恒本人、选择器整体隐藏）
//
// 角色自动收敛（canSelect 矩阵）：
//   super_admin  → 四级全开
//   tenant_admin → tenant(锁本租户) / org / user
//   user         → 选择器不渲染（页面按本人收窄，面板自带提示）
//
// 数据面契约：v-model 的 scope 对象直接展开进 session-analytics v2 端点的
// query（tenant_id / org_id / owner）；后端 prepareSessionRankingScope 是
// 真闸 —— 本组件只是提示层，越权参数会被 403 且页面显示错误横幅。

import { computed, ref, watch, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { getTenantsAdmin, getOrgs, type Tenant, type Org } from '../../../../api'
import { store } from '../../../../store'

export type SaScopeLevel = 'site' | 'tenant' | 'org' | 'user'

export interface SaScope {
  level: SaScopeLevel
  tenant_id?: string
  org_id?: string
  owner?: string
}

const props = defineProps<{
  modelValue: SaScope
  /** 深链预填的 owner（UsersView「全量信息」入口跳过来时带）。 */
  presetOwner?: string
}>()

const emit = defineEmits<{
  'update:modelValue': [scope: SaScope]
}>()

const { t } = useI18n()

const isSuper = computed(() => store.userInfo?.role === 'super_admin')
const isTenantAdmin = computed(() => store.userInfo?.role === 'tenant_admin')
/** user 档：选择器整体不渲染（页面已由后端按本人收窄）。 */
const isRegularUser = computed(() => !isSuper.value && !isTenantAdmin.value)

const tenants = ref<Tenant[]>([])
const orgs = ref<Org[]>([])
const tenantLoadFailed = ref(false)
const orgLoadFailed = ref(false)

const level = computed({
  get: () => props.modelValue.level,
  set: (lv: SaScopeLevel) => {
    // 切层级时清掉更细的维度值（防止带着旧 org_id/owner 切走）。
    const next: SaScope = { level: lv, tenant_id: props.modelValue.tenant_id }
    if (lv === 'org') next.org_id = props.modelValue.org_id
    if (lv === 'user') next.owner = props.modelValue.owner
    if (lv === 'site') {
      // 全站 = 两个维度都空（后端 tenant_id='' 全平台）。
      next.tenant_id = undefined
    }
    emit('update:modelValue', next)
  },
})

const tenantId = computed({
  get: () => (isTenantAdmin.value ? store.userInfo?.tenant_id : props.modelValue.tenant_id) || '',
  set: (v: string) => emit('update:modelValue', { level: level.value, tenant_id: v || undefined }),
})

const orgId = computed({
  get: () => props.modelValue.org_id || '',
  set: (v: string | undefined) => emit('update:modelValue', { ...props.modelValue, org_id: v }),
})

const owner = computed({
  get: () => props.modelValue.owner,
  set: (v: string | undefined) => emit('update:modelValue', { ...props.modelValue, owner: v || undefined }),
})

/** tenant_admin 的租户恒锁本租户（下拉禁用 + 徽章说明）。 */
const tenantLocked = computed(() => isTenantAdmin.value)

// 层级可用矩阵（与后端三档闸同口径的提示层）。
const levels = computed(() => {
  const out: Array<{ value: SaScopeLevel; label: string; disabled: boolean }> = [
    { value: 'site', label: t('sessionAnalytics.scope.site'), disabled: !isSuper.value },
    { value: 'tenant', label: t('sessionAnalytics.scope.tenant'), disabled: false },
    { value: 'org', label: t('sessionAnalytics.scope.org'), disabled: false },
    { value: 'user', label: t('sessionAnalytics.scope.user'), disabled: false },
  ]
  return out
})

// 组织层可直接选组织，指定租户时列表随之收窄。
const orgSelectVisible = computed(() =>
  level.value === 'org' && (isSuper.value || isTenantAdmin.value),
)

watch(isSuper, async (allowed, _, onCleanup) => {
  if (!allowed) return
  let active = true
  onCleanup(() => { active = false })
  try {
    const result = await getTenantsAdmin()
    if (active) tenants.value = result
  } catch {
    if (active) tenantLoadFailed.value = true
  }
}, { immediate: true })

watch([orgSelectVisible, tenantId], async ([visible, tenant], _, onCleanup) => {
  let active = true
  onCleanup(() => { active = false })
  orgs.value = []
  orgLoadFailed.value = false
  if (!visible) return
  try {
    const result = await getOrgs(tenant || undefined)
    if (active) orgs.value = result
  } catch {
    if (active) orgLoadFailed.value = true
  }
}, { immediate: true })

onMounted(() => {
  // 深链 owner（/users「全量信息」跳过来）⇒ 直接落 user 层。
  if (props.presetOwner && level.value !== 'user') {
    emit('update:modelValue', { level: 'user', tenant_id: tenantId.value, owner: props.presetOwner })
  }
})

const activeSummary = computed(() => {
  const parts: string[] = []
  if (level.value === 'site') return t('sessionAnalytics.scope.summarySite')
  if (tenantId.value) parts.push(tenantId.value)
  if (orgId.value) parts.push(`#${orgId.value}`)
  if (level.value === 'user' && owner.value) parts.push(owner.value)
  return parts.length ? parts.join(' / ') : t('sessionAnalytics.scope.summarySite')
})
</script>

<template>
  <div v-if="!isRegularUser" class="sa-scope" data-testid="sa-scope-selector">
    <span class="sa-scope__label">{{ t('sessionAnalytics.scope.label') }}</span>
    <div class="sa-scope__levels">
      <button
        v-for="lv in levels"
        :key="lv.value"
        type="button"
        class="sa-scope__level"
        :class="{ active: level === lv.value, disabled: lv.disabled }"
        :disabled="lv.disabled"
        :aria-pressed="level === lv.value"
        :data-testid="`sa-scope-${lv.value}`"
        @click="!lv.disabled && (level = lv.value)"
      >{{ lv.label }}</button>
    </div>

    <select
      v-if="level !== 'site'"
      v-model="tenantId"
      class="sa-scope__select"
      :disabled="tenantLocked"
      :aria-label="t('sessionAnalytics.scope.tenant')"
      :title="tenantLocked ? t('sessionAnalytics.scope.tenantLocked') : undefined"
      data-testid="sa-scope-tenant-select"
    >
      <option v-if="isSuper" value="">{{ t('sessionAnalytics.scope.allTenants') }}</option>
      <option v-if="isTenantAdmin" :value="store.userInfo?.tenant_id">
        {{ store.userInfo?.tenant_id }}（{{ t('sessionAnalytics.scope.tenantLocked') }}）
      </option>
      <option v-for="tn in tenants" :key="tn.code" :value="tn.code">{{ tn.name === tn.code ? tn.name : `${tn.name} (${tn.code})` }}</option>
    </select>

    <select
      v-if="orgSelectVisible"
      v-model="orgId"
      :aria-label="t('sessionAnalytics.scope.org')"
      class="sa-scope__select"
      data-testid="sa-scope-org-select"
    >
      <option value="">{{ t('sessionAnalytics.scope.allOrgs') }}</option>
      <option v-for="og in orgs" :key="og.id" :value="String(og.id)">{{ og.name === og.code ? og.name : `${og.name} (${og.code})` }}</option>
    </select>

    <input
      v-if="level === 'user'"
      v-model="owner"
      :aria-label="t('sessionAnalytics.scope.user')"
      class="sa-scope__owner"
      :placeholder="t('sessionAnalytics.scope.ownerPlaceholder')"
      data-testid="sa-scope-owner"
    >

    <span class="sa-scope__summary" data-testid="sa-scope-summary">{{ activeSummary }}</span>
    <span v-if="tenantLoadFailed || orgLoadFailed" role="alert">{{ t('sessionAnalytics.scope.loadFailed') }}</span>
  </div>
</template>

<style scoped>
.sa-scope {
  display: flex;
  min-width: 0;
  max-width: 100%;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}
.sa-scope__label { font-size: 12px; color: var(--muted); }
.sa-scope__levels { display: inline-flex; flex-wrap: wrap; border: 1px solid var(--border); border-radius: 8px; overflow: hidden; }
.sa-scope__level {
  border: none;
  background: var(--card);
  color: var(--text);
  padding: 4px 10px;
  font-size: 12px;
  cursor: pointer;
  border-right: 1px solid var(--border);
}
.sa-scope__level:last-child { border-right: none; }
.sa-scope__level.active { background: var(--accent); color: var(--bg, #fff); }
.sa-scope__level.disabled { opacity: 0.4; cursor: not-allowed; }
.sa-scope__select, .sa-scope__owner {
  max-width: min(18rem, 100%);
  min-width: 0;
  font-size: 12px;
}
.sa-scope__select { width: auto; text-overflow: ellipsis; }
.sa-scope__owner { width: 12rem; }
.sa-scope__summary { font-size: 12px; color: var(--muted); overflow-wrap: anywhere; }
</style>
