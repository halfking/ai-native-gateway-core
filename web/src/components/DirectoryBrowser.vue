<template>
  <el-dialog
    v-model="visible"
    title="选择目录"
    width="700px"
    class="directory-browser-dialog"
    :close-on-click-modal="false"
    @close="handleClose"
  >
    <div class="directory-browser" style="max-height:60vh; overflow-y:auto;">
      <!-- 当前路径 -->
      <div class="current-path">
        <el-breadcrumb separator="/">
          <el-breadcrumb-item
            v-for="(segment, index) in pathSegments"
            :key="index"
            class="breadcrumb-item"
            @click="navigateToSegment(index)"
          >
            {{ segment || '根目录' }}
          </el-breadcrumb-item>
        </el-breadcrumb>
      </div>

      <!-- 磁盘空间信息 -->
      <div class="disk-space-info">
        <el-progress
          :percentage="diskSpace.used_percent"
          :color="getDiskSpaceColor(diskSpace.used_percent)"
          :stroke-width="8"
        />
        <div class="space-details">
          <span>已用: {{ formatBytes(diskSpace.used) }}</span>
          <el-divider direction="vertical" />
          <span>可用: {{ formatBytes(diskSpace.available) }}</span>
          <el-divider direction="vertical" />
          <span>总计: {{ formatBytes(diskSpace.total) }}</span>
        </div>
      </div>

      <!-- 加载状态 -->
      <div v-if="loading" class="loading-wrapper">
        <el-icon class="is-loading"><Loading /></el-icon>
        <span>正在加载...</span>
      </div>

      <!-- 目录列表 -->
      <div v-else class="directory-list">
        <el-scrollbar height="400px">
          <div class="directory-items">
            <!-- 返回上级 -->
            <div
              v-if="canGoUp"
              class="directory-item parent-dir"
              @click="navigateUp"
            >
              <el-icon class="item-icon"><FolderOpened /></el-icon>
              <span class="item-name">..</span>
              <span class="item-info">返回上级</span>
            </div>

            <!-- 目录和文件列表 -->
            <div
              v-for="item in sortedItems"
              :key="item.name"
              class="directory-item"
              :class="{ 
                selected: item.name === selectedItem,
                'is-dir': item.type === 'dir'
              }"
              @click="handleItemClick(item)"
              @dblclick="handleItemDoubleClick(item)"
            >
              <el-icon class="item-icon" :style="{ color: getItemIconColor(item) }">
                <component :is="getItemIcon(item)" />
              </el-icon>
              <span class="item-name">{{ item.name }}</span>
              <div class="item-meta">
                <span v-if="item.type === 'file'" class="item-size">
                  {{ formatBytes(item.size) }}
                </span>
                <span class="item-time">
                  {{ formatTime(item.mod_time) }}
                </span>
                <el-tag
                  v-if="item.writable"
                  type="success"
                  size="small"
                  class="writable-tag"
                >
                  可写
                </el-tag>
              </div>
            </div>

            <!-- 空状态 -->
            <el-empty
              v-if="items.length === 0"
              description="此目录为空"
              :image-size="80"
            />
          </div>
        </el-scrollbar>
      </div>

      <!-- 新建目录 -->
      <div class="create-directory">
        <el-input
          v-model="newDirName"
          placeholder="输入新目录名称"
          class="new-dir-input"
          @keyup.enter="handleCreateDirectory"
        >
          <template #append>
            <el-button
              @click="handleCreateDirectory"
              :loading="creating"
              :disabled="!newDirName.trim()"
            >
              <el-icon><FolderAdd /></el-icon>
              新建
            </el-button>
          </template>
        </el-input>
      </div>

      <!-- 选中路径 -->
      <div class="selected-path">
        <span class="label">将使用路径：</span>
        <el-tag type="primary" size="large">{{ currentPath }}</el-tag>
      </div>
    </div>

    <template #footer>
      <span class="dialog-footer">
        <el-button @click="handleClose">取消</el-button>
        <el-button
          type="primary"
          @click="handleConfirm"
          :disabled="!writable"
        >
          <el-icon><Check /></el-icon>
          选择此目录
        </el-button>
      </span>
    </template>
  </el-dialog>
</template>

<script setup lang="ts">
import { ref, computed, watch } from 'vue'
import { ElBreadcrumb, ElBreadcrumbItem, ElButton, ElDialog, ElDivider, ElEmpty, ElIcon, ElInput, ElMessage, ElProgress, ElScrollbar, ElTag } from 'element-plus'
import {
  Loading,
  Folder,
  FolderOpened,
  FolderAdd,
  Document,
  Check
} from '@element-plus/icons-vue'
import { browseFileSystem, createDirectory } from '@/api/settings'

interface FileSystemItem {
  name: string
  type: 'file' | 'dir'
  size: number
  mod_time: number
  writable: boolean
}

interface DiskSpaceInfo {
  total: number
  used: number
  available: number
  used_percent: number
}

const props = defineProps<{
  visible: boolean
  currentPath: string
}>()

const emit = defineEmits<{
  (e: 'update:visible', value: boolean): void
  (e: 'select', path: string): void
}>()

const visible = computed({
  get: () => props.visible,
  set: (val) => emit('update:visible', val)
})

const loading = ref(false)
const creating = ref(false)
const currentPath = ref(props.currentPath || '/')
const items = ref<FileSystemItem[]>([])
const selectedItem = ref('')
const newDirName = ref('')
const writable = ref(false)

const diskSpace = ref<DiskSpaceInfo>({
  total: 0,
  used: 0,
  available: 0,
  used_percent: 0
})

// 路径段
const pathSegments = computed(() => {
  return currentPath.value.split('/').filter(Boolean)
})

// 能否返回上级
const canGoUp = computed(() => {
  return currentPath.value !== '/'
})

// 排序后的项目列表（目录在前）
const sortedItems = computed(() => {
  return [...items.value].sort((a, b) => {
    if (a.type === b.type) {
      return a.name.localeCompare(b.name)
    }
    return a.type === 'dir' ? -1 : 1
  })
})

// 加载目录内容
const loadDirectory = async (path: string) => {
  loading.value = true
  try {
    const response = await browseFileSystem(path)
    currentPath.value = response.current_path
    items.value = response.items
    diskSpace.value = response.disk_space
    writable.value = response.writable
    selectedItem.value = ''
  } catch (error: any) {
    ElMessage.error('加载目录失败：' + (error.message || '未知错误'))
  } finally {
    loading.value = false
  }
}

// 导航到路径段
const navigateToSegment = (index: number) => {
  const segments = pathSegments.value.slice(0, index + 1)
  const path = '/' + segments.join('/')
  loadDirectory(path)
}

// 返回上级
const navigateUp = () => {
  const parentPath = currentPath.value.split('/').slice(0, -1).join('/') || '/'
  loadDirectory(parentPath)
}

// 点击项目
const handleItemClick = (item: FileSystemItem) => {
  selectedItem.value = item.name
}

// 双击项目
const handleItemDoubleClick = (item: FileSystemItem) => {
  if (item.type === 'dir') {
    const newPath = currentPath.value === '/'
      ? `/${item.name}`
      : `${currentPath.value}/${item.name}`
    loadDirectory(newPath)
  }
}

// 新建目录
const handleCreateDirectory = async () => {
  if (!newDirName.value.trim()) {
    return
  }

  creating.value = true
  try {
    const fullPath = currentPath.value === '/'
      ? `/${newDirName.value}`
      : `${currentPath.value}/${newDirName.value}`
    
    const result = await createDirectory(fullPath, false)
    if (result.success) {
      ElMessage.success(`目录创建成功：${result.path}`)
      newDirName.value = ''
      // 刷新目录列表
      await loadDirectory(currentPath.value)
    }
  } catch (error: any) {
    ElMessage.error('创建目录失败：' + (error.message || '未知错误'))
  } finally {
    creating.value = false
  }
}

// 确认选择
const handleConfirm = () => {
  if (!writable.value) {
    ElMessage.warning('此目录不可写，请选择其他目录')
    return
  }
  emit('select', currentPath.value)
}

// 关闭对话框
const handleClose = () => {
  visible.value = false
}

// 获取项目图标
const getItemIcon = (item: FileSystemItem) => {
  return item.type === 'dir' ? Folder : Document
}

// 获取项目图标颜色
const getItemIconColor = (item: FileSystemItem) => {
  return item.type === 'dir' ? '#409eff' : '#909399'
}

// 获取磁盘空间颜色
const getDiskSpaceColor = (percent: number) => {
  if (percent < 70) return '#67c23a'
  if (percent < 90) return '#e6a23c'
  return '#f56c6c'
}

// 格式化字节数
const formatBytes = (bytes: number) => {
  if (bytes === 0) return '0 B'
  const k = 1024
  const sizes = ['B', 'KB', 'MB', 'GB', 'TB']
  const i = Math.floor(Math.log(bytes) / Math.log(k))
  return Math.round((bytes / Math.pow(k, i)) * 100) / 100 + ' ' + sizes[i]
}

// 格式化时间
const formatTime = (timestamp: number) => {
  const date = new Date(timestamp * 1000)
  return date.toLocaleString('zh-CN', {
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit'
  })
}

// 监听visible变化
watch(visible, (val) => {
  if (val) {
    loadDirectory(props.currentPath || '/')
  }
})
</script>

<style scoped lang="scss">
.directory-browser {
  .current-path {
    margin-bottom: 16px;
    padding: 12px;
    background: var(--el-fill-color-light);
    border-radius: 4px;
    
    .breadcrumb-item {
      cursor: pointer;
      
      &:hover {
        color: var(--el-color-primary);
      }
    }
  }
  
  .disk-space-info {
    margin-bottom: 16px;
    
    .space-details {
      display: flex;
      align-items: center;
      justify-content: center;
      margin-top: 8px;
      font-size: 13px;
      color: var(--el-text-color-secondary);
      
      .el-divider {
        margin: 0 12px;
      }
    }
  }
  
  .loading-wrapper {
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    padding: 60px;
    color: var(--el-text-color-secondary);
    
    .el-icon {
      font-size: 32px;
      margin-bottom: 12px;
    }
  }
  
  .directory-list {
    border: 1px solid var(--el-border-color);
    border-radius: 4px;
    margin-bottom: 16px;
    
    .directory-items {
      .directory-item {
        display: flex;
        align-items: center;
        padding: 10px 16px;
        cursor: pointer;
        transition: background 0.2s;
        
        &:hover {
          background: var(--el-fill-color-light);
        }
        
        &.selected {
          background: var(--el-color-primary-light-9);
        }
        
        &.parent-dir {
          border-bottom: 1px solid var(--el-border-color);
          font-weight: 500;
        }
        
        &.is-dir {
          .item-name {
            font-weight: 500;
          }
        }
        
        .item-icon {
          font-size: 20px;
          margin-right: 12px;
        }
        
        .item-name {
          flex: 1;
          overflow: hidden;
          text-overflow: ellipsis;
          white-space: nowrap;
        }
        
        .item-meta {
          display: flex;
          align-items: center;
          gap: 12px;
          font-size: 12px;
          color: var(--el-text-color-secondary);
          
          .item-size {
            min-width: 70px;
            text-align: right;
          }
          
          .item-time {
            min-width: 140px;
          }
          
          .writable-tag {
            font-size: 11px;
          }
        }
        
        .item-info {
          color: var(--el-text-color-secondary);
          font-size: 13px;
        }
      }
    }
  }
  
  .create-directory {
    margin-bottom: 16px;
    
    .new-dir-input {
      width: 100%;
    }
  }
  
  .selected-path {
    display: flex;
    align-items: center;
    padding: 12px;
    background: var(--el-fill-color-light);
    border-radius: 4px;
    
    .label {
      margin-right: 12px;
      font-weight: 500;
      color: var(--el-text-color-secondary);
    }
  }
}

.dialog-footer {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
}
.directory-browser-dialog .el-dialog__body {
  max-height: 60vh;
  overflow-y: auto;
}
</style>
