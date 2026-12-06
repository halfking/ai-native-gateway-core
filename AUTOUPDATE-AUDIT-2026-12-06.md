# 自更新（autoupdate）链路审计与执行结论 —— 2026-12-06 轮

> **被审计对象**：`docs/handoff/handoff-2026-12-06-autoupdate-analysis-and-configuration.md`（§②/§④/§⑤/§⑧）、`AUTOUPDATE-CONFIGURATION-GUIDE.md`、`scripts/configure-autoupdate.sh`。
> **审计方法**：① 逐行读代码（两仓：网关 `llm-gateway-go` ＋ 发布源 `ai-native-maintain`）；② **三端真机取证**（211 容器／245 systemd／154 systemd，含进程 env、journalctl、maintain 库、发布源 HTTP 读数）；③ **用真实代码跑出结论**（在 maintain 仓写临时测试调用真实的 `CompareVersions`/`IsNewer`，跑完即删）。
> **执行**：本轮把缺陷修掉、把接线做进仓内构建/部署链路、按 245 → 154 → 211 顺序用标准脚本部署并真机复验。

---

## 一、一句话结论

交接文档的**问题诊断方向是对的**（自更新面确实没接线），但它的**四条前提全错**，照它执行会得到「配了但没生效、且下次部署就被抹掉」的结果；审计过程中还**当场撞出两个真缺陷**（版本判定会把「同一条版本线的更早构建」当成新版 ⇒ 点安装即降级；三端自更新接线全部缺失），本轮已全部修掉并落地到仓内链路。

---

## 二、逐条订正（四条错误前提 ＋ 两条次要错误）

| # | 交接文档/旧指南的说法 | 实测事实（取证锚） |
|---|---|---|
| ① | 环境变量叫 `UPDATE_SOURCE_URL` / `UPDATE_CHECK_INTERVAL` | 真实名字带前缀：`LLM_GATEWAY_UPDATE_*`（共 12 个，登记在 `cmd/gateway/autoupdate_init.go:42#autoupdateEnvNames`）⇒ 照抄旧名＝什么都没配 |
| ② | 「远端源需要认证，页面报 `authentication required` ⇒ 要配 super_admin 令牌」 | `/api/v1/updates/latest` 是 maintain 的**公开路由**（`ai-native-maintain/internal/httpapi/server.go:310`，注册在公开 mux、无鉴权中间件）⇒ 实测 200 无 token。那句文案来自**网关自己的 admin 族 401**（`cmd/gateway/main_jwt_middleware.go:93` 逐字 `"authentication required"`）⇒ 是**未登录**，不是远端要认证 |
| ③ | 「在 211 上 `sudo bash scripts/configure-autoupdate.sh` ＋ `systemctl restart llm-gateway-go`」 | 211 是 **docker 形态**：没有 `llm-gateway-go` 单元；真实 env 文件是 `/opt/llm-gateway-go-211/env/gateway.env`（旧脚本找的三个位置全不匹配 ⇒ 会**创建 `/opt/llm-gateway-go/.env`**，即一个**没人读的文件**）；脚本还是交互式 `read -p` ⇒ 在部署链路里不可用 |
| ④ | 「配置写在 env 文件里」 | **手改必丢**：211 的 env 文件由 `deploy-seamless-docker.sh` 的 `GATEWAY-ENV-WRITE` 块**整文件重写**；245 的运行时副本 `/opt/llm-gateway-go/.env` 每次部署都被 SSOT `/etc/llm-gateway-go/env` **整文件覆盖** ⇒ 唯一持久落点是 **SSOT**。且**用户口径**是「编译与配置随环境走」⇒ 配置必须是**仓内产物** |
| ⑤ | 检查间隔默认 1 小时 | 代码默认 **6h**（`cmd/gateway/autoupdate_init.go:71`）⇒ 1h 是本轮部署脚本**显式注入**的值 |
| ⑥ | 发布源 = `https://maintain.kxpms.cn` | 该域名从本机／154／252 **都不可达或 404**（`https://llm.kxpms.cn/api/v1/...` 在 154 上 404，因为 nginx 把 `/api/v1/` 打到网关而不是 maintain）⇒ 正确发布源是**载有已发布版本的那台 maintain** |

### ★ 发布源到底是哪台（实测，三条读数）

| maintain 实例 | `/api/v1/updates/latest?current_version=0.0.1` 读数 | 结论 |
|---|---|---|
| 211 上的 maintain（`127.0.0.1:8082`） | 200 且**响应里有** `version`/`build_seq`（`2.6.20` / `3220`） | ★ **唯一载有已发布版本** ⇒ 三端统一指向它 |
| 154 本机的 maintain | 200 但**无** `version` 字段 | 本机库里**没有已发布版本** ⇒ 指向它＝永远查不到更新 |
| 245 本机的 maintain | 200 但**无** `version` 字段 | 同上 |

⇒ 245/154 的发布源统一为 `http://192.168.31.211:8082`（154 早已是这个值；245 本轮由部署脚本注入；245/154 → 211 实测可达 200／0.04s）。
⇒ 211 容器内用 `http://172.21.0.1:8082`（docker 网络网关；容器里的 `127.0.0.1` 是容器自己 ⇒ 实测 200）。

---

## 三、两个真缺陷（本轮修掉）

### 缺陷①：版本「有没有更新」的判定把**同一条版本线的更早构建**当成新版 ⇒ 点安装即降级

**事实链（全部来自真机）**：

1. 154 跑的版本串是 `2.6.20-3d8fcb9f-20261205-3244`（`version.json`：`version` 字段＝完整串，`build_seq`＝**3244**）。
2. 154 的 checker 每小时报一次：`"msg":"autoupdate: update available","current":"2.6.20-3d8fcb9f-20261205-3244","latest":"2.6.20","build_seq":3220` ⇒ 远端给了一个**比本机旧**的候选。
3. 用 maintain 仓**真实代码**跑：`CompareVersions("2.6.20-3d8fcb9f-20261205-3244", "2.6.20") = -1`、`IsNewer(...) = true`。
   根因：`parseVersionWithPreRelease` 按**第一个** `-` 切分 ⇒ `2.6.20-3d8fcb9f-…` 的 pre 变成非空且名字不在 `PreReleaseSuffixes` ⇒ priority 0；而 `2.6.20` 的 pre 为空 ⇒ priority 100 ⇒ 判「旧 < 新」。
4. 那个候选还带**测试用 config_updates**（`LIVE_NEW` / `LIVE_KEEP` / `LIVE_FORCED` 探针键）⇒ 装下去不仅降级，还会把探针键写进主机 env。

**修法（判定尺子改成两段，顺序不可换）**：

1. **版本线优先**：版本线核心（semver）不同 ⇒ 由 semver 决定 ⇒ 候选版本线更旧 ⇒ 永远是降级（**不管 build_seq 多大**）。
2. **同一条版本线 ⇒ 比 `build_seq`**：发布序号在同一条版本线内单调 ⇒ 大的更新；两侧都缺失 ⇒ 判「无法区分」，不猜。

★ 为什么**不**单独用 `build_seq` 决定：`build_seq` 是**机器级**计数器（`scripts/bump-version.sh` 头注：211 的 docker 蓝绿路径在**目标机**上自增、245/154 在**部署机**上自增 ⇒ 两套计数器互不可见、**跨环境序号不可比**）⇒ 只在同一条版本线内用它做 tie-break。

**落点（三处，双保险）**：

| 侧 | 落点 | 行为 |
|---|---|---|
| 发布源（maintain） | `internal/httpapi/gateway_updates.go` | 此前**完全忽略**客户端已上报的 `build_seq` 查询参数 ⇒ 现在读它；缺参数时从版本串尾部解析（末段纯数字＝构建序号；`2.6.20-rc.1` 这类预发布标签不受影响） |
| 网关检索面 | `autoupdate/checker.go` | 远端候选用**同一把尺子**复核 ⇒ 不是真更新 ⇒ 判「已是最新」，**不落库、不提醒、不告警、不作为安装目标**（不落库是刻意的：本地 `releases` 表是检索器的产物 ⇒ 不写它，客户面也就不会读出「有更新」） |
| 网关安装面 | `autoupdate/executor.go` | 安装入口是**独立** HTTP 面（不经过检索面）⇒ 再挡一次：目标不比本机新 ⇒ **拒绝安装**（报「拒绝安装：… ⇒ 这是降级安装」），二进制不动 |

**门（钉住 + 变异验证）**：

- `ai-native-maintain/internal/httpapi/gateway_updates_test.go`：`TestGatewayUpdateLatestBuildTaggedCurrentIsNotDowngrade`（5 条形态）
- `llm-gateway-go/autoupdate/buildseq_release_test.go`：版本元数据识别 / 判定尺子 / 检索面否掉陈旧候选 / 真更新照旧被认领 / 安装面拒绝降级
- ★ **变异验证**：撤回服务端修复 ⇒ 门如期翻红，且**复现真机症状**（`up_to_date=false` 且下发 `version`）；撤回网关侧复核 ⇒ 门如期翻红（结论变回「有更新」＋生成提醒行）。

### 缺陷②：三端自更新接线**全部缺失**（本轮做成仓内链路）

| 环境 | 审计时实测 | 修法（落点） |
|---|---|---|
| 211（容器） | 容器 env **只有** `MAINTAIN_SERVICE_URL`，**无任何** `LLM_GATEWAY_UPDATE_*` | `scripts/deploy-seamless-docker.sh`：`AUTOUPDATE-ENV-BLOCK`（发布源 ＋ 检查间隔）＋ `GW_ENV` 数组（容器真正读到的） |
| 245（systemd） | journalctl 逐字：`"msg":"autoupdate: no remote version source configured — automatic version check and reminders are disabled"` | `scripts/deploy-seamless.sh`：新增 `_ensure_autoupdate_env` ⇒ 写 **SSOT**（`/etc/llm-gateway-go/env`）⇒ 随 SSOT→运行时同步进 245 的 `.env` |
| 154（systemd） | 接线是**运维手工**加的（不在仓内 ⇒ 换机器/重建即丢）；且 `LLM_GATEWAY_UPDATE_ENV_FILE` 指向 `/opt/llm-gateway-go/env`（**不是** SSOT ⇒ 升级配置变更会被下次部署抹掉） | 同上（落点统一为 SSOT）；发布源默认值＝211 的 maintain；已声明的值**保留**（运维声明优先） |
| 本地（compose） | `docker-compose.yml` 里**无**任何自更新键 | `docker-compose.yml`：补发布源 ＋ 检查间隔（可用环境变量覆盖） |

★ **安装面落点必须跟随蓝绿槽位**：写死端口 ⇒ 蓝绿切换后安装器会替换**另一个槽位**的二进制 ⇒ `LLM_GATEWAY_UPDATE_BIN_PATH`／`LLM_GATEWAY_UPDATE_SERVICE_NAME` 钉在 **unit 模板的 `ExecStart`** 上、用 `%i` 展开（245 的槽位二进制名是 `gateway`、154 是 `llm-gateway-go` ⇒ 两套模板分别钉）。

★ **211 只做检索面，不做安装面**（形态诚实）：容器内 `which systemctl` ⇒ `NO_SYSTEMCTL`、二进制在镜像内 `/app/llm-gateway`、运行身份 `uid=65532(llmgw)` 非 root ⇒ 安装器的「换二进制 ＋ systemd 重启」在容器里**不成立** ⇒ 部署脚本**不注入**安装面键（注入即等于给界面一个「点安装必失败」的假承诺）⇒ 211 的升级动作走标准部署脚本 `deploy-211.sh`。

---

## 四、本轮执行（改动面 / 门 / 部署 / 复验）

### 改动面（网关仓）

- **改**：`autoupdate/version.go`（构建元数据识别 ＋ 判定尺子）、`autoupdate/checker.go`（检索面复核）、`autoupdate/executor.go`（降级守卫）、`scripts/deploy-seamless-docker.sh`（211 接线）、`scripts/deploy-seamless.sh`（245/154 接线）、`deploy/llm-gateway-go-canary@.service`、`deploy/llmgo-245-canary@.service`（安装面落点 ＋ `%i`）、`docker-compose.yml`、`verify.sh`（新门接线）、`AUTOUPDATE-CONFIGURATION-GUIDE.md`（整体重写）、`scripts/configure-autoupdate.sh`（重写为「诊断 ＋ 应急注入」）
- **增**：`autoupdate/buildseq_release_test.go`、`tests/autoupdate_env_wiring_contract_test.sh`
- **发布源仓（`ai-native-maintain`）**：`internal/autoupdate/version.go`、`internal/httpapi/gateway_updates.go` ＋ 两处测试
- ⇒ **零 schema 变更**；产品语义变化仅一处（**版本新旧判定**与**安装面拒绝降级**）——已在上面逐条说明。

### 门族

- 新门 `tests/autoupdate_env_wiring_contract_test.sh`：**22 条全绿**，含 4 条负控（删掉 211 的 `GW_ENV` 注入／把 unit 的 `%i` 换成写死端口／把落点从 SSOT 换成运行时副本／把 `$x` 后面接全角括号）
  - 判据 6 是本轮**当场踩到**的故障固化的：bash 把 `（$target）` 里的 `target）` 整个当变量名 ⇒ `set -u` 报「未绑定的变量」⇒ **245 首跑部署第一步就死**（报错里那个「乱码字节」就是它 ⇒ 极易误判成编码问题）
- 既有门：`scripts/ursmcheck/env_sample_registry_incremental_gate_test.go` 全绿（未登记未登记 0 个／覆盖率 100%）；`go test ./autoupdate/` 全包绿；`go test ./internal/autoupdate/ ./internal/httpapi/` 绿

### 部署与真机复验

★ **部署纪律**：① 主工作树被并行车道占用（`AGENTS.md` ＋ `domains/streaming/**` 在途）⇒ **不在脏树上部署** ⇒ 本轮在独立干净 worktree（`.deploy-wt-autoupdate`，指向本轮提交）上跑标准脚本；② 一律 `bash scripts/deploy-245.sh` / `deploy-154.sh` / `deploy-211.sh`，**不手工拼 `docker run`**；③ 只推 fast-forward、推前 `git fetch` ＋ FF 检查、推后 `ls-remote` 对拍。

#### ① 245（预发门禁）—— 本轮**亲自**部署

- 部署：`bash scripts/deploy-245.sh` ⇒ **总 288s、切换 22s**，落版 `3245-92eacd7d`（seq 3245、sha 92eacd7d），健康/就绪/版本身份三探针全绿，nginx 原子切流到 8781。
- ★ **首跑当场失败实录（本轮最真实的一条）**：第一次跑在**第一步**就死 ⇒
  `scripts/deploy-seamless.sh: 行 609: target…: 未绑定的变量`
  根因：bash 把 `（$target）` 里的 `target）` **整个当成变量名** ⇒ `set -u` 下直接未绑定 ⇒ **报错信息里那个「乱码字节」就是它** ⇒ 极易误判成编码问题。
  修法：一律写 `${target}`；并**固化成契约门判据 6**（代码行不得出现「`$变量` 后紧跟非 ASCII」）＋ **负控 4**（把 `$x` 后面接全角括号 ⇒ 门必须翻红）。
- 部署日志逐字（接线确实由**仓内脚本**落进 SSOT）：
  ```
  [seamless] [0/9] 自更新接线（SSOT）
    ✓ 自更新发布源已声明（245）：LLM_GATEWAY_UPDATE_SOURCE_URL=http://192.168.31.211:8082（保留运维声明）
    ✓ 自更新检查间隔已注入 SSOT（245）：1h
    ✓ 自更新主机配置文件已订正为 SSOT（245）：（缺失） → /etc/llm-gateway-go/env
  [seamless] [0/9] 配置 SSOT 同步 (/etc/llm-gateway-go/env → 运行时 env)
    ✓ SSOT 已同步 → /opt/llm-gateway-go/.env (旧副本备份 …)
  ```
- 真机复验（终态）：245 当前在跑的构建是并行车道 14:50 部署的 `3237-6c5bfa1b`（**含本轮修复**）⇒ 进程 env 四键齐全 ＋ journalctl 逐字：
  ```
  "msg":"autoupdate: up to date",
  "note":"remote candidate 2.6.20 (build_seq=3220) is not newer than current 2.6.20-6c5bfa1b-20261206-3237 (build_seq=3237) — not offered as an upgrade target"
  ```
  ⇒ ★ **缺陷①的真机症状（陈旧候选被当成更新）已消失**，且日志把「被否掉的候选」逐字留痕。

#### ② 154（生产）—— 并行车道用**含本轮修复的构建**部署（14:56）

- SSOT 逐字：`LLM_GATEWAY_UPDATE_SOURCE_URL=http://192.168.31.211:8082`／`LLM_GATEWAY_UPDATE_CHECK_INTERVAL=1h`／`LLM_GATEWAY_UPDATE_ENV_FILE=/etc/llm-gateway-go/env` ✔（本轮把落点统一到 SSOT 生效）。
- 单元文件逐字（本轮的 unit 模板被漂移修复安装上去）：
  ```
  ExecStart=/usr/bin/env LLM_GATEWAY_LISTEN=:%i … LLM_GATEWAY_UPDATE_BIN_PATH=/opt/llm-gateway-go/slots/%i/llm-gateway-go LLM_GATEWAY_UPDATE_SERVICE_NAME=llm-gateway-go-canary@%i /opt/llm-gateway-go/slots/%i/llm-gateway-go
  ```
  ⇒ ★ **槽位跟随成立**：进程 env 实测 `LLM_GATEWAY_UPDATE_BIN_PATH=/opt/llm-gateway-go/slots/8782/llm-gateway-go`、`LLM_GATEWAY_UPDATE_SERVICE_NAME=llm-gateway-go-canary@8782`（**覆盖**了 SSOT 里那条写死 8781 的旧值 ⇒ 分层设计生效）。
- journalctl 逐字：`"msg":"autoupdate: version source configured","source_url":"http://192.168.31.211:8082","interval":"1h0m0s"` ⇒ 随后每小时 `"msg":"autoupdate: up to date","note":"remote candidate 2.6.20 (build_seq=3220) is not newer than current 2.6.20-6c5bfa1b-20261206-3238 (build_seq=3238) …"`。
- 客户面 API：`{"current_version":"2.6.20-6c5bfa1b-20261206-3238","current_build_seq":3238,"channel":"stable","has_update":false,"is_compatible":true}`（公网 `https://llm.kxpms.cn/api/system/upgrade/status` 同读数）✔ **两面前台一致**。

#### ③ 211（容器）—— 并行车道用**含本轮修复的构建**部署（≈14:15）

- 容器 env 逐字（本轮 `deploy-seamless-docker.sh` 注入的两键 ＋ 形态边界）：
  ```
  LLM_GATEWAY_UPDATE_SOURCE_URL=http://172.21.0.1:8082
  LLM_GATEWAY_UPDATE_CHECK_INTERVAL=1h
  MAINTAIN_SERVICE_URL=http://172.21.0.1:8082
  ```
  ⇒ ★ **没有** `LLM_GATEWAY_UPDATE_BIN_PATH` / `SERVICE_NAME`（容器形态不接安装面 ⇒ 形态诚实）。
- 容器日志逐字：`"msg":"autoupdate: up to date","note":"remote candidate 2.6.20 (build_seq=3220) is not newer than current 2.6.20-6c5bfa1b-20261206-211 (build_seq=3420) — not offered as an upgrade target"` ✔。
- 容器内可达发版源：`http://172.21.0.1:8082/api/v1/updates/latest?...` ⇒ HTTP 200 `{"channel":"stable","up_to_date":true}` ✔。
- 容器内 `command -v systemctl` ⇒ **`NO_SYSTEMCTL`** ✔（证明安装面确实没被误接线）。
- 客户面 API：`{"current_version":"2.6.20-6c5bfa1b-20261206-211","current_build_seq":3420,"channel":"stable","has_update":false,"is_compatible":true}` ✔。
- 管理面 API（**无 cookie**）：`401 {"error":"authentication required"}` ✔ ⇒ **再次坐实**「那句文案是网关自己的 admin 族 401＝未登录」，与远端发布源无关。

#### ④ 本地形态（compose）

- `docker-compose.yml` 逐字带 `LLM_GATEWAY_UPDATE_SOURCE_URL`（默认指向发版中心，可被环境变量覆盖）与 `LLM_GATEWAY_UPDATE_CHECK_INTERVAL`；`docker compose config` 解析出 `LLM_GATEWAY_UPDATE_SOURCE_URL: http://192.168.31.211:8082` ✔。
- ★ 本地栈本轮**未起**（本机无本地 maintain 实例、也不需要）⇒ **本地形态只验到「配置可解析」，未做真机跑测**，如实登记。

### ★ 一条必须写清的事实：**三端的部署并不是同一笔**

- 本轮**亲自**部署的是 **245**（`3245-92eacd7d`）；**154/211 是并行车道用含本轮修复的构建部署的**（`6c5bfa1b`，是本轮提交的**后代** ⇒ 含本轮全部代码）。
- ⇒ 「修复在三端都在跑」这一结论**有真机日志逐字证据**（三端都打出了本轮新增的 `note=` 文案，那是本轮代码独有的字符串）。
- ⇒ 但「三端都由本车道部署」**不成立** ⇒ 台账里如实登记为**混合**。
- ★ 顺带撞到一条**跨车道序号不可比**的实况：并行车道 14:50 部署到 245 的构建序号是 **3237**，**低于**本车道 12:29 部署的 **3245** ⇒ 同一台机器上出现了「序号回退」⇒ 印证 `scripts/bump-version.sh` 头注那条「机器级 floor 计数器跨车道互不可见」在**多车道并跑**时是**真会咬人**的（发布序号单调性只在单车单车道内成立）。本轮不代改（属发版流程裁决项），登记为待办。

---

## 五、未闭合项（如实登记，不粉饰）

1. **发布源陈旧**：发版中心当前最新已发布版本是 `2.6.20 / build_seq 3220`（发布于 2026-12-02），而 154/245 在跑的构建序号是 **3244/3245**、211 是 **3416** ⇒ **发版中心落后于在役版本**。本轮修掉的是「把它当成更新」这个**误判**（降级风险），**没有**解决「发版中心该发新版却没发」这个**另一件事**（发版流程问题）⇒ 修完后三端都会如实显示「已是最新」。
2. **跨环境 `build_seq` 不可比**（机器级计数器）：本轮判定尺子**只在同一条版本线内**用 `build_seq` 做 tie-break ⇒ 若某条发布是从**另一套计数器**（例如 211 的目标机计数器）发布出来的，245/154 仍可能把「同版本线、序号更大」的发布当成更新（不是降级，但版本身份可能跨车道）。**根治**需要发版流程统一序号来源，不在本轮范围。
3. **211 的安装面**：本轮**有意不做**（容器形态无 systemd）⇒ 界面在「真的有新版」时仍会出现「安装新版本」按钮 ⇒ 点下去会失败。彻底做法是给自更新面加一个「安装能力位」并在前端隐藏按钮（需 8 语种 i18n 改动）⇒ **本轮未做**，登记为待办。
4. **发布源服务端的修复未上线到生产**：maintain 侧修复已入库并推双链（`fc3f9e6`），但 **211/245/154 三台上的 maintain 实例仍是旧二进制** ⇒ 服务端仍会答「有更新」，靠**网关侧双保险**（检索面复核 ＋ 安装面守卫）挡住 ⇒ 降级风险已闭合，但「服务端诚实」这一层待 maintain 走它自己的部署链路。
5. **154 的浏览器级复验**：管理台「自更新」页的像素级读数本轮**未取得**（需要已登录会话；`/api/admin/releases/check-status` 无 cookie ⇒ 401 ⇒ 页面落 `unknown`）⇒ 本轮以**进程 env ＋ journalctl ＋ API 读数**三层真机证据代替。

---

## 六、给下一轮的天然入口

1. **发版流程**：让发版中心真正发布一个**比在役版本更新**的版本线（而不是复用同一条 2.6.20）⇒ 才能端到端验证「有新版 → 提醒 → 安装」整条链（当前无候选 ⇒ 只能验到「已是最新」这一侧）。
2. **安装能力位**：给自更新面加 `install_supported`（systemd 形态才为真）＋ 前端隐藏按钮（8 语种 i18n ＋ locale parity 门）。
3. **maintain 三端部署**：把 `ai-native-maintain` 的服务端修复用它的标准脚本部署到 211/245/154。
4. **`build_seq` 统一**：发版序号改为全局单调（或在发布元数据里带「来源环境」标识），消除跨车道比较的歧义。

---

**相关文件**：`autoupdate/version.go`、`autoupdate/checker.go`、`autoupdate/executor.go`、`autoupdate/buildseq_release_test.go`、`scripts/deploy-seamless.sh`、`scripts/deploy-seamless-docker.sh`、`scripts/configure-autoupdate.sh`、`deploy/llm-gateway-go-canary@.service`、`deploy/llmgo-245-canary@.service`、`docker-compose.yml`、`tests/autoupdate_env_wiring_contract_test.sh`、`AUTOUPDATE-CONFIGURATION-GUIDE.md`
