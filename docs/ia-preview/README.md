# IA 预览壳（本工作树）

> 分支：`main` · 2026-12-26 起 **新 IA（左侧边栏）为默认入口**（无需 `?ia=next`）。  
> 旧版 IA 仍通过 `?ia=current`、显式本地偏好或顶栏「返回旧版」可达。

## 这是什么

默认使用「目标信息架构」导航（2026-12-26 切换），同时保留旧版回退入口：

- 默认（`next`）：使用真源 `appNav.next.ts`，按 [product-ia/06](../../../docs/product-ia/06-target-ia-for-gateway.md) 重分组；**path 不变**；桌面端（>=1024）显示左侧边栏。
- 旧版（`current`）：显式 `?ia=current` 或本地偏好 `current` 时读取 `appNav.ts` 的 `NAV_GROUPS`（71 条目 / 8 组口径不变），顶栏水平导航。

## 如何开关

| 方式 | 操作 |
|---|---|
| URL | 默认即 `next`（无需参数）；`?ia=current` 回退旧版，`?ia=next` 显式指定新版。URL **优先于**本地存储（与主题 `?theme=` 同构）。 |
| 顶栏按钮 | 「试用新控制台」/「返回旧版」（八语种键 `nav.iaPreview.*`）。 |
| 持久化 | `localStorage.llmgw_ia_preview` = `next` \| `current`。 |
| DOM 标记 | `<html data-ia="next|current">`（幂等写入，供后续可选样式作用域）。 |

## 本包已落地（主话题）

- `web/src/composables/useIaPreview.ts` + 测试
- `web/src/config/appNav.next.ts` + 测试（path 多重集与默认一致）
- `useAppNav` / `simpleNav` 按预览标志选择真源；简易模式仍派生、一条不丢
- `IaPreviewSwitch.vue` 挂入 `AppTopbar`（不遮挡版本号 / WorkMode / 语言主题等）
- 八语种 `nav.ts`：新组名 + 开关文案

## 验收脚本

- `maestro/run-default-sidebar-245.sh`：245 真机（`https://llmgo.kxpms.cn`）三层验收——Maestro flow 28/28b + CDP 探针 `maestro/tools/assert-default-ia.mjs`；预置会话走 245 环境文件现签（`mint-jwt-envfile.py`）。
- `maestro/run-default-sidebar-211.sh`：211 真机（`https://llm.itestu.cn`）薄包装，复用同一三层判定；211 环境文件无 JWT 密钥键，改走容器 env 现签（`mint-jwt-token.py`，密钥不出 211）。
- 探针断言覆盖：默认入口（无 `?ia`）+ 12 个 next 分组 + 旧 IA 独有分组缺席 + 超管/运维核心管理链接 + 隐藏/租户专属路径过滤 + 图标非空（Pack C 空 icon 回退）+ 顶栏往返/显式回退/偏好保留 + 1024/1023 断点 + 1023 抽屉 next 导航与权限过滤。

## 相关文档

- [00-orca-how-to.md](00-orca-how-to.md) — 2026-12-06 历史并行操作记录（含当前口径说明）
- [pack-A-locales.md](pack-A-locales.md) · [pack-B-tokens-next-only.md](pack-B-tokens-next-only.md) · [pack-C-emoji-next-only.md](pack-C-emoji-next-only.md)
- 父仓规范（只读参考）：[product-ia/06](../../../docs/product-ia/06-target-ia-for-gateway.md)（06/08/09）
- [10-local-docker-211.md](10-local-docker-211.md) — 本地 Docker 预览，库和 Redis 指向 211

## 2026-12-06 收口说明

- 供应商对账 `/admin/reconciliation` 挂在 next IA 的 **用量与账单**（`usage-billing`），不再放经营中心。
- 浏览器偏好键：`localStorage.llmgw_ia_preview` = `next` | `current`；`?ia=` 优先并回写；无存储时默认 **next**（新左侧边栏），显式 `current` 保留旧顶栏回退。
- 壳层：默认 / 存储为 next 时左侧分组导航（桌面 >=1024；<1024 由顶栏汉堡 + 抽屉接管）；顶栏只保留状态/版本/主题语言/工作模式/新旧开关。

## Maintain 运维中心融合（2026-12-07）

- 真源菜单：`ai-native-maintain` `GET /maintain-api/menu/ops`（组 id=`opsplatform`）。
- 中心门控：`showOpsPlatform()` / `isCoreNode()` = same-origin `/maintain-api/healthz` 可达（或 `VITE_SHOW_OPS_PLATFORM`）。边缘节点不展示。
- Gateway 通过 `mergeRemoteOps` 替换本地 `opsplatform`；保留本地 `/ops/vibecoding`；隐藏 `/maintain/ops/donations`（既有 navHidden）。
- 新 IA：左侧「运维中心」分组；旧 IA：顶栏同组。需部署含 maintain 的中心机（如 211）才可见完整远端超集。
