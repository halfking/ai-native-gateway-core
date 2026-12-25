<script setup lang="ts">
// SubjectModelPolicyPanel.vue — org/user 级模型策略管理面板（2026-12-02）。
//
// 与 TenantModelPolicyPanel 同款交互形态（2026-12-02 批量改造轮）：
//   - 添加对话框用 ModelPicker（mode="multi"，与路由查询的模型选择同款控件）
//     批量选模型 + 逐模型 POST；已在管控中的模型自动剔除；
//   - 表格勾选列 + 表头全选 + 批量删除所选；
//   - 手动输入行保留（目录外的防御性管控）。
//
// 与 tenant 级的差异（admin/org_model_policies.go，2026-11-27 三级配额制轮）：
//   - scope='org' ⇒ /api/admin/orgs/{id}/model-policies；
//     scope='user' ⇒ /api/users/{id}/model-policies；
//   - 行带 mode 字段（deny=黑名单 / allow=白名单，空表语义相反），
//     面板展示 mode 徽章；批量添加时用 policyMode 草稿统一打标；
//   - org/user 两表无 check/audit 子端点 ⇒ 无校验按钮、无审计段。

import { ref, computed, onBeforeUnmount, watch } from 'vue'
import { surfaceError } from '../i18n/errorSurface'
import { confirmDialog } from '../composables/useConfirmDialog'
import { useI18n } from 'vue-i18n'
import ModelPicker from './ModelPicker.vue'
import {
  listSubjectModelPolicies,
  createSubjectModelPolicy,
  deleteSubjectModelPolicy,
  undeleteSubjectModelPolicy,
} from '../api'
import type {
  SubjectModelPolicy,
  SubjectScope,
} from '../api'

const props = defineProps<{
  scope: SubjectScope
  subjectId: number
  readOnly?: boolean
  /** 标题副注（org 名 / 用户名），只用于展示。 */
  label?: string
}>()

const { t } = useI18n()

const policies = ref<SubjectModelPolicy[]>([])
const includeDeleted = ref(false)
const loading = ref(false)
const error = ref('')
const loaded = ref(false)

const showAddDialog = ref(false)
const addCanonical = ref('')
const addReason = ref('')
const addCheckError = ref('')
const submitting = ref(false)

// 批量添加：ModelPicker 选中的模型 + 本批统一的 mode。
const pickedModels = ref<string[]>([])
const policyMode = ref<'deny' | 'allow'>('deny')

// 批量删除：选中的活动策略行。
const selectedIds = ref<Set<number>>(new Set())
const batchDeleting = ref(false)

const activeNames = computed(() => {
  const s = new Set<string>()
  for (const p of policies.value) {
    if (!p.deleted_at) s.add(p.canonical_name)
  }
  return s
})

const pickedNewModels = computed(() =>
  pickedModels.value.filter((m) => !activeNames.value.has(m)),
)

const selectedActiveCount = computed(() => {
  let n = 0
  for (const p of policies.value) {
    if (!p.deleted_at && selectedIds.value.has(p.id)) n++
  }
  return n
})

const allActiveSelected = computed(() => {
  const active = policies.value.filter((p) => !p.deleted_at)
  return active.length > 0 && active.every((p) => selectedIds.value.has(p.id))
})

function toggleSelectAll(e: Event) {
  const on = (e.target as HTMLInputElement).checked
  const next = new Set(selectedIds.value)
  for (const p of policies.value) {
    if (p.deleted_at) continue
    if (on) next.add(p.id)
    else next.delete(p.id)
  }
  selectedIds.value = next
}

function toggleRow(p: SubjectModelPolicy) {
  if (p.deleted_at) return
  const next = new Set(selectedIds.value)
  if (next.has(p.id)) next.delete(p.id)
  else next.add(p.id)
  selectedIds.value = next
}

// Both reads and edits can outlive a route or role change. A stale
// response must never populate the next subject or continue a batch.
let subjectVersion = 0
let loadVersion = 0

async function load() {
  const request = ++loadVersion
  loading.value = true
  error.value = ''
  try {
    const resp = await listSubjectModelPolicies(props.scope, props.subjectId, {
      includeDeleted: includeDeleted.value,
    })
    if (request !== loadVersion) return
    policies.value = resp.policies
    loaded.value = true
    // 勾选收敛到仍存在的行。
    const alive = new Set(resp.policies.map((x) => x.id))
    const next = new Set<number>()
    for (const id of selectedIds.value) {
      if (alive.has(id)) next.add(id)
    }
    selectedIds.value = next
  } catch (e: unknown) {
    if (request !== loadVersion) return
    error.value = surfaceError(e, { key: 'subjectModelPolicyPanel.error.loadFailed' })
  } finally {
    if (request === loadVersion) loading.value = false
  }
}

// 提交添加：逐模型 POST（后端无批量端点）。409（含软删冲突）计数不中断批次。
async function submitAdd() {
  if (props.readOnly || submitting.value) return
  const version = subjectVersion
  const mode = policyMode.value
  const manual = addCanonical.value.trim()
  const reason = addReason.value.trim()
  const targets = new Set(pickedNewModels.value)
  if (manual) targets.add(manual)
  if (targets.size === 0) {
    addCheckError.value = t('subjectModelPolicyPanel.error.canonicalNameRequired')
    return
  }
  submitting.value = true
  addCheckError.value = ''
  const failed: string[] = []
  const retry = new Set<string>()
  try {
    for (const name of targets) {
      if (version !== subjectVersion) return
      try {
        await createSubjectModelPolicy(props.scope, props.subjectId, {
          canonical_name: name,
          mode,
          reason,
        })
      } catch (e: unknown) {
        const msg = surfaceError(e, { key: 'subjectModelPolicyPanel.error.createFailed' })
        failed.push(`${name}: ${msg}`)
        retry.add(name)
      }
    }
    if (version !== subjectVersion) return
    if (failed.length > 0) {
      addCheckError.value = t('subjectModelPolicyPanel.error.batchPartialFailed', { detail: failed.join('；') })
      pickedModels.value = [...retry].filter((name) => name !== manual)
      if (!retry.has(manual)) addCanonical.value = ''
    } else {
      showAddDialog.value = false
    }
    await load()
  } finally {
    if (version === subjectVersion) submitting.value = false
  }
}

// 批量软删所选活动行：逐行 DELETE，失败继续（不把其余行卡在选中态）。
async function batchDelete() {
  if (props.readOnly || batchDeleting.value) return
  const version = subjectVersion
  const targets = policies.value.filter((p) => !p.deleted_at && selectedIds.value.has(p.id))
  if (targets.length === 0) return
  const label = targets.length === 1
    ? targets[0].canonical_name
    : t('subjectModelPolicyPanel.confirm.batchDeleteCount', { count: targets.length })
  if (!(await confirmDialog(t('subjectModelPolicyPanel.confirm.softDelete', { name: label })))) return
  if (version !== subjectVersion) return
  batchDeleting.value = true
  error.value = ''
  const failed: string[] = []
  try {
    for (const p of targets) {
      if (version !== subjectVersion) return
      try {
        await deleteSubjectModelPolicy(props.scope, props.subjectId, p.id)
        if (version !== subjectVersion) return
        const next = new Set(selectedIds.value)
        next.delete(p.id)
        selectedIds.value = next
      } catch (e: unknown) {
        failed.push(`${p.canonical_name}: ${surfaceError(e, { key: 'subjectModelPolicyPanel.error.deleteFailed' })}`)
      }
    }
    if (version !== subjectVersion) return
    await load()
    if (version === subjectVersion && failed.length > 0 && !error.value) {
      error.value = t('subjectModelPolicyPanel.error.batchPartialFailed', { detail: failed.join('；') })
    }
  } finally {
    if (version === subjectVersion) batchDeleting.value = false
  }
}

async function softDelete(p: SubjectModelPolicy) {
  if (props.readOnly) return
  const version = subjectVersion
  if (!(await confirmDialog(t('subjectModelPolicyPanel.confirm.softDelete', { name: p.canonical_name })))) return
  if (version !== subjectVersion) return
  try {
    await deleteSubjectModelPolicy(props.scope, props.subjectId, p.id)
    if (version !== subjectVersion) return
    selectedIds.value.delete(p.id)
    await load()
  } catch (e: unknown) {
    if (version === subjectVersion) error.value = surfaceError(e, { key: 'subjectModelPolicyPanel.error.deleteFailed' })
  }
}

async function restore(p: SubjectModelPolicy) {
  if (props.readOnly) return
  const version = subjectVersion
  try {
    await undeleteSubjectModelPolicy(props.scope, props.subjectId, p.id)
    if (version === subjectVersion) await load()
  } catch (e: unknown) {
    if (version === subjectVersion) error.value = surfaceError(e, { key: 'subjectModelPolicyPanel.error.restoreFailed' })
  }
}

function modeBadgeClass(mode: string) {
  return mode === 'allow' ? 'badge-green' : 'badge-red'
}

function onPickedModels(v: string | string[]) {
  pickedModels.value = Array.isArray(v) ? v : []
}

function openAddDialog() {
  if (props.readOnly || submitting.value) return
  pickedModels.value = []
  addCanonical.value = ''
  addReason.value = ''
  addCheckError.value = ''
  showAddDialog.value = true
}

defineExpose({ load })

watch(() => [props.scope, props.subjectId, props.readOnly], () => {
  subjectVersion++
  policies.value = []
  loaded.value = false
  selectedIds.value.clear()
  submitting.value = batchDeleting.value = showAddDialog.value = false
  policyMode.value = 'deny'
  includeDeleted.value = false
  void load()
}, { immediate: true })
onBeforeUnmount(() => {
  subjectVersion++
  loadVersion++
})
</script>

<template>
  <div class="smp-panel">
    <div class="panel-header">
      <div>
        <h3>
          {{ t('subjectModelPolicyPanel.title') }}
          <span v-if="label" class="subject-label">({{ scope === 'org' ? t('subjectModelPolicyPanel.scopeOrg') : t('subjectModelPolicyPanel.scopeUser') }}: {{ label }})</span>
        </h3>
        <p class="hint">{{ t('subjectModelPolicyPanel.hint') }}</p>
      </div>
      <div class="actions">
        <label class="cb">
          <input type="checkbox" v-model="includeDeleted" @change="load" />
          {{ t('subjectModelPolicyPanel.showDeleted') }}
        </label>
        <button v-if="!readOnly" class="btn btn-primary" data-testid="model-add" @click="openAddDialog">{{ t('subjectModelPolicyPanel.addButton') }}</button>
      </div>
    </div>

    <div v-if="error" class="alert alert-danger">{{ error }}</div>

    <div v-if="!readOnly && selectedActiveCount > 0 && !loading" class="batch-bar">
      <span>{{ t('subjectModelPolicyPanel.batch.selectedCount', { count: selectedActiveCount }) }}</span>
      <button class="btn btn-sm btn-danger" :disabled="batchDeleting" @click="batchDelete">
        {{ batchDeleting ? t('subjectModelPolicyPanel.batch.deleting') : t('subjectModelPolicyPanel.batch.deleteSelected') }}
      </button>
      <button class="btn btn-sm" @click="selectedIds = new Set()">{{ t('subjectModelPolicyPanel.batch.clearSelection') }}</button>
    </div>

    <div v-if="loading" class="loading">{{ t('subjectModelPolicyPanel.loading') }}</div>

    <div v-else style="overflow-x:auto">
      <table class="table" style="width:100%">
        <thead>
          <tr>
            <th v-if="!readOnly" style="width:36px"><input type="checkbox" :checked="allActiveSelected" @change="toggleSelectAll" :title="t('subjectModelPolicyPanel.batch.selectAll')" /></th>
            <th>{{ t('subjectModelPolicyPanel.table.canonicalName') }}</th>
            <th>{{ t('subjectModelPolicyPanel.table.mode') }}</th>
            <th>{{ t('subjectModelPolicyPanel.table.reason') }}</th>
            <th>{{ t('subjectModelPolicyPanel.table.createdBy') }}</th>
            <th>{{ t('subjectModelPolicyPanel.table.createdAt') }}</th>
            <th>{{ t('subjectModelPolicyPanel.table.deletedAt') }}</th>
            <th v-if="!readOnly">{{ t('subjectModelPolicyPanel.table.actions') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="p in policies" :key="p.id" :class="{ 'is-deleted': p.deleted_at }">
            <td v-if="!readOnly">
              <input
                v-if="!p.deleted_at"
                type="checkbox"
                :checked="selectedIds.has(p.id)"
                @change="toggleRow(p)"
              />
            </td>
            <td><code>{{ p.canonical_name }}</code></td>
            <td><span class="badge" :class="modeBadgeClass(p.mode)">{{ p.mode || 'deny' }}</span></td>
            <td>{{ p.reason || '-' }}</td>
            <td>{{ p.created_by || '-' }}</td>
            <td class="mono">{{ p.created_at ? new Date(p.created_at).toLocaleString() : '-' }}</td>
            <td class="mono">{{ p.deleted_at ? new Date(p.deleted_at).toLocaleString() : '-' }}</td>
            <td v-if="!readOnly">
              <button v-if="!p.deleted_at" class="btn btn-sm btn-danger" :data-testid="`model-remove-${p.canonical_name}`" @click="softDelete(p)">{{ t('subjectModelPolicyPanel.actions.softDelete') }}</button>
              <button v-else class="btn btn-sm" @click="restore(p)">{{ t('subjectModelPolicyPanel.actions.restore') }}</button>
            </td>
          </tr>
          <tr v-if="policies.length === 0">
            <td :colspan="readOnly ? 6 : 8" style="text-align:center; color: var(--muted); padding: 24px">
              {{ loaded ? t('subjectModelPolicyPanel.empty') : '' }}
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <!-- 添加对话框：ModelPicker（multi，与路由查询同款）+ 手动输入兜底 -->
    <div v-if="!readOnly && showAddDialog" class="modal-overlay" @click.self="!submitting && (showAddDialog = false)">
      <div class="modal">
        <h3>{{ t('subjectModelPolicyPanel.dialog.title') }}</h3>
        <p class="hint">{{ t('subjectModelPolicyPanel.dialog.hint') }}</p>
        <div class="form-row form-row--top">
          <label>{{ t('subjectModelPolicyPanel.dialog.pickModels') }}</label>
          <div class="picker-slot">
            <ModelPicker
              :model-value="pickedModels"
              mode="multi"
              :placeholder="t('subjectModelPolicyPanel.dialog.pickPlaceholder')"
              :title="t('subjectModelPolicyPanel.dialog.pickTitle')"
              @update:model-value="onPickedModels"
            />
            <p v-if="pickedNewModels.length" class="pick-summary">
              {{ t('subjectModelPolicyPanel.dialog.pickedCount', { count: pickedNewModels.length }) }}
            </p>
            <p v-else-if="pickedModels.length" class="pick-summary pick-summary--warn">
              {{ t('subjectModelPolicyPanel.dialog.pickedAllCovered') }}
            </p>
          </div>
        </div>
        <div class="form-row">
          <label for="model-policy-mode">{{ t('subjectModelPolicyPanel.dialog.mode') }}</label>
          <select v-model="policyMode" id="model-policy-mode" class="mode-select">
            <option value="deny">deny</option>
            <option value="allow">allow</option>
          </select>
          <span class="mode-hint">{{ policyMode === 'allow' ? t('subjectModelPolicyPanel.dialog.modeAllowHint') : t('subjectModelPolicyPanel.dialog.modeDenyHint') }}</span>
        </div>
        <div class="form-row">
          <label for="model-policy-name">{{ t('subjectModelPolicyPanel.dialog.canonicalName') }}</label>
          <input v-model="addCanonical" id="model-policy-name" data-testid="model-canonical" :placeholder="t('subjectModelPolicyPanel.dialog.canonicalNamePlaceholder')" />
        </div>
        <div v-if="addCheckError" class="alert alert-danger">{{ addCheckError }}</div>
        <div class="form-row">
          <label for="model-policy-reason">{{ t('subjectModelPolicyPanel.dialog.reason') }}</label>
          <input v-model="addReason" id="model-policy-reason" data-testid="model-reason" :placeholder="t('subjectModelPolicyPanel.dialog.reasonPlaceholder')" />
        </div>
        <div class="modal-actions">
          <button class="btn" :disabled="submitting" @click="showAddDialog = false">{{ t('subjectModelPolicyPanel.dialog.cancel') }}</button>
          <button class="btn btn-primary" :disabled="submitting" data-testid="model-save" @click="submitAdd">
            {{ submitting ? t('subjectModelPolicyPanel.dialog.submitting') : t('subjectModelPolicyPanel.dialog.submit') }}
          </button>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.smp-panel { padding: 8px 0; }
.panel-header {
  display: flex; justify-content: space-between; align-items: flex-start;
  margin-bottom: 12px; gap: 16px;
}
.panel-header h3 { margin: 0 0 4px 0; font-size: 16px; }
.subject-label { font-size: 13px; color: var(--muted); font-weight: 400; }
.hint { font-size: 12px; color: var(--muted); margin: 0; max-width: 640px; }
.actions { display: flex; align-items: center; gap: 12px; flex-shrink: 0; }
.cb { font-size: 13px; color: var(--muted); display: flex; align-items: center; gap: 4px; }
.table { border-collapse: collapse; }
.table th, .table td {
  padding: 8px 8px; text-align: left; border-bottom: 1px solid var(--border);
  font-size: 13px;
}
.table th { color: var(--muted); font-weight: 500; }
.table tr.is-deleted td { color: var(--muted); text-decoration: line-through; }
.mono { font-family: 'SF Mono', 'Fira Code', monospace; font-size: 12px; }
.alert { padding: 8px 12px; border-radius: 4px; margin: 8px 0; font-size: 13px; }
.alert-danger { background: var(--danger-bg); color: var(--danger); }
.loading { text-align: center; padding: 24px; color: var(--muted); }
.badge {
  display: inline-block; padding: 1px 8px; border-radius: 999px; font-size: 11px;
}
.badge-red { background: var(--danger-bg); color: var(--danger); }
.badge-green { background: var(--success-bg); color: var(--success); }
.btn { padding: 4px 12px; border: 1px solid var(--border); background: var(--card);
  border-radius: 4px; cursor: pointer; font-size: 13px; }
.btn:hover { background: color-mix(in srgb, var(--accent) 06%, transparent); }
.btn-primary { background: var(--accent); color: var(--on-primary); border-color: var(--accent); }
.btn-sm { padding: 3px 8px; font-size: 12px; }
.btn-danger { background: var(--danger-bg); color: var(--danger); border-color: var(--danger-bd); }
.batch-bar {
  display: flex; align-items: center; flex-wrap: wrap; gap: 12px;
  padding: 8px 12px; margin: 8px 0; font-size: 13px;
  /* 分组容器用中性底色（design-semantic-color 门：分组不是状态，
     颜色预算属于「被选中的那一个」）。 */
  background: var(--bg-subtle);
  border: 1px solid var(--border); border-radius: 4px;
}
.modal-overlay {
  position: fixed; inset: 0; background: var(--overlay-strong);
  display: flex; align-items: center; justify-content: center; z-index: 100;
}
.modal {
  background: var(--card); padding: 24px; border-radius: 8px;
  width: min(640px, 94vw); min-width: 0;
  max-height: 85vh; overflow-y: auto;
}
.modal h3 { margin: 0 0 8px 0; font-size: 16px; }
.form-row { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; margin: 12px 0; }
.form-row--top { align-items: flex-start; }
.form-row label { max-width: 100%; font-size: 13px; min-width: 110px; flex-shrink: 0; }
.form-row input {
  flex: 1; min-width: min(14rem, 100%); padding: 4px 8px; border: 1px solid var(--border);
  background: var(--bg); color: var(--text); border-radius: 4px; font-size: 13px;
}
.mode-select {
  width: auto; max-width: 100%; flex: none;
  padding: 4px 8px; border: 1px solid var(--border);
  background: var(--bg); color: var(--text); border-radius: 4px; font-size: 13px;
}
.mode-hint { flex: 1 1 12rem; font-size: 12px; color: var(--muted); }
.picker-slot { flex: 1 1 min(14rem, 100%); min-width: 0; }
.pick-summary { font-size: 12px; color: var(--accent); margin: 6px 0 0; }
.pick-summary--warn { color: var(--muted); }
.modal-actions { display: flex; justify-content: flex-end; gap: 8px; margin-top: 16px; }
</style>
