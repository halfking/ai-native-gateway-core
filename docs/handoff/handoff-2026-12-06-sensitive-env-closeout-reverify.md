# Handoff: llm-gateway-go 敏感 env 三件事轮 —— 收尾复验（L384／第 255 轮）

> ★ 生成时间：2026-12-06 17:4x（Asia/Shanghai）
> ★ 台账块：`AGENTS.md` L384（主档首块）／第 255 轮
> ★ 本轮提交：`8a95b44d4b`（`docs(agents): L384 台账块（第 255 轮）……`）
> ★ 远端终态：`origin/main` ＝ `8a95b44d4bed4ddbb587c2a277e90adf77ac78bb`（推后 `git ls-remote` 与本地 HEAD 逐字对拍一致）

---

## 1. 一句话结论

交接文档留下的三条待办，**两条已闭合、一条仍缺 owner 登录态**：
245 的 unit 指令口径统一**已发生**（产物级实测）、245／154 的直改功能回归**全绿**（两端真机）、
154 徽标的**渲染条件与产物字节**已闭合，但**页面像素级渲染读数**因缺登录态仍未闭合。

---

## 2. 本轮起点与前提校正（交接里的快照已过时，全部以实测为准）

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

## 4. 未闭合项（逐条，勿当已完成）

1. **154 徽标的页面像素级渲染读数** —— 缺 owner 登录态。
   浏览器标签页已交到 owner 手上（`https://llm.kxpms.cn/admin/usage-enhanced`，登录弹窗开着）。
   本轮 `ask_user` **60 秒超时自动选中「已登录完成」** ⇒ **那不是 owner 答复**；
   随即复检页面，**登录弹窗仍在、数据区仍报 `authentication required`** ⇒ 判定未登录 ⇒ **保持未闭合**。
2. **245／154 的浏览器点击级直改复验** —— 缺这两台的登录态浏览器会话。
   本轮做的是**同端点、同 payload 的 API 全链路等价复验**（两端全绿）⇒ **API 层等价 ≠ 点击路径已验证** ⇒ 如实留作未闭合。
3. **既有红（登记不代改）**：`TestDocsSnapshotLedgerMatchesReality` 指 `docs/architecture/plugin-ui-runtime.md` 含行号引用但没登记
   ⇒ **基线树复跑逐字相同**（stash 掉本轮 AGENTS.md 后复跑）⇒ **本轮零新增红** ⇒ 归属对侧 `e868cee5b`／huangxt。
4. **沿用既有 owner 裁决项**（全部未代改）：S12（A／B）、请求路径的空租户回落、S01 的 p95 判据、S06 判据口径、
   生产 admin 口令轮换、停机期 nil 指针 panic 真凶行、W4。
5. **本轮零部署、零 schema 变更、零产品代码改动；生产写有（245／154 各一次 preview→apply→恢复原值），但已全部恢复原值。**

---

## 5. 台账纪律（本轮的可复用记录）

- **取号**：四查 `L384`／「第 255 轮」全 0（主档段头 ＋ 归档档段头 ＋ manifest ＋ 声明册 ＋ 提交信息**两链**并查）⇒ 终取该号。
- **让号**：本车道**先暂取** `L383`／「第 254 轮」（四查全 0）⇒ 落笔前 rebase 时**声明册文件冲突** ⇒
  查实对侧提交 `86ee772251` 逐字「L383 台账块（第 254 轮）」⇒ 对侧已占 ⇒ **后登者让号**（沿 L332／L334／L338／L344 先例）⇒ 复四查后终取 `L384`。
- **冲突解算**：只在 `scripts/ursmcheck/archive_declare_ledger.tsv` 一处 ⇒ 解法＝**保留上游侧**（对侧那行 `L361` 声明）、撤掉本车道那两条。
- **★ 一条本轮实测的纪律：「声明即承诺，未兑现的声明必须撤」★**
  本车道按「余量仅 6,315B」先登记了归档 `L372`／`L381` 两条声明；
  但 rebase 后实测主档已被对侧归档 `L361` 降到 408,043B（余量 116,245B）⇒ 本轮块体装得下 ⇒ 归档非必需
  ⇒ **已撤两条声明**，并逐字核对声明册与 `origin/main` 完全一致（`git diff --stat` 空）。
  不撤就会在库里留下一条「说了要归档、实际没归档」的假记录。
- **体积**：517,973B →（对侧归档 L361 后）408,043B → 落笔后 **424,810B**（余量 99,478B）⇒ **本轮无需归档**。
- **复合锚门首跑红 1 条**（`scripts/deploy-seamless.sh:1580` 是纯行号锚）⇒ 改写为 shell 标识符锚
  `scripts/deploy-seamless.sh:1643#canonical_unit_file` ＋ `scripts/deploy-seamless.sh:1656#drift-repair` ⇒ 绿。
  **★ 口径要点：★ 复合锚对非 Go/Python 文件的判据是「锚文本须出现在引用行及其后 3 行」⇒ shell 函数名 `do_deploy` 不被认（它既不是 Go 符号也不是 `def`/`class`）★**
- **门读数**：台账门族（`TestAgentsMd|TestArchive|TestRound`）**ok 7.263s**；
  `TestDocsSnapshotLedgerMatchesReality` 红 1 条（既有红、基线树逐字相同）。
- **推送**：全程只推 fast-forward（每笔推前 `git fetch` ＋ `git rev-list --left-right --count` 做 FF 检查）；
  推后 `git ls-remote origin refs/heads/main` 与本地 HEAD 逐字一致。

---

## 6. 下一轮的天然入口

1. **154 徽标的像素级渲染读数** —— 需 owner 在浏览器标签页完成登录（标签页已在 owner 手上，登录弹窗开着）；
   登录后打开 `/admin/usage-enhanced`，核对徽标文案是否为「request_metrics · 2026-11-30 ~ 2026-12-06」
   （**注意：日期区间随当天数据变、判的是渲染形态不是这串旧字面**），并取控制台 0 error 与网络层 0 failed/4xx/5xx 读数。
2. **245／154 的点击级复验** —— 用各自登录态点一遍系统配置页的 preview→apply，再核对 `/etc/llm-gateway-go/env` 与备份文件。
   提醒：**245 是双写**（`/etc/llm-gateway-go/env` ＋ `/opt/llm-gateway-go/.env`）、**154 是单文件**。
3. **复验脚本**已在两端 `/root/lgw{245,154}_envwrite_regress.py`（已修 py3.6 兼容问题，RC=0）⇒ 下轮可直接复跑。
   注：脚本最后一步读的是 **jsonl 日志**，而审计真落点是 **DB** ⇒ 读数应以 `psql` 为准。
4. **既有红**：`docs/architecture/plugin-ui-runtime.md` 的快照登记（归属对侧，需 owner 或对侧车道处置）。
5. **台账下一号**：先跑四查（主档段头／归档档段头／manifest／声明册／提交信息两链并查），
   再 `wc -c AGENTS.md` 确认余量；**体积读数用定点迭代收敛**（写入数字会改变自身大小）。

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
| 台账块 | `AGENTS.md` L384（第 255 轮） |

---

## 8. 风险与注意

- **并行车道持续活跃**：本轮远端在整轮里推进多次，**推送前必须重新 `git fetch` 并做 FF 检查**；
  冲突多半落在 `scripts/ursmcheck/archive_declare_ledger.tsv` 与 `AGENTS.md` 两处。
- **两端 admin 口令与本机 env 不同** ⇒ 不要试图在本机用 `LLM_GATEWAY_ADMIN_PASSWORD` 登录 245／154。
- **154 的 systemd 是 219** ⇒ unit 里若出现 `ReadWritePaths=` 会被**静默忽略**（不报错、只是不生效）——这是本轮修的那条坑。
- **本机跑不完 `verify.sh` 全量与 `go test ./scripts/ursmcheck/` 全量包**（既有状况：600s 后 panic timeout）
  ⇒ 门读数只给子集 ⇒ **不声称「全仓门族全绿」**。
