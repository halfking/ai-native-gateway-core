<template>
  <div class="welcome-step">
    <div class="welcome-content">
      <div class="welcome-icon">👋</div>

      <h2 class="welcome-title">欢迎使用 LLM Gateway</h2>

      <p class="welcome-description">
        AI 原生网关 —— 为企业构建安全、高效的大模型接入层
      </p>

      <div class="welcome-features">
        <div class="feature-item">
   <span class="feature-icon">✓</span>
   <div class="feature-info">
     <strong>Docker Desktop</strong>
     <span>已安装</span>
          </div>
        </div>

        <div class="feature-item">
   <span class="feature-icon">✓</span>
   <div class="feature-info">
     <strong>系统要求</strong>
     <span>20GB+ 可用磁盘空间</span>
   </div>
        </div>

        <div class="feature-item">
   <span class="feature-icon">✓</span>
   <div class="feature-info">
     <strong>网络连接</strong>
     <span>正常</span>
          </div>
 </div>
      </div>

      <div class="welcome-info">
        <div class="info-box">
   <strong>💡 提示</strong>
          <p>首次使用建议选择「Lite 模式」（开发/演示）。生产环境建议选择「Full 模式」。</p>
        </div>
      </div>

      <div class="welcome-steps">
 <h3>安装向导预计耗时</h3>
 <ul>
   <li><strong>Lite 模式</strong>：3-5 分钟</li>
          <li><strong>Full 模式</strong>：10-15 分钟</li>
 </ul>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { onMounted } from 'vue';
import { useInstallerStore } from '@/stores/installer';

const store = useInstallerStore();

onMounted(() => {
  // Reset to first step
  store.setCurrentStep(0);
});
</script>

<style scoped>
.welcome-step {
  display: flex;
  align-items: center;
  justify-content: center;
  min-height: 400px;
  padding: var(--spacing-lg);
}

.welcome-content {
  text-align: center;
  max-width: 600px;
  animation: slideUp 0.5s ease-out;
}

.welcome-icon {
  font-size: 80px;
  margin-bottom: var(--spacing-lg);
}

.welcome-title {
  margin: 0;
  font-size: 32px;
  font-weight: 700;
  margin-bottom: var(--spacing-md);
}

.welcome-description {
  font-size: var(--font-size-lg);
  color: var(--color-text-light);
  margin: 0 0 var(--spacing-2xl) 0;
  line-height: 1.6;
}

.welcome-features {
  display: flex;
  flex-direction: column;
  gap: var(--spacing-md);
  margin-bottom: var(--spacing-2xl);
  text-align: left;
  background-color: var(--color-bg-gray);
  padding: var(--spacing-lg);
  border-radius: var(--border-radius);
}

.feature-item {
  display: flex;
  align-items: center;
  gap: var(--spacing-md);
}

.feature-icon {
  flex-shrink: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  width: 24px;
  height: 24px;
  background-color: var(--color-success);
  color: white;
  border-radius: 50%;
  font-size: 12px;
  font-weight: bold;
}

.feature-info {
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.feature-info strong {
  color: var(--color-text-dark);
}

.feature-info span {
  font-size: var(--font-size-sm);
  color: var(--color-text-light);
}

.welcome-info {
  margin-bottom: var(--spacing-2xl);
}

.info-box {
  background-color: rgba(96, 165, 250, 0.1);
  border: 1px solid rgba(96, 165, 250, 0.3);
  border-radius: var(--border-radius);
  padding: var(--spacing-md);
  color: #1E40AF;
  font-size: var(--font-size-sm);
  text-align: left;
}

.info-box strong {
  display: block;
  margin-bottom: 4px;
}

.info-box p {
  margin: 0;
  line-height: 1.5;
}

.welcome-steps {
  text-align: left;
}

.welcome-steps h3 {
  margin: 0 0 var(--spacing-md) 0;
  font-size: var(--font-size-lg);
  color: var(--color-text-dark);
}

.welcome-steps ul {
  margin: 0;
  padding-left: var(--spacing-lg);
  list-style: none;
}

.welcome-steps li {
  margin-bottom: var(--spacing-sm);
  color: var(--color-text-light);
}

.welcome-steps strong {
  color: var(--color-text-dark);
}

@keyframes slideUp {
  from {
    opacity: 0;
    transform: translateY(20px);
  }
  to {
    opacity: 1;
    transform: translateY(0);
  }
}

@media (max-width: 768px) {
  .welcome-step {
    min-height: 300px;
  }

  .welcome-title {
    font-size: 24px;
  }

  .welcome-icon {
    font-size: 60px;
  }
}
</style>
