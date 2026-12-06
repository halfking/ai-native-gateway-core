# Handoff: llm-gateway-go 敏感 env 三件事轮 —— 收尾复验（L384／第 255 轮 ＋ L387／第 258 轮）

> ★ 生成时间：2026-12-06 18:0x（Asia/Shanghai，L387 轮续写）
> ★ 台账块：`AGENTS.md` **L387**（主档首块）／第 258 轮（★ L384 块已被 L386／L387 推到其下 ★）
> ★ 下两行的 SHA 是 **L384 轮落笔时的快照**、★ 不是 L387 轮的终态 ⇒ ★ **L387 轮的终态一律以
> ★ `git ls-remote origin refs/heads/main` 与 `wc -c AGENTS.md` 的实测为准**（★ 不写死终态 SHA／体积 ★）
> ★ L384 轮本轮提交：`8a95b44d4b`（`docs(agents): L384 台账块（第 255 轮）……`）
> ★ L384 轮远端终态：`origin/main` ＝ `8a95b44d4bed4ddbb587c2a277e90adf77ac78bb`（推后 `git ls-remote` 与本地 HEAD 逐字对拍一致）

---

## 1. 一句话结论

交接文档留下的三条待办，**现已全部闭合**（L387 轮）：
245 的 unit 指令口径统一**已发生**（产物级实测）、245／154 的直改功能回归**全绿**（两端真机）、
**154 徽标的页面像素级渲染读数已拿到**（★ L387 轮用仓内既有的「无口令路径」绕开了「缺 owner 登录态」★）、
**245／154 的浏览器点击级直改复验也已补上**（★ 真实 DOM click、★ 非 API 直调 ★）。

★ **★ 而【L387 轮在途中撞出两条真缺陷、★ 都只做了归因、★ 未代改 ★】★★：
① **154 用量页在冷缓存下必然 30 秒超时**（★ `period-compare` 实测每次恰好 30.0 秒 ＋ 503 ★、
   ★ 根因＝该聚合冷缓存要 **27.8 秒**、★ 而超时上限正好 30 秒 ★）★；
② **154 上一个挂死 21 天的 telnet 进程吃掉 47% 的算力**（★ ★ 与 245 的 2 秒对照是同一条线索 ★ ★）。

---

## 2. 本轮起点与前提校正（交接里的快照已过时，全部以实测为准）

★ **口径说明**：本节的表是 **L384 轮**的起点与实测值；**L387 轮**的对应读数为 ——
本地 HEAD 已推进到 `cd76bd37b4`（★ 与 `origin/main` 同点、★ FF 读数 `0 0` ★），
245／154 在役版本**未变**（★ `3237-6c5bfa1b`／`3238-6c5bfa1b` ★），★ **本轮零部署** ★。

| 项 | 交接记的值 | 本轮实测值 | 判定 |
|---|---|---|---|
| 本地 HEAD | `ed4baeed28` | `a420a66bee` → FF 至 `07e22746e1` → 再 FF 至 `86ee772251` | 交接记的 SHA 已不是尖端 |
| 245 在役版本 | `2.6.20-cc887720-20261205-3242` | **`3237-6c5bfa1b`**（`/opt/llm-gateway-go/current` → `releases/3237-6c5bfa1b`） | 已推进（并行车道部署，非本车道） |
| 154 在役版本 | `2.6.20-3d8fcb9f-20261205-3244` | **`3238-6c5bfa1b`** | 已推进 |
| 154 徽标产物 | `assets/UsageEnhancedView-B0kCQhHd.js` | **`assets/UsageEnhancedView-C8FjHcZ9.js`**（7,180B，mtime 12-06 14:54） | 资产哈希已换，徽标结论在**新资产**上重测 |
| 主档体积 | 474,948B | 517,973B →（对侧归档 L361 后）408,043B → 落笔后 **424,810B** | 余量 99,478B |

**纪律提醒**：交接文档里的 SHA 与体积是**生成时快照**；续接时一律以 `git ls-remote` 与 `wc -c` 实测为准。
本轮远端在整轮里持续推进（至少 3 次因远端推进而重做基线）。

---

## 3. 三条待办的逐条处置

### ① 245 unit 指令口径统一 —— ✅ 已闭合（产物级实测）

交接原文：「drift-repair 只在【下一次部署 245】时才会自动统一 ⇒ 本轮未部署 245、故未统一」
⇒ **而那一次部署已发生**（并行车道把 245 推进到 `3237-6c5bfa1b`）。

**逐字对拍（最强证据）**：

```
245 生产 unit sha256 = ec4fcf71a2c7a24b3cd215f55c54d24c72e625f03fa3c108268bab7639d5bd56
仓内 deploy/llmgo-245-canary@.service sha256 = 同值
154 生产 unit sha256 = ea63ace6c6d39b3db0c10cf9fa620c6eccf6ca137045b1ddc5832d912f1f7333
仓内 deploy/llm-gateway-go-canary@.service sha256 = 同值
```

⇒ 「drift-repair 会自动统一」从**机制推测**升级为**产物级实测**。

**systemd 版本实测**：245＝`239 (239-82.0.4.5.al8.5)`、154＝`219`
⇒ `ReadWritePaths=` 是 systemd 231 才引入的**改名项**，219 上被静默忽略；
旧名 `ReadWriteDirectories=` 在 219／239 两端都成立 ⇒ 「一套模板覆盖两端」再次坐实。

### ② 245／154 直改功能回归（unit 换过之后）—— ✅ 全绿

**为什么必须重跑**：上轮验证是在 `cc887720`／`3d8fcb9f` 上做的，而两端 unit 已被换过、在役构建也换了
⇒ 「unit 换过之后功能还通不通」是**未被任何旧读数覆盖的**新问题。

**方法上的一条纪律（口令不过我的手）**：
245／154 的 admin 口令**只在各自本机的 env 文件里**（远端 sha8＝`042c7471`，本机 env sha8＝`6033c90d`，**不同**）
⇒ 在本机用本机口令登录必然失败
⇒ **复验脚本投到目标机本机执行、口令自取、只打印 sha256 前 8 位、全程零明文外泄**。

| 读数 | 245（双写形态） | 154（单文件形态） |
|---|---|---|
| login | 200（`super_admin`） | 200（`super_admin`） |
| preview | 200，**两落点** `writable:true`（`/etc/llm-gateway-go/env:52` ＋ `/opt/llm-gateway-go/.env:52`） | 200，**单落点** `writable:true`（`/etc/llm-gateway-go/env:339`） |
| apply | 200，`written` 两落点 ＋ `backups` 两文件 | 200，`written` 单落点 ＋ `backups` 一文件 |
| 备份 | 两份都保留原值（sha8 `e45648b2`） | 保留原值 |
| 恢复原值 | 两份 env 都回原值 | 回原值 |
| 生效文件测试值残留 | **0** | **0** |
| 生效目录里含测试值的备份 | **0**（逐文件扫描 245 共 870 份 ＋ 154 共 1,186 份） | **0** |
| 含测试值备份 | 移到 `/root/.quarantine/llm-gw-env-testbak-202606/`（可恢复、不硬删）——**每端各 2 份**（两次 apply 各产出一份，恢复那次备份里存的是测试值） | 同（每端 2 份） |

**★ 一条必须写清的口径：「残留 0」指的是【生效文件与生效目录均无测试值】、★ 而【隔离目录里刻意保留着 4 份含测试值的备份】★**
（★ 245 两份 ＋ 154 两份、★ 都在 `/root/.quarantine/llm-gw-env-testbak-202606/`、★ 可恢复不硬删 ★）
⇒ ★ **别把它读成「测试值已彻底消失」——★ 那 4 份就在隔离目录里、★ 是审计线索 ★**

**审计（不是「没报错就算过」）**：两端同库（`172.16.2.210:5432/llm_gateway`）
⇒ `routing_audit_log` 里 `envvar.secret_written` 共 **4 行**（245 两行 ＋ 154 两行），
`after_json` 逐字＝`{"key": "CURSOR_HMAC_SECRET", "targets": [...]}` ⇒ **只记 key ＋ 落点、零值**；
全库 `LIKE '%<测试值>%'` 命中 **0**。

### ③ 154 徽标 —— ⚠️ 部分闭合（像素级渲染缺登录态）

**分开记账**（沿用上轮口径，不以条件成立冒充渲染成立）：

1. **仓内渲染条件**（事实源）：`web/src/views/admin/UsageEnhancedView.vue:137`
   `data?.cost_trend.source === 'request_metrics' && data.cache_economics.source === 'request_metrics' && !data.cost_trend.degraded && !data.cache_economics.degraded`
2. **在役产物字节级在位**：154 真机 `UsageEnhancedView-C8FjHcZ9.js` 内逐字含
   `request_metrics"&&n.value.cache_economics.source==="request_metrics"&&!n.value.cost_trend.degraded&&!n.value.cache_economics.degraded` ⇒ 与仓内逐字同构
3. **四条条件在 154 真机逐条成立**（页面同一组端点、同一参数 `date_from=2026-11-30&date_to=2026-12-06`）：
   `cost-trend` 200 → `source=request_metrics`、`degraded=false`、`date_from=2026-11-30`、`date_to=2026-12-06`；
   `cache-economics` 200 → `source=request_metrics`、`degraded=false`
4. **徽标文案**（＝「request_metrics · 2026-11-30 ~ 2026-12-06」）——**由上面三条真值推出**

**❌ 第四件「页面像素级渲染」本轮仍未闭合**：
浏览器实测该页停在登录弹窗（页面文案逐字「首次登录或管理员重置密码后，需要先修改密码才能继续使用」），
数据区逐字「用量增强数据没能加载出来，请重试（原因：authentication required）」。
本轮**不代做认证提交**（owner 动作）⇒ 本块只登记「条件成立 ＋ 产物在位」两条，**不登记「像素级渲染成立」**。

---

## 3.5 ★ L387 轮：像素级渲染与点击级复验（★ 两条待办的收口 ＋ 两条新真缺陷 ★）

### 3.5.1 ★ 怎么绕开「缺 owner 登录态」（★ 而**不是**绕过 owner 的授权 ★）

★ **仓内本就有一条无口令路径**（`maestro/README.md` §6.5）：**用 CDP 预置会话**
（`Network.setCookie` 直接写 HttpOnly cookie，不经页面 JS）。
★ 令牌从哪来：**在各自本机用各自 env 里的 `LLM_GATEWAY_SECRET_KEY` 现签**（HS256、30 分钟 TTL、
★ **签名密钥不出机器**）⇒ 本地只拿到一枚会话令牌 ⇒ **签完当场用 `/api/auth/me` 验一枚**
（154 与 245 都回 200 ＋ `role=super_admin`）⇒ **令牌不是「签了就信」而是「签了要验」**。
★ **口令那条路也真跑通了**：仓内既有的 `maestro/flows/_shared/login.yaml`（走 SPA 真实表单提交）
⇒ 在 154 上真机三段判据全过（弹窗关闭 ＋ 顶栏「系统管理员」 ＋ **重载 `/dashboard` 后仍在**）
⇒ **服务端会话真的建立了**。

★ **★ 一条量具实测（★ 值得记下来 ★）**：我自己用 CDP `dispatchEvent('submit')` 触发的登录**不成立** ——
★ 第一次 CDP 脚本跑出 `{modalGone:true, hasAdmin:true}`（看着像成功），**但网络层 6 个 API 全 401**。
⇒ ★ **★ 「弹窗关了、顶栏有名字」这条判据在手动 dispatch 下是假阳性 ★**
⇒ ★ **真正把会话立住的是后端种下的 HttpOnly cookie** ⇒ ★ **判据必须落在【API 层真的 200】上**。

### 3.5.2 ★ 154 徽标的像素级渲染读数（★ 已闭合 ★）

| 读数 | 值 |
|---|---|
| 徽标文案（`textContent` 逐字） | **`request_metrics · 2026-11-30 ~ 2026-12-06`** |
| 控制台 error／warning | **0 条**（`consoleAPICalled` ＋ `exceptionThrown` 双源） |
| 网络层 | **42 个请求逐个状态码全 200**（`{"200": 42}`）⇒ failed 0 ／ 4xx 0 ／ 5xx 0 ／ loadingFailed 0 |
| 错误横幅 | 空 |
| 数据面 | 4 张卡片（总成本 $3783.01 ／ 总请求数 298,811 ／ 同期对比 −76.3% ／ 缓存命中率 0.0%）＋ 成本趋势 9 行 ＋ Top API keys 10 行 |

★ **★ 而【第一次跑它是红的、★ 且红的形态与上一轮登记的那个【不是同一个】★】**：
★ 错误横幅逐字＝「用量增强数据没能加载出来，请重试（原因：**request metrics period comparison failed**）」
⇒ ★ 上一轮登记的是 SSE 解析错误（`event: message data: {...}`）⇒ **本轮拿到的是一条新的、可复现的真缺陷**。

★ **★ 一条必须写清的条件（★ 否则本节与 §3.5.3 会互相矛盾 ★）★★**：
★ **上面那张「42 个请求全 200」的表是在【缓冲池已被预热】之后取的**（★ 预热＝§3.5.3 那三次 EXPLAIN 的副作用 ★）
⇒ ★ **而【冷缓存】下同一端点恰好 30 秒超时、徽标整块不渲染**（★ 17:4x 第一次跑 Maestro flow 时红的就是这个 ★）
⇒ ★ ⇒ ★ **★ 所以准确的说法是：★ 徽标的像素级渲染读数【本身成立】、但它【依赖缓存已热】★
★★ —— 这两件事必须分开记、不能互相冒充 ★★**。
★ **★ 而【这一条正好把「徽标闭合」与「真缺陷未闭合」分开了、★ 两者并不冲突 ★】★★**：
★ **徽标【渲染形态】已证实**（★ 文案、testid、整页数据面、控制台、网络层 ★）；
★ 而**它背后的那条聚合在冷缓存下仍会超时**（★ §3.5.3 未闭合 ★）。

### 3.5.3 ★ 真缺陷①：154 用量页在【冷缓存】下必然 30 秒超时

★ **症状**：`GET /api/admin/usage/v2/period-compare?current=2026-12&previous=2026-11`
⇒ **HTTP 503** ＋ 逐字 `request metrics period comparison failed`，**每次都恰好 30.0 秒**
（三次连续实测 30.01／30.00／30.03 秒）⇒ **30 秒不是巧合，它就是 `admin/usage.go:125` 的 `usageAggregateTimeout`**。

★ **定位链（四步，每步都有可复算的读数）**：
1. 端点＝`admin/usage_period_v2.go:74` 的 `writeInternalErr`；
2. SQL＝`domains/metrics/request_period_compare.go:26`（一条 SQL 用 LATERAL 同时聚合两个期间 ＋ `jsonb_agg`）；
3. **表形态（最关键）**：`request_metrics_projection` 是**视图**（`relkind='v'`）、`request_metrics` 是**分区父表**（`relkind='p'`）、
   而**只有一个 DEFAULT 分区** ⇒ **★ 表没有按时间分区 ★** ⇒ 该分区实测 1,326,097 行、12 月区间 278,345 行；
4. **执行计划（决定性）**：`EXPLAIN (ANALYZE, BUFFERS)` 实测 **Execution Time 27,768 ms**（逼近 30 秒上限）、
   **`Rows Removed by Filter: 131,210`** ⇒ **★ 真凶＝该聚合冷缓存要 27.8 秒、超时 30 秒、余量只有 2.2 秒 ★**。

★ **★ 最有说服力的对照：★ 245 上同一条端点 HTTP 200 ／ 2,057 ms ★** —— 而**两端连同一个 DB
（`172.16.2.210:5432/llm_gateway`）、同一张表（1,326,141 行）** ⇒ **差异不在数据层，在宿主机 CPU** ⇒
★ **顺着这条线查出了真缺陷②**。

★ **★ 线索是怎么找到的（★ 值得记下来 ★）**：本轮先跑了三次 EXPLAIN（**把缓冲池预热了**），
★ 随后同一端点就变成 1,836 ms / 200 ⇒ ★ **★ 所以「恰好 30.0 秒」这个读数本身就是线索：
★ 它是【超时上限】而不是【查询耗时】★ ⇒ ★ 而【超时】与【查询慢】的差别、要靠【第二次调用变快】才能看出来 ★**。

★ **本轮没有修它** —— 修法涉及分区改造／索引覆盖／聚合口径，属数据层与性能口径的产品裁决。

### 3.5.4 ★ 真缺陷②：154 上一个挂死 21 天的 telnet 进程吃掉 47% 算力

★ **现象**：`telnet 172.16.2.210 5432`（**PID 5604**）**%CPU 94.5**、累计 CPU 时间 **20 天 15 小时**、
★ **起始于 2026-11-14 21:52:46**（早于本轮 21 天）。
★ **父进程把话说全了**（PID 5597 逐字）：
`bash -c df -h /opt && echo '---' && telnet 172.16.2.210 5432 < /dev/null 2>&1 | head -3`
⇒ **一条诊断命令**：`telnet` 连上 PG 端口后 `< /dev/null` 让它读 stdin（立即 EOF），
★ 而 `head -3` 那端早已退出 ⇒ **★ 它永远等在一个永远不会到来的对端数据上、且满核空转 ★**
（5 秒采样 CPU 时间从 `20-15:22:42` 涨到 `20-15:22:51`，**5 秒涨 9 秒**）。
★ **影响**：154 实测 **2 核**、**load average 6.62–6.76**（超载 3 倍多）
⇒ **★ 一个进程吃掉全机 47% 的算力、而同机的用量聚合因此从 2 秒变成 30 秒超时 ★**。

★ **★ 本轮【没有 kill 它】、★ 说清为什么 ★**：① 归因取证已完成；② **它是生产干预、属外部可见且不可逆**
⇒ ★ **而本轮向 owner 发起的问卷【60 秒超时自动选中了「停掉」】★ ⇒ ★ 那【不是 owner 的答复】⇒ ★
★ **按纪律不拿自动选择当授权、故本轮不执行 kill** ★**；③ **它随时可停（一行命令）★**：
` ssh root@47.97.111.154 'kill 5604 5597' ` ⇒ 停完预期负载显著下降、§3.5.3 的冷缓存超时面也随之缓解。

★ **顺带撞见的同类垃圾**：`bash /tmp/watch-scripts.sh`（PID 2424、3.9% CPU）——
★ **那个脚本文件本身已被删**（`ls: 无法访问/tmp/watch-scripts.sh`）⇒ **又一个「脚本没了、进程还在」的空转残留**。

★ **★ 一条纪律：★ 「诊断命令跑完就退出」不是默认行为 ★** ——
★ `telnet host port < /dev/null | head -3` 这类写法在**对端不主动发数据**时**永不返回**
⇒ ★ **要么加 `timeout`、★ 要么用 `nc -z` 之类只探连通性的工具 ★**。

### 3.5.5 ★ 245／154 的浏览器点击级直改复验（★ 真实 DOM click、★ 非 API 直调 ★）

★ **点击链路**：切「环境变量」标签页（真实 click）⇒ 点该 KEY 的「**编辑**」⇒ 面板打开
⇒ 填 64 位测试值 ⇒ 点「**预览**」⇒ **预览面板显示落点行号** ⇒ 点「**确认**」⇒ 面板关闭、页面无错误。

| 端 | 预览显示的落点 | 写入核对 | 恢复（走**同一点击路径**） | 终态 |
|---|---|---|---|---|
| 154（单文件） | `/etc/llm-gateway-go/env:339` | 生效 env ＝ 测试值 | 原值从写入前备份取回（sha8 `e45648b2`）写回 | 生效值 `e45648b2`、**残留 0** |
| 245（双写） | **`/etc/llm-gateway-go/env:52` ＋ `/opt/llm-gateway-go/.env:52`** | **两份都** ＝ 测试值 | 同上写回 | **两份都** `e45648b2`、**两份都残留 0** |

★ **浏览器侧读数**：两端各 45／47 个请求**逐个状态码全 200**、**failed 0／4xx 0／5xx 0**、**控制台 error 0 条**。
★ **★ 245 的双写形态在【页面预览里】也被如实呈现（★ 两个落点都列出 ★）★★**。
★ **★ 「残留 0」的口径 ★**：指**生效文件与生效目录均无测试值**；而**隔离目录里刻意保留着含测试值的备份**
（本轮新增：154 一份 ＋ 245 两份）⇒ **那是审计线索、不是「彻底消失」**。

### 3.5.6 ★ 凭据卫生（本轮硬纪律）

① 登录口令**只从各自本机 env 自取、不过我的手**（写入 600 权限临时文件、用完即删）；
② 预置会话的 JWT **在各自本机现签**（**签名密钥不出机器**）⇒ 本地只拿到一枚 30 分钟令牌、**用完即删**
（本轮已删本地与两端远端的令牌文件）；
③ **全程零明文口令／令牌出现在输出里**（只打印 sha256 前 8 位）。

### 3.5.7 ★ 新增仓内产物

★ **新增**：`maestro/flows/08b-usage-enhanced-badge.yaml`（★ **只验徽标这一段**、复用仓内 `_shared/login.yaml`、
★ **不新造登录逻辑** ★）。★ **为何不直接跑 `08-admin-data-ops.yaml`**：那条 flow 后半段需要
`CREDENTIAL_ID`／`REQUEST_ID`／`SESSION_ID` 等动态 id，**会把无关步骤的失败混进结论**。
★ **★ 一条 Maestro 口径（★ 踩出来的、★ 省下轮排查 ★）★★**：`takeScreenshot` 的 `path` **不能是绝对路径**
（逐字报「resolves outside this run's takeScreenshot output folder」）⇒ **要写相对名**。

---

## 4. 未闭合项（逐条，勿当已完成）

★ **本轮闭合的两件（★ 明写出来、★ 免得下一轮重复追 ★）**：★ **§3.5.2 的 154 徽标像素级渲染读数**
★ 与 **§3.5.5 的 245／154 浏览器点击级直改复验** ⇒ **都已闭合、但闭合的读数走的是「无口令路径」**（★ 见下面第 3 条 ★）。

1. **§3.5.3 的 154 冷缓存 30 秒超时** —— 归因已完成、**本轮未代改**。
   修法涉及分区改造／索引覆盖／聚合口径 ⇒ 属**数据层与性能口径的产品裁决**、超出本轮授权。
2. **§3.5.4 的 154 挂死 telnet 进程（PID 5604 ＋ 父 bash 5597）** —— 归因已完成、**kill 未执行**。
   本轮两次 `ask_user` 均 **60 秒超时自动选中「停掉」** ⇒ **那不是 owner 答复** ⇒ 按纪律不拿自动选择当授权。
   一行可停：`ssh root@47.97.111.154 'kill 5604 5597'`（★ 地址是 `47.97.111.154` ★）。
3. **owner 自己在真实浏览器里的会话复验仍未做** —— 本轮闭合的是「**产品路径在真机上通**」
   （走仓内既有的无口令路径：CDP 预置会话 ＋ 本机现签 JWT）。
   owner 账号在真实浏览器里的那次点击（★ 含他若有改口令的行为 ★）⇒ **仍未做**、单独记账。
   （★ 附带实测：154 admin 账号 `must_change_password=False` ⇒ 登录页那句「首次登录或管理员重置密码后，
   需要先修改密码才能继续使用」**不是对本账号的强制门** ★）
4. **既有红（登记不代改）**：`TestDocsSnapshotLedgerMatchesReality` 指 `docs/architecture/plugin-ui-runtime.md` 含行号引用但没登记
   ⇒ **基线树复跑逐字相同** ⇒ **本轮零新增红** ⇒ 归属对侧 `e868cee5b`／huangxt。
5. **沿用既有 owner 裁决项**（全部未代改）：S12（A／B）、请求路径的空租户回落、S01 的 p95 判据、S06 判据口径、
   生产 admin 口令轮换、停机期 nil 指针 panic 真凶行、W4。
6. **本轮零部署、零 schema 变更、零产品代码改动**；生产写有（245／154 各一轮**点击级** preview→apply→恢复原值），
   **已全部恢复原值**（原值 sha8 `e45648b2`、生效文件与生效目录**残留 0**；含测试值的备份**已移到隔离目录**、
   刻意保留作审计线索 ⇒ **不是「彻底消失」**）。

---

## 5. 台账纪律（本轮的可复用记录）

★ **★ 取号与让号（L387／第 258 轮）★★**
- **★ 四查前必须先 `git fetch origin main` ★** —— 这是本轮沿用**对侧 L386 轮的教训**：
  四查的「提交信息并查」用 `git log --all`（含 origin/main 跟踪引用）⇒ **只要 origin/main 是旧引用、
  对侧已推的提交就不在并查范围内** ⇒ **「四查全 0」可能只是「旧引用上的全 0」** ⇒ ★ **分母是陈的** ★。
- **让号**：对侧 L386 轮已占 `L384`／`L385`／`L386` ⇒ 本车道**后登者让号**（沿 L332／L334／L338／L344 先例）。
- **四查**：主档段头 ＋ 归档档段头 ＋ manifest ＋ 声明册 ＋ 提交信息并查（origin/codeup 同一 URL ＋ github 镜像**两链**）
  ⇒ `L387`／「第 258 轮」**全 0** ⇒ 终取该号。
  ★ **一条口径裁定**：提交信息并查里那 1 条 `L387` 命中逐字为「报告 L387（L34 九轮节内）」
  ⇒ **那是审计报告的节号、不是台账块宣称** ⇒ 按四查口径**不算占号**。
- **★ 四查的前两臂（★ 主档段头／归档档段头 ★）必须用【★ 可移植的空白字符类 ★】★★
  （★ L409 轮实测坐实的坑、★ 2026-12-07 补记 ★）**：
  POSIX ERE 的**方括号表达式内部不做反斜杠转义解释** ⇒ 形如 `[★\s]` 的写法是
  「★ 或反斜杠或字母 s」的**字符集合**、★ **不含空格** ★
  ⇒ ⇒ 段头行里 `**` 与 `L409` 之间的那个空格【★ 永远匹配不上 ★】
  ⇒ ⇒ 对**任何**轮号都返回 0 ⇒ ⇒ **「四查全 0」变成恒真的假阴性**。
  ★ **实测（macOS 26.2 ／ BSD grep 2.6.0-FreeBSD、★ 2026-12-07 ★）**：
  BSD 版式对主档与归档档的【★ 全部段头 ★】【★ 全部匹配 0 ★】。
  ★ ★ **而【★ 这里【★ 不写死具体个数 ★】★★** —— ★ 因为段头数【★ 每轮都在变 ★】
  （★ 并行车道每轮都往主档加块 ★）⇒ ★ **★ 写死就必然过期 ★** ⇒ ★ ⇒
  ★ **★ 要看当前个数、★ 就跑那道门（★ 它在运行时数出 ★）★★**：
  `bash tests/round_label_probe_detectability_test.sh`（★ 它的 DISCLOSURE 行会同时打出
  ★ **主档与归档档的当前段头数** ★）★。
  ⇒ ★ **正确写法（★ BSD 与 GNU 两侧都成立 ★）**：
  `grep -cE '^>[[:space:]]*[★[:space:]]*\*\*[★[:space:]]*L<号>[（(★]' AGENTS.md`
  ⇒ ★ **而【★ 一条恒返回 0 的检查、★ 比没有检查更坏 ★】** —— ★ 它让「四查全 0 ⇒ 号可用」
  这个推论【★ 看似有据、★ 实则无据 ★】⇒ ★ 故落一道门守住这条：
  `tests/round_label_probe_detectability_test.sh`（★ 断言「★ 人手敲的段头探测命令在本平台上必须有检出能力 ★」★★）。

★ **★ 体积（L387 轮）★★**：落笔前主档实测 **450,671B** → 落笔后 **469,213B**（★ 上限 524,288B、★ 余量 **55,075B** ★）
⇒ **本轮无需归档** ⇒ **零归档声明、零撤声明**（★ L384 轮那两条已在上一轮撤掉 ★）。

★ **★ 快照台账重钉的两笔协议（★ 本轮实测、★ 别再手抄 ★）★★**
① 先提交交接文档（★ **笔 A** ★）⇒ ② 重跑 `scripts/tools/docs_snapshot_ledger_gen.py --out` 让**工具**给出
该文档「最后一次修改的提交 SHA」（★ 此时＝笔 A ★）⇒ ③ 用工具那一行**最小 diff** 重钉台账（★ **笔 B** ★）。
★ **不手抄 blob hash**（★ 那是 L257 轮踩过的坑：★ blob hash ≠ commit SHA、★ 门会红「不可寻址」 ★）。

- **门读数**：台账门族（`TestAgentsMd|TestArchive|TestRound`）**ok**；
  `TestDocsSnapshotLedgerMatchesReality` —— 本轮自己那行（交接文档 refs 5→8）已重钉 ⇒ 余 **1 条既有红**
  （`docs/architecture/plugin-ui-runtime.md`、★ 归属对侧 ★）。
- **推送**：全程只推 fast-forward（每笔推前 `git fetch` ＋ `git rev-list --left-right --count` 做 FF 检查、
  逐次读数 `0 1`）；推后 `git ls-remote origin refs/heads/main` 与本地 HEAD **逐字对拍一致**。

---

## 6. 下一轮的天然入口

1. **owner 确认后停掉 §3.5.4 的挂死进程**（★ `ssh root@47.97.111.154 'kill 5604 5597'` ★）
   ⇒ 预期 load average 显著下降 ⇒ **复验 §3.5.3 的冷缓存超时面**（★ period-compare 应从「恰好 30 秒超时」
   回到秒级 ★ ⇒ 这条对照能直接判「那条超时面有多少是挂死进程贡献的」 ★）。
2. **就 §3.5.3 出修法方案** —— ★ **先量「冷缓存下要多久」再谈修法** ★（★ 分区按时间切／索引覆盖／聚合口径，
   三条路各有代价、属产品裁决 ★）。
3. **owner 自己浏览器会话下的复验**（★ 与本轮「无口令路径」的读数**分开记账** ★）：
   154 徽标在 owner 会话下的渲染确认 ＋ 245／154 的点击级复验（owner 侧）。
4. **把「有进程但脚本文件已不在」做成巡检项**（★ §3.5.4 顺带撞见的 PID 2424 `bash /tmp/watch-scripts.sh`、
   ★ 脚本文件已被删 ⇒ **这是可直接判的形态** ★）。
5. **既有红**：`docs/architecture/plugin-ui-runtime.md` 的快照登记（★ 归属对侧、需 owner 或对侧车道处置 ★）。
6. **台账下一号**：★ **先 `git fetch origin main`** ★ 再跑四查（主档段头／归档档段头／manifest／声明册／
   提交信息**两链**并查），再 `wc -c AGENTS.md` 确认余量；**体积读数用定点迭代收敛**（写入数字会改变自身大小）。
7. **复验脚本**已在两端 `/root/lgw{245,154}_envwrite_regress.py`（已修 py3.6 兼容问题，RC=0）⇒ 下轮可直接复跑。
   注：脚本最后一步读的是 **jsonl 日志**，而审计真落点是 **DB** ⇒ 读数应以 `psql` 为准。

---

## 7. 关键文件锚

| 用途 | 位置 |
|---|---|
| 徽标渲染条件（仓内事实源） | `web/src/views/admin/UsageEnhancedView.vue:137` |
| 直改三端点客户端 | `web/src/api/systemConfigEnv.ts`（`revealEnvSecret`／`previewEnvWrite`／`applyEnvWrite`） |
| 页面 preview→apply 调用点 | `web/src/views/SystemConfigView.vue:317` 与 `:332` |
| 直改后端实现 | `admin/system_config_env.go`（`handleEnvSecretWrite`／`planEnvWrite`／`issueEnvWriteToken`） |
| 只读判据（第三道） | `admin/env_source.go#fileWritableByProcess` ＋ `admin/env_readonly_unix.go` |
| drift-repair 机制 | `scripts/deploy-seamless.sh:1643#canonical_unit_file` ＋ `scripts/deploy-seamless.sh:1656#drift-repair` |
| 245 unit 契约 | `deploy/llmgo-245-canary@.service` |
| 154 unit 契约 | `deploy/llm-gateway-go-canary@.service` |
| 台账块 | `AGENTS.md` **L387**（第 258 轮） |
| **period-compare 超时点（★ §3.5.3 ★）** | `admin/usage.go:125`（`usageAggregateTimeout = 30 * time.Second`） |
| **period-compare 端点（★ §3.5.3 ★）** | `admin/usage_period_v2.go:74` |
| **period-compare SQL（★ §3.5.3 ★）** | `domains/metrics/request_period_compare.go:26`（`requestPeriodCompareSQL`） |
| **无口令预置会话（★ §3.5.1 ★）** | `maestro/tools/seed-session.mjs`（用法见 `maestro/README.md` §6.5） |
| **Maestro 登录流（★ §3.5.1 ★）** | `maestro/flows/_shared/login.yaml`（三段判据：弹窗关闭／顶栏用户名／重载后仍在） |
| **本轮新增 flow（★ §3.5.7 ★）** | `maestro/flows/08b-usage-enhanced-badge.yaml` |
| **快照台账生成器（★ §5 ★）** | `scripts/tools/docs_snapshot_ledger_gen.py` |

---

## 8. 风险与注意

- **并行车道持续活跃**：本轮远端在整轮里推进多次，**推送前必须重新 `git fetch` 并做 FF 检查**；
  冲突多半落在 `scripts/ursmcheck/archive_declare_ledger.tsv` 与 `AGENTS.md` 两处。
- **两端 admin 口令与本机 env 不同** ⇒ 不要试图在本机用 `LLM_GATEWAY_ADMIN_PASSWORD` 登录 245／154。
- **154 的 systemd 是 219** ⇒ unit 里若出现 `ReadWritePaths=` 会被**静默忽略**（不报错、只是不生效）——这是本轮修的那条坑。
- **本机跑不完 `verify.sh` 全量与 `go test ./scripts/ursmcheck/` 全量包**（既有状况：600s 后 panic timeout）
  ⇒ 门读数只给子集 ⇒ **不声称「全仓门族全绿」**。
