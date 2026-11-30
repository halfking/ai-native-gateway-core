import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import OpsOverviewView from './OpsOverviewView.vue'
import { getOpsOverview } from '../api/opsOverview'
import { testI18n } from '../test-utils/i18n'

vi.mock('../api/opsOverview', () => ({
  getOpsOverview: vi.fn(),
}))

const mockedGet = vi.mocked(getOpsOverview)

beforeEach(() => {
  vi.clearAllMocks()
})

afterEach(() => {
  vi.restoreAllMocks()
})

// ★★★ fixture 照**后端真实响应**造（★ admin/ops_overview.go 的 11 个 helper ★）
//   —— ★★ 旧 fixture 是照**错误的 TS 声明**造的（★ `byRegion`／`node_id`／
//   `name`+`count`／`fault_stats.total`／`version_from`+`version_to`／
//   `last_24h`／`uptime_seconds` ★ ⇒ ★★ **没有一项来自 Go** ⇒ 假绿 ★★）
const SAMPLE = {
  generated_at: '2026-10-17T08:00:00Z',
  center_stats: { total_instances: 10, online_instances: 7, offline_instances: 2, degraded_instances: 1 },
  // ★ `region_stats` 后端返回**数组**（★ 不是对象 ★）
  region_stats: [
    { region: 'cn', total_instances: 6, online_instances: 5, offline_instances: 1, degraded_instances: 0, last_heartbeat: '2026-10-17T07:59:50Z' },
    { region: 'us', total_instances: 4, online_instances: 2, offline_instances: 1, degraded_instances: 1 },
  ],
  // ★ 主键是 `instance_id`（★ 不是 `node_id` ★）
  deployment_nodes: [
    { instance_id: 'n-001', hostname: 'gw-1', ip_address: '10.0.0.1', region: 'cn', version: 'v1.2.3', build_seq: 3361, status: 'online', started_at: '2026-10-17T00:00:00Z', last_heartbeat: '2026-10-17T07:59:00Z' },
  ],
  // ★ `data_plane_tables` 后端返回**对象**（★ 表名 → 行数 ★）
  data_plane_tables: {
    gateway_instances: 10,
    instance_heartbeats: 9,
    download_events: 4,
    offline_activation_requests: 1,
    license_devices: 3,
    licenses: 25,
  },
  license_total: 25,
  offline_requests: [
    { license_key: 'lk-1', hardware_hash: 'hh-1', instance_id: 'n-001', device_name: 'dev-1', request_id: 'req-1', timestamp: '2026-10-17T07:00:00Z', created_at: '2026-10-17T07:00:00Z', status: 'pending' },
  ],
  // ★ `fault_stats` 后端**只有** `open_events` 一个键
  fault_stats: { open_events: 2 },
  // ★ `recent_faults` 是 `{events,total}`（★ 不是数组 ★）
  recent_faults: {
    events: [
      { id: 1, rule_id: 7, rule_name: 'latency', severity: 'warn', status: 'new', title: 'high latency', description: 'p99 超阈', source: 'system', detected_at: '2026-10-17T07:00:00Z' },
    ],
    total: 1,
  },
  // ★ `recent_upgrades` 是 `{items,total}`（★ 不是数组 ★）
  recent_upgrades: {
    items: [
      { instance_id: 'n-001', status: 'success', version: 'v1.2.3', started_at: '2026-10-16T20:00:00Z', completed_at: '2026-10-16T20:30:00Z' },
    ],
    total: 1,
  },
  // ★ 下载统计只有这四个键（★ `last_24h` 后端不返回 ★）
  download_stats: { today_downloads: 3, week_downloads: 8, total_downloads: 100, supporter_count: 25 },
  // ★ `runtime_metrics_summary` 是**数组**（★ 不是对象 ★）
  runtime_metrics_summary: [
    { instance_id: 'n-001', hostname: 'gw-1', region: 'cn', version: 'v1.2.3', status: 'online', avg_cpu_pct: 12.5, avg_mem_pct: 40.25, avg_tps: 3.5, max_p99_ms: 120, last_update: '2026-10-17T07:59:00Z' },
  ],
}

describe('OpsOverviewView', () => {
  it('renders 9 sections + 4 center stat cards from sample data', async () => {
    mockedGet.mockResolvedValueOnce(SAMPLE as never)
    const w = mount(OpsOverviewView, { global: { plugins: [testI18n] } })
    await flushPromises()
    // 9 sections: 中心实例 / 区域分布 / 部署节点 / 数据面表规模 / 许可证 / 故障 / 升级 / 下载统计 / 运行时指标
    expect(w.findAll('.oo-section')).toHaveLength(9)
    // 中心实例 4 卡片
    expect(w.text()).toContain('10')   // 总实例
    expect(w.text()).toContain('7')    // 在线
    expect(w.text()).toContain('2')    // 离线
    expect(w.text()).toContain('1')    // 降级
    // 区域分布
    expect(w.text()).toContain('cn')
    expect(w.text()).toContain('us')
    // 升级记录（★ 后端只有 `version` 单值 ★）
    expect(w.text()).toContain('v1.2.3')
    // 运行时（★ 后端是**数组行**、★ 字段是 avg_cpu_pct/avg_mem_pct/… ★）
    expect(w.text()).toContain('12.5%')
    expect(w.text()).toContain('40.3%')
    // 刷新按钮 enabled
    expect(w.find('.btn').attributes('disabled')).toBeUndefined()
  })

  it('★★ 按后端真实形状渲染六段（数组/对象/容器键各按真源）', async () => {
    mockedGet.mockResolvedValueOnce(SAMPLE as never)
    const w = mount(OpsOverviewView, { global: { plugins: [testI18n] } })
    await flushPromises()
    // `region_stats` 是数组 ⇒ 两行都在
    expect(w.text()).toContain('cn')
    expect(w.text()).toContain('us')
    // `data_plane_tables` 是对象 ⇒ 表名逐条渲染（★ 不是 name/count ★）
    expect(w.text()).toContain('gateway_instances')
    expect(w.text()).toContain('licenses')
    // `fault_stats` 只有 open_events
    expect(w.text()).toContain('2')
    // `recent_faults.events` 的标题/规则/发现时间
    expect(w.text()).toContain('high latency')
    expect(w.text()).toContain('latency')
    // `recent_upgrades.items` 的实例与版本
    expect(w.text()).toContain('n-001')
    // 下载统计四个真源键
    expect(w.text()).toContain('100')
    expect(w.text()).toContain('25')
    // ★★ 后端**不返回**的旧字段不得再出现（★ 旧模板渲染的「—」就是它们 ★★）
    expect(w.text()).not.toContain('1天 1小时')
  })

  it('hides optional sections when backend omits data', async () => {
    mockedGet.mockResolvedValueOnce({
      generated_at: '2026-10-17T08:00:00.000Z',
      center_stats: { total_instances: 0, online_instances: 0, offline_instances: 0, degraded_instances: 0 },
    } as never)
    const w = mount(OpsOverviewView, { global: { plugins: [testI18n] } })
    await flushPromises()
    // 缺 region / deployment / data_plane / fault / upgrade / download / runtime 隐藏 → 仅 中心实例 + 许可证 可见 = 2 节
    const sections = w.findAll('.oo-section')
    expect(sections.length).toBe(2)
    // 全 0 不应渲染区域 / 部署 / 升级表
    expect(w.findAll('.oo-table').length).toBe(0)
  })

  it('shows error message on fetch failure and refresh works after recovery', async () => {
    mockedGet.mockRejectedValueOnce(new Error('forbidden'))
    const w = mount(OpsOverviewView, { global: { plugins: [testI18n] } })
    await flushPromises()
    expect(w.find('.oo-error').exists()).toBe(true)
    expect(w.text()).toContain('forbidden')
    expect(w.findAll('.oo-section')).toHaveLength(0)
    // 重试成功
    mockedGet.mockResolvedValueOnce(SAMPLE as never)
    await w.find('.btn').trigger('click')
    await flushPromises()
    expect(w.find('.oo-error').exists()).toBe(false)
    expect(w.findAll('.oo-section')).toHaveLength(9)
  })
})
