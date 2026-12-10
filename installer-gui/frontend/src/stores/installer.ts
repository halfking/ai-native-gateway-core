import { defineStore } from 'pinia';
import { ref, computed } from 'vue';

export interface InstallConfig {
  mode: 'lite' | 'full';
  installPath: string;
  port: number;
  adminPassword: string;
  adminEmail: string;
  pgHost?: string;
  pgPort?: number;
  pgUsername?: string;
  pgPassword?: string;
  redisHost?: string;
  redisPort?: number;
}

export interface StepDetail {
  step: number;
  status: 'pending' | 'running' | 'completed' | 'error';
  message: string;
}

export interface InstallProgress {
  currentStep: number;
  totalSteps: number;
  status: 'pending' | 'running' | 'completed' | 'error';
  message: string;
  percentComplete: number;
  stepDetails: StepDetail[];
}

const defaultConfig: InstallConfig = {
  mode: 'lite',
  installPath: '',
  port: 8080,
  adminPassword: '',
  adminEmail: '',
};

const defaultProgress: InstallProgress = {
  currentStep: 0,
  totalSteps: 8,
  status: 'pending',
  message: '',
  percentComplete: 0,
  stepDetails: [],
};

export const useInstallerStore = defineStore('installer', () => {
  // State
  const currentStep = ref<number>(0);
  const config = ref<InstallConfig>({ ...defaultConfig });
  const progress = ref<InstallProgress>({ ...defaultProgress });
  const licenseAccepted = ref<boolean>(false);
  const installStarted = ref<boolean>(false);

  // Getters
  const canProceedToNextStep = computed(() => {
    switch (currentStep.value) {
      case 0: // Welcome
        return true;
      case 1: // License
 return licenseAccepted.value;
      case 2: // Path Select
 return config.value.installPath.length > 0;
      case 3: // Mode Select
        return ['lite', 'full'].includes(config.value.mode);
      case 4: // Config Form
 return config.value.port > 0 && config.value.port <= 65535;
      case 5: // Password Form
        return config.value.adminPassword.length >= 8 && config.value.adminEmail.length > 0;
      case 6: // Installing
 return !installStarted.value; // Can only proceed after install completes
      case 7: // Complete
        return false; // Last step
      default:
 return false;
    }
  });

  const isInstalling = computed(() => progress.value.status === 'running');

  const getStepName = computed(() => (step: number): string => {
    const names = [
      '欢迎',
      '许可协议',
      '安装路径',
      '模式选择',
      '配置设置',
      '安全密码',
      '安装中',
      '完成',
    ];
    return names[step] || '未知';
  });

  // Actions
  function setCurrentStep(step: number) {
    if (step >= 0 && step < 8) {
      currentStep.value = step;
    }
  }

  function nextStep() {
    if (currentStep.value < 7) {
      currentStep.value++;
    }
  }

  function previousStep() {
    // Cannot go back once installation starts
    if (!installStarted.value && currentStep.value > 0) {
      currentStep.value--;
    }
  }

  function acceptLicense() {
    licenseAccepted.value = true;
  }

  function rejectLicense() {
    licenseAccepted.value = false;
  }

  function updateConfig(updates: Partial<InstallConfig>) {
    config.value = { ...config.value, ...updates };
  }

  function setInstallProgress(prog: Partial<InstallProgress>) {
    progress.value = { ...progress.value, ...prog };
  }

  function startInstall() {
    installStarted.value = true;
    progress.value = {
      currentStep: 0,
      totalSteps: 8,
      status: 'running',
      message: '开始安装...',
      percentComplete: 0,
      stepDetails: Array.from({ length: 8 }, (_, i) => ({
 step: i,
        status: i === 0 ? 'running' : 'pending',
        message: '',
      })),
    };
  }

  function completeInstall() {
    installStarted.value = false;
    progress.value.status = 'completed';
    progress.value.percentComplete = 100;
  }

  function failInstall(error: string) {
    installStarted.value = false;
    progress.value.status = 'error';
    progress.value.message = error;
  }

  function resetState() {
    currentStep.value = 0;
    config.value = { ...defaultConfig };
    progress.value = { ...defaultProgress };
    licenseAccepted.value = false;
    installStarted.value = false;
  }

  return {
    // State
    currentStep,
    config,
    progress,
    licenseAccepted,
    installStarted,

    // Getters
    canProceedToNextStep,
    isInstalling,
    getStepName,

    // Actions
    setCurrentStep,
    nextStep,
    previousStep,
    acceptLicense,
    rejectLicense,
    updateConfig,
    setInstallProgress,
    startInstall,
    completeInstall,
    failInstall,
    resetState,
  };
});
