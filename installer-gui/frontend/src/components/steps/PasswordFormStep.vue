<template>
  <div class="password-form-step">
    <div class="step-header">
      <h2 class="step-title">设置管理员密码</h2>
      <p class="step-description">
        创建安全的管理员账户密码（需要满足安全要求）
      </p>
    </div>

    <div class="step-content">
      <form class="password-form" @submit.prevent="handleSubmit">
 <div class="password-input-group">
          <div class="form-group">
     <label class="form-label">管理员密码 *</label>
     <div class="password-input-wrapper">
       <input
         v-model="localPassword"
  :type="showPassword ? 'text' : 'password'"
         class="form-input"
  placeholder="输入至少 8 个字符的密码"
  @input="validatePassword"
       />
       <button
  type="button"
  class="btn-toggle-password"
         @click="showPassword = !showPassword"
       >
  {{ showPassword ? '👁️' : '👁️‍🗨️' }}
       </button>
            </div>
     <div v-if="passwordErrors.length > 0" class="form-error">
       <ul>
         <li v-for="(error, idx) in passwordErrors" :key="idx">
    {{ error }}
  </li>
       </ul>
            </div>
   </div>

   <div class="form-group">
     <label class="form-label">确认密码 *</label>
     <div class="password-input-wrapper">
       <input
  v-model="localPasswordConfirm"
  :type="showPasswordConfirm ? 'text' : 'password'"
  class="form-input"
         placeholder="重新输入密码"
  @blur="validatePasswordMatch"
/>
       <button
  type="button"
         class="btn-toggle-password"
         @click="showPasswordConfirm = !showPasswordConfirm"
       >
  {{ showPasswordConfirm ? '👁️' : '👁️‍🗨️' }}
       </button>
     </div>
     <div v-if="passwordMismatch" class="form-error">
       两次输入的密码不一致
     </div>
   </div>
        </div>

 <!-- Password Strength Indicator -->
        <div class="strength-section">
   <div class="strength-info">
     <span class="strength-label">密码强度：</span>
     <span class="strength-value" :class="`strength-${passwordStrength}`">
{{ strengthLabel }}
     </span>
   </div>
   <div class="strength-bar-wrapper">
     <div class="strength-bar">
       <div
         class="strength-fill"
         :class="`strength-${passwordStrength}`"
         :style="{ width: strengthPercentage + '%' }"
       />
     </div>
          </div>
        </div>

        <!-- Requirements Checklist -->
        <div class="requirements-section">
   <h3 class="section-title">密码要求</h3>
   <div class="requirements-list">
            <div class="requirement-item" :class="{ met: hasLength }">
<span class="requirement-icon">{{ hasLength ? '✓' : '✗' }}</span>
       <span class="requirement-text">至少 8 个字符</span>
     </div>
     <div class="requirement-item" :class="{ met: hasUpperLower }">
       <span class="requirement-icon">{{ hasUpperLower ? '✓' : '✗' }}</span>
       <span class="requirement-text">包含大小写字母</span>
     </div>
     <div class="requirement-item" :class="{ met: hasNumber }">
       <span class="requirement-icon">{{ hasNumber ? '✓' : '✗' }}</span>
       <span class="requirement-text">包含数字</span>
     </div>
     <div class="requirement-item" :class="{ met: hasSpecial }">
       <span class="requirement-icon">{{ hasSpecial ? '✓' : '✗' }}</span>
       <span class="requirement-text">包含特殊字符（推荐）</span>
            </div>
   </div>
        </div>

        <!-- Info Box -->
 <div class="info-box">
   <strong>🔐 安全建议</strong>
   <ul>
            <li>使用强密码，包含大小写字母、数字和特殊字符</li>
     <li>避免使用个人信息或常见单词</li>
     <li>密码长度越长越安全</li>
            <li>安装完成后妥善保管密码</li>
   </ul>
        </div>
      </form>
    </div>
  </div>
</template>

<script setup lang="ts">
import { ref, computed } from 'vue';
import { useInstallerStore } from '@/stores/installer';
import { useValidation } from '@/composables/useValidation';

const store = useInstallerStore();
const { getPasswordStrength, validatePassword: validatePasswordFn } = useValidation();

const localPassword = ref<string>('');
const localPasswordConfirm = ref<string>('');
const showPassword = ref<boolean>(false);
const showPasswordConfirm = ref<boolean>(false);
const passwordErrors = ref<string[]>([]);
const passwordMismatch = ref<boolean>(false);

const passwordStrength = computed(() => {
  if (!localPassword.value) return 'weak';
  return getPasswordStrength(localPassword.value);
});

const strengthLabel = computed(() => {
  switch (passwordStrength.value) {
    case 'strong':
      return '强';
    case 'medium':
      return '中';
    default:
      return '弱';
  }
});

const strengthPercentage = computed(() => {
  switch (passwordStrength.value) {
    case 'strong':
      return 100;
    case 'medium':
      return 66;
    default:
      return 33;
  }
});

const hasLength = computed(
  () => localPassword.value.length >= 8
);

const hasUpperLower = computed(() => {
  const pwd = localPassword.value;
  return /[a-z]/.test(pwd) && /[A-Z]/.test(pwd);
});

const hasNumber = computed(() => /\d/.test(localPassword.value));

const hasSpecial = computed(
  () => /[!@#$%^&*()_+\-=[\]{};':"\\|,.<>/?]/.test(localPassword.value)
);

const validatePassword = (): void => {
  if (!localPassword.value) {
    passwordErrors.value = [];
    return;
  }

  const { errors } = validatePasswordFn(localPassword.value);
  passwordErrors.value = errors;
  validatePasswordMatch();
};

const validatePasswordMatch = (): void => {
  passwordMismatch.value =
    localPassword.value !== localPasswordConfirm.value &&
    localPasswordConfirm.value.length > 0;
};

const handleSubmit = (): void => {
  validatePassword();
  validatePasswordMatch();

  const hasErrors =
    passwordErrors.value.length > 0 ||
    passwordMismatch.value ||
    !localPassword.value;

  if (!hasErrors) {
    store.updateConfig({
      adminPassword: localPassword.value,
    });
  }
};
</script>

<style scoped>
.password-form-step {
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

.password-form {
  max-width: 500px;
  margin: 0 auto;
}

.password-input-group {
  margin-bottom: var(--spacing-2xl);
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

.password-input-wrapper {
  display: flex;
  align-items: center;
  gap: var(--spacing-sm);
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

.btn-toggle-password {
  padding: 8px 12px;
  background: none;
  border: none;
  cursor: pointer;
  font-size: var(--font-size-lg);
  transition: var(--transition);
  color: var(--color-text-light);
}

.btn-toggle-password:hover {
  color: var(--color-text-dark);
}

.form-error {
  color: var(--color-error);
  font-size: var(--font-size-sm);
  margin-top: var(--spacing-xs);
}

.form-error ul {
  margin: 0;
  padding-left: var(--spacing-md);
  list-style: disc;
}

.form-error li {
  margin-bottom: var(--spacing-xs);
}

.strength-section {
  margin-bottom: var(--spacing-2xl);
  padding: var(--spacing-md);
  background-color: var(--color-bg-gray);
  border-radius: var(--border-radius);
}

.strength-info {
  display: flex;
  align-items: center;
  gap: var(--spacing-md);
  margin-bottom: var(--spacing-sm);
  font-weight: 600;
}

.strength-label {
  color: var(--color-text-dark);
}

.strength-value {
  font-size: var(--font-size-lg);
  font-weight: 700;
  padding: 2px 8px;
  border-radius: 4px;
}

.strength-value.strength-weak {
  color: var(--color-error);
  background-color: rgba(220, 38, 38, 0.1);
}

.strength-value.strength-medium {
  color: var(--color-warning);
  background-color: rgba(217, 119, 6, 0.1);
}

.strength-value.strength-strong {
  color: var(--color-success);
  background-color: rgba(5, 150, 105, 0.1);
}

.strength-bar-wrapper {
  width: 100%;
}

.strength-bar {
  width: 100%;
  height: 6px;
  background-color: var(--color-border);
  border-radius: 3px;
  overflow: hidden;
}

.strength-fill {
  height: 100%;
  transition: width 0.3s ease;
}

.strength-fill.strength-weak {
  background-color: var(--color-error);
}

.strength-fill.strength-medium {
  background-color: var(--color-warning);
}

.strength-fill.strength-strong {
  background-color: var(--color-success);
}

.requirements-section {
  margin-bottom: var(--spacing-2xl);
}

.section-title {
  margin: 0 0 var(--spacing-md) 0;
  font-size: var(--font-size-lg);
  font-weight: 600;
  color: var(--color-text-dark);
}

.requirements-list {
  display: flex;
  flex-direction: column;
  gap: var(--spacing-sm);
}

.requirement-item {
  display: flex;
  align-items: center;
  gap: var(--spacing-md);
  padding: var(--spacing-sm);
  border-radius: var(--border-radius);
  color: var(--color-text-light);
  transition: var(--transition);
}

.requirement-item.met {
  color: var(--color-success);
  background-color: rgba(5, 150, 105, 0.1);
}

.requirement-icon {
  font-weight: bold;
  font-size: var(--font-size-lg);
}

.requirement-text {
  font-size: var(--font-size-sm);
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

@media (max-width: 768px) {
  .password-form {
    max-width: 100%;
  }
}
</style>
