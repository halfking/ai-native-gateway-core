<script setup lang="ts">
import { ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { surfaceError } from '../i18n/errorSurface'
import { updateTenant, TENANT_STATUSES } from '../api'
import type { Tenant } from '../api'
import { useTenantStatusLabel } from '../composables/useTenantStatusLabel'
import { isValidContactEmail } from '../utils/tenantFormValidation'

const props = defineProps<{ tenant: Tenant }>()
const emit = defineEmits<{
  (e: 'close'): void
  (e: 'updated'): void
}>()

const { t } = useI18n()
const { tenantStatusLabel } = useTenantStatusLabel()

const form = ref({
  name: props.tenant.name,
  status: props.tenant.status,
  description: props.tenant.description,
  contact_email: props.tenant.contact_email,
})
const submitting = ref(false)
const error = ref('')

watch(() => props.tenant, (t) => {
  form.value = {
    name: t.name,
    status: t.status,
    description: t.description,
    contact_email: t.contact_email,
  }
})

async function handleSubmit() {
  if (!form.value.name) {
    error.value = t('tenants.edit.nameRequired')
    return
  }
  // ★ 应用层接管（2026-12-07 第 284 轮）：表单已加 `novalidate`，
  //   原生 `type="email"` 不再生效 ⇒ 邮箱格式约束搬到这里，
  //   错误文案走语言包 ⇒ 随 app locale 一起变。
  if (!isValidContactEmail(form.value.contact_email)) {
    error.value = t('tenants.edit.invalidEmail')
    return
  }
  submitting.value = true
  error.value = ''
  try {
    await updateTenant(props.tenant.code, {
      name: form.value.name,
      status: form.value.status,
      description: form.value.description,
      contact_email: form.value.contact_email,
    })
    emit('updated')
    emit('close')
  } catch (e: unknown) {
    error.value = surfaceError(e, { key: 'common.feedback.tenantUpdateFailed' })
  } finally {
    submitting.value = false
  }
}
</script>

<template>
  <div class="modal-backdrop" @click.self="emit('close')">
    <div class="modal-card">
      <h3>{{ t('tenants.edit.title', { code: tenant.code }) }}</h3>
      <div v-if="error" class="alert alert-danger">{{ error }}</div>
      <form @submit.prevent="handleSubmit" novalidate>
        <div class="form-group">
          <label>{{ t('tenants.edit.nameLabel') }} *</label>
          <input v-model="form.name" required />
        </div>
        <div class="form-group">
          <label>{{ t('tenants.edit.statusLabel') }}</label>
          <select v-model="form.status">
            <option v-for="s in TENANT_STATUSES" :key="s" :value="s">{{ tenantStatusLabel(s) }}</option>
          </select>
        </div>
        <div class="form-group">
          <label>{{ t('tenants.edit.contactLabel') }}</label>
          <input v-model="form.contact_email" type="email" />
        </div>
        <div class="form-group">
          <label>{{ t('tenants.edit.descLabel') }}</label>
          <textarea v-model="form.description" rows="3" />
        </div>
        <div class="modal-actions">
          <button type="submit" class="btn btn-primary" :disabled="submitting">
            {{ submitting ? t('common.saving') : t('common.save') }}
          </button>
          <button type="button" class="btn btn-ghost" @click="emit('close')">{{ t('common.cancel') }}</button>
        </div>
      </form>
    </div>
  </div>
</template>

<style scoped>
.modal-backdrop {
  position: fixed;
  inset: 0;
  background: var(--overlay-strong);
  display: flex;
  align-items: center;
  justify-content: center;
  z-index: 1000;
}
.modal-card {
  background: var(--card);
  border: 1px solid var(--border);
  border-radius: 12px;
  padding: 24px;
  width: 480px;
  max-height: 90vh;
  overflow-y: auto;
}
.modal-card h3 { margin: 0 0 16px; }
.form-group { margin-bottom: 12px; }
.form-group label { display: block; font-size: 13px; margin-bottom: 4px; }
.form-group input, .form-group select, .form-group textarea {
  width: 100%;
  padding: 4px 8px;
  background: var(--bg);
  border: 1px solid var(--border);
  border-radius: 4px;
  color: var(--text);
  font-size: 13px;
  font-family: inherit;
}
.modal-actions { display: flex; gap: 8px; justify-content: flex-end; margin-top: 16px; }
.alert { padding: 8px 12px; border-radius: 4px; font-size: 13px; margin-bottom: 12px; }
.alert-danger { background: var(--danger-bg); color: var(--danger); border: 1px solid var(--danger-bd); }
</style>
