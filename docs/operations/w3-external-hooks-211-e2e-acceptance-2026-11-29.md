# W3 外部钩子 211 端到端验收报告（2026-11-29）

> 验收标准（方案 §4 W3）：①钩子进程 kill -9 后网关零错误直通 100 请求；②端到端外部钩子可用。
> 结论：**验收①②全部通过**。沙箱 = 211 宿主直跑网关（main 源码 @ `8f9f8b14f`）+ supervisor 真实装配链，不触碰生产容器。

## 1. 验收环境

| 组件 | 值 |
|---|---|
| 网关 | `/opt/llm-gateway-go-source` @ `8f9f8b14f`（2026-11-29 21:15 构建，含 22ea8071f 路由重复修复） |
| 监听 | `:18981`（宿主直跑，与生产 `llm-gateway-211-a/b/s` 完全隔离） |
| 数据面 | 复用 `lgw_mock_only` 栈：pg(192.168.48.2)/redis(192.168.48.4)/mock 上游×4 |
| 钩子 | `w3-e2e-hook`（Go，unix socket 合同 v1），manifest `/tmp/w3-e2e/w3-e2e-hook-manifest.json` |
| 装配链 | `LLM_GATEWAY_EXTERNAL_HOOK_ENABLED=1` + MANIFEST → supervisor Start → handshake → healthz → `SetExternalHooks` |
| 熔断 | threshold=5, window=30s（默认值） |

## 2. 验收②：端到端钩子可用 ✅

| 用例 | 请求 | 期望 | 实测 |
|---|---|---|---|
| continue | 普通文本 | 200 + mock 上游应答 | **200 + mock-vendor 应答** |
| block | `blocked-word` | 403 + policy reason | **403 `Request blocked by policy: external hook blocked request: w3-e2e-hook: content policy violation`** |
| rewrite | `rewrite-word` | 200 + 正文改写放行 | **200**（钩子侧 RequestPatch.Body 生效） |

钩子侧自证：`/debug/stats` → `{"on_request":109,"on_response":102}`——onResponse 在真实请求完成后 fire-and-forget 触发。

## 3. 验收①：kill -9 → 100 请求零错误直通 ✅

```
hook pid=3353316 → kill -9 → remaining hook procs: 3(历史孤儿,非现役)
elapsed=25s ok200=100 curl_err=0 blocked=0 non200=0
metrics: crash=5 + circuit_open=95 (on_request), circuit_open=95 (on_response)
gateway healthz: 存活
```

语义分解（与熔断器设计一致）：
- **crash=5**：熔断打开前的真实调用失败（connection refused），fail-open 原样直通；
- **circuit_open=95**：熔断打开后跳过钩子，请求照常放行；
- 客户端视角 100/100 全部 200，无 403、无 curl 错误、无 panic；
- `external_hook_circuit_open` gauge 在 30s 窗口后归 0（半开探测恢复）——文档 §metrics 语义兑现。

## 4. 过程中修掉的沙箱阻塞项（非产品缺陷）

| 阻塞 | 根因 | 处置 |
|---|---|---|
| boot panic `route conflicts` | 211 源树停在 `1903a10e6`，早于 22ea8071f（重复路由修复） | ff 到 `8f9f8b14f` + 重构建 |
| `unsafe request storage configuration` | mock pg 无 `settings_kv` 平台行，DB 模式下 env 直读不可达 | 插入 `storage.request_logs_write_enabled`/`sessions_v2.enabled`/`sessions_v2.shadow_write` 三行 |
| `column "mode" does not exist` | mock 库迁移停在 954，缺 1004 的 `tenant_model_policies.mode` | 手工 `ADD COLUMN`（等价 1004 局部） |
| hook exec `no such file` | supervisor `exec.CommandContext` 用**整串 entrypoint**，无 shebang 解释器走不通 | entrypoint 指向 wrapper 脚本（有 `#!/bin/bash`） |
| 上游 502 timeout | 宿主无 `mock-gamma` 等 docker 网络别名 | `/etc/hosts` 补 4 条 |
| `configs/sensitive_*.yaml` 找不到 | 网关 cwd=/root，相对路径找不到 | 配置复制到 `/root/configs/` |

**给后续部署的教训**（对应 INTEGRATION_GUIDE 待补）：supervisor 的 entrypoint 是单可执行路径（无参数、无 shell 解释），脚本类钩子必须经 wrapper 或编译为原生二进制。

## 5. 遗留与边界

- 沙箱网关进程与 3 个历史孤儿 hook 进程仍驻留 211（`/tmp/w3-e2e/`），可随时 `pkill -f 'llm-gateway-e2e|w3-e2e-hook'` 清理；不占用生产端口。
- 验收产物：`211:/tmp/w3-e2e/evidence/`（e2a/e2b/e2c 应答、k9-metrics、final-healthz、final-hook-metrics、acceptance-summary）。
- W3 剩余未实现项维持 INTEGRATION_GUIDE 如实标注：配置热 reload（需重启）、停钩子在线摘除（熔断已兜底，本次实测兜底有效）。
