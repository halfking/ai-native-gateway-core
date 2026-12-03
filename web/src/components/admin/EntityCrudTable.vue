<script setup lang="ts">
/**
 * EntityCrudTable.vue - 通用实体 CRUD 表格组件
 * 
 * 设计目标：
 * - 统一用户/组织/租户等实体管理页面的表格和 CRUD 操作
 * - 响应式设计：桌面显示表格，移动端显示卡片
 * - 可配置的列、筛选器、操作按钮
 * 
 * 使用示例：
 * ```vue
 * <EntityCrudTable
 *   :items="users"
 *   :columns="userColumns"
 *   :filters="userFilters"
 *   :actions="userActions"
 *   @create="handleCreate"
 *   @update="handleUpdate"
 *   @delete="handleDelete"
 * />
 * ```
 * 
 * 2026-12-02: 初始版本，提取自 OrgsView.vue 的 ResponsiveDataView 模式
 */

import { computed, ref } from 'vue'
import ResponsiveDataView from '../ui/ResponsiveDataView.vue'
import type { CardField } from '../ui/CardList.vue'

export interface Column {
  key: string
  label: string
  sortable?: boolean
  format?: (value: any, row: any) => string
  class?: string
}

export interface Filter {
  key: string
  label: string
  type: 'search' | 'select' | 'checkbox'
  options?: { value: string; label: string }[]
  placeholder?: string
}

export interface Action {
  key: string
  label: string
  icon?: string
  variant?: 'primary' | 'secondary' | 'danger'
  permission?: string
  handler: (item: any) => void | Promise<void>
}

interface Props {
  // 数据
  items: any[]
  loading?: boolean
  
  // 表格配置
  columns: Column[]
  titleField?: string      // 卡片模式标题**行字段名**（默认 'name'；非 i18n 键，故不用 titleKey 名——那会被 i18n scanner 误收）
  subtitleKeys?: string[]  // 卡片模式副标题字段
  
  // 筛选器
  filters?: Filter[]
  
  // 操作
  actions?: Action[]
  rowClickable?: boolean
  createLabel?: string
  
  // 分页
  pagination?: {
    page: number
    pageSize: number
    total: number
  }
  
  // 样式
  tableMinWidth?: string
  emptyText?: string
}

const props = withDefaults(defineProps<Props>(), {
  loading: false,
  titleField: 'name',
  subtitleKeys: () => [],
  filters: () => [],
  actions: () => [],
  rowClickable: true,
  createLabel: '创建',
  tableMinWidth: '800px',
  emptyText: '暂无数据'
})

const emit = defineEmits<{
  create: []
  rowClick: [item: any]
  update: [item: any]
  delete: [item: any]
  filterChange: [filters: Record<string, any>]
  pageChange: [page: number]
}>()

// ── 筛选状态 ──────────────────────────────────────────────
const filterValues = ref<Record<string, any>>({})

const filteredItems = computed(() => {
  let result = props.items

  // 应用所有筛选器
  for (const filter of props.filters) {
    const value = filterValues.value[filter.key]
    if (!value) continue

    if (filter.type === 'search') {
      const searchLower = value.toLowerCase()
      result = result.filter(item => {
        const fieldValue = String(item[filter.key] || '').toLowerCase()
        return fieldValue.includes(searchLower)
      })
    } else if (filter.type === 'select') {
      result = result.filter(item => item[filter.key] === value)
    } else if (filter.type === 'checkbox') {
      if (value === true) {
        result = result.filter(item => item[filter.key])
      }
    }
  }

  return result
})

function onFilterChange(key: string, value: any) {
  filterValues.value[key] = value
  emit('filterChange', { ...filterValues.value })
}

function resetFilters() {
  filterValues.value = {}
  emit('filterChange', {})
}

// ── 卡片字段映射 ──────────────────────────────────────────
const cardFields = computed<CardField[]>(() => {
  return props.columns.slice(0, 4).map(col => ({
    key: col.key,
    label: col.label,
    format: col.format
  }))
})

// ── 操作处理 ──────────────────────────────────────────────
function handleRowClick(item: any) {
  if (props.rowClickable) {
    emit('rowClick', item)
  }
}

function handleAction(action: Action, item: any) {
  action.handler(item)
}
</script>

<template>
  <div class="entity-crud-table">
    <!-- 顶部操作栏 -->
    <div class="crud-header">
      <div class="crud-actions">
        <button 
          v-if="actions.some(a => a.key === 'create')"
          class="btn btn-primary"
          @click="emit('create')"
        >
          {{ createLabel }}
        </button>
      </div>

      <!-- 筛选器 -->
      <div v-if="filters.length > 0" class="crud-filters">
        <template v-for="filter in filters" :key="filter.key">
          <!-- 搜索框 -->
          <input
            v-if="filter.type === 'search'"
            v-model="filterValues[filter.key]"
            type="text"
            :placeholder="filter.placeholder || filter.label"
            class="filter-input"
            @input="onFilterChange(filter.key, ($event.target as HTMLInputElement).value)"
          />

          <!-- 下拉选择 -->
          <select
            v-else-if="filter.type === 'select'"
            v-model="filterValues[filter.key]"
            class="filter-select"
            @change="onFilterChange(filter.key, ($event.target as HTMLSelectElement).value)"
          >
            <option value="">{{ filter.placeholder || `全部${filter.label}` }}</option>
            <option
              v-for="opt in filter.options"
              :key="opt.value"
              :value="opt.value"
            >
              {{ opt.label }}
            </option>
          </select>

          <!-- 复选框 -->
          <label v-else-if="filter.type === 'checkbox'" class="filter-checkbox">
            <input
              v-model="filterValues[filter.key]"
              type="checkbox"
              @change="onFilterChange(filter.key, ($event.target as HTMLInputElement).checked)"
            />
            {{ filter.label }}
          </label>
        </template>

        <button
          v-if="Object.keys(filterValues).length > 0"
          class="btn btn-secondary btn-sm"
          @click="resetFilters"
        >
          重置
        </button>
      </div>
    </div>

    <!-- 加载状态 -->
    <div v-if="loading" class="crud-loading">
      <span class="spinner"></span> 加载中...
    </div>

    <!-- 响应式数据视图 -->
    <ResponsiveDataView
      v-else
      :rows="filteredItems"
      :title-key="titleField"
      :subtitle-keys="subtitleKeys"
      :fields="cardFields"
      :table-min-width="tableMinWidth"
      :clickable="rowClickable"
      :clickable-label="columns[0]?.label || '名称'"
      :empty="filteredItems.length === 0"
      :empty-text="emptyText"
      @row-click="handleRowClick"
    >
      <!-- 表格插槽 -->
      <template #table>
        <table class="table entity-table">
          <thead>
            <tr>
              <th v-for="col in columns" :key="col.key" :class="col.class">
                {{ col.label }}
              </th>
              <th v-if="actions.length > 0" class="actions-column">操作</th>
            </tr>
          </thead>
          <tbody>
            <tr
              v-for="item in filteredItems"
              :key="item.id"
              :class="{ clickable: rowClickable }"
              @click="handleRowClick(item)"
            >
              <td v-for="col in columns" :key="col.key" :class="col.class">
                {{ col.format ? col.format(item[col.key], item) : item[col.key] }}
              </td>
              <td v-if="actions.length > 0" class="actions-cell" @click.stop>
                <button
                  v-for="action in actions.filter(a => a.key !== 'create')"
                  :key="action.key"
                  :class="['btn', 'btn-sm', `btn-${action.variant || 'secondary'}`]"
                  @click="handleAction(action, item)"
                >
                  {{ action.label }}
                </button>
              </td>
            </tr>
          </tbody>
        </table>
      </template>
    </ResponsiveDataView>

    <!-- 分页 -->
    <div v-if="pagination" class="crud-pagination">
      <button
        class="btn btn-secondary btn-sm"
        :disabled="pagination.page <= 1"
        @click="emit('pageChange', pagination.page - 1)"
      >
        上一页
      </button>
      <span class="pagination-info">
        第 {{ pagination.page }} 页 / 共 {{ Math.ceil(pagination.total / pagination.pageSize) }} 页
      </span>
      <button
        class="btn btn-secondary btn-sm"
        :disabled="pagination.page >= Math.ceil(pagination.total / pagination.pageSize)"
        @click="emit('pageChange', pagination.page + 1)"
      >
        下一页
      </button>
    </div>
  </div>
</template>

<style scoped>
.entity-crud-table {
  display: flex;
  flex-direction: column;
  gap: 1rem;
}

.crud-header {
  display: flex;
  justify-content: space-between;
  align-items: center;
  flex-wrap: wrap;
  gap: 1rem;
}

.crud-actions {
  display: flex;
  gap: 0.5rem;
}

.crud-filters {
  display: flex;
  gap: 0.5rem;
  flex-wrap: wrap;
  align-items: center;
}

.filter-input,
.filter-select {
  padding: 0.5rem;
  border: 1px solid #ddd;
  border-radius: 4px;
  font-size: 0.875rem;
}

.filter-input {
  min-width: 200px;
}

.filter-checkbox {
  display: flex;
  align-items: center;
  gap: 0.5rem;
  font-size: 0.875rem;
}

.crud-loading {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 0.5rem;
  padding: 2rem;
  color: #666;
}

.spinner {
  display: inline-block;
  width: 1rem;
  height: 1rem;
  border: 2px solid #ddd;
  border-top-color: #333;
  border-radius: 50%;
  animation: spin 0.6s linear infinite;
}

@keyframes spin {
  to { transform: rotate(360deg); }
}

.entity-table {
  width: 100%;
}

.entity-table tr.clickable {
  cursor: pointer;
}

.entity-table tr.clickable:hover {
  background-color: #f5f5f5;
}

.actions-column {
  width: 150px;
  text-align: right;
}

.actions-cell {
  display: flex;
  gap: 0.5rem;
  justify-content: flex-end;
}

.crud-pagination {
  display: flex;
  justify-content: center;
  align-items: center;
  gap: 1rem;
  padding: 1rem 0;
}

.pagination-info {
  font-size: 0.875rem;
  color: #666;
}

/* 响应式调整 */
@media (max-width: 768px) {
  .crud-header {
    flex-direction: column;
    align-items: stretch;
  }

  .crud-filters {
    flex-direction: column;
  }

  .filter-input {
    width: 100%;
  }
}
</style>
