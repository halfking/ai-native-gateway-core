# 10 中心运维 vs 网关菜单所有权拆分（2026-12-07）

**状态**：已落地实现（2026-12-07）；本文件仍是权威口径。部署验证见 211。  
**范围**：`llm-gateway-go`（orca 工作树）+ `ai-native-maintain`。  
**关联**：`05-ia-menu-standards.md`、`06-target-ia-for-gateway.md`、`docs/ia-preview/`。

## 1. 原则

1. **ai-native-maintain = 中心节点能力**：发版流水线、收集边缘/部署节点信息、License/激活核验、中心侧故障与遥测策略。菜单只宣传这些。
2. **llm-gateway-go = 本机/控制面产品导航**：密钥、模型、用量、系统设置、本机自更新；以及需要挂在产品壳里、但 UI 仍可能代理到 maintain 的条目。
3. **「自动更新」菜单归属网关**（硬规则）：不得再出现在 maintain 导出的 `/maintain-api/menu/ops`，也不得出现在 maintain SPA 的运维中心导航里。能力本身保留。
4. **中心专属条目**继续用 `showOpsPlatform()` / `isCoreNode()`（`/maintain-api/healthz`）门控；边缘不可达时整组隐藏。
5. **新旧 IA 同源**：旧顶栏与新左侧栏都走 `useAppNav` / `appNav` + `appNav.next`，禁止只改一侧。
6. **捐赠**：默认继续 `navHidden`（`/maintain/ops/donations`、`/maintain/donate`），本轮不恢复。
7. **不发明入口**：maintain SPA 已有但未进 `/menu/ops` 的页，本轮不新建网关菜单项；若保留在中心控制台，应进 maintain 导出菜单或明确「仅 SPA 深链」。

## 2. 两个「更新」必须分清

| 路径 | 实际职责 | 菜单归属 |
|---|---|---|
| `/admin/self-update` | **本机**检索远端版本 → 提醒 → 安装/源码构建升级（网关 `autoupdate.AdminAPI`，`/api/admin/releases`） | 网关 · 系统设置（已有） |
| `/maintain/ops/autoupdate` | **中心灰度**：版本列表 + 灰度规则/阶段推进（maintain API）；发版动作已收敛到发版中心 | **网关菜单**（本轮迁入）；路由暂仍代理 maintain SPA |

文案建议（避免 i18n 撞车，见既有 `navLabelCollision`）：

- self-update：`自更新` / Self-update（本机）
- ops autoupdate：`升级灰度` / Upgrade rollout（中心策略；菜单挂在网关系统设置）

## 3. 统一所有权表

### 3.1 现网 运维中心 / menu/ops 已曝光项

| 条目（现网 zh） | 路径 | 页面实际做什么 | 菜单所有者 | 导航组 | 中心专属？ | 本轮动作 |
|---|---|---|---|---|---|---|
| 运维总览 | `/maintain/ops/overview` | 中心运维入口卡 + 实例/激活摘要 | **maintain** | 运维中心 `opsplatform` | 是 | 保留 |
| 中心运维 | `/maintain/ops/center` | 实例列表、心跳、指标（边缘上报） | **maintain** | opsplatform | 是 | 保留 |
| 发版中心 | `/maintain/ops/releases` | 选源→构建→测试→确认发版 | **maintain** | opsplatform | 是 | 保留；`appNav.next` 补上（现状缺） |
| 发布与下载 / 手工上传 | `/maintain/ops/downloads` | 历史制品手工上传与补档（发版动作已迁走） | **maintain** | opsplatform | 是 | 保留；统一 i18n 为「发布与下载」（menu.go 现仍写「手工上传」） |
| License 管理 | `/maintain/ops/licenses` | 签发/吊销、离线申请、激活记录 | **maintain** | opsplatform | 是 | 保留 |
| 故障管理 | `/maintain/ops/faults` | 中心故障单列表/筛选 | **maintain** | opsplatform | 是 | 保留 |
| **自动更新** | `/maintain/ops/autoupdate` | 灰度规则与升级策略监控 | **gateway** | **系统设置**（旧 IA `data-ops` / 新 IA `system`） | 页面依赖 maintain API → **展示仍建议 maintain 可达时可见** | 从 menu/ops、LOCAL_OPS、opsplatform、guide 副本移除；改挂网关系统组；路由暂不变 |
| 赞助与捐赠 | `/maintain/ops/donations` | 捐赠配置/订单 | maintain（隐藏） | — | — | 继续 hidden；可留在 API 供深链，不进导航 |
| VibeCoding | `/ops/vibecoding` | 网关本地开发工作区 | **gateway** | extensions / opsplatform 保留项 | 否（本机） | 继续网关挂载；mergeRemoteOps 续追加；不进 maintain menu/ops |

### 3.2 maintain SPA 有路由、但未进 `/menu/ops` 的项

| 条目 | 路径 | 实际做什么 | 菜单所有者 | 本轮 |
|---|---|---|---|---|
| 升级编排 | `/maintain/ops/upgrade-tasks` | 升级批次/任务 | maintain · 中心 | **纳入** `/menu/ops` + 网关 opsplatform 静态/合并（产品已在 embedded menu） |
| 遥测采样 | `/maintain/ops/telemetry-sampling` | 按实例配置遥测采样 | maintain · 中心 | **纳入** menu/ops（super） |
| 订阅（管理） | `/maintain/ops/subscriptions` | 订阅订单管理 | maintain · 中心经营 | **纳入** menu/ops；不进网关经营中心本轮（避免双入口膨胀）——仅中心运维壳 |
| 设置 | `/maintain/ops/settings` | maintain 系统配置热更新 | maintain · 中心 | **纳入** menu/ops（super） |
| 租户遥测范围 | `/maintain/tenant/telemetry` | 租户侧采集范围 | 已在网关 data-ops/system | 不变 |
| 客户更新激活等 | `/maintain/customer/*`、`/maintain/subscribe`… | 公开/租户流 | 非运维中心 | 不变 |

### 3.3 网关本机相关（对照）

| 条目 | 路径 | 所有者 | 组 |
|---|---|---|---|
| 自更新 | `/admin/self-update` | gateway | 系统设置 |
| 系统配置 | `/admin/system-config` | gateway | 系统设置 |
| （迁入）升级灰度 | `/maintain/ops/autoupdate`（暂） | gateway 菜单 | 系统设置 |

## 4. 信息架构落点

### 旧 IA（顶栏 `appNav.ts`）

- `opsplatform`：**仅**中心项（overview, center, releases, downloads, licenses, faults, upgrade-tasks, telemetry-sampling, subscriptions, settings）+ merge 后追加 VibeCoding。
- `data-ops` / 系统设置：现有项 + **升级灰度**（`/maintain/ops/autoupdate`），**去掉** opsPlatform 作为「运维中心组成员」语义；改用「maintain 可达才显示」或保留 soft gate，避免边缘死链。
- `guide`：**删除**自动更新副本（消除跨组重复 path，见 `navCounts` 既有断言）。

### 新 IA（`appNav.next.ts`）

- `opsplatform`：与上对齐（含 releases；**无** autoupdate）。
- `system`：现有 + autoupdate（升级灰度）。
- `help`：**删除** autoupdate 副本。
- `extensions`：VibeCoding。

### maintain

- `internal/httpapi/menu.go`：删除 autoupdate；按 §3.2 补齐中心项；downloads 的 Label 与 LabelKey 对齐「发布与下载」。
- maintain-web：运维总览卡片列表去掉「未就绪的自动更新」或改为链到说明「入口在网关系统设置」；SPA 若自绘运维 nav，与 menu/ops 一致。
- `gateway-menu.json` 嵌入：与网关 export 同步（构建链）。

## 5. 临时路由约定

- **短期**：升级灰度 UI 仍为 `/maintain/ops/autoupdate`（maintain SPA），网关 shell 外链/`externalMaintainRedirect` 保持。
- **中期（非本轮必做）**：迁到网关路由如 `/admin/upgrade-rollout`，API 仍可调 maintain；届时再删代理。
- 文档与测试必须写明：菜单所有权 ≠ 页面宿主仓库。

## 6. 实施清单（编码顺序）

1. 本文件入库（docs）。
2. maintain `menu.go` + 测试；运维总览卡片；必要时 SPA nav。
3. gateway：`edition.LOCAL_OPS_MENU`、`appNav.ts`、`appNav.next.ts`、`useAppNav` 融合逻辑、locales×8、碰撞/计数/hidden 测试更新。
4. 跑相关单测 + `vue-tsc`；提交推送两边 main。
5. `ai-native-maintain`：`bash scripts/deploy-211.sh deploy`。
6. `llm-gateway-go-orca`：`bash scripts/deploy-211.sh`（先 stop-secondary；卡住的非服务槽按既有纪律清理）。
7. 验证截图目录：`~/Downloads/kaixuan/llm-gateway-ia-preview/verify-screenshots/211-menu-split/`。

## 7. 验收标准

- 旧/新 IA：系统设置可见「升级灰度/自动更新」；运维中心**无**该条目。
- maintain `/menu/ops` 与 maintain SPA 运维导航无 autoupdate。
- 中心 211：运维中心仅中心职能；打开升级灰度页仍可用。
- 捐赠仍隐藏；VibeCoding 仍在；IA 开关持久化仍在；version/build_seq 新于本轮部署前。

## 8. 风险

- self-update 与升级灰度文案再撞车 → 本轮强制区分 labelKey 译文。
- 边缘误显示升级灰度 → 必须 maintain 可达门控。
- menu.go 与 embedded `gateway-menu.json` 漂移 → 部署前 export/同步。
- 蓝绿候选槽占用（历史事故）→ 部署脚本安全检查不跳过。
