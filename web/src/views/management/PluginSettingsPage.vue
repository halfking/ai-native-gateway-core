<template>
  <div class="plugin-settings-page">
    <div class="page-header">
      <h1>{{ t('plugin.providerConfig.title') }}</h1>
      <p class="subtitle">{{ t('plugin.providerConfig.subtitle') }}</p>
    </div>

    <div v-if="loading" class="loading-container">
      <div class="loading-spinner"></div>
      <p>{{ t('plugin.providerConfig.loading') }}</p>
    </div>

    <div v-else-if="error" class="error-container">
      <p class="error-message">{{ error }}</p>
      <button @click="loadConfig" class="retry-button">{{ t('plugin.providerConfig.retry') }}</button>
    </div>

    <div v-else class="settings-container">
      <!-- Configuration Source Info -->
      <div class="info-box">
        <div class="info-icon">ℹ️</div>
        <div>
          <strong>{{ t('plugin.providerConfig.sourceLabel') }}</strong> {{ configSourceText }}
          <br>
          <small>{{ t('plugin.providerConfig.restartHint') }}</small>
        </div>
      </div>

      <!-- Provider Selection Grid -->
      <div class="provider-grid">
        <!-- Auth Provider -->
        <div class="provider-card">
          <div class="card-header">
            <h3>{{ t('plugin.providerConfig.authProvider') }}</h3>
            <StatusBadge :status="getProviderStatus('auth_provider')" />
          </div>
          <div class="card-body">
            <select 
              v-model="configForm.auth_provider" 
              class="provider-select"
              :disabled="saving"
            >
              <option 
                v-for="provider in availableProviders.auth_providers" 
                :key="provider"
                :value="provider"
              >
                {{ getProviderDisplayName(provider) }}
              </option>
            </select>
            <p class="provider-description">
              {{ t('plugin.providerConfig.authProviderDesc') }}
            </p>
          </div>
        </div>

        <!-- User Manager -->
        <div class="provider-card">
          <div class="card-header">
            <h3>{{ t('plugin.providerConfig.userManager') }}</h3>
            <StatusBadge :status="getProviderStatus('user_manager')" />
          </div>
          <div class="card-body">
            <select 
              v-model="configForm.user_manager" 
              class="provider-select"
              :disabled="saving"
            >
              <option 
                v-for="provider in availableProviders.user_managers" 
                :key="provider"
                :value="provider"
              >
                {{ getProviderDisplayName(provider) }}
              </option>
            </select>
            <p class="provider-description">
              {{ t('plugin.providerConfig.userManagerDesc') }}
            </p>
          </div>
        </div>

        <!-- Tenant Manager -->
        <div class="provider-card">
          <div class="card-header">
            <h3>{{ t('plugin.providerConfig.tenantManager') }}</h3>
            <StatusBadge :status="getProviderStatus('tenant_manager')" />
          </div>
          <div class="card-body">
            <select 
              v-model="configForm.tenant_manager" 
              class="provider-select"
              :disabled="saving"
            >
              <option 
                v-for="provider in availableProviders.tenant_managers" 
                :key="provider"
                :value="provider"
              >
                {{ getProviderDisplayName(provider) }}
              </option>
            </select>
            <p class="provider-description">
              {{ t('plugin.providerConfig.tenantManagerDesc') }}
            </p>
          </div>
        </div>

        <!-- Approval Provider -->
        <div class="provider-card">
          <div class="card-header">
            <h3>{{ t('plugin.providerConfig.approvalProvider') }}</h3>
            <StatusBadge :status="getProviderStatus('approval_provider')" />
          </div>
          <div class="card-body">
            <select 
              v-model="configForm.approval_provider" 
              class="provider-select"
              :disabled="saving"
            >
              <option 
                v-for="provider in availableProviders.approval_providers" 
                :key="provider"
                :value="provider"
              >
                {{ getProviderDisplayName(provider) }}
              </option>
            </select>
            <p class="provider-description">
              {{ t('plugin.providerConfig.approvalProviderDesc') }}
            </p>
          </div>
        </div>
      </div>

      <!-- Casdoor Connection Parameters (★ 2026-12-03 参数可配置化轮 · 迁移 1014 配套) -->
      <div v-if="casdoorVisible" class="casdoor-params-section">
        <div class="section-header">
          <h2>{{ t('plugin.providerConfig.casdoorParamsTitle') }}</h2>
          <p class="section-subtitle">{{ t('plugin.providerConfig.casdoorParamsSubtitle') }}</p>
        </div>
        <div class="casdoor-params-grid">
          <div class="param-field">
            <label>{{ t('plugin.providerConfig.paramEndpoint') }}</label>
            <input v-model="casdoorForm.endpoint" type="text" :placeholder="'https://casdoor.example.com'" :disabled="saving" class="param-input" />
          </div>
          <div class="param-field">
            <label>{{ t('plugin.providerConfig.paramClientId') }}</label>
            <input v-model="casdoorForm.client_id" type="text" :disabled="saving" class="param-input" />
          </div>
          <div class="param-field">
            <label>{{ t('plugin.providerConfig.paramClientSecret') }}</label>
            <input v-model="casdoorForm.client_secret" type="password" :placeholder="casdoorSecretPlaceholder" :disabled="saving" class="param-input" />
            <small class="param-hint">{{ t('plugin.providerConfig.paramSecretHint') }}</small>
          </div>
          <div class="param-field">
            <label>{{ t('plugin.providerConfig.paramOrganization') }}</label>
            <input v-model="casdoorForm.organization" type="text" :disabled="saving" class="param-input" />
          </div>
          <div class="param-field">
            <label>{{ t('plugin.providerConfig.paramApplication') }}</label>
            <input v-model="casdoorForm.application" type="text" :disabled="saving" class="param-input" />
          </div>
          <div class="param-field">
            <label class="checkbox-label">
              <input v-model="casdoorForm.tls_skip_verify" type="checkbox" :disabled="saving" />
              {{ t('plugin.providerConfig.paramTlsSkipVerify') }}
            </label>
          </div>
          <div class="param-field param-field-wide">
            <label>{{ t('plugin.providerConfig.paramCertificate') }}</label>
            <textarea v-model="casdoorForm.certificate" rows="3" :disabled="saving" class="param-input param-textarea" />
          </div>
        </div>
        <div class="casdoor-actions">
          <button @click="testConnection" class="test-button" :disabled="testing">
            {{ testing ? t('plugin.providerConfig.testing') : t('plugin.providerConfig.testConnection') }}
          </button>
        </div>
        <!-- 三态结果展示 -->
        <div v-if="testResult" :class="['test-result-box', `test-${testResult.status}`]">
          <div class="test-result-icon">
            {{ testResult.status === 'ok' ? '✓' : testResult.status === 'auth_failed' ? '✗' : '⚠' }}
          </div>
          <div>
            <strong>{{ t(`plugin.providerConfig.testStatus_${testResult.status}`) }}</strong>
            <p class="test-detail">{{ testResult.detail }}</p>
            <small class="test-meta">{{ testResult.endpoint }} · {{ testResult.latency_ms }}ms
              <span v-if="testResult.http_status"> · HTTP {{ testResult.http_status }}</span>
            </small>
          </div>
        </div>
      </div>

      <!-- Action Buttons -->
      <div class="actions">
        <button
          @click="applyConfig"
          class="apply-button"
          :disabled="!hasChanges || saving"
        >
          {{ saving ? t('plugin.providerConfig.saving') : t('plugin.providerConfig.apply') }}
        </button>
        <button
          @click="resetConfig"
          class="reset-button"
          :disabled="!hasChanges || saving"
        >
          {{ t('plugin.providerConfig.reset') }}
        </button>
      </div>

      <!-- Warning Box -->
      <div v-if="hasChanges" class="warning-box">
        <div class="warning-icon">⚠️</div>
        <div>
          <strong>{{ t('plugin.providerConfig.importantNote') }}</strong>
          <ul>
            <li>{{ t('plugin.providerConfig.noteRestart') }}</li>
            <li>{{ t('plugin.providerConfig.noteEnv') }}</li>
            <li>{{ t('plugin.providerConfig.noteOffPeak') }}</li>
          </ul>
        </div>
      </div>

      <!-- Success Message -->
      <div v-if="successMessage" class="success-box">
        <div class="success-icon">✓</div>
        <p>{{ successMessage }}</p>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { defineComponent, h, ref, computed, onMounted, type PropType } from 'vue';
import { useI18n } from 'vue-i18n';
import { pluginConfigAPI, type PluginConfigResponse, type PluginConfig, type CasdoorConnectionParams, type CasdoorConnectionTestResult } from '@/api/modules/plugin-config';

const { t } = useI18n();

// Component for status badge
// 2026-11-16: 此处原先写的是 JSX（`<span class={...}>{...}</span>`）。JSX 在
// `<script setup lang="ts">` 里不被 SFC 编译链支持 ⇒ vue-tsc 报 TS1005，
// 且 `pnpm build` 在类型检查这一步整条失败。改为等价的 render function
// （同样的 class、同样的文案、同样的 title 属性，渲染结果不变）。
const StatusBadge = defineComponent({
  name: 'StatusBadge',
  props: {
    status: {
      type: Object as PropType<{ available: boolean; error: string }>,
      required: true,
    },
  },
  setup(props) {
    const { t } = useI18n();
    return () =>
      h(
        'span',
        { class: ['status-badge', props.status.available ? 'available' : 'unavailable'] },
        [
          props.status.available
            ? `● ${t('plugin.providerConfig.available')}`
            : `● ${t('plugin.providerConfig.unavailable')}`,
          props.status.error
            ? h('span', { class: 'status-error', title: props.status.error }, '!')
            : null,
        ],
      );
  },
});

// State
const loading = ref(true);
const saving = ref(false);
const error = ref('');
const successMessage = ref('');

const currentConfig = ref<PluginConfig | null>(null);
const configForm = ref<PluginConfig>({
  auth_provider: 'native',
  user_manager: 'native',
  tenant_manager: 'native',
  approval_provider: 'native',
});

const availableProviders = ref({
  auth_providers: [] as string[],
  user_managers: [] as string[],
  tenant_managers: [] as string[],
  approval_providers: [] as string[],
});

const providerStatus = ref<any>({});
const configSource = ref('');

// ── Casdoor 参数面（★ 1014 配套）──────────────────────────────────────
const maskedSecret = '******';
const casdoorForm = ref<CasdoorConnectionParams>({});
const casdoorSnapshot = ref<string>(''); // 加载时的参数序列化快照（hasChanges 用）
const testing = ref(false);
const testResult = ref<CasdoorConnectionTestResult | null>(null);

// casdoor 在任一 provider 选择里出现 ⇒ 参数面可见。
const casdoorVisible = computed(() => {
  const c = configForm.value;
  return c.auth_provider === 'casdoor' || c.user_manager === 'casdoor' ||
    c.tenant_manager === 'casdoor' || c.approval_provider === 'casdoor';
});

const casdoorSecretPlaceholder = computed(() =>
  casdoorForm.value.client_secret ? maskedSecret : '',
);

const serializeCasdoor = (p: CasdoorConnectionParams | undefined) =>
  JSON.stringify(p ?? {});

// Computed
const hasChanges = computed(() => {
  if (!currentConfig.value) return false;
  const selectionChanged =
    configForm.value.auth_provider !== currentConfig.value.auth_provider ||
    configForm.value.user_manager !== currentConfig.value.user_manager ||
    configForm.value.tenant_manager !== currentConfig.value.tenant_manager ||
    configForm.value.approval_provider !== currentConfig.value.approval_provider;
  const paramsChanged = casdoorVisible.value && serializeCasdoor(casdoorForm.value) !== casdoorSnapshot.value;
  return selectionChanged || paramsChanged;
});

const configSourceText = computed(() => {
  const source = configSource.value;
  if (source === 'environment') return t('plugin.providerConfig.sourceEnv');
  if (source === 'database') return t('plugin.providerConfig.sourceDb');
  return t('plugin.providerConfig.sourceDefault');
});

// Methods
const loadConfig = async () => {
  try {
    loading.value = true;
    error.value = '';

    const response = await pluginConfigAPI.getConfig();

    currentConfig.value = response.current;
    configForm.value = { ...response.current };
    availableProviders.value = response.available;
    providerStatus.value = response.status;
    configSource.value = response.source;

    // ★ 1014 配套：参数面加载（未配置过 ⇒ 空表单）
    casdoorForm.value = { ...(response.casdoor_params ?? {}) };
    casdoorSnapshot.value = serializeCasdoor(response.casdoor_params);
    testResult.value = null;

  } catch (err: any) {
    error.value = err.message || t('plugin.providerConfig.loadFailed');
  } finally {
    loading.value = false;
  }
};

const applyConfig = async () => {
  if (!hasChanges.value) return;

  try {
    saving.value = true;
    successMessage.value = '';
    error.value = '';

    // ★ 1014 配套：casdoor 可见时把参数段一并提交（masked secret = 服务端
    // 「保持现状」语义，原样回传安全）。
    const payload = { ...configForm.value } as typeof configForm.value & { casdoor_params?: CasdoorConnectionParams };
    if (casdoorVisible.value) {
      payload.casdoor_params = { ...casdoorForm.value };
    }

    const response = await pluginConfigAPI.updateConfig(payload);

    if (response.success) {
      currentConfig.value = { ...configForm.value };
      casdoorSnapshot.value = serializeCasdoor(casdoorForm.value);
      successMessage.value = response.message;

      // Auto-hide success message after 5 seconds
      setTimeout(() => {
        successMessage.value = '';
      }, 5000);
    }

  } catch (err: any) {
    error.value = err.message || t('plugin.providerConfig.updateFailed');
  } finally {
    saving.value = false;
  }
};

const resetConfig = () => {
  if (currentConfig.value) {
    configForm.value = { ...currentConfig.value };
  }
  casdoorForm.value = { ...(casdoorSnapshot.value ? JSON.parse(casdoorSnapshot.value) : {}) };
  testResult.value = null;
  successMessage.value = '';
  error.value = '';
};

// ★ B 桶：三态连接测试（无副作用探针；表单当前值优先，空字段回落服务端）
const testConnection = async () => {
  try {
    testing.value = true;
    testResult.value = null;
    error.value = '';
    testResult.value = await pluginConfigAPI.testCasdoorConnection({ ...casdoorForm.value });
  } catch (err: any) {
    error.value = err.message || t('plugin.providerConfig.testFailed');
  } finally {
    testing.value = false;
  }
};

const getProviderStatus = (providerType: string) => {
  return providerStatus.value[providerType] || { available: false, error: '' };
};

const getProviderDisplayName = (provider: string) => {
  if (provider === 'native') return t('plugin.providerConfig.nativeProvider');
  if (provider === 'casdoor') return t('plugin.providerConfig.casdoorProvider');
  return provider;
};

// Lifecycle
onMounted(() => {
  loadConfig();
});
</script>

<style scoped>
.plugin-settings-page {
  /* 契约 A（全屏）：根容器不得有 max-width 收窄 / margin:0 auto 居中。
     本文件此前写成 `max-width:1200px; margin:0 auto` ⇒ `pnpm build` 的
     ui-audit --strict 硬门直接 exit 1 ⇒ **整条前端构建失败、部署被 FATAL 拦下**。
     页面是管理端设置页，宽度由栅格（.provider-grid）自适应即可。 */
  padding: 24px;
}

.page-header {
  margin-bottom: 32px;
}

.page-header h1 {
  font-size: 28px;
  font-weight: 600;
  margin-bottom: 8px;
  color: #1a1a1a;
}

.subtitle {
  font-size: 14px;
  color: #666;
}

.loading-container, .error-container {
  text-align: center;
  padding: 48px 24px;
}

.loading-spinner {
  width: 40px;
  height: 40px;
  margin: 0 auto 16px;
  border: 4px solid var(--border);
  border-top: 4px solid var(--accent);
  border-radius: 50%;
  animation: spin 1s linear infinite;
}

@keyframes spin {
  0% { transform: rotate(0deg); }
  100% { transform: rotate(360deg); }
}

.error-message {
  color: #e74c3c;
  margin-bottom: 16px;
}

.retry-button {
  padding: 8px 24px;
  /* 2026-12-21 配色审计 C-01：底色改走主色令牌（#3498db 是写死的第三方蓝）
     + 文字改走 --on-primary（白字压 #3498db 只有 3.15:1）。 */
  background: var(--accent);
  color: var(--on-primary);
  border: none;
  border-radius: 4px;
  cursor: pointer;
}

.info-box, .warning-box, .success-box {
  display: flex;
  gap: 12px;
  padding: 16px;
  border-radius: 8px;
  margin-bottom: 24px;
}

.info-box {
  background: #e3f2fd;
  border: 1px solid #90caf9;
}

.warning-box {
  background: #fff3cd;
  border: 1px solid #ffc107;
}

.success-box {
  background: #d4edda;
  border: 1px solid #28a745;
}

.provider-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(280px, 1fr));
  gap: 24px;
  margin-bottom: 32px;
}

.provider-card {
  background: white;
  border: 1px solid #e0e0e0;
  border-radius: 8px;
  padding: 20px;
}

.card-header {
  display: flex;
  justify-content: space-between;
  align-items: center;
  margin-bottom: 16px;
}

.card-header h3 {
  font-size: 16px;
  font-weight: 600;
  color: #333;
  margin: 0;
}

.status-badge {
  font-size: 12px;
  padding: 4px 8px;
  border-radius: 12px;
}

.status-badge.available {
  color: #28a745;
  background: #d4edda;
}

.status-badge.unavailable {
  color: #dc3545;
  background: #f8d7da;
}

.provider-select {
  width: 100%;
  padding: 10px;
  border: 1px solid #ddd;
  border-radius: 4px;
  font-size: 14px;
  margin-bottom: 12px;
}

.provider-select:disabled {
  background: #f5f5f5;
  cursor: not-allowed;
}

.provider-description {
  font-size: 13px;
  color: #666;
  margin: 0;
}

.actions {
  display: flex;
  gap: 12px;
  margin-bottom: 24px;
}

.apply-button, .reset-button {
  padding: 12px 32px;
  border: none;
  border-radius: 6px;
  font-size: 14px;
  font-weight: 500;
  cursor: pointer;
  transition: all 0.2s;
}

.apply-button {
  /* 2026-12-21 配色审计 C-01：同上（写死第三方蓝 + 白字 3.15:1）⇒ 走令牌。 */
  background: var(--accent);
  color: var(--on-primary);
}

.apply-button:hover:not(:disabled) {
  background: var(--accent-h);
}

.apply-button:disabled {
  background: #ccc;
  cursor: not-allowed;
}

.reset-button {
  background: white;
  color: #666;
  border: 1px solid #ddd;
}

.reset-button:hover:not(:disabled) {
  background: #f5f5f5;
}

.warning-box ul {
  margin: 8px 0 0 0;
  padding-left: 20px;
}

.warning-box li {
  margin-bottom: 4px;
}

/* ── Casdoor 参数面（★ 1014 配套）────────────────────────────── */
.casdoor-params-section {
  background: white;
  border: 1px solid #e0e0e0;
  border-radius: 8px;
  padding: 20px;
  margin-bottom: 24px;
}

.section-header h2 {
  font-size: 18px;
  font-weight: 600;
  color: #1a1a1a;
  margin: 0 0 4px 0;
}

.section-subtitle {
  font-size: 13px;
  color: #666;
  margin: 0 0 16px 0;
}

.casdoor-params-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(280px, 1fr));
  gap: 16px;
}

.param-field {
  display: flex;
  flex-direction: column;
}

.param-field-wide {
  grid-column: 1 / -1;
}

.param-field label {
  font-size: 13px;
  font-weight: 500;
  color: #333;
  margin-bottom: 6px;
}

.param-input {
  padding: 8px 12px;
  border: 1px solid #ddd;
  border-radius: 4px;
  font-size: 14px;
  font-family: inherit;
}

.param-textarea {
  resize: vertical;
  font-family: monospace;
  font-size: 12px;
}

.param-hint {
  font-size: 12px;
  color: #999;
  margin-top: 4px;
}

.checkbox-label {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 13px;
  cursor: pointer;
}

.casdoor-actions {
  margin-top: 16px;
  display: flex;
  gap: 12px;
}

.test-button {
  padding: 8px 24px;
  /* 2026-12-21 配色审计 C-01：写死的 #27ae60 + 白字只有 2.87:1 ⇒ 走 success 令牌。 */
  background: var(--success);
  color: var(--on-primary);
  border: none;
  border-radius: 6px;
  font-size: 14px;
  font-weight: 500;
  cursor: pointer;
}

.test-button:hover:not(:disabled) {
  background: #219a52;
}

.test-button:disabled {
  background: #ccc;
  cursor: not-allowed;
}

.test-result-box {
  display: flex;
  gap: 12px;
  padding: 14px;
  border-radius: 8px;
  margin-top: 16px;
}

.test-result-box.test-ok {
  background: #d4edda;
  border: 1px solid #28a745;
}

.test-result-box.test-auth_failed {
  background: #f8d7da;
  border: 1px solid #dc3545;
}

.test-result-box.test-unreachable {
  background: #fff3cd;
  border: 1px solid #ffc107;
}

.test-result-icon {
  font-size: 20px;
  font-weight: bold;
}

.test-detail {
  margin: 4px 0;
  font-size: 13px;
  color: #333;
}

.test-meta {
  font-size: 12px;
  color: #666;
}
</style>
