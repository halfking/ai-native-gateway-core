# Pack C — 仅 next 导航去掉 emoji 主图标（可选）

## 目标

按 craft-floor / 09 方案，减少「玩具感」emoji；**只改预览树**，默认 `NAV_GROUPS` 的 icon 字段不动。

## 允许文件

- `web/src/config/appNav.next.ts`（复制条目后覆盖 `icon` 为中性符号或空，并保证渲染不破）
- 若顶栏/侧栏对空 icon 有假设：相关壳层最小补丁 + 测试
- `web/src/config/appNav.next.test.ts`

## 禁止文件

- `web/src/config/appNav.ts`（默认树）
- 八语种大规模文案改写（归 Pack A）
- 默认 `navCounts` / `menu-config.json`

## 必须保持绿色

```bash
cd web && ./node_modules/.bin/vitest run \
  src/config/appNav.next.test.ts \
  src/config/navCounts.test.ts \
  src/config/simpleNav.test.ts \
  src/config/navLabelCollision.test.ts
```

确认：`?ia=current` 时旧菜单 emoji 与改前一致；默认（next，无需 `?ia=next`）时无回归、path 仍全覆盖。

## 模型建议

便宜模型可做批量替换；**是否用 SVG 体系**需人工定夺，避免引入大图标集。

## 回滚

还原 `appNav.next.ts`（及本包壳层补丁）。

## 依赖

建议在 Pack A 文案稳定后进行；不要与 Pack A 同时改同一 `nav.ts`。
