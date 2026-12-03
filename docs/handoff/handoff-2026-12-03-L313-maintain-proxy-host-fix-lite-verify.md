# maintain_proxy Host 修复轮：lite 部署三段验证、测试与浏览器验证收尾（2026-12-03）

> 本文件只写**实测事实**；「事实」与「归因」分开写，未独立验证的因果一律标注为待验。
> 台账（`AGENTS.md` **L313** 块）是本轮 SSOT；本文件是下一轮会话的入口摘要。
> 本轮基线：本地 `main` 原在 `7154193d4e`，merge `origin/main`（82 提交）后为 `f0f36dc861`（FF，零冲突；本轮两个脏文件不在冲突面）。

---

## 一、被修复的缺陷（事实层）

`cmd/gateway/maintain_proxy.go` 的 director 只用 `httputil.NewSingleHostReverseProxy` 的默认行为：

- 事实（Go 标准库源码）：`NewSingleHostReverseProxy` 的 director 只改 `req.URL.Host`，不改 `req.Host`（HTTP/1.1 实际路由用的 Host 头）。
- 实测（2026-12-03，网关 ：8784 反代 `MAINTAIN_SERVICE_URL=https://llmgo.kxpms.cn`）：`GET /maintain-api/distribution/versions?channel=stable` → **302** `Location: https://llmgo.kxpms.cn/download`（上游 nginx 按 Host 匹配不到 vhost 甩默认站）。
- 修法（+1 行，`maintain_proxy.go:73`）：director 内补 `r.Host = target.Host`。补后同路径 → **200** `{"channel":"stable","count":0,...}`，与直连 `https://llmgo.kxpms.cn/maintain-api/distribution/versions` 的响应一致。

## 二、测试证据（事实层）

新增 `cmd/gateway/maintain_proxy_test.go` 尾部 +95 行、两个测试（不带 `-race` 也可跑）：

| 测试 | 性质 | 断言 |
|---|---|---|
| `TestMaintainProxySendsTargetHostHeader` | 正控 | httptest 上游收到的 `r.Host` 必须等于 target.Host（而非客户端源 Host） |
| `TestMaintainProxyHostTestDiscriminatesOnHostHeader` | 负控 | 裸 `NewSingleHostReverseProxy`（无修复）送源 Host ⇒ 测试必须转红 |

实测读数（merge 前旧树 `7154193d4e` + 本轮改动）：

- `go test ./cmd/gateway -run 'TestMaintain|TestParseMaintain' -count=1` → **ok**。
- 负控有效性（变异对照）：手工摘除 `r.Host = target.Host` 一行 → 正控 **FAIL**（错误信息逐字显示 `Host = "127.0.0.1:8784"`）→ 回填后复跑 ok。回填后 `grep -n "r.Host = target.Host"` 回读确认在位（本轮一次回填 edit 曾误删该行，靠复跑+回读当场抓住重新回填）。
- **merge 后新树 `f0f36dc861` + 本轮改动**：同族命令复跑 → **ok（0.210s，不带 -race）**。
- **带 `-race` 的全包对照**（cmd/gateway 全包，CGO+w64devkit gcc，两树各一遍）：
  - 旧树+改动（-skip symlink 测试）：6 个失败（详见下表）。
  - HEAD 基线 worktree（`7154193d4e` 裸树、**不含本轮任何改动**）全量：**同样的 6 个失败、逐条同名单**。
  - ⇒ 对照结论（事实）：这 6 个失败与本轮改动无关（改动前就在）；定性为 Windows 环境既有失败，具体：`TestInitAttachmentStorage_DefaultIsFilesystem`（POSIX 路径断言 `want /tmp/foo`）、`TestCleanupWithExactCutoffTime`、`TestPluginControllerProductionReadiness` 3 子测（子进程 exec `\tmp\...` POSIX 路径）、`TestScanPluginsPrefersCurrentSymlink`、`TestScanPluginsCurrentShadowsFlat`、`TestInitStorageModeFullHotZoneRootNotDir`（Windows 建符号链接需特权 `A required privilege is not held by the client`）。
  - -race 读数注明：两轮均带 `-race`；maintain 族测试在 -race 全包两轮中**均无失败**。

## 三、浏览器验证（Maestro）——两段：runner 失败 + CDP 等价跑

### 3.1 Maestro 2.11.0 runner（事实：两轮都死在同一基础设施点）

- 环境：Windows 本机；`maestro.bat` 2.11.0（`C:\Users\86133\.maestro\bin`）；JAVA_HOME=Temurin 21；Selenium 自动管理的 chromedriver 156.0.8078.80 + Chrome 156.0.8078.47。
- 第 1 轮（带 `--driver-host-port 9222`）：报 `Requested driver host port 9222 is not available`（当时 9222 空闲）⇒ 实测语义：**该 flag 是 Maestro 自己 driver 服务的绑定端口**（占用即报错），不是「连接现成 CDP」的选项（`maestro/README.md` §8.2 第 3 条与 web 边界表第 7 行对它的描述相互矛盾，以实测为准：web flow **不传**它）。
- 第 2 轮（不传该 flag）：Maestro 经 Selenium 自起 Chrome，flow 在第 3 步 `launchApp` 失败：`[ERROR] Orchestra.executeCommands: CommandFailed: 'CdpClient.openUrl(...)'`，随后会话心跳卡死（Windows 文件锁 `IOException`）⇒ 复跑一次同样失败。
- 同期对照探针（事实）：**同一个被管理的 Chrome**，用裸 CDP `PUT /json/new?http://127.0.0.1:8784/` 打开 → 标签页正常打开、加载到 `http://127.0.0.1:8784/maintain/home`、标题「运维平台不可用」。
- 归因（待验）：Maestro 2.11.0 web 驱动（`CdpWebDriver.openUrl`）在本机 Windows+Chrome156 组合下的基础设施级失败，**非被测修复的问题**。未继续深挖 runner 内部，属本轮诚实边界。
- 实测结论（事实）：`run-local.sh` 与 README §8 的跑法在 macOS 语境写成；Windows 本机要用 Maestro runner 还需解决上点（待验、未解决）。

### 3.2 CDP 直驱等价跑（事实：10/12 绿，2 红根因已查清）

按仓库自己的工具口径（`maestro/tools/cdp-client.mjs` 头注：CDP 是「Maestro web 驱动之外」的既定路径），以 Edge 158 CDP（`127.0.0.1:9222`，`--headless=new`）逐路由重放 **flow 01 的原 12 条路由与原断言串**，判据 = 页面 `innerText` 命中断言正则、20s 上限。驱动脚本留证：`llm-gateway-go-lite\.maestro-cdp-drive.mjs`（仓外）；报告：`maestro/reports/20261203-lite8784-hostfix/01-public-guest-cdp-drive.json`。

| 路由 | 结果 | 落地 |
|---|---|---|
| /forbidden、/bootstrap、/customer/update-activate、/customer/site、/customer/activate、/customer/license、/customer/agreement、/customer/offline-activation、/maintain、/maintain/ops/anything | **10 × PASS**（588–784ms） | 各自预期落地（/customer/site|activate|license|agreement 按 router 设计重定向到 update-activate 同页） |
| `/` | FAIL | 落地 `/maintain/home`，页面文本「运维平台暂时不可用 请稍后重试或联系支持。」（即 maintain_proxy.go:208 的 503 兜底页） |
| `/no-such-route-404-probe` | FAIL | 同上 |

两个 FAIL 的归因链（事实逐环，合成现象而非回归）：

1. 事实：本机 `web/dist` 是 **2026-11-15** 的旧构建（`index-DNYZwFFg.js`），早于 11-22/23 的 router 重构；旧 bundle 里存在「访客 + maintain 可用 ⇒ `window.location.replace("/maintain/home")`」分支（bundle 逐字可见）。
2. 事实：当前 `web/src` 源码（router.ts 及全部 .ts）`maintain/home` **零命中**——该逻辑已在后续重构中移除。
3. 事实：「maintain 可用」的判定依赖 `/maintain-api/*` 可达 ⇒ **本修复把该路径从 302 修成 200** ⇒ 旧 dist 的该分支被激活 ⇒ 访客被硬跳到 `/maintain/home` ⇒ 命中 Go 侧 503 兜底页。
4. 归因（待验一层）：两个红 = 「陈旧 dist × Host 修复生效」的合成现象；非 Host 修复回归（修复前该分支不会激活，`/` 会停在登录页断言绿——此反事实未实测，属推断，已标注）。对策：重构建 `web/dist`（`cd web && npm run build`）后再跑，预期 `/` 与 404 探针两路恢复绿——**本轮未做前端构建**（诚实边界：vue-tsc 全量构建耗时长，且不属于本修复的改动面）。

## 四、lite 部署形态（事实层，承接上一轮）

- 安装根 `C:\workspace\ai-native-tools\llm-gateway-go-lite\`（bin/config.yml/version.json/start-gateway.ps1/data/logs）。
- 官方 lite 安装器两轮复现 RC=2 设计拒绝、stable 通道服务端 count=0（`https://llmgo.kxpms.cn/maintain-api/distribution/versions`）——上一轮已留证，本轮未变。
- 运行实例（本轮验证用）：pid 101360，`:8784`，`/healthz` 200（`2.6.4/7154193d/3209`）、`/readyz` 200 `mode:"lite"`、`/maintain-api/distribution/versions` 200、`/api/distribution/versions` 404（架构事实：字面路径已退役移交 maintain，canonical 是 `/maintain-api/*`）。
- 版本号注明：`build_seq 3209` 为本地顺延号（非官方发布流水），version.json 如实写。

## 五、下一轮入口（待办与边界）

0. **（新发现，本轮提交前实测）** `scripts/ursmcheck` 的 `TestAgentsMdLineRefsAreCompositeAnchored` 在 Windows 上**恒红 1 条**（`funnel_cache.go:21-24#globalFunnelCache` 读文件失败）：干净 HEAD worktree 对照同红同名单 ⇒ Windows 专属既有门缺陷，非本轮引入。机制（事实）：`agentsMdResolvePath`（agents_md_line_ref_test.go:262）用 `strings.TrimPrefix(h, root+"/")` 裁前缀，Windows 下 `filepath.Walk`+`filepath.Join` 产反斜杠路径 ⇒ 裁不动 ⇒ 返回绝对路径 ⇒ 166 行 `filepath.Join(root, absRel)` 拼出非法路径。该引用本身是上游 L298 块叙述里的**示例文本**（反引号内），抽取器把示例也当引用抓了。修法候选：`filepath.ToSlash` 归一再 Trim；示例引用的抓取白名单是 owner 拍板项——本轮不修门。
1. **（可选）** 重构建 `web/dist` 后复跑 CDP 直驱 12 路，验证 `/` 与 404 探针恢复绿（预期成立，见 §3.2 归因链 4）。
2. **（可选）** 深挖 Maestro `CdpWebDriver.openUrl` 在 Windows 的失败点（§3.1）；若修复，run-local.sh 需补 Windows 分支（Chrome 探测含 per-user 路径、`bash`→`pwsh` 等）。
3. cmd/gateway 全包在 Windows 上有 6 个**既有**环境失败（§二对照表）；如要让「全包绿」成为本机可用门，需逐个给它们做 Windows 适配或 skip-if-windows 显式豁免——owner 拍板项，本轮未动。
4. 本轮提交后：网关运行实例（pid 101360）按需停止；`.maestro-cdp-drive.mjs` 与 Edge profile 留在 lite 根下可复用。

## 六、纪律备注

- 负控还原用精确 edit（不用 `git checkout --`）；回填后 grep 回读——本轮再次验证这条纪律的必要性（抓回一次误删）。
- PowerShell 5.1 + 无 BOM UTF-8 中文会静默吞行：本轮所有 `.ps1` 注释保持 ASCII；`.mjs` 驱动脚本用 UTF-8 无注释中文。
- 台账取号四查在本轮 merge 后的树上重做（L313 全 0；`L312` 已被上游 `fa3f216a74` 提交信息占号；轮次取「第 184 轮」＝提交信息最高 183 +1）。
