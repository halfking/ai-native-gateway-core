# MCP 网关批判式审计 —— 第九轮（Round 9）实施计划

## 起点基线

- `HEAD` ＝ `ba49519503`（L486 台账笔，第八轮代码笔 `6a69ce9ca1` 已合入 main）
- 工作树干净
- 号段：`L487`／「第 356 轮」四查全 0 ⇒ 沿用

## 本轮定位

前八轮的模式是「发现一个新洞 ⇒ 修 ⇒ 加一条用例」。第九轮换一个模式：
**复审第六轮（R6-4）的脱敏修法本身** ⇒ 找出「R6-4 只覆盖了工具描述、
漏了适配器描述与输入 schema」这一条 ⇒ 并顺带复核第八轮的 R8-1 白名单口径
在**第三条错误面**上的覆盖情况。

## 本轮待办

- [x] T1：复审 R6-4（控制面发现面脱敏）⇒ 找出 R6-4 **只覆盖了 `Tool.Description`**
- [x] T2：复审 R8-1（上游错误体白名单）⇒ 复核覆盖面（★ 覆盖面**完整**，本轮不动 ★）
- [x] T3：复审 bootstrap 引导面的滥用控制 ⇒ 找出 IP 限流可被 XFF 伪造绕过
- [x] T4：修 T1/T3 找到的缺陷
- [x] **T4b：复审本轮自己的初版实现 ⇒ 找出 R9-5（schema 用了错的脱敏器 ⇒ 改写契约）
  与 R9-6（IPv6 对端永远不被采信）★ 这两条是本轮**自己**发现的 ★**
- [x] T5：负控实跑（改坏 ⇒ 必须变红 ⇒ 还原后 sha256 逐字节一致）
- [x] T6：读数（build / vet / gofmt / go test / race / cmd/gateway 子集）
- [x] T7：文档同步（`docs/mcp-gateway/04-operations.md` ＋ `.env.example` ＋ 第九轮审计报告）
- [x] T8：部署引擎接线（`MCP_GATEWAY_TRUSTED_PROXY_CIDRS` 读/写/注入）＋ 判据门
- [ ] T9：台账（AGENTS.md L487 段块 ＋ 完整性基线行）
- [ ] T10：commit / merge --no-ff / push main
- [ ] T11：211 标准脚本部署 ＋ 只读验收
- [ ] T12：handoff 提示词（下一轮）
- [ ] T13：HTML 图表总结（改动 ＋ 遗留）

## 本轮定案的缺陷

| 编号 | 缺陷 | 修法 |
|---|---|---|
| R9-1 | 控制面**适配器**描述（`Description` / `Instructions`）不过脱敏器 ⇒ 上游／registry 声明的 PII 直达调用方（`/catalog` `/adapters` `/adapters/{name}`） | 新增 `maskAdapterForControl`，与 `maskToolForControl` **共用同一条**脱敏路径 |
| R9-2 | 控制面**单条**工具视图（`GET /tools/{name}`）不过脱敏器 ⇒ 与**列表面**口径分裂（同一个字段，列表面已脱敏、单条面未脱敏） | 单条面走 `maskToolForControl` |
| R9-3 | 控制面**输入 schema**（`input_schema`）不过脱敏器 ⇒ schema 的 `description` / `default` / `example` 可带 PII | schema 脱敏（★ 修法经 R9-5 修正 ★） |
| R9-4 | bootstrap 引导面**无条件信 `X-Forwarded-For` 第一跳** ⇒ 每 IP 限流可被伪造头绕过 ⇒ 免认证申请面可被无限打 | 改为「只在直接对端属于可信代理网段时才信 XFF」，否则回落 `RemoteAddr`；★ 部署引擎接线 + 判据门 ★ |
| **R9-5** | **★ 本轮复审初版实现时发现 ★**：R9-3 的初版把 schema 交给**值级**脱敏器 `MaskJSONResult` ⇒ ⇒ **四条契约破坏**（属性名被改写 / 数字字面量变字符串 / `required` 标识符被改写 / `enum` 取值被改写）⇒ ⇒ **改写契约**而非脱敏 | 新增 `maskSchemaFreeText`（`mcp/schema_mask.go`）——**结构感知**：只脱敏自由文本取值位，键名/标识符/数字字面量一律原样 |
| **R9-6** | **★ 本轮复审初版实现时发现 ★**：`splitHostPort` 用 `LastIndex(":")` ⇒ IPv6 的 `[::1]:8080` 切出 host=`[::1]` ⇒ `net.ParseIP` 恒 nil ⇒ **IPv6 对端永远不被采信**（配了 `::1/128` 也不行） | 改用 `net.SplitHostPort`（标准库自带 IPv6 括号处理） |

## 不改边界

- 默认 Profile／转发广播聚合／fail-open 只用于外部账本／工具允许表的通配语义／
  管理令牌裁决人 `"admin"`／未登记工具由上游裁定
- 零生产写／零 schema 变更／零凭据轮换（部署只换二进制）
- `domains/secretmask` 的 20 字符下限**不动**（那是刻意的防误伤）

