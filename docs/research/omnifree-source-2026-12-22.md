# OmniFree 源码审计记录

## 下载快照

- 项目地址 [TribAI-LLC/omniroute](https://github.com/TribAI-LLC/omniroute)
- 审计提交 `e654fde47f851fadd799fc40e006b4ab841afe90`
- 许可证 MIT
- 审计范围是公开源码中的额度预检、额度抓取节流、窗口评分和冷却重试路径

本记录只描述公开源码的结构与行为。没有复制源码进入网关仓库，也没有保存凭据、会话或运行数据。

## 关键实现

`open-sse/services/quotaPreflight.ts` 定义了统一的配额快照和窗口准入接口。存在多个窗口时，任意一个窗口低于剩余量阈值都会阻止候选。未知配额保持放行，避免把采集失败误判成耗尽。

`open-sse/services/openrouterQuotaFetcher.ts` 使用连接标识隔离缓存，并将 OpenRouter 的 key 余额和免费模型窗口分开处理。免费模型窗口耗尽时会在发出推理请求前阻止该连接。

`open-sse/services/quotaFetchThrottle.ts` 通过共享串行闸门限制真实的额度网络请求。缓存命中不会经过闸门，配置为零时可以关闭节流。

`open-sse/services/combo/quotaScoring.ts` 将剩余量和距离重置的时间纳入排序。快要耗尽的连接会降权，刚刚重置或即将重置的连接拥有更高的恢复亲和度。

`open-sse/services/combo/comboCooldownRetry.ts` 只等待短暂的瞬时冷却。长期配额耗尽、鉴权失败和模型不存在会保持跳过，避免在已知不可用的连接上循环重试。

## 对 Go 网关的采用

当前 Go 路径保持 `quotafetcher.Manager`、`autocombo.VirtualFactory` 和 `freeresource.QuotaTracker` 的边界。OpenRouter 和 Groq 的额度快照按凭据缓存，所有已知有限窗口参与动态路由准入，剩余量和重置时间参与候选排序，429 证据写入持久化追踪器并维护即时冷却。未知的 fail-open 快照不会覆盖已有的持久化耗尽状态，也不会清除本地 429 冷却。

共享抓取节流沿用 250ms 的默认最小间隔。缓存命中不发起网络请求，认证失败让对应凭据缓存失效，其他采集失败保持 fail-open。

Google AI Studio 仍采用证据边界。普通 AI Studio API key 没有受支持的实时 remaining-quota REST 字段，因此网关不会伪造主动额度。Google 429 响应中的 `RetryInfo`、`QuotaFailure` 和可识别的重置信息仍会驱动冷却。

## 没有直接移植的部分

OmniRoute 的 TypeScript 连接状态、SQLite 记录和特定提供商连接模型不适合直接放进当前 Go 网关。网关继续使用 PostgreSQL 的 `free_quota_tracker`、租户 RLS 和现有执行器错误分类。模型检查点的许可证也不由 Ollama 或 OmniRoute 服务器许可证替代，导入本地模型前仍需单独核对模型许可证。

## 复核建议

下一轮应继续观察 Groq 组织级共享窗口在多个凭据之间的 429 差额，并确认异步持久化指标没有丢记录。Google 的可用配额仍应以 AI Studio 控制台和真实 429 证据为准。
