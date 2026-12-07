/**
 * liveTopologyTextTruncate.ts — 拓扑节点文本处理工具（简化版）
 * 
 * 用途：纯字符长度截断，配合 CSS ellipsis 和 tooltip 展示完整信息。
 * 
 * 设计原则（2026-12-08 简化版）：
 * 1. 简单截断：超过长度限制直接截断加省略号
 * 2. 依赖 tooltip：完整信息通过悬停展示
 * 3. 不做复杂缩写：避免过度处理
 */

/**
 * 供应商名称截断
 * 超过14字符截断
 */
export function truncateProviderName(name: string): string {
  if (!name) return ''
  const maxLen = 14
  return name.length > maxLen ? name.slice(0, maxLen) + '…' : name
}

/**
 * 模型名称截断
 * 超过16字符截断
 */
export function truncateModelName(name: string): string {
  if (!name) return ''
  const maxLen = 16
  return name.length > maxLen ? name.slice(0, maxLen) + '…' : name
}

/**
 * 通用处理函数：根据节点列类型选择合适的策略
 */
export function truncateNodeLabel(label: string, column: 'client' | 'gateway' | 'model' | 'provider'): string {
  switch (column) {
    case 'provider':
      return truncateProviderName(label)
    case 'model':
      return truncateModelName(label)
    case 'client':
    case 'gateway':
    default:
      // 客户端和网关节点保持原样
      return label
  }
}

/**
 * 生成 tooltip 内容：包含完整名称和附加信息
 */
export function generateNodeTooltip(node: {
  label: string
  column: string
  metric?: { requests: number; success: number; failure: number; tokens?: number }
  health?: string
  sub?: string
}): string {
  const lines: string[] = []
  
  // 完整名称
  lines.push(node.label)
  
  // 子标题（如果有）
  if (node.sub) {
    lines.push(node.sub)
  }
  
  // 健康状态
  if (node.health) {
    const healthLabel = node.health === 'healthy' ? '✓ Healthy' : 
                       node.health === 'degraded' ? '⚠ Degraded' : 
                       node.health === 'unhealthy' ? '✗ Unhealthy' : 
                       '? Unknown'
    lines.push(healthLabel)
  }
  
  // 指标信息
  if (node.metric && node.metric.requests > 0) {
    lines.push(`Requests: ${node.metric.requests.toLocaleString()}`)
    
    if (node.metric.success > 0 || node.metric.failure > 0) {
      const total = node.metric.success + node.metric.failure
      const successRate = total > 0 ? ((node.metric.success / total) * 100).toFixed(1) : '0.0'
      lines.push(`Success: ${successRate}%`)
    }
    
    if (node.metric.tokens && node.metric.tokens > 0) {
      lines.push(`Tokens: ${node.metric.tokens.toLocaleString()}`)
    }
  }
  
  return lines.join('\n')
}
