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

（历史重钉链：9246-9266（第二十九次，2026-11-27 casdoor P0 轮）→ 9288-9307（第三十次，2026-11-28 上游 16 笔合并）→ 9295-9314（第三十一次，2026-11-28 合并 origin/main 逐行复测，Recovery :9295、SecurityHeaders :9314；12h 审计追加轮的 9298-9317 系其单边树读数）→ 9306-9325（第三十二次，L142 轮）——历史读数详见 A1 审计档重钉链）：
`cmd/gateway/main.go:9325-9344`（2026-11-29 第三十四次重钉（billing 接线包轮）：本车道 SetBillingAdmin 接线＋maas/billing import 在链前净增 ⇒ 逐锚点实测 Recovery :9325、Auth :9341、SecurityHeaders :9344 ⇒ 窗口 9325-9344 为当前权威读数；前值 9315-9334 为上一轮读数；对拍表 Logging 锚 [9327,9334]、maintain/mobile 锚 [9280,9285] 同笔同步。前值读数：2026-11-28 第三十三次重钉 Recovery :9315、Auth :9331、SecurityHeaders :9334，窗口 9315-9334）：
