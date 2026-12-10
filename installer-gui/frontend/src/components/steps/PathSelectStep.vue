<template>
  <div class="path-select-step">
    <div class="step-header">
      <h2 class="step-title">选择安装路径</h2>
      <p class="step-description">
        选择 LLM Gateway 安装的位置（需要至少 20GB 可用空间）
      </p>
    </div>

    <div class="step-content">
      <div class="path-selector">
        <div class="form-group">
   <label class="form-label">安装路径 *</label>
   <div class="path-input-wrapper">
            <input
v-model="localPath"
       type="text"
       class="form-input"
       placeholder="例如：/opt/llm-gateway"
       @blur="validatePath"
     />
     <button class="btn-browse" @click="browsePath">
       浏览...
     </button>
          </div>
   <div v-if="pathError" class="form-error">
     {{ pathError }}
   </div>
        </div>

        <div class="path-info">
          <div class="info-box">
     <strong>💾 路径要求</strong>
     <ul>
       <li>必须是绝对路径</li>
       <li>需要至少 20GB 可用空间</li>
       <li>当前用户必须有读写权限</li>
       <li>推荐：/opt/llm-gateway 或 /home/user/llm-gateway</li>
     </ul>
   </div>
        </div>

        <div v-if="pathInfo" class="path-status">
   <div class="status-box" :class="`status-${pathStatus}`">
     <span class="status-icon">{{ pathStatusIcon }}</span>
            <div class="status-text">
<strong>{{ pathStatusTitle }}</strong>
       <p>{{ pathInfo }}</p>
     </div>
   </div>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { ref, computed } from 'vue';
import { useInstallerStore } from '@/stores/installer';
import { useValidation } from '@/composables/useValidation';

const store = useInstallerStore();
const { validatePath: validatePathFn } = useValidation();

const localPath = ref<string>(store.config.installPath);
const pathError = ref<string>('');
const pathInfo = ref<string>('');
const pathStatus = ref<'valid' | 'invalid' | 'unknown'>('unknown');

const pathStatusIcon = computed(() => {
  switch (pathStatus.value) {
    case 'valid':
      return '✓';
    case 'invalid':
      return '✗';
    default:
      return '?';
  }
});

const pathStatusTitle = computed(() => {
  switch (pathStatus.value) {
    case 'valid':
      return '路径有效';
    case 'invalid':
      return '路径无效';
    default:
      return '未验证';
  }
});

const validatePath = async (): Promise<void> => {
  pathError.value = '';
  pathInfo.value = '';

  if (!validatePathFn(localPath.value)) {
    pathError.value = '请输入有效的路径';
    pathStatus.value = 'invalid';
    return;
  }

  if (!localPath.value.startsWith('/')) {
    pathError.value = '请输入绝对路径（以 / 开头）';
    pathStatus.value = 'invalid';
    return;
  }

  // Store the path
  store.updateConfig({ installPath: localPath.value });
  pathStatus.value = 'valid';
  pathInfo.value = `路径已保存：${localPath.value}`;
};

const browsePath = async (): Promise<void> => {
  // In a real app, this would call Wails API to open a file browser
  // For now, we'll just show a message
  pathInfo.value = '文件浏览器将在实际应用中打开';
};
</script>

<style scoped>
.path-select-step {
  display: flex;
  flex-direction: column;
  height: 100%;
  gap: var(--spacing-lg);
}

.step-header {
  padding-bottom: var(--spacing-md);
  border-bottom: 1px solid var(--color-border);
}

.step-title {
  margin: 0;
  font-size: var(--font-size-2xl);
  font-weight: 700;
  margin-bottom: var(--spacing-sm);
}

.step-description {
  margin: 0;
  color: var(--color-text-light);
  font-size: var(--font-size-base);
}

.step-content {
  flex: 1;
  overflow-y: auto;
  padding: var(--spacing-lg) 0;
}

.path-selector {
  max-width: 600px;
  margin: 0 auto;
}

.form-group {
  margin-bottom: var(--spacing-lg);
}

.form-label {
  display: block;
  font-weight: 600;
  margin-bottom: var(--spacing-sm);
  font-size: var(--font-size-base);
}

.path-input-wrapper {
  display: flex;
  gap: var(--spacing-sm);
  align-items: stretch;
}

.form-input {
  flex: 1;
  padding: 10px 12px;
  font-size: var(--font-size-base);
  border: 1px solid var(--color-border);
  border-radius: var(--border-radius);
  background-color: var(--color-bg-light);
  color: var(--color-text-dark);
  transition: var(--transition);
  font-family: inherit;
}

.form-input:focus {
  outline: none;
  border-color: var(--color-primary);
  box-shadow: 0 0 0 3px rgba(30, 64, 175, 0.1);
}

.btn-browse {
  padding: 10px 16px;
  font-size: var(--font-size-base);
  font-weight: 600;
  border: 1px solid var(--color-border);
  border-radius: var(--border-radius);
  background-color: var(--color-bg-gray);
  color: var(--color-text-dark);
  cursor: pointer;
  transition: var(--transition);
  white-space: nowrap;
}

.btn-browse:hover {
  background-color: var(--color-border);
}

.form-error {
  color: var(--color-error);
  font-size: var(--font-size-sm);
  margin-top: var(--spacing-xs);
}

.path-info {
  margin-bottom: var(--spacing-lg);
}

.info-box {
  background-color: rgba(96, 165, 250, 0.1);
  border: 1px solid rgba(96, 165, 250, 0.3);
  border-radius: var(--border-radius);
  padding: var(--spacing-md);
  color: #1E40AF;
  font-size: var(--font-size-sm);
}

.info-box strong {
  display: block;
  margin-bottom: var(--spacing-sm);
}

.info-box ul {
  margin: 0;
  padding-left: var(--spacing-lg);
  list-style: disc;
}

.info-box li {
  margin-bottom: var(--spacing-xs);
}

.path-status {
  margin-top: var(--spacing-lg);
}

.status-box {
  display: flex;
  gap: var(--spacing-md);
  padding: var(--spacing-md);
  border-radius: var(--border-radius);
  border: 1px solid;
  align-items: flex-start;
}

.status-box.status-valid {
  background-color: rgba(5, 150, 105, 0.1);
  border-color: rgba(5, 150, 105, 0.3);
  color: #065F46;
}

.status-box.status-invalid {
  background-color: rgba(220, 38, 38, 0.1);
  border-color: rgba(220, 38, 38, 0.3);
  color: #991B1B;
}

.status-box.status-unknown {
  background-color: rgba(217, 119, 6, 0.1);
  border-color: rgba(217, 119, 6, 0.3);
  color: #B45309;
}

.status-icon {
  flex-shrink: 0;
  font-weight: bold;
  font-size: var(--font-size-lg);
}

.status-text strong {
  display: block;
  margin-bottom: var(--spacing-xs);
}

.status-text p {
  margin: 0;
  font-size: var(--font-size-sm);
}

@media (max-width: 768px) {
  .path-input-wrapper {
    flex-direction: column;
  }

  .btn-browse {
    width: 100%;
  }
}
</style>
