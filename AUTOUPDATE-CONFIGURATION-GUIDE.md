# 自更新（autoupdate）配置与排障指南

> ★ 本文件在 **2026-12-06 自更新审计轮**整体重写：旧版的前提（变量名、发布源、211 的形态、env 落点、鉴权模型）经三端实测**逐条证伪**，继续按旧版操作会写出「没人读的文件」并误判故障。
> 审计过程与逐条订正见 `AUTOUPDATE-AUDIT-2026-12-06.md`。

---

## 0. 一句话现状（2026-12-06 实测基线）

| 环境 | 形态 | 自更新**检索面** | 自更新**安装面** | 发版源 |
|---|---|---|---|---|
| 211 | Docker 容器（`llm-gateway-211-{a,b}`） | ✅ 可用 | ❌ **不成立**（容器内无 systemd、二进制在镜像内、运行身份非 root） | 宿主 maintain `http://172.21.0.1:8082` |
| 245 | systemd 蓝绿（`llmgo-245-canary@8782.service`） | ✅ 可用 | ✅ 可用（槽位跟随） | `http://192.168.31.211:8082` |
| 154 | systemd 蓝绿（`llm-gateway-go-canary@8781.service`） | ✅ 可用 | ✅ 可用（槽位跟随） | `http://192.168.31.211:8082` |
| 本机 | Docker Compose | ✅ 可用 | ❌ 同 211 | `http://192.168.31.211:8082` |

★ **发版源只有一个**：**211 上的 maintain** 载有已发布版本（`maintain.releases` 最新 `2.6.20 / build_seq 3220`）。
245/154 **本机**的 maintain 里**没有任何已发布版本**（实测 `/api/v1/updates/latest?current_version=0.0.1` ⇒ HTTP 200 且响应里**没有** `version` 字段）⇒ 指向本机 maintain 等于永远查不到更新。

★ **不需要令牌**：`/api/v1/updates/latest` 是 maintain 的**公开路由**（`ai-native-maintain/internal/httpapi/server.go:310`，注册在公开 mux 上、无鉴权中间件）⇒ 实测 200。
⇒ **不要**给 `LLM_GATEWAY_UPDATE_SOURCE_TOKEN` 配 super_admin 令牌（旧版指南的建议方向错了，见 §6）。

---

## 1. 正路：接线在**仓内构建/部署链路**里（不要再 SSH 手改 env）

★ 用户口径（本轮硬指令）：**编译与配置随环境走**（本机按环境用 docker 或其它方式构建）⇒ 配置必须是**仓内产物**，否则「在某台机器上手工配置」既不属于构建流程、也留不下痕迹。

| 落点 | 文件 | 管什么 |
|---|---|---|
| 211 / 容器 | `scripts/deploy-seamless-docker.sh`（`AUTOUPDATE-ENV-BLOCK` + `GW_ENV` 数组） | `LLM_GATEWAY_UPDATE_SOURCE_URL`、`LLM_GATEWAY_UPDATE_CHECK_INTERVAL` |
| 245 / 154 / systemd | `scripts/deploy-seamless.sh`（`_ensure_autoupdate_env`） | 同上两个键 **＋ `LLM_GATEWAY_UPDATE_ENV_FILE`**，落点是 **SSOT** `/etc/llm-gateway-go/env` |
| 安装面落点（槽位跟随） | `deploy/llm-gateway-go-canary@.service`、`deploy/llmgo-245-canary@.service` 的 `ExecStart` | `LLM_GATEWAY_UPDATE_BIN_PATH`、`LLM_GATEWAY_UPDATE_SERVICE_NAME`（都用 `%i` ⇒ 跟随蓝绿槽位） |
| 本地容器 | `docker-compose.yml` | `LLM_GATEWAY_UPDATE_SOURCE_URL`、`LLM_GATEWAY_UPDATE_CHECK_INTERVAL` |

### ★ 为什么必须落在这些位置（手改为什么活不下来）

- **211**：env 文件由 `deploy-seamless-docker.sh` 的 `GATEWAY-ENV-WRITE` 块**整文件重写** ⇒ 手改的值**下次部署即丢**。
- **245**：运行时副本 `/opt/llm-gateway-go/.env` 每次部署都被 SSOT `/etc/llm-gateway-go/env` **整文件覆盖** ⇒ 写在副本里的声明**每次部署都会被抹掉** ⇒ **唯一持久位置是 SSOT**。
- **安装面落点必须跟随槽位**：蓝绿切换后活跃端口在 8781/8782 之间交替 ⇒ 写死端口的 `BIN_PATH` 会让安装器去替换**另一个槽位**的二进制 ⇒ 落点钉在 unit 的 `ExecStart` 里、用 `%i` 展开。

### 常规操作

```bash
# 用标准部署脚本（不要手工拼 docker run / 不要 SSH 手改 env）
bash scripts/deploy-211.sh     # 211（macOS 上需 bash ≥ 4：本机 /opt/homebrew/bin/bash）
bash scripts/deploy-245.sh     # 245（预发门禁）
bash scripts/deploy-154.sh     # 154（生产）
```

### 应急与诊断

```bash
# 只读诊断：把「这台机器此刻的接线」和「发布源可达性」读出来（不改任何东西）
sudo bash scripts/configure-autoupdate.sh --check

# 应急注入（**只允许 systemd 形态**；写入 SSOT，不碰运行时副本）
sudo bash scripts/configure-autoupdate.sh --target 245 --apply
sudo bash scripts/configure-autoupdate.sh --target 154 --apply

# 容器形态（211）**拒绝** --apply（exit 3）⇒ 那里没有 systemd 安装面，
#   而且 env 文件每次部署都被整文件重写 ⇒ 只能走 deploy-211.sh。
```

---

## 2. 变量清单（**真实名字**，代码读的就是这些）

登记处：`cmd/gateway/autoupdate_init.go:42#autoupdateEnvNames`（共 12 个）。

| 变量 | 默认值 | 语义 | 谁注入 |
|---|---|---|---|
| `LLM_GATEWAY_UPDATE_SOURCE_URL` | 空（空 ⇒ 回落到 `LICENSE_AUTHORITY_URL`；两者都空 ⇒ **自更新面不启用**） | 发版源根地址（后面自动接 `/api/v1/updates/latest` 与 `/api/v1/updates/manifest`，**路径不可配**） | 部署脚本 |
| `LLM_GATEWAY_UPDATE_CHECK_INTERVAL` | **6h**（代码默认，`autoupdate_init.go:71`） | 周期检索间隔（支持 `1h` / `30m` / 秒数） | 部署脚本（现取 `1h`） |
| `LLM_GATEWAY_UPDATE_BIN_PATH` | `/opt/llm-gateway-go/llm-gateway-go` | 安装器替换的二进制 | **unit 模板**（`slots/%i/…`） |
| `LLM_GATEWAY_UPDATE_SERVICE_NAME` | `llm-gateway-go` | 重启的 systemd 单元 | **unit 模板**（`…@%i`） |
| `LLM_GATEWAY_UPDATE_ENV_FILE` | `<DATA_DIR>/.env` | 升级配置合同写「主机配置变更」的目标文件 | 部署脚本（指向 **SSOT**） |
| `LLM_GATEWAY_UPDATE_BACKUP_DIR` | `/opt/llm-gateway-go/backups` | 安装备份目录 | 默认可用 |
| `LLM_GATEWAY_UPDATE_DATA_DIR` | `/opt/llm-gateway-go` | 数据目录 | 默认可用 |
| `LLM_GATEWAY_UPDATE_DOWNLOAD_DIR` | `/opt/llm-gateway-go/downloads` | 下载目录 | 默认可用 |
| `LLM_GATEWAY_UPDATE_DISABLED` | 空（非真值 ⇒ 启用） | 关闭整个自更新面 | 运维 |
| `LLM_GATEWAY_UPDATE_SOURCE_TOKEN` | 空（空 ⇒ 回落 `~/.kx-gateway/instance_token`） | 访问发布源的 Bearer 令牌 | **不需要**（公开路由） |
| `LLM_GATEWAY_UPDATE_SOURCE_DIR` | 空 | 本机源码构建模式的源码目录 | 可选 |
| `LLM_GATEWAY_UPDATE_ARTIFACT_URL_TEMPLATE` | `https://llm.kxpms.cn/releases/{version}/llm-gateway-go` | 制品地址模板 | 默认可用（检索层优先用 manifest 的票签地址） |

★ **旧版指南写的 `UPDATE_SOURCE_URL` / `UPDATE_CHECK_INTERVAL`（无 `LLM_GATEWAY_` 前缀）是不存在的名字** ⇒ 照抄等于什么都没配。

---

## 3. 版本「有没有更新」的判定尺子（2026-12-06 修掉的缺陷）

部署产物的版本串形态是 `<semver>-<git>-<YYYYMMDD>-<seq>`（例：`2.6.20-3d8fcb9f-20261205-3244`）。
这类后缀是**构建元数据**、不是 semver 的预发布标签。

**旧口径（只比 semver 前缀）**：`2.6.20`（正式版）被判成比 `2.6.20-3d8fcb9f-…-3244` **更新**
⇒ 154（跑 3244）对发布源最新（2.6.20/3220）每小时报一次「有新版」⇒ **点安装就是降级**。

**新口径（两段，顺序不可换）**：

1. **版本线优先**：版本线核心（semver）不同 ⇒ 由 semver 决定 ⇒ 候选的版本线更旧 ⇒ 永远是降级。
2. **同一条版本线 ⇒ 比 `build_seq`**：发布序号在同一条版本线内单调 ⇒ 大的更新；两侧都缺失 ⇒ 判「无法区分」，不猜。

★ 为什么**不**单独用 `build_seq` 决定：`build_seq` 是**机器级**计数器（`scripts/bump-version.sh` 头注：211 的 docker 路径在目标机上自增、245/154 在部署机上自增 ⇒ 两套计数器互不可见、**跨环境序号不可比**）⇒ 只在**同一条版本线内**用它做 tie-break。

两道防线：

- **检索面**（`autoupdate/checker.go`）：远端给候选 ⇒ 网关用同一把尺子复核 ⇒ 不是真更新就判「已是最新」，**不落库、不提醒、不告警、不作为安装目标**。
- **安装面**（`autoupdate/executor.go`）：安装入口是独立 HTTP 面（不经过检索面）⇒ 再挡一次 ⇒ 目标不比本机新 ⇒ **拒绝安装**（报「拒绝安装：… ⇒ 这是降级安装」）。

### 3.1 版本串末段必须是**发布序号**（2026-12-06 第二轮修）

三端版本串统一为 `<semver>-<git>-<YYYYMMDD>-<seq>`：

| 环境 | 组装者 | 末段含义 |
|---|---|---|
| 245 / 154（systemd） | `scripts/bump-version.sh` | 发布序号（`${NEW_SEQ}`） |
| 211（容器） | `scripts/deploy-seamless-docker.sh` | 发布序号（`new_seq`）★2026-12-06 起 |

★ 211 的 docker 路径此前把**目标机号**写进末段（`…-20261206-211`）⇒ 末段是纯数字 ⇒ 被 `autoupdate/version.go#splitBuildTag` 按「末段纯数字 ⇒ 发布序号」读成 `build_seq=211`（211 真机实际是 3421）⇒ **同一版本身份在两套计数器之间被误读、跨环境不可比**。目标机号由 `version.json` 的 `target` 字段承载（不必挤进版本串）。

### 3.2 管理面端点在 211 上**先过 maintain 兼容代理**（2026-12-06 第二轮修）

211 的容器 env 里有 `MAINTAIN_SERVICE_URL` ⇒ `/api/admin/releases/*` 等 legacy 前缀**先打给 maintain**，只有 maintain 不能服务时才回落网关自己的实现。回落口径（`cmd/gateway/maintain_proxy.go`）：

| 上游状态 | 行为 |
|---|---|
| 2xx | 采用上游（这才是「迁移」） |
| 404 / 401 / 403 / **405** | **回落网关自己的实现** |
| 5xx | 统一 503 信封（`maintain.upstream_unavailable`），**不回落** |

★ **405 这一格是本轮补上的**：maintain 用 Go 1.22 的方法化 ServeMux（`GET /admin/releases/{version}` 等），对「路径存在、方法不匹配」回 405（带 `Allow` 头）⇒ 代理若照单全收，网关自己注册的 `POST /api/admin/releases/check`（自更新「立即检查」）与 `POST /api/admin/releases/rollback` **永远不会被执行**（211 真机实测 405，`Allow: DELETE, GET, HEAD, PUT`）。

★ 另一条同源的坑：`httputil.ReverseProxy` 转发时会**消费原始请求体** ⇒ 回落时网关自己的 handler 拿到的是**空 body** ⇒ 所有带 JSON body 的管理端点（建发布版本 / 点安装 / source-build / gray）绑定失败。现在回落路径先把 body 读入内存，上游与网关各拿一份独立读者。

★ 排障口诀：**211 上管理面端点返回 405 且带 `Allow` 头 ⇒ 先怀疑兼容代理遮蔽，而不是「路由没注册」**；直连端口（`127.0.0.1:8783`）与走 nginx（`https://llm.itestu.cn`）会得到同样的 405（nginx 不是原因）。

---

## 4. 验证（每个环境各自的真机读法）

### 4.1 211（容器）

```bash
# ★ 容器名带**槽位**（a / b），蓝绿切换后会变 ⇒ 下面先取当前在跑的容器
GW=$(ssh 211 'docker ps --format "{{.Names}}" | grep -E "^llm-gateway-211-[ab]$" | head -1')

# 容器里有没有接线
ssh 211 "docker exec $GW env | grep LLM_GATEWAY_UPDATE"
# 期望：LLM_GATEWAY_UPDATE_SOURCE_URL=http://172.21.0.1:8082、LLM_GATEWAY_UPDATE_CHECK_INTERVAL=1h

# 容器内能不能连到发版源（容器里的 127.0.0.1 是容器自己 ⇒ 必须用 docker 网络网关）
ssh 211 "docker exec $GW sh -c 'wget -qO- --timeout=8 \"http://172.21.0.1:8082/api/v1/updates/latest?current_version=2.6.20&channel=stable\"'"

# 网关日志（容器 stdout）
ssh 211 "docker logs $GW 2>&1 | grep -i autoupdate | tail -5"
# 期望：autoupdate: version source configured, source_url=http://172.21.0.1:8082, interval=1h0m0s

# ★ 管理面「立即检查」端点（2026-12-06 第二轮修前：这里恒 405）
#   症状：405 + Allow: DELETE, GET, HEAD, PUT ⇒ 被 maintain 兼容代理遮蔽
ssh 211 'curl -s -o /dev/null -w "%{http_code}\n" -X POST http://127.0.0.1:8783/api/admin/releases/check'
# 期望（未带登录态）：401（说明请求已落到网关自己的 handler，而不是被上游 405 遮住）
```

### 4.2 154 / 245（systemd）

```bash
# 进程真实环境（比看文件可靠）
ssh 154 'for p in $(pgrep -f "slots/.*/llm-gateway-go" | head -1); do tr "\0" "\n" < /proc/$p/environ | grep LLM_GATEWAY_UPDATE; done'

# 检索结论（journal 逐字）
ssh 154 'journalctl --since "24 hours ago" | grep -i autoupdate | tail -5'
# 期望（修完后）：autoupdate: up to date, version=…, note="remote candidate 2.6.20 (build_seq=3220) is not newer than current … (build_seq=3244) — not offered as an upgrade target"

# 245 经 252 跳板
ssh root@115.29.212.252 'ssh -p 25022 root@8.136.114.245 "journalctl --since \"24 hours ago\" | grep -i autoupdate | tail -3"'
```

### 4.3 管理台（浏览器）

`https://llm.itestu.cn/admin/usage-enhanced` 之外的**自更新页**（`/admin/self-update`）：

- 状态卡应显示「当前已是最新版本」；**不应**出现「安装新版本」按钮（当前没有比本机更新的发布）。
- 「立即检查更新」失败时页面显示的是**失败原因**（`checkError`），不是「已是最新」——这是产品既有纪律（`web/src/api/selfUpdate.ts` 注释）。

### 4.4 API

```bash
# 客户面（无需鉴权、有 60s 节流）
curl https://llm.itestu.cn/api/system/upgrade/status
curl -X POST https://llm.itestu.cn/api/system/upgrade/check

# 管理面（**需要登录态**；无 cookie ⇒ 401 {"error":"authentication required"}）
curl -b "$COOKIE" https://llm.itestu.cn/api/admin/releases/check-status
curl -b "$COOKIE" -X POST https://llm.itestu.cn/api/admin/releases/check
```

---

## 5. 排障（三段式：现象 → 首查项 → 修正动作）

| 现象 | 首查项 | 修正动作 |
|---|---|---|
| 启动日志逐字报 `autoupdate: no remote version source configured — automatic version check and reminders are disabled` | 进程环境里有没有 `LLM_GATEWAY_UPDATE_SOURCE_URL`（或 `LICENSE_AUTHORITY_URL`） | 该环境的**仓内落点**没生效：245/154 ⇒ 查 SSOT `/etc/llm-gateway-go/env`（**不是** `/opt/llm-gateway-go/.env`，那份每次部署被覆盖）；211 ⇒ 查 `docker exec <容器> env`。修法：跑标准部署脚本（`deploy-245.sh` / `deploy-154.sh` / `deploy-211.sh`） |
| 页面显示「版本状态未知」+ `authentication required` | 这是**网关自己的 admin 族 401**（`cmd/gateway/main_jwt_middleware.go:93` 的逐字文案）⇒ **不是**远端要认证 | 重新登录管理台再点「立即检查更新」；**不要**去给 `LLM_GATEWAY_UPDATE_SOURCE_TOKEN` 配令牌（发布源是公开路由） |
| 页面显示「版本状态未知」+ `remote source is not configured` | `GET /api/admin/releases/check-status` 返回 `{"configured": false}` ⇒ 该节点没配发布源 | 同第一行 |
| 检索失败（`request ...: HTTP 5xx` / 超时） | 从**该节点**测到发布源：`curl -s -m 5 "$SOURCE_URL/api/v1/updates/latest?current_version=0.0.1&channel=stable"` | ① 连不上 ⇒ 网络/防火墙；② 连得上但响应**没有** `version` 字段 ⇒ 那个 maintain 里**没有已发布版本**（154/245 本机 maintain 就是这种）⇒ 改指 211 的 maintain `http://192.168.31.211:8082` |
| 明明是最新版却报「有新版」 | 远端候选的 `build_seq` 与本机 `build_seq`（`/proc/<pid>/environ` 或 `version.json`） | 这是 2026-12-06 修掉的旧缺陷；修后「不更新的候选」会被否掉并写进日志 `note=remote candidate … is not newer than current …`。若仍出现 ⇒ 两侧版本不同源（发布源不是 211 的 maintain） |
| 点了「安装新版本」报 `拒绝安装：目标版本 … 不比本机 … 新 ⇒ 这是降级安装` | 同上 | **正常保护**：那个候选比本机旧。别绕过它；要升级就发一个**版本线更高**的发布 |
| 245/154 改了 env 但重启后没生效 | 改的是不是 SSOT：`/etc/llm-gateway-go/env` | 245 的运行时副本 `/opt/llm-gateway-go/.env` 由 SSOT 整文件覆盖 ⇒ 改 SSOT，或跑 `deploy-245.sh` 让同步+重启统一做 |
| 211 上点安装必然失败 | 容器内 `which systemctl` ⇒ `NO_SYSTEMCTL` | 预期行为：211 是**检索面**环境，升级动作走 `deploy-211.sh`（标准部署脚本） |

---

## 6. 旧版指南的四处错误前提（勿再照抄）

| # | 旧版说法 | 实测事实 |
|---|---|---|
| 1 | 环境变量叫 `UPDATE_SOURCE_URL` / `UPDATE_CHECK_INTERVAL` | 真实名字带 `LLM_GATEWAY_` 前缀（`LLM_GATEWAY_UPDATE_*`，12 个） |
| 2 | 默认检查间隔 1 小时 | 代码默认 **6h**（`autoupdate_init.go:71`）；1h 是本轮部署脚本显式注入的值 |
| 3 | 发布源 = `https://maintain.kxpms.cn`，且需要 super_admin 令牌 | 该域名从本机/154/252 **都不可达或 404**；且发布路由**无鉴权**（实测 200）。正确发布源 = 211 上的 maintain `http://192.168.31.211:8082`（**唯一载有已发布版本**的那台） |
| 4 | 「在 211 上 `sudo bash scripts/configure-autoupdate.sh`」 | 211 是容器形态：**没有** `llm-gateway-go.service` 单元、env 文件路径也完全不同 ⇒ 旧脚本会写一个**没人读的文件**并重启一个**不存在的单元**。正路 = 仓内部署链路 |

---

## 7. 验证清单（每环境一份）

- [ ] 进程/容器环境里有 `LLM_GATEWAY_UPDATE_SOURCE_URL` 与 `LLM_GATEWAY_UPDATE_CHECK_INTERVAL`
- [ ] 从该节点能取到发布源的 `/api/v1/updates/latest`（HTTP 200）
- [ ] 该发布源的响应里**有** `version` 字段（= 载有已发布版本）
- [ ] 日志出现 `autoupdate: version source configured`，且后续结论是 `up to date`（**不是** `update available`）
- [ ] 客户面 `GET /api/system/upgrade/status` 的 `has_update=false`
- [ ] 管理面 `/admin/self-update` 显示「当前已是最新版本」，**无**「安装新版本」按钮
- [ ] 管理面 API（带登录态）`GET /api/admin/releases/check-status` 返回 `configured=true` 且 `result.up_to_date=true`
- [ ] 211 额外：容器内 `which systemctl` 仍为 `NO_SYSTEMCTL`（说明安装面确实没被误接线）

---

**相关文件**：`scripts/configure-autoupdate.sh`、`scripts/deploy-seamless-docker.sh`、`scripts/deploy-seamless.sh`、`deploy/llm-gateway-go-canary@.service`、`deploy/llmgo-245-canary@.service`、`docker-compose.yml`、`tests/autoupdate_env_wiring_contract_test.sh`、`autoupdate/checker.go`、`autoupdate/executor.go`、`autoupdate/version.go`
