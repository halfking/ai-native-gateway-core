<template>
  <div class="installing-step">
    <div class="step-header">
      <h2 class="step-title">正在安装中...</h2>
      <p class="step-description">
        请耐心等待，不要关闭此窗口
      </p>
    </div>

    <div class="step-content">
      <div class="install-progress">
 <!-- Main Progress Bar -->
 <div class="progress-section">
   <div class="progress-info">
     <span class="progress-text">安装进度</span>
     <span class="progress-percent">{{ progress.percentComplete }}%</span>
   </div>
          <div class="progress-bar">
            <div class="progress-fill" :style="{ width: progress.percentComplete + '%' }" />
          </div>
        </div>

        <!-- Step Details -->
        <div class="steps-list">
   <h3 class="steps-title">安装步骤</h3>
   <div class="steps-container">
     <div
       v-for="(step, idx) in progress.stepDetails"
:key="idx"
class="step-item"
:class="`step-${step.status}`"
     >
<div class="step-indicator">
         <span v-if="step.status === 'pending'" class="step-icon">○</span>
  <span v-else-if="step.status === 'running'" class="step-icon spinning">◐</span>
         <span v-else-if="step.status === 'completed'" class="step-icon">✓</span>
  <span v-else-if="step.status === 'error'" class="step-icon">✗</span>
       </div>
       <div class="step-info">
  <div class="step-name">{{ getStepName(idx) }}</div>
  <div v-if="step.message" class="step-message">{{ step.message }}</div>
</div>
            </div>
   </div>
        </div>

        <!-- Log Output -->
        <div class="log-section">
   <h3 class="log-title">安装日志</h3>
   <div class="log-container">
     <div
       v-for="(log, idx) in logMessages"
       :key="idx"
       class="log-line"
       :class="{
         'log-error': log.includes('错误') || log.includes('失败'),
         'log-warning': log.includes('警告'),
  'log-success': log.includes('成功'),
       }"
            >
       {{ log }}
     </div>
   </div>
        </div>

 <!-- Status Message -->
        <div v-if="progress.status === 'error'" class="status-error">
          <strong>⚠️ 安装失败</strong>
          <p>{{ progress.message }}</p>
        </div>

 <div v-if="progress.status === 'completed'" class="status-success">
          <strong>✓ 安装成功</strong>
          <p>LLM Gateway 已成功安装，准备完成向导。</p>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { ref, computed, watch, onMounted } from 'vue';
import { useInstallerStore } from '@/stores/installer';

const store = useInstallerStore();

const progress = computed(() => store.progress);

const logMessages = ref<string[]>([]);

const getStepName = (index: number): string => {
  const names = [
    '准备安装环境',
    '配置系统参数',
    '初始化数据库',
    '启动缓存服务',
    '配置网关服务',
    '部署应用程序',
    '运行验证检查',
    '完成安装',
  ];
  return names[index] || `步骤 ${index + 1}`;
};

// Simulate installation progress
const simulateInstallation = (): void => {
  const steps = [
    '准备安装环境...',
    '验证系统要求...',
    '初始化数据库...',
    '配置数据库连接...',
    '启动缓存服务...',
    '配置网关参数...',
    '启动网关服务...',
    '运行健康检查...',
    '安装验证...',
    '清理临时文件...',
    '安装完成！',
  ];

  let stepIdx = 0;
  const timer = setInterval(() => {
    if (stepIdx < steps.length) {
      logMessages.value.push(`[${new Date().toLocaleTimeString()}] ${steps[stepIdx]}`);

      // Update progress
      const currentStep = Math.floor((stepIdx / steps.length) * 8);
      const percentComplete = Math.round(((stepIdx + 1) / steps.length) * 100);

      store.setInstallProgress({
        currentStep,
        percentComplete,
        message: steps[stepIdx],
      });

      // Update step details
      const updatedSteps = progress.value.stepDetails.map((s, idx) => ({
 ...s,
        status:
   idx < currentStep ? 'completed' : idx === currentStep ? 'running' : 'pending',
        message: idx === currentStep ? steps[stepIdx] : s.message,
      }));

      store.setInstallProgress({ stepDetails: updatedSteps });

      stepIdx++;

      if (stepIdx === steps.length) {
 clearInterval(timer);
        store.completeInstall();
      }
    }
  }, 800);
};

onMounted(() => {
  if (!store.installStarted) {
    store.startInstall();
  }
  simulateInstallation();
});

// Auto-scroll log to bottom
watch(
  () => logMessages.value.length,
  () => {
    const logContainer = document.querySelector('.log-container');
    if (logContainer) {
      setTimeout(() => {
 logContainer.scrollTop = logContainer.scrollHeight;
      }, 0);
    }
  }
);
</script>

<style scoped>
.installing-step {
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

.install-progress {
  max-width: 700px;
  margin: 0 auto;
  width: 100%;
}

.progress-section {
  margin-bottom: var(--spacing-2xl);
}

.progress-info {
  display: flex;
  justify-content: space-between;
  align-items: center;
  margin-bottom: var(--spacing-md);
}

.progress-text {
  font-weight: 600;
  color: var(--color-text-dark);
}

.progress-percent {
  font-size: var(--font-size-lg);
  font-weight: 700;
  color: var(--color-primary);
}

.progress-bar {
  width: 100%;
  height: 8px;
  background-color: var(--color-border);
  border-radius: 4px;
  overflow: hidden;
}

.progress-fill {
  height: 100%;
  background: linear-gradient(90deg, var(--color-primary), var(--color-primary-light));
  transition: width 0.3s ease;
}

.steps-list {
  margin-bottom: var(--spacing-2xl);
}

.steps-title {
  margin: 0 0 var(--spacing-md) 0;
  font-size: var(--font-size-lg);
  font-weight: 600;
  color: var(--color-text-dark);
}

.steps-container {
  display: flex;
  flex-direction: column;
  gap: var(--spacing-sm);
}

.step-item {
  display: flex;
  align-items: flex-start;
  gap: var(--spacing-md);
  padding: var(--spacing-md);
  border-radius: var(--border-radius);
  transition: var(--transition);
}

.step-item.step-pending {
  background-color: var(--color-bg-gray);
}

.step-item.step-running {
  background-color: rgba(96, 165, 250, 0.1);
  border: 1px solid rgba(96, 165, 250, 0.3);
}

.step-item.step-completed {
  background-color: rgba(5, 150, 105, 0.1);
  border: 1px solid rgba(5, 150, 105, 0.3);
}

.step-item.step-error {
  background-color: rgba(220, 38, 38, 0.1);
  border: 1px solid rgba(220, 38, 38, 0.3);
}

.step-indicator {
  flex-shrink: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  width: 24px;
  height: 24px;
  min-width: 24px;
}

.step-icon {
  font-weight: bold;
  font-size: var(--font-size-lg);
}

.step-icon.spinning {
  animation: spin 1s linear infinite;
}

.step-info {
  flex: 1;
  min-width: 0;
}

.step-name {
  font-weight: 600;
  color: var(--color-text-dark);
  font-size: var(--font-size-base);
}

.step-message {
  font-size: var(--font-size-sm);
  color: var(--color-text-light);
  margin-top: var(--spacing-xs);
  word-break: break-word;
}

.log-section {
  margin-bottom: var(--spacing-lg);
}

.log-title {
  margin: 0 0 var(--spacing-sm) 0;
  font-size: var(--font-size-base);
  font-weight: 600;
  color: var(--color-text-dark);
}

.log-container {
  background-color: var(--color-bg-gray);
  border: 1px solid var(--color-border);
  border-radius: var(--border-radius);
  padding: var(--spacing-md);
  max-height: 200px;
  overflow-y: auto;
  font-family: 'Courier New', monospace;
  font-size: var(--font-size-sm);
}

.log-line {
  margin-bottom: var(--spacing-xs);
  word-break: break-word;
  color: var(--color-text-light);
}

.log-line.log-error {
  color: var(--color-error);
}

.log-line.log-warning {
  color: var(--color-warning);
}

.log-line.log-success {
  color: var(--color-success);
}

.status-error {
  margin-top: var(--spacing-lg);
  padding: var(--spacing-md);
  background-color: rgba(220, 38, 38, 0.1);
  border: 1px solid rgba(220, 38, 38, 0.3);
  border-radius: var(--border-radius);
  color: #991B1B;
}

.status-error strong {
  display: block;
  margin-bottom: var(--spacing-sm);
}

.status-error p {
  margin: 0;
}

.status-success {
  margin-top: var(--spacing-lg);
  padding: var(--spacing-md);
  background-color: rgba(5, 150, 105, 0.1);
  border: 1px solid rgba(5, 150, 105, 0.3);
  border-radius: var(--border-radius);
  color: #065F46;
}

.status-success strong {
  display: block;
  margin-bottom: var(--spacing-sm);
}

.status-success p {
  margin: 0;
}

@keyframes spin {
  from {
    transform: rotate(0deg);
  }
  to {
    transform: rotate(360deg);
  }
}

@media (max-width: 768px) {
  .log-container {
    max-height: 150px;
    font-size: var(--font-size-xs);
  }
}
</style>
