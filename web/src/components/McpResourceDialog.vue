<script setup lang="ts">
import { computed, nextTick, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { ApiError } from '../api/_core'
import { upstreamApi, upstreamBindings, type McpUpstream, type UpstreamKind, type UpstreamWrite } from '../api/mcp'
import { isSuperAdmin } from '../store'

type Action = 'detail' | 'create' | 'edit' | 'rotate' | 'unbind' | 'remove'
const props = defineProps<{
  kind: UpstreamKind, tenant: string, providers: McpUpstream[], credentials: McpUpstream[], connections: McpUpstream[]
}>()
const emit = defineEmits<{ changed: [] }>()
const { t } = useI18n()
const dialog = ref<HTMLDialogElement>()
const password = ref<HTMLInputElement>()
const action = ref<Action>()
const current = ref<McpUpstream>()
const form = ref<UpstreamWrite>({})
const error = ref('')
const busy = ref(false)
const creating = computed(() => action.value === 'create')
const editing = computed(() => creating.value || action.value === 'edit')
const affected = computed(() => current.value && upstreamBindings(current.value, props.connections))
const needsToken = computed(() => action.value === 'rotate' || (editing.value && props.kind === 'credentials'
  && form.value.auth_mode !== 'llm_gateway' && form.value.auth_mode !== current.value?.auth_mode))

async function open(mode: Action, row?: McpUpstream) {
  if (!isSuperAdmin() || busy.value || (row && !row.managed && mode !== 'detail')) return
  error.value = ''
  action.value = mode
  busy.value = true
  current.value = undefined
  dialog.value?.showModal()
  try {
    const item = row && await upstreamApi(props.kind, props.tenant).detail(row.id)
    current.value = item
    form.value = { name: item?.name || '', description: item?.description || '' }
    if (props.kind === 'credentials') form.value.auth_mode = item?.auth_mode || 'bearer'
    if (props.kind === 'connections') {
      // The read API omits the path. Only submit a URL when the operator replaces it.
      form.value.provider_id = item?.provider_id || props.providers[0]?.id
      form.value.credential_id = item?.credential_id || ''
      form.value.enabled = item?.enabled ?? false
    }
  } catch {
    error.value = 'failed'
  } finally {
    busy.value = false
    await nextTick()
    dialog.value?.querySelector<HTMLElement>('input:not(:disabled),select,button')?.focus()
  }
}
defineExpose({ open })

function close() {
  if (password.value) password.value.value = ''
  dialog.value?.close()
  action.value = undefined
  current.value = undefined
  form.value = {}
}

async function submit() {
  if (busy.value || !action.value || !isSuperAdmin()) return
  const item = current.value
  if (action.value === 'detail' || (!creating.value && !item?.managed)) return
  const api = upstreamApi(props.kind, props.tenant)
  busy.value = true
  error.value = ''
  try {
    if (action.value === 'remove' && item) {
      await api.remove(item.id)
    } else {
      const body: UpstreamWrite = editing.value ? { ...form.value } : {}
      if (!body.endpoint) delete body.endpoint
      if (action.value === 'unbind') body.credential_id = ''
      if (needsToken.value && password.value) {
        body.auth_secret = password.value.value
        password.value.value = ''
      }
      if (item) await api.update(item.id, body)
      else await api.create(body)
    }
    close()
    emit('changed')
  } catch (err) {
    const status = err instanceof ApiError ? err.status : 0
    error.value = status === 409 ? 'conflict' : status === 403 ? 'forbidden' : status === 400 ? 'invalid' : 'failed'
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <dialog ref="dialog" aria-labelledby="resource-title" @cancel.prevent="!busy && close()">
    <form v-if="action" @submit.prevent="submit">
      <h3 id="resource-title">{{ t(`mcpGateway.upstream.${kind}`) }} · {{ t(`mcpGateway.upstream.${action}`) }}</h3>
      <p v-if="busy">{{ t('common.feedback.loading') }}</p>
      <p v-if="error" role="alert">{{ t(`mcpGateway.upstream.${error}`) }}</p>
      <template v-if="current || creating">
        <strong v-if="!editing">{{ current?.name || current?.id }}</strong>
        <template v-if="action === 'detail' && current">
          <code>{{ current.id }}</code>
          <span>{{ t('mcpGateway.upstream.tenant') }} · {{ current.tenant_id }}</span>
          <span v-if="current.description">{{ current.description }}</span>
          <span v-if="current.auth_mode">{{ t('mcpGateway.manage.adapterAuthMode') }} · {{ current.auth_mode }}</span>
          <template v-if="kind === 'connections'">
            <span>{{ t('mcpGateway.upstream.origin') }} · {{ current.endpoint || '—' }}</span>
            <span>{{ t('mcpGateway.upstream.provider') }} · {{ providers.find(p => p.id === current?.provider_id)?.name || current.provider_id }}</span>
            <span>{{ t('mcpGateway.upstream.credential') }} · {{ credentials.find(k => k.id === current?.credential_id)?.name || current.credential_id || '—' }}</span>
          </template>
          <small v-if="!current.managed">{{ t('mcpGateway.upstream.legacyHint') }}</small>
        </template>
        <p v-if="action === 'remove' || action === 'unbind'">
          {{ t(action === 'remove' ? 'mcpGateway.upstream.confirmDelete' : 'mcpGateway.upstream.confirmUnbind', {name: current?.name}) }}
        </p>
        <template v-if="editing">
          <label>{{ t('mcpGateway.keys.name') }}<input v-model.trim="form.name" required maxlength="128" :disabled="!creating" /></label>
          <label>{{ t('mcpGateway.manage.adapterDescription') }}<input v-model="form.description" /></label>
          <template v-if="kind === 'connections'">
            <label>{{ t('mcpGateway.upstream.provider') }}
              <select v-model="form.provider_id" required><option v-for="p in providers" :key="p.id" :value="p.id">{{ p.name }}</option></select>
            </label>
            <label>{{ t('mcpGateway.manage.adapterEndpoint') }}
              <input v-model.trim="form.endpoint" type="url" :required="creating" :placeholder="current?.endpoint || t('mcpGateway.manage.adapterEndpointPh')" />
              <small v-if="!creating">{{ t('mcpGateway.upstream.keepEndpoint') }}</small>
            </label>
            <label>{{ t('mcpGateway.upstream.credential') }}
              <select v-model="form.credential_id" name="credential">
                <option value="">{{ t('mcpGateway.upstream.none') }}</option>
                <option v-for="k in credentials" :key="k.id" :value="k.id">{{ k.name }} · {{ k.auth_mode }}</option>
              </select>
            </label>
            <label class="toggle"><input v-model="form.enabled" type="checkbox" /> {{ t('mcpGateway.manage.adapterEnabled') }}</label>
          </template>
          <label v-if="kind === 'credentials'">{{ t('mcpGateway.manage.adapterAuthMode') }}
            <select v-model="form.auth_mode"><option>bearer</option><option>apikey</option><option>llm_gateway</option></select>
          </label>
        </template>
        <span v-if="affected && current">{{ t('mcpGateway.upstream.bindings') }} · {{ affected }}</span>
        <small v-if="action === 'rotate'">{{ t('mcpGateway.upstream.rotateHint') }}</small>
        <label v-if="needsToken">{{ t('mcpGateway.upstream.secret') }}
          <input ref="password" required type="password" autocomplete="new-password" />
        </label>
      </template>
      <footer>
        <button type="button" class="btn btn-ghost" :disabled="busy" @click="close">
          {{ t(action === 'detail' ? 'common.button.close' : 'common.button.cancel') }}
        </button>
        <button v-if="action !== 'detail' && (creating || current?.managed)" type="submit" :disabled="busy"
          class="btn" :class="action === 'remove' ? 'btn-danger' : 'btn-primary'">
          {{ t(editing ? 'common.button.save' : 'common.button.confirm') }}
        </button>
      </footer>
    </form>
  </dialog>
</template>

<style scoped>
dialog { width: min(480px, 92vw); max-height: 88dvh; overflow: auto; border: 1px solid var(--border); border-radius: 14px; padding: 24px; background: var(--card, var(--surface)); color: inherit; overflow-wrap: anywhere; }
dialog::backdrop { background: rgb(10 18 35 / 44%); }
form,label { display: grid; gap: 14px; grid-template-columns: minmax(0,1fr); }
label { gap:6px; }
input:not([type=checkbox]),select { width:100%; box-sizing:border-box; padding:9px 10px; border:1px solid var(--border); border-radius:7px; color:inherit; background:var(--surface); }
h3,p { margin:0; }
small,code { color:var(--text-secondary); }
.toggle input[type=checkbox] { width:auto; }
footer,.toggle { display:flex; align-items:center; gap:8px; }
footer { justify-content:flex-end; }
[role=alert] { color:var(--danger); }
</style>
