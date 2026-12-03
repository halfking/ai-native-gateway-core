<template>
  <div class="setting-item" :class="{ 'not-editable': !setting.editable }">
    <div class="setting-header">
      <div class="setting-title">
        <span class="setting-key">{{ setting.key }}</span>
        
        <!-- 配置来源标签 -->
        <el-tag
          :type="getSourceTagType(setting.source)"
          size="small"
          class="source-tag"
        >
          {{ getSourceLabel(setting.source) }}
        </el-tag>
        
        <!-- 必需标记 -->
        <el-tag v-if="setting.required" type="danger" size="small">
          必需
        </el-tag>
        
        <!-- 需要重启标记 -->
        <el-tag v-if="setting.restart_needed" type="warning" size="small">
          需重启
        </el-tag>
        
        <!-- 不可编辑标记 -->
        <el-tag v-if="!setting.editable" type="info" size="small">
          只读
        </el-tag>
      </div>
      
      <div class="setting-actions">
        <!-- 验证按钮 -->
        <el-button
          v-if="setting.editable && !isDefaultValue"
          size="small"
          @click="handleValidate"
          :loading="validating"
        >
          <el-icon><Document /></el-icon>
          验证
        </el-button>
        
        <!-- 恢复默认按钮 -->
        <el-button
          v-if="setting.editable && setting.default_value !== undefined && !isDefaultValue"
          size="small"
          @click="handleResetToDefault"
        >
          <el-icon><RefreshLeft /></el-icon>
          恢复默认
        </el-button>
      </div>
    </div>
    
    <div class="setting-description">
      {{ setting.description }}
    </div>
    
    <div class="setting-control">
      <!-- 字符串类型 -->
      <el-input
        v-if="setting.type === 'string' && setting.editable"
        v-model="localValue"
        :placeholder="getPlaceholder()"
        @change="handleChange"
      />
      
      <!-- 整数类型 -->
      <el-input-number
        v-else-if="setting.type === 'int' && setting.editable"
        v-model="localValue"
        :min="0"
        :placeholder="getPlaceholder()"
        @change="handleChange"
      />
      
      <!-- 布尔类型 -->
      <el-switch
        v-else-if="setting.type === 'bool' && setting.editable"
        v-model="localValue"
        @change="handleChange"
      />
      
      <!-- 枚举类型 -->
      <el-select
        v-else-if="setting.type === 'enum' && setting.editable"
        v-model="localValue"
        :placeholder="getPlaceholder()"
        @change="handleChange"
      >
        <el-option
          v-for="value in setting.enum_values"
          :key="value"
          :label="value"
          :value="value"
        />
      </el-select>
      
      <!-- 路径类型 -->
      <el-input
        v-else-if="setting.type === 'path' && setting.editable"
        v-model="localValue"
        :placeholder="getPlaceholder()"
        @change="handleChange"
      >
        <template #append>
          <el-button @click="handleBrowse">
            <el-icon><Folder /></el-icon>
            浏览
          </el-button>
        </template>
      </el-input>
      
      <!-- 其他类型（float / url / duration / 后端新增的未知 type）按字符串兜底渲染，不抛错 -->
      <el-input
        v-else-if="setting.editable"
        v-model="localValue"
        :placeholder="getPlaceholder()"
        @change="handleChange"
      />

      <!-- 只读显示 -->
      <div v-else class="readonly-value">
        <el-tag type="info" size="large">{{ displayValue }}</el-tag>
        <span v-if="setting.type === 'path'" class="value-hint">
          （配置文件或环境变量控制）
        </span>
      </div>
    </div>
    
    <!-- 默认值提示 -->
    <div v-if="setting.default_value !== undefined" class="setting-hint">
      <el-icon><InfoFilled /></el-icon>
      <span>默认值：{{ setting.default_value }}</span>
    </div>
  </div>
</template>

<script setup lang="ts">
import { ref, computed, watch } from 'vue'
import { ElButton, ElIcon, ElInput, ElInputNumber, ElMessage, ElOption, ElSelect, ElSwitch, ElTag } from 'element-plus'
import {
  Document,
  RefreshLeft,
  Folder,
  InfoFilled
} from '@element-plus/icons-vue'

interface SystemSetting {
  key: string
  value: any
  source: 'env' | 'database' | 'config'
  editable: boolean
  description: string
  type: string
  default_value?: any
  required: boolean
  restart_needed: boolean
  enum_values?: string[]
}

const props = defineProps<{
  setting: SystemSetting
}>()

const emit = defineEmits<{
  (e: 'update', key: string, value: any): void
  (e: 'validate', key: string): Promise<{ valid: boolean; message: string }>
  (e: 'browse', key: string, currentPath: string): void
}>()

const localValue = ref(props.setting.value)
const validating = ref(false)

// 是否为默认值
const isDefaultValue = computed(() => {
  return props.setting.default_value !== undefined &&
    localValue.value === props.setting.default_value
})

// 显示值
const displayValue = computed(() => {
  if (props.setting.type === 'bool') {
    return localValue.value ? '是' : '否'
  }
  return localValue.value || '(未设置)'
})

// 获取占位符
const getPlaceholder = () => {
  if (props.setting.default_value !== undefined) {
    return `默认：${props.setting.default_value}`
  }
  return `请输入${props.setting.description}`
}

// 获取来源标签类型
// 2026-12-04 部署闸收口：el-tag 的 type 不收 ''（TS2322）⇒ 未知来源落 'info'。
const getSourceTagType = (source: string): 'warning' | 'success' | 'info' => {
  switch (source) {
    case 'env':
      return 'warning'
    case 'database':
      return 'success'
    case 'config':
      return 'info'
    default:
      return 'info'
  }
}

// 获取来源标签文本
const getSourceLabel = (source: string) => {
  switch (source) {
    case 'env':
      return '环境变量'
    case 'database':
      return '数据库'
    case 'config':
      return '配置文件'
    default:
      return source
  }
}

// 值变更
const handleChange = () => {
  emit('update', props.setting.key, localValue.value)
}

// 验证
const handleValidate = async () => {
  validating.value = true
  try {
    await emit('validate', props.setting.key)
  } finally {
    validating.value = false
  }
}

// 恢复默认
const handleResetToDefault = () => {
  if (props.setting.default_value !== undefined) {
    localValue.value = props.setting.default_value
    handleChange()
    ElMessage.success('已恢复到默认值')
  }
}

// 浏览目录
const handleBrowse = () => {
  emit('browse', props.setting.key, localValue.value || '/')
}

// 监听外部值变化
watch(() => props.setting.value, (newValue) => {
  localValue.value = newValue
})
</script>

<style scoped lang="scss">
.setting-item {
  padding: 20px;
  border: 1px solid var(--el-border-color-light);
  border-radius: 8px;
  margin-bottom: 16px;
  transition: all 0.3s;
  
  &:hover {
    border-color: var(--el-border-color);
    box-shadow: 0 2px 8px rgba(0, 0, 0, 0.05);
  }
  
  &.not-editable {
    background: var(--el-fill-color-lighter);
  }
  
  .setting-header {
    display: flex;
    justify-content: space-between;
    align-items: center;
    margin-bottom: 12px;
    
    .setting-title {
      display: flex;
      align-items: center;
      gap: 8px;
      
      .setting-key {
        font-size: 15px;
        font-weight: 600;
        color: var(--el-text-color-primary);
      }
      
      .source-tag {
        font-size: 11px;
      }
    }
    
    .setting-actions {
      display: flex;
      gap: 8px;
    }
  }
  
  .setting-description {
    margin-bottom: 16px;
    color: var(--el-text-color-secondary);
    font-size: 13px;
    line-height: 1.6;
  }
  
  .setting-control {
    margin-bottom: 12px;
    
    .el-input,
    .el-input-number,
    .el-select {
      width: 100%;
    }
    
    .readonly-value {
      display: flex;
      align-items: center;
      gap: 12px;
      
      .value-hint {
        font-size: 12px;
        color: var(--el-text-color-secondary);
      }
    }
  }
  
  .setting-hint {
    display: flex;
    align-items: center;
    gap: 6px;
    padding: 8px 12px;
    background: var(--el-fill-color-light);
    border-radius: 4px;
    font-size: 12px;
    color: var(--el-text-color-secondary);
    
    .el-icon {
      font-size: 14px;
    }
  }
}
</style>
