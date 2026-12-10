<template>
  <header class="step-navigation">
    <div class="nav-header">
      <h1 class="app-title">LLM Gateway 安装程序</h1>
      <span class="app-version">v2.6.20</span>
    </div>

    <!-- Progress Bar -->
    <div class="progress-container">
      <div class="progress-bar">
 <div class="progress-fill" :style="{ width: `${progressPercent}%` }"></div>
      </div>
      <div class="progress-text">
 <span>{{ currentStep + 1 }} / {{ totalSteps }}</span>
      </div>
    </div>

    <!-- Step Indicators -->
    <div class="step-indicators">
      <div
        v-for="(label, index) in stepLabels"
        :key="index"
        class="step-indicator"
        :class="{
          'is-active': index === currentStep,
   'is-completed': index < currentStep,
   'is-pending': index > currentStep,
        }"
      >
        <span class="step-number">{{ index + 1 }}</span>
        <span class="step-label">{{ label }}</span>
      </div>
    </div>
  </header>
</template>

<script setup lang="ts">
import { computed } from 'vue';
import { useInstallerStore } from '@/stores/installer';

const store = useInstallerStore();

const currentStep = computed(() => store.currentStep);
const totalSteps = computed(() => store.progress.totalSteps);

const progressPercent = computed(() => {
  return ((currentStep.value + 1) / totalSteps.value) * 100;
});

const stepLabels = [
  '欢迎',
  '许可',
  '路径',
  '模式',
  '配置',
  '密码',
  '安装',
  '完成',
];
</script>

<style scoped>
.step-navigation {
  display: flex;
  flex-direction: column;
  gap: var(--spacing-md);
  padding-bottom: var(--spacing-md);
  border-bottom: 1px solid var(--color-border);
}

.nav-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--spacing-md);
}

.app-title {
  margin: 0;
  font-size: var(--font-size-2xl);
  font-weight: 700;
  color: var(--color-text-dark);
}

.app-version {
  font-size: var(--font-size-sm);
  color: var(--color-text-light);
  background-color: var(--color-bg-gray);
  padding: 4px 8px;
  border-radius: 4px;
}

.progress-container {
  display: flex;
  flex-direction: column;
  gap: var(--spacing-sm);
}

.progress-bar {
  width: 100%;
  height: 6px;
  background-color: var(--color-border);
  border-radius: 3px;
  overflow: hidden;
}

.progress-fill {
  height: 100%;
  background: linear-gradient(90deg, var(--color-primary), var(--color-primary-light));
  transition: width 0.4s cubic-bezier(0.4, 0, 0.2, 1);
}

.progress-text {
  display: flex;
  justify-content: flex-end;
  font-size: var(--font-size-sm);
  color: var(--color-text-light);
  font-weight: 500;
}

.step-indicators {
  display: grid;
  grid-template-columns: repeat(8, 1fr);
  gap: 8px;
}

.step-indicator {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 4px;
  cursor: pointer;
  opacity: 0.6;
  transition: opacity 0.3s ease;
}

.step-indicator.is-active {
  opacity: 1;
}

.step-indicator.is-completed {
  opacity: 0.8;
}

.step-number {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 28px;
  height: 28px;
  border-radius: 50%;
  background-color: var(--color-bg-gray);
  font-weight: 600;
  font-size: var(--font-size-sm);
  color: var(--color-text-dark);
  border: 2px solid transparent;
  transition: all 0.3s ease;
}

.step-indicator.is-active .step-number {
  background-color: var(--color-primary);
  color: white;
  border-color: var(--color-primary);
  box-shadow: 0 0 0 4px rgba(30, 64, 175, 0.1);
}

.step-indicator.is-completed .step-number {
  background-color: var(--color-success);
  color: white;
  border-color: var(--color-success);
}

.step-label {
  font-size: 11px;
  font-weight: 500;
  color: var(--color-text-light);
  text-align: center;
  word-break: break-word;
}

.step-indicator.is-active .step-label {
  color: var(--color-primary);
  font-weight: 600;
}

.step-indicator.is-completed .step-label {
  color: var(--color-success);
}

@media (max-width: 768px) {
  .step-indicators {
    grid-template-columns: repeat(4, 1fr);
    gap: 4px;
  }

  .step-label {
    font-size: 10px;
  }

  .step-number {
    width: 24px;
    height: 24px;
    font-size: 11px;
  }
}
</style>
