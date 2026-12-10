<template>
  <div class="mode-select-step">
    <div class="step-header">
      <h2 class="step-title">选择安装模式</h2>
      <p class="step-description">
        选择最适合你的部署模式（可稍后更改配置）
      </p>
    </div>

    <div class="step-content">
      <div class="mode-selector">
        <div class="mode-cards">
          <div
     class="mode-card"
     :class="{ selected: localMode === 'lite' }"
     @click="selectMode('lite')"
   >
     <div class="card-header">
       <div class="card-icon">📦</div>
       <h3 class="card-title">Lite 模式</h3>
            </div>
     <div class="card-description">
       快速部署，适合开发和演示
     </div>
     <ul class="card-features">
       <li>内置 SQLite 数据库</li>
       <li>内存缓存</li>
<li>单机部署</li>
       <li>安装时间：3-5 分钟</li>
       <li>磁盘占用：5-10 GB</li>
     </ul>
     <div class="card-use-case">
       <strong>适用场景：</strong>
       <p>本地开发、功能演示、小规模测试</p>
     </div>
          </div>

   <div
     class="mode-card"
     :class="{ selected: localMode === 'full' }"
     @click="selectMode('full')"
   >
     <div class="card-header">
       <div class="card-icon">🏢</div>
       <h3 class="card-title">Full 模式</h3>
     </div>
     <div class="card-description">
       企业级部署，适合生产环境
            </div>
     <ul class="card-features">
<li>PostgreSQL 数据库</li>
       <li>Redis 分布式缓存</li>
       <li>高可用架构</li>
<li>安装时间：10-15 分钟</li>
       <li>磁盘占用：15-20 GB</li>
     </ul>
     <div class="card-use-case">
       <strong>适用场景：</strong>
       <p>生产环境、企业部署、大规模应用</p>
     </div>
          </div>
 </div>

        <div class="mode-info">
   <div v-if="localMode === 'lite'" class="info-box">
     <strong>💡 Lite 模式说明</strong>
     <p>
       Lite 模式使用 SQLite 和内存缓存，无需配置外部数据库。
       适合快速体验和开发测试。若需升级到 Full 模式，
       可在安装后通过升级向导进行迁移。
     </p>
   </div>
          <div v-if="localMode === 'full'" class="info-box">
     <strong>💡 Full 模式说明</strong>
     <p>
Full 模式需要配置 PostgreSQL 和 Redis。
       提供企业级的可靠性和性能。
       后续步骤中需要配置数据库连接信息。
     </p>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { ref, watch } from 'vue';
import { useInstallerStore } from '@/stores/installer';

const store = useInstallerStore();
const localMode = ref<'lite' | 'full'>(
  (store.config.mode as 'lite' | 'full') || 'lite'
);

const selectMode = (mode: 'lite' | 'full'): void => {
  localMode.value = mode;
  store.updateConfig({ mode });
};

watch(
  () => store.config.mode,
  (newMode) => {
    localMode.value = (newMode as 'lite' | 'full') || 'lite';
  }
);
</script>

<style scoped>
.mode-select-step {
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

.mode-selector {
  max-width: 900px;
  margin: 0 auto;
}

.mode-cards {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(400px, 1fr));
  gap: var(--spacing-lg);
  margin-bottom: var(--spacing-2xl);
}

.mode-card {
  background-color: var(--color-bg-light);
  border: 2px solid var(--color-border);
  border-radius: var(--border-radius);
  padding: var(--spacing-lg);
  cursor: pointer;
  transition: var(--transition);
}

.mode-card:hover {
  border-color: var(--color-primary);
  box-shadow: 0 4px 12px rgba(0, 0, 0, 0.1);
}

.mode-card.selected {
  border-color: var(--color-primary);
  background-color: rgba(30, 64, 175, 0.05);
  box-shadow: 0 0 0 3px rgba(30, 64, 175, 0.1);
}

.card-header {
  display: flex;
  align-items: center;
  gap: var(--spacing-md);
  margin-bottom: var(--spacing-md);
}

.card-icon {
  font-size: 36px;
}

.card-title {
  margin: 0;
  font-size: var(--font-size-xl);
  font-weight: 700;
}

.card-description {
  color: var(--color-text-light);
  font-size: var(--font-size-base);
  margin-bottom: var(--spacing-md);
  line-height: 1.5;
}

.card-features {
  margin: 0 0 var(--spacing-md) 0;
  padding-left: var(--spacing-lg);
  list-style: none;
  color: var(--color-text-light);
  font-size: var(--font-size-sm);
}

.card-features li {
  margin-bottom: var(--spacing-sm);
  padding-left: var(--spacing-md);
  position: relative;
}

.card-features li::before {
  content: '✓';
  position: absolute;
  left: 0;
  color: var(--color-success);
  font-weight: bold;
}

.card-use-case {
  padding: var(--spacing-md);
  background-color: var(--color-bg-gray);
  border-radius: calc(var(--border-radius) - 2px);
  font-size: var(--font-size-sm);
}

.card-use-case strong {
  display: block;
  margin-bottom: var(--spacing-xs);
  color: var(--color-text-dark);
}

.card-use-case p {
  margin: 0;
  color: var(--color-text-light);
}

.mode-info {
  margin-top: var(--spacing-lg);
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

.info-box p {
  margin: 0;
  line-height: 1.6;
}

@media (max-width: 768px) {
  .mode-cards {
    grid-template-columns: 1fr;
  }

  .card-title {
    font-size: var(--font-size-lg);
  }
}
</style>
