<script setup lang="ts">
import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  getWorkTypeRouteLearning, putWorkTypeRouteLearning, type WorkTypeRouteLearning,
} from '../api-work-types'
import { surfaceError } from '../i18n/errorSurface'

const props = defineProps<{
  workTypeKey: string
  workTypeEnabled: boolean
  draftModels: string[]
  canStage: boolean
}>()
const emit = defineEmits<{ stage: [model: string] }>()
const { t, n } = useI18n()
const learning = ref<WorkTypeRouteLearning | null>(null)
const loading = ref(false)
const saving = ref(false)
const error = ref('')

async function load() {
  loading.value = true
  error.value = ''
  try {
    learning.value = await getWorkTypeRouteLearning(props.workTypeKey)
  } catch (e) {
    error.value = surfaceError(e)
  } finally {
    loading.value = false
  }
}

async function toggle() {
  if (!learning.value || saving.value) return
  saving.value = true
  error.value = ''
  try {
    const result = await putWorkTypeRouteLearning(props.workTypeKey, !learning.value.enabled)
    learning.value.enabled = result.enabled
  } catch (e) {
    error.value = surfaceError(e)
  } finally {
    saving.value = false
  }
}

function percent(value: number) {
  return n(value, { style: 'percent', maximumFractionDigits: 0 })
}

function inDraft(model: string) {
  return props.draftModels.includes(model.toLowerCase())
}

function loadOnOpen(event: Event) {
  if ((event.currentTarget as HTMLDetailsElement).open && !learning.value && !loading.value) void load()
}
</script>

<template>
  <details class="work-type-learning" @toggle="loadOnOpen">
    <summary>
      {{ t('workTypes.learning.title') }}
      <span v-if="learning" class="badge badge-gray" aria-live="polite">
        {{ t(learning.enabled ? 'workTypes.learning.on' : 'workTypes.learning.off') }}
      </span>
    </summary>
    <div v-if="error" class="alert alert-danger" role="alert">{{ error }}</div>
    <button class="btn btn-ghost btn-sm" type="button" :disabled="loading || saving" @click="load">
      {{ loading ? t('workTypes.loading') : t('workTypes.learning.refresh') }}
    </button>
    <template v-if="learning">
      <p class="text-muted">
        {{ t('workTypes.learning.basis', {
          days: learning.window_days, sessions: learning.min_sessions,
          percent: percent(learning.min_success_rate),
        }) }}
        {{ t('workTypes.learning.priority') }}
      </p>
      <button
        class="btn btn-ghost btn-sm"
        type="button"
        :disabled="loading || saving || (!workTypeEnabled && !learning.enabled)"
        @click="toggle"
      >
        {{ t(saving ? 'workTypes.saving' : learning.enabled ? 'workTypes.learning.turnOff' : 'workTypes.learning.turnOn') }}
      </button>
      <p v-if="!learning.candidates?.length" class="text-muted">{{ t('workTypes.learning.noCandidates') }}</p>
      <ol v-else class="work-type-learning__items">
        <li v-for="candidate in learning.candidates" :key="candidate.canonical_name">
          <span class="work-type-learning__model">{{ candidate.canonical_name }}</span>
          <span class="text-muted">
            {{ t('workTypes.learning.evidence', {
              success: candidate.successful_sessions, total: candidate.total_sessions,
              percent: percent(candidate.success_rate),
            }) }}
          </span>
          <button
            class="btn btn-ghost btn-sm"
            type="button"
            :disabled="loading || !canStage || inDraft(candidate.canonical_name)"
            @click="emit('stage', candidate.canonical_name)"
          >{{ t(inDraft(candidate.canonical_name) ? 'workTypes.learning.inDraft' : 'workTypes.learning.stage') }}</button>
        </li>
      </ol>
    </template>
  </details>
</template>

<style scoped>
.work-type-learning {
  margin-block: 8px;
  padding-block: 8px;
  border-block: 1px solid var(--border);
}
.work-type-learning summary { cursor: pointer; font-weight: 600; }
.work-type-learning :is(summary, p) { margin-block-end: 8px; }
.work-type-learning__items { display: grid; gap: 4px; padding-inline-start: 20px; }
.work-type-learning__items li > * { margin-inline-end: 8px; }
.work-type-learning__model { overflow-wrap: anywhere; }
</style>
