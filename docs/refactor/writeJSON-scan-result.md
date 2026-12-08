# writeJSON/writeError 重构扫描结果

**执行时间**: 2026-12-08  
**任务**: 统一 16+ 个 writeJSON/writeError 变体为 1 个 ErrorResponse

---

## 1. 扫描统计

| 指标 | 数量 |
|------|------|
| writeJSON/writeError 函数定义 | 70 |
| 总调用点（含 vendor） | 5,481 |
| 需迁移调用点（排除 vendor） | ~830 (估算) |

---

## 2. 发现的 16+ 个变体

### 2.1 核心 HTTP 响应变体

| # | 文件 | 行号 | 函数签名 | 用途 |
|---|------|------|----------|------|
| 1 | `domains/streaming/handler.go` | 8798 | `writeJSON(w, status int, data any)` | 流式处理成功响应 |
| 2 | `domains/streaming/handler.go` | 9373 | `writeErrorJSON(w, status int, requestID, msg, errType, code string)` | 流式处理错误响应 |
| 3 | `domains/streaming/handler.go` | 9471 | `writeErrorJSONCtx(ctx, w, status int, requestID, errType, messageKey string, templateData map[string]any)` | 带上下文的错误响应 |
| 4 | `domains/streaming/handler.go` | 9476 | `writeErrorJSONWithDebug(w, status int, requestID, msg, errType, code string, debug map[string]any)` | 带调试信息的错误响应 |
| 5 | `domains/streaming/handler.go` | 9507 | `writeErrorJSONWithKind(w, status int, requestID, msg, errType, code, kind string, debug map[string]any, extras ...map[string]any)` | 带类型标记的错误响应 |
| 6 | `domains/streaming/handler.go` | 10125 | `writeErrorJSONWithKindProto(proto string, w, ...)` | 带协议版本的错误响应 |
| 7 | `cmd/prompt-optimizer/main.go` | 348 | `writeJSON(w, status int, payload any)` | 提示词优化器响应 |
| 8 | `cmd/gateway/telemetry_fallback_buffer_handler.go` | 164 | `writeJSON(w, status int, body any)` | 遥测缓冲处理器响应 |
| 9 | `taskprofile/handler.go` | 443 | `writeJSON(w, payload any)` | 任务概要响应（无状态码） |
| 10 | `domains/contextagent/http.go` | 29 | `writeJSON(w, status int, payload any)` | 上下文代理响应 |
| 11 | `internal/pmscontrolplane/handler.go` | 1023 | `writeJSON(w, status int, v any)` | PMS 控制平面响应 |
| 12 | `internal/userscriptcapture/handler.go` | 131 | `writeJSON(w, status int, v any)` | 用户脚本捕获响应 |
| 13 | `internal/httpx/writejson.go` | 31 | `WriteJSON(w, status int, contentType string, v any) error` | 通用 HTTP 响应（带 Content-Type） |
| 14 | `internal/handlers/quality_handler.go` | 667 | `writeJSON(w, status int, v interface{})` | 质量处理器响应 |
| 15 | `api/approval_handler.go` | 607 | `writeJSON(w, status int, data interface{})` | 审批处理器响应 |
| 16 | `api/webhooks/wechat_callback.go` | 333 | `writeJSON(w, status int, data interface{})` | 微信回调响应 |
| 17 | `api/webhooks/feishu_callback.go` | 279 | `writeJSON(w, status int, data interface{})` | 飞书回调响应 |

### 2.2 MCP/RPC 专用变体

| # | 文件 | 行号 | 函数签名 | 用途 |
|---|------|------|----------|------|
| 18 | `mcp/server.go` | 1039 | `writeRPCResult(w, status int, id, result json.RawMessage)` | MCP RPC 成功响应 |
| 19 | `mcp/server.go` | 1049 | `writeRPCError(w, status int, id json.RawMessage, rpcErr *RPCError)` | MCP RPC 错误响应 |
| 20 | `mcp/server.go` | 1054 | `writeRPCErrorWithHeaders(w, status int, id json.RawMessage, rpcErr *RPCError, headers map[string]string)` | 带自定义头的 RPC 错误 |

### 2.3 工具/测试脚本变体（文件 I/O，非 HTTP）

| # | 文件 | 行号 | 函数签名 | 用途 |
|---|------|------|----------|------|
| 21 | `cmd/tools/propose-supplier-prices/main.go` | 605 | `writeJSON(path string, v any) error` | 写入 JSON 文件 |
| 22 | `cmd/compression-bench/main.go` | 824 | `writeJSON(path string, s summary) error` | 写入基准测试结果 |
| 23 | `cmd/sessionmeta-bench/annotator.go` | 110 | `writeJSONLines[T any](path string, values []T) error` | 写入 JSON Lines 文件 |
| 24 | `installer/internal/launcher/api/api.go` | 277 | `writeJSON(w, v any)` | 安装器 API 响应（无错误处理） |

### 2.4 特殊用途变体

| # | 文件 | 行号 | 函数签名 | 用途 |
|---|------|------|----------|------|
| 25 | `docs/troubleshooting/integration-example.go` | 262 | `writeErrorJSONEnhanced(...)` | 文档示例代码 |
| 26 | `autoupdate/installer.go` | 378 | `writeVersionFiles(release *Release, versionJSON []byte) error` | 写入版本文件 |

---

## 3. ErrorResponse 统一接口设计

### 3.1 核心结构

```go
// internal/response/error_response.go
package response

type ErrorResponse struct {
    StatusCode int         `json:"status"`
    Message    string      `json:"message"`
    Data       interface{} `json:"data,omitempty"`
    Timestamp  int64       `json:"timestamp"`
}

func WriteJSONError(w http.ResponseWriter, statusCode int, message string, data interface{}) error
func WriteJSON(w http.ResponseWriter, statusCode int, data interface{}) error
```

### 3.2 设计原则

1. **单一职责**: 仅处理 HTTP JSON 响应
2. **向后兼容**: 响应格式保持现有字段
3. **类型安全**: 返回 `error` 以便调用方处理编码失败
4. **统一头部**: 自动设置 `Content-Type: application/json; charset=utf-8`

### 3.3 不在统一范围内的变体

| 变体类型 | 原因 | 处理方式 |
|---------|------|----------|
| 文件 I/O (`writeJSON(path, v)`) | 非 HTTP 响应 | 保持独立，考虑迁移到 `internal/fileutil` |
| MCP RPC (`writeRPCResult/Error`) | 特殊协议格式 | 保持独立，符合 JSON-RPC 2.0 规范 |
| 文档示例 (`docs/troubleshooting/`) | 示例代码 | 更新为引用新接口 |
| 安装器 API (`installer/`) | 独立模块 | 低优先级迁移 |

---

## 4. Phase 2 迁移计划（17 批次）

### 批次划分原则
- **按域隔离**: 每批迁移 1 个完整的 handler/domain
- **测试验证**: 每批迁移后运行该模块的单元测试和集成测试
- **渐进式**: 从低风险模块到高风险核心模块

### 迁移批次清单

| 批次 | 文件/模块 | 预估调用点 | 风险等级 | 负责人 |
|------|----------|-----------|---------|--------|
| 1 | `api/approval_handler.go` | ~20 | 低 | TBD |
| 2 | `api/webhooks/wechat_callback.go` | ~10 | 低 | TBD |
| 3 | `api/webhooks/feishu_callback.go` | ~10 | 低 | TBD |
| 4 | `internal/handlers/quality_handler.go` | ~30 | 低 | TBD |
| 5 | `internal/userscriptcapture/handler.go` | ~15 | 低 | TBD |
| 6 | `internal/pmscontrolplane/handler.go` | ~40 | 中 | TBD |
| 7 | `taskprofile/handler.go` | ~25 | 中 | TBD |
| 8 | `domains/contextagent/http.go` | ~20 | 中 | TBD |
| 9 | `cmd/gateway/telemetry_fallback_buffer_handler.go` | ~10 | 中 | TBD |
| 10 | `cmd/prompt-optimizer/main.go` | ~15 | 低 | TBD |
| 11 | `domains/streaming/handler.go` (writeJSON) | ~100 | 高 | TBD |
| 12 | `domains/streaming/handler.go` (writeErrorJSON) | ~150 | 高 | TBD |
| 13 | `domains/streaming/handler.go` (writeErrorJSONCtx) | ~80 | 高 | TBD |
| 14 | `domains/streaming/handler.go` (writeErrorJSONWithDebug) | ~50 | 高 | TBD |
| 15 | `domains/streaming/handler.go` (writeErrorJSONWithKind) | ~100 | 高 | TBD |
| 16 | `domains/streaming/handler.go` (writeErrorJSONWithKindProto) | ~50 | 高 | TBD |
| 17 | `internal/httpx/writejson.go` (全局替换) | ~105 | 中 | TBD |

**总计**: ~830 调用点

---

## 5. 迁移步骤（单批次）

### 5.1 自动化脚本模板

```bash
#!/bin/bash
# migrate-batch-N.sh

TARGET_FILE="api/approval_handler.go"
BACKUP_FILE="${TARGET_FILE}.bak"

# 1. 备份原文件
cp "$TARGET_FILE" "$BACKUP_FILE"

# 2. 添加 import
sed -i '' '/^import (/a\
    "llm-gateway-go/internal/response"
' "$TARGET_FILE"

# 3. 替换函数调用（示例）
sed -i '' 's/h.writeJSON(w, 400, ErrorPayload{/response.WriteJSONError(w, 400, /g' "$TARGET_FILE"

# 4. 删除旧的 writeJSON 方法定义
sed -i '' '/func (h \*ApprovalHandler) writeJSON/,/^}/d' "$TARGET_FILE"

# 5. 格式化
gofmt -w "$TARGET_FILE"

# 6. 运行测试
go test ./api/... -v
```

### 5.2 手动验证检查清单

- [ ] import `internal/response` 已添加
- [ ] 所有 `writeJSON` 调用已替换为 `response.WriteJSON` 或 `response.WriteJSONError`
- [ ] 旧的 `writeJSON` 方法定义已删除
- [ ] 编译通过 (`go build`)
- [ ] 单元测试通过 (`go test`)
- [ ] 集成测试通过（如有）
- [ ] 本地手动测试 API 端点

---

## 6. 风险与缓解措施

| 风险 | 影响 | 缓解措施 |
|------|------|----------|
| 响应格式不兼容 | 客户端解析失败 | 保持现有 JSON 字段不变，增量添加 `timestamp` |
| 大规模迁移引入 bug | 生产故障 | 分 17 批渐进式迁移，每批测试验证 |
| `domains/streaming` 高风险 | 核心流式 API 受影响 | 安排在最后 6 个批次，增加手动测试覆盖 |
| 性能退化 | 响应延迟增加 | 新接口无额外计算，仅统一结构体字段 |

---

## 7. 成功指标

- [ ] 70 个函数定义减少到 2 个（`WriteJSON`, `WriteJSONError`）
- [ ] 830 个调用点全部迁移完成
- [ ] 所有单元测试通过
- [ ] 集成测试通过率 100%
- [ ] 生产环境零故障
- [ ] 代码行数减少 ~500 行

---

## 8. 时间线

| 阶段 | 时间 | 任务 |
|------|------|------|
| Phase 1 | Day 1 | ✅ 设计 ErrorResponse + 生成本报告 |
| Phase 2 | Day 2-5 | 迁移批次 1-10（低中风险） |
| Phase 3 | Day 6-8 | 迁移批次 11-17（高风险） |
| Phase 4 | Day 9 | 全量测试 + 生产部署 |

---

## 9. 下一步行动

1. **立即**: Commit Phase 1 结果
   ```bash
   git add internal/response/error_response.go docs/refactor/writeJSON-scan-result.md
   git commit -m "refactor(writeJSON): Phase 1 - 设计 ErrorResponse 统一接口"
   ```

2. **Day 2 开始**: 执行 Phase 2 批次 1（`api/approval_handler.go`）

3. **持续跟踪**: 更新本文档的批次负责人和完成状态

---

## 10. 2026-12-09 12h 审计轮裁定（★ 本节为后续追加 ★）

> ★ 取源分支：`huangzhouzixuan/wahoo`（17 笔提交／255 文件／+4886 −4559）
> ★ 本节记录该分支的**最终处置**，★ 供后续轮次接手时**不必重走一遍** ★。

### 10.1 结论：★ 方向保留，实现重做，230 文件迁移**不合并** ★

★ **方向正确** ★：★ 仓内确有 16+ 个 writeJSON／writeError 变体（★ 本文档 §2 的
扫描证据逐条可查 ★），★ 收敛到一个统一出口**确实有价值** ★。

★ **但分支的第一版实现有三条硬伤** ★（★ 2026-12-09 12h 审计轮实测 ★）：

| # | 缺陷 | 实测证据 | 后果 |
|---|---|---|---|
| ① | **改了响应体形状** | 分支 HEAD 的 `ErrorResponse` 产出 `{"status":400,"message":"boom","timestamp":...}`；★ 而迁移前 `admin.writeError` 产出 `{"error":{"detail":"boom"}}` ★ | ★ admin 前端 API 客户端 `web/src/api/_core.ts:414` 逐字读 **`j.error.detail`** ⇒ ★ **所有 admin 错误文案变成空串** ★ |
| ② | **写头顺序反了** | 分支第一版 `w.WriteHeader(status)` **之后**才 `json` 编码 | ★ 编码失败时**状态码已提交** ⇒ ★ 客户端拿到「200 + 半截 body」★ |
| ③ | **形状不是单一的** | ★ 全仓实测：迁移前**各包信封各不相同** ★ —— admin `{"error":{"detail"}}`／approval `{"error":"<msg>"}`（★ 平铺字符串 ★）／goalrun `{error,code,message}`／hostedtask `{error:{request_id,message,type,code}}`／attachments `{"error":{"code","message"}}` ★ | ★ 统一成**一个**形状 ⇒ ★ 等于**同时改掉 5 套既有契约** ★，★ 而分支只改了其中被 AST 扫到的那些 ⇒ ★ **部分改、部分不改** ★ ⇒ ★ 契约成了碎片 ★ |

★ **分支实测失败项** ★（★ 在分支树上实跑 ★）：
- `TestTurnDigest_QueryErrorReturns500` ⇒ **红**（★ 读 `error.detail` 得到空串 ★）
- `TestSessionExtractionStatusDBFailureNotFoldedIntoExtractedFalse` ⇒ **红**
  （★ 源码文本扫描型守卫 ★，★ 迁移把字面量 `writeError(w, …, "database query failed")`
  换成了 `response.WriteJSONError(w, …)` ★）
- 另：`admin/auth.go` 分支 HEAD 有一处**注释被插进行内**的畸形写法
  （★ `respapi. //<注释>` 后接 `WriteJSONError(...)` ★）——★ 能编译（★ Go 允许
  行尾注释后换行继续表达式 ★）但 **gofmt 不净** ★。

### 10.2 本轮实际落地（三件）

1. **保留并重做 `internal/response`** —— ★ 新增本包（★ 契约保持版 ★）：
   - ★ 错误信封**仍是** `{"error":{"detail":...}}`（★ 带 code 时
     `{"error":{"code":...,"detail":...}}` ★）★ ⇒ ★ **前端读得到** ★；
   - ★ **先 marshal、后写头**（★ 与 `internal/httpx.WriteJSON` 同语义 ★）；
   - ★ 钉测 5 条（★ 信封形状／code 字段／无 code 不出空键／marshal 失败不提交
     状态码／成功体逐字不变 ★）⇒ ★ `go test ./internal/response/` 全绿 ★。
2. **保留本文档**（★ 扫描证据本身有价值 ★，★ 且 §2 的清单是后续逐包迁移的地图 ★）。
3. **230 文件的机械迁移** ⇒ ★ **不合并** ★：★ 它把 5 套既有契约**同时**改掉，
   ★ 而其中至少 2 套（★ admin 的 `{"error":{"detail"}}` ★ 与 goalrun 的
   `{error,code,message}` ★）★ 各自都有消费方（★ 前端 ★／★ 客户端 ★）★★
   ⇒ ★ 逐包迁移必须**按包核对各自消费方**后单独做，★ 不能一次 AST 扫完就推 ★。

### 10.3 后续接手者的入口

- ★ **不要**把分支第一版的 `ErrorResponse`（★ `status`/`message`/`timestamp` ★）
  合进主干 ★ —— ★ 那正是缺陷本身 ★。
- ★ 要继续迁移的话，★ **逐包**做 ★：★ 每个包先确认「它迁移前的信封是什么」
  （★ 见本文档 §2 ★）⇒ ★ 新包按**该包原形状**提供出口 ⇒ ★ 再迁调用点 ★。
- ★ 每迁一个包，★ 必须跑**该包的单测** ＋ `internal/frontendcontractguard`
  （★ 它是前端契约的权威门 ★）★。
