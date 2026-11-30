<script setup lang="ts">
// OpsOverviewView — 批 158e（2026-10-17）
// P4 opsOverview 独立详细页：12 路 payload 卡片布局。
//
// 端点：GET /api/admin/ops/overview（superAdmin 中间件，批 158e 从 admin 降级）
// 12 路：center_stats / region_stats / deployment_nodes / data_plane_tables
//      / license_total / offline_requests / fault_stats / recent_faults
//      / recent_upgrades / download_stats / runtime_metrics_summary
// 后端 cache 15s TTL（ops_overview.go:5）
//
// 数据来源：getOpsOverview（web/src/api/opsOverview.ts，本批新建）
// 抽屉入口已存在（appNav.ts:229 /maintain/ops/overview external）—— 本视图
// 是 web/ 内部深链 /admin/ops-overview 独立详细页，与 maintain SPA 平级
import { onMounted, ref } from 'vue'
import { surfaceError } from '../i18n/errorSurface'
import { getOpsOverview, type OpsOverviewResponse, type OpsRegionStat } from '../api/opsOverview'

const loading = ref(false)
const error = ref('')
const data = ref<(OpsOverviewResponse & { refreshedAt: string }) | null>(null)

async function load() {
  loading.value = true
  error.value = ''
  try {
    data.value = await getOpsOverview()
  } catch (e) {
    error.value = surfaceError(e)
  } finally {
    loading.value = false
  }
}

function formatNumber(n: number | undefined | null): string {
  if (n === undefined || n === null) return '—'
  return n.toLocaleString('en-US')
}

function formatTimestamp(s: string | undefined | null): string {
  if (!s) return '—'
  return s.replace('T', ' ').replace(/\.\d+Z$/, '').replace('Z', '')
}

// ★ `region_stats` 后端返回的是**数组**（★ 旧版按对象读 ⇒ 整段不渲染 ★）
const regionList = (): OpsRegionStat[] => {
  const rs = data.value?.region_stats
  if (!rs) return []
  return [...rs].sort((a, b) => a.region.localeCompare(b.region))
}

// ★ `data_plane_tables` 后端返回的是**对象**（★ 表名 → 行数 ★）
const dataPlaneRows = (): Array<[string, number]> => {
  const tables = data.value?.data_plane_tables
  if (!tables) return []
  return Object.entries(tables).sort((a, b) => a[0].localeCompare(b[0]))
}

onMounted(() => {
  void load()
})
</script>

<template>
  <div class="ops-overview-view">
    <header class="oo-header">
      <h1 class="oo-title">运维总览</h1>
      <button class="btn btn-ghost btn-sm" :disabled="loading" @click="load">
        {{ loading ? $t('common.feedback.loading') : $t('common.button.refresh') }}
      </button>
    </header>

    <p v-if="error" class="oo-error">{{ error }}</p>

    <div v-if="loading && !data" class="oo-loading">{{ $t('common.feedback.loading') }}</div>

    <template v-else-if="data">
      <!-- 1. 中心实例统计 -->
      <!--
        2026-10-28 第 30 增量：原来这里是 4 张同尺寸同构的「小标签 + 巨数字」卡并排
        （DESIGN.md §6 明禁「同尺寸卡片当页面骨架」「四个数字并排」；impeccable
        craft-floor 的 hero-metric 模板也是同一件事）。
        ⇒ 改成一行一行的「标签 → 值」：值班台看的是「总实例数 10 / 在线 7」，
        不是四个并排的盒子。★ 顺带修掉两个真缺陷：
          ① 「在线/离线/降级」原来靠 1px 彩色描边区分（DESIGN.md §6 状态表达要求
             软填充 + 文字颜色 + 文字本身），现在改成值位的软填充 + 语义色；
          ② 中心实例的 4 个数字与下面「区域分布」表的 4 列**完全重复** ——
             并排放 4 张卡等于把同一组事实说两遍。
      -->
      <section class="oo-section">
        <h2 class="oo-section-title">中心实例</h2>
        <ul class="oo-metrics">
          <li class="oo-metric">
            <span class="oo-metric-label">总实例数</span>
            <span class="oo-metric-value">{{ formatNumber(data.center_stats?.total_instances) }}</span>
          </li>
          <li class="oo-metric">
            <span class="oo-metric-label">在线</span>
            <span class="oo-metric-value oo-metric-value--ok">{{ formatNumber(data.center_stats?.online_instances) }}</span>
          </li>
          <li class="oo-metric">
            <span class="oo-metric-label">离线</span>
            <span class="oo-metric-value oo-metric-value--bad">{{ formatNumber(data.center_stats?.offline_instances) }}</span>
          </li>
          <li class="oo-metric">
            <span class="oo-metric-label">降级</span>
            <span class="oo-metric-value oo-metric-value--warn">{{ formatNumber(data.center_stats?.degraded_instances) }}</span>
          </li>
        </ul>
      </section>

      <!-- 2. 区域分布 -->
      <section v-if="regionList().length" class="oo-section">
        <h2 class="oo-section-title">区域分布</h2>
        <table class="oo-table">
          <thead>
            <tr>
              <th>区域</th>
              <th>总数</th>
              <th>在线</th>
              <th>离线</th>
              <th>降级</th>
              <th>{{ $t('common.terms.recentHeartbeat') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="r in regionList()" :key="r.region">
              <td><code>{{ r.region }}</code></td>
              <td>{{ formatNumber(r.total_instances) }}</td>
              <td>{{ formatNumber(r.online_instances) }}</td>
              <td>{{ formatNumber(r.offline_instances) }}</td>
              <td>{{ formatNumber(r.degraded_instances) }}</td>
              <td>{{ formatTimestamp(r.last_heartbeat) }}</td>
            </tr>
          </tbody>
        </table>
      </section>

      <!-- 3. 部署节点 -->
      <section v-if="data.deployment_nodes?.length" class="oo-section">
        <h2 class="oo-section-title">部署节点（最近 {{ data.deployment_nodes.length }}）</h2>
        <table class="oo-table">
          <thead>
            <tr>
              <th>节点 ID</th>
              <th>主机名</th>
              <th>区域</th>
              <th>{{ $t('common.terms.version') }}</th>
              <th>{{ $t('common.terms.status') }}</th>
              <th>启动时间</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="n in data.deployment_nodes" :key="n.instance_id">
              <td><code>{{ n.instance_id }}</code></td>
              <td>{{ n.hostname || '—' }}</td>
              <td>{{ n.region || '—' }}</td>
              <td>{{ n.version ?? '—' }}</td>
              <td>{{ n.status ?? '—' }}</td>
              <td>{{ formatTimestamp(n.started_at) }}</td>
            </tr>
          </tbody>
        </table>
      </section>

      <!-- 4. 数据面表规模 -->
      <section v-if="data.data_plane_tables" class="oo-section">
        <h2 class="oo-section-title">数据面表规模</h2>
        <ul class="oo-list">
          <li v-for="[name, count] in dataPlaneRows()" :key="name" class="oo-list-row">
            <code>{{ name }}</code>
            <span>{{ formatNumber(count) }} 行</span>
          </li>
        </ul>
      </section>

      <!-- 5. License 与离线激活 -->
      <section class="oo-section">
        <h2 class="oo-section-title">许可证</h2>
        <ul class="oo-metrics">
          <li class="oo-metric">
            <span class="oo-metric-label">有效 License 总数</span>
            <span class="oo-metric-value">{{ formatNumber(data.license_total) }}</span>
          </li>
          <li class="oo-metric">
            <span class="oo-metric-label">离线激活请求</span>
            <span class="oo-metric-value">{{ formatNumber(data.offline_requests?.length) }}</span>
          </li>
        </ul>
      </section>

      <!-- 6. 故障统计与最近事件 -->
      <section v-if="data.fault_stats" class="oo-section">
        <h2 class="oo-section-title">故障</h2>
        <ul class="oo-metrics">
          <li class="oo-metric">
            <span class="oo-metric-label">未解决故障</span>
            <span class="oo-metric-value oo-metric-value--warn">{{ formatNumber(data.fault_stats?.open_events) }}</span>
          </li>
          <li class="oo-metric">
            <span class="oo-metric-label">最近故障</span>
            <span class="oo-metric-value">{{ data.recent_faults?.total ?? 0 }} 条</span>
          </li>
        </ul>
        <table v-if="data.recent_faults?.events?.length" class="oo-table">
          <thead>
            <tr><th>{{ $t('common.terms.severity') }}</th><th>标题</th><th>规则</th><th>{{ $t('common.terms.status') }}</th><th>发现时间</th></tr>
          </thead>
          <tbody>
            <tr v-for="f in data.recent_faults.events" :key="f.id">
              <td>{{ f.severity || '—' }}</td>
              <td>{{ f.title || '—' }}</td>
              <td>{{ f.rule_name || '—' }}</td>
              <td>{{ f.status || '—' }}</td>
              <td>{{ formatTimestamp(f.detected_at) }}</td>
            </tr>
          </tbody>
        </table>
      </section>

      <!-- 7. 升级 -->
      <section v-if="data.recent_upgrades?.items?.length" class="oo-section">
        <h2 class="oo-section-title">最近升级</h2>
        <table class="oo-table">
          <thead>
            <tr><th>实例</th><th>{{ $t('common.terms.version') }}</th><th>{{ $t('common.terms.status') }}</th><th>{{ $t('common.terms.start') }}</th><th>{{ $t('common.terms.finish') }}</th></tr>
          </thead>
          <tbody>
            <tr v-for="u in data.recent_upgrades.items" :key="u.instance_id">
              <td><code>{{ u.instance_id }}</code></td>
              <td><code>{{ u.version || '—' }}</code></td>
              <td>{{ u.status || '—' }}</td>
              <td>{{ formatTimestamp(u.started_at) }}</td>
              <td>{{ formatTimestamp(u.completed_at) }}</td>
            </tr>
          </tbody>
        </table>
      </section>

      <!-- 8. 下载统计 -->
      <section v-if="data.download_stats" class="oo-section">
        <h2 class="oo-section-title">下载统计</h2>
        <ul class="oo-metrics">
          <li class="oo-metric">
            <span class="oo-metric-label">今日下载</span>
            <span class="oo-metric-value">{{ formatNumber(data.download_stats.today_downloads) }}</span>
          </li>
          <li class="oo-metric">
            <span class="oo-metric-label">近 7 天下载</span>
            <span class="oo-metric-value">{{ formatNumber(data.download_stats.week_downloads) }}</span>
          </li>
          <li class="oo-metric">
            <span class="oo-metric-label">总下载数</span>
            <span class="oo-metric-value">{{ formatNumber(data.download_stats.total_downloads) }}</span>
          </li>
          <li class="oo-metric">
            <span class="oo-metric-label">持有设备数</span>
            <span class="oo-metric-value">{{ formatNumber(data.download_stats.supporter_count) }}</span>
          </li>
        </ul>
      </section>

      <!-- 9. 运行时指标摘要 -->
      <section v-if="data.runtime_metrics_summary?.length" class="oo-section">
        <h2 class="oo-section-title">运行时指标</h2>
        <table class="oo-table">
          <thead>
            <tr><th>实例</th><th>主机名</th><th>区域</th><th>CPU</th><th>内存</th><th>TPS</th><th>P99</th><th>最后更新</th></tr>
          </thead>
          <tbody>
            <tr v-for="m in data.runtime_metrics_summary" :key="m.instance_id">
              <td><code>{{ m.instance_id }}</code></td>
              <td>{{ m.hostname || '—' }}</td>
              <td>{{ m.region || '—' }}</td>
              <td>{{ m.avg_cpu_pct.toFixed(1) }}%</td>
              <td>{{ m.avg_mem_pct.toFixed(1) }}%</td>
              <td>{{ formatNumber(m.avg_tps) }}</td>
              <td>{{ formatNumber(m.max_p99_ms) }} ms</td>
              <td>{{ formatTimestamp(m.last_update) }}</td>
            </tr>
          </tbody>
        </table>
      </section>

      <footer class="oo-footer">
        <span>服务端缓存 15s TTL（不实时刷新）</span>
        <span>·</span>
        <span>最近刷新: {{ data.refreshedAt }}</span>
      </footer>
    </template>
  </div>
</template>

<style scoped>
.ops-overview-view { padding: var(--space-4); }
.oo-header { display: flex; align-items: center; justify-content: space-between; margin-bottom: var(--space-3); }
.oo-title { font-size: var(--text-xl); font-weight: var(--font-semibold); }
.oo-error { color: var(--danger); padding: var(--space-2); background: var(--danger-bg); border-radius: var(--radius); margin-bottom: var(--space-3); }
.oo-loading { color: var(--text-muted); padding: var(--space-3); }
.oo-section { background: var(--bg-surface); border: 1px solid var(--border); border-radius: var(--radius); padding: var(--space-3); margin-bottom: var(--space-3); }
.oo-section-title { font-size: var(--text-md); font-weight: var(--font-semibold); margin-bottom: var(--space-2); }
/* ── 指标区（2026-10-28 第 30 增量）─────────────────────────────────────
 * 原来这里是一套 `.oo-cards` 网格（4 张同尺寸的「小标签 + 巨数字」卡并排）。
 * 那是 DESIGN.md §6 明禁的「同尺寸卡片当页面骨架」+ impeccable craft-floor 的
 * hero-metric 模板（大数字 / 小标签 / 辅助统计 / 强调色）。
 * ⇒ 改成「标签 → 值」的行：一行一个事实，值在右、标签在左；
 *   语义状态落在**值位**（软填充 + 文字颜色 + 文字本身三者同进，DESIGN.md §3）。
 * ★ 刻意不给行加底色或四边描边 —— 只有下边框的**行**不是卡片（§6「卡片是懒容器」）。
 */
.oo-metrics {
  list-style: none;
  margin: 0;
  padding: 0;
}
.oo-metric {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: var(--space-3);
  padding: var(--space-1) 0;
  border-bottom: 1px solid var(--border-muted);
  font-size: var(--text-sm);
}
.oo-metric:last-child {
  border-bottom: none;
}
.oo-metric-label {
  color: var(--text-muted);
}
.oo-metric-value {
  color: var(--text);
  font-size: var(--text-lg);
  font-weight: var(--font-semibold);
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}
/* 状态值：软填充 + 语义色文字（颜色之外还有形状与文字本身 ⇒ 状态不只靠颜色区分） */
.oo-metric-value--ok {
  color: var(--success);
  background: var(--success-soft);
  border-radius: 4px;
  padding: 0 var(--space-1);
}
.oo-metric-value--bad {
  color: var(--danger);
  background: var(--danger-soft);
  border-radius: 4px;
  padding: 0 var(--space-1);
}
.oo-metric-value--warn {
  color: var(--warning);
  background: var(--warning-soft);
  border-radius: 4px;
  padding: 0 var(--space-1);
}
.oo-table { width: 100%; border-collapse: collapse; margin-top: var(--space-2); }
.oo-table th, .oo-table td { text-align: left; padding: var(--space-1) var(--space-2); border-bottom: 1px solid var(--border-muted); font-size: var(--text-sm); }
.oo-table th { color: var(--text-muted); font-weight: var(--font-semibold); }
.oo-list { list-style: none; margin: 0; padding: 0; }
.oo-list-row { display: flex; justify-content: space-between; padding: var(--space-1) 0; border-bottom: 1px solid var(--border-muted); font-size: var(--text-sm); }
.oo-list-row:last-child { border-bottom: none; }
.oo-footer { margin-top: var(--space-3); color: var(--text-muted); font-size: var(--text-sm); display: flex; gap: var(--space-2); }
@media (max-width: 768px) { .oo-metric { font-size: var(--text-xs); } }
</style>
