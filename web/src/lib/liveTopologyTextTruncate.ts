/**
 * liveTopologyTextTruncate.ts — 拓扑节点文本缩写工具
 * 
 * 用途：为模型和供应商名称生成简短但可识别的缩写，
 * 配合 tooltip 展示完整信息，降低节点宽度以显示更多内容。
 * 
 * 设计原则：
 * 1. 保持唯一性：同一组节点的缩写不重复
 * 2. 保持可识别性：保留品牌/核心关键字
 * 3. 保留版本号：数字信息对识别很重要
 */

/**
 * 供应商名称缩写策略
 * 
 * 规则：
 * - 单词首字母大写组合（NVIDIA NIM → NVDA）
 * - 保留知名品牌简称（MiniMax → MMax）
 * - 短名称保持原样（如已经 ≤6 字符）
 */
export function truncateProviderName(name: string): string {
  if (!name) return ''
  
  // 已经很短的直接返回
  if (name.length <= 6) return name
  
  // 特殊品牌映射
  const brandMap: Record<string, string> = {
    'NVIDIA NIM': 'NVDA',
    'nvidia-latest': 'NVDA',
    'MiniMax': 'MMax',
    'apiclaude': 'apiC',
    'endless': 'endl',
    '1309ao-cache': '1309',
    'qwen3-embedding': 'qw3e',
  }
  
  const mapped = brandMap[name]
  if (mapped) return mapped
  
  // 多词组合：取每个单词首字母
  if (name.includes(' ') || name.includes('-')) {
    const words = name.split(/[\s-]+/).filter(w => w.length > 0)
    if (words.length >= 2) {
      // 取前4个单词的首字母（防止过长）
      return words
        .slice(0, 4)
        .map(w => w[0].toUpperCase())
        .join('')
    }
  }
  
  // 单词：保留前4-6个字符
  return name.slice(0, 6)
}

/**
 * 模型名称缩写策略
 * 
 * 规则：
 * - 保留系列前缀（claude → C, glm → glm, minimax → mm）
 * - 保留版本号（数字部分）
 * - 简化后缀（flash → f, turbo → t, preview → p）
 */
export function truncateModelName(name: string): string {
  if (!name) return ''
  
  // 已经很短的直接返回
  if (name.length <= 10) return name
  
  // 识别模型系列
  const seriesMap: Record<string, string> = {
    'claude': 'C',
    'glm': 'glm',
    'minimax': 'mm',
    'qwen': 'qw',
    'deepseek': 'ds',
    'gpt': 'gpt',
  }
  
  // 后缀简化
  const suffixMap: Record<string, string> = {
    'flash': 'f',
    'turbo': 't',
    'preview': 'p',
    'embedding': 'emb',
    'instruct': 'i',
  }
  
  // 分割成部分
  const parts = name.split('-')
  const result: string[] = []
  
  for (let i = 0; i < parts.length; i++) {
    const part = parts[i]
    
    // 第一部分：检查是否是系列名
    if (i === 0 && seriesMap[part.toLowerCase()]) {
      result.push(seriesMap[part.toLowerCase()])
      continue
    }
    
    // 数字版本号：保留
    if (/^\d+(\.\d+)?[a-z]?$/.test(part)) {
      result.push(part)
      continue
    }
    
    // 检查是否是可简化的后缀
    if (suffixMap[part.toLowerCase()]) {
      result.push(suffixMap[part.toLowerCase()])
      continue
    }
    
    // 其他：保留前3个字符
    if (part.length > 3) {
      result.push(part.slice(0, 3))
    } else {
      result.push(part)
    }
  }
  
  // 组合结果，用短横线连接
  const truncated = result.join('-')
  
  // 如果结果仍然太长（>12），进一步压缩
  if (truncated.length > 12) {
    // 移除中间的连接符
    return result.join('').slice(0, 12)
  }
  
  return truncated
}

/**
 * 通用缩写函数：根据节点列类型选择合适的策略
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
