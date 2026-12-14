<!-- ★★ 2026-12-12 12h 审计轮 · Marketplace 链路的真实状态（2026-12-14 12h 审计轮订正）★★
     ★ 2026-12-14 订正（★ 原注释与代码状态相反、且是**反向误导** ★）：
       ① 后端 /api/v1/marketplace/* **已有 Go 实现**（admin/marketplace.go 的 5 个 handler）
          ⇒ 原注释「无任何 Go 实现、必然 404」不成立；
       ② 本页**已注册路由**（web/src/router.ts 的 /marketplace）⇒ 原注释「不可达」不成立；
       ③ ★★ 但那 5 个 handler 返回的是**硬编码 mock**（0 次 DB 访问）⇒ 且自 2026-12-14 起
          **缺省关闭**（LLM_GATEWAY_MARKETPLACE_ENABLED=1 才开）⇒ 生产上返回 503。
     ★★ 本页仍是「占位实现」不是「可用功能」★★
     ⇒ 页面上任何"已安装/可购买"字样都不代表真实状态 ⇒ 故模板顶部有明确告警条。
     ⇒ 待属主拍板：「真接后端 or 整条摘除」（见 docs/12小时内修订审计-2026-12-14-*.md §五）。 -->

<template>
  <div class="marketplace-list">
    <!-- ★ 2026-12-14 12h 审计轮补：占位数据必须**在页面上说清楚** ⇒ ★
         否则用户会把「已安装 / 下载量 / 评分」当成真实插件状态 ★ -->
    <el-alert
      type="warning"
      :closable="false"
      show-icon
      title="插件市场尚未接入真实后端"
      description="下列条目为占位示例数据，不代表任何已安装或可购买的真实插件；插件市场 mock API 默认关闭。"
      class="marketplace-notice"
    />

    <div class="search-filter">
      <el-input
        v-model="searchQuery"
        placeholder="搜索插件..."
        prefix-icon="Search"
        clearable
        @input="handleSearch"
        class="search-input"
      />
      <el-select v-model="categoryFilter" placeholder="分类筛选" clearable class="category-select">
        <el-option label="全部分类" value="" />
        <el-option label="数据源" value="datasource" />
        <el-option label="认证" value="auth" />
        <el-option label="监控" value="monitoring" />
        <el-option label="缓存" value="cache" />
        <el-option label="负载均衡" value="loadbalancer" />
      </el-select>
    </div>

    <div v-loading="loading" class="plugin-grid">
      <el-empty v-if="!loading && filteredPlugins.length === 0" description="未找到插件" />
      
      <el-row v-else :gutter="16">
        <el-col
          v-for="plugin in filteredPlugins"
          :key="plugin.plugin_id"
          :xs="24"
          :sm="12"
          :md="8"
          :lg="6"
        >
          <el-card class="plugin-card" shadow="hover" @click="handleViewDetails(plugin.plugin_id)">
            <template #header>
              <div class="card-header">
                <span class="plugin-name">{{ plugin.display_name }}</span>
                <el-tag :type="getStatusType(plugin.status)" size="small">
                  {{ plugin.status }}
                </el-tag>
              </div>
            </template>

            <div class="plugin-info">
              <p class="description">{{ plugin.description }}</p>
              <div class="meta-info">
                <span class="version">v{{ plugin.version }}</span>
                <span class="author">{{ plugin.author }}</span>
              </div>
              <div class="stats">
                <span class="downloads">下载: {{ plugin.downloads }}</span>
                <span class="rating">评分: {{ plugin.rating }}/5</span>
              </div>
            </div>

            <template #footer>
              <el-button
                type="primary"
                size="small"
                :disabled="plugin.installed"
                @click.stop="handleInstall(plugin.plugin_id)"
              >
                {{ plugin.installed ? '已安装' : '安装' }}
              </el-button>
            </template>
          </el-card>
        </el-col>
      </el-row>
    </div>
  </div>
</template>

<script setup lang="ts">
import { ref, computed, onMounted } from 'vue'
import { ElAlert, ElButton, ElCard, ElCol, ElEmpty, ElInput, ElMessage, ElOption, ElRow, ElSelect, ElTag } from 'element-plus'

interface MarketplacePlugin {
  plugin_id: string
  display_name: string
  description: string
  version: string
  author: string
  status: string
  installed: boolean
  downloads: number
  rating: number
  category: string
}

const loading = ref(false)
const plugins = ref<MarketplacePlugin[]>([])
const searchQuery = ref('')
const categoryFilter = ref('')

const filteredPlugins = computed(() => {
  return plugins.value.filter(plugin => {
    const matchesSearch = !searchQuery.value || 
      plugin.display_name.toLowerCase().includes(searchQuery.value.toLowerCase()) ||
      plugin.description.toLowerCase().includes(searchQuery.value.toLowerCase())
    
    const matchesCategory = !categoryFilter.value || plugin.category === categoryFilter.value
    
    return matchesSearch && matchesCategory
  })
})

function getStatusType(status: string): 'success' | 'warning' | 'danger' | 'info' {
  const statusMap: Record<string, 'success' | 'warning' | 'danger' | 'info'> = {
    'available': 'success',
    'beta': 'warning',
    'deprecated': 'danger',
    'preview': 'info'
  }
  return statusMap[status] || 'info'
}

function handleSearch() {
  // Search is reactive via computed property
}

function handleViewDetails(pluginId: string) {
  // Emit event to parent to show detail view
  console.log('View details:', pluginId)
}

async function handleInstall(pluginId: string) {
  // ★ 2026-12-14 12h 审计轮修：★ 原实现是「sleep 1s ⇒ 弹『插件安装成功』」★
  // ★ ⇒ ★ 那是**假成功**（★ 与 installer-gui 那处同款病根 ★：★ 比直接报错更坏、
  // ★   因为它会让用户以为装好了 ★）★ ⇒ ★ 改成**如实告知尚未接入** ★
  // ★ ⇒ 真接后端后，这里应改为调用 web/src/api/marketplace.ts 的 installPlugin ★
  // ★   （★ 该客户端本轮已把请求形态改成后端真实形态：POST /install + body ★）★。
  ElMessage.warning('插件市场尚未接入真实后端，当前为占位数据，暂不能安装')
  void pluginId
}

async function loadPlugins() {
  loading.value = true
  try {
    // TODO: Replace with actual API call
    plugins.value = [
      {
        plugin_id: 'c06-provider',
        display_name: 'Provider Pool Plugin',
        description: '智能代理池插件，支持多种负载均衡策略',
        version: '1.0.0',
        author: 'LLM Gateway Team',
        status: 'available',
        installed: true,
        downloads: 1250,
        rating: 4.8,
        category: 'loadbalancer'
      },
      {
        plugin_id: 'redis-cache',
        display_name: 'Redis Cache',
        description: 'Redis 缓存插件，提升响应速度',
        version: '2.1.0',
        author: 'Cache Team',
        status: 'available',
        installed: false,
        downloads: 3400,
        rating: 4.5,
        category: 'cache'
      }
    ]
  } finally {
    loading.value = false
  }
}

onMounted(() => {
  loadPlugins()
})
</script>

<style scoped>
.marketplace-notice {
  margin-bottom: 16px;
}

.marketplace-list {
  padding: 16px;
}

.search-filter {
  display: flex;
  gap: 16px;
  margin-bottom: 24px;
}

.search-input {
  flex: 1;
}

.category-select {
  width: 200px;
}

.plugin-grid {
  min-height: 400px;
}

.plugin-card {
  cursor: pointer;
  transition: transform 0.2s;
  height: 100%;
}

.plugin-card:hover {
  transform: translateY(-4px);
}

.card-header {
  display: flex;
  justify-content: space-between;
  align-items: center;
}

.plugin-name {
  font-weight: 600;
  font-size: 16px;
}

.plugin-info {
  min-height: 150px;
}

.description {
  color: #606266;
  font-size: 14px;
  margin-bottom: 12px;
  line-height: 1.5;
}

.meta-info {
  display: flex;
  justify-content: space-between;
  margin-bottom: 8px;
  font-size: 13px;
  color: #909399;
}

.stats {
  display: flex;
  justify-content: space-between;
  font-size: 12px;
  color: #909399;
}
</style>
