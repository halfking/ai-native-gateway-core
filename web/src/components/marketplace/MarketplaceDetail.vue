<!-- ★★ 2026-12-12 12h 审计轮 · Marketplace 链路**未接线** ★★
     ① 后端 /api/v1/marketplace/* 无任何 Go 实现（本页请求必然 404）；
     ② 前端从未注册路由（本页不可达）；
     ③ 本组件内是硬编码占位数据，安装/卸载无真实副作用。
     ⇒ 本页是「占位实现」不是「可用功能」；待属主拍板「落地后端 or 整条摘除」。
     ⇒ 页面上任何"已安装/可购买"字样都不代表真实状态。 -->

<template>
  <div class="marketplace-detail" v-loading="loading">
    <div v-if="plugin" class="detail-content">
      <div class="detail-header">
        <el-button @click="$emit('back')" icon="ArrowLeft">返回</el-button>
        <div class="header-info">
          <h2>{{ plugin.display_name }}</h2>
          <el-tag :type="getStatusType(plugin.status)" size="large">
            {{ plugin.status }}
          </el-tag>
        </div>
      </div>

      <el-row :gutter="24">
        <el-col :span="16">
          <el-card class="info-card">
            <template #header>
              <span>插件描述</span>
            </template>
            <div class="long-description" v-html="plugin.long_description"></div>
          </el-card>

          <el-card class="info-card">
            <template #header>
              <span>截图</span>
            </template>
            <div class="screenshots">
              <el-image
                v-for="(screenshot, index) in plugin.screenshots"
                :key="index"
                :src="screenshot"
                :preview-src-list="plugin.screenshots"
                fit="cover"
                class="screenshot"
              />
            </div>
          </el-card>

          <el-card class="info-card">
            <template #header>
              <span>兼容性</span>
            </template>
            <el-tag v-for="version in plugin.compatibility" :key="version" class="compat-tag">
              {{ version }}
            </el-tag>
          </el-card>
        </el-col>

        <el-col :span="8">
          <el-card class="sidebar-card">
            <div class="plugin-meta">
              <div class="meta-item">
                <span class="label">版本</span>
                <span class="value">{{ plugin.version }}</span>
              </div>
              <div class="meta-item">
                <span class="label">作者</span>
                <span class="value">{{ plugin.author }}</span>
              </div>
              <div class="meta-item">
                <span class="label">下载量</span>
                <span class="value">{{ plugin.downloads }}</span>
              </div>
              <div class="meta-item">
                <span class="label">评分</span>
                <el-rate v-model="plugin.rating" disabled show-score />
              </div>
              <div class="meta-item">
                <span class="label">发布时间</span>
                <span class="value">{{ formatDate(plugin.published_at) }}</span>
              </div>
              <div class="meta-item">
                <span class="label">更新时间</span>
                <span class="value">{{ formatDate(plugin.updated_at) }}</span>
              </div>
            </div>

            <el-divider />

            <div class="actions">
              <el-button
                type="primary"
                size="large"
                :disabled="plugin.is_installed"
                @click="handleInstall"
                block
              >
                {{ plugin.is_installed ? '已安装' : '安装插件' }}
              </el-button>
              
              <el-button
                v-if="plugin.is_installed"
                type="danger"
                size="large"
                @click="handleUninstall"
                block
              >
                卸载插件
              </el-button>
            </div>

            <el-divider />

            <div class="links">
              <el-link v-if="plugin.homepage" :href="plugin.homepage" target="_blank" icon="Link">
                主页
              </el-link>
              <el-link v-if="plugin.repository" :href="plugin.repository" target="_blank" icon="Link">
                仓库
              </el-link>
            </div>
          </el-card>

          <el-card class="sidebar-card">
            <template #header>
              <span>标签</span>
            </template>
            <el-tag v-for="tag in plugin.tags" :key="tag" class="tag-item">
              {{ tag }}
            </el-tag>
          </el-card>
        </el-col>
      </el-row>
    </div>
  </div>
</template>

<script setup lang="ts">
import { ref, onMounted } from 'vue'
import { ElButton, ElCard, ElCol, ElDivider, ElImage, ElLink, ElMessage, ElRate, ElRow, ElTag } from 'element-plus'

interface MarketplacePlugin {
  plugin_id: string
  display_name: string
  version: string
  status: string
  description: string
  long_description: string
  author: string
  homepage?: string
  repository?: string
  tags: string[]
  downloads: number
  rating: number
  screenshots?: string[]
  published_at: string
  updated_at: string
  compatibility: string[]
  is_installed: boolean
}

const props = defineProps<{
  pluginId: string
}>()

defineEmits<{
  back: []
}>()

const loading = ref(false)
const plugin = ref<MarketplacePlugin | null>(null)

function getStatusType(status: string): 'success' | 'warning' | 'danger' | 'info' {
  const statusMap: Record<string, 'success' | 'warning' | 'danger' | 'info'> = {
    'available': 'success',
    'beta': 'warning',
    'deprecated': 'danger',
    'preview': 'info'
  }
  return statusMap[status] || 'info'
}

function formatDate(dateString: string): string {
  return new Date(dateString).toLocaleDateString('zh-CN')
}

async function handleInstall() {
  try {
    loading.value = true
    // TODO: Call install API
    await new Promise(resolve => setTimeout(resolve, 1000))
    ElMessage.success('插件安装成功')
    await loadPluginDetail()
  } catch (error) {
    ElMessage.error('插件安装失败')
  } finally {
    loading.value = false
  }
}

async function handleUninstall() {
  try {
    loading.value = true
    // TODO: Call uninstall API
    await new Promise(resolve => setTimeout(resolve, 1000))
    ElMessage.success('插件卸载成功')
    await loadPluginDetail()
  } catch (error) {
    ElMessage.error('插件卸载失败')
  } finally {
    loading.value = false
  }
}

async function loadPluginDetail() {
  loading.value = true
  try {
    // TODO: Replace with actual API call
    plugin.value = {
      plugin_id: props.pluginId,
      display_name: 'Provider Pool Plugin',
      version: '1.0.0',
      status: 'available',
      description: '智能代理池插件，支持多种负载均衡策略',
      long_description: '<h3>功能特性</h3><ul><li>支持轮询、加权、最少连接三种负载均衡策略</li><li>自动健康检查和故障转移</li><li>配置热重载</li><li>详细的监控指标</li></ul>',
      author: 'LLM Gateway Team',
      homepage: 'https://github.com/example/provider-pool',
      repository: 'https://github.com/example/provider-pool',
      tags: ['loadbalancer', 'proxy', 'high-availability'],
      downloads: 1250,
      rating: 4.8,
      screenshots: [],
      published_at: '2024-01-01T00:00:00Z',
      updated_at: '2024-06-15T00:00:00Z',
      compatibility: ['v2.0+', 'v2.5+'],
      is_installed: false
    }
  } finally {
    loading.value = false
  }
}

onMounted(() => {
  loadPluginDetail()
})
</script>

<style scoped>
.marketplace-detail {
  padding: 16px;
}

.detail-header {
  margin-bottom: 24px;
}

.header-info {
  display: flex;
  align-items: center;
  gap: 16px;
  margin-top: 16px;
}

.header-info h2 {
  margin: 0;
  font-size: 24px;
  font-weight: 600;
}

.info-card {
  margin-bottom: 16px;
}

.long-description {
  line-height: 1.6;
}

.screenshots {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(200px, 1fr));
  gap: 16px;
}

.screenshot {
  width: 100%;
  height: 150px;
  border-radius: 4px;
}

.compat-tag {
  margin-right: 8px;
  margin-bottom: 8px;
}

.sidebar-card {
  margin-bottom: 16px;
}

.plugin-meta {
  display: flex;
  flex-direction: column;
  gap: 16px;
}

.meta-item {
  display: flex;
  justify-content: space-between;
  align-items: center;
}

.meta-item .label {
  color: #909399;
  font-size: 14px;
}

.meta-item .value {
  font-weight: 500;
}

.actions {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.links {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.tag-item {
  margin-right: 8px;
  margin-bottom: 8px;
}
</style>
