<script setup lang="ts">
/**
 * MaintainHostView — 新 IA 壳内嵌 maintain SPA（2026-12-07 LGG-1）。
 *
 * 旧 IA：运维中心条目仍走 external 整页跳到 /maintain/*（maintain OpsShell）。
 * 新 IA：若再整页跳转，会卸掉 IaPreviewSidebar，看起来像「整菜单退回旧版」并抖动。
 * 本宿主把同一 URL 嵌进 iframe，外壳（topbar 精简态 + 左侧任务面）保持不变。
 *
 * 路由：/maintain-host/<rest> → iframe src=/maintain/<rest>
 * nginx 仍按原规则服务 maintain SPA；网关 SPA 路由不再落到 MaintainUnavailableView。
 */
import { computed } from 'vue'
import { useRoute } from 'vue-router'
import { maintainIframeSrcFromHostPath } from '@/config/maintainHost'

const route = useRoute()

const iframeSrc = computed(() => maintainIframeSrcFromHostPath(route.path, route.fullPath))
</script>

<template>
  <div class="maintain-host" data-testid="maintain-host">
    <iframe
      class="maintain-host__frame"
      :src="iframeSrc"
      title="maintain-ops"
      referrerpolicy="same-origin"
    />
  </div>
</template>

<style scoped>
.maintain-host {
  display: flex;
  flex: 1 1 auto;
  min-height: 0;
  width: 100%;
  height: 100%;
}
.maintain-host__frame {
  flex: 1 1 auto;
  width: 100%;
  border: 0;
  background: transparent;
}
</style>
