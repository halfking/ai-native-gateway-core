<script setup lang="ts">
// WindowQuotaConfigPage.vue — 窗口额度配置页的路由壳（2026-12-16 核实修复，缺口 #2）。
//
// 背景：写页 WindowQuotaConfigView 此前未注册路由 ⇒ 管理台没有任何入口可达；
// 现注册 /admin/billing/window-quota/config?tenant=...，本壳负责从 query 取
// 租户（缺失时提供租户选择器）并把 tenantId prop 传给配置视图。

import { ref, onMounted, watch } from 'vue'
import { useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { ElSelect, ElOption, ElEmpty } from 'element-plus'
import WindowQuotaConfigView from './WindowQuotaConfigView.vue'
import { getTenantsAdmin } from '../api/admin'

const route = useRoute()
const { t } = useI18n()

const tenantId = ref<string>((route.query.tenant as string) || '')
const tenantOptions = ref<{ code: string; name: string }[]>([])

async function loadTenantOptions() {
  try {
    const tenants = await getTenantsAdmin()
    tenantOptions.value = (tenants || []).map(tn => ({ code: tn.code, name: tn.name || tn.code }))
  } catch (error) {
    console.error('Failed to load tenants:', error)
  }
}

function onTenantChange(code: string) {
  tenantId.value = code
  const url = new URL(window.location.href)
  if (code) {
    url.searchParams.set('tenant', code)
  } else {
    url.searchParams.delete('tenant')
  }
  window.history.replaceState({}, '', url.toString())
}

watch(
  () => route.query.tenant,
  (val) => {
    tenantId.value = (val as string) || ''
  }
)

onMounted(() => {
  void loadTenantOptions()
})
</script>

<template>
  <div class="window-quota-config-page">
    <div class="tenant-bar">
      <span class="tenant-label">{{ t('windowQuota.label.tenant') }}:</span>
      <el-select
        :model-value="tenantId"
        :placeholder="t('windowQuota.label.tenant')"
        style="width: 240px"
        @change="onTenantChange"
      >
        <el-option
          v-for="opt in tenantOptions"
          :key="opt.code"
          :label="opt.name + ' (' + opt.code + ')'"
          :value="opt.code"
        />
      </el-select>
    </div>
    <WindowQuotaConfigView
      v-if="tenantId"
      :key="tenantId"
      :tenant-id="tenantId"
    />
    <el-empty v-else :description="t('windowQuota.error.tenantRequired')" />
  </div>
</template>

<style scoped lang="scss">
.window-quota-config-page {
  padding: 12px 20px 20px;

  .tenant-bar {
    display: flex;
    align-items: center;
    gap: 8px;
    margin-bottom: 8px;

    .tenant-label {
      font-size: 14px;
      color: #666;
    }
  }
}
</style>
