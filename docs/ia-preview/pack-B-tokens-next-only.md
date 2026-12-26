# Pack B — 仅预览态视觉微调整（`data-ia=next`）

## 目标

在 **不改默认主题** 的前提下，用 `html[data-ia='next']` 作用域做极克制的壳层微差（间距/字阶/预览徽标），对齐 [product-ia/09](../../../docs/product-ia/09-visual-craft-plan.md) 的 V1-A 精神。

## 允许文件

- `web/src/style.css` 中 **仅**新增 `html[data-ia='next'] …` 块（或等价 scoped）
- `web/src/components/shell/IaPreviewSwitch.vue` 样式微调
- 可选：`web/src/components/shell/AppTopbar.vue` 的预览态 class 绑定（不得挪走 version / WorkMode）

## 禁止文件

- 修改 `:root` / `html[data-theme]` 默认令牌值（影响旧版用户）
- `appNav.ts` / `appNav.next.ts` / 业务 SFC 大面积改样式
- 引入新字体 CDN、第三套皮肤、大渐变/玻璃拟态

## 必须保持绿色

```bash
cd web && ./node_modules/.bin/vitest run \
  src/theme.dark-skin.test.ts \
  src/theme.logoAssets.test.ts \
  src/color-audit-scan.test.ts \
  src/style.token-resolution.test.ts \
  src/composables/useIaPreview.test.ts \
  src/components/shell/AppTopbar.responsive.test.ts
```

手工：默认（新 IA）与 `?ia=current`（旧 IA）各看 light/dark；RTL（`ar`）下版本号仍可见。

## 模型建议

可用便宜模型生成 CSS 草案；**合入前人工看亮暗对比度**。涉及 color-audit 的 hex 变更须本地跑门。

## 回滚

删除 `data-ia='next'` 样式块并还原 IaPreviewSwitch/AppTopbar 样式即可；默认皮肤不受影响。
