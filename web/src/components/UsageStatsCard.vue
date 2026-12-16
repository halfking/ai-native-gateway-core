<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

export interface UsageStats {
  model_count?: number      // 使用的模型数
  total_requests?: number   // 总请求数
  total_tokens?: number     // 总token量
  input_tokens?: number     // 输入token
  output_tokens?: number    // 输出token
  cache_tokens?: number     // 缓存token
  cache_rate?: number       // 缓存率（百分比 0-100）
  success_rate?: number     // 成功率（百分比 0-100）
  consumed_credits?: number // 消耗积分数
}

interface Props {
  stats?: UsageStats
  loading?: boolean
}

const props = withDefaults(defineProps<Props>(), {
  loading: false
})

const { t, locale } = useI18n()

// 格式化大数字
function formatNum(val?: number): string {
  if (val === undefined || val === null) return '-'
  if (val >= 1_000_000) return (val / 1_000_000).toFixed(1) + 'M'
  if (val >= 1_000) return (val / 1_000).toFixed(1) + 'K'
  return val.toFixed(0)
}

// 格式化百分比
function formatPercent(val?: number): string {
  if (val === undefined || val === null) return '-'
  return val.toFixed(1) + '%'
}

// 多语言标签映射
const labels = {
  'zh-CN': {
    modelCount: '使用模型数',
    totalRequests: '总请求数',
    totalTokens: '总Token数',
    inputTokens: '输入Token',
    outputTokens: '输出Token',
    cacheTokens: '缓存Token',
    cacheRate: '缓存率',
    successRate: '成功率',
    consumedCredits: '消耗积分'
  },
  'en': {
    modelCount: 'Models Used',
    totalRequests: 'Total Requests',
    totalTokens: 'Total Tokens',
    inputTokens: 'Input Tokens',
    outputTokens: 'Output Tokens',
    cacheTokens: 'Cache Tokens',
    cacheRate: 'Cache Rate',
    successRate: 'Success Rate',
    consumedCredits: 'Consumed Credits'
  },
  'zh-TW': {
    modelCount: '使用模型數',
    totalRequests: '總請求數',
    totalTokens: '總Token數',
    inputTokens: '輸入Token',
    outputTokens: '輸出Token',
    cacheTokens: '快取Token',
    cacheRate: '快取率',
    successRate: '成功率',
    consumedCredits: '消耗積分'
  },
  'ja': {
    modelCount: '使用モデル数',
    totalRequests: '総リクエスト数',
    totalTokens: '総トークン数',
    inputTokens: '入力トークン',
    outputTokens: '出力トークン',
    cacheTokens: 'キャッシュトークン',
    cacheRate: 'キャッシュ率',
    successRate: '成功率',
    consumedCredits: '消費ポイント'
  },
  'de': {
    modelCount: 'Verwendete Modelle',
    totalRequests: 'Gesamtanfragen',
    totalTokens: 'Gesamttoken',
    inputTokens: 'Input-Token',
    outputTokens: 'Output-Token',
    cacheTokens: 'Cache-Token',
    cacheRate: 'Cache-Rate',
    successRate: 'Erfolgsquote',
    consumedCredits: 'Verbrauchte Credits'
  },
  'fr': {
    modelCount: 'Modèles utilisés',
    totalRequests: 'Requêtes totales',
    totalTokens: 'Tokens totaux',
    inputTokens: 'Tokens d\'entrée',
    outputTokens: 'Tokens de sortie',
    cacheTokens: 'Tokens en cache',
    cacheRate: 'Taux de cache',
    successRate: 'Taux de succès',
    consumedCredits: 'Crédits consommés'
  },
  'es': {
    modelCount: 'Modelos utilizados',
    totalRequests: 'Solicitudes totales',
    totalTokens: 'Tokens totales',
    inputTokens: 'Tokens de entrada',
    outputTokens: 'Tokens de salida',
    cacheTokens: 'Tokens en caché',
    cacheRate: 'Tasa de caché',
    successRate: 'Tasa de éxito',
    consumedCredits: 'Créditos consumidos'
  },
  'ar': {
    modelCount: 'النماذج المستخدمة',
    totalRequests: 'إجمالي الطلبات',
    totalTokens: 'إجمالي الرموز',
    inputTokens: 'رموز الإدخال',
    outputTokens: 'رموز الإخراج',
    cacheTokens: 'رموز ذاكرة التخزين',
    cacheRate: 'معدل ذاكرة التخزين',
    successRate: 'معدل النجاح',
    consumedCredits: 'الرصيد المستهلك'
  }
}

function getLabel(key: keyof typeof labels['zh-CN']): string {
  const lang = locale.value as keyof typeof labels
  return labels[lang]?.[key] || labels['en'][key]
}

// 卡片数据（9个统计指标）
const cardItems = computed(() => {
  return [
    { label: getLabel('modelCount'), value: props.stats?.model_count ?? '-', unit: '' },
    { label: getLabel('totalRequests'), value: formatNum(props.stats?.total_requests), unit: '' },
    { label: getLabel('totalTokens'), value: formatNum(props.stats?.total_tokens), unit: '' },
    { label: getLabel('inputTokens'), value: formatNum(props.stats?.input_tokens), unit: '' },
    { label: getLabel('outputTokens'), value: formatNum(props.stats?.output_tokens), unit: '' },
    { label: getLabel('cacheTokens'), value: formatNum(props.stats?.cache_tokens), unit: '' },
    { label: getLabel('cacheRate'), value: formatPercent(props.stats?.cache_rate), unit: '' },
    { label: getLabel('successRate'), value: formatPercent(props.stats?.success_rate), unit: '' },
    { label: getLabel('consumedCredits'), value: formatNum(props.stats?.consumed_credits), unit: '' }
  ]
})
</script>

<template>
  <div class="usage-stats-card" :class="{ loading: props.loading }">
    <div class="stats-grid">
      <div v-for="(item, idx) in cardItems" :key="idx" class="stat-item">
        <div class="stat-label">{{ item.label }}</div>
 <div class="stat-value">
   <span class="value">{{ item.value }}</span>
   <span v-if="item.unit" class="unit">{{ item.unit }}</span>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped lang="scss">
.usage-stats-card {
  background: var(--card);
  border-radius: 4px;
  padding: 16px;
  margin-bottom: 16px;
  box-shadow: var(--kx-shadow-xs);

  &.loading {
    opacity: 0.6;
    pointer-events: none;
  }

  .stats-grid {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(120px, 1fr));
    gap: 16px;
  }

  .stat-item {
    display: flex;
    flex-direction: column;
    padding: 12px;
    background: var(--bg);
    border-radius: 4px;
    border-left: 3px solid var(--accent);

    .stat-label {
      font-size: 12px;
      color: var(--muted);
      margin-bottom: 8px;
      white-space: nowrap;
      overflow: hidden;
      text-overflow: ellipsis;
    }

    .stat-value {
      display: flex;
      align-items: baseline;
      gap: 4px;

      .value {
 font-size: 18px;
        font-weight: 600;
        color: var(--text);
      }

      .unit {
        font-size: 12px;
        color: var(--muted);
      }
    }
  }

/*
  ★ 2026-12-07 L417 轮订正：原写 1200px（白名单外）⇒ 收敛到白名单值 1440。
  ★ 依据＝同族同款栅格先例 `components/board/BoardProviderSection.vue:581` 与
  ★ `components/board/BoardDistGrid.vue:449`（base 多列 → ≤1440 收 3 列 →
  ★ ≤768 收 2 列），本卡 9 个卡片项与它们同族。
  ★ 值 1200→1440 的方向＝【更早收拢】、不是放宽：base 是 auto-fit minmax(120px,1fr)
  ★ ⇒ 视口越宽 auto-fit 铺得越多列（1201px 视口铺 8 列、9 项 ⇒ 8+1 换行）★，
  ★ 原 1200 断点只挡住了 ≤1200、1201–1440 区间仍在拥挤形态 ⇒ 收敛到 1440
  ★ 把「拥挤区间」压到 >1440 的超宽屏，与同族先例逐档一致。
*/
  @media (max-width: 1440px) {
    .stats-grid {
      grid-template-columns: repeat(3, 1fr);
    }
  }

  @media (max-width: 768px) {
    .stats-grid {
      grid-template-columns: repeat(2, 1fr);
    }
  }

  @media (max-width: 480px) {
    .stats-grid {
      grid-template-columns: 1fr;
    }
  }
}
</style>
