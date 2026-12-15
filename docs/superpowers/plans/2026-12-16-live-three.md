# /live Three.js 实施与验收计划

目标是让同一份实时数据在桌面和手机上都能追踪到单条请求，保留 URL 筛选、两侧摘要和路由判定。按团队 subagent-driven-development 流程执行并分开审查需求和代码。

## 数据与路径

- [x] 用 web/src/lib/liveTopologyGraph.test.ts 对照图的实际有向边，先复现有供应端时高亮相反的错误。让 liveTopologyGraph.ts、useLiveTopology.ts 和 LiveTopologyView.vue 共用同一生成函数。没有供应端时不补派发，折叠时保留来源。
- [x] 核对相同 ID 的状态变化、断流和重复快照。动画只表达事件路径与状态，不能从窗口计数伪造实时流量或单步耗时。

## 交互与显示

- [x] 在 web/src/components/live-topology 测试节点、链路、网关模块、聚合节点与键盘关闭。沿用 GatewayCoreBox 和 TopologyCanvas 的筛选与详情能力。
- [x] 在 web/src/lib 中实现 Three.js 正交斜视场景、差异化实体、曲线与请求动画。在 Vue 中用同一投影布置可聚焦的按钮和连线热区，允许查看源与目的、请求数、失败和最近延迟等已上报数据。
- [x] 仅进入目标视图才加载 Three.js。验证页面隐藏、卸载、减少动态、缺 WebGL、调整尺寸时的降级与释放。手机优先显示拓扑，下方可访问两份请求列表。
- [x] 在 web 运行 npm test、npm run build、npm run typecheck 和仓库双锁文件检查。用 browser-use 与 Chromium 在桌面、手机上操作 /dev/live-topology-preview，核查真实 WebGL、详情、筛选、响应和回退。

## 154 上线

- [x] 对照 154 现网身份、前端根路径与基线。只发 web，保留可原子回退的旧版本。验证静态资源哈希、健康状态和浏览器交互，区分真实流量与测试数据。
范围不含 211、/m/live、数据库和 Go 服务发布。验证通过后按变更分批提交，合并到 main 并核实远端。

## 2026-12-16 验收记录

154 上的入口和 331 个资源均通过 SHA-256 校验。Chromium 登录后打开 /live?probe=1，使用服务器的 SSE 数据验证 1536×960 和 390×844 触摸视口。两端均能打开节点、网关模块、连线和两侧摘要，选中请求后出现四节点高亮及粒子绘制。2D 切换和减少动态效果通过，页面异常为零。手机采用 Chromium 触摸模拟，未使用实体手机。

Web 构建和类型检查通过。全量测试通过 4,124 项，原有跳过 2 项。并行复跑有四项耗时断言失败，连同相关回归测试串行复跑 160 项全部通过。与同一主干对比，额外的 13 项静态检查存在相同违规，未提高阈值。Toolkit 跨项目校验停在 RedClaw，未完成。
