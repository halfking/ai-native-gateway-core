# 08 徽标的浏览器内原样复现 —— 两半证据（L354 轮）

**对象**：`maestro/flows/08-admin-data-ops.yaml` 里那条断言
「Assert that id: usage-enhanced-projection-source is visible」
（元素在 `web/src/views/admin/UsageEnhancedView.vue` 的 `data-testid="usage-enhanced-projection-source"`）。

**为什么这份证据要单独入库**：maestro 的产物目录 `maestro/reports/` 被 `maestro/.gitignore` 的
`reports/` 规则忽略 ⇒ **产物默认不进仓** ⇒ 「证据不进仓等于没有」。
L354 轮把两半产物**复制**到本目录（原件仍在 `maestro/reports/` 里）。

---

## 一、`修复前-080403/` —— 真缺陷的浏览器内原样复现

来源：`maestro/reports/20261205-080403.Zuebuu/`
（2026-12-05 08:04 的 mock 栈 Maestro 跑；`summary.txt` 逐字
`08-admin-data-ops  rc=1  FAILED=1  WARNED=1`）

| 文件 | 内容 |
| --- | --- |
| `summary.txt` | 该次跑的汇总 |
| `08-admin-data-ops.log` | 完整 flow 日志（徽标那一步是 FAILED） |
| `screen-hierarchy-step-036-usage-enhanced-projection-source.json` | **失败那一步的 UI 层级快照** |
| `screenshot-step-036-usage-enhanced-projection-source.png` | 失败那一步的截图 |

**关键逐字证据**（在 UI 层级 JSON 的 `attributes.text` 里）：

> 用量增强数据没能加载出来，请重试（原因：`event: messagedata: {"type":"queue_snapshot","ts":"2026-12-05T00:05:27.262268619Z","queue":{"enabled":true,"wired":true,...

⇒ **真 Chrome 里那个响应的开头就是 SSE 帧**（`event: message` ＋ `data: {...}`）
⇒ 前端 `JSON.parse` 必然失败 ⇒ **徽标永不渲染**。

**时间线钉死**：L349 的 SSE 封门修复笔 `00ace12424`（2026-12-05 13:03:15）**晚于**这次跑
（报告目录名是本地时间）⇒ **这次跑的确实是修复前的二进制** ⇒ 这是真缺陷的复现，不是量具误报。

---

## 二、`修复后-170752/` —— 修复后的浏览器级复验（徽标渲染）

来源：`maestro/reports/20261205-170752-mock-only/`
（2026-12-05 17:07 的 mock 栈 Maestro 跑；`summary.txt` 逐字
`08-admin-data-ops  rc=0  FAILED=0  WARNED=2`）

| 文件 | 内容 |
| --- | --- |
| `summary.txt` | 该次跑的汇总（rc=0） |
| `08-admin-data-ops.log` | 完整 flow 日志（**徽标那一步是 COMPLETED**） |
| `screen-hierarchy-step-101-daily-terminal-source.json` | 当次唯一 WARNED 那步的 UI 层级快照 |
| `screenshot-step-101-daily-terminal-source.png` | 同上那步的截图（对帐页**正常渲染**、无 SSE 污染） |

**关键逐字证据**（在 flow 日志里）：

> Assert that id: usage-enhanced-projection-source is visible... COMPLETED

⇒ **徽标在真 Chrome 里渲染出来了。**

### 两条 WARNED 的定性（★ 如实登记 ★）

1. `Tap on (Optional) id: reconciliation-mode-daily... WARNED`
   —— mock 栈的 capabilities 实测逐字 `{"cost_reconciliation": false}`、**没有**
   `daily_reconciliation_default` ⇒ 日对账面板压根不渲染 ⇒ 该 optional tap 找不到元素。
2. `Assert that (Optional) id: daily-terminal-source is visible... WARNED`
   —— 该断言**在当天不可达**：徽标由 `report.projection` 决定，而日报端点对**当天**按口径拒绝
   （实测响应体逐字 `daily reconciliation requires a completed calendar day`）。
   ⇒ 该产品口径已改由**活栈门 G6**（`tests/mock-system-test/run-mock-only.sh` 的 `gate`）守：
   对**已结束的日**必须返回 `version=request-reconciliation-v2` 且
   `projection.source=request_metrics`；对**当天**必须不得返回终版日报。

---

## 二bis、`修复后-重建镜像复验-173424/` —— 覆盖到**当前产品代码**的复验（L355 轮）

来源：`maestro/reports/20261205-173424-mock-only/`
（2026-12-05 17:34 的 mock 栈 Maestro 跑；`summary.txt` 逐字
`08-admin-data-ops  rc=0  FAILED=0  WARNED=3`）

**为什么要再跑一次**：上一节用的二进制是**现成镜像**（构建于 2026-12-05 14:03 CST）
⇒ 它**不含** 14:07 落地的 L350 租户口径修复 ⇒ 「徽标渲染」这个结论只覆盖到 14:03 的产品代码。
L355 轮修掉了「构建卡死」（构建上下文 10GB ⇒ 491MB）⇒ 镜像重建路径恢复可用 ⇒
**新镜像建于 2026-12-05T09:32:26Z ＝ 17:32 CST** ⇒ **含 14:07 起的全部产品代码** ⇒ 在它上面复跑：

| 文件 | 内容 |
| --- | --- |
| `summary.txt` | 该次跑的汇总（rc=0） |
| `08-admin-data-ops.log` | 完整 flow 日志（**徽标那一步仍是 COMPLETED**） |
| `step-101-assertCondition-daily-terminal-source.png` | 当次 WARNED 那步的截图（对帐页**正常渲染**、无 SSE 污染） |

> Assert that id: usage-enhanced-projection-source is visible... COMPLETED

⇒ **徽标在含当前产品代码的二进制上仍渲染** ⇒ L354 轮登记的覆盖范围缺口闭合。

★ **同帧说明**：该次跑里 step-097／step-098／step-101 三张截图**逐字相同**
（md5 `cd30993ec7ea56d9edbd3c25e269d9f1`）⇒ 只保留 step-101 一张。

---

## 三、复现方式（可重跑）

```bash
# 1) 起 mock 栈（★ 不要导出 MOCK_GO_IMAGE 等变量 —— 那是**构建基础镜像**、不是产物镜像 ★）
bash tests/mock-system-test/run-mock-only.sh up
bash tests/mock-system-test/run-mock-only.sh gate      # G1–G6 全绿

# 2) 跑 08 flow（★ 真 Chrome / CDP ★）
export JAVA_HOME=/Users/niuer/.local/jdk/jdk-21.0.12.1+Contents/Home
bash maestro/run-mock-only.sh maestro/flows/08-admin-data-ops.yaml
```

**口径边界（★ 必须写明 ★）**：修复后这次复验用的二进制是**现成镜像**
`lgw-mock-only-gateway:local`（构建于 2026-12-05 06:03:39Z ＝ 14:03 CST）
⇒ 它**含** 13:03 的 L349 SSE 修复、**不含** 14:07 落地的 L350 租户口径修复
⇒ 「徽标渲染」这个结论**只覆盖到 14:03 的产品代码** ⇒ 重建镜像后须复跑一次。
