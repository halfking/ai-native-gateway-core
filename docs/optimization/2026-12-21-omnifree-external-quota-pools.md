# OmniFree 外部免费额度池接入说明

本轮把外部额度信号接入现有的 `quotafetcher.Manager → autocombo.VirtualFactory → freeresource.QuotaTracker` 路径。配额读取按凭据缓存，候选排序继续使用 `PercentUsed` 和 `ResetAt`，上游 429 会先同步关闭当前凭据，再由异步 `CorrectFromHeaders` 持久化。

## Provider 行为

| Provider | 主动读取 | 主窗口 | 429 冷却 | 失败策略 |
| --- | --- | --- | --- | --- |
| OpenRouter | `GET /api/v1/key`，`/api/v1/credits` 仅作 best effort | `:free` 模型使用 `free_model_daily_requests`，付费模型只看 USD key cap | `Retry-After`、`X-RateLimit-Reset`，支持秒与毫秒 epoch | 401/403 使该凭据缓存失效，其余错误放行 |
| Groq | `GET /openai/v1/models` | `x-ratelimit-limit/remaining/reset-requests` 请求日窗口 | 保留 request/token reset，支持 `2m59.56s`、`7.66s` 等复合小数时长 | 缺少完整 header 时返回 unknown，不把未知当 0 |
| Google AI Studio | 不做伪造的 remaining-quota 轮询 | 无主动额度快照 | 解析 `RetryInfo.retryDelay`、`QuotaFailure` 日窗口和 reset metadata | 无官方 remaining REST 字段时 fail-open，依靠 429 证据冷却 |

OpenRouter 的 `/api/v1/credits` 可能对普通推理 key 返回 403，这不会阻塞 `/api/v1/key` 结果。Groq 的 header 是 organization/project 级别，多个凭据可能共享同一个上游桶。当前本地 tracker 仍按凭据记录请求，因此共享桶的精确跨凭据扣减仍依赖上游 429 校准，不能把本地快照解释成 provider 侧的全局剩余量。

Groq 的 token/minute 窗口保存在 `QuotaInfo.Windows` 和 `Extra`，不会写入 day-1 的 request_count 上限。只有完整 request/day 窗口才会成为 `corrected_limit` 的主信号，避免把 TPM 错当成 RPD。

## 路由与缓存

- OpenRouter 的 free daily projection 与付费 projection 使用不同的缓存键，避免同一凭据先访问 `:free` 后把免费日额带到付费模型。
- Groq 使用请求日窗口作为主排序信号，token 窗口保留作观测。缺少 request/day header 时保持 unknown。
- `QuotaInfo.Windows` 和 `Extra` 会经过 autocombo adapter 保留。现有 tracker 仍只应用主窗口到 day-1，后续多窗口 tracker 可以直接消费保留证据。
- 外部读取沿用 45 秒缓存与 250ms 共享节流。所有网络、解析、401/403 和无额度字段情况都 fail-open。
- 只有直接取得的上游样本可以更新持久化配额或清除本地 429 冷却。缓存命中仍可参与本次路由排序，但不会覆盖较新的状态。
- 429 在进入持久化队列前就写入进程内冷却索引。数据库提交按凭据代际排序，旧的异步修正不能覆盖较新的 429 或健康回调。
- 配额 URL 经过 `providercap.EgressBlocked`，云元数据 IP 不会收到凭据。
- 明确的上游 `LimitReached` 会写入现有 day-1 tracker 作为故障回退证据。仅因本次路由的 10% 剩余阈值而淘汰的候选保持为本次读取的准入结果，不把未知/软阈值伪装成持久化耗尽。

## Google 429 口径

Google AI Studio 的活动限额以 project 为单位，具体数值在 AI Studio 控制台查看。响应体可能携带 `google.rpc.RetryInfo` 或 `google.rpc.QuotaFailure`。网关优先使用显式 `retryDelay`，其次使用 reset timestamp，最后对 per-day quota 取 `America/Los_Angeles` 下一次午夜。没有这些证据时不伪造额度，继续使用现有的退避和 failover 逻辑。

## 官方资料

- [OpenRouter limits](https://openrouter.ai/docs/api_reference/limits)
- [OpenRouter remaining credits](https://openrouter.ai/docs/api/api-reference/credits/get-remaining-credits)
- [Groq rate limits](https://console.groq.com/docs/rate-limits)
- [Groq projects](https://console.groq.com/docs/projects)
- [Google Gemini rate limits](https://ai.google.dev/gemini-api/docs/rate-limits)
- [Google Gemini API errors](https://ai.google.dev/gemini-api/docs/api-errors)

## 已知边界

1. Google 没有可供普通 AI Studio key 使用的实时 remaining-quota REST endpoint，本轮不读取 dashboard，也不把 Cloud Service Usage quota 当成 AI Studio free-tier 实时用量。
2. Groq 的 organization/project 共享桶尚未做跨凭据共享计数。部署后应观察 429 correction 与本地 tracker 的差额。
3. 本地 tracker 的异步记录队列仍可能在极端压力下丢弃记录，压测时必须同时检查 `omnifree_quota_record_errors_total` 和数据库 `free_quota_tracker`。

## OmniRoute 源码审计

本轮下载并审计了 [TribAI-LLC/omniroute](https://github.com/TribAI-LLC/omniroute) 的公开 MIT 源码，固定提交为 `e654fde47f851fadd799fc40e006b4ab841afe90`。审计记录见 [`docs/research/omnifree-source-2026-12-22.md`](../research/omnifree-source-2026-12-22.md)。

采用的设计包括按连接隔离缓存、任意有限窗口触发准入拦截、共享额度抓取节流、按剩余量和重置时间排序，以及只等待短暂 429 冷却。Go 网关把这些语义映射到每凭据的 `QuotaInfo`、`VirtualFactory` 和 `QuotaTracker`，没有复制 TypeScript 的连接存储或 SQLite 实现。
