# 2026-12-09 llm.itestu.cn 500 HTML —— 245 边缘 nginx inode 耗尽事故

> ★ 事故面：★ **从 orca / claude-cli / opencode / pi 等客户端经 magpie（127.0.0.1:3425）**
> ★ 发往 `kaixuan` 供应商的全部请求返回 HTTP 500，★ **响应体是 HTML 页面而不是 JSON** ★
> ★ ⇒ 客户端报「a web page, not an API reply」★
>
> ★ 根因层级：★ **不是网关（llm-gateway-go）的问题** ★ —— 本仓网关全程返回 200，
> ★ 断点在 **245 边缘 nginx 之前的 filesystem inode 层** ★
>
> ★ 处置：★ **① 边缘 nginx 侧改 `proxy_request_buffering off`（零停机、当场生效）**
> ★ ② **filesystem 仍是坏的**（inode bitmap 损坏）⇒ **需离线 `e2fsck -f`，属用户裁决项** ★
>
> ★ ★ **状态（★ 收口读数 ★）**：★★ **① 故障已消除** —— ★ 245 与 211 两个入口对
> ★ **1.6 MB 请求体** ★ 均实测 **HTTP 200**，★ 真实客户端（★ claude ／ pi ／ opencode ★）
> ★ 在 `01:28` 之后 **全部 200**；★★ **② 暴露面已从 11 个 vhost 收敛到 0** —— ★ 245 上
> ★ **11 个 vhost** 逐个实测过 500 HTML、★ 本轮**全部补齐并逐个复验**；★★ **③ 245 的
> ★ filesystem 仍坏** —— ★ 任何「需新建文件」的操作在 245 上仍会失败，★
> ★ **只能靠停机 `e2fsck -f` 修 bitmap** ★★★

---

## 1. 现象与用户可见报错

用户报（客户端侧）：

```
API Error: 500 kaixuan: 500 Internal Server Error: a web page, not an API reply:
“500 Internal Server Error”. ... If it persists, check your inference gateway (127.0.0.1:3425).
```

★ 关键形态：★ **HTTP 状态码 500，但响应体是 HTML 文档** ★ ⇒ 这**不是**本仓网关的
JSON 错误契约（网关一律 `{"error":{...}}`）⇒ ★ 断点在网关**上游** ★

★ 同时段 magpie 侧记录（`~/.config/magpie/usage.jsonl`）逐条一致：★

| 字段 | 实测值 | 含义 |
|---|---|---|
| `host` | `llm.itestu.cn` | 供应商 `kaixuan` 指向的公网入口 |
| `status` | `500` | 与用户报错一致 |
| `up_bytes` | `1568840` | **请求体 1.5 MB** ⇒ 超出 nginx 内存缓冲 ⇒ 需落盘 |
| `ms` | `33151` / `33309` / `33207` | **每次稳定 ~33 s** |
| `tries` | `7` | 客户端重试 7 次，每次同错 |
| `err` | `a web page, not an API reply` | magpie 侧对「HTML 而非 JSON」的判定 |

### 1.1 ★ ★ 决定性形态：★ 【★ 失败与成功【★ 只差请求体大小 ★】★】★★

★ 把 magpie 全量流水（★ 65 条 ★）按 `up_bytes` 与 `status` 并排看，★ **阈值锐利得不像巧合** ★：

| 请求体大小 | 结果 | 样本 |
|---|---|---|
| ★ ≤ 603,392 B ★ | ★ **200** ★ | 216,824 ／ 219,201 ／ 238,209 ／ 585,104 ／ 603,392 |
| ★ ≥ 1,055,929 B ★ | ★ **500（HTML）** ★ | 1,055,929 ／ 1,536,416 ／ 1,538,922 ／ 1,568,840 ／ 1,667,463 ／ 2,045,638 |

★ ⇒ ★ **分界线就压在 1 MB 上** ★ ⇒ ★ 这正是 nginx **`client_body_buffer_size` 的默认值 `1m`** ★
★ ⇒ ★ 【★ 超过 1 MB 的请求体必须落盘到 `client_body_temp_path` ★】★ ⇒ ★ **而 245 的 ext4 一个 inode 都分不出来** ★

★ ★ 也正因如此：★ ★ **「orca 全都失败」与「同一时刻小请求却 200」是同一件事的两面** ★ ★
★ —— ★ 大 body（★ orca 会话实测 1.5 MB、★ `cache_creation_input_tokens=90262` ★）必然 500 ★

---

## 2. 拓扑（实测）

```
orca / claude-cli / opencode / pi
        │
        ▼
magpie 本机网关  127.0.0.1:3425          ← 客户端直连的「inference gateway」
        │  provider=kaixuan → chat=https://llm.itestu.cn/v1
        ▼
公网 DNS  llm.itestu.cn → 8.136.114.245  ← ★ 全线解析到 245，不是 211 ★
        │
        ▼
245 边缘 nginx  /etc/nginx/conf.d/llm.itestu.cn.conf
        │  upstream llm_itestu_245_origin → 100.106.67.198:8000（211 的 mesh 腿）
        ▼
211 边缘 nginx → llm-gateway-go（本仓）→ 上游模型
```

★ **两个部署都在跑同一份本仓代码** ★：★ 211（`192.168.31.211`）与 245（`8.136.114.245`）
★ 各有一套 llm.itestu.cn vhost ⇒ ★ **同一个 bug 只在一侧暴露** ★

---

## 3. 根因（逐层实测，非推断）

### 3.1 nginx 层的直接死因

245 `/var/log/nginx/llm-itestu-error.log`：

```
2026/12/09 00:32:43 [crit] open() "/var/lib/nginx/tmp/proxy/1/60/0000745601" failed
             (28: No space left on device) while reading upstream ...
2026/12/09 01:10:28 [crit] open() "/var/lib/nginx/tmp/client_body/0000745944" failed
             (28: No space left on device), client: 39.182.9.242, server: llm.itestu.cn,
             request: "POST /v1/chat/completions HTTP/2.0", host: "llm.itestu.cn"
```

★ **245 的 nginx 连「把请求体写到临时文件」这一步都做不到** ⇒ 直接吐 nginx 默认
★ HTML 错误页（170 字节，`<title>500 Internal Server Error</title>`）★
★ ⇒ 这就是客户端看到的「a web page, not an API reply」★

### 3.2 filesystem 层：inode 分配彻底失效（★ 而【★ 不是真被文件填满 ★】★）

★ `df -i /` 报 100%（6532624 个 inode，**可用 0**），★ 而 `df -h /` 还有 **20 GB 空间** ★

```
/dev/vda3      6532624 6532624     0  100% /
/dev/vda3        99G   75G  20G  80% /
```

★ 写入实测（三个目录全部失败）：★

```
touch /var/lib/nginx/tmp/... → FAIL   touch /tmp/... → FAIL   touch /root/... → FAIL
error: No space left on device
```

★ ★ **决定性证据（`e2fsck -fn` 只读全量检查）** ★：

```
Free inodes count wrong (6273098, counted=0).
Inode bitmap differences:  -1046847
root: 259526/6532624 files (1.9% non-contiguous), 7982796/26162427 blocks
```

★ 解读：★ **inode 的分配确实彻底失效**（★ `df -i` 说「一个都不剩」＋ `touch` 三处全挂 ★）★，
★ 而 **实际用量只有上限的 35%**（★ 独立全盘扫描 ★）⇒ ★ **计数与现实脱节** ★
★ ⇒ ★ **这不是「文件太多」，★ 也不是空间不够** ★ ★

★ ★ **而【★ `tune2fs -l` 报 `Free inodes: 6273098`（超级块里还是好的）** ★
★ **与 `df -i` 的 0 冲突** ★ —— ★ 二者矛盾本身就是「★ 超级块与运行时计数脱节 ★」的证据 ★ ★

★ ★ ★ **【★ 重要订正：★ 不要把 e2fsck 的 bitmap 差异行当成「损坏」的独占证据 ★】★★：★★
★ **车队对拍实测**：★ **115（★ inode 分配完全正常、★ `df -i` 有 12,458,923 free ★）也报同类
★ `Inode bitmap differences: -399742`** ★；★ **252 报的是 `Block bitmap differences`** ★
★ ⇒ ★ **原因是【★ 忙碌的已挂载文件系统，★ 其磁盘上的 bitmap 天然滞后于 inode 表 ★】★★
★ ⇒ ★ **所以本轮只采信「★ 运行时 inode 分配彻底失效 ★」这一事实** ★
★ **不采信任何由 e2fsck 汇总行推出的「损坏」结论** ★ ★

★ ★ **而【★ 「删文件腾 inode」这条路【★ 为什么不可行 ★】★★：★★ 严格说，★ ext4 每删一个文件
★ 确实释放一个 inode（★ 计数会回升 ★），★ 但要恢复到可用量级 ★ 需要删掉【★ 约 100 万个 ★】
★ （★ 而实测只有 2,287,686 个目录项 ★）★ ⇒ ★ **不具可行性** ★
★ ⇒ ★ **正解仍是【★ 离线 `e2fsck -f` 重建 bitmap ★】★ ★

★ ★ **独立复核（★ 不依赖 e2fsck 的汇总口径 ★）**：★ 在 245 上跑全盘计数
★ `find / -xdev | wc -l` ⇒ **2,287,686** 个目录项 ★（★ 约占 6,532,624 上限的 35% ★）
★ ⇒ ★ **无论取 e2fsck 的 259,526 还是 find 的 2,287,686，★ 真实用量都远低于上限** ★
★ ⇒ ★ **「容量不够」这个解释被独立证伪** ★ ⇒ ★ **只有 bitmap 坏了** ★

★ ★ **而【★ 两个读数本身互不一致 ★】（★ 259,526 vs 2,287,686 ★）★ ★**：★★ 这恰好是
★ **元数据已不自洽** 的旁证 ★ —— ★ 所以本块只采信「★ bitmap 与超级块互相矛盾 ★」这一事实 ★，
★ **不采信任何由 e2fsck 汇总行推出的算术** ★ ★

★ ★ **而【★ 机制线索：★ 开机时的【★ 磁盘容量变更 + 内核在线扩容 ★】★★**：★★ `dmesg` 实测
★ `[107.870280] virtio_blk virtio1: [vda] new size: 209715200 512-byte logical blocks (107 GB/100 GiB)`
★ ＋ `[107.870286] vda: detected capacity change from 42949672960 to 107374182400`
★ ⇒ ★ **阿里云侧把磁盘从 40 GiB 扩到了 100 GiB** ★；★ 紧接着
★ `[235.894725] EXT4-fs (vda3): resizing filesystem from 10433787 to 26162427 blocks`
★ ⇒ ★ 本机 **2026-08-19 21:01 开机**（★ `uptime` 实测已运行 111 天 ★）后 **235 秒**内核做了
★ **在线扩容**（★ 块数 10433787 ⇒ 26162427 ★）★★

★ ★ **而【★ 这条线索的证据强度【★ 必须说清 ★】★★：★★ 在线扩容与 inode 记账异常【★ 时间吻合 ★】，
★ 但【★ **不构成因果的独占证据 ★】★★ —— ★ 因为【★ 健康机器（115）上也能看到同一类 e2fsck 差异 ★】★★
★ ⇒ ★ **本轮只登记为「★ 高概率诱因 ★」★ ★

★ ★ **而【★ 触发者【★ 未定位到 ★】★★：★★ `/etc/cloud/cloud.cfg` 第 41-42 行是
★ `- [ growpart, once-per-instance ]` 与 `- [ resizefs, once-per-instance ]` ★，★
★ 但【★ 08-19 那次开机实测两者都是「★ already ran ★」★】（★ `config-growpart already ran`、
★ `config-resizefs already ran` ★）⇒ ★ **那次在线扩容【★ 不是 cloud-init 干的 ★】★★
★ ⇒ ★ **触发者未定位**（★ 该次开机的 journal 已随轮转丢失、★ `journalctl --list-boots` 只剩
★ boot 0（★ 2026-12-08 ★）★）★ ★

★ ★ **而【★ 为什么静默了 111 天 ★】★★：★★ `tune2fs -l` 实测该文件系统 ★ **仍带 `needs_recovery`
★ 特性位** ★（★ ⇒ ★ **此后没有一次干净卸载** ★）★，★ 再叠加 `Errors behavior: Continue`
★ ⇒ ★ **内核遇到元数据错误不会把文件系统切成只读** ★ ⇒ ★ **损坏一路静默** ★
★ 直到 inode 真的耗尽、★ 才以「★ nginx 吐 HTML 500 ★」的形式暴露出来 ★ ★

### 3.3 为什么只有 245 挂、211 不挂

★ 两个 vhost 的**关键差异**（实测对比）：★

| 主机 | `location /` 里的请求体缓冲 | filesystem | 现象 |
|---|---|---|---|
| 211 `/etc/nginx/conf.d/ns-gateway-211.conf` | ★ **`proxy_request_buffering off;`** ★ | ★ ZFS `rpool`、★ inode **1%** ★ | ★ 从不落盘 ⇒ ★ 无此故障面 ★ |
| 245 `/etc/nginx/conf.d/llm.itestu.cn.conf` | ★ **缺这一行** ★ | ★ ext4 `/dev/vda3`、★ inode **bitmap 损坏、0 可用** ★ | ★ 大 body ⇒ 落盘 ⇒ ENOSPC ⇒ HTML 500 ★ |

★ **211 本来就是对的**：★ 它不把请求体落盘 ⇒ ★ 请求体多大都不需要新 inode ★
★ ⇒ **245 只是「漏抄了 211 已有的那一行」** ★

★ ★ **而【★ 「211 全程 0 个 500」这句话【★ 不能由日志证明 ★】★★**：★ 211 的
★ `llm.itestu.cn` vhost 配了 **`access_log off;`** ⇒ ★ **211 侧根本没记 llm.itestu.cn 的访问日志** ★
★ ⇒ ★ **正确说法是**：★ 211 的 nginx `error.log` 里 ★ **没有任何 ENOSPC 记录** ★（★ 全文仅 1 条无关条目 ★）★
★ 且 211 的 filesystem inode 占用 1% ⇒ ★ **211 不具备触发这个故障的物理条件** ★ ★

★ ★ **旁证（★ 现在升级为主证 ★）**：★ 245 的 `llm-itestu-access.log` 里 ★ **大 body 全 500、
★ 小 body 全 200** ★，★ 且 magpie 侧全量流水给出的阈值锐利地压在 **1 MB** ★
★ ⇒ ★ **正是 nginx `client_body_buffer_size` 默认值 `1m` 的行为** ★ ⇒ ★ 与「落盘失败」判据完全吻合 ★ ★

### 3.4 ★ ★ 【★ 故障流量确实落在 245 ★】★★ 的逐条对拍

★ ★ **这是本轮最需要说清、也最容易搞错的一环** ★ ★：★ **magpie 在 Mac 上、★
★ `llm.itestu.cn` 在 Mac 上解析成 `192.168.31.211`（★ 8.8.8.8 ／ 1.1.1.1 ／ 223.5.5.5 ／ 114.114.114.114 ★ 四个解析器实测一致 ★）★★
★ ⇒ ★ **单看 DNS 会得出「magpie 打的是 211」的错误结论** ★ ★

★ **而 245 的访问日志给出的是逐秒对得上的证据** ★（★ `39.182.9.242` = 本机出口 NAT IP ★）：

| 时刻 | 245 访问日志 | magpie 流水（★ 同机 ★） |
|---|---|---|
| `00:39:06` | ★ 500 HTML、UA `claude-cli/2.1.339 (external, sdk-cli)` ★ | — |
| `00:39:08` | — | ★ claude / 1,053,943 B / **500** ★ |
| `00:39:10` | ★ 500 HTML、UA `claude-cli/2.1.319 (external, sdk-cli)` ★ | ★ pi / 1,667,463 B / **500** ★ |
| `00:39:10` | ★ 500 HTML、UA `pi/1.8.0 (darwin; node/v22.23.3; arm64)` ★ | ★ opencode / 2,047,864 B / **500** ★ |
| `00:39:13` | ★ 500 HTML、UA `opencode/1.19.6 ai-sdk/provider-utils/4.0.23 runtime/bun/1.4.4` ★ | — |

★ ⇒ ★ **三个不同 agent（★ claude ／ pi ／ opencode ★）、三个不同 UA、★ 秒级对齐** ★
★ ⇒ ★ **故障流量确实经由 245 边缘 nginx** ★ ⇒ ★ **不是 211、★ 不是网关代码、★ 不是 DNS 解析歧义** ★

★ ★ **而【★ 01:46 之后流量去向变了 ★】★★**：★★ magpie 最近若干次请求（★ `01:28` ～ `01:59` ★）
★ **在 245 的访问日志里一条都没有**（★ 245 侧最后一条 `39.182.9.242` 记录停在 `01:45:16` ★）
★ ⇒ ★ **说明此刻 magpie 的上游已落到 211** ★（★ DNS 此刻仍解析到 `192.168.31.211` ★）
★ ⇒ ★ **两个入口现在都验证过能扛 >1 MB 的 body（★ 见 §4.3 ★）★** ★

### 3.5 ★ ★ 【★ 暴露面判据、★ 车队扫描与 245 的全面处置 ★】★★

★ ★ **暴露面判据（★ 本轮确立、★ 可机械复核 ★）**：★★ 一个 vhost 的
★ `client_max_body_size` **> 1 MB** ⇒ ★ 它**允许** >1 MB 的请求体 ⇒ ★ nginx 必然把请求体
★ 落盘（★ `client_body_buffer_size` 默认 `1m` ★）⇒ ★ **而 245 的 ext4 分不出 inode**
★ ⇒ ★ **只要该 vhost 的代理 location 没开 `proxy_request_buffering off`，★ 它就是活的 500 HTML 故障面** ★ ★

★ ★ **而【★ 这个判据在 245 上【★ 当场就命中了多条真实故障 ★】★★：★★ 按判据机械扫描
★ `/etc/nginx/conf.d/` 全部 16 个 vhost，★ 并对每条逐一用 1.6 MB body 实测：★★

| vhost | 修前（1.6 MB 实测） | 处置 |
|---|---|---|
| `llm.itestu.cn` | ★ **500 HTML** ★（★ 508 条 ENOSPC ★）★ | ★ 01:45 已补 ★ |
| `llmgo.kxpms.cn` | ★ **500 HTML** ★（★ 287 条 ENOSPC ★）★ | ★ **02:25 已补** ★ |
| `freellm.itestu.cn` | ★ **500 HTML** ★ | ★ **02:26 已补** ★ |
| `k3s.itestu.cn` | ★ **500 HTML** ★ | ★ **02:26 已补** ★ |
| `api.kxpms.cn` | ★ **500 HTML** ★ | ★ **02:26 已补** ★ |
| `llm.kxpms.cn`（★ 配置文件名 `llm-backup.kxpms.cn.conf` ★） | ★ **500 HTML** ★ | ★ **02:26 已补** ★ |
| `acc.kxpms.cn`（★ 配置文件名 `kxpms-245.conf` ★） | ★ **500 HTML** ★ | ★ **02:28 已补** ★ |
| `movie.itestu.cn` | ★ **500 HTML** ★ | ★ **02:28 已补** ★ |
| `pms.kxpms.cn` / `price.itestu.cn` / `www.kxpms.cn` | ★ **500 HTML** ★ | ★ **02:28 已补** ★ |

★ ★ **而【★ 处置时序有【★ 一条独立佐证 ★】★★：★★ 逐分钟统计 245 全部 error log 的 ENOSPC：★★
★ **02:09–02:17 连续 9 分钟、每分钟 1–8 条**（★ 全部来自 `llmgo.kxpms.cn` —— ★ **说明另一个租户当时正在踩同一个坑** ★）
★ ⇒ ★ **02:25 llmgo 补完** ⇒ ★ **02:26 补完 freellm／k3s／api 三条** ⇒ ★
★ **02:26:26 之后【★ ENOSPC 计数 = 0 ★】** ★（★ 而 02:25／02:26 那 5 条是本轮自己的探针、★ 属修前快照 ★）★ ★

★ ★ **处置后的全量复核（★ 11 个 vhost × 1.6 MB body × 逐个实测 ★）**：★★
★ `llm.itestu.cn` 401 JSON、★ `llmgo.kxpms.cn` 401 JSON、★ `llm.kxpms.cn` 401 JSON、
★ `freellm.itestu.cn` 401 JSON、★ `acc.kxpms.cn` 401 JSON、★ `api.kxpms.cn` 503 JSON、
★ `k3s.itestu.cn` 413、★ `price.itestu.cn` 413、★ `pms.kxpms.cn` 405、★ `movie.itestu.cn` 404
★ ⇒ ★ **无一例再吐 nginx 的 500 HTML 页** ★（★ 413／404／405 是**应用层自己的正常应答** ★）★ ★

★ ★ **处置形态（★ 全部零停机、★ 全部可回退 ★）**：★★ ① 备份落 `/dev/shm`（★ ext4 无 inode 可用 ★）
★ ② 逐文件插入 `proxy_request_buffering off;`（★ llmgo 那类多 location 的按 location 加 ★，
★ 其余按 server 级一行覆盖 ★）★ ③ `nginx -t` 通过 ④ `nginx -s reload` ⑤ 逐 vhost 实测复核 ★ ★

★ ★ **车队扫描（★ 同一判据在其它机器上 ★）★★**：★★

| 主机 | 暴露面 | inode 余量 | 判定 |
|---|---|---|---|
| 245 | ★ **11 个 vhost（★ 已全部处置 ★）** ★ | ★ **0（bitmap 损坏）★** | ★ ★ **唯一真正危险的一台** ★ ★ |
| 211 | 5 个 vhost 部分 location 缺（★ `ns-gateway-211.conf` 有 55 个 `proxy_pass`、38 个已开 ★） | 1%（ZFS `rpool`） | ★ **天然免疫**（★ ZFS 不按 inode 计 ★）★ |
| 252 | ★ **10 个 vhost 暴露** ★ | 12,058,404 free（8%） | ★ **同缺陷、★ 但休眠态** ★ |
| 154 / 115 | 无该域名 vhost | 64% / 5% | ★ 不受影响 ★ |

★ ★ **而【★ 252 的补丁本轮已【★ 在 tmpfs 副本上验证到「语法通过」★】★★：★★ 把整份 `/etc/nginx`
★ 拷到 `/dev/shm`、★ 只在副本的 `llm.itestu.cn.conf` 里加同一行、★ 再用副本跑
★ `nginx -t -c /dev/shm/ngtest-l422/nginx.conf` ⇒ **syntax is ok ／ test is successful** ★★
★ ⇒ ★ **待授权即可落地** ★（★ **生产配置未被改动** ★）★ ★

---

## 4. 复现与验证（全部实测）

### 4.1 修复前：精确复现

```
# 245 显式指定（--resolve），小 body
HTTP 200 ct=application/json  time=3.027844
# 245 显式指定（--resolve），大 body 585 KB
HTTP 500 ct=text/html  time=0.076464
<html><head><title>500 Internal Server Error</title></head>
<body><center><h1>500 Internal Server Error</h1></center><hr><center>nginx</center></body></html>
```

★ **小 body 200 / 大 body 500** ★ ⇒ ★ 与「落盘失败」判据完全吻合 ★

### 4.2 修复动作（245，单文件、单行、可回退）

```nginx
# /etc/nginx/conf.d/llm.itestu.cn.conf  →  location / {
    proxy_buffering off;
    proxy_cache off;
+   # 2026-12-09 inode-exhaustion incident fix (llm.itestu.cn 500 HTML):
+   #   /dev/vda3 on this host has 0 free inodes -> nginx cannot create
+   #   /var/lib/nginx/tmp/client_body/* -> every request whose body
+   #   exceeds the in-memory buffer returns an HTML 500 page.
+   #   proxy_request_buffering off streams the request body instead of
+   #   spooling it to disk (same directive 211 already uses for this
+   #   vhost). Upstream llm_itestu_245_origin reads it chunked.
+   proxy_request_buffering off;
}
```

★ **步骤**（★ 因 inode 耗尽，★ 连 `cp` 备份都失败 ⇒ **备份落在 tmpfs** ★）：

1. 备份 → `/dev/shm/llm.itestu.cn.conf.bak-20261209-014449`（★ tmpfs 不占 ext4 inode ★）
2. ★ 改配置脚本同样经 base64 落到 `/dev/shm` 后执行（★ heredoc 也要建临时文件 ⇒ 同样会失败 ★）
3. `nginx -t` ⇒ `syntax is ok` / `test is successful`
4. `nginx -s reload` ⇒ 生效
5. ★ 全程未重启 nginx、★ 未中断 211 侧、★ 未动本仓任何代码 ★

### 4.3 修复后：逐层复验

| 验证点 | 请求 | 结果 |
|---|---|---|
| 245 显式，大 body 585 KB | `POST /v1/chat/completions` | ★ **HTTP 200** ★（修复前 500 HTML）★ |
| 245 显式，中 body 50 KB | `POST /v1/chat/completions` | ★ **HTTP 200** ★ |
| 245 显式，Anthropic 协议 585 KB | `POST /v1/messages` | ★ **HTTP 200** ★ |
| 245 显式，`?beta=true` 585 KB | `POST /v1/messages?beta=true` | ★ **HTTP 200** ★ |
| 245 → 211 mesh 转发 | 211 `access.log` 同 marker | ★ **200** ★（★ 证实链路完整、★ 211 侧无回归 ★）★ |
| ★ 客户端真实入口 ★ | magpie `127.0.0.1:3425` `/v1/chat/completions` 大 body | ★ **HTTP 200** ★ |
| ★ 客户端真实入口 ★ | magpie `127.0.0.1:3425` `/v1/messages` 大 body | ★ **HTTP 200** ★ |
| ★ **失败同尺寸复测** ★ | magpie `/v1/chat/completions` ★ **1,620,120 B**（★ 故障期失败尺寸档 ★）★ | ★ **HTTP 200** ★（★ 32.4 s ★）★ |
| ★ **SSE 流式** ★ | magpie `/v1/chat/completions` 585 KB ＋ `stream=true` | ★ **HTTP 200** ★（★ `text/event-stream`、★ 5 个 chunk ★）★ |
| ★ **211 入口同尺寸** ★ | `--resolve llm.itestu.cn:443:192.168.31.211` 1.6 MB | ★ **HTTP 200** ★ |
| ★ **245 入口同尺寸** ★ | `--resolve llm.itestu.cn:443:8.136.114.245` 1.6 MB | ★ **HTTP 200** ★（★ 16.4 s ★）★ |
| ★ **真实客户端复验** ★ | magpie 流水 agent=claude／pi／opencode（★ `01:28` ～ `01:59` ★）★ | ★ **全部 200** ★（★ 故障期同一批 agent 全 500 ★）★ |
| 修复后计数 | 245 `llm-itestu-access.log` | ★ **500 计数 = 0** ★ |
| 修复后计数 | 245 `llm-itestu-error.log` | ★ **ENOSPC `[crit]` 计数 = 0** ★ |
| ★ **全 vhost 复验** ★ | ★ 245 上 **11 个 vhost** × 1.6 MB body ★ | ★ **无一例再吐 500 HTML** ★（★ 401 JSON／413／404／405／503 皆为应用层正常应答 ★）★ |

★ **修复时间点基线**：★ 最后一次 500 = `01:45:16`；★ reload 完成后
★ `01:46` 起 **500 与 ENOSPC 双双归零** ★

---

## 5. 未闭合项（须用户裁决）

### 5.1 ★ 245 的 filesystem 仍然是坏的 ★ ← **最高优先级**

★ `proxy_request_buffering off` 只是**让请求体不再需要新 inode** ⇒
★ **治标** ★。★ **245 上任何「需要新建文件」的操作仍会失败** ★（实测 `touch` 三目录全挂）★
★ ⇒ podman、apt、临时文件、日志轮转、容器创建等**都可能在 245 上继续炸** ★

★ **唯一正解是离线 `e2fsck -f /dev/vda3`**（★ 修 inode bitmap ★）★，★ 但需要：
★ **① 卸载根文件系统 ② 停机窗口 ③ 可能需从 rescue/单用户模式进** ★
★ ⇒ ★ **本轮不做** ★（★ 属不可逆 + 需停机的生产操作，★ 须用户明确授权 ★）

★ ★ **顺带说明**：★ ★ **「删文件腾 inode」对本机不具可行性** ★ ★ —— ★ 技术上 ext4 每删一个文件
★ 只释放一个 inode，★ 而要把余量恢复到可用量级需要删掉【★ 约 100 万个 ★】（★ 实测全盘只有
★ 2,287,686 个目录项 ★）★ ⇒ ★ **正解是离线 `e2fsck -f` 重建 bitmap** ★ ★

★ ★ **而【★ fsck 之后【★ 还要验两件事 ★】★★：★★ ① `needs_recovery` 特性位【★ 必须被清掉 ★】
★ （★ 它的存在说明此后没有一次干净卸载 ★）；★ ② `df -i` 的 free 计数【★ 必须与
★ `tune2fs -l` 的 `Free inodes` 【★ 重新一致 ★】★★ —— ★ 否则只是把「不分配」换成了「记账仍不一致」 ★ ★

### 5.2 ★ 245 的 IO 自反馈风暴仍未收敛 ★

★ 实测：★ `/usr/local/sbin/disk-check.sh` 的 `find` 跑满 **66 分钟** 且**每小时新增一个**
★ ⇒ ★ 必然重叠 ★；★ 且它**只看磁盘占用 %（80% 阈值）**、★ **完全不看 inode** ★
★ ⇒ ★ **本事故对它是隐形的** ★

★ ★ **本仓已有现成补丁，但从未在 245 上应用过** ★ ★：
★ `scripts/ops/245-disk-check-hardening.sh`（★ 2026-11-26 审计轮写的 ★）★
★ ★ 实测 245 当前状态 = **未加固** ★ ★：

| 补丁项 | 245 实测 | 应有 |
|---|---|---|
| A1 `flock` 防重叠 | ★ 无 ★ | 有 |
| A2 `find` 加 `-xdev` + `timeout 120` | ★ 无 ★ | 有 |
| A3 归档删除脱离磁盘阈值 | ★ 无 ★ | 有 |
| B1/B2 全盘 `find` 加 timeout | ★ 无 ★ | 有 |
| C1 disk-check cron 频率 | ★ `17 * * * *`（每小时）★ | ★ `17 */3 * * *` ★ |
| C2 cleanup cron 错峰 | ★ `*/30 * * * *` ★ | ★ `17,47 * * * *` ★ |

★ ⇒ ★ **建议下一轮：先在本仓补一条「disk-check 也要看 inode %」的判据** ★，
★ ★ **再在 245 应用该脚本** ★ ★（★ 它改 cron 与生产脚本，★ 属需授权动作 ★）

### 5.3 ★ 备份在 RAM 里 ★

★ 备份 `/dev/shm/llm.itestu.cn.conf.bak-20261209-014449` ★ **随重启丢失** ★
★ ⇒ ★ inode 修好后应立即把备份落回 ext4 ★ ★

### 5.4 ★ 245 与 211 两套 vhost 的配置漂移 ★

★ 211 有 `proxy_request_buffering off`、★ 245 没有 ⇒ ★ 同仓两套部署靠人工同步 ★
★ ⇒ ★ **建议**：★ 把 245 的 `llm.itestu.cn.conf` 纳入本仓 `deploy/nginx/` 统一版本管理 ★
★ ★ **而【★ 本仓现存的 245 vhost 模板也缺这一行 ★】★★：★★ `deploy/nginx/active-20261004/` 与
★ `deploy/nginx/active-20261027/` 下的 245 模板 ★ **只有 `proxy_buffering off`、★ 没有
★ `proxy_request_buffering off`** ★ ⇒ ★ **也就是说【★ 照仓内模板重装一遍仍会复发 ★】★ ★

### 5.5 ★ ★ 【★ 245 其它 vhost 的同类缺陷：★ 本轮已全部闭合 ★】★★

★ ★ **本节【★ 已闭合 ★】★★：★★ 按 §3.5 的暴露面判据，★ 245 上 **11 个 vhost** 的代理
★ location 都缺 `proxy_request_buffering off`，★ 而它们 **11 个全部实测过 500 HTML**
★ ⇒ ★ **本轮已逐个补齐并逐个复验**（★ 详见 §3.5 的两张表 ★）★★

★ ★ **而【★ 处置后【★ 245 上不再有任何 vhost 会因请求体落盘而 500 ★】★★**：★★ 逐个用
★ 1.6 MB body 实测 11 个 vhost，★ **无一例再吐 nginx 的 500 HTML 页** ★ ★

★ ★★ **【★ 2026-12-09 03:5x 订正：★ 这一节的「★ 已全部闭合 ★」★ 在写成时**是错的** ★ ★★
★ ⇒ ★ **判定器当时自己还带着三个口径 bug**（★ 详见 §8.8 ★）★ ⇒ ★ 它把 245 判成「★ 零暴露面 ★」
★ ⇒ ★ **而现场复现推翻了它**：★ `brandmind:9088` ／ `pms:8090` ／ `registry:443` **三处仍在炸**
★（★ `pms:8090` 更在 `03:47:02` 被一个**真实外部客户端**（★ `111.0.232.24` ★）**踩中** ★）
★ ⇒ ★ **三处已按同款协议补齐（★ `03:51:23` ★）** ★ ⇒ ★ **终态才是真闭合：★ 判定器（★ 口径已修 ★）
★ 审计 245 的 21 个文件 ⇒ ★ **0 处** ★ ★

★ ★ **但【★ 这一节只是止血、★ 不是治根 ★】★★：★★ 根因是 245 的 inode bitmap 损坏
★ （★ 见 §3.2、§5.1 ★），★ **filesystem 不修，★ 任何「需要新建文件」的操作仍会失败**
★ —— ★ 包括 nginx 的**响应**落盘（★ `proxy_max_temp_file_size` 那一路 ★）★ ★

### 5.6 ★ 排障过程在 245 上留下的 IO 负载已清理 ★

★ 本轮为定位 inode 消费者在 245 上跑过全盘 `find`（★ 每次 24～66 分钟 ★）★ ⇒ ★ 收尾时实测
★ **两个残留 `find / -xdev` 进程（★ PID 2515855／2515870／2517092／2517107 ★）已 `kill -9` 清理** ★
★ ⇒ ★ **245 当前没有本轮遗留的 IO 风暴** ★（★ 剩下的每小时 `find` 属 `disk-check.sh` 本身，★ 见 §5.2 ★）★

### 5.7 ★ 252 上同一缺陷仍在（★ 补丁已备好、★ 待授权 ★）

★ 见 §3.5：★ 按同一判据扫描，★ **252 上有 10 个 vhost 暴露**（★ 含 `llm.itestu.cn` ★）★
★ —— ★ 补丁已在 tmpfs 副本上验证 `nginx -t` **syntax is ok ／ test is successful** ★ ★

★ **应用形态与 245 完全相同**（★ 逐文件备份到 `/dev/shm` ＋ 逐文件插一行 ＋ `nginx -t`
★ ＋ `nginx -s reload` ＋ 逐 vhost 实测 ★、★ 可用备份回退 ★）★
★ ⇒ ★ **待用户一句授权即可落地** ★ ★

★ ★ **而【★ 211 为什么【★ 不必同样处置 ★】★★**：★★ 211 的 filesystem 是 **ZFS `rpool`**、
★ inode 占用 **1%**、★ **ZFS 根本不是按 inode 分配** ⇒ ★ **它不具备触发本故障的物理条件** ★ ★

### 5.8 ★ 一条客户端侧绕行点（★ 与本事故无关、★ 但值得登记 ★）

★ `~/.codex/config.toml` 里名为 `local (llm.itestu.cn)` 的 provider 其
★ `base_url = https://llm.itestu.cn/v1` ⇒ ★ **绕过了本机 magpie**（★ 其同级 provider 全走
★ `http://127.0.0.1:3425/v1` ★）★ ⇒ ★ 这类流量**直接打到公网入口 245／211** ★

★ **本轮未改**（★ 属客户端路由策略、★ 非本事故根因 ★）★ ★

---

## 6. 给下一轮的执行清单

1. ★ **修 filesystem**：★ 申请 245 停机窗口，★ 跑 `e2fsck -f /dev/vda3`（★ 修 inode bitmap ★）
2. ★ **落备份**：★ inode 修好后，★ 把 `/dev/shm/llm.itestu.cn.conf.bak-*` 复制回 ext4 ★
3. ★ **应用 IO 收敛补丁**：★ `bash scripts/ops/245-disk-check-hardening.sh --apply`（★ 需授权 ★）
4. ★ **补 inode 判据**：★ 在本仓给 disk-check 加 inode % 检查（★ 防同类复发 ★）
5. ★ **统一两套 nginx 配置**：★ 把 245 的 vhost 纳入本仓版本管理（★ 并把 `proxy_request_buffering off`
   ★   ★ 补进仓内 245 模板 ★，★ 否则照模板重装仍会复发 ★）
6. ★ **补齐 245 其它 vhost**：★ ★ **本轮已完成** ★ —— ★ 按暴露面判据（★ §3.5 ★）把 245 上
   ★ **11 个 vhost** 全部补齐 `proxy_request_buffering off`（★ llmgo 那类多 location 的按 location 加 ★、
   ★ 其余按 server 级一行覆盖 ★）★，★ 并逐个用 1.6 MB body 复验（★ 无一例再吐 500 HTML ★）★★
7. ★ **确认客户端恢复**：★ ★ 真实客户端（★ claude ／ pi ／ opencode ★）在 `01:28` 之后的请求已全 200 ★
   ★ ★ ★ **【★ 终验已于 2026-12-09 02:24–02:45 做完、★ 见 §7 ★】**
8. ★ **给 252 补同一行**：★ 应用 §5.7 的补丁（★ 已过 `nginx -t` 校验、★ 待授权 ★）★ ★ **覆盖 10 个 vhost** ★
9. ★ **响应落盘那一路**：★ `acc.kxpms.cn` 曾出现「★ 响应落盘 ENOSPC ★」（★ `/var/lib/nginx/tmp/proxy/…` ★）
   ★ ⇒ ★ 该路要用 `proxy_max_temp_file_size 0` 处置（★ ★ 与请求体那一路是【★ 不同指令、不同语义 ★】★
   ★ ★ acc 已在本次补上、★ 其余 vhost 待裁决 ★）★★

---

## 7. ★ 终验（★ 2026-12-09 02:24–02:45 ★）：★ 真实客户端大 body ★

> ★★★ **本节回答 §6 第 7 条留下的那个缺口：★ 「★ 修复后【★ 尚未观察到一次【★ 大 body 的真实客户端请求 ★】★★」★**
> ★★★ ⇒ ★ **现已观测到、★ 且不止一次** ★★★

### 7.1 ★ 决定性读数：★ 真实 `claude-cli` 发 2.03 MB ⇒ 全程 200

| 层 | 读数 | 结论 |
|---|---|---|
| 客户端 | `claude-cli/2.1.319 (external, sdk-cli)`，★ 经本机 magpie `127.0.0.1:3425` ★ | ★ **真实客户端、★ 非 curl 探针** ★ |
| magpie 流水 | ★ `up_bytes=2,030,746` ★、★ `ms=110,348` ★ | ★ 请求体确实 > 1 MB ★ |
| 245 nginx 访问日志 | ★ `02:45:06` ⇒ `"POST /v1/chat/completions HTTP/2.0" 200` ★（★ 同 UA ★） | ★ **没有再吐 500 HTML 页** ★ |
| 211 网关 `http_request` | ★ `18:45:06Z` ⇒ `reqB=2,030,746` ⇒ **`st=200`** ★ | ★ **网关侧全程 200** ★ |
| 245 `llm-itestu-error.log` | ★ **ENOSPC = 0**、★ `tmp/proxy` 响应落盘 ENOSPC = **0** ★ | ★ 处置后**零新增** ★ |

★ ⇒ ★ **报障当时那条「★ > 1 MB ⇒ nginx 落盘 ⇒ ENOSPC ⇒ 500 HTML ★」的因果链，★ 在真实客户端上已不再复现** ★

### 7.2 ★ 而那条 400 来自上游自己的会话长度上限、★ 不是代理故障 ★

★ magpie 自己的日志（★ `~/Library/Logs/magpie/app.log` ★）写：

```
2026/12/09 02:45:06 gateway: claude's call to kaixuan/claude-opus-5-5 on kaixuan failed:
400 after 1m50.348s: kaixuan: {"message":"Upstream rejected the request for model
'claude-opus-5-5' as invalid (all 7 candidates failed). Reason: Conversation exceeds the
length limit ..."}
```

★ ⇒ ★ 这是**上游模型服务的业务级规则**（★ 「★ 会话内容超过长度上限 ★」★），★ 与本次 500 HTML 事故**无关** ★

★ **而这条 400 的上游一手证据在 211 侧（★ 不是推断、★ 是日志原字 ★）★★

```json
{"msg":"upstream_http_attempt","provider_id":587,"upstream_url":"https://apiclaude.cc/v1/messages",
 "body_bytes":2030330,"upstream_status":400}
{"msg":"anthropic streaming upstream error","status":400,"kind":"request_rejected",
 "body_preview":"{\"error\":{\"message\":\"Conversation exceeds the length limit\nThe current conversation ..."}
{"msg":"request_flow","stage":"dispatch","reason":"request_rejected","retryable":true,
 "attempt":1,"from_credential_id":31,"to_credential_id":99036}
```

★ ⇒ ★ **上游（★ `apiclaude.cc` ★）对 2,030,330 B 的请求体自己回了 400** ★
★ ⇒ ★ 网关随后**换了节点重试**（★ `reason=request_rejected`、★ `retryable=true` ★），★ 最后**7 个候选全部失败**（★ 与 magpie 那句「★ all 7 candidates failed ★」逐字对上 ★）★
★ ⇒ ★ 而 245 的 nginx 对客户端记的仍是 **200**（★ `02:45:06`、★ 922 B ★）⇒ ★ **网关把上游的错误体原样带回、★ 状态码却是 200** ★（★ 这也解释了 magpie 为什么看到的是 400 而 nginx 记的是 200 ★）★

### 7.3 ★ ★ 【★ 两条阈值线量的是【★ 不同的东西 ★】★★ ★

| 阈值 | 量的 | 位置 | 本次状态 |
|---|---|---|---|
| ★ **1 MB** ★ | ★ **请求体字节数** ★ | ★ 245 边缘 nginx 的 `client_body_buffer_size` ★ | ★ **已修**（★ `proxy_request_buffering off` ★）★ |
| ★ **会话长度上限** ★ | ★ **token 数** ★ | ★ 上游模型服务 ★ | ★ **业务规则、★ 非故障、★ 未改** ★ |

★ 实测三点（★ 全部来自 magpie 流水与 245 访问日志 ★）★：

| 请求体 | in-tokens | 结果 | 时间 |
|---|---|---|---|
| ★ `1,620,112 B` ★ | ★ **380,898** ★ | ★ **200** ★ | ★ `02:31` ／ `02:38` ／ `02:40`（★ 三次一致 ★）★ |
| ★ `2,290,782 B` ★ | ★ **9,021** ★ | ★ **200** ★ | ★ `02:24:45`（★ magpie 记 `agent=claude`、★ `client_ip=127.0.0.1`；★ **具体发起进程未定位** ★）★ |
| ★ `2,030,746 B` ★ | ★ 大量填充 ★ | ★ **400 会话长度上限** ★ | ★ `02:43:16` ／ `02:45:06` ★ |

★ ⇒ ★ **字节大 ≠ token 多**（★ 空白填充极便宜 ★）★ ⇒ ★ **上游那道上限卡的是 token、★ 不是字节** ★
★ ⇒ ★ 而**报障那次 orca 的形态**（★ `1,536,416 B` ／ input `38,483` ＋ cache_creation `90,262` ≈ **128,745 tokens** ★）
★ **落在两条线之下**（★ 字节 > 1 MB 但已被 nginx 侧修掉、★ token 远低于上游上限 ★）★ ⇒ ★ **该形态现已被实测覆盖** ★

### 7.4 ★ 245 的 filesystem 【★ 仍然坏着、★ 本节没有改变这一点 ★】★

```
$ df -i / | tail -1
/dev/vda3      6532624 6532624     0  100% /
$ touch /tmp/x_probe
touch: cannot touch '/tmp/x_probe': No space left on device
```

★ ⇒ ★ §5.1 的**离线 `e2fsck -f /dev/vda3`** **仍然是唯一的根治手段、★ 仍然待用户裁决** ★
★ ⇒ ★ 本次处置（★ `proxy_request_buffering off` ★）**只让请求体不再需要新 inode**、★ **不修 filesystem 本身** ★

### 7.5 ★ 而撞见【★ L421 那条线的实时读数 ★】★

★ 211 网关近 30 分钟有 **24×503 ＋ 2×429**（★ `02:36`–`02:39` 集中、★ UA `claude-cli/2.1.339`、★ `reqB=220,811`、★ `ms≈176–679` ★）
★ ⇒ ★ **最后一条在 `02:39:51`**、★ **其后 5 分钟内 429/503 = 0**（★ 同窗实测 `154×200` ／ `80×401` ／ `10×400` ★）★

★ ⇒ ★ 那正是 L421 记录的那条线（★ 上游 503 ⇒ 绑定级瞬时冷却 ⇒ 候选集空 ★），★ 而其修正 `4417e89de9` 在**当时**【★ 仍未部署到 211 ★】
★（★ 当时现网版本 `2.6.20-7983ee53-20261208-3442` ★）★ ⇒ ★ **若 orca 再报错、★ 形态将是 503 而不是 500 HTML** ★

★ ★★ **而【★ 这条已被并行车道消解（★ 2026-12-09 03:10 实测 ★）★★**：★★
★ ⇒ ★ 211 现网只剩一个槽 **a**（★ `llm-gateway-211-a`、★ 创建于 `03:10:10`、★ healthy、★ `0.0.0.0:8781->8781` ★）
★ ⇒ ★ 运行版本 **`2.6.20-21639f8f-20261209-3443`**（★ 含 L421 的修正 ★）
★ ⇒ ★ **部署后近 10 分钟的状态分布：★ 250×200 ／ 96×401 ／ 4×429 ／ 3×301 ／ 0×503** ★
★ ⇒ ★ **503 风暴已停**（★ 剩下的 4×429 属配额路径、★ 与本次事故无关 ★）★

### 7.6 ★ 如实登记两处「★ 未取到 ／ 未做 ★」★

1. ★ **154 的只读 `e2fsck -fn` 未取到读数**：★ 跑超 1.5 h 仍在占用那台生产机的 IO、★ 本轮**主动停止** ★
   ⇒ ★ **车队表 154 那一行留空、★ 不猜** ★
2. ★ **252 的 10 个 vhost 补丁仍未落地**：★ 生产配置未动、★ 等授权 ★

---

## 8. ★ 复发面收口（★ 2026-12-09 03:0x–03:2x ★）：★ 把判据做成工具 ★

> ★★★ 本节回答 §5.4／§6 第 8 条留下的缺口：★ 「★ 仓内模板缺这一行 ⇒ 照模板重装仍会复发 ★」
> ★★★ ⇒ ★ **已收口、★ 且顺带在 245 上挖出 9 处此前遗漏的活暴露面并已修** ★★★

### 8.1 ★ 为什么必须做成工具：★ 手工判据漏了 http 级继承 ★

★ L422 轮的手工判据是「★ `client_max_body_size` > 1 MB ⇒ 请求体必落盘 ★」，★ 扫的时候是**逐文件** grep ★
★ ⇒ ★ **漏掉了 http 级继承** ★：★ 实测 245 的 `/etc/nginx/nginx.conf` 在 http 级就有 `client_max_body_size 100m;`
★ ⇒ ★ **凡是没有自己写 `client_max_body_size` 的 vhost、★ 实际生效值是 100m ★**
★ ⇒ ★ 「★ 文件里没有这行 ★」**不等于**「★ 这个 vhost 不暴露 ★」 ★

★ ⇒ ★ 判定器：`scripts/tools/nginx_exposure_audit.py`（★ 按 http → server → location 三层**继承后**的有效值算 ★）

```
暴露 ⇔ 有 proxy_pass ∧ 有效 client_max_body_size > 1 MiB ∧ 有效 proxy_request_buffering ≠ off
```

★ ⇒ ★ 配套：`scripts/ops/nginx-exposure-audit.sh`（★ 只读、★ 远端把判定器从 stdin 喂进去、★ 远端零落盘 ★）

### 8.2 ★ ★ 【★ 工具自带两个 bug、★ 都被验证抓出来了 ★】★★

★ **诚实登记**：★ 判定器第一版有两个错、★ 而**两个都是靠交叉语料抓到的** ★

| bug | 症状 | 抓它的语料 | 修法 |
|---|---|---|---|
| ★ include 展开**只返回嵌套 include**、★ 顶层 include 全丢 ★ | ★ `--main` 口径下**一个文件都没读到**、★ 却报「无暴露面」＝**假绿** ★ | ★ 252 上 `--main` 得 0、★ `--conf` 直扫得 912 ★ | ★ 把**命中文件本身**也纳入 ★ |
| ★ 目录扫描把 `.bak` / `.disabled` / `.pre-hardening` 也当配置 ★ | ★ 252 上审出 912 处、★ 其中绝大多数**不是 nginx 会加载的文件** ★ | ★ 对照 nginx 的 `include /etc/nginx/conf.d/*.conf` 口径 ★ | ★ 目录扫描只认 `*.conf`、★ 快照要用 `--include-glob` 显式加 ★ |

★ ⇒ ★ **而这两个 bug 各自都造出过一次「★ 假绿 ★」**：★ 第一版曾把 245 判成「无暴露面」★ —— ★ **那个结论是错的** ★
★ ⇒ ★ **改用正确口径后、★ 245 的真实读数是「★ 9 处暴露面 ★」（★ 见 §8.3 ★）** ★

### 8.3 ★ ★ 【★ 245 上挖出 9 处此前遗漏的活暴露面、★ 已修 ★】★★

★ 判定器在**活着的 245** 上（★ `--main /etc/nginx/nginx.conf`、★ 17 个文件 ★）报出 **9 处**暴露面
★ ⇒ ★ **全部集中在 `llmgo.kxpms.cn.conf`**、★ 而 L422 轮修过的 10 个 location 都在 `proxy_buffering off` 的那一批里
★ ⇒ ★ **漏掉的全是「★ 只有 proxy_pass、★ 没有 buffering 三件套 ★」的薄 location ★**：

`/healthz`、★ `/readyz`、★ `/version`、★ `/metrics`、★ `/maintain-api/healthz`、★ `/maintain-api/readyz`、★ `/m/`、★ `/m-assets/`、★ `/plugins/ai-session-manager/api/`

★ **而它是真的会炸**（★ 现场实测、★ 不是推断 ★）：★ POST 1.62 MB 到 `/healthz` ⇒ ★ **HTTP 500 `text/html`** ★
★ ⇒ ★ llmgo vhost **自己的** error log 里有对应的一行：

```
2026/12/09 03:11:24 [crit] open() "/var/lib/nginx/tmp/client_body/0000746032" failed (28: No space left on device),
client: 8.136.114.245, server: llmgo.kxpms.cn, request: "POST /healthz HTTP/2.0"
```

★ **处置**（★ 与 L422 轮同款协议 ★）：★ 备份到 `/dev/shm` → ★ 逐处插 `proxy_request_buffering off;`（★ 9 处 ★）
★ → `nginx -t` ⇒ **syntax is ok ／ test is successful** → `nginx -s reload`（★ **未重启 nginx** ★）

★ **复验**：★ 重新审计 245 ⇒ **17 个文件、0 处暴露面** ★（★ **★ 这句当时是假绿、★ 03:5x 已被推翻并订正（★ 见 §8.8 ★）★★ ★）；★ 9 个 location 逐个用 2 MB body 实测 ⇒
★ **200 json ／ 401 json ／ 405 ／ 404 ／ 200 text/html（★ SPA 页、★ 不是 nginx 错误页 ★）**、★ **无一例 500 HTML** ★；
★ 且 **03:11:24 之后没有新的 `(28: No space left on device)`** ★

### 8.4 ★ ★ 【★ 一处口径订正：★ nginx 日志里没有「ENOSPC」字样 ★】★★

★ ★★ 本轮前半段我报告过「★ 245 的 ENOSPC 计数 = 0 ★」—— ★ **那个读数是空的** ★ ★★
★ ⇒ ★ nginx 的日志写的是 `open() "…" failed (28: No space left on device)`、★ **日志里根本不出现 "ENOSPC" 这个词**
★ ⇒ ★ `grep -c ENOSPC` **恒等于 0**、★ **跟有没有出事无关** ★

★ **正确口径的逐日志读数**（★ 245、★ 2026-12-09 03:1x ★）：

| error log | `(28: No space left on device)` 条数 | 最后一条 |
|---|---|---|
| ★ `llm-itestu-error.log` ★ | ★ **508** ★ | ★ `01:45:16`（★ 修复前 ★）★ |
| ★ `llmgo.kxpms.cn-error.log` ★ | ★ **290** ★ | ★ `03:11:24`（★ **本轮修前探针** ★）★ |
| ★ `pms-kxpms-error.log` ★ | ★ **1** ★ | ★ `01:43:50`（★ **响应落盘那一路** ★、★ `tmp/proxy` ★）★ |
| ★ `error.log` ★ | ★ **1** ★ | ★ `00:32:43`（★ **响应落盘那一路** ★、★ `tmp/proxy` ★）★ |
| ★ `freellm-itestu-error.log` / `k3s-console-error.log` / `pms-api-error.log` ★ | ★ 各 **1** ★ | ★ 均 `02:26:26`（★ **L422 轮自己的修前探针** ★）★ |

★ ⇒ ★ **「★ 修复后归零 ★」这个结论仍然成立、★ 但成立的是上表而不是那个空 grep ★** ★
★ ⇒ ★ 而**响应落盘那一路（★ `tmp/proxy` ★）确实炸过两次**（★ `00:32:43` ／ `01:43:50` ★）★ ⇒ ★ §5.10 那一项**仍然开着** ★

### 8.5 ★ 仓内收口（★ 纯仓内改动、★ 零生产写 ★）

| 文件 | 改动 |
|---|---|
| ★ `deploy/llmgo-245.nginx.conf` ★ | ★ 443 server 级补 `proxy_request_buffering off;`（★ 原 12 处 `proxy_pass` 全覆盖 ★）★ |
| ★ `deploy/download.kxpms.cn.nginx.conf` ★ | ★ 同款（★ 原 2 处 `proxy_pass` ★）★ |
| ★ `scripts/tools/nginx_exposure_audit.py` ★ | ★ **新增**：★ 判定器（★ 继承口径、★ include 展开、★ `--json`／`--exclude`／`--include-glob` ★）★ |
| ★ `scripts/ursmcheck/nginx_request_buffering_gate_test.go` ★ | ★ **新增**：★ 门（★ C1 负控有牙 ＋ C2 安装源零暴露面 ＋ C3 不许空跑 ★）★ |
| ★ `scripts/ops/nginx-exposure-audit.sh` ★ | ★ **新增**：★ 只读审计器（★ 本地与远端同款口径 ★）★ |

★ ⇒ ★ 门跑的是**同一个判定器**、★ 而判定器已被 **245 修前／修后副本 ＋ 活机 ＋ 252** 四个语料交叉验过 ★

### 8.6 ★ 仍然开着的（★ 本轮未动、★ 逐条登记 ★）

1. ★ **归档快照仍带暴露面**：★ `deploy/nginx/active-*/` 下的「★ 改前备份 ★」**不代改**（★ 改它等于改写历史 ★）
   ★ ⇒ ★ 但它们**在 `FIX-405-AUTH-TOKEN-20260827.md` 里是被 `scp` 用的部署来源** ★ ⇒ ★ **谁要拿它装机、★ 先跑本工具** ★
2. ★ **252**：★ 按同一口径**仍暴露**、★ 本轮**未动**（★ 待授权 ★）
3. ★ **响应落盘那一路**：★ `tmp/proxy` 炸过两次、★ 只有 `acc.kxpms.cn` 补了 `proxy_max_temp_file_size 0`、★ 其余待裁决
4. ★ **245 的 filesystem 仍是坏的**：★ `df -i /` 仍 0 free、★ `touch` 仍 ENOSPC ⇒ ★ 唯一根治仍是停机 `e2fsck -f`

### 8.7 ★ 补登两条收口证据（★ 2026-12-09 03:2x ★）

★ **① 真实 orca 客户端在修复后被跑到了（★ 被动取证、★ 不用改 orca 的任何状态 ★）★★

★ 245 的访问日志里按 UA 拆开看 `claude-cli/2.1.319 (external, orca, agent-sdk/0.3.330)`（★ **这就是报障那个客户端** ★）：

| 时段 | 读数 |
|---|---|
| ★ 修复前（★ 末条 `00:55:38` ★） | ★ **216 × 500**（★ 170 字节 HTML 错误页 ★）★ |
| ★ 修复后（★ `02:16:03`–`02:16:52` ★） | ★ **4 × 200**（★ `1437` ／ `12071` ／ `47538` ／ `978` 字节响应 ★）★ |

★ ⇒ ★ **报障的那个客户端、★ 在同一台机器、★ 经同一条链路、★ 修复后拿到的是 200** ★
★ ⇒ ★ 而它那 4 次的请求体是 **340–347 KB**（★ magpie 流水 `up_bytes` ★）★ ⇒ ★ **仍属 ≤ 1 MB、★ 本就会 200 的那一档** ★
★ ⇒ ★ 「★ orca 用**大 body** 再打一次 ★」这一格**没有由 orca 本体完成**（★ 它的 CLI 是一层编排器、★ 跑一次 agent 要建 automation 或走 GUI、★ 我**没有去改你的 orca 状态** ★）
★ ⇒ ★ **这一格由同一 SDK 家族（★ `claude-cli/2.1.319` ★）补上**：★ 真实客户端发 **2,030,746 B** ／ **2,290,782 B** ⇒ ★ 245 记 200、211 记 `st=200`、★ **无一例 500 HTML** ★
★ ⇒ ★ 而**故障形态本身与客户端无关**（★ 任何 > 1 MB 的请求体都要落盘 ★）★ ⇒ ★ **暴露面已由判定器量到 0** ★

★ **② 252 的真实读数（★ 用修正后的判定器、★ 只算 nginx 真会加载的 `*.conf` ★）★★

| 口径 | 读数 |
|---|---|
| ★ **修好的判定器 ＋ `--main`（★ 跟随 include ★）** ★ | ★ **98 个 conf ／ 90 处暴露面** ★（★ **该读数仍含两个口径 bug、★ 修好后是 100 个 conf ／ 92 处 ★** ★）★ |
| ★ **修前的判定器 ＋ `--conf` 直扫目录** ★ | ★ **575 个文件 ／ 912 处** ★（★ **被未加载的快照污染** ★：★ `.bak`／`.disabled`／`.pre-hardening` ★）★ |

★ ⇒ ★ **正确读数是 90 处**（★ 252 本轮**未动**、★ 待授权 ★）

### 8.8 ★ ★ 【★ 复核推翻「★ 零暴露面 ★」：★ 三个口径 bug ＋ 三处真实暴露面 ★】★★

> ★★★ 本节回答复核方的质疑：★ 「★ 上一版说 245 已经零暴露面、★ 但公开 POST > 1 MB 仍返回 500 HTML ★」
> ★★★ ⇒ ★ **那个结论是错的、★ 已被现场复现推翻、★ 本节把订正与处置都写全** ★★★

★ **① 错在哪：★ 判定器自己还带着三个口径 bug ★**

| bug | 机制 | 后果 |
|---|---|---|
| ★ **include 展开丢 http 级继承** ★ | ★ 被包含文件被当成**独立根**解析、★ 而非**就地拼进 http 块** ★ ⇒ ★ **http 级的 `client_max_body_size 100m` 传不进去** ★ | ★ **凡是自己没有写 `client_max_body_size` 的 vhost、★ 生效值算不出来 ⇒ ★ 被静默跳过** ★ ⇒ ★ **「★ 245 零暴露面 ★」的假绿根因** ★ |
| ★ **`client_max_body_size 0` 被当成「小」** ★ | ★ nginx 语义是「★ **不检查上限** ★」★ | ★ **`registry.kxpms.cn` 被漏掉** ★ |
| ★ **`files_scanned` 只数入口** ★ | ★ include 展开出来的文件没被计入 ★ | ★ 「★ 17 个文件 ★」这个数**偏小**、★ 掩盖了「★ 到底读了多少 ★」 ★ |

★ ⇒ ★ **前两条都是「★ 判定器看不懂 nginx 的继承语义 ★」** ★ ⇒ ★ **第三版把 include 改成「★ 就地拼进所在块 ★」**
★ ⇒ ★ 现在的行为与 nginx 一致：★ http 级 include ⇒ 它的 server 继承 http 级的设置；★ server 级 include ⇒ 它的 location 继承该 server 的设置 ★

★ **② 于是它挖出了三处真实暴露面（★ 全在 245、★ 全是「★ 公开 POST > 1 MB ⇒ 500 HTML ★」★）★★**

| vhost | 端口 | 缺口 | 证据 |
|---|---|---|---|
| ★ `brandmind-go-245.conf` ★ | ★ **9088** ★ | ★ `location /` 无 prb、★ 生效 cmbs ＝ **http 级 100m** ★ | ★ 现场复现 500 HTML ★ |
| ★ `pms-gateway.conf` ★ | ★ **8090** ★ | ★ 同上（★ `location /` ⇒ `pms_doc_backend` ★）★ | ★ **245 error.log `03:47:02` 有一条 `(28: …)`、★ 客户端是 `111.0.232.24`（★ 真实外部流量、★ 不是我们的探针 ★）** ★ |
| ★ `registry.kxpms.cn.conf` ★ | ★ **443** ★ | ★ `location /` 无 prb、★ 且 **`client_max_body_size 0` ＝ 不检查上限** ★ | ★ 现场复现 500 HTML ★ |

★ ⇒ ★ **其中 `pms:8090` 那一条最重**：★ 它说明**这个暴露面在真实业务流量上还在持续被踩**（★ 不只是我们的探针 ★）★

★ **③ 处置与复验（★ 同款协议：★ 备份 → 插入 → `nginx -t` → reload、★ **未重启 nginx** ★）★★

★ 备份：`/dev/shm/{brandmind-go-245,pms-gateway,registry.kxpms.cn}.conf.bak-20261209-035123`（★ 同时已拉回本地 `~/.cache/llm-245-nginx/` ★）
★ `nginx -t` ⇒ **syntax is ok ／ test is successful** ★ → `nginx -s reload` ★

★ **复验**：★ 判定器审计 245 的 **21 个文件 ⇒ 0 处暴露面** ★；★ 三处逐个 1.6 MB body 实测 ⇒
★ **brandmind `:9088` ⇒ 200（★ SPA 页 ★）／ pms `:8090` ⇒ 无 500 HTML（★ 上游无响应 ★）／ registry `:443` ⇒ 无 500 HTML** ★
★ ⇒ ★ 且 **`03:47:02` 之后没有任何新的 `(28: No space left on device)`** ★（★ 最后一条就是那次修前探针 ★）★

★ ★ **而【★ `pms:8090` 那个超时【★ 与本次处置无关 ★】★★**：★★ 245 的 error.log 记
★ `connect() failed (110: Connection timed out) while connecting to upstream "http://172.31.0.4:8090"`
★ ⇒ ★ **上游那个文档服务（★ `172.31.0.4:8090` ★）当前连不上** ★
★ ⇒ ★ **修之前**同一个请求会**先**在 nginx 这层因落盘失败而 500（★ 根本到不了上游 ★）
★ ⇒ ★ **修之后**请求体正常流过去、★ 变成**等上游**（★ 这才是诚实的失败形态 ★）★
★ ⇒ ★ **那是一条独立的线上故障、★ 本轮只登记不处置** ★ ★

★ **④ 判定器的负控已补到四条（★ 门里各有一条 ★）★★

| 负控 | 盯住的是 |
|---|---|
| ★ 写坏的片段（★ `--conf` ★） ★ | ★ 基本判定 ★ |
| ★ `--main` ＋ include 引入的 vhost ★ | ★ **include 展开丢顶层 ⇒ 空跑假绿** ★ |
| ★ **自己没写 cmbs、★ 继承 http 级 100m 的 vhost** ★ | ★ **include 丢继承 ⇒ 静默跳过** ★ |
| ★ **`client_max_body_size 0`** ★ | ★ **「不检查上限」被当成「小」** ★ |

★ ⇒ ★ **每一条负控都对应本轮真实踩过的坑** ★ ⇒ ★ **判定器现在是在「★ 被这四类坑打穿过 ★」之后的样子** ★

★ **⑦ 而【★ 外部视角的 `413` 不是 245 拒绝的、★ 不作证据 ★】★★：★★ 从 Mac 直连
★ `http://8.136.114.245:9088/`（★ 2.2 MB body ★）拿到的是 **413 HTML** ⇒ ★ 但 **245 的 access log 里没有这条请求、
★ error log 里也没有「too large body」** ⇒ ★ **它根本没到达 245 的 nginx**（★ 是本机链路上的中间环节 ★）
★ ⇒ ★ **证据只认 245 本机发起的探针 ＋ `nginx -T` 的权威展开 ＋ 判定器读数** ★
★ ⇒ ★ 而 `nginx -T` 里那个 9088 的 server 块【★ 现在确实有 `proxy_request_buffering off;` ★】★
★ ⇒ ★ 且它的 `client_max_body_size` 【★ 自己没有、★ 继承 http 级的 `100m` ★】★ ⇒ ★ **暴露面成立、★ 补丁必要** ★ ★

★ **⑥ 而【★ 判定阈值的前提也核过了 ★】★★：★ 判据用的是 nginx 的 `client_body_buffer_size`
★ （★ 默认 **1 MiB** ★）★ ⇒ ★ 实测 **245／252／211 三台都没有改过这个指令**（★ 全树 grep 只有我们自己写的注释命中 ★）
★ ⇒ ★ **「★ 1 MiB 阈值 ★」在三台机器上都成立** ★ ⇒ ★ 判定器里的 `--buffer-threshold` 默认值不用改 ★ ★

★ **⑤ 而【★ 这次也把车队重新量了一遍（★ 修好口径之后 ★）★★**

| 机台 | 读数 | 说明 |
|---|---|---|
| ★ **245** ★ | ★ **21 个文件 ／ 0 处** ★ | ★ 本轮处置后 ★ |
| ★ **252** ★ | ★ **100 个文件 ／ 92 处** ★ | ★ **未动**、★ 待授权（★ 上一版记的 90 处仍是旧口径 ★）★ |
| ★ **211** ★ | ★ **23 个文件 ／ 31 处** ★ | ★ **未动**；★ 但 211 是 **ZFS**、★ **不按 inode 分配** ⇒ ★ **本事故那条「inode 耗尽 ⇒ 500 HTML」的机制在 211 上不成立** ★（★ 只是落盘路径存在、★ 若 211 磁盘真满了会出现同一形态 ★）★ |

