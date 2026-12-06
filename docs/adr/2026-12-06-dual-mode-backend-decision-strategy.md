# 存储后端选择策略层（storage/backend）——模式决策与能力矩阵

- **Status**: Accepted
- **Date**: 2026-12-06（审计轮补记；实现于 2026-12 月初的 storage/backend 引入笔）
- **Related**: [ADR-0019](2026-09-05-dual-mode-storage-package-layout.md)、
  [docs/storage/2026-09-24-hotzone-dual-mode-plan.md](../storage/2026-09-24-hotzone-dual-mode-plan.md)、
  `storage/backend/backend.go`、`cmd/gateway/storage_mode_init.go`

## Context

装配期最初是「模式字符串 switch + 若干半桩」，三个问题：

1. **非法值与未设置不可区分**——mode 写成大小写变体时静默回落 full：网关以为
   自己在 lite（本地 SQLite）、实际跑的是 full 语义，「数据没落到该落的地方」
   而启动日志无提示。静默回落＝配置谎言。
2. **没有自动切换**——未显式配置 mode 时一律走 full；PG 未配时 full 分支的
   DB 被 `openDBWithBootRetry` 置为 disabled ⇒「网关起来了但没有持久化」。
3. **上层按模式名分支**——「lite 模式」在几十个调用点被当作模式名判断而非按
   【能力】判断，新增一种后端要改几十处。

## Decision

引入 `storage/backend` 策略层（策略模式），两个纯函数：

1. **`Decide(Plan) (Decision, error)`**——把「配置 + 运行环境事实」收敛成
   一个决策 + 一条来源说明（`source`）：
   - 显式 `lite`/`full`：按显式值装配；显式配置写错 ⇒ 启动失败（fail-closed，
     不静默降级）；
   - mode 未设置：**自动切换**——配了 PG ⇒ full 语义（与历史行为逐字一致），
     未配任何 PG ⇒ **lite**（本地 SQLite 存记录、正文落文件；lite 装配失败时
     回落历史装配而非让进程起不来——自动切换是优化项，不该成为新的起不来的
     理由）；
   - mode 非法：fail-closed；`LLM_GATEWAY_STORAGE_MODE_FALLBACK=full` 可显式放行。
2. **`CapabilityOf(Mode) Capability`**——能力矩阵（MultiTenant / SharedState /
   DurableBodyStore / BodyInDatabase / Billing），让上层按**能力**降级，
   而不是按模式名分支。

## 后果

- **lite 模式的会话语义由此固定**：SQLite `sessions` 表只存元数据
  （id/tenant_id/user_id/时间戳/metadata，**无 body 列**）⇒ 会话记录不存内容；
  内容走 `FileBodiesStore`（本地文件，异步写队列 + gzip/zstd）。
  这正是「lite 模式不把会话内容写进数据库、内容放文件」的架构承诺。
- **不做运行期热切**（明确的非目标）：后端资源在装配期一次性持有并注入几十个
  消费方，且两个后端的正文事实源不同（PG 表 vs 本地文件）⇒ 热切＝数据分叉。
  一切后端切换都走启动期。
- 上层按 `Capability` 降级的改造是渐进的：现有调用点按能力逐个迁移，
  `storage/factory/dual_mode_parity_test.go` 守两模式行为对拍。

## Verification

- `go test ./storage/backend/` —— Decide 三态（explicit / auto-full / auto-lite）
  与非法值 fail-closed；
- `go test ./storage/factory/` —— 双模式 store 构造对拍；
- `go test ./cmd/gateway/ -run TestInitStorageMode` —— 装配分派与回落路径。
