<script setup lang="ts">
// RequestApiKeyPanel — 请求详情页上的「本次请求用的 API Key」卡片。
//
// 目的（2026-12-16）：请求详情页此前只在概览网格里用一行纯文本写着
// 「应用 / Key」（application_code · api_key_prefix）⇒ 看到限流报错时，
// 运维无法从这一页跳到该 Key 的设置页去调限额。
//
// 本卡片给出：Key 身份（ID / 前缀 / 别名 / 应用 / 归属用户）、状态、以及
// 三道限额（RPM / TPM / 并发）的**配置值**，并提供「打开 API Key 设置」
// 快捷入口（/keys/:id —— KeyDetailView，即该 Key 的设置页）。
//
// 数据来源：
//   · props：请求账本（request_logs）里的 api_key_id / api_key_prefix /
//     application_code / api_key_owner_user —— 权威「这次用的哪个 Key」。
//   · GET /api/keys/:id：Key 的配置（限额 / 别名 / 启用状态）。
//     该端点在 admin 档 + 租户隔离（admin/keys.go#assertKeyTenantScope）
//     ⇒ 读不到时**如实显示「读不到」**，不吞错也不假装有数据。
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import { useApiKeyInfo } from '../../composables/useApiKeyInfo'
import { describeLimit, type LimitKind } from './apiKeyRateLimit'

const props = defineProps<{
  apiKeyId?: number | null
  apiKeyPrefix?: string | null
  applicationCode?: string | null
  ownerUser?: string | null
}>()

const { t } = useI18n()
const router = useRouter()

const keyId = computed(() => (props.apiKeyId == null ? null : props.apiKeyId))
const { key, loading, error } = useApiKeyInfo(keyId)

const prefix = computed(() => key.value?.key_prefix || props.apiKeyPrefix || '')

function limitText(kind: LimitKind): string {
  const raw = key.value
  if (!raw) return '—'
  const value =
    kind === 'rpm'
      ? raw.rate_limit_rpm
      : kind === 'tpm'
        ? raw.rate_limit_tpm
        : raw.rate_limit_concurrent
  const display = describeLimit(value ?? null, kind)
  switch (display.kind) {
    case 'value':
      // 数值本身是语言中立的 ⇒ 直接渲染数字，不为它单造一条「{n}」文案
      // （那种纯占位符文案在 8 个语种里逐字相同 ⇒ 会顶到「未翻译」棘轮）。
      return String(display.value)
    case 'unlimited':
      return t('requestDetail.apiKey.limit.unlimited')
    case 'tierDefault':
      return t('requestDetail.apiKey.limit.tierDefault')
    case 'unset':
      return t('requestDetail.apiKey.limit.unset')
    default:
      return t('requestDetail.apiKey.limit.unknown')
  }
}

function openSettings() {
  const id = props.apiKeyId
  if (id == null) return
  void router.push(`/keys/${id}`)
}
</script>

<template>
  <section class="apikey-card" data-testid="request-api-key">
    <div class="head">
      <span class="lbl">{{ t('requestDetail.apiKey.title') }}</span>
      <button
        v-if="apiKeyId != null"
        type="button"
        class="btn btn-sm"
        data-testid="apikey-open-settings"
        @click="openSettings"
      >{{ t('requestDetail.apiKey.openSettings') }}</button>
    </div>

    <p v-if="apiKeyId == null" class="muted" data-testid="apikey-none">
      {{ t('requestDetail.apiKey.noKey') }}
    </p>

    <template v-else>
      <div class="ident">
        <code v-if="prefix">{{ prefix }}</code>
        <span v-else class="muted">—</span>
        <span class="muted">#{{ apiKeyId }}</span>
      </div>

      <dl class="kv">
        <div class="row">
          <dt>{{ t('requestDetail.apiKey.application') }}</dt>
          <dd>{{ key?.application_code || applicationCode || '—' }}</dd>
        </div>
        <div class="row">
          <dt>{{ t('requestDetail.apiKey.alias') }}</dt>
          <dd>{{ key?.key_alias || '—' }}</dd>
        </div>
        <div class="row">
          <dt>{{ t('requestDetail.apiKey.owner') }}</dt>
          <dd>{{ key?.owner_user || ownerUser || '—' }}</dd>
        </div>
        <div class="row">
          <dt>{{ t('requestDetail.apiKey.state') }}</dt>
          <dd v-if="key">{{ key.enabled ? t('requestDetail.apiKey.enabled') : t('requestDetail.apiKey.disabled') }}</dd>
          <dd v-else class="muted">{{ loading ? '…' : '—' }}</dd>
        </div>
        <div class="row">
          <dt>{{ t('requestDetail.apiKey.rpm') }}</dt>
          <dd>{{ limitText('rpm') }}</dd>
        </div>
        <div class="row">
          <dt>{{ t('requestDetail.apiKey.tpm') }}</dt>
          <dd>{{ limitText('tpm') }}</dd>
        </div>
        <div class="row">
          <dt>{{ t('requestDetail.apiKey.concurrent') }}</dt>
          <dd>{{ limitText('concurrent') }}</dd>
        </div>
      </dl>

      <p v-if="error" class="muted small" data-testid="apikey-detail-unavailable">
        {{ t('requestDetail.apiKey.detailUnavailable') }}
      </p>
    </template>
  </section>
</template>

<style scoped>
.apikey-card {
  margin-bottom: 12px; padding: 12px; border: 1px solid var(--border);
  border-radius: 8px; background: var(--bg-subtle, var(--surface-secondary));
}
.head {
  display: flex; align-items: center; justify-content: space-between;
  gap: 8px; margin-bottom: 8px;
}
.lbl { color: var(--muted); font-size: 11px; }
.ident { display: flex; align-items: baseline; gap: 6px; margin-bottom: 8px; }
.ident code { font-size: 12px; word-break: break-all; }
.kv { margin: 0; display: grid; grid-template-columns: repeat(auto-fill, minmax(220px, 1fr)); gap: 4px 12px; }
.kv .row { display: flex; gap: 6px; align-items: baseline; font-size: 12px; }
.kv dt { color: var(--muted); font-size: 11px; white-space: nowrap; }
.kv dd { margin: 0; word-break: break-all; }
.muted { color: var(--muted); font-size: 12px; }
.small { font-size: 11px; margin-top: 8px; }
</style>
