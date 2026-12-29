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

## 2026-12-28 /users 宽表横向溢出治理（211 验收遗留收口）

**现象（211 验收实测）**：1440 视口 + 默认左侧栏（内容区 1144px），235 用户数据下 `/users`
表格 min-content 达 1351px（用户名/邮箱超长 + 操作列 7 个按钮被挤成多行、行高膨胀）⇒
「变更角色」落在横向滚动区外。flow 28 就绪锚点已改用无条件渲染的 `user-stats-bar`
（`maestro/flows/28-default-sidebar-ia.yaml`），本治理修的是可用性本身。

**方案评估与取舍**（夹具＝真实 `style.css` + 真实组件 scoped 样式，headless Chrome，1144px 容器 / 13 列 / 7 按钮 / 211 形态超长行）

| 方案 | 结论 | 依据 |
|---|---|---|
| 列宽上限 + 省略号 | 采用：用户名/显示名 120px、邮箱/组织 110px，`text-overflow: ellipsis`；`title` 保留全文 | 用户名 323→165px、邮箱 341→110px；组织列从被挤成 37px 竖排变为 110px 单行省略 |
| 冻结操作列 | 采用：`.col-actions` `position: sticky; inset-inline-end: 0`（LTR 右 / RTL 左）；实色背景 `var(--bg)`（与 `.main-content` 同源，无接缝），悬停跟随全局 `tbody tr:hover` `var(--row-hover)` | 横向滚动时操作列右缘贴容器右缘（gap 0）；`dir=rtl` 容器 900 时贴左缘（gap 0） |
| 操作列定宽 | 采用：170px + `padding-inline: 6px`（内容 158px，容得下两枚 74px `.btn-sm`） | 基线操作列 62px，按钮被挤成 38px 宽竖排；现 170px 两列换行（7 按钮 4 行 / 6 按钮 3 行） |
| 低频动作收进 `ActionOverflowMenu` | 未实施（可作后续压缩项） | 会动 `user-full-profile-btn` 等既有门锚与测试；本轮不动 |
| 隐藏列 / 减列 | 不采用 | 丢信息，且需产品裁决 |

**结果**：夹具 `scrollWidth` 1352（211 真机实测 1351）→ **1144（零横向溢出）**；行高 379 → 129（7 按钮）/ 108（6 按钮）。
实现：`web/src/views/UsersView.vue`（`.col-user` / `.cell-clip` / `.col-actions`，无媒体查询、不新增断点）。

**判据**：新增 `web/src/views/UsersView.responsive.test.ts`（2 用例：运行时 DOM 结构 + CSSOM 声明 +
断点白名单）；9 处变异负控全捕获。相关读数：`UsersView.test.ts` + 新文件 19 passed、
`vue-tsc --noEmit` rc=0、`responsive-audit.mjs --strict` PASS、`ui-audit.mjs --strict` rc=0、
`html-table-semantics-audit.mjs --strict` rc=0、`hardcoded_cjk.baseline.test.ts` 3 passed。

**诚实边界**：以上宽度/行高读数来自**复现真实组件 CSS + `style.css` 的最坏夹具**（headless Chrome），
未在 211 真机复测（真机验收需另行部署/授权）；操作列冻结在紧凑屏（<1024）也生效（未加新断点）。

**总结（HTML）**：`docs/audit/2026-12/2026-12-28-默认左侧边栏审计与users宽表治理-总结.html`

## 2026-12-29 验收遗留收口：低权限真机回归 + /users 残余溢出修复 + 本地镜像构建分支

### 低权限权限过滤真机回归（211，build e66f580a）

- 工具扩展：`maestro/tools/mint-jwt-token.py` 新增 `--role/--user-id/--username/--tenant-id`（默认仍 `super_admin/41/admin/default`，与既有调用逐字兼容）；`maestro/tools/seed-session.mjs` 同步扩同名参数（默认 `llmgw_user_info` 逐字不变）。
- 新增探针 `maestro/tools/assert-default-ia-lowpriv.mjs`（`--role tenant_admin|user`）：校验 `/api/auth/me` 角色与租户，断言 1440 侧栏 + 1023 抽屉的链接/分组/图标；期望取自 `appNav.ts`/`appNav.next.ts`/`navHidden.ts`/`useAppNav.ts` 与 `useAppNav.test.ts`。
- 实测（211 库真实种子账号现签 JWT，`seed-session.mjs --mode expert` 注入）：

| 角色 | 账号（id / tenant） | 结果 | 可见链接数 | `/api/auth/me` |
|---|---|---|---|---|
| tenant_admin | e2e_ta_perm（53 / default） | PASS（29 条） | 26 | 200 |
| user | e2e_user_perm（54 / default） | PASS（29 条） | 22 | 200 |

- 边界：`org_admin` 无种子账号未覆盖（探针允许值仅 tenant_admin/user）；`/providers` 对 tenant_admin 可见（`isProviderConsoleView`）、user 不可见，均按源码口径断言。

### /users 宽表 1440 真机复测与残余 58px 溢出修复

- **真机复测（211 build e66f580a，235 用户，1440 视口 + 默认侧栏 248）**：`scroller=1144 scrollW=1202 table=1202` ⇒ `RESULT: FAIL（2/11）`。操作列冻结 / 角色按钮可见 / 行高 ≤160 均 PASS，但表格仍溢出 **58px** ⇒ 上节夹具「零溢出」在真机不成立，本节据实修订。列宽读数：用户名 164（BarCell `min-width:140` + td padding 24）、邮箱 110、租户 94、组织 110、角色 51、状态 51、近30天请求/Token/积分各 67、配额 117、最后登录 96（后两列被截断，操作列 170 为 CSS 定宽）。
- **修复**：`web/src/views/UsersView.vue` 新增 scoped 规则 `.table th:not(.col-actions), .table td:not(.col-actions){padding-inline:8px}`（13 列横向 padding 24→16；按真机 1202 实测列宽推导 10 个非定宽列各 −8px ⇒ 预计 1122 ≤ 1144；`.cell-clip` max-width:110 与 `.col-actions` 170/6px 为 border-box 定宽不受影响；无新媒体查询）。**1122 为推导值，待真机复测确认。**
- **夹具验证**（真实 `web/src/style.css` + 组件 scoped CSS，headless Chrome，1144 容器 / 13 列）：修前 `scrollW=1269`，注入新规则后 `scrollW=1189`（逐列 −8、共 −80，与推导同机理）。注意该夹具内容比真机更宽，修复后 1189 仍 > 1144（夹具口径残余 45px）——夹具只验证「每个非定宽列 −8px」的收缩量，不单独证明真机零溢出。
- **判据**：`web/src/views/UsersView.responsive.test.ts` 新增 CSSOM 断言（`padding-inline` 8px + `.col-actions` 仍 6px）；`UsersView.responsive.test.ts` + `UsersView.test.ts` 19 passed。
- **新增真机探针** `maestro/tools/assert-users-table-1440.mjs`（超管会话；测 scroller 横向溢出 / 操作列 sticky gap /「变更角色」按钮可视 / 行高 / 异常兜底；退出码走 `result.mjs` 0/1/2）。
- **诚实边界**：修复后的真机读数尚未取得 —— 211 当前构建（24de6d25）`/api/users?limit=5` 持续 503 `aggregate read timed out`（~5.15s，多次复测），页面显示「用户记录没能加载出来，请重试」；修复仅经 CSSOM 单测＋夹具收缩量验证（真机 1122 ≤ 1144 为推导值），待在 211 恢复后或新构建部署后复测。

### /users 宽表 1440 真机复测结论与列宽二次收窄（2026-12-29 晚）

- **真机复测（211 build 3578 / ce502991-dirty，235 用户，1440 视口＋侧栏 248）**：`maestro/tools/assert-users-table-1440.mjs` ⇒ `RESULT: PASS（11 条）`，读数 `scroller=1144 scrollW=1144 table=1144 actGap=0/0 firstRowH=157`；表格真实 min-content 实测 1122.4px（余量 ~21.6px）⇒ 上节 1122 推导值获真机确认。
- **二次收窄（提交 a6832f8f06，尚未部署）**：用户名 `.col-user .bar-cell` min-width 140→100px、`strong`/`.cell-sub` 上限 120→100px（BarCell 自带 min-width 会顶住列宽，须同步覆盖）；`.cell-clip` 110→100px；配额内联 `font-size:0.85rem` 改为 `.quota-cell` 12px；最后登录 `.mono-time` 12px。`title` 保留全文；`.col-actions` 170/6px 与 `padding-inline:8px` 不变。
- **真机等价验证（211 活页面，注入与 `web/dist/assets/UsersView-C3eFxTbC.css` 逐条等价的 scoped 规则，无 `!important`，使用页面自身 scope 属性）**：min-content 1122.4→1045.9px（余量 ~98px），`scrollWidth` 仍 1144 零溢出、sticky gap 0；computed：配额/最后登录 12px、bar-cell min-width 100px、strong/cell-sub/clip 100px。真机当前仍运行 build 3578，二次收窄待后续部署生效（本次未部署）。
