<script setup lang="ts">
/**
 * NavGlyph — 菜单项 / 分组前的图标。
 * · 分组：按分组 id 取线性图标。
 * · 条目：自带 emoji（旧 IA）时原样显示；为空（新 IA 剥离 emoji）时按路径取线性图标，
 *   未登记的动态条目（插件、远端运维新增项）用通用菜单图标，不再回退成文案首字。
 */
import { computed } from 'vue'
import { navGroupGlyph, navItemGlyph, usableEmojiIcon } from './navGlyphs'

const props = withDefaults(
  defineProps<{
    path?: string
    icon?: string
    groupId?: string
    size?: number
  }>(),
  { path: undefined, icon: undefined, groupId: undefined, size: 16 },
)

const emoji = computed(() => (props.groupId ? '' : usableEmojiIcon(props.icon)))
const glyph = computed(() => (props.groupId ? navGroupGlyph(props.groupId) : navItemGlyph(props.path)))
</script>

<template>
  <span v-if="emoji" class="nav-glyph nav-glyph--emoji" data-nav-glyph="emoji">{{ emoji }}</span>
  <component
    :is="glyph"
    v-else
    class="nav-glyph"
    :data-nav-glyph="groupId ? 'group' : 'item'"
    :style="{ width: size + 'px', height: size + 'px' }"
  />
</template>

<style scoped>
.nav-glyph {
  display: inline-block;
  flex-shrink: 0;
  vertical-align: middle;
}
.nav-glyph--emoji {
  line-height: 1;
}
</style>
