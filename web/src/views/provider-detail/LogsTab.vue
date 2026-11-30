<script setup lang="ts">
import ModelIdentityChip from '../../components/model/ModelIdentityChip.vue'
import { surfaceError } from '../../i18n/errorSurface'
import { computed, ref, onMounted, watch } from 'vue'
import { useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { getProviderLogs, getProviderCredentials, type ProviderLogEntry, type ProviderCredential, type ProviderLogsStats } from '../../api'
import ModelPicker from '../../components/ModelPicker.vue'
import { useFormat } from '../../i18n/useFormat'
// 2026-10-04 H6 第二条切片：呈现形态与加载方式是**两个独立维度**（规范 03 §1）。
//   桌面 → 表格 + 页码（既有逻辑逐字保留）
//   compact → 卡片 + 连续加载
import { useWindowClass } from '../../composables/useWindowClass'
import { createHyperPages } from '../../lib/shell/hyper/hyperPages'
import ResponsiveDataView from '../../components/ui/ResponsiveDataView.vue'
import HyperLoadMore from '../../components/ui/HyperLoadMore.vue'
import type { CardField } from '../../components/ui/CardList.vue'

const props = defineProps<{ providerId: number }>()
const router = useRouter()
const { t: td } = useI18n()
const pl = (k: string, params?: Record<string, unknown>): string => td(`providerDetail.logs.${k}` as never, params as never)
/** 模型身份三段术语的真源在 ModelIdentityChip 的词条里，这里复用而不是另写一份。 */
const mi = (k: string): string => td(`models.modelIdentity.${k}` as never) as string
const { fmtDateTime, fmtNumber } = useFormat()
const { isCompact } = useWindowClass()

const PAGE_SIZE = 50

const logs = ref<ProviderLogEntry[]>([])
const credentials = ref<ProviderCredential[]>([])
// 凭据下拉是**另一个**数据源，失败要单独讲（理由见 loadCredentials 的注释）
const credentialsError = ref('')
const total = ref(0)
const page = ref(1)
const loading = ref(false)
const error = ref('')
const modelFilter = ref('')
const credentialId = ref<number | ''>('')
const successFilter = ref<'all' | 'true' | 'false'>('all')
const errorKindFilter = ref('')
const hours = ref(24)
/**
 * 「只看成本最高的 N%」—— 0 = 不过滤。
 *
 * ★ 口径在**后端**算（同时间窗 / 同筛选条件下的 cost_usd 分位）⇒
 *   前端只负责传参，不在本地重算 ⇒ 页面显示的门槛与列表**同一个数**。
 */
const costTopPct = ref(0)
/** 后端回传的成本统计（与列表同一 where 口径）。 */
const stats = ref<ProviderLogsStats | null>(null)
/** 该过滤生效时的门槛（= 同口径 p95）；未启用时为 null。 */
const costThreshold = ref<number | null>(null)

function goCanonical(name?: string | null) {
  const q = (name || '').trim()
  if (q) router.push({ path: '/models', query: { q } })
}

/**
 * 行上的 canonical 模型名（桌面表格里点 `ModelIdentityChip` 的那一段）。
 *
 * 卡片形态专用：compact 下 `#table` 插槽**不渲染**，而 canonical 那一段
 * 又不在 `cardFields` 里（卡片只有 client_model 的纯文本），
 * 于是「跳到 /models?q=」这个跨实体入口在手机上**整条消失**。
 * 按 03 §3.3 条款 2，跨实体跳转属于「另一个意图」，本就该放 actions 区 ——
 * 之前是位置放错，不是能力缺失。
 */
function canonicalOf(row: unknown): string | undefined {
  const r = row as ProviderLogEntry
  return r.canonical_name || r.canonical_model || undefined
}

function timeRange() {
  const end = new Date()
  const start = new Date(end.getTime() - hours.value * 3600 * 1000)
  return { from_ts: start.toISOString(), to_ts: end.toISOString() }
}

/**
 * 筛选条件的**唯一真源**。两条加载路径都从这里取参数 ——
 * 各写一份的话，改一个筛选器漏改另一条路径，症状是
 * 「桌面筛了，compact 没筛」这类幽灵 bug。
 */
function filterBody() {
  const range = timeRange()
  return {
    model: modelFilter.value.trim() || undefined,
    credential_id: credentialId.value === '' ? undefined : Number(credentialId.value),
    success: successFilter.value === 'all' ? undefined : successFilter.value === 'true',
    error_kind: errorKindFilter.value.trim() || undefined,
    from_ts: range.from_ts,
    to_ts: range.to_ts,
    cost_top_pct: costTopPct.value > 0 ? costTopPct.value : undefined,
  }
}

/**
 * 稳定行 id。`request_id` 可为 null，此时用字段组合兜底。
 * **不能用数组下标** —— 连续加载的第 2 页下标 0 是另一行，
 * 去重会把它当成与第 1 页的第 0 行相同（或反之），表现为「行随机消失」。
 */
function logRowKey(l: ProviderLogEntry): string {
  if (l.request_id) return l.request_id
  return [l.ts, l.client_model, l.credential_id, l.prompt_tokens, l.completion_tokens, l.latency_ms].join('|')
}

async function load() {
  loading.value = true
  error.value = ''
  try {
    const resp = await getProviderLogs(props.providerId, {
      ...filterBody(),
      page: page.value,
      page_size: PAGE_SIZE,
    })
    logs.value = resp.items
    total.value = resp.total
    stats.value = resp.stats ?? null
    costThreshold.value = resp.cost_threshold_usd ?? null
  } catch (e: unknown) {
    error.value = surfaceError(e, { key: 'providerDetail.logs.loadFailed' })
  } finally {
    loading.value = false
  }
}

// ── compact 连续加载 ──────────────────────────────────────────────────────
// 独立于上面的页码状态机：两者不共享 ref、不互相写。
// 见规范 13 §1「布局模式与数据加载方式是两个独立维度」。
const continuous = createHyperPages<ProviderLogEntry>({
  pageSize: PAGE_SIZE,
  rowKey: logRowKey,
  // API 字段是 items，`createHyperPages` 约定是 rows —— 在这里映射，
  // 不要为了对齐而改 api 层的返回形状（那会影响全部调用方）。
  fetchPage: async (p) => {
    const resp = await getProviderLogs(props.providerId, { ...filterBody(), page: p, page_size: PAGE_SIZE })
    // 统计与门槛随每页一起回传（与列表同一 where 口径）⇒ compact 路径
    // 也必须有，否则手机上会看不到「平均成本 / P95」——那正是本次要加的东西。
    stats.value = resp.stats ?? null
    costThreshold.value = resp.cost_threshold_usd ?? null
    // ★ 2026-12-01：compact 路径**也必须回填 total**。
    //
    // ★ 现象：顶部筛选条上的「共 N 条」绑的是 total ref，而 compact 路径
    //   不经过上面的 load()（runQuery 在 isCompact 时直接 return）⇒ total
    //   恒为 0 ⇒ 手机上永远显示「共 0 条」，而下面明明列着 50 张卡片。
    //   （2026-12-01 生产真载荷核验时在 provider 19 的 compact 视图当场读到。）
    // ★ 为什么现在修：这条计数与成本统计条同处一条筛选条 ⇒ 成本数是真的、
    //   旁边那句「共 0 条」是假的 ⇒ 同一个栏里两个口径互相打脸。
    // ★ 为什么回填 total 是安全的：compact 下 showPager 恒 false（页码条
    //   不出现），total 在 compact 模式没有别的消费者 ⇒ 不存在串味。
    total.value = resp.total
    return { rows: resp.items, total: resp.total }
  },
})

/** 实际展示的行：按档位二选一。 */
const rows = computed<ProviderLogEntry[]>(() => (isCompact.value ? continuous.rows.value : logs.value))

/** 尾部控件要显示的状态。桌面为 paged，不参与连续加载语义。 */
const continuousState = computed(() => continuous.state.value)

async function loadCredentials() {
  credentialsError.value = ''
  try {
    credentials.value = await getProviderCredentials(props.providerId)
  } catch (e) {
    // 2026-10-03：原来 `catch { credentials.value = [] }`。凭据下拉失败后
    // 只剩「全部凭据」，用户按某个凭据筛出零条日志，结论会是
    // 「这个凭据没有调用记录」——而真相是「凭据没加载出来」。
    // 与 RequestLogsView.loadKeys 同一形状；那处已有 filter-error 横幅，这里同理。
    // ⚠️ 不能复用 `error`：那个是主列表的错误，混在一起会让人以为日志列表也挂了。
    credentials.value = []
    console.error('Failed to load provider credentials:', e)
    credentialsError.value = pl('credentialsLoadFailed')
  }
}

/**
 * 触发一次查询。两条路径都要处理，且**顺序不能反**：
 * 先 `invalidate()`（作废所有在途结果）再 `loadFirst()`，
 * 否则旧请求可能在新请求之后落地。
 */
function runQuery() {
  if (isCompact.value) {
    continuous.invalidate()
    void continuous.loadFirst()
    return
  }
  page.value = 1
  void load()
}

function resetFilters() {
  modelFilter.value = ''
  credentialId.value = ''
  successFilter.value = 'all'
  errorKindFilter.value = ''
  hours.value = 24
  costTopPct.value = 0
  runQuery()
}

function search() {
  runQuery()
}

function credLabel(l: ProviderLogEntry) {
  if (l.credential_label) return l.credential_label
  return l.credential_id != null ? `#${l.credential_id}` : '—'
}

function fmtTs(ts: string | null) { return ts ? fmtDateTime(ts) : '—' }
function token(v: number | null | undefined) { return v == null ? '—' : fmtNumber(v) }
/**
 * 成本的显示口径：**未计价 ≠ 免费**。
 *
 * ★ null = 「没有价格 / 上游没报」⇒ 显示「未计价」；
 *   0 = 「算出来是 0」⇒ 显示 $0.0000。
 *   两者都显示成 $0.0000 ⇒ 一条**没配价格**的供应商会被读成
 *   「这一周成本是 $0」⇒ 一盏永远亮着的绿灯。
 */
function fmtCost(v: number | null | undefined) {
  if (v == null) return pl('unpriced')
  return '$' + Number(v).toFixed(4)
}
/** 积分：null = 「积分面未启用 / 没扣」⇒ 显示「—」（与 0 分开）。 */
function fmtCredits(v: number | null | undefined) { return v == null ? '—' : fmtNumber(v) }
function fmtLatency(v: number | null) { return v != null ? v + 'ms' : null }
function fmtCache(read: number | null | undefined, write: number | null | undefined) {
  if (read == null && write == null) return '—'
  return `${token(read ?? 0)} / ${token(write ?? 0)}`
}

const totalPages = computed(() => Math.ceil(total.value / PAGE_SIZE))
const showPager = computed(() => !isCompact.value && total.value > PAGE_SIZE)

/**
 * 计价覆盖率（已计价行 / 全部行）。
 *
 * ★ 与平均成本并排显示 ⇒ 「平均 $0.00」在覆盖率很低时会被正确读成
 *   「大部分请求根本没计价」，而不是「这些请求免费」。
 */
const coveragePct = computed(() => {
  const s = stats.value
  if (!s || s.requests <= 0) return '0'
  return ((s.priced_requests / s.requests) * 100).toFixed(1)
})

/**
 * 「模型」列表头 = chip 内部那三段（客户端 / 标准 / 出站）。
 * 原先是模板里的硬编码中文 `… / 标准 / 出站`（HEAD 遗留），
 * 现与 chip 共用 `models.modelIdentity`，避免表头与行内标签各说各话。
 * 分隔符用「 / 」：它是对称标点，RTL 语种同样成立，不进词条。
 */
const identityHeader = computed(() => [mi('client'), mi('canonical'), mi('outbound')].join(' / '))

// ── compact 卡片字段 ──────────────────────────────────────────────────────
const cardFields = computed<CardField[]>(() => [
  {
    key: 'success',
    label: pl('table.result'),
    type: 'badge',
    format: (v) => (v == null ? null : v ? pl('resultOk') : pl('resultFail')),
  },
  {
    key: 'client_model',
    label: pl('table.clientModel'),
    format: (v) => (v == null ? null : String(v)),
  },
  { key: 'credential_id', label: pl('table.credential'), format: (v) => credLabel({ credential_id: v as number | null } as ProviderLogEntry) },
  { key: 'error_kind', label: pl('table.errorKind') },
  {
    key: 'prompt_tokens',
    label: pl('table.tokens'),
    type: 'metric',
    align: 'end',
    format: (v, row) => `${token(v as number | null)} / ${token(row.completion_tokens as number | null)}`,
  },
  {
    key: 'cache_read_tokens',
    label: pl('table.cache'),
    type: 'metric',
    align: 'end',
    format: (v, row) => fmtCache(v as number | null, row.cache_write_tokens as number | null),
  },
  {
    key: 'cost_usd',
    // ★ compact 卡片只有 **8 个字段位**（CardList 的 slice(0, 8) 是共享契约）
    //   ⇒ 新增「缓存」「积分」两列后，延迟会被挤出 8 位之外。
    //   ⇒ 这里把「费用」与「积分」**并进同一格**（两个单位都在，但合成一格），
    //   腾出的位置留给延迟 ⇒ 桌面表格仍是两列（10 列表头），手机卡片是合并格。
    label: `${pl('table.cost')} / ${pl('table.credits')}`,
    type: 'metric',
    align: 'end',
    format: (v, row) => `${fmtCost(v as number | null)} · ${fmtCredits(row.credits_charged as number | null)}`,
  },
  { key: 'latency_ms', label: pl('table.latency'), type: 'metric', align: 'end', format: (v) => fmtLatency(v as number | null) },
  { key: 'ts', label: pl('table.time'), format: (v) => fmtTs(v == null ? null : String(v)) },
])

/**
 * 卡头：时间必须本地化。
 * `titleKey` 本身不给格式化钩子，卡头会直接渲染 `ts` 的原始值 ——
 * 那是一条裸 ISO 串 `2026-10-05T01:15:30.000Z`。2026-10-05 H6 第四条切片补上
 * `CardList.titleFormat` 后一并修掉（见 CardList 同名 prop 的说明）。
 *
 * 形参用 `Record<string, unknown>`：组件契约是那个形状，写成 `ProviderLogEntry`
 * 会被逆变检查拒掉。
 */
function cardTitle(row: Record<string, unknown>): string {
  return fmtTs(row.ts == null ? null : String(row.ts))
}

onMounted(() => { loadCredentials(); search() })
watch(() => props.providerId, () => { loadCredentials(); resetFilters() })
</script>

<template>
  <div>
    <div class="compact-filter-bar">
      <span class="cf-hint" :title="pl('filterHintTitle')">{{ pl('filterTitle') }}</span>
      <select v-model.number="hours" class="cf-select cf-hours" :title="pl('hoursLabel')" @change="search">
        <option :value="1">{{ pl('hours1') }}</option>
        <option :value="6">{{ pl('hours6') }}</option>
        <option :value="24">{{ pl('hours24') }}</option>
        <option :value="168">{{ pl('hours168') }}</option>
      </select>
      <div class="cf-grow" style="min-width:200px">
        <ModelPicker
          v-model="modelFilter"
          :placeholder="pl('modelPlaceholder')"
          :title="pl('modelPickerTitle')"
          @update:model-value="search"
        />
      </div>
      <select v-model="credentialId" class="cf-select cf-cred" :title="pl('credentialTitle')" @change="search">
        <option value="">{{ pl('credentialAll') }}</option>
        <option v-for="c in credentials" :key="c.id" :value="c.id">
          #{{ c.id }} {{ c.label || '—' }}
        </option>
      </select>
      <select v-model="successFilter" class="cf-select cf-status" :title="pl('credentialTitle')" @change="search">
        <option value="all">{{ pl('resultAll') }}</option>
        <option value="true">{{ pl('resultOk') }}</option>
        <option value="false">{{ pl('resultFail') }}</option>
      </select>
      <input
        v-model="errorKindFilter"
        class="cf-input cf-medium"
        :placeholder="pl('errorKindPlaceholder')"
        @keyup.enter="search"
      />
      <select
        v-model.number="costTopPct"
        class="cf-select cf-cost"
        :title="pl('costTopPctTitle')"
        @change="search"
      >
        <option :value="0">{{ pl('costTopAll') }}</option>
        <option :value="1">{{ pl('costTopOption', { n: 1 }) }}</option>
        <option :value="5">{{ pl('costTopOption', { n: 5 }) }}</option>
        <option :value="10">{{ pl('costTopOption', { n: 10 }) }}</option>
      </select>
      <button class="btn btn-primary btn-sm" @click="search" :disabled="loading">{{ loading ? pl('searchLoading') : pl('search') }}</button>
      <button class="btn btn-ghost btn-sm" @click="resetFilters" :disabled="loading">{{ pl('reset') }}</button>
      <span class="cf-meta">{{ pl('total', { n: total }) }}</span>
    </div>

    <!--
      成本/积分统计条（2026-11-30 成本可见性轮）。

      ★ 与列表**同一 where 口径**（同 provider / 同时间窗 / 同筛选）——
        所以这里的「平均成本」就是下面这张表的平均成本，不是另一个口径。
      ★ 「计价覆盖率」必须与平均成本**并排**：只显示「平均 $0.00」会被读成
        「这些请求不花钱」，而真相可能是「这些请求根本没计价」
        （未计价的行不参与均值，分母是「已计价行数」）。
      ★ 门槛（cost_threshold）只在启用「只看成本最高的 N%」时出现——
        否则用户只看到一个被过滤过的列表，无法判断自己在看什么。
    -->
    <div v-if="stats" class="cost-stats">
      <div class="cs-item">
        <span class="cs-label">{{ pl('statsAvgCost') }}</span>
        <span class="cs-value">{{ stats.avg_cost_usd != null ? '$' + stats.avg_cost_usd.toFixed(6) : pl('unpriced') }}</span>
      </div>
      <div class="cs-item">
        <span class="cs-label">{{ pl('statsP95Cost') }}</span>
        <span class="cs-value">{{ stats.p95_cost_usd != null ? '$' + stats.p95_cost_usd.toFixed(6) : pl('unpriced') }}</span>
      </div>
      <div class="cs-item">
        <span class="cs-label">{{ pl('statsMaxCost') }}</span>
        <span class="cs-value">{{ stats.max_cost_usd != null ? '$' + stats.max_cost_usd.toFixed(6) : pl('unpriced') }}</span>
      </div>
      <div class="cs-item">
        <span class="cs-label">{{ pl('statsTotalCost') }}</span>
        <span class="cs-value">{{ '$' + stats.total_cost_usd.toFixed(6) }}</span>
      </div>
      <div class="cs-item">
        <span class="cs-label">{{ pl('statsCoverage') }}</span>
        <span class="cs-value">
          {{ stats.priced_requests }} / {{ stats.requests }}
          <span class="cs-sub">({{ coveragePct }}%)</span>
        </span>
      </div>
      <!-- ★ 成本构成：三段口径闭合（有价 ＋ 零值 ＋ 未计价 ＝ 总行数）。
        没有它时，页面只说「计价覆盖 7 / 5440」⇒ 用户看到 5433 行 $0.0000
        却不知道那是什么 ⇒ 「看不懂」＝ 与「看不到」同一类缺陷。 -->
      <div class="cs-item">
        <span class="cs-label">{{ pl('statsBreakdown') }}</span>
        <span class="cs-value">
          {{ stats.priced_requests }} {{ pl('pricedShort') }} ·
          {{ stats.zero_cost_requests }} {{ pl('zeroShort') }} ·
          {{ stats.unpriced_requests }} {{ pl('unpriced') }}
        </span>
      </div>
      <div class="cs-item">
        <span class="cs-label">{{ pl('statsCredits') }}</span>
        <span class="cs-value">
          {{ fmtNumber(stats.total_credits) }}
          <span class="cs-sub">{{ pl('statsCreditsScope') }}</span>
        </span>
      </div>
      <div class="cs-item">
        <span class="cs-label">{{ pl('statsCache') }}</span>
        <span class="cs-value">{{ fmtNumber(stats.cache_read_tokens) }} / {{ fmtNumber(stats.cache_write_tokens) }}</span>
      </div>
      <div v-if="costThreshold != null" class="cs-item cs-threshold">
        <span class="cs-label">{{ pl('costThreshold') }}</span>
        <span class="cs-value">${{ costThreshold.toFixed(6) }}</span>
      </div>
    </div>

    <div v-if="error" class="alert alert-danger">{{ error }}</div>
    <!-- 凭据下拉的范围未知：与上面的列表错误分开说，
         否则「日志列表正常 + 凭据下拉空」会被读成「这个凭据没有记录」。 -->
    <div v-if="credentialsError" class="alert alert-warning" role="status">{{ credentialsError }}</div>

    <!--
      页码条：仅桌面。compact 走连续加载，由底部 HyperLoadMore 承担，
      两条路径**不同时出现** —— 屏幕上不该有两个「加载更多」语义。
    -->
    <div v-if="showPager" class="pager">
      <button class="btn btn-ghost btn-sm" :disabled="page <= 1" @click="page--; load()">{{ pl('pagerPrev') }}</button>
      <span class="cf-meta">{{ page }} / {{ totalPages }}</span>
      <button class="btn btn-ghost btn-sm" :disabled="page >= totalPages" @click="page++; load()">{{ pl('pagerNext') }}</button>
    </div>

    <!--
      2026-10-04 H6：双模板 + 双加载方式。
      · 桌面 → 表格（表头/表体/ModelIdentityChip/徽章逐字未改）+ 页码
      · compact → 卡片 + 连续加载 + 底部 sentinel
      两态由容器统一裁定，桌面表格密度不受影响。
    -->
    <ResponsiveDataView
      :rows="rows"
      title-key="ts"
      :title-format="cardTitle"
      :fields="cardFields"
      table-min-width="900px"
      :loading="loading && !isCompact"
      :empty="rows.length === 0 && !loading"
      :empty-text="pl('empty')"
    >
      <!--
        2026-10-06（10 §4.6.35）：补上 compact 丢失的跨实体入口。
        `#table` 只在桌面渲染，而 canonical 段既不在 `#table` 之外、
        也不在 `cardFields` 里 ⇒ 手机上既看不到 canonical 模型、也点不到跳转。
        这里复用**同一个** `ModelIdentityChip`（术语真源在组件里，不另写文案），
        桌面表格零改动。门禁：`src/components/ui/mobileListUx.spec.ts` 的
        双向相等断言（修好后必须把本条从 KNOWN_GAP 销账，否则门会红）。
      -->
      <template #actions="{ row }">
        <ModelIdentityChip
          v-if="canonicalOf(row)"
          compact
          :canonical-name="canonicalOf(row)"
          @click-canonical="goCanonical(canonicalOf(row))"
        />
      </template>
      <template #table>
    <div class="card" style="overflow-x:auto">
      <table v-if="logs.length" class="data-table logs-table">
        <thead>
          <tr>
            <th>{{ pl('table.time') }}</th>
            <th>{{ pl('table.credential') }}</th>
            <th>{{ identityHeader }}</th>
            <th>{{ pl('table.result') }}</th>
            <th>{{ pl('table.errorKind') }}</th>
            <th>{{ pl('table.tokens') }}</th>
            <th>{{ pl('table.cache') }}</th>
            <th>{{ pl('table.cost') }}</th>
            <th>{{ pl('table.credits') }}</th>
            <th>{{ pl('table.latency') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="(l, i) in logs" :key="l.request_id || i">
            <td>{{ fmtTs(l.ts) }}</td>
            <td class="cell-muted" :title="l.credential_id != null ? pl('credentialTitleAttr', { id: l.credential_id }) : ''">{{ credLabel(l) }}</td>
            <td>
              <ModelIdentityChip
                compact
                :client-model="l.client_model"
                :canonical-name="l.canonical_name || l.canonical_model"
                :outbound-model="l.outbound_model || l.provider_model"
                @click-canonical="goCanonical(l.canonical_name || l.canonical_model)"
              />
            </td>
            <td>
              <span class="badge" :class="l.success ? 'badge-green' : 'badge-red'">{{ l.success ? pl('resultOk') : pl('resultFail') }}</span>
            </td>
            <td class="cell-muted">{{ l.error_kind || '—' }}</td>
            <td>{{ token(l.prompt_tokens) }} / {{ token(l.completion_tokens) }}</td>
            <td>{{ fmtCache(l.cache_read_tokens, l.cache_write_tokens) }}</td>
            <td>{{ fmtCost(l.cost_usd) }}</td>
            <td>{{ fmtCredits(l.credits_charged) }}</td>
            <td>{{ l.latency_ms != null ? l.latency_ms + 'ms' : '—' }}</td>
          </tr>
        </tbody>
      </table>
      <div v-if="!loading && logs.length === 0" class="empty-hint">{{ pl('empty') }}</div>
    </div>
      </template>
    </ResponsiveDataView>

    <!-- 连续加载尾部：仅 compact -->
    <HyperLoadMore
      v-if="isCompact"
      :state="continuousState"
      :has-more="continuous.hasMore.value"
      :loaded-count="continuous.loadedCount.value"
      @load-more="continuous.loadNext()"
      @retry="continuous.retry()"
    />

    <div v-if="showPager" class="pager">
      <button class="btn btn-ghost btn-sm" :disabled="page <= 1" @click="page--; load()">{{ pl('pagerPrev') }}</button>
      <span class="cf-meta">{{ page }} / {{ totalPages }}</span>
      <button class="btn btn-ghost btn-sm" :disabled="page >= totalPages" @click="page++; load()">{{ pl('pagerNext') }}</button>
    </div>
  </div>
</template>

<style scoped>
.logs-table {
  width: 100%;
  font-size: 12px;
}
.cell-muted {
  color: var(--muted);
}
.empty-hint {
  color: var(--muted);
  text-align: center;
  padding: 24px;
  font-size: 13px;
}
.pager {
  display: flex;
  gap: 12px;
  align-items: center;
  margin-top: 12px;
}
/* 成本/积分统计条：与列表同口径的一行摘要。 */
.cost-stats {
  display: flex;
  flex-wrap: wrap;
  gap: 8px 18px;
  align-items: baseline;
  padding: 8px 12px;
  margin-bottom: 10px;
  border: 1px solid var(--border, rgba(127, 127, 127, 0.25));
  border-radius: 6px;
  font-size: 12px;
}
.cs-item {
  display: flex;
  gap: 6px;
  align-items: baseline;
}
.cs-label {
  color: var(--muted);
}
.cs-value {
  font-variant-numeric: tabular-nums;
  font-weight: 600;
}
.cs-sub {
  color: var(--muted);
  font-weight: 400;
}
.cs-threshold .cs-value {
  color: var(--warn, #b26a00);
}
</style>
