<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

const props = defineProps<{
  tenant: string
  tenantName?: string
  org?: { id: number; name: string } | null
  user?: string
  superAdmin?: boolean
  orgAdmin?: boolean
}>()
const { t } = useI18n()
const tenantPath = computed(() => ({
  path: `/tenants/${encodeURIComponent(props.tenant)}`,
  query: { tab: 'orgs', org: props.org ? String(props.org.id) : undefined },
}))
</script>

<template>
  <nav class="scope-path" data-testid="scope-path" :aria-label="t('scope.path')">
    <RouterLink v-if="superAdmin" to="/tenants">{{ t('tenants.list.title') }}</RouterLink>
    <RouterLink v-else to="/orgs">{{ t('orgs.list.title') }}</RouterLink>
    <RouterLink v-if="!orgAdmin && (org || user)" :to="tenantPath" data-testid="path-tenant">{{ tenantName || tenant }}</RouterLink>
    <span v-else :aria-current="!org && !user ? 'page' : undefined">{{ tenantName || tenant }}</span>
    <template v-if="org">
      <RouterLink v-if="user" :to="`/orgs/${org.id}?tab=members`" data-testid="path-org">{{ org.name }}</RouterLink>
      <span v-else aria-current="page">{{ org.name }}</span>
    </template>
    <span v-if="user" aria-current="page">{{ user }}</span>
  </nav>
</template>

<style scoped>
.scope-path { display: flex; align-items: center; flex-wrap: wrap; gap: 6px; margin: 0 0 14px; font-size: 13px; line-height: 1.7; color: var(--muted); }
.scope-path > * { overflow-wrap: anywhere; }
.scope-path > * + *::before { content: '/'; padding-inline: 4px 10px; color: var(--muted); }
.scope-path a { color: var(--accent); text-decoration: none; }
.scope-path a:hover { text-decoration: underline; }
.scope-path [aria-current] { color: var(--text); font-weight: 600; }
</style>
