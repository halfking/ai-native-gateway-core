<template>
  <div class="license-step">
    <div class="step-header">
      <h2>{{ t('license.title') }}</h2>
      <p class="step-subtitle">{{ t('license.subtitle') }}</p>
    </div>

    <div class="step-content">
      <!-- 许可证文本区域 -->
      <div class="license-text-container">
        <div class="license-scroll">
   <div class="license-text">
     <h3>Apache License 2.0</h3>
     <p>{{ t('license.apacheLicense') }}</p>
     <pre>{{ apacheLicenseText }}</pre>
   </div>
        </div>
        <div class="scroll-indicator" v-if="!licenseFullyRead">
   <span>{{ t('license.scrollToRead') }}</span>
        </div>
      </div>

      <!-- 复选框 -->
      <div class="agreement-section">
 <label class="checkbox-label">
   <input
     type="checkbox"
            v-model="agreeToLicense"
     @change="onAgreementChange"
     :disabled="!licenseFullyRead"
          />
          <span>{{ t('license.agreeToTerms') }}</span>
        </label>
 <p class="checkbox-hint" v-if="!licenseFullyRead" style="color: var(--color-warning);">
   ℹ️ {{ t('license.mustScrollFully') }}
        </p>
      </div>

      <!-- 可选的诊断数据收集 -->
      <div class="telemetry-section">
        <label class="checkbox-label">
   <input
     type="checkbox"
     v-model="agreeToTelemetry"
   />
   <span>{{ t('license.allowTelemetry') }}</span>
        </label>
        <p class="checkbox-hint">{{ t('license.telemetryHint') }}</p>
      </div>
    </div>

    <!-- 步骤导航 -->
    <div class="step-navigation">
      <button class="btn btn-secondary" @click="goBack" :disabled="isLoading">
        {{ t('common.previous') }}
      </button>
      <button
        class="btn btn-primary"
        @click="goNext"
        :disabled="!canProceed || isLoading"
      >
        {{ isLoading ? t('common.loading') : t('common.next') }}
      </button>
      <button class="btn btn-text" @click="cancel" :disabled="isLoading">
 {{ t('common.cancel') }}
      </button>
    </div>
  </div>
</template>

<script setup lang="ts">
import { ref, computed, onMounted } from 'vue'
import { useInstallerStore } from '@/stores/installer'
import { useI18n } from '@/composables/useI18n'

const { t } = useI18n()
const store = useInstallerStore()

const agreeToLicense = ref(false)
const agreeToTelemetry = ref(true)
const licenseFullyRead = ref(false)
const isLoading = ref(false)

const apacheLicenseText = `
Apache License
Version 2.0, January 2004

TERMS AND CONDITIONS FOR USE, REPRODUCTION,
AND DISTRIBUTION

1. Definitions.

"License" shall mean the terms and conditions for use, reproduction,
and distribution as defined by Sections 1 through 9 of this document.

"Licensor" shall mean the copyright owner or entity authorized by
the copyright owner that is granting the License.

"Legal Entity" shall mean the union of the acting entity and all
other entities that control, are controlled by, or are under common
control with that entity. For the purposes of this definition,
"control" means (i) the power, direct or indirect, to cause the
direction or management of such entity, whether by contract or
otherwise, or (ii) ownership of fifty percent (50%) or more of the
outstanding shares, or (iii) beneficial ownership of such entity.

...

[Full Apache 2.0 License text would go here]
`.trim()

const canProceed = computed(() => agreeToLicense.value)

const onAgreementChange = () => {
  if (agreeToLicense.value) {
    store.setLicenseAgreed(true)
    store.setTelemetryEnabled(agreeToTelemetry.value)
  }
}

const handleScroll = (event: Event) => {
  const element = event.target as HTMLElement
  const scrollPercentage = (element.scrollTop + element.clientHeight) / element.scrollHeight
  if (scrollPercentage >= 0.95) {
    licenseFullyRead.value = true
  }
}

const goNext = async () => {
  if (!canProceed.value) return
  isLoading.value = true
  try {
    // 保存状态到 Pinia
    store.setCurrentStep(3)
    store.setLicenseAgreed(agreeToLicense.value)
    store.setTelemetryEnabled(agreeToTelemetry.value)
  } finally {
    isLoading.value = false
  }
}

const goBack = () => {
  store.setCurrentStep(1)
}

const cancel = () => {
  if (confirm(t('common.confirmCancel'))) {
    store.cancelInstallation()
  }
}

onMounted(() => {
  // 恢复之前的选择
  agreeToLicense.value = store.licenseAgreed
  agreeToTelemetry.value = store.telemetryEnabled

  // 添加滚动监听
  const licenseScrollElement = document.querySelector('.license-scroll')
  if (licenseScrollElement) {
    licenseScrollElement.addEventListener('scroll', handleScroll)
  }
})
</script>

<style scoped>
.license-step {
  display: flex;
  flex-direction: column;
  height: 100%;
  gap: 20px;
}

.step-header {
  text-align: center;
  margin-bottom: 10px;
}

.step-header h2 {
  margin: 0;
  color: var(--color-text);
  font-size: 24px;
  font-weight: 600;
}

.step-subtitle {
  margin: 8px 0 0 0;
  color: var(--color-text-secondary);
  font-size: 14px;
}

.step-content {
  flex: 1;
  display: flex;
  flex-direction: column;
  gap: 20px;
  overflow: hidden;
}

.license-text-container {
  flex: 1;
  display: flex;
  flex-direction: column;
  border: 1px solid var(--color-border);
  border-radius: 8px;
  overflow: hidden;
  position: relative;
  background-color: var(--color-bg-alt);
}

.license-scroll {
  flex: 1;
  overflow-y: auto;
  padding: 16px;
  font-size: 12px;
  line-height: 1.6;
  color: var(--color-text);
  background-color: var(--color-bg-alt);
}

.license-scroll h3 {
  margin-top: 0;
  font-size: 14px;
  font-weight: 600;
  color: var(--color-text);
}

.license-scroll pre {
  margin: 0;
  white-space: pre-wrap;
  word-wrap: break-word;
  font-family: monospace;
  font-size: 11px;
  color: var(--color-text-secondary);
}

.scroll-indicator {
  position: absolute;
  bottom: 0;
  left: 0;
  right: 0;
  height: 40px;
  background: linear-gradient(to top, var(--color-bg), transparent);
  display: flex;
  align-items: flex-end;
  justify-content: center;
  padding-bottom: 8px;
  color: var(--color-warning);
  font-size: 12px;
  pointer-events: none;
}

.agreement-section,
.telemetry-section {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.checkbox-label {
  display: flex;
  align-items: center;
  gap: 8px;
  cursor: pointer;
  user-select: none;
  font-size: 14px;
}

.checkbox-label input[type="checkbox"] {
  width: 18px;
  height: 18px;
  cursor: pointer;
  flex-shrink: 0;
}

.checkbox-label input[type="checkbox"]:disabled {
  cursor: not-allowed;
  opacity: 0.5;
}

.checkbox-hint {
  margin: 0 0 0 26px;
  font-size: 12px;
  color: var(--color-text-secondary);
}

.step-navigation {
  display: flex;
  gap: 10px;
  justify-content: flex-end;
}

.btn {
  padding: 10px 20px;
  border: none;
  border-radius: 6px;
  font-size: 14px;
  font-weight: 500;
  cursor: pointer;
  transition: all 0.2s;
}

.btn:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.btn-primary {
  background-color: var(--color-primary);
  color: white;
}

.btn-primary:hover:not(:disabled) {
  opacity: 0.9;
}

.btn-secondary {
  background-color: var(--color-bg-alt);
  color: var(--color-text);
  border: 1px solid var(--color-border);
}

.btn-secondary:hover:not(:disabled) {
  background-color: var(--color-border);
}

.btn-text {
  background-color: transparent;
  color: var(--color-text-secondary);
  text-decoration: underline;
}

.btn-text:hover:not(:disabled) {
  color: var(--color-text);
}
</style>
