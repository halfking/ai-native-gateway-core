<script setup lang="ts">
import { ref, onMounted, computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { getEnvVars, type EnvVarItem, type EnvVarsResponse } from '../api/settings'

const { t } = useI18n()

const loading = ref(false)
const error = ref<string | null>(null)
const data = ref<EnvVarsResponse | null>(null)
const filterCategory = ref<string>('')

const categories = computed(() => {
  if (!data.value) return []
  const cats = new Set(data.value.items.map(it => it.category))
  return ['', ...Array.from(cats)].map(c => ({
    key: c,
    label: c === '' ? t('settings.envVars.categoryAll') : categoryLabel(c)
  }))
})

const filteredItems = computed(() => {
  if (!data.value) return []
  if (!filterCategory.value) return data.value.items
  return data.value.items.filter(it => it.category === filterCategory.value)
})

function categoryLabel(cat: string): string {
  const map: Record<string, string> = {
    infrastructure: t('settings.envVars.category.infrastructure'),
    security: t('settings.envVars.category.security'),
    server: t('settings.envVars.category.server'),
    logging: t('settings.envVars.category.logging'),
    upstream: t('settings.envVars.category.upstream'),
    timeout: t('settings.envVars.category.timeout'),
    session: t('settings.envVars.category.session'),
    authentication: t('settings.envVars.category.authentication'),
    config: t('settings.envVars.category.config'),
    network: t('settings.envVars.category.network'),
    features: t('settings.envVars.category.features'),
    other: t('settings.envVars.category.other'),
  }
  return map[cat] || cat
}

async function load() {
  loading.value = true
  error.value = null
  try {
    data.value = await getEnvVars()
  } catch (e: any) {
    error.value = e.message || t('settings.envVars.loadFailed')
  } finally {
    loading.value = false
  }
}

onMounted(() => {
  load()
})
</script>

<template>
  <div class="env-vars-view">
    <div class="header">
      <h2>{{ t('settings.envVars.title') }}</h2>
      <p class="hint">{{ t('settings.envVars.hint') }}</p>
      <button class="btn btn-secondary" @click="load">
        {{ t('common.refresh') }}
      </button>
    </div>

    <div v-if="error" class="error-banner">{{ error }}</div>
    <div v-if="loading" class="loading">{{ t('common.loading') }}</div>

    <div v-else-if="data" class="content">
      <!-- 分类过滤 -->
      <div class="category-filter">
        <button
          v-for="cat in categories"
          :key="cat.key"
          class="cat-btn"
          :class="{ active: filterCategory === cat.key }"
          @click="filterCategory = cat.key"
        >
          {{ cat.label }}
        </button>
      </div>

      <!-- 环境变量表格 -->
      <div class="table-wrapper">
        <table class="env-table">
          <thead>
            <tr>
              <th>{{ t('settings.envVars.colKey') }}</th>
              <th>{{ t('settings.envVars.colValue') }}</th>
              <th>{{ t('settings.envVars.colCategory') }}</th>
              <th>{{ t('settings.envVars.colDescription') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="item in filteredItems" :key="item.key">
              <td>
                <code class="env-key">{{ item.key }}</code>
                <span v-if="item.sensitive" class="sensitive-badge">
                  {{ t('settings.envVars.sensitive') }}
                </span>
              </td>
              <td>
                <code class="env-value" :class="{ masked: item.sensitive }">
                  {{ item.value || t('settings.envVars.notSet') }}
                </code>
              </td>
              <td>
                <span class="category-badge">{{ categoryLabel(item.category) }}</span>
              </td>
              <td class="desc-col">{{ item.description }}</td>
            </tr>
          </tbody>
        </table>
      </div>

      <!-- 配置文件信息 -->
      <div class="config-file-info">
        <div class="info-item">
          <span class="label">{{ t('settings.envVars.configFile') }}:</span>
          <code>{{ data.config_file_path }}</code>
          <span :class="data.config_file_exists ? 'badge-success' : 'badge-warning'">
            {{ data.config_file_exists ? t('settings.envVars.fileExists') : t('settings.envVars.fileNotExists') }}
          </span>
        </div>
        <div class="info-item">
          <span class="label">{{ t('settings.envVars.collectedAt') }}:</span>
          <span>{{ new Date(data.collected_at).toLocaleString() }}</span>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.env-vars-view {
  padding: 20px;
  max-width: 1400px;
  margin: 0 auto;
}

.header {
  display: flex;
  align-items: center;
  gap: 16px;
  margin-bottom: 20px;
}

.header h2 {
  flex: 1;
  margin: 0;
  font-size: 24px;
}

.hint {
  color: #666;
  font-size: 14px;
  margin: 8px 0;
}

.error-banner {
  background: #fee;
  color: #c33;
  padding: 12px;
  border-radius: 4px;
  margin-bottom: 16px;
}

.loading {
  text-align: center;
  padding: 40px;
  color: #666;
}

.category-filter {
  display: flex;
  gap: 8px;
  margin-bottom: 16px;
  flex-wrap: wrap;
}

.cat-btn {
  padding: 6px 12px;
  border: 1px solid #ddd;
  background: white;
  border-radius: 4px;
  cursor: pointer;
  font-size: 14px;
  transition: all 0.2s;
}

.cat-btn:hover {
  border-color: #409eff;
  color: #409eff;
}

.cat-btn.active {
  background: var(--accent);
  color: var(--on-primary);
  border-color: #409eff;
}

.table-wrapper {
  overflow-x: auto;
  background: white;
  border-radius: 4px;
  border: 1px solid #eee;
}

.env-table {
  width: 100%;
  border-collapse: collapse;
}

.env-table th,
.env-table td {
  padding: 12px;
  text-align: left;
  border-bottom: 1px solid #eee;
}

.env-table th {
  background: #f5f7fa;
  font-weight: 600;
  font-size: 14px;
  color: #333;
}

.env-table tbody tr:hover {
  background: #f9f9f9;
}

.env-key {
  font-family: 'Monaco', 'Menlo', 'Courier New', monospace;
  font-size: 13px;
  background: #f5f5f5;
  padding: 2px 6px;
  border-radius: 3px;
}

.env-value {
  font-family: 'Monaco', 'Menlo', 'Courier New', monospace;
  font-size: 13px;
  background: #f5f5f5;
  padding: 2px 6px;
  border-radius: 3px;
  display: inline-block;
  max-width: 300px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.env-value.masked {
  color: #999;
}

.sensitive-badge {
  display: inline-block;
  margin-left: 8px;
  padding: 2px 6px;
  background: #fff3e0;
  color: #ff9800;
  font-size: 11px;
  border-radius: 3px;
  font-weight: 600;
}

.category-badge {
  display: inline-block;
  padding: 4px 8px;
  background: #e3f2fd;
  color: #1976d2;
  font-size: 12px;
  border-radius: 3px;
}

.desc-col {
  color: #666;
  font-size: 13px;
  max-width: 400px;
}

.config-file-info {
  margin-top: 20px;
  padding: 16px;
  background: #f9f9f9;
  border-radius: 4px;
}

.info-item {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-bottom: 8px;
  font-size: 14px;
}

.info-item .label {
  font-weight: 600;
  color: #666;
}

.info-item code {
  font-family: 'Monaco', 'Menlo', 'Courier New', monospace;
  background: white;
  padding: 2px 6px;
  border-radius: 3px;
  font-size: 13px;
}

.badge-success {
  padding: 2px 8px;
  background: #d4edda;
  color: #155724;
  border-radius: 3px;
  font-size: 12px;
}

.badge-warning {
  padding: 2px 8px;
  background: #fff3cd;
  color: #856404;
  border-radius: 3px;
  font-size: 12px;
}
</style>
