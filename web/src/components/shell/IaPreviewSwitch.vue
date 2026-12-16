<script setup lang="ts">
/**
 * IaPreviewSwitch — 试用新控制台 / 返回旧版。
 * 只切换导航投影（useIaPreview），不改路由与业务页。
 */
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { useIaPreview } from '../../composables/useIaPreview'

const { t } = useI18n()
const { isNextIa, toggle } = useIaPreview()

const label = computed(() =>
  isNextIa.value ? t('nav.iaPreview.backCurrent') : t('nav.iaPreview.tryNext'),
)
const hint = computed(() =>
  isNextIa.value ? t('nav.iaPreview.hintNext') : t('nav.iaPreview.hintCurrent'),
)
</script>

<template>
  <span class="ia-preview-switch-group">
    <button
      type="button"
      class="ia-preview-switch"
      :class="{ 'ia-preview-switch--next': isNextIa }"
      :title="hint"
      :aria-label="label"
      :data-ia-preview="isNextIa ? 'next' : 'current'"
      data-testid="ia-preview-switch"
      @click="toggle"
    >
      <span class="ia-preview-switch__label">{{ label }}</span>
    </button>
    <span
      v-if="isNextIa"
      class="ia-preview-switch__badge"
      data-testid="ia-preview-badge"
    >{{ t('nav.iaPreview.badge') }}</span>
  </span>
</template>

<style scoped>
.ia-preview-switch-group {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}
.ia-preview-switch {
  border: 1px solid var(--kx-border, #d0d5dd);
  background: var(--kx-surface, #fff);
  color: var(--kx-text, #1b1f24);
  border-radius: 7px;
  padding: 4px 10px;
  cursor: pointer;
  font-size: 12px;
  line-height: 1.3;
}
.ia-preview-switch--next {
  border-color: var(--kx-primary, #1e4fd6);
  color: var(--kx-primary-hover, var(--kx-primary, #1e4fd6));
  background: var(--kx-primary-soft, #e8f0ff);
}
.ia-preview-switch__badge {
  font-size: 10px;
  font-weight: 700;
  letter-spacing: 0.02em;
  color: var(--kx-primary-hover, var(--kx-primary, #1e4fd6));
  background: var(--kx-primary-soft, #e8f0ff);
  border: 1px solid color-mix(in srgb, var(--kx-primary, #1e4fd6) 35%, transparent);
  border-radius: 999px;
  padding: 2px 7px;
  white-space: nowrap;
}
</style>
