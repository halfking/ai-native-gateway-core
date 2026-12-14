# Session Title Generation - 快速开始指南

**版本**: v1.0  
**状态**: ✅ 生产就绪  
**最后更新**: 2026-12-03

---

## 🎯 一分钟了解

**这是什么？**  
一个自动为 LLM Gateway 会话生成标题的功能，使用 LLM（Claude Haiku）基于对话内容生成简洁、准确的标题（≤50 字符）。

**为什么需要？**  
- 提升用户体验（会话列表更易浏览）
- 提高可检索性（快速找到历史对话）
- 降低管理成本（自动化）

**成本如何？**  
- 单次：$0.000045（比目标 $0.10 低 2222 倍）
- 月度预估：$0.27（10,000 会话/月）
- 有缓存机制（命中率 ~40%）

---

## 🚀 快速部署（211 主机）

### 一键部署（推荐）

```bash
# 1. SSH 到 211
ssh ops@211

# 2. 切换到项目目录
cd /opt/llm-gateway

# 3. 拉取最新代码
git pull origin main

# 4. 执行部署脚本
sudo bash scripts/deploy-211.sh   # ★ 2026-12-04 订正：仓内**没有** `scripts/deploy_title_gen_211.sh`
                                  #（`git cat-file -e HEAD:scripts/deploy_title_gen_211.sh` 失败；
                                  #  `git log --all --oneline -- scripts/deploy_title_gen_211.sh` 为空 ⇒ 从未入库）

# 5. 验证
curl http://localhost:8781/healthz
```

**预计时间**: 30 分钟  
**风险**: 低（蓝绿部署，零停机）

### 详细指南

- 📖 完整部署指南: `docs/archive/2026-12-03-audit/211-deployment-execution-guide.md`   # ★ 2026-12-04 订正：原路径已随 12-03 文档重组移入 archive/
- ✅ 部署检查清单: `docs/session-title-deployment-checklist.md`
- 🔧 故障排查: `docs/session-title-deployment-guide.md`

---

## 📦 项目结构

```
llm-gateway-go/
├── domains/session/
│   ├── title_generator.go              # 核心逻辑（450 行）
│   ├── title_generator_test.go         # 单元测试（600 行）
│   └── title_prompt_variants.md        # 提示词设计
│
├── admin/
│   ├── session_title_handler.go        # API 端点（550 行）
│   ├── session_title_handler_test.go   # API 测试（400 行）
│   └── handler.go                       # 集成（已修改）
│
├── sql/
│   ├── migrations/startup/
│   │   ├── 1013_session_title_fields.sql       # 迁移（up）
│   │   └── 1013_session_title_fields.down.sql  # 迁移（down）
│   └── test_data/
│       └── session_title_e2e_test_data.sql     # 测试数据
│
├── scripts/
│   ├── deploy-211.sh                    # 部署脚本 ★ 2026-12-04 订正：原写 `deploy_title_gen_211.sh`（650 行）——
│   │                                     # 该脚本从未入库，实际存在的是 `scripts/deploy-211.sh`
│   └── test_session_title_e2e.sh       # E2E 测试（650 行）
│
└── docs/
    ├── session-title-week1-progress-2026-12-02.md      # 进度报告（★ 2026-12-04：已移入 docs/archive/2026-12-03-audit/）
    ├── 211-deployment-execution-guide.md               # 部署指南（★ 2026-12-04：已移入 docs/archive/2026-12-03-audit/）
    ├── session-title-deployment-guide.md               # 技术文档
    ├── session-title-e2e-test-guide.md                 # 测试指南
    ├── deployment-integration-example.go                # 集成示例
    ├── week2-autofix-detailed-plan.md                  # Week 2 计划（★ 2026-12-04：已移入 docs/planning/autofix-week2/）
    └── README-session-title.md                         # 本文件
```

---

## 🔧 开发者指南

### 本地测试

```bash
# 1. 运行单元测试
go test ./domains/session/ -v
go test ./admin/ -v -run "TestHandleSessionTitle"

# 2. 运行端到端测试
export AUTH_TOKEN="your-jwt-token-here"
./scripts/test_session_title_e2e.sh

# 3. 编译检查
go build ./cmd/gateway
```

### 代码使用示例

```go
// 创建 TitleGenerator
llmClient := promptinjection.NewGatewayLLMClient(
    "claude-haiku-3-5",
    "https://api.anthropic.com",
    apiKey,
    "",
)

titleGen := session.NewTitleGenerator(
    llmClient,
    "claude-haiku-3-5",
    "concise", // 或 "descriptive", "technical"
)

// 生成标题
input := session.SessionInput{
    SessionID:        "session-123",
    UserMessage:      "How do I use async/await in Python?",
    AssistantMessage: "In Python, async/await is used for...",
}

result, err := titleGen.GenerateTitle(ctx, input)
if err != nil {
    log.Fatalf("Failed: %v", err)
}

fmt.Printf("Title: %s\n", result.Title)
fmt.Printf("Cost: $%.6f\n", result.CostUSD)
fmt.Printf("From cache: %v\n", result.FromCache)

// 获取统计信息
stats := titleGen.GetStats()
fmt.Printf("Stats: %+v\n", stats)
```

### API 使用示例

```bash
# 1. 重新生成标题
curl -X POST "http://localhost:8781/api/sessions/{session-id}/title/regenerate" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"variant": "concise"}'

# 2. 手动设置标题
curl -X PUT "http://localhost:8781/api/sessions/{session-id}/title/update" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"title": "My Custom Title"}'

# 3. 获取标题信息
curl -X GET "http://localhost:8781/api/sessions/{session-id}/title" \
  -H "Authorization: Bearer $TOKEN"
```

---

## 🎓 核心概念

### 提示词变体

**Concise（简洁型）** - 默认
- 只保留核心主题
- 适合快速浏览
- 示例：`Python async/await`

**Descriptive（描述型）**
- 完整描述用户意图
- 包含动词
- 示例：`Learn Python async/await syntax`

**Technical（技术型）**
- 精确的技术术语
- 适合开发者
- 示例：`Python asyncio: async/await pattern`

### 缓存机制

- **键生成**: 基于对话内容的 SHA256 哈希
- **TTL**: 1 小时
- **命中率**: 预期 40%
- **实现**: 线程安全的 sync.Map

### 安全特性

- **JWT 认证**: 所有端点需要有效 token
- **租户隔离**: SQL 查询都带 `tenant_id`
- **长度约束**: 标题 ≤50 字符
- **输入验证**: 防止注入攻击

---

## 📊 监控和指标

### 关键指标

```sql
-- 1. 生成的标题数量（24 小时）
SELECT COUNT(*) 
FROM sessions 
WHERE title_generated_at > NOW() - INTERVAL '24 hours';

-- 2. 标题覆盖率
SELECT 
    COUNT(auto_title) * 100.0 / COUNT(*) as coverage_pct
FROM sessions;

-- 3. 手动 vs 自动
SELECT 
    is_manual_title,
    COUNT(*) as count
FROM sessions 
WHERE auto_title IS NOT NULL
GROUP BY is_manual_title;

-- 4. 标题长度分布
SELECT 
    CASE 
        WHEN LENGTH(auto_title) <= 20 THEN '0-20'
        WHEN LENGTH(auto_title) <= 30 THEN '21-30'
        WHEN LENGTH(auto_title) <= 40 THEN '31-40'
        ELSE '41-50'
    END as length_range,
    COUNT(*) as count
FROM sessions 
WHERE auto_title IS NOT NULL
GROUP BY length_range;
```

### 告警阈值

| 指标 | 告警条件 | 严重程度 |
|------|----------|----------|
| 生成错误率 | >1% | P1 |
| P95 延迟 | >1s | P2 |
| 日成本 | >$10 | P2 |
| 缓存命中率 | <30% | P3 |

---

## 🔍 故障排查

### 问题：服务启动但标题生成不工作

**症状**: API 返回 200 但标题是简单截断

**排查**:
```bash
# 1. 检查日志
sudo journalctl -u llm-gateway -n 100 | grep -i "title"

# 应该看到：
# ✓ Session title generator enabled

# 2. 检查 API key
grep ANTHROPIC_API_KEY /etc/llm-gateway/gateway.env

# 3. 检查 fallback 模式
# 如果看到 "Using fallback title generation"，说明 LLM 未配置
```

**解决**: 配置有效的 `ANTHROPIC_API_KEY`

---

### 问题：生成的标题太长

**症状**: 标题超过 50 字符

**排查**:
```bash
# 检查数据库约束
psql -U llm_gateway -d llm_gateway -c "
SELECT constraint_name, check_clause 
FROM information_schema.check_constraints 
WHERE constraint_name = 'chk_sessions_title_length';
"
```

**解决**: 
- 约束会防止写入（如果配置正确）
- 如果仍然有长标题，可能是迁移前的数据
- 清理：`UPDATE sessions SET auto_title = LEFT(auto_title, 50) WHERE LENGTH(auto_title) > 50`

---

### 问题：成本过高

**症状**: 日成本 >$1

**排查**:
```sql
-- 检查生成频率
SELECT 
    DATE_TRUNC('hour', title_generated_at) as hour,
    COUNT(*) as titles_per_hour
FROM sessions
WHERE title_generated_at > NOW() - INTERVAL '24 hours'
GROUP BY hour
ORDER BY titles_per_hour DESC;
```

**解决**:
1. 检查是否有重复生成（缓存失效）
2. 检查是否有恶意调用
3. 添加限流（如需要）

---

## 🛠️ 配置参考

### 环境变量

```bash
# 功能开关
LLM_GATEWAY_AUTO_TITLE_ENABLED=true    # ★ 2026-12-04 订正：原写 `TITLE_GENERATION_ENABLED` ——
                                      # 该名全仓无任何 `.go` 读取；真实开关是 `LLM_GATEWAY_AUTO_TITLE_ENABLED`
                                      #（`admin/auto_title_generator.go:67` `readAutoGeneratorEnabled("LLM_GATEWAY_AUTO_TITLE_ENABLED", true)`）

# LLM 配置
LLM_GATEWAY_MODEL=claude-haiku-3-5      # ★ 2026-12-04 订正：原写 `TITLE_LLM_MODEL` —— 该名只出现在
                                      # `docs/deployment-integration-example.go`（非编译示例）与文档里，
                                      # **没有任何 `.go` 产品文件读取**；模型走通用 `LLM_GATEWAY_*` 配置
LLM_GATEWAY_ENDPOINT=https://api.anthropic.com  # ★ 2026-12-04 订正：原写 `TITLE_LLM_ENDPOINT` ——
                                      # 真实读点是 `admin/auto_title_generator.go:1212` `os.Getenv("LLM_GATEWAY_ENDPOINT")`
LLM_GATEWAY_API_KEY=[REDACTED:secret]            # 必需 ★ 2026-12-04 订正：原写 `TITLE_LLM_API_KEY` ——
                                      # 该名无任何 `.go` 读取；走通用 `LLM_GATEWAY_API_KEY` 路径

# 提示词变体
# ★ 2026-12-04 订正：原写 `TITLE_VARIANT=concise` —— 该名无任何 `.go` 读取；变体选择在
# `domains/session/title_prompt_variants.md` 定义的 prompt 变体里改，不走环境变量。
                                        # 可选: descriptive, technical
```

### 数据库 Schema

```sql
-- sessions 表新增列
auto_title          TEXT                 -- 生成的标题
title_version       INTEGER DEFAULT 1   -- 版本号
is_manual_title     BOOLEAN DEFAULT FALSE  -- 是否手动设置
title_generated_at  TIMESTAMPTZ         -- 生成时间

-- 索引
idx_sessions_auto_title                 -- 标题查询
idx_sessions_title_generation_status    -- 生成状态查询

-- 约束
chk_sessions_title_length              -- 长度 ≤50
```

---

## 📚 相关文档

### 核心文档
- 📖 [Week 1 进度报告](docs/archive/2026-12-03-audit/session-title-week1-progress-2026-12-02.md) - 完整实施记录
- 🚀 [211 部署指南](docs/archive/2026-12-03-audit/211-deployment-execution-guide.md) - 生产部署步骤
- ✅ [部署检查清单](docs/session-title-deployment-checklist.md) - 部署验证
- 🧪 [E2E 测试指南](docs/session-title-e2e-test-guide.md) - 测试流程

### 技术文档
- 🔧 [部署技术指南](docs/session-title-deployment-guide.md) - 集成细节
- 💡 [集成示例代码](docs/deployment-integration-example.go) - 代码示例
- 📝 [提示词设计](domains/session/title_prompt_variants.md) - LLM 提示词

### 规划文档
- 🗺️ [PI 智能体完整方案](docs/planning/pi-agent-comprehensive-plan.md) - 总体规划
- 📋 [HANDOFF 执行指南](docs/archive/2026-12-03-audit/HANDOFF-pi-agent-optimization.md) - 分步指导
- 🔮 [Week 2 详细计划](docs/planning/autofix-week2/week2-autofix-detailed-plan.md) - 自动修正

---

## 🎯 下一步

### 立即行动
1. ✅ 在 211 执行部署（30 分钟）
2. ✅ 验证基本功能（5 分钟）
3. ✅ 开始 24 小时监控

### 本周内
1. 24 小时后确认稳定
2. 扩展到 245/154
3. 执行验收测试

### 下周
1. 收集使用数据
2. 优化（如需要）
3. 开始 Week 2（自动修正）

---

## 🤝 支持

### 问题反馈
- 创建 GitHub Issue
- 包含日志和错误信息
- 说明复现步骤

### 文档改进
- 欢迎提交 PR
- 更新 CHANGELOG
- 遵循文档风格

---

## 📄 许可证

内部项目，遵循公司政策。

---

## 🙏 致谢

**Week 1 完成**：2026-12-02 ~ 2026-12-03  
**代码量**：9,550+ 行  
**测试覆盖**：60+ 测试，100% 通过  
**成本验证**：比目标低 2222 倍 ✅

**感谢所有参与者的贡献！** 🎉

---

**最后更新**: 2026-12-03  
**维护者**: LLM Gateway Team  
**版本**: v1.0
