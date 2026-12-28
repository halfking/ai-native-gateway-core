# 协议转换合规性测试方案

> 创建日期：2026-12-28  
> 目标：验证各厂商协议规则在双向转换中的合规性和数据完整性  
> 2026-12-28 第二轮对齐订正：IR 变异 harness 实测 7 个（原写 9）；覆盖率实测 82.2%（原写 82.3%）。

## 1. 背景与动机

### 1.1 现有测试覆盖

项目已有完善的协议转换测试：
- `internal/ir/comprehensive_roundtrip_test.go`：往返幂等性测试（4×5 矩阵）
- `internal/ir/production_replay_test.go`：真实会话回放
- 7 个 IR 变异 harness：验证守卫有效性
- 覆盖率门禁：≥75%（实测 82.2%）

### 1.2 识别的缺口

现有测试主要关注**转换的正确性**，但对以下方面的显式验证不足：

1. **厂商规则合规性**
   - OpenAI：`model` 和 `messages` 必填、角色值枚举、`tool_call_id` 引用完整性
   - Anthropic：`max_tokens` 必填、消息角色交替约束、首消息必须是 user
   - Gemini：`contents` 结构、`functionCall` 格式
   - Responses API：`previous_response_id`、状态字段
   - Ollama：流式响应的 `done` 字段

2. **数据完整性检查**
   - 关键字段（system、user、assistant、tools）不丢失
   - 工具调用和工具结果的配对完整性
   - 多模态内容（图片、文件）的保留

3. **错误场景处理**
   - 格式错误的输入
   - 缺失必填字段
   - 非法引用（tool_call_id 不存在）
   - 不支持的功能（如 Anthropic 不支持 logprobs）

4. **边界值测试**
   - 空内容
   - 超长文本
   - 特殊字符
   - 零值参数

## 2. 测试策略

### 2.1 测试原则

- ✅ **使用合成样例**：不依赖真实上游，可重复
- ✅ **隔离环境**：在测试进程内运行，无外部依赖
- ✅ **显式断言**：每个规则都有对应的测试用例
- ✅ **错误报告**：不支持或有损的情况明确记录
- ✅ **符合项目风格**：使用标准 Go testing，不引入新依赖

### 2.2 测试范围

#### 客户端 → 厂商转换

| 源协议 | 目标协议 | 测试重点 |
|--------|----------|----------|
| OpenAI | Anthropic | system 字段迁移、tool_calls → tool_use、max_tokens 注入 |
| OpenAI | Gemini | 消息 → contents/parts、tool_calls → functionCall |
| OpenAI | Responses | 并行 function_call 合并、status 字段 |
| Anthropic | OpenAI | tool_use → tool_calls、system 提取 |
| Anthropic | Gemini | 内容块转换、角色映射 |
| Gemini | OpenAI | functionCall → tool_calls、parts 合并 |
| Responses | OpenAI | 拆分并行 function_call |

#### 厂商 → 客户端转换

| 源协议 | 目标协议 | 测试重点 |
|--------|----------|----------|
| Anthropic 响应 | OpenAI | content 块 → message.content、stop_reason 映射 |
| Gemini 响应 | OpenAI | candidates → choices、finishReason 映射 |
| OpenAI 响应 | Responses | choices → 并行结构 |

### 2.3 测试分类

#### T1：厂商规则合规性测试

**测试文件**：`internal/ir/vendor_rules_test.go`（新增）

**测试用例**：
- `TestOpenAI_RequiredFields`：验证 model、messages 必填
- `TestOpenAI_RoleEnum`：验证角色值枚举
- `TestOpenAI_ToolCallIntegrity`：验证工具调用完整性
- `TestAnthropic_MaxTokensRequired`：验证 max_tokens 必填
- `TestAnthropic_MessageAlternation`：验证消息角色交替
- `TestAnthropic_FirstMessageUser`：验证首消息必须是 user
- `TestGemini_ContentStructure`：验证 contents/parts 结构
- `TestGemini_FunctionCallFormat`：验证 functionCall 格式

#### T2：数据完整性测试

**测试文件**：`internal/ir/data_integrity_test.go`（新增）

**测试用例**：
- `TestIntegrity_SystemPreserved`：system 消息跨协议保留
- `TestIntegrity_UserMessagesPreserved`：所有 user 消息保留
- `TestIntegrity_AssistantMessagesPreserved`：所有 assistant 消息保留
- `TestIntegrity_ToolsPreserved`：工具定义保留
- `TestIntegrity_ToolCallPairing`：工具调用和结果配对
- `TestIntegrity_MultimodalContent`：多模态内容保留

#### T3：错误场景测试

**测试文件**：`internal/ir/error_handling_test.go`（新增）

**测试用例**：
- `TestError_MalformedJSON`：格式错误的 JSON
- `TestError_MissingRequired`：缺失必填字段
- `TestError_InvalidReference`：非法 tool_call_id 引用
- `TestError_UnsupportedFeature`：不支持的功能
- `TestError_VendorError`：厂商错误响应

#### T4：边界值测试

**测试文件**：`internal/ir/boundary_test.go`（新增）

**测试用例**：
- `TestBoundary_EmptyContent`：空内容
- `TestBoundary_LongContent`：超长文本（10KB+）
- `TestBoundary_SpecialCharacters`：特殊字符
- `TestBoundary_ZeroValues`：零值参数
- `TestBoundary_MaxNesting`：最大嵌套深度

## 3. 实施计划

### 3.1 阶段一：现有测试审计（已完成）

- ✅ 分析现有测试覆盖
- ✅ 识别缺口
- ✅ 确认测试策略

### 3.2 阶段二：测试用例扩展（建议）

**方案 A：扩展现有测试**（推荐）

在现有测试文件中增加缺失的用例：
- 在 `parse_openai_test.go` 中增加必填字段和角色枚举测试
- 在 `parse_anthropic_test.go` 中增加消息约束测试
- 在 `comprehensive_roundtrip_test.go` 中增加数据完整性断言
- 在 `client_error_fix_test.go` 中增加错误场景

**方案 B：新增独立测试文件**

创建新的测试文件（如上述 T1-T4），保持测试组织清晰。

**方案 C：混合方案**

- 简单的规则验证：扩展现有测试
- 复杂的端到端场景：新增测试文件

### 3.3 阶段三：CI 集成

**选项 1：纳入现有门禁**

```makefile
guards-ir-conversion: ## IR 协议转换层守卫
	# ... 现有 harness ...
	$(GO) test ./internal/ir -run 'TestOpenAI_|TestAnthropic_|TestGemini_' -count=1
	$(GO) test ./internal/ir -run 'TestIntegrity_' -count=1
	$(GO) test ./internal/ir -run 'TestError_' -count=1
	$(GO) test ./internal/ir -run 'TestBoundary_' -count=1
```

**选项 2：新增独立 target**

```makefile
test-vendor-compliance: ## 厂商规则合规性测试
	$(GO) test ./internal/ir -run 'Vendor|Integrity|Error|Boundary' -v -count=1

guards-ir-conversion: test-vendor-compliance
	# ... 现有 harness ...
```

### 3.4 阶段四：文档与维护

- 在本文档中记录每个测试用例的覆盖范围
- 在 `CHANGELOG.md` 中记录测试增强
- 更新 CI 配置文档

## 4. 未覆盖项与限制

### 4.1 已知限制

1. **真实网络调用**：测试不会调用真实厂商 API
   - 原因：成本、速度、可重复性
   - 替代：使用合成样例 + 生产回放测试

2. **流式响应完整测试**：流式转换的完整端到端测试有限
   - 原因：流式测试复杂度高
   - 现有：`internal/ir/stream_test.go` 有基础覆盖

3. **并发场景**：并发转换的压力测试
   - 现有：`-race` 检测器覆盖基础并发安全
   - 未覆盖：高并发下的性能和正确性

4. **协议版本演进**：厂商 API 版本变化
   - 策略：通过生产回放测试 + 变异测试快速检测

### 4.2 明确不支持的转换

以下场景因协议差异无法完全支持，需要显式文档化：

1. **Ollama → 其他协议（请求侧）**
   - 原因：仓内无 Ollama 请求侧 parser
   - 状态：不支持，需要时补充

2. **跨协议的厂商特定字段**
   - 例：OpenAI 的 `logprobs` → Anthropic（不支持）
   - 策略：丢弃不支持的字段，记录日志

3. **有损转换**
   - Gemini 工具 ID 是合成的 → 往返后 ID 不保持
   - Anthropic system 在顶层 → OpenAI 在消息数组

## 5. 验收标准

### 5.1 测试通过标准

- ✅ 所有新增测试用例通过
- ✅ 覆盖率保持 ≥75%（不降低）
- ✅ 变异测试全部捕获（N/N）
- ✅ CI 绿色

### 5.2 质量标准

- ✅ 每个厂商规则都有显式测试
- ✅ 关键数据字段的完整性有断言
- ✅ 错误场景有明确的预期行为
- ✅ 边界值测试覆盖典型异常输入

### 5.3 文档标准

- ✅ 测试覆盖范围清晰记录
- ✅ 未覆盖项显式列出
- ✅ 不支持场景有明确说明

## 6. 执行建议

### 6.1 立即可行的行动

1. **扩展现有测试**（成本最低）
   ```bash
   # 在现有测试文件中增加用例
   vim internal/ir/parse_openai_test.go
   # 增加 TestParseOpenAI_RequiredFieldsValidation
   # 增加 TestParseOpenAI_RoleEnumValidation
   ```

2. **运行现有测试并分析覆盖率**
   ```bash
   go test ./internal/ir -coverprofile=coverage.out
   go tool cover -html=coverage.out -o coverage.html
   # 查看哪些分支未覆盖
   ```

3. **审查生产回放测试夹具**
   ```bash
   ls internal/ir/testdata/
   # 确认是否包含边界场景
   ```

### 6.2 中期改进

1. 创建独立的合规性测试文件
2. 增加错误注入测试
3. 扩展边界值测试

### 6.3 长期维护

1. 随厂商 API 更新测试
2. 根据生产问题补充测试用例
3. 定期审查测试覆盖率

## 7. 附录：测试用例模板

### 7.1 厂商规则测试模板

```go
func TestVendor_RuleName(t *testing.T) {
	body := []byte(`{...}`)
	
	// Step 1: 解析
	ir, err := ParseXXX(body)
	if err != nil {
		t.Fatal(err)
	}
	
	// Step 2: 序列化
	wire, err := SerializeYYY(ir)
	if err != nil {
		t.Fatal(err)
	}
	
	// Step 3: 验证规则
	var out map[string]interface{}
	if err := json.Unmarshal(wire, &out); err != nil {
		t.Fatal(err)
	}
	
	// 断言：显式验证厂商规则
	if _, ok := out["required_field"]; !ok {
		t.Error("required field missing")
	}
}
```

### 7.2 数据完整性测试模板

```go
func TestIntegrity_FieldName(t *testing.T) {
	// 准备富输入
	input := []byte(`{...}`)
	
	// 解析 → 转换 → 解析
	ir1, _ := ParseSource(input)
	wire, _ := SerializeTarget(ir1)
	ir2, _ := ParseTarget(wire)
	
	// 断言：关键字段保留
	if ir1.FieldName != ir2.FieldName {
		t.Errorf("field not preserved: got %v, want %v", ir2.FieldName, ir1.FieldName)
	}
}
```

## 8. 结论

项目现有的协议转换测试已经非常完善（82.2% 覆盖率 + 变异测试）。本方案识别的缺口主要在**显式规则验证**和**数据完整性断言**。

**推荐行动**：
1. ✅ 扩展现有测试文件（成本低、收益高）
2. ✅ 增加显式的厂商规则断言
3. ✅ 文档化已知限制和不支持场景

**不推荐**：
- ❌ 创建大量新文件（增加维护成本）
- ❌ 引入新的测试框架（破坏一致性）
- ❌ 实现真实网络调用测试（成本高、不稳定）
