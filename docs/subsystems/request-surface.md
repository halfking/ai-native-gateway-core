# 请求面（Request Surface）—— 本仓的子系统设计页

> 适用：任何要改「请求从进来到出去」的代码的人。
> 体例照 magpie 的 `docs/subsystems/*`：**路径 / 阶段 / 状态 / 契约 / 源码链接**。
> 判据纪律：**本页的每条断言都有 file:line，且有门禁对拍现实**
> （★ `scripts/ursmcheck/request_surface_doc_currency_test.go` ——
> ★ **专为本页而写**：逐条核对本页引用的 `file:line` 仍指向它声称的那段代码）。
> 最后更新：2026-11-24（第二十三次重钉：上游 `41d1eca87`（request_metrics 集成轮）在 `cmd/gateway/main.go` 的 `func main()` **早期**插了 18 行 ⇒ ★ 证据行号整体后移（★ main.go 的链 9126⇒9144）⇒ ★ 按现状重钉；★ 2026-11-23 那次是「N3 真实目录接线轮加了几行」；★ 2026-11-18 那次是「并行提交再推移 main.go + 上游 PI 阶段重排 main_pipeline.go」；★ 漂移门始于 2026-10-24）

---

## 一、一句话

**本仓的请求面只有一条链**（HTTP 中间件链），其余扩展机制要么是它的**骨架**
（阶段词表）、要么挂在它的某个 **phase** 上、要么**判死**。

---

## 二、请求路径

### 2.1 HTTP 中间件链（外向内）

现行证据为 `cmd/gateway/main.go:8776-8799`。Logging 与 Auth 的顺序说明见 `cmd/gateway/main.go:8779-8786`，维护页与移动端挂载说明见 `cmd/gateway/main.go:8732-8737`。当前顺序为 Recovery → RequestID → Logging → Locale → CORS → Prometheus → Tracing → GatewayAdmissionObserver → Auth → Origin → SecurityHeaders。

（历史重钉链：9246-9266（第二十九次，2026-11-27 casdoor P0 轮）→ 9288-9307（第三十次，2026-11-28 上游 16 笔合并）→ 9295-9314（第三十一次，2026-11-28 合并 origin/main 逐行复测，Recovery :9295、SecurityHeaders :9314；12h 审计追加轮的 9298-9317 系其单边树读数）→ 9306-9325（第三十二次，L142 轮）→ 9452-9471（第四十二次，2026-12-02 12h 修订审计轮 P1-2，链前净增 +7）→ 8684-8704（第四十四次，2026-12-04 SQLite 管理数据等价实现轮：lite 形态 sqliteauth/litecatalog 接线四点链前净增 +95；逐锚点实测 Recovery :8685、Auth :8701、SecurityHeaders :8704；43/44 之间第三十九/四十三次的跨窗口读数见对拍表与 A1 审计档重钉链）→ **8704-8724（第四十五次，2026-12-05 L345 敏感 env 三件事轮：随链体再平移 +20；逐锚点实测链体起点 NewBuilder :8704、Recovery :8705、SecurityHeaders :8724）**→ **8740-8760（第四十六次，2026-12-06 L386／第 257 轮：随链体再平移；逐锚点实测链体起点 NewBuilder :8740、Recovery :8741、Auth :8757、SecurityHeaders :8760；Logging 锚 [8743,8750]、maintain/mobile 锚 [8696,8701] 同笔同步；★ 漂移归属上游带入、★ 本车道未改 main.go ★）**→ **8774-8794（第四十七次，2026-12-07 L417／第 288 轮·全量对齐轮：随链体再平移 +34；逐锚点实测链体起点 NewBuilder :8774、Recovery :8775、Auth :8791、SecurityHeaders :8794；Logging 锚 [8777,8784]、maintain/mobile 锚 [8730,8735] 同笔同步；★ 漂移归属上游带入（★ 对侧 `9f2fcf68e6`「feat(v1): add /v1/account and /v1/users/me account-probe endpoints（L410／第 281 轮）」于 2026-12-07 往 `cmd/gateway/main.go` 净增 34 行、★ 本车道未改 main.go ★）★）**——历史读数详见 A1 审计档重钉链）→ **8783-8803（第四十八次，2026-12-08 L419／第 290 轮·对侧新推三笔的收口轮：随链体再平移 +9；逐锚点实测链体起点 NewBuilder :8783、Recovery :8784、Auth :8800、SecurityHeaders :8803；Logging 锚 [8786,8793]、maintain/mobile 锚 [8739,8744] 同笔同步；★ 漂移归属本轮改动（★ 本车道在 `cmd/gateway/main.go` 的 `billing.SetupCronJobs(...)` 调用点补第 7 参 `nil` ＋ 10 行理由注释、★ 净增 9 行、★ 位置在该链体之前 ★）★）** → **8801-8824（第四十九次，2026-12-08 L419／第 290 轮·对侧再推 21 笔的收口续：随链体再平移 +18（链体起点）／+21（链体终点）；逐锚点实测链体起点 NewBuilder :8801、Recovery :8802、Auth :8818、SecurityHeaders :8824；Logging 锚 [8804,8811]、maintain/mobile 锚 [8757,8762] 同笔同步；★ 漂移归属上游带入（★ 对侧 21 笔往 main.go 净增 18 行（链前）＋ 3 行（链体内）、★ 本车道本轮未改该文件 ★）★）** → **8756-8779（第五十次，2026-12-12 12h 审计轮·C06 插件管理接线轮：随链体再平移 -45（链体起点与终点同幅 ⇒ 链体自身未被增删）；逐锚点实测链体起点 NewBuilder :8756、Recovery :8757、Auth :8773、SecurityHeaders :8779；Logging 锚 [8759,8766]、maintain/mobile 锚 [8712,8717] 同笔同步；★ 漂移归属本轮改动（★ 本车道把插件路由从 `servePluginAPI` catch-all 改接线到 `pluginMgmtHandler.RegisterPluginRoutes`、★ 在 `cmd/gateway/main.go` 的该链体之前净减 45 行、★ 语义锚与判据不变 ★）★）** → **8768-8791（第五十一次，2026-12-12 12h 审计轮·插件契约修复轮：随链体再平移 +12（链体起点与终点同幅 ⇒ 链体自身未被增删）；逐锚点实测链体起点 NewBuilder :8768、Recovery :8769、Auth :8785、SecurityHeaders :8791；Logging 锚 [8771,8778]、maintain/mobile 锚 [8724,8729] 同笔同步；★ 漂移归属本轮改动（★ 本车道把插件管理 handler 的构造改成「传 pluginsDir ＋ 注入 reconcile 钩子」（写盘即生效的流程闭环）＋ 补 11 行理由注释、★ 在 `cmd/gateway/main.go` 的该链体之前净增 12 行、★ 语义锚与判据不变 ★）★）** → **8776-8799（第五十二次，2026-12-12 12h 审计轮·D-20 停用豁免闭环轮：随链体再平移 +8（链体起点与终点同幅 ⇒ 链体自身未被增删）；逐锚点实测链体起点 NewBuilder :8776、Recovery :8777、Auth :8793、SecurityHeaders :8799；Logging 锚 [8779,8786]、maintain/mobile 锚 [8732,8737] 同笔同步；★ 漂移归属本轮改动（★ 本车道在 `cmd/gateway/main.go` 的插件管理接线处补了 D-20 的期望态变化回调（`pluginMgmtHandler.SetDesiredChangeHook(...)` ＋ 7 行理由注释）、★ 在该链体之前净增 8 行、★ 语义锚与判据不变 ★）★）**——历史读数详见 A1 审计档重钉链）：
历史记录。9452–9471 为当轮行号（2026-12-02 第四十二次重钉（12h 修订审计轮 P1-2）：本轮在 main.go 的 `func main()` 链前（PI 分析 key 回退共享 provider 注入处：★ 注释订正 ＋ `initPIAgent` 多传一个共享实例 ★）净增 +7 行 ⇒ 逐锚点实测 Recovery :9452、Auth :9468、SecurityHeaders :9471 ⇒ 窗口 9452-9471 为当轮读数；对拍表 Logging 锚 [9454,9461]、maintain/mobile 锚 [9407,9412] 同笔同步；★ 前值 9445-9464 为第四十一次重钉（L268 轮·同轮第二次）读数 ★）★ 2026-11-30 第三十八次重钉（12h 审计轮 D-1/A-6）：本轮在 main.go 新增 plugins 设置保存路由挂载（+46/-1）与 billing 闸在位 gauge 两处（合计链前净增 +44）⇒ 逐锚点实测 Recovery :9445、Auth :9461、SecurityHeaders :9464 ⇒ 窗口 9445-9464 为当轮读数；前值 9364-9383 为第三十七次读数（2026-11-30 L176 billing 合流轮：cron 实现文件成库后恢复 main.go 的 cron 接线，链前净增 +14）；对拍表 Logging 锚 [9447,9454]、maintain/mobile 锚 [9400,9405] 同笔同步；★ ★★ 2026-12-01 第四十一次重钉（L268 轮·**同轮第二次**、★ 上游 `c84b3bd111` 又在链前净增 **+10** ⇒ 逐锚点实测 Recovery :9445、Auth :9461、SecurityHeaders :9464 ⇒ 窗口 9445-9464（★ 前值 9435-9454 ★）★★）★ ★★ 2026-12-01 第四十次重钉（L268 轮·本地推理服务自动感知）：★ 本轮在 main.go 的 worker 接线处（★ `bg.NewLocalServiceWorker` ★）净增 **+27 行** ⇒ 逐锚点实测 Recovery :9435、Auth :9451、SecurityHeaders :9454 ⇒ 窗口 9435-9454（★ 前值 9408-9427 为第三十八次读数 ★）★★）：
