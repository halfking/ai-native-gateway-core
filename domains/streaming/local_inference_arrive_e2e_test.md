# 本地推理的 arrive 事件验证

在仓库根目录用独立缓存顺序运行。依赖来自仓库 vendor，首次编译需要时间。

```bash
(
  set -eu
  root=$(mktemp -d)
  export GOCACHE="$root/cache" TMPDIR="$root" GOTOOLCHAIN=local GOWORK=off
  export GOPROXY=off GOSUMDB=off GOMAXPROCS=1
  go test -mod=vendor -p=1 -parallel=1 -count=1 -timeout=60s -v \
    -run '^(TestLiveArriveHTTPToSSE|TestArriveEvent.*|TestArrivalReportsOnlyPinnedInference|TestLocalIngressPinsBeforePipelineAndHistory|TestLocalDispatchCannotWidenOnRetry|TestPinLocalInferenceRestrictsRefreshedCandidates)$' \
    ./admin ./domains/streaming ./domains/streaming/executors ./provider
)
```

## 回环 HTTP 与 SSE

`admin/live_stream_arrive_http_test.go` 先订阅 HandleLiveStream，再向 ChatHandler 发 POST。
大请求经 LargeIngress，必须返回归档 ID。真实 emitter 经 miniredis 投递事件，
客户端按 request_id 从 request_lifecycle 单条或批量消息读取扁平字段。

- 纯本地小请求和大请求均应出现字符串 `local_inference="true"`，跳过输入脱敏中间件。
- 外部、两种顺序的混合池和 Bank 本地请求均应省略字段，并进入中间件。
- 所有请求都携带声称本地的客户端头。事件反映准入决策，无法据此判断最终选中的节点。

候选池、管理员身份、Bank 快照及脱敏调用探针由测试提供。禁用执行器使请求在
arrive 后以 503 executor_unavailable 结束，避免调用上游。测试不验证实际脱敏结果、
真实鉴权、数据库路由、模型返回、生产 Redis 或浏览器渲染。

## 分层检查

`domains/streaming/local_inference_arrive_e2e_test.go` 用 ResponseRecorder 调用处理器并读取
miniredis。并发用例分十轮，每轮同时发本地和外部请求，两个处理器共享 emitter。
provider 和 executors 的独立用例检查刷新和重试时的候选范围，不模拟上游故障后的全链路切换。
