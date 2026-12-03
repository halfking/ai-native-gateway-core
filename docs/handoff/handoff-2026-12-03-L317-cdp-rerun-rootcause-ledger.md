# handoff-2026-12-03-L317：重构建 dist 复跑 CDP 12 路——预期被推翻、根因订正与台账收口

> 本文件只写**实测事实**；「事实」与「归因/推断」分开写。台账 SSOT 见 `AGENTS.md` L317 块。
> 本轮起点 `546eb5b6de`（上一轮 L313 终态），期间远端两轮前进（+5、+10 提交），FF 至 `744e3c83fe` 零冲突。**取号让号链（四次）**：初取 L314／第 185 轮（当时四查全 0）⇒ 推前 fetch 见并发车道连推 11 笔占走 L314（第 185 轮，7dac77db22）＋ L315＋ L316（第 187 轮，1e6cf05c1d）⇒ 让号改取 L317／第 188 轮（对 f2cfeaf9d5 四查全 0）⇒ **落笔前再 fetch 见 6f91b1f53d 又把 L315（第 188 轮）迟到落主档 ⇒ 第 188 轮被占 ⇒ 再让 ⇒ 终取 L317／第 189 轮**（对 6f91b1f53d 树四查：主档严格段头 `L317（`＝0 ＋ 归档档段头 0 ＋ manifest 0 ＋ 提交信息 0；`第 189 轮` 全口径 0；AGENTS.md 里 L317 的既有命中是审计报告的**行号坐标**与 L313 handoff 文件名，非段头不撞号）⇒ **台账笔提交后 merge origin/main 见 0132b24965（L318 块，对方 00:14:41 先达）占第 189 轮并归档 L296 到 §23932（与我方 L271 归档位置冲突）⇒ 第四次让号 ⇒ 最终取 L317／第 190 轮**（全文"第 189 轮"已改"第 190 轮"、L271 顺延 §23950、四方冲突按时序+双侧保全解决）。
> 本轮性质：L313 handoff §五待办 1（可选项）的执行轮——**结论与 L313 的预期相反**，本文件逐环实证。

---

## 一、执行摘要（事实层）

L313 预期：「重构建 web/dist 后，`/` 与 404 探针两路恢复绿」（其 §3.2 归因链 4）。

本轮实测：**预期不成立**。重构建 dist（`npm ci` 补装 `vue-echarts` 后 `npm run build` 成功，55.51s，新 bundle `index-D5KQCwwD.js`/`index-DO_0-YWi.js`）→ 起 lite 网关（pid 115212，`/healthz` 200 `2.6.4/7154193d/3209`、`/readyz` 200 `mode:"lite"`、`/maintain-api/distribution/versions` 200）→ CDP 直驱复跑 flow 01 全 12 路原断言 → **仍 10/12**，`/` 与 `/no-such-route-404-probe` 仍落地 `/maintain/home` 的 Go 503 兜底页。报告：`maestro/reports/20261203-lite8784-hostfix/01-public-guest-cdp-drive.json`（旧 10/12 报告已留证为同目录 `01-public-guest-cdp-drive.stale-dist-baseline.json`）；受踪副本 `docs/audit/evidence/2026-12-03-l317-cdp-drive-rerun-after-rebuild.json`。

## 二、L313 归因链第 2 环订正（事实逐环）

L313 写的：「当前 `web/src` 源码（router.ts 及全部 .ts）`maintain/home` 零命中——该逻辑已在后续重构中移除」。本轮逐环实测：

1. **事实**：`router.ts` 与全部 `.ts` 确实零字面命中 `maintain/home`；但该 grep 面漏了 `.vue`。全 `src/` 重扫：`HomeView.vue:30`、`App.vue:265`（logout 分支）、`AppTopbar.vue:182`（品牌链接 `<a href="/maintain/home">`）、`MaintainUnavailableView.vue:6`（注释）、`HomeView.vue:19`（注释）**共 5 处命中，全部在现役源码里**。
2. **事实**：`HomeView.vue:26-36` onMounted：访客且非 `?login=1` ⇒ `probeMaintainAvailable()`；available ⇒ `window.location.replace('/maintain/home')`；否则留登录页。`App.vue:254-270` logout 同构。
3. **事实**：`edition.ts:12` `MAINTAIN_API_BASE = '/maintain-api'`；`:185` 探针 `fetch('/maintain-api/healthz')` 判 `res.ok && content-type 含 json`。本轮实测该探针经网关反代（Host 修复后）返回 **200 + maintain JSON** ⇒ `available=true`。
4. **事实**：网关侧无 maintain SPA 挂载（`MAINTAIN_WEB_DIST` 未设）⇒ `/maintain/home` 落 Go 503 兜底页。
5. **正控**：生产上游直连 `https://llmgo.kxpms.cn/maintain/home` ⇒ **200** `text/html`（标题可读，为 maintain SPA 真页）⇒ 生产拓扑里该跳转有真实落点。
6. **404 探针链**：`router.ts:501` catch-all `{ path: '/:pathMatch(.*)*', redirect: '/' }` ⇒ `/no-such-route-404-probe` 进 HomeView 同分支 ⇒ 同一现象。

**订正后根因（归因，证据如上）**：跳转逻辑是**现役设计**（访客整页让位给 maintain 门户），不是陈旧 dist 残留；两个红 = 「Host 修复让探针 200 × lite 形态不挂 maintain SPA」的**拓扑合成**——生产同构部署（网关+maintain SPA 同域）不出现。构建新旧只影响现象是否存在，不改变设计事实。

## 三、修复候选（登记，不代 owner 裁决）

- **A（前端）**：`HomeView`/`App.vue` 跳转前确认落点真实性（如 HEAD `/maintain/home` 非网关兜底页才跳），或 maintain 不可部署时按 `deploy_env`/构建变量禁用跳转。
- **B（网关）**：lite/无 `MAINTAIN_WEB_DIST` 形态对访客返回带说明的登录页而非 503 兜底（`maintain_proxy.go:204` 兜底语义按形态分化）。
- **C（flow 口径）**：flow 01 的 `/` 与 404 探针断言按「网关单部署形态」豁免 maintain 分支（测试口径对齐拓扑），并在 flow 头注记拓扑前提。
- owner 拍板项；本轮零代码改动（改动面＝台账族＋证据＋本档）。

## 四、本轮伴生工作（事实层）

1. **`web/dist` 重建前置**：`npm run build` 首跑在 vue-tsc 失败（`SalesWorkbenchView.vue:32` TS2307 找不到 `vue-echarts`）；`package.json`/`package-lock.json` 已登记 `vue-echarts@^8.3.2`，本机 `node_modules` 未同步（并行提交更新了依赖清单）⇒ `npm ci`（+234 包）后 build 成功。全部构建门（element/ui/html-table audit + vue-tsc + vite）绿。
2. **Edge CDP**：本机 Edge 158（x86 路径）；首轮 headless 启动探活失败（进程秒退，无 stderr 留证），第二轮直接成功（`ws://127.0.0.1:9222`，`--headless=new` + 独立 profile）。首轮失败未复现，未深究。
3. **maintain 族回归**：FF 后新树 `go test ./cmd/gateway -run 'TestMaintain|TestParseMaintain' -count=1` ⇒ ok（0.158s，不带 -race；第三棵树复验）。

## 五、台账收口（事实层）

1. **体积**：落块前主档 522,921B（上限 524,288B，余 1,367B）装不下新块 ⇒ 按仓例归档**最旧可搬块**。
2. **归档对象＝L271 物理块**（2026-12-02 轮，段头主档第 264 行，44 行正文，sha256 `442cf2244b6a1cdb6d2841b853f78264c38df61cc021a0ba0bd16535c1dde9d7`）。注意：该块内含**旧形态段头** L270/L269/L267/L264（`> ★★★★ **L269（`，无第三颗 ★）——现有归档门的结构正则不认旧形态，故它们从未按独立块参与门判定；本轮随 L271 物理块**整体搬移**（44 行逐字、sha256 对拍一致），归档档 §行以合并后终态实测为准，批次段头 `# 追加：**2026-12-03 L317 轮归档：给本块留体积余量**`。
3. **归档工具 Windows 缺口（事实）**：`scripts/tools/archive_block.py` 顶部 `import fcntl`（Unix-only）⇒ Windows 本机 ModuleNotFoundError 不可跑。本轮按工具头注口径（块边界＝下一个段头/批次段头/指针行前一行，含块内空行、末尾空行不计）**手工等价归档**，sha256 搬运前后逐字对拍，manifest 行 `verified=manual`、note 写明等价口径。修该工具的 Windows 适配＝后续可裁决项。
4. **归档读数**：主档 522,921B → **433,385B**（余量 90,903B）。落 L317 块后实测回填见台账。
5. **四道归档门复跑**：`TestAgentsMdArchiveBlockMatchesManifest`／`TestAgentsMdArchivePointerMatchesArchive`／`TestAgentsMdArchiveNoResidualInMain`／`TestAgentsMdHasNoVerbatimArchiveDuplicate` ⇒ **全绿**（手工归档后首跑红 2 条＝指针行与 manifest 的 §行差 1，当场订正 23891→23892 后复跑绿——门先红后绿的对照过程留本档为证）。
6. **wrapAdmin 锚漂移订正**：L313 后上游 FF 移动 `cmd/gateway/main.go` 行号（`var wrapAdmin` 8850→8860，本轮 FF 带入）⇒ 主档两处 `main.go:8850#wrapAdmin` 订正为 `:8860#` ⇒ 行号锚门该 2 条违例归零，主档违例仅剩 Windows 专属 1 条既有红（`funnel_cache.go:21-24`，L313 已定性，本轮不修门）。

## 六、ursmcheck 基线 vs 本轮终态（对照表）

| 测试 | 基线（改动前同树） | 本轮终态 | 差异 |
|---|---|---|---|
| TestAgentsMdArchiveBlockMatchesManifest | ok | ok | — |
| TestAgentsMdArchivePointerMatchesArchive | ok | ok | — |
| TestAgentsMdArchiveNoResidualInMain | ok | ok | — |
| TestAgentsMdHasNoVerbatimArchiveDuplicate | ok | ok | — |
| TestAgentsMdSizeRatchet | ok | ok（落块后回填读数见台账） | — |
| TestAgentsMdLineRefsAreCompositeAnchored | 红 3（2×wrapAdmin + 1×funnel_cache Windows） | 红 1（funnel_cache Windows 既有） | **减 2** |
| TestDocsSnapshotLedgerMatchesReality | 红（~10 份未登记既有债，含 L313/L308 handoff） | 红（同名单 + 本档 1 份新登记后回收） | 不新增；**本档登记入册**（C3 覆盖率口径） |
| TestDocsSnapshotOutOfRepoSymlinkDetection | 红 1（Windows symlink 既有） | 红 1 | — |
| archive_declare 族 5 测试 | 红 5（Windows exit 9009 既有） | 红 5 | — |

## 七、下一轮入口

1. **修复候选 A/B/C 拍板**（§三）——owner 项。
2. L271 物理块内旧形态段头（L270/L269/L267/L264）从未被独立门判定；如需让它们也进结构门，需统一块头形态或扩正则＝owner 项（本轮只整体搬移，不改一字）。
3. `archive_block.py` Windows 适配（去 fcntl 或 portable fallback）＋ archive_declare 族 5 测试的 Windows 适配——既有缺口，未动。
4. docs snapshot 既有债 ~10 份未登记（含 L313/L308 handoff）——补登记属低风险收尾，本轮只按 C3 登记了本档，其余留给 owner/后续轮。
5. Maestro runner Windows 失败点深挖（L313 §3.1 遗留，未动）。

## 八、运行实例与临时资产

- lite 网关：pid 115212（本轮验证用）；Edge CDP headless（9222）。**本轮收尾时停止**（见台账）。
- 临时探测脚本（`_probe_*.py`、`_archive_l271.py`，lite 根下）本轮删除。
- `maestro/reports/` 运行产物与 `edge-stderr*.log` 按 L313 口径留原地不入仓。
