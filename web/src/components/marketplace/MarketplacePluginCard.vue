<!-- ★★ 2026-12-12 12h 审计轮 · Marketplace 链路**未接线** ★★
     ① 后端 /api/v1/marketplace/* 无任何 Go 实现（本页请求必然 404）；
     ② 前端从未注册路由（本页不可达）；
     ③ 本组件内是硬编码占位数据，安装/卸载无真实副作用。
     ⇒ 本页是「占位实现」不是「可用功能」；待属主拍板「落地后端 or 整条摘除」。
     ⇒ 页面上任何"已安装/可购买"字样都不代表真实状态。 -->

<template>
  <el-card class="marketplace-plugin-card" shadow="hover">
    <template #header>
      <div class="card-header">
        <el-avatar :src="plugin.icon_url" :size="48" />
        <div class="plugin-title">
          <h3>{{ plugin.display_name }}</h3>
          <el-rate v-model="plugin.rating" disabled show-score />
        </div>
        <el-tag v-if="plugin.installed" type="success" size="small">已安装</el-tag>
        <el-tag v-else-if="plugin.purchased" type="info" size="small">已购买</el-tag>
      </div>
    </template>

    <div class="card-body">
      <p class="description">{{ plugin.description }}</p>
      
      <div class="tags">
        <el-tag v-for="tag in plugin.tags.slice(0, 3)" :key="tag" size="small">
          {{ tag }}
        </el-tag>
      </div>

      <div class="stats">
        <el-icon><Download /></el-icon>
        <span>{{ formatNumber(plugin.downloads_count) }} 次下载</span>
        <el-icon><ChatDotRound /></el-icon>
        <span>{{ plugin.reviews_count }} 条评价</span>
      </div>

      <div class="pricing">
        <template v-if="plugin.pricing.type === 'free'">
          <span class="price-free">免费</span>
        </template>
        <template v-else-if="plugin.pricing.type === 'one_time'">
          <span class="price">¥{{ plugin.pricing.price }}</span>
          <span class="price-label">一次性购买</span>
        </template>
        <template v-else-if="plugin.pricing.type === 'subscription'">
          <span class="price">¥{{ plugin.pricing.price }}</span>
          <span class="price-label">/{{ plugin.pricing.billing_period === 'monthly' ? '月' : '年' }}</span>
        </template>
        <template v-else>
          <span class="price-label">按量计费</span>
        </template>
      </div>
    </div>

    <template #footer>
      <div class="card-footer">
        <el-button v-if="plugin.installed" type="primary" @click="$emit('view-details', plugin.plugin_id)">
          查看详情
        </el-button>
        <el-button v-else-if="plugin.purchased" type="success" @click="$emit('install', plugin.plugin_id)">
          安装插件
        </el-button>
        <el-button v-else type="primary" @click="$emit('purchase', plugin.plugin_id)">
          {{ plugin.pricing.type === 'free' ? '立即安装' : '立即购买' }}
        </el-button>
        <el-button text @click="$emit('view-details', plugin.plugin_id)">详情</el-button>
      </div>
    </template>
  </el-card>
</template>

<script setup lang="ts">
import { Download, ChatDotRound } from '@element-plus/icons-vue'
import type { MarketplacePlugin } from '@/types/marketplace.types'
import { ElAvatar, ElButton, ElCard, ElIcon, ElRate, ElTag } from 'element-plus'

defineProps<{
  plugin: MarketplacePlugin
}>()

defineEmits<{
  'view-details': [pluginId: string]
  'purchase': [pluginId: string]
  'install': [pluginId: string]
}>()

function formatNumber(num: number): string {
  if (num >= 1000000) return `${(num / 1000000).toFixed(1)}M`
  if (num >= 1000) return `${(num / 1000).toFixed(1)}K`
  return num.toString()
}
</script>

<style scoped>
.marketplace-plugin-card {
  height: 100%;
}

.card-header {
  display: flex;
  align-items: center;
  gap: 12px;
}

.plugin-title {
  flex: 1;
}

.plugin-title h3 {
  margin: 0 0 4px 0;
  font-size: 16px;
}

.card-body {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.description {
  color: #606266;
  font-size: 14px;
  line-height: 1.5;
  margin: 0;
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
}

.tags {
  display: flex;
  gap: 8px;
  flex-wrap: wrap;
}

.stats {
  display: flex;
  align-items: center;
  gap: 8px;
  color: #909399;
  font-size: 13px;
}

.pricing {
  display: flex;
  align-items: baseline;
  gap: 4px;
  margin-top: 8px;
}

.price {
  font-size: 24px;
  font-weight: bold;
  color: #409eff;
}

.price-free {
  font-size: 20px;
  font-weight: bold;
  color: #67c23a;
}

.price-label {
  color: #909399;
  font-size: 14px;
}

.card-footer {
  display: flex;
  gap: 8px;
}
</style>
