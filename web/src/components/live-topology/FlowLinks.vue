<script setup lang="ts">
import { pathD } from '../../lib/liveFlow'
import type { TopoLayoutEdge } from '../../types/liveTopology'

defineProps<{
  links: TopoLayoutEdge[]
  label: (id: string) => string
  selected?: string
}>()
const emit = defineEmits<{ inspect: [edge: TopoLayoutEdge] }>()
</script>

<template>
  <svg class="flow-links" width="100%" height="100%">
    <path
      v-for="link in links" :key="link.id" :d="pathD(link)"
      role="button" tabindex="0" :data-flow-link="link.id"
      :aria-label="`${label(link.from)} → ${label(link.to)}`"
      :class="{ chosen: selected === link.id }"
      @click.stop="emit('inspect', link)"
      @keydown.enter.prevent="emit('inspect', link)"
      @keydown.space.prevent="emit('inspect', link)"
    ><title>{{ label(link.from) }} → {{ label(link.to) }}</title></path>
  </svg>
</template>

<style scoped>
.flow-links { position: absolute; inset: 0; pointer-events: none; overflow: hidden; }
path {
  pointer-events: stroke;
  stroke: transparent;
  stroke-width: 22;
  fill: none;
  cursor: pointer;
  outline: none;
}
path:hover, path:focus-visible, path.chosen { stroke: var(--kx-flow-link-focus); }
@media (pointer: coarse) { path { stroke-width: 32; } }
</style>
