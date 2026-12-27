<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { sessionPingCredential, type CredentialSessionPingResponse } from '../api/credential-monitor'
import InferenceResult from './InferenceResult.vue'

const props = defineProps<{ credentialId: number; model: string; canEdit: boolean; compact?: boolean; blocked?: boolean }>()
const emit = defineEmits<{ busy: [value: boolean] }>()
const { t } = useI18n()
const result = ref<CredentialSessionPingResponse>()
const failed = ref(false)
const pending = ref(false)
const disabled = computed(() => pending.value || props.blocked || !props.canEdit || !(props.credentialId > 0) || !props.model.trim())
let generation = 0
watch(() => [props.credentialId, props.model, props.canEdit], () => {
  generation++
  result.value = undefined
  failed.value = false
})
// A tab switch unmounts this component before the request settles.
function release() {
  if (!pending.value) return
  pending.value = false
  emit('busy', false)
}
onBeforeUnmount(release)

async function run() {
  if (disabled.value) return
  const ticket = generation
  pending.value = true
  emit('busy', true)
  result.value = undefined
  failed.value = false
  try {
    const response = await sessionPingCredential(props.credentialId, props.model)
    if (ticket === generation) result.value = response
  } catch {
    if (ticket === generation) failed.value = true
  } finally {
    release()
  }
}
</script>

<template>
  <div>
    <button type="button" class="btn btn-sm btn-primary" :disabled="disabled" :title="t('ops.overview.callHint')" @click="run">
      {{ pending ? t('workTypes.testing') : t('ops.overview.callOnce') }}
    </button>
    <small v-if="!compact" class="call-hint">{{ t('ops.overview.callHint') }}</small>
    <InferenceResult v-if="result" :result="result" />
    <span v-else-if="failed" role="alert">{{ t('ops.overview.callFailed') }}</span>
  </div>
</template>

<style scoped>
.call-hint { display: block; margin-block: .4rem; line-height: 1.5; }
</style>
