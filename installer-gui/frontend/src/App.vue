<template>
  <div class="app-container">
    <!-- Step Navigation Header -->
    <StepNavigation />

    <!-- Main Content Area -->
    <main class="step-content">
      <KeepAlive>
        <component :is="currentStepComponent" :key="currentStep" />
      </KeepAlive>
    </main>

    <!-- Footer with Navigation Buttons -->
    <footer class="step-footer">
      <button
 class="btn btn-secondary"
        @click="previousStep"
 :disabled="currentStep === 0 || isInstalling"
      >
        ← 上一步
      </button>

      <div class="step-info">
 <span>{{ currentStep + 1 }} / 8</span>
      </div>

      <button
        v-if="currentStep < 7"
        class="btn btn-primary"
        @click="nextStep"
        :disabled="!canProceedToNextStep || isInstalling"
      >
        下一步 →
      </button>

      <button
        v-else
 class="btn btn-primary"
        @click="closeApp"
      >
        完成
      </button>
    </footer>
  </div>
</template>

<script setup lang="ts">
import { computed, shallowRef, defineAsyncComponent } from 'vue';
import { useInstallerStore } from '@/stores/installer';
import StepNavigation from '@/components/StepNavigation.vue';

// Import step components
import WelcomeStep from '@/components/steps/WelcomeStep.vue';
import LicenseStep from '@/components/steps/LicenseStep.vue';
import PathSelectStep from '@/components/steps/PathSelectStep.vue';
import ModeSelectStep from '@/components/steps/ModeSelectStep.vue';
import ConfigFormStep from '@/components/steps/ConfigFormStep.vue';
import PasswordFormStep from '@/components/steps/PasswordFormStep.vue';
import InstallingStep from '@/components/steps/InstallingStep.vue';
import CompleteStep from '@/components/steps/CompleteStep.vue';

const store = useInstallerStore();

const currentStep = computed(() => store.currentStep);
const canProceedToNextStep = computed(() => store.canProceedToNextStep);
const isInstalling = computed(() => store.isInstalling);

// Step component mapping
const stepComponents = [
  WelcomeStep,
  LicenseStep,
  PathSelectStep,
  ModeSelectStep,
  ConfigFormStep,
  PasswordFormStep,
  InstallingStep,
  CompleteStep,
];

const currentStepComponent = shallowRef(stepComponents[0]);

// Watch for step changes to update component
const updateCurrentComponent = () => {
  currentStepComponent.value = stepComponents[currentStep.value];
};

// Update component when step changes
import { watch } from 'vue';
watch(currentStep, updateCurrentComponent);

// Initialize with correct component
updateCurrentComponent();

function previousStep() {
  store.previousStep();
}

function nextStep() {
  store.nextStep();
}

function closeApp() {
  // In Wails, this would close the window
  if (typeof window !== 'undefined' && 'wails' in window) {
    (window as any).wails.EventsEmit?.('close');
  }
}
</script>

<style scoped>
.app-container {
  display: flex;
  flex-direction: column;
  height: 100%;
  gap: var(--spacing-lg);
  padding: var(--spacing-lg);
  background: linear-gradient(135deg, var(--color-bg-light) 0%, var(--color-bg-gray) 100%);
}

.step-content {
  flex: 1;
  overflow-y: auto;
  padding: var(--spacing-lg) 0;
  animation: fadeIn 0.3s ease-in-out;
}

.step-footer {
  display: flex;
  justify-content: space-between;
  align-items: center;
  padding-top: var(--spacing-md);
  border-top: 1px solid var(--color-border);
  gap: var(--spacing-md);
}

.step-info {
  font-size: var(--font-size-sm);
  color: var(--color-text-light);
  font-weight: 500;
}

@keyframes fadeIn {
  from {
    opacity: 0;
    transform: translateY(10px);
  }
  to {
    opacity: 1;
    transform: translateY(0);
  }
}

@media (max-width: 768px) {
  .app-container {
    padding: var(--spacing-md);
  }

  .step-footer {
    flex-wrap: wrap;
  }
}
</style>
