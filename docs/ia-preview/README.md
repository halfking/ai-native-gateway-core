# IA 预览壳（本工作树）

> 分支：`wt/ia-preview-20261206` · 基线：`0d120e85e`（切换时的 origin/main）  
> **尚未 git commit / push。** 默认菜单仍是旧版。

## 这是什么

在**不替换默认 IA** 的前提下，增加可开关的「目标信息架构」导航预览：

- 默认（`current`）：继续使用 `appNav.ts` 的 `NAV_GROUPS`（71 条目 / 8 组口径不变）。
- 预览（`next`）：使用并列真源 `appNav.next.ts`，按 [product-ia/06](../../../docs/product-ia/06-target-ia-for-gateway.md) 重分组；**path 不变**。

## 如何开关

| 方式 | 操作 |
|---|---|
| URL | 地址栏加 `?ia=next` 开启；`?ia=current` 关闭。URL **优先于**本地存储（与主题 `?theme=` 同构）。 |
| 顶栏按钮 | 「试用新控制台」/「返回旧版」（八语种键 `nav.iaPreview.*`）。 |
| 持久化 | `localStorage.llmgw_ia_preview` = `next` \| `current`。 |
| DOM 标记 | `<html data-ia="next|current">`（幂等写入，供后续可选样式作用域）。 |

## 本包已落地（主话题）

- `web/src/composables/useIaPreview.ts` + 测试
- `web/src/config/appNav.next.ts` + 测试（path 多重集与默认一致）
- `useAppNav` / `simpleNav` 按预览标志选择真源；简易模式仍派生、一条不丢
- `IaPreviewSwitch.vue` 挂入 `AppTopbar`（不遮挡版本号 / WorkMode / 语言主题等）
- 八语种 `nav.ts`：新组名 + 开关文案

## 相关文档

- [00-orca-how-to.md](00-orca-how-to.md) — 如何在 Orca 里继续并行
- [pack-A-locales.md](pack-A-locales.md) · [pack-B-tokens-next-only.md](pack-B-tokens-next-only.md) · [pack-C-emoji-next-only.md](pack-C-emoji-next-only.md)
- 父仓规范（只读参考）：`/Users/xutaohuang/workspace/ai-native-tools/llm-gateway/docs/product-ia/`（06/08/09）
- [10-local-docker-211.md](10-local-docker-211.md) — 本地 Docker 预览，库和 Redis 指向 211

## 2026-12-06 收口说明

- 供应商对账 `/admin/reconciliation` 挂在 next IA 的 **用量与账单**（`usage-billing`），不再放经营中心。
- 浏览器偏好键：`localStorage.llmgw_ia_preview` = `next` | `current`；`?ia=` 优先并回写；无存储时默认 **current**（旧顶栏）。
- 壳层：`?ia=next` / 存储为 next 时左侧分组导航；顶栏只保留状态/版本/主题语言/工作模式/新旧开关。

## Maintain 运维中心融合（2026-12-07）

- 真源菜单：`ai-native-maintain` `GET /maintain-api/menu/ops`（组 id=`opsplatform`）。
- 中心门控：`showOpsPlatform()` / `isCoreNode()` = same-origin `/maintain-api/healthz` 可达（或 `VITE_SHOW_OPS_PLATFORM`）。边缘节点不展示。
- Gateway 通过 `mergeRemoteOps` 替换本地 `opsplatform`；保留本地 `/ops/vibecoding`；隐藏 `/maintain/ops/donations`（既有 navHidden）。
- 新 IA：左侧「运维中心」分组；旧 IA：顶栏同组。需部署含 maintain 的中心机（如 211）才可见完整远端超集。
