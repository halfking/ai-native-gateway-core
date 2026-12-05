# L359／第 230 轮 —— arm64 产物的业务级冒烟（★ 修复前／修复后证据对 ★）

**背景**：L358 轮把「本地 arm64 镜像构建」这条路径的第 1、2 步跑通了，但当时的证据只有
`--version`（⇒ 台账里如实登记过「**未做业务请求级冒烟**」）。
L359 轮补上这一段：**真正把 arm64 容器起起来、发一次真实请求**。

⇒ 结果：**这一步当场暴露了一个此前没人发现的真缺陷**（`Dockerfile.local-arm64` 的镜像**起不来**），
**当场修、当场复验、当场加门**。

---

## 一、修复前：容器起不来（★ 逐字 ★）

| 文件 | 内容 |
|---|---|
| `01-修复前-容器退出状态.txt` | `状态=exited exit=1` |
| `02-修复前-启动日志-逐字.txt` | 完整启动日志 |

逐字错误链（同一根因的五个面）：

```
{"msg":"failed to initialize persistent logger",
 "error":"failed to create log directory: mkdir ./logs: permission denied"}
{"msg":"failed to initialize resource monitor",
 "error":"failed to create log directory: mkdir ./logs: permission denied"}
{"msg":"ops reporter disabled (instance id)",
 "error":"mkdir /home/appuser: permission denied"}
{"msg":"key store: snapshot save failed (cold-start fallback unavailable)",
 "error":"mkdir ./data: permission denied"}
{"msg":"session archive initialization failed",
 "error":"mkdir data: permission denied"}      ← ★ 致命项、★ 启动在此中止 ★
```

**根因**：`Dockerfile.local-arm64` 原本是 `WORKDIR /` ＋ `USER appuser`（**非 root**）
⇒ 网关那些**相对路径**目录（`./logs`、`./data`）落在 `/` 之下 ⇒ 非 root 无权创建 ⇒ **exit=1**。

**对照（仓根 `Dockerfile` 早就是这么做的）**：`WORKDIR /app` ＋ `RUN chown -R llmgw:llmgw /app`
＋ `USER llmgw:llmgw` ⇒ 工作目录属主正确 ⇒ 可创建。

---

## 二、修法

与仓根 `Dockerfile` **同构**：

- `WORKDIR /opt/llm-gateway-go`（不再用 `/`）
- `RUN mkdir -p /opt/llm-gateway-go/data /opt/llm-gateway-go/logs /home/appuser && chown -R appuser:appuser …`
- `ENV HOME=/home/appuser`（ops reporter 会 `mkdir $HOME`）

顺带订正一处口径：Dockerfile 的 Prerequisites 注释写 `CGO_ENABLED=1`，而脚本用的是
`CGO_ENABLED=0` ⇒ **实测全仓 cgo 标记零命中 ⇒ 产品无 cgo 依赖 ⇒ 对产物无功能影响**
⇒ 注释订正成与脚本一致（`CGO_ENABLED=0`）。

---

## 三、修复后：容器 healthy ＋ 真实请求 200

| 文件 | 内容 |
|---|---|
| `03-修复后-容器状态.txt` | `状态=running` |
| `04-修复后-启动日志-逐字.txt` | 完整启动日志 |
| `05-修复后-权限错误计数.txt` | `permission denied 条数: 0` |
| `06-修复后-冒烟请求与响应-逐字.txt` | `/healthz` ＋ 真实 `/v1/chat/completions` |

逐字读数：

```
/healthz ⇒ {"status":"ok","version":"dev","git_sha":"unknown","build_date":"unknown","ready":true}

/v1/chat/completions ⇒ HTTP_STATUS=200 TIME_TOTAL=0.393603s
{"_mock_identity":"mock-vendor-gamma",
 "choices":[{"finish_reason":"stop","index":0,
   "message":{"content":"[mock-vendor-gamma reply] model=mock-model-fast saw user=\"hello arm64\". ACK.","role":"assistant"}}],
 "usage":{"completion_tokens":19,"prompt_tokens":2,"total_tokens":21}}
```

⇒ **arm64 产物在容器里真能服务请求**（不止是 `--version` 自证身份）。

---

## 四、两条如实登记的边界

1. **冒烟对 mock 栈无持久污染**：arm64 网关的 passive probe 曾把一个凭据标成 `unreachable`
   （`error_count: 25`，那是**上一轮压测**留下的错误计数）⇒ 但事后查库：mock 的四个凭据
   仍是 `availability_state=ready`／`circuit_state=closed`／`status=active`；
   冒烟后再跑活栈门 ⇒ **G1–G6 全绿、EXIT=0**，迁移台账 **22 条（source: host-copy）** 与之前一致。
2. **冒烟必须带全套 env**：中途有一次精简 env 的跑法**起不来**，逐字原因是
   `unsafe request storage configuration` ⇒ **网关对请求写面有硬守卫**
   （PG 模式下 v1 宽表已随 890 退役 ⇒ 必须 `LLM_GATEWAY_SESSIONS_V2_ENABLED=true`
   ＋ `LLM_GATEWAY_SESSIONS_V2_SHADOW_WRITE=true`）⇒ **那是本轮冒烟脚本自己的疏漏、不是镜像缺陷**。

---

## 五、复现命令

```bash
# ① 编译（脚本第 1 步）
source scripts/lib/gocache.sh && gocache_use script
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -mod=vendor \
  -ldflags="-s -w" -o .build-local/llm-gateway-go ./cmd/gateway

# ② 构建镜像（第 2 步）
docker build -t llm-gateway-go:v4-local -f Dockerfile.local-arm64 .

# ③ 起 mock 栈的 pg / redis / 四家 mock 供应商（★ 不起 mock 自己的 gateway ★）
docker compose -p lgw-mock-only -f tests/mock-system-test/docker-compose.mock-only.yml \
  up -d pg redis mock-alpha mock-beta mock-gamma mock-delta

# ④ 起 arm64 容器（★ 加进 mock 网络、★ 用 mock 的 pg/redis ★）
docker run -d --name lgw-arm64-smoke --network lgw_mock_only -p 18782:8781 … llm-gateway-go:v4-local

# ⑤ 冒烟
curl -s http://127.0.0.1:18782/healthz
curl -s -X POST http://127.0.0.1:18782/v1/chat/completions \
  -H "Authorization: Bearer mock-only-gateway-key" -H "Content-Type: application/json" \
  -d '{"model":"mock-model-fast","messages":[{"role":"user","content":"hello arm64"}]}'
```
