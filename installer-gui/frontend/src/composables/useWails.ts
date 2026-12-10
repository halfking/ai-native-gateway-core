import { ref, computed } from 'vue';
import type { InstallConfig, InstallProgress } from '@/stores/installer';

declare global {
  interface Window {
    go?: {
      main?: {
 App: {
          Install(config: InstallConfig): Promise<string>;
   ValidateConfig(config: InstallConfig): Promise<void>;
        };
      };
    };
  }
}

export function useWails() {
  const isMockMode = ref<boolean>(!window.go?.main?.App);

  const callWailsInstall = async (config: InstallConfig): Promise<{ success: boolean; message: string }> => {
    if (isMockMode.value) {
      // Mock模式：模拟安装过程
      return new Promise((resolve) => {
        setTimeout(() => {
          resolve({
            success: true,
            message: '[Mock模式] 模拟安装完成',
   });
        }, 3000);
      });
    }

    try {
      const result = await window.go!.main!.App.Install(config);
      return {
 success: true,
        message: result,
      };
    } catch (error) {
      return {
        success: false,
        message: error instanceof Error ? error.message : '安装失败',
      };
    }
  };

  const callWailsValidateConfig = async (config: InstallConfig): Promise<{ valid: boolean; error?: string }> => {
    if (isMockMode.value) {
      // Mock模式：总是有效
      return { valid: true };
    }

    try {
      await window.go!.main!.App.ValidateConfig(config);
      return { valid: true };
    } catch (error) {
      return {
        valid: false,
        error: error instanceof Error ? error.message : '配置验证失败',
      };
    }
  };

  return {
    isMockMode: computed(() => isMockMode.value),
    callWailsInstall,
    callWailsValidateConfig,
  };
}
