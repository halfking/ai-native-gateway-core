<script setup lang="ts">
import { ref, computed, onMounted, watch } from 'vue'
import { surfaceError } from '../i18n/errorSurface'
import { formatDateTime } from '../utils/datetime'
import { useActionMessage } from '../composables/useActionMessage'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import {
  listModels, listTags, patchModelTags,
  listModelFamilies, createModel, getModel, updateModel,
  createModelAlias, createModelAliasesBulk, updateModelAlias, discoverModels, getModelDiscoveryStatus,
  getProviders, getFeatured, patchFeatured, getFeaturedModelsDynamic, getAvailableModels,
  type ModelCanonical, type ModelDetail, type ModelFamily, type TagNamespaceGroup,
  type DiscoverModelsResult, type ModelDiscoveryRun, type Provider,
  type FeaturedModel,
  listModelNameMappings, createModelNameMapping, updateModelNameMapping, deleteModelNameMapping, syncModelNameMappings, resetModelTags,
  type ModelNameMapping,
} from '../api'
import ActiveFilterChips from '../components/ActiveFilterChips.vue'
// 2026-09-13 P3：壳层收敛到 ui 组件（方案 §4.5.2/§4.5.7/§4.5.8）
import PageHeader from '../components/ui/PageHeader.vue'
import AppDrawer from '../components/ui/AppDrawer.vue'
import AppModal from '../components/ui/AppModal.vue'
import CatalogPanel from '../components/CatalogPanel.vue'
import ModelPicker from '../components/ModelPicker.vue'
import { useFilterChips } from '../composables/useFilterChips'
import ModelCatalogFilterBar from '../components/ModelCatalogFilterBar.vue'
import { useDynamicNamespaceFilters } from '../composables/useDynamicNamespaceFilters'
import { isSuperAdmin, isPlatformOpsView } from '../store'
import { normalizeTags, resolveVendor, matchesModelCatalogSearch } from '../utils/modelCatalog'
import { confirmDialog } from '../composables/useConfirmDialog'
import { buildCommonModelNameSet, splitModelsByCommonScope } from '../utils/modelListScope'

const { t } = useI18n()

type PageTab = 'canonical' | 'catalog' | 'name-mapping'

const route = useRoute()
const router = useRouter()
const isPlatformOps = computed(() => isPlatformOpsView())
const activeTab = ref<PageTab>(isPlatformOps.value ? 'canonical' : 'catalog')

function tabFromQuery(q: unknown): PageTab | null {
  if (q === 'canonical' || q === 'models') return 'canonical'
  if (q === 'catalog') return 'catalog'
  if (q === 'name-mapping') return 'name-mapping'
  return null
}

function setTab(tab: PageTab) {
  // 名称映射与规范模型同属平台运维面（后端 name-mapping 写面 super-only、
  // 读面对非管理员无业务意义 ⇒ 2026-11-27 轮与非管理员一起拦在页签层）。
  if (tab !== 'catalog' && !isPlatformOps.value) return
  activeTab.value = tab
  const nextQuery = { ...route.query }
  if (tab === 'canonical') delete nextQuery.tab
  else nextQuery.tab = tab
  router.replace({ path: '/models', query: nextQuery })
}

function syncTabFromRoute() {
  const fromQuery = tabFromQuery(route.query.tab)
  if (fromQuery && fromQuery !== 'catalog' && !isPlatformOps.value) {
    router.replace({ path: '/models', query: { tab: 'catalog' } })
    activeTab.value = 'catalog'
    return
  }
  if (fromQuery) {
    activeTab.value = fromQuery
    return
  }
  activeTab.value = isPlatformOps.value ? 'canonical' : 'catalog'
}

watch(() => route.query.tab, syncTabFromRoute)

// ★ 2026-11-27 非管理员菜单轮：写守卫从「非 default 租户只读」扩为
//   「非 super 一律只读」—— 菜单本轮对普通 user 放开（只读查询，
//   owner 指令「不能够修改，只能查询」）；后端写闸
//   RequireSuperAdminForWrite 已收严为非 super 拦写，本守卫是体验层前置。
const readOnly = computed(() => !isSuperAdmin())

type ModelStatus = 'active' | 'disabled' | 'deprecated' | 'hidden'

const models = ref<ModelCanonical[]>([])
const families = ref<ModelFamily[]>([])
const providers = ref<Provider[]>([])
const namespaces = ref<TagNamespaceGroup[]>([])
const loading = ref(false)
const error = ref('')
const pickedModel = ref('')
const textSearch = ref('')
const searchStub = ref('')
const activeTags = ref<string[]>([])
const statusFilter = ref('')
const editingId = ref<number | null>(null)
const editTags = ref<string[]>([])
const detail = ref<ModelDetail | null>(null)
const detailLoading = ref(false)
const editInfo = ref({ display_name: '', family: '', modality: 'text', context_window: '', parameters_b: '', notes: '', status: 'active' as ModelStatus, disabled_reason: '' })
const newAlias = ref({ raw_name: '', surface: '', quantization: '', notes: '' })
const bulkAliasText = ref('')
const bulkAliasProfiles = ref('')
const creating = ref(false)
const discovering = ref(false)
const discoverResult = ref<DiscoverModelsResult | null>(null)
const discoverRun = ref<ModelDiscoveryRun | null>(null)
const discoverMessage = ref('')
const showDiscoveryCard = ref(false)
const showCreateModal = ref(false)
const showFeaturedDrawer = ref(false)
const featuredArray = ref<string[]>([])
const featuredLoading = ref(false)
const featuredSaving = ref(false)
// 审计 R3#10：操作反馈条统一走 useActionMessage。
const {
  message: featuredMessage,
  error: featuredError,
  notifySuccess: notifyFeaturedOk,
  notifyError: notifyFeaturedErr,
  clear: clearFeaturedMsg,
} = useActionMessage()
const featuredRecommendPreview = ref<FeaturedModel[]>([])
const featuredRecommendLoading = ref(false)
const featuredRecommendMessage = ref('')
const createForm = ref({ canonical_name: '', display_name: '', family: '', modality: 'text', context_window: '', parameters_b: '', aliases: '', notes: '' })
const showNamespaceFilters = ref(false)

// Model Name Mapping state
const nameMappings = ref<ModelNameMapping[]>([])
const nameMappingsTotal = ref(0)
const nameMappingsPage = ref(1)
const nameMappingsPageSize = ref(50)
const nameMappingsLoading = ref(false)
const {
  message: nameMappingsMessage,
  error: nameMappingsError,
  notifySuccess: notifyNameMappingsOk,
  notifyError: notifyNameMappingsErr,
  clearError: clearNameMappingsError,
} = useActionMessage()
const nameMappingsSearch = ref('')
const showNameMappingModal = ref(false)
const editingNameMapping = ref<ModelNameMapping | null>(null)
const nameMappingForm = ref({ raw_model_name: '', standardized_name: '', description: '' })
const nameMappingSaving = ref(false)
const nameMappingMessage = ref('')

// 新增：厂商和模型选择
const selectedVendor = ref('')
const selectedCanonical = ref('')

// 模型清单默认只显示「常用模型」（featured_models ∪ 最近使用/近7天用量 Top-N，
// 即 /api/routing/available-models 的 popular 口径），其余不常用模型默认隐藏，
// 可通过按钮手工展开。加载失败或常用集合为空时退化为全量显示，不隐藏任何模型。
const commonModelNames = ref<string[]>([])
const showAllModels = ref(false)

const statuses: ModelStatus[] = ['active', 'disabled', 'deprecated', 'hidden']
const modalities = ['text', 'vision', 'audio', 'multimodal', 'embedding']
const singleSelectNamespaces = computed(() => new Set([t('models.colFamily'), 'generation', t('models.colModality'), 'series', 'variant', 'version']))

const modelStatusOptions = [
  { value: 'active', label: 'active' },
  { value: 'disabled', label: 'disabled' },
  { value: 'deprecated', label: 'deprecated' },
  { value: 'hidden', label: 'hidden' },
]

function modelVendorName(model: ModelCanonical): string {
  return resolveVendor(
    model.canonical_name,
    model.family,
    model.vendor ?? families.value.find((f) => f.id === model.family)?.vendor,
  )
}

function matchesVendor(model: ModelCanonical, vendor: string): boolean {
  if (!vendor) return true
  return modelVendorName(model) === vendor
}

function matchesSearch(model: ModelCanonical, _query: string): boolean {
  return matchesModelCatalogSearch(
    model.canonical_name,
    model.display_name ?? '',
    modelVendorName(model),
    pickedModel.value,
    textSearch.value,
    [model.family ?? '', ...normalizeTags(model.tags)],
  )
}

const {
  filterItems: filterModels,
  filtered,
  namespaceOptions,
  tagNamespace,
  toggleTag: toggleNamespaceTag,
} = useDynamicNamespaceFilters<ModelCanonical>({
  items: models,
  namespaceGroups: namespaces,
  activeTags,
  search: searchStub,
  vendor: selectedVendor,
  getTags: (model) => normalizeTags(model.tags),
  getFamily: (model) => model.family ?? null,
  matchesSearch,
  matchesVendor,
  singleSelectNamespaces: singleSelectNamespaces.value,
})

const modelScope = computed(() =>
  splitModelsByCommonScope(filtered.value, commonModelNames.value, showAllModels.value),
)
const commonScopeActive = computed(() => modelScope.value.scopeActive)
const visibleModels = computed(() => modelScope.value.visible)
const commonFilteredCount = computed(() => modelScope.value.commonCount)
const hiddenModelCount = computed(() => modelScope.value.hiddenCount)

// 计算厂商列表
const vendors = computed(() => {
  const vendorSet = new Set<string>()
  const base = filterModels(models.value, { tags: activeTags.value })
  base.forEach((model) => vendorSet.add(modelVendorName(model)))
  if (selectedVendor.value) vendorSet.add(selectedVendor.value)
  return Array.from(vendorSet).sort((a, b) => a.localeCompare(b, 'zh-CN'))
})

const familyOptions = computed(() => {
  const base = filterModels(models.value, { vendor: selectedVendor.value })
  const counts = new Map<string, number>()
  base.forEach((model) => {
    if (!model.family) return
    counts.set(model.family, (counts.get(model.family) ?? 0) + 1)
  })
  return families.value
    .filter((family) => counts.has(family.id) || activeTags.value.includes(`family:${family.id}`))
    .map((family) => ({ ...family, count: counts.get(family.id) ?? 0 }))
    .sort((a, b) => (b.count - a.count) || a.id.localeCompare(b.id))
})

const selectedFamily = computed(() => {
  const tag = activeTags.value.find((item) => item.startsWith('family:'))
  return tag ? tag.slice('family:'.length) : ''
})

function setFamilyFilter(familyId: string) {
  const familyTag = `family:${familyId}`
  if (activeTags.value.includes(familyTag)) {
    activeTags.value = activeTags.value.filter((tag) => tag !== familyTag)
    return
  }
  activeTags.value = [
    ...activeTags.value.filter((tag) => !tag.startsWith('family:')),
    familyTag,
  ]
}

// 根据选择的规范模型获取详情和供应商信息
const selectedModelDetail = ref<ModelDetail | null>(null)
const loadingDetail = ref(false)

// 获取供应商信息
// 筛选元数据（供应商 / 标签命名空间 / 模型家族）的加载状态。
//
// 2026-10-03：这三处原本都是 `catch (e) { /* ignore */ }`。它们失败后页面
// 不会说「加载失败」，而是把筛选下拉渲染成**空**——
//   · families 空 ⇒ 家族筛选只有「全部」，且 modelVendorName 退化成无 vendor，
//     列表里 vendor 列跟着变空；
//   · namespaces 空 ⇒ 标签筛选整体消失。
// 用户看到的是「这些筛选项不存在」，而真相是「没加载出来」。
// 与 T1 的降级判据同源：不能把「不知道」渲染成「没有」。
const filterMetaError = ref('')

async function loadProviders() {
  try {
    providers.value = await getProviders()
  } catch (e: unknown) {
    providers.value = []
    filterMetaError.value = e instanceof Error && e.message
      ? e.message
      : t('models.error.providersLoadFailed')
  }
}

async function loadTags() {
  try {
    const r = await listTags()
    namespaces.value = r.namespaces
  } catch (e: unknown) {
    namespaces.value = []
    filterMetaError.value = e instanceof Error && e.message
      ? e.message
      : t('models.error.tagsLoadFailed')
  }
}

async function loadFamilies() {
  try {
    const r = await listModelFamilies()
    families.value = r.items
  } catch (e: unknown) {
    families.value = []
    filterMetaError.value = e instanceof Error && e.message
      ? e.message
      : t('models.error.familiesLoadFailed')
  }
}

async function loadModels() {
  loading.value = true
  error.value = ''
  try {
    const r = await listModels({ status: statusFilter.value || undefined })
    models.value = r.items
  } catch (e: unknown) {
    error.value = surfaceError(e, { key: 'models.error.loadFailed' })
  } finally {
    loading.value = false
  }
}

async function loadCommonModelScope() {
  try {
    const r = await getAvailableModels()
    commonModelNames.value = buildCommonModelNameSet(r.popular)
  } catch {
    // 常用范围取不到 ≠ 没有常用模型 ⇒ 不隐藏任何模型，保持全量可用。
    commonModelNames.value = []
  }
}

// ── Model Name Mapping ─────────────────────────────────────────────────

async function loadNameMappings() {
  nameMappingsLoading.value = true
  clearNameMappingsError()
  try {
    const r = await listModelNameMappings({
      page: nameMappingsPage.value,
      page_size: nameMappingsPageSize.value,
      search: nameMappingsSearch.value || undefined,
    })
    nameMappings.value = r.items
    nameMappingsTotal.value = r.total
  } catch (e: unknown) {
    notifyNameMappingsErr(surfaceError(e, { key: 'common.feedback.loadFailed' }))
  } finally {
    nameMappingsLoading.value = false
  }
}

async function syncNameMappings() {
  try {
    const r = await syncModelNameMappings()
    notifyNameMappingsOk(`同步完成：从 provider_models 导入了 ${r.provider_models} 条映射`)
    await loadNameMappings()
  } catch (e: unknown) {
    notifyNameMappingsErr(surfaceError(e, { key: 'models.error.syncFailed' }))
  }
}

function openNameMappingModal(mapping?: ModelNameMapping) {
  if (mapping) {
    editingNameMapping.value = mapping
    nameMappingForm.value = {
      raw_model_name: mapping.raw_model_name,
      standardized_name: mapping.standardized_name,
      description: mapping.description || '',
    }
  } else {
    editingNameMapping.value = null
    nameMappingForm.value = { raw_model_name: '', standardized_name: '', description: '' }
  }
  showNameMappingModal.value = true
}

function closeNameMappingModal() {
  showNameMappingModal.value = false
  editingNameMapping.value = null
  nameMappingForm.value = { raw_model_name: '', standardized_name: '', description: '' }
}

async function saveNameMapping() {
  if (!nameMappingForm.value.raw_model_name.trim() || !nameMappingForm.value.standardized_name.trim()) {
    notifyNameMappingsErr(t('models.error.nameRequired'))
    return
  }
  nameMappingSaving.value = true
  clearNameMappingsError()
  try {
    if (editingNameMapping.value) {
      await updateModelNameMapping(editingNameMapping.value.id, {
        standardized_name: nameMappingForm.value.standardized_name,
        description: nameMappingForm.value.description || undefined,
      })
    } else {
      await createModelNameMapping({
        raw_model_name: nameMappingForm.value.raw_model_name,
        standardized_name: nameMappingForm.value.standardized_name,
        description: nameMappingForm.value.description || undefined,
      })
    }
    closeNameMappingModal()
    await loadNameMappings()
  } catch (e: unknown) {
    notifyNameMappingsErr(surfaceError(e, { key: 'common.feedback.saveFailed' }))
  } finally {
    nameMappingSaving.value = false
  }
}

async function removeNameMapping(id: number) {
  if (!(await confirmDialog(t('models.nameMappingDeleteConfirm')))) return
  try {
    await deleteModelNameMapping(id)
    await loadNameMappings()
  } catch (e: unknown) {
    notifyNameMappingsErr(surfaceError(e, { key: 'common.feedback.deleteFailed' }))
  }
}

async function reloadAll() {
  // 平台运维视角才加载 canonical 面专属数据（模型/标签/家族/供应商）；
  // 非管理员落「提供商目录」页签，只发 catalog 元数据请求。
  // （2026-11-27 轮：/api/routing/featured 等超管面请求非管理员不发。）
  if (!isPlatformOps.value) {
    loading.value = false
    return
  }
  await Promise.all([loadTags(), loadFamilies(), loadModels(), loadProviders(), loadCommonModelScope()])
}

function toggleTag(t: string) {
  toggleNamespaceTag(t)
}

function clearFilters() {
  const shouldReload = Boolean(statusFilter.value)
  activeTags.value = []
  statusFilter.value = ''
  selectedVendor.value = ''
  selectedCanonical.value = ''
  selectedModelDetail.value = null
  pickedModel.value = ''
  textSearch.value = ''
  if (shouldReload) loadModels()
}

function onStatusFilterChange(status: string) {
  statusFilter.value = status
  loadModels()
}

function removeTag(tag: string) {
  if (!activeTags.value.includes(tag)) return
  activeTags.value = activeTags.value.filter((item) => item !== tag)
}

function clearStatusFilter() {
  if (!statusFilter.value) return
  statusFilter.value = ''
  loadModels()
}

function clearVendorFilter() {
  selectedVendor.value = ''
}

function clearSearchFilter() {
  pickedModel.value = ''
  textSearch.value = ''
}

const activeFilterChips = useFilterChips(() => [
  statusFilter.value ? {
    key: `status:${statusFilter.value}`,
    label: `状态: ${statusFilter.value}`,
    onRemove: clearStatusFilter,
    className: 'badge-gray',
  } : null,
  selectedVendor.value ? {
    key: `vendor:${selectedVendor.value}`,
    label: `厂商: ${selectedVendor.value}`,
    onRemove: clearVendorFilter,
    className: 'badge-gray',
  } : null,
  pickedModel.value.trim() || textSearch.value.trim() ? {
    key: `search:${pickedModel.value}:${textSearch.value}`,
    label: `模型: ${pickedModel.value || textSearch.value.trim()}`,
    onRemove: clearSearchFilter,
    className: 'badge-gray',
  } : null,
  ...activeTags.value.map((tag) => ({
    key: `tag:${tag}`,
    label: tag,
    onRemove: () => removeTag(tag),
    className: tagBadgeClass(tag),
  })),
])

const namespaceTagCount = computed(() =>
  namespaceOptions.value.reduce((total, group) => total + group.tags.length, 0)
)

function beginEditTags(m: ModelCanonical) {
  editingId.value = m.id
  editTags.value = [...m.tags]
}

async function saveTags(m: ModelCanonical) {
  try {
    const updated = await patchModelTags(m.id, editTags.value)
    Object.assign(m, updated)
    if (detail.value?.id === m.id) Object.assign(detail.value, updated)
    editingId.value = null
    await loadTags()
  } catch (e: unknown) {
    error.value = surfaceError(e, { key: 'models.error.saveFailed' })
  }
}

async function doReset(m: ModelCanonical) {
  try {
    const updated = await resetModelTags(m.id)
    Object.assign(m, updated)
    if (detail.value?.id === m.id) Object.assign(detail.value, updated)
    if (editingId.value === m.id) editTags.value = [...updated.tags]
    await loadTags()
  } catch (e: unknown) {
    error.value = surfaceError(e, { key: 'models.error.resetFailed' })
  }
}

async function openDetail(m: ModelCanonical) {
  detailLoading.value = true
  error.value = ''
  selectedCanonical.value = m.canonical_name
  try {
    detail.value = await getModel(m.id)
    selectedModelDetail.value = detail.value
    editInfo.value = {
      display_name: detail.value.display_name || detail.value.canonical_name,
      family: detail.value.family || '',
      modality: detail.value.modality,
      context_window: detail.value.context_window == null ? '' : String(detail.value.context_window),
      parameters_b: detail.value.parameters_b == null ? '' : String(detail.value.parameters_b),
      notes: detail.value.notes || '',
      status: detail.value.status,
      disabled_reason: detail.value.disabled_reason || '',
    }
    newAlias.value = { raw_name: '', surface: '', quantization: '', notes: '' }
  } catch (e: unknown) {
    error.value = surfaceError(e, { key: 'models.error.loadDetailFailed' })
  } finally {
    detailLoading.value = false
  }
}

async function saveInfo() {
  if (!detail.value) return
  const updated = await updateModel(detail.value.id, {
    display_name: editInfo.value.display_name || null,
    family: editInfo.value.family || null,
    modality: editInfo.value.modality,
    context_window: editInfo.value.context_window ? Number(editInfo.value.context_window) : null,
    parameters_b: editInfo.value.parameters_b ? Number(editInfo.value.parameters_b) : null,
    notes: editInfo.value.notes || null,
    status: editInfo.value.status,
    disabled_reason: editInfo.value.disabled_reason || null,
  })
  Object.assign(detail.value, updated)
  const row = models.value.find((m) => m.id === updated.id)
  if (row) Object.assign(row, updated)
  await Promise.all([loadFamilies(), loadTags()])
}

async function toggleModelStatus(m: ModelCanonical) {
  const next: ModelStatus = m.status === 'active' ? 'disabled' : 'active'
  const updated = await updateModel(m.id, {
    status: next,
    disabled_reason: next === 'disabled' ? 'manual disable from admin UI' : null,
  })
  Object.assign(m, updated)
  if (detail.value?.id === m.id) Object.assign(detail.value, updated)
  await loadTags()
}

async function bulkImportAliases() {
  if (!detail.value || !bulkAliasText.value.trim()) return
  const raw_names = bulkAliasText.value.split('\n').map((x) => x.trim()).filter(Boolean)
  const profiles = bulkAliasProfiles.value
    .split(',')
    .map((x) => x.trim())
    .filter(Boolean)
  await createModelAliasesBulk(detail.value.id, {
    raw_names,
    client_profiles: profiles.length ? profiles : null,
    notes: 'agent terminal bulk import',
  })
  bulkAliasText.value = ''
  await openDetail(models.value.find((m) => m.id === detail.value!.id)!)
  await loadModels()
}

async function addAlias() {
  if (!detail.value || !newAlias.value.raw_name.trim()) return
  const created = await createModelAlias(detail.value.id, {
    raw_name: newAlias.value.raw_name.trim(),
    surface: newAlias.value.surface || null,
    quantization: newAlias.value.quantization || null,
    notes: newAlias.value.notes || null,
  })
  detail.value.aliases = [...detail.value.aliases, created]
  newAlias.value = { raw_name: '', surface: '', quantization: '', notes: '' }
  await loadModels()
}

async function setAliasStatus(aliasId: number, status: ModelStatus) {
  if (!detail.value) return
  const updated = await updateModelAlias(detail.value.id, aliasId, { status })
  const idx = detail.value.aliases.findIndex((a) => a.id === aliasId)
  if (idx >= 0) detail.value.aliases[idx] = updated
  await loadModels()
}

async function submitCreate() {
  creating.value = true
  error.value = ''
  try {
    const aliases = createForm.value.aliases.split('\n').map((x) => x.trim()).filter(Boolean)
    const created = await createModel({
      canonical_name: createForm.value.canonical_name.trim(),
      display_name: createForm.value.display_name || null,
      family: createForm.value.family || null,
      modality: createForm.value.modality,
      context_window: createForm.value.context_window ? Number(createForm.value.context_window) : null,
      parameters_b: createForm.value.parameters_b ? Number(createForm.value.parameters_b) : null,
      aliases,
      notes: createForm.value.notes || null,
    })
    createForm.value = { canonical_name: '', display_name: '', family: '', modality: 'text', context_window: '', parameters_b: '', aliases: '', notes: '' }
    showCreateModal.value = false
    await reloadAll()
    const row = models.value.find((m) => m.id === created.id)
    if (row) await openDetail(row)
  } catch (e: unknown) {
    error.value = surfaceError(e, { key: 'models.createFailed' })
  } finally {
    creating.value = false
  }
}

async function runDiscovery() {
  discovering.value = true
  discoverResult.value = null
  discoverMessage.value = ''
  error.value = ''
  try {
    const started = await discoverModels({ use_manifest_fallback: true, force: true })
    discoverRun.value = started.run
    showDiscoveryCard.value = true
    discoverMessage.value = started.reason === 'already_running' ? t('models.alreadyRunning') : t('models.started')
    await pollDiscovery(started.run.id)
  } catch (e: unknown) {
    error.value = surfaceError(e, { key: 'models.discoverFailed' })
  } finally {
    discovering.value = false
  }
}

async function pollDiscovery(runId?: number) {
  for (;;) {
    const status = await getModelDiscoveryStatus()
    discoverRun.value = status.running || status.latest
    const latest = status.latest
    if (latest?.summary) discoverResult.value = latest.summary
    if (!status.running || (runId && latest?.id === runId && latest.status !== 'running')) {
      if (latest?.status === 'failed') error.value = latest.error || t('models.discovery.failed')
      if (latest?.status === 'succeeded') {
        discoverMessage.value = t('models.discovery.completed')
        await reloadAll()
        window.dispatchEvent(new CustomEvent('llm-gateway:models-updated'))
      }
      refreshDiscoveryCardVisibility()
      return
    }
    await new Promise((resolve) => window.setTimeout(resolve, 3000))
  }
}

function discoveryHasStats(result: DiscoverModelsResult | null | undefined): boolean {
  if (!result) return false
  return (
    (result.credentials_scanned ?? 0) > 0 ||
    (result.models_seen ?? 0) > 0 ||
    (result.offers_upserted ?? 0) > 0 ||
    (result.credentials_failed ?? 0) > 0
  )
}

function refreshDiscoveryCardVisibility() {
  if (discovering.value) {
    showDiscoveryCard.value = true
    return
  }
  const run = discoverRun.value
  const result = discoverResult.value
  if (discoveryHasStats(result)) {
    showDiscoveryCard.value = true
    return
  }
  if (run && (run.status === 'succeeded' || run.status === 'failed')) {
    showDiscoveryCard.value = true
    return
  }
  if (run?.status === 'running' && run.trigger === 'manual') {
    showDiscoveryCard.value = true
    return
  }
  showDiscoveryCard.value = false
}

// 发现任务状态的加载错误。与 filterMetaError 分开：两者互不覆盖，
// 同一时刻可能只失败一个，合到一个 ref 会让后到的把先到的抹掉。
const discoveryStatusError = ref('')

async function loadDiscoveryStatus() {
  discoveryStatusError.value = ''
  try {
    const status = await getModelDiscoveryStatus()
    if (status.running?.trigger === 'manual') {
      discoverRun.value = status.running
      if (status.running.summary) discoverResult.value = status.running.summary
      discovering.value = true
      discoverMessage.value = t('models.discovery.runningInBackground')
      showDiscoveryCard.value = true
      await pollDiscovery(status.running.id)
      return
    }
    discoverRun.value = status.latest
    if (status.latest?.summary) discoverResult.value = status.latest.summary
    if (status.running?.trigger === 'scheduled') {
      discoverMessage.value = ''
    }
    refreshDiscoveryCardVisibility()
  } catch (e: unknown) {
    // 原来 `catch (e) { /* ignore */ }`：失败后用户看不到「有任务在跑」，
    // 发现卡也就按 refreshDiscoveryCardVisibility 的空数据分支收起。
    // 「没在跑」与「不知道有没有在跑」在这一页完全同形。
    discoveryStatusError.value = e instanceof Error && e.message
      ? e.message
      : t('models.error.discoveryStatusLoadFailed')
  }
}

async function openFeaturedDrawer() {
  showFeaturedDrawer.value = true
  clearFeaturedMsg()
  featuredRecommendPreview.value = []
  featuredRecommendMessage.value = ''
  try {
    featuredLoading.value = true
    const r = await getFeatured()
    featuredArray.value = (r.featured_models || []).slice()
  } catch (e: unknown) {
    notifyFeaturedErr(surfaceError(e, { key: 'models.loadFeaturedFailed' }))
    featuredArray.value = []
  } finally {
    featuredLoading.value = false
  }
}

function closeFeaturedDrawer() {
  showFeaturedDrawer.value = false
  clearFeaturedMsg()
  featuredRecommendPreview.value = []
  featuredRecommendMessage.value = ''
}

async function saveFeatured() {
  featuredSaving.value = true
  clearFeaturedMsg()
  try {
    const list = featuredArray.value.map((s) => s.trim()).filter(Boolean)
    const r = await patchFeatured(list)
    featuredArray.value = (r.featured_models || []).slice()
    notifyFeaturedOk(`特色模型已更新（${list.length}）`)
  } catch (e: unknown) {
    notifyFeaturedErr(surfaceError(e, { key: 'models.saveFailed' }))
  } finally {
    featuredSaving.value = false
  }
}

async function previewRecommendedFeatured() {
  featuredRecommendLoading.value = true
  featuredRecommendMessage.value = ''
  try {
    const r = await getFeaturedModelsDynamic()
    const list: FeaturedModel[] = (r.models ?? []).filter((m) => m.name)
    featuredRecommendPreview.value = list
    if (list.length === 0) {
      featuredRecommendMessage.value = t('models.noRecommend')
    } else {
      const tagged = list.map((m) => `${m.name}${m.count > 0 ? ` (${m.count})` : ''}`)
      featuredRecommendMessage.value = `已加载 ${list.length} 个推荐：${tagged.slice(0, 5).join('、')}${list.length > 5 ? '…' : ''}`
    }
  } catch (e: unknown) {
    featuredRecommendMessage.value = surfaceError(e, { key: 'models.recommendLoadFailed' })
    featuredRecommendPreview.value = []
  } finally {
    featuredRecommendLoading.value = false
  }
}

function adoptRecommendedFeatured() {
  if (featuredRecommendPreview.value.length === 0) return
  const recommended = featuredRecommendPreview.value.map((m) => m.name)
  const merged = Array.from(new Set([...featuredArray.value, ...recommended]))
  featuredArray.value = merged
  featuredRecommendMessage.value = `已将 ${recommended.length} 个推荐合并到下方（总 ${merged.length}），点击「保存特色模型」生效`
}

function tagBadgeClass(tag: string): string {
  if (tag.startsWith('cap:')) return 'badge-blue'
  if (tag.startsWith('family:')) return 'badge-green'
  if (tag.startsWith('series:')) return 'badge-green'
  if (tag.startsWith('generation:')) return 'badge-blue'
  if (tag.startsWith('variant:')) return 'badge-purple'
  if (tag.startsWith('modality:')) return 'badge-yellow'
  if (tag.startsWith('user:')) return 'badge-gray'
  return 'badge-gray'
}

function statusBadgeClass(status: string): string {
  if (status === 'active') return 'badge-green'
  if (status === 'disabled') return 'badge-red'
  if (status === 'deprecated') return 'badge-yellow'
  return 'badge-gray'
}

function healthBadgeClass(status: string | null | undefined): string {
  if (status === 'healthy') return 'badge-green'
  if (status === 'warning') return 'badge-yellow'
  if (status === 'unreachable') return 'badge-red'
  return 'badge-gray'
}

function healthLabel(status: string | null | undefined): string {
  if (status === 'healthy') return t('models.healthy')
  if (status === 'warning') return t('models.warning')
  if (status === 'unreachable') return t('models.unreachable')
  return t('models.unknown')
}

onMounted(async () => {
  syncTabFromRoute()
  await reloadAll()
})

watch(activeTab, async (tab) => {
  // 懒加载只发生在平台运维视角（2026-11-27 轮：非管理员已拦在页签层，
  // 不会进入 canonical/name-mapping ⇒ 不发这两个面的专属请求）。
  if (!isPlatformOps.value) return
  if (tab === 'name-mapping' && nameMappings.value.length === 0) {
    await loadNameMappings()
  }
})
</script>

<template>
  <div>
    <PageHeader :title="t('models.page.title')">
      <template #actions>
      <div v-if="activeTab === 'canonical'" style="display:flex;gap:8px;align-items:center">
        <span class="badge badge-gray">{{ visibleModels.length }} / {{ filtered.length }} 个模型</span>
        <button v-if="!readOnly" class="btn btn-ghost btn-sm" @click="openFeaturedDrawer">
          ★ 特色模型
        </button>
        <button v-if="!readOnly" class="btn btn-primary btn-sm" @click="showCreateModal = true">
          新增模型
        </button>
        <button v-if="!readOnly" class="btn btn-ghost btn-sm" :disabled="discovering" @click="runDiscovery">
          {{ discovering ? t('models.discovering') : t('models.discover') }}
        </button>
      </div>
      <div v-if="activeTab === 'name-mapping'" style="display:flex;gap:8px;align-items:center">
        <button v-if="!readOnly" class="btn btn-primary btn-sm" @click="openNameMappingModal()">
          新增映射
        </button>
        <button v-if="!readOnly" class="btn btn-ghost btn-sm" @click="syncNameMappings">
          从 provider_models 同步
        </button>
        <input
          v-model="nameMappingsSearch"
          class="input input-sm"
          placeholder="搜索原始名称或标准名称..."
          style="width:220px"
          @input="() => { nameMappingsPage = 1; loadNameMappings() }"
        />
      </div>
      </template>
    </PageHeader>

    <div class="tab-bar" style="margin-bottom:16px">
      <button
        v-if="isPlatformOps"
        type="button"
        class="tab-btn"
        :class="{ active: activeTab === 'canonical' }"
        @click="setTab('canonical')"
      >
        规范模型 <span class="tab-count">{{ filtered.length }}</span>
      </button>
      <button
        type="button"
        class="tab-btn"
        :class="{ active: activeTab === 'catalog' }"
        @click="setTab('catalog')"
      >
        提供商目录
      </button>
      <button
        v-if="isPlatformOps"
        type="button"
        class="tab-btn"
        :class="{ active: activeTab === 'name-mapping' }"
        @click="setTab('name-mapping')"
      >
        名称映射 <span class="tab-count">{{ nameMappingsTotal }}</span>
      </button>
    </div>

    <CatalogPanel v-if="activeTab === 'catalog'" />

    <!-- Name Mapping Panel -->
    <div v-else-if="activeTab === 'name-mapping'" class="card">
      <div class="card-header">
        <h3>模型名称映射管理</h3>
      </div>
      <div class="card-body">
        <div v-if="nameMappingsLoading" style="text-align:center;padding:32px;color:var(--muted)">{{ $t('common.feedback.loading') }}</div>
        <div v-else-if="nameMappingsError" class="alert alert-error" style="margin-bottom:12px">{{ nameMappingsError }}</div>
        <div v-else-if="nameMappingsMessage" class="alert alert-success" style="margin-bottom:12px">{{ nameMappingsMessage }}</div>

        <table v-if="nameMappings.length > 0" class="table">
          <thead>
            <tr>
              <th>ID</th>
              <th>原始名称 (raw_model_name)</th>
              <th>标准名称 (standardized_name)</th>
              <th>{{ $t('common.description') }}</th>
              <th>自动生成</th>
              <th>更新时间</th>
              <th style="width:120px">{{ $t('common.actions') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="m in nameMappings" :key="m.id">
              <td>{{ m.id }}</td>
              <td><code>{{ m.raw_model_name }}</code></td>
              <td><code>{{ m.standardized_name }}</code></td>
              <td class="muted">{{ m.description || '-' }}</td>
              <td>
                <span :class="m.auto_generated ? 'badge badge-gray' : 'badge badge-green'">
                  {{ m.auto_generated ? $t('common.button.yes') : $t('common.button.no') }}
                </span>
              </td>
              <td class="muted small">{{ m.updated_at ? formatDateTime(m.updated_at, { locale: 'zh-CN' }) : '-' }}</td>
              <td>
                <button v-if="!readOnly && !m.auto_generated" class="btn btn-ghost btn-sm" @click="openNameMappingModal(m)">{{ $t('common.button.edit') }}</button>
                <button v-if="!readOnly && !m.auto_generated" class="btn btn-ghost btn-sm" style="color:var(--danger)" @click="removeNameMapping(m.id)">{{ $t('common.button.delete') }}</button>
              </td>
            </tr>
          </tbody>
        </table>
        <div v-else style="text-align:center;padding:32px;color:var(--muted)">
          暂无映射记录，点击"新增映射"或"从 provider_models 同步"添加
        </div>

        <!-- Pagination -->
        <div v-if="nameMappingsTotal > nameMappingsPageSize" style="margin-top:16px;display:flex;gap:8px;align-items:center">
          <button class="btn btn-ghost btn-sm" :disabled="nameMappingsPage <= 1" @click="nameMappingsPage--; loadNameMappings()">{{ $t('common.pagination.previous') }}</button>
          <span>第 {{ nameMappingsPage }} / {{ Math.ceil(nameMappingsTotal / nameMappingsPageSize) }} 页，共 {{ nameMappingsTotal }} 条</span>
          <button class="btn btn-ghost btn-sm" :disabled="nameMappingsPage >= Math.ceil(nameMappingsTotal / nameMappingsPageSize)" @click="nameMappingsPage++; loadNameMappings()">{{ $t('common.pagination.next') }}</button>
        </div>
      </div>
    </div>

    <template v-else>
    <div v-if="readOnly" class="alert alert-info" style="margin-bottom:12px">
      📖 您是只读视角。模型目录仅供查看，不能创建、编辑或删除模型。
    </div>

    <!-- 发现任务状态 -->
    <div v-if="showDiscoveryCard" class="card discovery-card">
      <div class="card-header"><h3>发现任务</h3></div>
      <div class="card-body">
        <div v-if="discoverRun" class="summary-row">
          <span
            class="badge"
            :class="discoverRun.status === 'succeeded' ? 'badge-green' : discoverRun.status === 'failed' ? 'badge-red' : (discovering ? 'badge-blue' : 'badge-gray')"
          >{{ discovering ? discoverRun.status : (discoverRun.status === 'running' ? t('models.idle') : discoverRun.status) }}</span>
          <span class="badge badge-gray">{{ discoverRun.trigger }}</span>
          <span class="muted small">#{{ discoverRun.id }} · {{ discoverMessage || (discovering ? t('models.running') : t('models.latest')) }}</span>
        </div>
        <div class="summary-row">
          <span class="badge badge-blue">凭据 {{ discoverResult?.credentials_succeeded ?? 0 }}/{{ discoverResult?.credentials_scanned ?? 0 }}</span>
          <span class="badge badge-green">模型 {{ discoverResult?.models_seen ?? 0 }}</span>
          <span class="badge badge-purple">offers {{ discoverResult?.offers_upserted ?? 0 }}</span>
          <span v-if="discoverResult?.credentials_failed" class="badge badge-yellow">失败 {{ discoverResult.credentials_failed }}</span>
        </div>
        <div class="summary-row" v-if="discoverResult">
          <span class="badge badge-green">正常 {{ discoverResult.healthy_credentials ?? 0 }}</span>
          <span class="badge badge-yellow">警示 {{ discoverResult.warning_credentials ?? 0 }}</span>
          <span class="badge badge-red">不可达 {{ discoverResult.unreachable_credentials ?? 0 }}</span>
        </div>
      </div>
    </div>

    <!-- 筛选区域 -->
    <div class="card filter-card" style="margin-bottom:12px">
      <div class="card-header">
        <div class="filter-heading">
          <h3>{{ $t('common.button.filter') }}</h3>
          <div v-if="namespaceOptions.length" class="filter-summary-row">
            <span class="muted small">标签维度 {{ namespaceOptions.length }} · 候选 {{ namespaceTagCount }}</span>
            <span v-if="activeTags.length" class="muted small">已选标签 {{ activeTags.length }}</span>
          </div>
        </div>
        <div class="filter-header-actions">
          <button
            v-if="namespaceOptions.length"
            class="btn btn-ghost btn-sm"
            @click="showNamespaceFilters = !showNamespaceFilters"
          >
            {{ showNamespaceFilters ? t('models.collapse') : t('models.expand') }}
          </button>
          <button v-if="activeTags.length || statusFilter || selectedVendor || pickedModel.trim() || textSearch.trim()" class="btn btn-ghost btn-sm" @click="clearFilters">{{ $t('common.terms.clear') }}</button>
        </div>
      </div>
      <div class="card-body">
        <ModelCatalogFilterBar
          v-model:picked-model="pickedModel"
          v-model:filter-vendor="selectedVendor"
          v-model:extra-filter="statusFilter"
          v-model:text-search="textSearch"
          :vendor-options="vendors"
          :count="filtered.length"
          picker-title="模型管理 · 标准模型筛选"
          picker-placeholder="选择标准模型…"
          status-label="全部状态"
          :status-options="modelStatusOptions"
          show-text-search
          text-search-placeholder="family / 标签…"
          :show-clear="false"
          @status-change="onStatusFilterChange"
        />

        <div v-if="familyOptions.length" class="family-quick-row">
          <span class="muted small">Family 快捷筛选</span>
          <button
            v-for="family in familyOptions.slice(0, 18)"
            :key="family.id"
            type="button"
            class="family-chip"
            :class="{ active: selectedFamily === family.id }"
            :title="`${family.vendor || t('models.familyVendorUnknown')} · ${family.id}`"
            @click="setFamilyFilter(family.id)"
          >
            <span>{{ family.vendor || family.display_name }}</span>
            <code>{{ family.id }}</code>
            <span class="cnt">{{ family.count }}</span>
          </button>
        </div>

        <ActiveFilterChips :chips="activeFilterChips" />

        <div v-if="showNamespaceFilters && namespaceOptions.length" class="namespace-panel">
          <div v-for="g in namespaceOptions" :key="g.namespace" class="ns-block">
            <div class="ns-label-row">
              <div class="ns-label">{{ g.namespace }}</div>
              <span class="badge badge-gray">{{ g.tags.length }}</span>
            </div>
            <div class="tag-list">
              <button
                v-for="tag in g.tags"
                :key="tag.tag"
                type="button"
                class="tag-chip"
                :class="{ active: activeTags.includes(tag.tag), disabled: tag.disabled, [tagBadgeClass(tag.tag)]: true }"
                @click="toggleTag(tag.tag)"
                :disabled="tag.disabled"
                :title="tag.disabled ? t('models.tagNoMatch') : `${tag.count} 个模型`"
              >
                {{ tag.tag }} <span class="cnt">{{ tag.count }}</span>
              </button>
            </div>
          </div>
        </div>
      </div>
    </div>

    <!-- 模型列表 -->
    <div class="card" style="margin-top:12px">
      <div class="card-header" style="display:flex;align-items:center;justify-content:space-between;gap:8px;flex-wrap:wrap">
        <h3>模型清单</h3>
        <div v-if="commonScopeActive" style="display:flex;align-items:center;gap:8px;flex-wrap:wrap">
          <span class="badge badge-gray">
            <template v-if="showAllModels">{{ t('models.listScope.allShown', { n: filtered.length }) }}</template>
            <template v-else-if="hiddenModelCount > 0">{{ t('models.listScope.hidden', { n: hiddenModelCount }) }}</template>
            <template v-else>{{ t('models.listScope.commonCount', { n: visibleModels.length }) }}</template>
          </span>
          <button
            v-if="hiddenModelCount > 0 || showAllModels"
            type="button"
            class="btn btn-ghost btn-sm"
            @click="showAllModels = !showAllModels"
          >
            {{ showAllModels ? t('models.listScope.onlyCommon', { n: commonFilteredCount }) : t('models.listScope.expandAll', { n: filtered.length }) }}
          </button>
        </div>
      </div>
      <div class="card-body">
        <div v-if="error" class="alert alert-error">{{ error }}</div>
        <!--
          筛选元数据加载失败与主列表失败是**两件事**：主列表照常可用，
          只是筛选范围未知。用 warning 措辞，且不说「没有筛选项」。
        -->
        <div v-if="filterMetaError" class="alert alert-warning" role="status">
          ⚠️ {{ t('models.error.filterMetaLoadFailed') }}（{{ filterMetaError }}）
        </div>
        <div v-if="discoveryStatusError" class="alert alert-warning" role="status">
          ⚠️ {{ t('models.error.discoveryStatusLoadFailed') }}（{{ discoveryStatusError }}）
        </div>
        <div v-if="loading" class="muted">{{ $t('common.feedback.loading') }}</div>
        <table v-else class="table">
          <thead>
            <tr>
              <th>规范名</th>
              <th>{{ $t('common.terms.displayName') }}</th>
              <th>厂商</th>
              <th>family</th>
              <th>{{ $t('common.terms.status') }}</th>
              <th>modality</th>
              <th>ctx</th>
              <th>标准智商</th>
              <th>aliases/offers</th>
              <th>{{ $t('common.actions') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-if="visibleModels.length === 0">
              <td colspan="10" style="text-align:center;color:var(--muted);padding:24px">
                {{ t('models.listScope.noMatch') }}
              </td>
            </tr>
            <tr v-for="m in visibleModels" :key="m.id" :class="{ mutedRow: m.status !== 'active' }">
              <td>
                <code>{{ m.canonical_name }}</code>
              </td>
              <td>{{ m.display_name || '-' }}</td>
              <td>{{ modelVendorName(m) }}</td>
              <td>{{ m.family || '-' }}</td>
              <td><span class="badge" :class="statusBadgeClass(m.status)">{{ m.status }}</span></td>
              <td>{{ m.modality }}</td>
              <td>{{ m.context_window ?? '-' }}</td>
              <td>{{ m.standard_iq != null ? Number(m.standard_iq).toFixed(1) : '-' }}</td>
              <td>{{ m.alias_count ?? 0 }} / {{ m.offer_count ?? 0 }}</td>
              <td style="white-space:nowrap">
                <button class="btn btn-ghost btn-sm" @click="openDetail(m)">查看详情</button>
                <button class="btn btn-ghost btn-sm" @click="toggleModelStatus(m)">{{ m.status === 'active' ? t('models.disable') : t('models.enable') }}</button>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>

    <!-- 特色模型抽屉 -->
    <AppDrawer
      v-model="showFeaturedDrawer"
      title="★ 特色模型 (Featured)"
      width="min(900px, 95vw)"
      @close="closeFeaturedDrawer"
    >
      <div class="drawer-body">
          <p class="muted small" style="margin-top:0">
            路由 v2 在「仅特色」筛选、ClientConfig 默认模型集等场景使用此列表。已存 <code>routing_policy.featured_models</code>，仅 <code>default</code> 租户生效。
          </p>

          <div v-if="featuredError" class="alert alert-error">{{ featuredError }}</div>
          <div v-if="featuredMessage" class="alert alert-success">{{ featuredMessage }}</div>

          <div v-if="featuredLoading" class="muted">{{ $t('common.feedback.loading') }}</div>
          <template v-else>
            <div class="featured-recommend-bar">
              <button class="btn btn-sm btn-ghost" :disabled="featuredRecommendLoading" @click="previewRecommendedFeatured">
                {{ featuredRecommendLoading ? t('models.loading') : t('models.recommendBtn') }}
              </button>
              <button
                v-if="featuredRecommendPreview.length"
                class="btn btn-sm btn-primary"
                @click="adoptRecommendedFeatured"
              >采用推荐到选择器</button>
              <span v-if="featuredRecommendMessage" class="featured-recommend-msg">{{ featuredRecommendMessage }}</span>
            </div>

            <div class="form-group">
              <label>特色模型列表（多选）</label>
              <ModelPicker
                v-model="featuredArray"
                mode="multi"
                placeholder="选择特色模型…"
                title="特色模型（多选）"
              />
            </div>

            <div class="drawer-actions">
              <button class="btn btn-primary" @click="saveFeatured" :disabled="featuredSaving">
                {{ featuredSaving ? t('models.savingFeatured') : t('models.saveFeatured') }}
              </button>
              <button class="btn btn-ghost" @click="closeFeaturedDrawer">{{ $t('common.close') }}</button>
            </div>
          </template>
      </div>
    </AppDrawer>

    <!-- 模型详情弹层 → ui/AppDrawer（2026-09-13 P3） -->
    <AppDrawer
      v-if="detail"
      :model-value="true"
      :title="detail.canonical_name"
      width="min(900px, 95vw)"
      @update:model-value="(v: boolean) => { if (!v) detail = null }"
      @close="detail = null"
    >
      <div class="drawer-body">
          <div v-if="detailLoading" class="muted">{{ $t('common.feedback.loading') }}</div>

          <!-- 基础信息 -->
          <div class="section">
            <h4>基础信息</h4>
            <div class="form-grid">
              <div class="form-group">
                <label>{{ $t('common.terms.displayName') }}</label>
                <input v-model="editInfo.display_name" class="input" :placeholder="$t('common.terms.displayName')" />
              </div>
              <div class="form-group">
                <label>厂商/Family</label>
                <select v-model="editInfo.family" class="input">
                  <option value="">无 family</option>
                  <option v-for="f in families" :key="f.id" :value="f.id">{{ f.vendor ? f.vendor + ' - ' : '' }}{{ f.display_name }} · {{ f.id }}</option>
                </select>
              </div>
              <div class="form-group">
                <label>{{ $t('common.terms.status') }}</label>
                <select v-model="editInfo.status" class="input">
                  <option v-for="s in statuses" :key="s" :value="s">{{ s }}</option>
                </select>
              </div>
              <div class="form-group">
                <label>{{ $t('common.terms.modality') }}</label>
                <select v-model="editInfo.modality" class="input">
                  <option v-for="m in modalities" :key="m" :value="m">{{ m }}</option>
                </select>
              </div>
              <div class="form-group">
                <label>Context Window</label>
                <input v-model="editInfo.context_window" class="input" placeholder="如 128000" />
                <span class="help-text">模型支持的上下文窗口大小（token 数）</span>
              </div>
              <div class="form-group">
                <label>参数量 (B)</label>
                <input v-model="editInfo.parameters_b" class="input" placeholder="如 70" />
                <span class="help-text">模型参数量，单位为 B（Billion），如 7 表示 7B</span>
              </div>
              <div class="form-group span-2">
                <label>禁用/弃用原因</label>
                <input v-model="editInfo.disabled_reason" class="input" placeholder="禁用/弃用原因" />
              </div>
              <div class="form-group span-2">
                <label>{{ $t('common.terms.remark') }}</label>
                <textarea v-model="editInfo.notes" class="input" rows="2" :placeholder="$t('common.terms.remark')" />
              </div>
              <div class="form-group">
                <button class="btn btn-primary" @click="saveInfo">保存基础信息</button>
              </div>
            </div>
          </div>

          <!-- Aliases 部分 -->
          <div class="section">
            <h4>供应商模型名称 (Aliases)</h4>
            <p class="help-text">Aliases 是供应商实际使用的模型名称。一个标准模型可以有多个别名，用于映射不同供应商或客户端使用的不同名称。</p>

            <div class="alias-add">
              <div class="form-group">
                <label>Raw Model Name</label>
                <input v-model="newAlias.raw_name" class="input" placeholder="供应商实际模型名" />
                <span class="help-text">供应商返回的原始模型名称，如 gpt-4o-2024-08-06</span>
              </div>
              <div class="form-group">
                <label>Surface Name</label>
                <input v-model="newAlias.surface" class="input" placeholder="客户端显示名称" />
                <span class="help-text">客户端看到的友好名称，可选</span>
              </div>
              <div class="form-group">
                <label>Quantization</label>
                <input v-model="newAlias.quantization" class="input" placeholder="如 fp16, int4" />
                <span class="help-text">量化方式，可选</span>
              </div>
              <div class="form-group">
                <label>{{ $t('common.terms.remark') }}</label>
                <input v-model="newAlias.notes" class="input" :placeholder="$t('common.terms.remark')" />
              </div>
              <div class="form-group" style="align-self:end">
                <button class="btn btn-primary btn-sm" @click="addAlias">新增 alias</button>
              </div>
            </div>

            <div style="margin:12px 0">
              <div style="font-size:12px;color:var(--muted);margin-bottom:4px">批量导入（每行一个供应商模型名）</div>
              <textarea v-model="bulkAliasText" class="input" rows="4" placeholder="gpt-4o&#10;claude-sonnet-4&#10;gemini-pro" />
              <input v-model="bulkAliasProfiles" class="input" style="margin-top:4px" placeholder="client profiles 逗号分隔，如 cursor,roocode" />
              <button class="btn btn-ghost btn-sm" style="margin-top:4px" @click="bulkImportAliases">批量导入 alias</button>
            </div>

            <table class="table alias-table">
              <thead><tr><th>Raw Name</th><th>Surface</th><th>Quant</th><th>{{ $t('common.terms.status') }}</th><th>{{ $t('common.terms.remark') }}</th><th>{{ $t('common.actions') }}</th></tr></thead>
              <tbody>
                <tr v-for="a in detail.aliases" :key="a.id" :class="{ mutedRow: a.status !== 'active' }">
                  <td><code>{{ a.raw_name }}</code></td>
                  <td>{{ a.surface || '-' }}</td>
                  <td>{{ a.quantization || '-' }}</td>
                  <td><span class="badge" :class="statusBadgeClass(a.status)">{{ a.status }}</span></td>
                  <td>{{ a.notes || '-' }}</td>
                  <td>
                    <button class="btn btn-ghost btn-sm" @click="setAliasStatus(a.id, a.status === 'active' ? 'disabled' : 'active')">
                      {{ a.status === 'active' ? t('models.disable') : t('models.enable') }}
                    </button>
                  </td>
                </tr>
              </tbody>
            </table>
          </div>

          <!-- 供应商信息 -->
          <div class="section">
            <h4>供应商模型与凭据信息</h4>
            <p class="help-text">显示该标准模型对应的所有供应商模型和凭据信息，包括价格、成功率、延迟等。</p>

            <div v-if="detail.offers && detail.offers.length > 0">
              <table class="table offers-table">
                <thead>
                  <tr>
                    <th>{{ $t('common.terms.provider') }}</th>
                    <th>{{ $t('common.credentialFallback') }}</th>
                    <th>原始模型名</th>
                    <th>{{ $t('common.terms.standardName') }}</th>
                    <th>输入价格</th>
                    <th>输出价格</th>
                    <th>{{ $t('common.terms.successRate') }}</th>
                    <th>P95{{ $t('common.terms.latency') }}</th>
                    <th>健康状态</th>
                    <th>{{ $t('common.terms.status') }}</th>
                  </tr>
                </thead>
                <tbody>
                  <tr v-for="offer in detail.offers" :key="`${offer.provider_id}-${offer.credential_id}-${offer.raw_model_name}`">
                    <td>
                      <div class="provider-cell">
                        <span class="provider-name">{{ offer.provider_name }}</span>
                        <span class="badge badge-gray">{{ offer.catalog_code }}</span>
                      </div>
                    </td>
                    <td>
                      <div class="credential-cell">
                        <span>{{ offer.credential_label || `#${offer.credential_id}` }}</span>
                        <span v-if="offer.concurrency_limit" class="muted small">并发: {{ offer.concurrency_limit }}</span>
                      </div>
                    </td>
                    <td><code>{{ offer.raw_model_name }}</code></td>
                    <td><code v-if="offer.standardized_name" style="color:var(--accent)">{{ offer.standardized_name }}</code><span v-else class="muted">—</span></td>
                    <td>{{ offer.input_price ? `¥${offer.input_price}/M` : '-' }}</td>
                    <td>{{ offer.output_price ? `¥${offer.output_price}/M` : '-' }}</td>
                    <td>
                      <span v-if="offer.success_rate !== null" :class="offer.success_rate >= 0.95 ? 'text-green' : offer.success_rate >= 0.8 ? 'text-yellow' : 'text-red'">
                        {{ (offer.success_rate * 100).toFixed(1) }}%
                      </span>
                      <span v-else>-</span>
                    </td>
                    <td>{{ offer.p95_latency_ms ? `${offer.p95_latency_ms}ms` : '-' }}</td>
                    <td><span class="badge" :class="healthBadgeClass(offer.health_status)">{{ healthLabel(offer.health_status) }}</span></td>
                    <td>
                      <span class="badge" :class="offer.available ? 'badge-green' : 'badge-red'">
                        {{ offer.available ? t('models.available') : t('models.unavailable') }}
                      </span>
                    </td>
                  </tr>
                </tbody>
              </table>
            </div>
            <div v-else class="muted">
              暂无供应商模型信息。请先运行模型扫描或手动添加模型别名。
            </div>
          </div>
      </div>
    </AppDrawer>

    <!-- 新增模型弹层 -->
    <div v-if="showCreateModal" class="modal-overlay" @click.self="showCreateModal = false">
      <div class="modal-content create-modal" @click.stop>
        <div class="modal-header">
          <h3>新增模型</h3>
          <button class="btn btn-ghost btn-sm" @click="showCreateModal = false">{{ $t('common.close') }}</button>
        </div>
        <div class="modal-body">
          <div class="form-grid">
            <div class="form-group">
              <label>Canonical Name <span class="required">*</span></label>
              <input v-model="createForm.canonical_name" class="input" placeholder="gpt-4o, claude-sonnet-4" />
              <span class="help-text">模型的标准名称，用于内部标识和路由。使用小写和连字符，如 gpt-4o, claude-sonnet-4</span>
            </div>
            <div class="form-group">
              <label>显示名称</label>
              <input v-model="createForm.display_name" class="input" placeholder="GPT-4o, Claude Sonnet 4" />
              <span class="help-text">在界面上显示的友好名称，可选</span>
            </div>
            <div class="form-group">
              <label>厂商/Family</label>
              <select v-model="createForm.family" class="input">
                <option value="">{{ $t('common.terms.select') }} family</option>
                <option v-for="f in families" :key="f.id" :value="f.id">{{ f.vendor ? f.vendor + ' - ' : '' }}{{ f.display_name }} · {{ f.id }}</option>
              </select>
              <span class="help-text">模型所属的厂商或系列</span>
            </div>
            <div class="form-group">
              <label>{{ $t('common.terms.modality') }}</label>
              <select v-model="createForm.modality" class="input">
                <option v-for="m in modalities" :key="m" :value="m">{{ m }}</option>
              </select>
              <span class="help-text">模型支持的输入输出类型</span>
            </div>
            <div class="form-group">
              <label>Context Window</label>
              <input v-model="createForm.context_window" class="input" placeholder="128000" />
              <span class="help-text">模型支持的上下文窗口大小（token 数）。例如：GPT-4o 为 128000，Claude 3.5 Sonnet 为 200000</span>
            </div>
            <div class="form-group">
              <label>参数量 (B)</label>
              <input v-model="createForm.parameters_b" class="input" placeholder="70" />
              <span class="help-text">模型参数量，单位为 B（Billion，十亿）。例如：7 表示 7B 参数，70 表示 70B 参数。开源模型通常有明确参数量，闭源模型可留空</span>
            </div>
            <div class="form-group span-2">
              <label>Aliases（供应商模型名称）</label>
              <textarea v-model="createForm.aliases" class="input" rows="3" placeholder="gpt-4o-2024-08-06&#10;gpt-4o-latest&#10;openai/gpt-4o" />
              <span class="help-text">供应商实际使用的模型名称，每行一个。例如：标准名 gpt-4o 的别名可以是 gpt-4o-2024-08-06、gpt-4o-latest 等</span>
            </div>
            <div class="form-group span-2">
              <label>{{ $t('common.terms.remark') }}</label>
              <textarea v-model="createForm.notes" class="input" rows="2" placeholder="备注信息" />
            </div>
          </div>
          <div class="modal-footer">
            <button class="btn btn-ghost" @click="showCreateModal = false">{{ $t('common.button.cancel') }}</button>
            <button class="btn btn-primary" :disabled="creating || !createForm.canonical_name" @click="submitCreate">
              {{ creating ? t('models.submitting') : t('models.submit') }}
            </button>
          </div>
        </div>
      </div>
    </div>

    <!-- Name Mapping Modal -->
    <AppModal
      v-model="showNameMappingModal"
      :title="editingNameMapping ? '编辑映射' : '新增映射'"
      size="sm"
      @close="closeNameMappingModal"
    >
      <div class="modal-body">
          <div v-if="nameMappingsError" class="alert alert-error" style="margin-bottom:12px">{{ nameMappingsError }}</div>
          <div class="form-group">
            <label>原始名称 <span style="color:var(--danger)">*</span></label>
            <input
              v-model="nameMappingForm.raw_model_name"
              class="input"
              placeholder="例如：minimaxai/minimax-m2.7"
              :disabled="!!editingNameMapping"
            />
            <span class="help-text">供应商 API 返回的原始模型名称（如 minimaxai/minimax-m2.7）</span>
          </div>
          <div class="form-group">
            <label>标准名称 <span style="color:var(--danger)">*</span></label>
            <input
              v-model="nameMappingForm.standardized_name"
              class="input"
              placeholder="例如：minimax-m2.7"
            />
            <span class="help-text">统一使用的标准模型名称（不带前缀，如 minimax-m2.7）</span>
          </div>
          <div class="form-group">
            <label>{{ $t('common.description') }}</label>
            <input v-model="nameMappingForm.description" class="input" placeholder="可选描述" />
          </div>
        </div>
      <template #footer>
        <button class="btn btn-ghost" @click="closeNameMappingModal">{{ $t('common.button.cancel') }}</button>
        <button class="btn btn-primary" :disabled="nameMappingSaving || !nameMappingForm.raw_model_name || !nameMappingForm.standardized_name" @click="saveNameMapping">
          {{ nameMappingSaving ? $t('common.saving') : $t('common.button.save') }}
        </button>
      </template>
    </AppModal>
    </template>
  </div>
</template>

<style scoped>
.tab-bar { display: flex; gap: 8px; flex-wrap: wrap; }
.tab-btn {
  border: 1px solid var(--border);
  background: var(--row-hover);
  border-radius: 999px;
  padding: 4px 12px;
  font-size: 13px;
  cursor: pointer;
  color: var(--muted);
}
.tab-btn:hover:not(.active) { color: var(--text); }
.tab-btn.active {
  border-color: var(--primary);
  color: var(--text);
  font-weight: 600;
  outline: 2px solid color-mix(in srgb, var(--primary) 24%, transparent);
}
.tab-count {
  font-size: 11px;
  opacity: .75;
  margin-left: 2px;
}

.filter-row {
  display: flex;
  gap: 8px;
  flex-wrap: wrap;
  align-items: center;
}

.filter-card {
  padding: 12px 12px;
}

.filter-card .card-header {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 12px;
  margin-bottom: 8px;
}

.filter-card .card-header h3 {
  margin: 0;
  font-size: 16px;
}

.filter-heading {
  display: flex;
  align-items: center;
  gap: 12px;
  flex-wrap: wrap;
}

.filter-card .card-body {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.filter-header-actions {
  display: flex;
  gap: 8px;
  align-items: center;
  flex-wrap: wrap;
}

.filter-summary-row {
  display: flex;
  gap: 8px;
  flex-wrap: wrap;
  align-items: center;
}

.family-quick-row {
  display: flex;
  gap: 4px;
  flex-wrap: wrap;
  align-items: center;
  padding-top: 4px;
}

.family-chip {
  border: 1px solid var(--border);
  background: var(--neutral-bg);
  border-radius: 999px;
  padding: 4px 8px;
  font-size: 12px;
  cursor: pointer;
  display: inline-flex;
  align-items: center;
  gap: 4px;
  color: var(--text);
}
.family-chip code {
  color: var(--text-muted, var(--muted));
}

.family-chip.active {
  border-color: var(--primary);
  outline: 2px solid color-mix(in srgb, var(--primary) 24%, transparent);
}

.family-chip code {
  font-size: 11px;
}

.family-chip .cnt {
  color: var(--text-muted);
  font-size: 11px;
}

.namespace-panel {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(220px, 1fr));
  gap: 8px;
  padding-top: 8px;
  border-top: 1px solid var(--border);
  max-height: 320px;
  overflow: auto;
  padding-right: 4px;
}

.ns-block {
  margin-bottom: 0;
  border: 1px solid var(--border);
  border-radius: 10px;
  padding: 8px;
  background: var(--row-hover);
}

.ns-label-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  margin-bottom: 4px;
}

.ns-label { font-size: 11px; font-weight: 600; color: var(--text-muted);}
.tag-list { display: flex; flex-wrap: wrap; gap: 4px; }
.tag-chip {
  border: 1px solid var(--border); background: var(--bg);
  border-radius: 12px; padding: 2px 8px; font-size: 12px; cursor: pointer;
  display: inline-flex; align-items: center; gap: 4px;
}
.tag-chip.active { outline: 2px solid var(--primary); }
.tag-chip.disabled { opacity: .38; cursor: not-allowed; }
.tag-chip:disabled { opacity: .38; cursor: not-allowed; }
.tag-chip .cnt { color: var(--text-muted); font-size: 11px; }
.muted { color: var(--text-muted); }
.small { font-size: 11px; margin-top: 3px; }
.mutedRow { opacity: .62; }
.discovery-card { margin-bottom: 12px; }
.summary-row { display: flex; flex-wrap: wrap; gap: 4px; margin-bottom: 8px; }

.drawer-actions {
  display: flex;
  gap: 8px;
  margin-top: 12px;
}

.drawer-body {
  padding: 24px;
}

.modal-overlay {
  position: fixed;
  top: 0;
  left: 0;
  right: 0;
  bottom: 0;
  background: var(--overlay-strong);
  display: flex;
  justify-content: center;
  align-items: flex-start;
  padding: 40px 16px;
  z-index: 1000;
  overflow-y: auto;
}

.create-modal {
  background: var(--bg);
  border-radius: 12px;
  width: 100%;
  max-width: 900px;
  box-shadow: var(--kx-shadow-md);
}

.modal-header {
  display: flex;
  justify-content: space-between;
  align-items: center;
  padding: 16px 24px;
  border-bottom: 1px solid var(--border);
}

.modal-header h3 {
  margin: 0;
  font-size: 16px;
}

.modal-body {
  padding: 24px;
}

.modal-footer {
  display: flex;
  justify-content: flex-end;
  gap: 12px;
  margin-top: 24px;
  padding-top: 16px;
  border-top: 1px solid var(--border);
}

/* 表单样式 */
.form-grid {
  display: grid;
  grid-template-columns: repeat(2, 1fr);
  gap: 16px;
}

.form-group {
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.form-group label {
  font-size: 13px;
  font-weight: 600;
  color: var(--text);
}

.form-group .required {
  color: var(--danger);
}

.form-group .help-text {
  font-size: 11px;
  color: var(--text-muted);
  line-height: 1.4;
}

.span-2 {
  grid-column: span 2;
}

.section {
  margin-bottom: 24px;
  padding-bottom: 24px;
  border-bottom: 1px solid var(--border);
}

.section:last-child {
  border-bottom: none;
  margin-bottom: 0;
  padding-bottom: 0;
}

.section h4 {
  margin: 0 0 12px 0;
  font-size: 16px;
  font-weight: 600;
}

/* Alias 添加样式 */
.alias-add {
  display: grid;
  grid-template-columns: repeat(4, 1fr) auto;
  gap: 12px;
  align-items: start;
  margin: 12px 0;
}

.alias-table {
  margin-top: 12px;
}

/* 供应商网格 */
.provider-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(200px, 1fr));
  gap: 12px;
}

.provider-card {
  border: 1px solid var(--border);
  border-radius: 8px;
  padding: 12px;
}

.provider-header {
  display: flex;
  justify-content: space-between;
  align-items: center;
  margin-bottom: 8px;
}

.provider-name {
  font-weight: 600;
  font-size: 14px;
}

.provider-info {
  display: flex;
  gap: 8px;
  align-items: center;
}

/* 供应商表格样式 */
.offers-table {
  margin-top: 12px;
  font-size: 13px;
}

.offers-table th {
  font-size: 12px;
  font-weight: 600;
  color: var(--text-muted);
}

.provider-cell {
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.credential-cell {
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.text-green { color: var(--success-dark); }
.text-yellow { color: var(--warning-dark); }
.text-red { color: var(--danger-dark); }

/* Badge 样式 */
.badge-red { background: color-mix(in srgb, var(--danger) 15%, var(--surface-primary)); color: var(--danger); }
.badge-green { background: color-mix(in srgb, var(--success) 15%, var(--surface-primary)); color: var(--success); }
.badge-blue { background: color-mix(in srgb, var(--accent) 15%, var(--surface-primary)); color: var(--accent-h); }
.badge-yellow { background: color-mix(in srgb, var(--warning) 15%, var(--surface-primary)); color: var(--warning); }
.badge-purple { background: color-mix(in srgb, var(--accent) 15%, var(--surface-primary)); color: var(--accent-h); }
.badge-gray { background: var(--bg-tertiary); color: var(--muted); }

@media (max-width: 768px) {
  .form-grid, .alias-add { grid-template-columns: 1fr; }
  .span-2 { grid-column: span 1; }
  .create-modal { margin: 16px; }
  .filter-card .card-header { align-items: flex-start; }
  .filter-heading { width: 100%; }
  .filter-header-actions { width: 100%; justify-content: flex-start; }
  .filter-row { flex-direction: column; }
  .namespace-panel { grid-template-columns: 1fr; max-height: 280px; }
}
</style>
