# 本地推理范围与并发到达事件

前两项测试独立运行。前者显式固定候选范围，经真实执行器和调度器访问回环 HTTP。
首次使用 A 收到 503 后，获准的本地 B 必须按顺序接手并返回流内容。
同地址未授权的 B、另一地址的外部 B 均不得收到请求，执行器须报错。
这里不测试 429 换模型、RPM 或并发额度配置。

后者位于 testdata，需显式运行。browser-use 点击测试页，经同一 ChatHandler
发出两个带伪造本地标头的请求。解析器等待两种模型同时到达。通过 miniredis、
实时 SSE 和浏览器 EventSource 按 request_id 核对 arrive。仅本地请求带字符串
`local_inference=true`，并且仅外部请求进入脱敏探针。gatewayTrace 和
FactoryStation 应仅为本地请求显示可见的“本地直连 · 已跳过”。

## 从仓库根目录运行

使用 Bash、仓内 vendor、已有 Node 22 和 web/node_modules、browser-use 与本机
Chromium headless shell。先将 CHROMIUM_BIN 设为该可执行文件的绝对路径。
隔离工作树可将 WEB_MODULES 设为已有依赖目录的绝对路径。无需安装。

```bash
set -euo pipefail
work=$(mktemp -d)
work=$(cd "$work" && pwd -P)
export GOCACHE="$work/cache" TMPDIR="$work" GOMAXPROCS=1 GOWORK=off GOFLAGS=''
export GOTOOLCHAIN=local GOPROXY=off GOSUMDB=off
go test -mod=vendor -p=1 -parallel=1 -count=1 -timeout=90s -v \
  -run '^TestPinnedCredentialFailoverAfter503$' ./domains/streaming/executors

: "${CHROMIUM_BIN:?需要现有的 Chromium headless shell}"
export CHROMIUM_BIN
mkdir "$work/page"
cp admin/testdata/arrive/{index.html,audit.js,build.mjs} "$work/page/"
ln -s "${WEB_MODULES:-$PWD/web/node_modules}" "$work/page/node_modules"
node "$work/page/build.mjs"
export ARRIVE_DIST="$work/page/dist"
go test -mod=vendor -p=1 -parallel=1 -count=1 -timeout=90s -v \
  -run '^TestConcurrentArrivalRendering$' ./admin/testdata/arrive
```

可用 ARRIVE_SCREENSHOT 指定截图绝对路径。仅使用自己刚构建的页面。
负控可在临时副本中让同地址 B 也进入批准列表，保留拒绝断言，预期出现两次调用。
另在临时 audit.js 中将渲染用的 `events.get(id)` 固定为 `events.get('local')`
并重建页面，预期两个组件都显示跳过且测试失败。

独立组件浏览器用例注入管理员、候选和探针，未挂执行器，两次响应均应为 503
`executor_unavailable`。不验证真实脱敏内容、完整 /live 页面或真实上游。
前两项测试未串成同一请求，未覆盖生产路由刷新、排队公平性或 SSE 重连。

## 完整 /live 页面与切换回放

在上面的 Bash 环境中，从根目录执行以下命令。若复用其他工作树的依赖，
请先 export WEB_MODULES。需要支持 WebGL2 和 SwiftShader 的 Chromium。
构建目录必须是新目录。应用使用真实入口、路由、liveStreamStore 和 WebGL 拓扑，
测试构建在临时副本中读取 store，并观测 Three.js 播放参数和绘制路径。

```bash
bash admin/testdata/arrive/build-live.sh "$work/full"
export LIVE_DIST="$work/full/dist"
go test -mod=vendor -p=1 -parallel=1 -count=1 -timeout=120s -v \
  -run '^TestLivePageReplay$' ./admin/testdata/arrive
bash admin/testdata/arrive/negative-live.sh
```

browser-use 打开 /live，在页面内通过 DOM 点击请求行和回放按钮。两次请求共享
解析器屏障。服务端通过 Hub.Publish 补充不含本地标记的请求卡片，真实
ChatHandler 和 emitter 提供 arrive。先按列表首行核对最新请求，再依次选择
req-a（本地）、req-b（外部）、req-a。每次自动播放后点击回放，前两次在
播放中切换。检查唯一高亮、监视器、跳过文字、store 事件、播放参数与绘制 ID。
六次播放的 localBypass 应依次为 true、true、false、false、true、true。

负控脚本逐次复制未压缩构建，分别污染外部 arrive、固定选中轨迹、替换回放轨迹、
放行旧请求绘制。每项必须命中特定断言。若打包器输出改变，请核对变异位置。
测试保留临时日志，缺少预期变异点或浏览器启动失败不会算通过。

启动状态、管理员身份、请求卡片及辅助 API 使用本地测试数据。两次请求在
执行器前结束，只覆盖入口站的真实回放，不覆盖完整上游飞行、真实遥测落库、
生产认证、排队或提供商故障切换。切换指页面选中请求的变化。

## 同一请求贯穿排队、503 切换和 /live 回放

使用上节新建的 LIVE_DIST 及相同的离线环境。此用例需要带绘制路径探针的构建。
单独运行约一分钟，负控逐个启动隔离浏览器。

```bash
go test -mod=vendor -p=1 -parallel=1 -count=1 -timeout=180s -v \
  -run '^TestLiveDispatchReplay$' ./admin/testdata/arrive
bash admin/testdata/arrive/negative-live.sh dispatch
```

- 预先占用凭据 101 的唯一并发槽。浏览器并发发送 req-a 与 req-b。
  只有在注册表显示占位请求执行中、req-a 尚未开始、101 排队深度为 1 且
  调度器报告并发槽已满时才放行。结束时核对三条请求完成，队列和槽位均清空。
- 本地 req-a 使用 101 得到回环 503，切换至获准的 102 后成功。
  外部策略 req-b 只用 201。两者都发往同一个本机测试服务。
  验证回环收到的模型、凭据顺序、响应内容和入口安全探针。
- 本用例通过内存遥测接收器将成功请求日志转成 Hub 卡片。请求 ID、模型与
  最终凭据来自日志，提供商和客户端展示标签为测试值。事件由真实执行器和
  调度器生成。逐 ID 核对 store 中的连续事件、选中行、时间线及回放参数，
  检查绘制时的安全检查路径、上游往返与本地切换产生的回退路径。
- dispatch 负控在原四项基础上增加替换切换来源和混入另一请求的凭据。
  另用 Go overlay 把并发槽从 1 改为 2，要求页面仍通过且后端识别未等待。
  共七项，均仅修改临时副本，必须命中指定断言。
- 这里的聊天响应为非流式 JSON，实时事件使用 SSE。未测真实身份验证、
  数据库写入、实际内容脱敏、真实外部网络、RPM、公平性、跨模型回退或重连。
