<template>
  <div class="config-form-step">
    <div class="step-header">
      <h2 class="step-title">配置设置</h2>
      <p class="step-description">
 配置 LLM Gateway 的基本参数和数据库连接信息
      </p>
    </div>

    <div class="step-content">
      <form class="config-form" @submit.prevent="handleSubmit">
        <!-- Basic Settings -->
        <div class="form-section">
   <h3 class="section-title">基本设置</h3>

          <div class="form-group">
     <label class="form-label">端口号 *</label>
     <input
       v-model.number="localConfig.port"
       type="number"
min="1"
       max="65535"
       class="form-input"
       placeholder="8080"
@blur="validatePort"
     />
     <div v-if="errors.port" class="form-error">
       {{ errors.port }}
            </div>
   </div>

   <div class="form-group">
     <label class="form-label">管理员 Email *</label>
     <input
       v-model="localConfig.adminEmail"
type="email"
       class="form-input"
       placeholder="admin@example.com"
       @blur="validateEmail"
     />
     <div v-if="errors.email" class="form-error">
       {{ errors.email }}
     </div>
   </div>
        </div>

 <!-- Full Mode Settings -->
        <div v-if="localConfig.mode === 'full'" class="form-section">
   <h3 class="section-title">数据库配置（PostgreSQL）</h3>

   <div class="form-row">
     <div class="form-group">
<label class="form-label">主机名 *</label>
       <input
         v-model="localConfig.pgHost"
         type="text"
         class="form-input"
  placeholder="localhost"
         @blur="validatePgConfig"
       />
<div v-if="errors.pgHost" class="form-error">
         {{ errors.pgHost }}
       </div>
     </div>
     <div class="form-group">
       <label class="form-label">端口 *</label>
       <input
         v-model.number="localConfig.pgPort"
         type="number"
  min="1"
  max="65535"
         class="form-input"
  placeholder="5432"
         @blur="validatePgConfig"
       />
<div v-if="errors.pgPort" class="form-error">
         {{ errors.pgPort }}
       </div>
     </div>
   </div>

   <div class="form-group">
     <label class="form-label">用户名 *</label>
     <input
       v-model="localConfig.pgUsername"
       type="text"
       class="form-input"
placeholder="postgres"
       @blur="validatePgConfig"
     />
     <div v-if="errors.pgUsername" class="form-error">
       {{ errors.pgUsername }}
     </div>
   </div>

   <div class="form-group">
     <label class="form-label">密码 *</label>
     <input
       v-model="localConfig.pgPassword"
type="password"
       class="form-input"
       placeholder="输入数据库密码"
       @blur="validatePgConfig"
     />
     <div v-if="errors.pgPassword" class="form-error">
       {{ errors.pgPassword }}
     </div>
   </div>

   <!-- Redis Settings -->
   <h3 class="section-title">缓存配置（Redis）</h3>

   <div class="form-row">
     <div class="form-group">
       <label class="form-label">主机名 *</label>
       <input
  v-model="localConfig.redisHost"
         type="text"
  class="form-input"
         placeholder="localhost"
         @blur="validateRedisConfig"
/>
       <div v-if="errors.redisHost" class="form-error">
         {{ errors.redisHost }}
</div>
     </div>
     <div class="form-group">
       <label class="form-label">端口 *</label>
       <input
  v-model.number="localConfig.redisPort"
         type="number"
  min="1"
  max="65535"
         class="form-input"
         placeholder="6379"
  @blur="validateRedisConfig"
       />
       <div v-if="errors.redisPort" class="form-error">
  {{ errors.redisPort }}
       </div>
     </div>
   </div>
        </div>

 <!-- Info Box -->
        <div class="info-section">
   <div class="info-box">
     <strong>💾 配置说明</strong>
     <p v-if="localConfig.mode === 'lite'">
       Lite 模式不需要额外配置数据库，将使用内置的 SQLite。
       仅需配置访问端口和管理员邮箱。
     </p>
     <p v-else>
       Full 模式需要提供有效的 PostgreSQL 和 Redis 连接信息。
       确保这些服务在指定的主机和端口上可访问。
     </p>
   </div>
        </div>
      </form>
    </div>
  </div>
</template>

<script setup lang="ts">
import { ref, reactive, watch } from 'vue';
import { useInstallerStore } from '@/stores/installer';
import { useValidation } from '@/composables/useValidation';
import type { InstallConfig } from '@/stores/installer';

const store = useInstallerStore();
const { validatePort, validateEmail } = useValidation();

const localConfig = reactive<Partial<InstallConfig>>({
  ...store.config,
});

const errors = reactive<Record<string, string>>({});

const validatePortValue = (): void => {
  errors.port = '';
  if (!localConfig.port || !validatePort(localConfig.port)) {
    errors.port = '端口号必须在 1-65535 之间';
  }
};

const validateEmailValue = (): void => {
  errors.email = '';
  if (!localConfig.adminEmail || !validateEmail(localConfig.adminEmail)) {
    errors.email = '请输入有效的邮箱地址';
  }
};

const validatePgConfig = (): void => {
  errors.pgHost = '';
  errors.pgPort = '';
  errors.pgUsername = '';
  errors.pgPassword = '';

  if (!localConfig.pgHost) {
    errors.pgHost = '请输入主机名';
  }
  if (!localConfig.pgPort || !validatePort(localConfig.pgPort)) {
    errors.pgPort = '请输入有效的端口号';
  }
  if (!localConfig.pgUsername) {
    errors.pgUsername = '请输入用户名';
  }
  if (!localConfig.pgPassword) {
    errors.pgPassword = '请输入密码';
  }
};

const validateRedisConfig = (): void => {
  errors.redisHost = '';
  errors.redisPort = '';

  if (!localConfig.redisHost) {
    errors.redisHost = '请输入主机名';
  }
  if (!localConfig.redisPort || !validatePort(localConfig.redisPort)) {
    errors.redisPort = '请输入有效的端口号';
  }
};

const validatePort = (port: number): boolean => {
  return port > 0 && port <= 65535;
};

const validateEmail = (email: string): boolean => {
  const re = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;
  return re.test(email);
};

const handleSubmit = (): void => {
  validatePortValue();
  validateEmailValue();

  if (localConfig.mode === 'full') {
    validatePgConfig();
    validateRedisConfig();
  }

  const hasErrors = Object.values(errors).some((e) => e !== '');
  if (!hasErrors) {
    store.updateConfig(localConfig as Partial<InstallConfig>);
  }
};

watch(
  () => store.config,
  (newConfig) => {
    Object.assign(localConfig, newConfig);
  }
);
</script>

<style scoped>
.config-form-step {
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

.config-form {
  max-width: 600px;
  margin: 0 auto;
}

.form-section {
  margin-bottom: var(--spacing-2xl);
}

.section-title {
  margin: 0 0 var(--spacing-lg) 0;
  font-size: var(--font-size-lg);
  font-weight: 600;
  color: var(--color-text-dark);
  padding-bottom: var(--spacing-sm);
  border-bottom: 2px solid var(--color-primary);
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

.form-input {
  width: 100%;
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

.form-input::placeholder {
  color: var(--color-text-light);
}

.form-error {
  color: var(--color-error);
  font-size: var(--font-size-sm);
  margin-top: var(--spacing-xs);
}

.form-row {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: var(--spacing-md);
}

.info-section {
  margin-top: var(--spacing-2xl);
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
  .form-row {
    grid-template-columns: 1fr;
  }

  .config-form {
    max-width: 100%;
  }
}
</style>
