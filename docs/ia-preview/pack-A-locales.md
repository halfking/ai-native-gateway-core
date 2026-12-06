# Pack A — 八语种新组名 / 开关文案打磨

## 状态

主话题已写入各组 `nav.group.*` 与 `nav.iaPreview.*` 初稿。本包是**审校与收紧**，不是从零翻译。

## 允许文件

- `web/src/locales/*/nav.ts`（八语种）
- 若需补充壳层说明：`web/src/locales/*/simpleMode.ts`（可选）
- 本包文档自身

## 禁止文件

- `web/src/config/appNav.ts`、`navCounts.lock.json`、`menu-config.json`
- `web/src/config/appNav.next.ts`（除非发现缺 key 的 labelKey，先开议题）
- `web/src/style.css` / `theme.ts` / 业务 views
- 数据面 / 计费 / migration / deploy

## 必须保持绿色

```bash
cd web && ./node_modules/.bin/vitest run \
  src/i18n/localeKeyParity.test.ts \
  src/config/navLabelCollision.test.ts \
  src/composables/useIaPreview.test.ts
```

## 模型建议

便宜模型即可（机械替换/对齐）。**阿语母语润色**与「是否已产品化」结论须人工评审，模型不得宣称阿语已完整本地化。

## 回滚

只还原 `locales/*/nav.ts`（及你改过的 simpleMode）。
