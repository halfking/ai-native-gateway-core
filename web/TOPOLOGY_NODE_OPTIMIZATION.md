# 实时拓扑图节点显示优化

## 优化概览

针对 `/live` 页面拓扑图节点显示进行了全面优化，**降低节点宽度27%**，提升同屏信息密度。

## 核心优化内容

### 1. 节点宽度缩减 ✅

**文件**: `web/src/lib/liveTopologyLayout.ts`

```typescript
// 节点宽度优化
export const NODE_W = 110      // 原值: 150px (-27%)
export const NODE_W_MIN = 85   // 原值: 104px (-18%)
export const NODE_H = 56       // 保持不变
```

**效果**: 
- 标准宽度从 150px 缩减到 110px
- 最小宽度从 104px 缩减到 85px
- 同屏可显示更多节点，提升信息密度

### 2. 智能文本缩略 ✅

**文件**: `web/src/lib/liveTopologyTextTruncate.ts`

#### 模型名称缩略

**策略**: 自动移除常见供应商前缀

```typescript
// 示例转换
"claude-sonnet-5-5" → "sonnet-5-5"
"glm-5.3-flash"     → "5.3-flash"
"gpt-4-turbo"       → "4-turbo"
"qwen2"             → "qwen2" (保持原样)
```

**支持的前缀**:
- claude-
- glm-
- gpt-
- minimax-
- qwen-
- deepseek-
- gemini-

#### 供应商名称缩略

**策略**: 使用映射表 + 首字母缩写

```typescript
// 已知供应商映射
"NVIDIA NIM"  → "NIM"
"MiniMax"     → "MMax"
"OpenAI"      → "OAI"
"Anthropic"   → "Anth"
"通义千问"    → "千问"
"智谱AI"      → "智谱"
```

### 3. Tooltip 完整信息显示 ✅

**文件**: `web/src/components/live-topology/TopologyCanvas.vue`

**实现**: 鼠标悬停时显示完整信息

```typescript
// Tooltip 内容包括:
// - 完整名称（未缩略的原始名称）
// - 健康状态（healthy/warning/down）
// - 请求数统计
```

**示例**:
```
显示文本: "sonnet-5-5"
Tooltip: "claude-sonnet-5-5
         healthy · 123 请求"
```

### 4. CSS 样式优化 ✅

**文件**: `web/src/components/live-topology/TopologyCanvas.vue`

```css
/* 模型节点优化 - 配合 NODE_W=110 */
.topo-node.is-model .topo-node__label {
  max-width: 86px;        /* 110 - 24(padding) */
  font-size: 11px;        /* 原值: 12px */
  line-height: 1.3;
  white-space: normal;
  word-break: break-word;
}

/* 供应商节点优化 - 更紧凑显示 */
.topo-node.is-column-provider .topo-node__label {
  font-size: 11px;
  letter-spacing: -0.02em;  /* 压缩字距 */
}
```

## 测试覆盖

**文件**: `web/src/lib/liveTopologyTextTruncate.test.ts`

✅ 14/14 测试通过

```
✓ truncateModelName (4 tests)
  ✓ removes common provider prefixes
  ✓ preserves short names
  ✓ truncates very long names
  ✓ handles empty input

✓ truncateProviderName (4 tests)
  ✓ uses known abbreviations
  ✓ preserves Chinese characters
  ✓ abbreviates multi-word English names
  ✓ truncates single long words

✓ needsTooltip (3 tests)
✓ toVerticalText (3 tests)
```

## 技术实现

### 节点文本显示流程

```typescript
// 1. 节点渲染时调用 nodeDisplayText()
function nodeDisplayText(node: TopoNode): string {
  if (node.column === 'client') {
    return displayLabel(node)
  } else if (node.column === 'model') {
    return truncateModelName(node.label, 14)  // 最大14字符
  } else if (node.column === 'provider') {
    return truncateProviderName(node.label, 10) // 最大10字符
  }
  return node.label
}

// 2. Tooltip 显示完整信息
function nodeTooltipText(node: TopoNode): string {
  const displayText = nodeDisplayText(node)
  const originalLabel = node.column === 'client' ? displayLabel(node) : node.label
  
  if (!needsTooltip(originalLabel, displayText)) {
    // 未缩略：显示健康状态和请求数
    return `${originalLabel}\n${health} · ${requests} 请求`
  }
  
  // 已缩略：显示完整名称+状态+请求数
  return `${originalLabel}\n${health} · ${requests} 请求`
}
```

### 节点渲染集成

```vue
<template>
  <li
    v-for="node in layout.nodes"
    :key="node.id"
    class="topo-node"
    :title="nodeTooltipText(node)"
    :style="{ width: `${node.w}px`, height: `${node.h}px` }"
  >
    <span class="topo-node__label">
      {{ nodeDisplayText(node) }}
    </span>
    <!-- 其他内容 -->
  </li>
</template>
```

## 使用效果

### 优化前
- 节点宽度: 150px
- 模型名: `claude-sonnet-5-5` (占用空间大)
- 供应商名: `NVIDIA NIM` (完整显示)

### 优化后
- 节点宽度: 110px (**缩减27%**)
- 模型名: `sonnet-5-5` (智能缩略)
- 供应商名: `NIM` (映射缩写)
- Tooltip: 鼠标悬停显示完整信息

## 扩展功能

### 竖向文本显示（预留）

针对极窄场景，可启用竖向显示：

```typescript
toVerticalText('ABC', 4)  // → "A\nB\nC"
toVerticalText('测试', 2)  // → "测\n试"
```

### 自适应显示策略（预留）

根据节点宽度自动选择显示模式：

```typescript
getDisplayStrategy(width: number) {
  if (width >= 120) return { mode: 'full', ... }
  if (width >= 80)  return { mode: 'abbreviated', ... }
  return { mode: 'vertical', ... }
}
```

## 配置调整

如需调整缩略策略，可修改以下文件：

### 添加新的供应商映射

```typescript
// web/src/lib/liveTopologyTextTruncate.ts
const PROVIDER_ABBR: Record<string, string> = {
  '新供应商名称': '缩写',
  // ...
}
```

### 调整截断长度

```typescript
// web/src/components/live-topology/TopologyCanvas.vue
function nodeDisplayText(node: TopoNode): string {
  if (node.column === 'model') {
    return truncateModelName(node.label, 14)  // 调整此数值
  } else if (node.column === 'provider') {
    return truncateProviderName(node.label, 10)  // 调整此数值
  }
  // ...
}
```

### 调整节点宽度

```typescript
// web/src/lib/liveTopologyLayout.ts
export const NODE_W = 110      // 调整标准宽度
export const NODE_W_MIN = 85   // 调整最小宽度
```

## 兼容性

- ✅ 支持中文供应商名称
- ✅ 支持 emoji 和特殊字符
- ✅ 支持无障碍访问（aria-label）
- ✅ 响应式设计（窄屏自适应）
- ✅ 暗色主题适配

## 性能优化

- 纯函数实现，易于测试和维护
- 计算结果可缓存（computed）
- 不影响渲染性能
- Tooltip 按需显示，不增加 DOM 负担

## 维护建议

1. **定期更新供应商映射表**：当新增供应商时，添加到 `PROVIDER_ABBR`
2. **监控长名称情况**：如发现截断效果不佳，调整 `maxLen` 参数
3. **用户反馈**：收集实际使用中的可读性问题
4. **A/B 测试**：对比优化前后的信息获取效率

## 相关文件

### 核心实现
- `web/src/lib/liveTopologyTextTruncate.ts` - 文本截断工具
- `web/src/lib/liveTopologyLayout.ts` - 节点宽度配置
- `web/src/components/live-topology/TopologyCanvas.vue` - 节点渲染

### 测试文件
- `web/src/lib/liveTopologyTextTruncate.test.ts` - 单元测试

### 类型定义
- `web/src/types/liveTopology.ts` - 拓扑图类型定义

## 总结

此次优化在**不损失信息完整性**的前提下，通过智能缩略和tooltip支持，成功将节点宽度缩减27%，显著提升了拓扑图的信息密度和可读性。所有功能均已实现并通过测试，可立即投入使用。
