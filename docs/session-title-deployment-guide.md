# Session Title Generator 部署集成指南

**文档版本**: v1.0  
**创建日期**: 2026-12-03  
**状态**: Day 12-13 交付物

---

## 📋 目录

1. [概述](#概述)
2. [集成步骤](#集成步骤)
3. [环境变量配置](#环境变量配置)
4. [代码集成](#代码集成)
5. [部署验证](#部署验证)
6. [回滚方案](#回滚方案)

---

## 概述

本指南说明如何将 Session Title Generator 集成到生产环境，包括：
- 在 `cmd/gateway/main.go` 中注入 TitleGenerator
- 配置环境变量
- 蓝绿部署步骤
- 验证和监控

**预计时间**: 2-4 小时

---

## 集成步骤

### Step 1: 在 main.go 中注入 TitleGenerator

**位置**: `cmd/gateway/main.go`

**找到 admin handler 初始化的位置**（通常在 `main()` 函数中）：

```go
// 在 main() 函数中，找到类似这样的代码：
adminHandler := admin.NewHandler(db)

// 或者：
adminHandler := &admin.Handler{
    // ... 其他字段初始化
}
```

**添加 TitleGenerator 初始化和注入**：

```go
// ============================================================================
// Session Title Generator 初始化（2026-12-03，Migration 1013）
// ============================================================================

// 1. 创建 LLM 客户端（用于标题生成）
var titleGenerator *session.TitleGenerator

// 检查是否启用标题生成功能
titleGenEnabled := os.Getenv("TITLE_GENERATION_ENABLED") != "false" // 默认启用

if titleGenEnabled {
    // 读取配置
    titleLLMModel := getEnv("TITLE_LLM_MODEL", "claude-haiku-3-5")
    titleLLMEndpoint := getEnv("TITLE_LLM_ENDPOINT", "https://api.anthropic.com")
    titleLLMAPIKey := os.Getenv("TITLE_LLM_API_KEY") // 可选，使用主 API key
    titleVariant := getEnv("TITLE_VARIANT", "concise") // concise/descriptive/technical

    // 如果未指定专用 key，使用主 LLM API key
    if titleLLMAPIKey == "" {
        titleLLMAPIKey = os.Getenv("ANTHROPIC_API_KEY")
    }

    // 创建 LLM 客户端
    if titleLLMAPIKey != "" {
        llmClient := promptinjection.NewGatewayLLMClient(
            titleLLMModel,
            titleLLMEndpoint,
            titleLLMAPIKey,
            "", // baseURL（空则使用 endpoint）
        )

        // 创建 TitleGenerator
        titleGenerator = session.NewTitleGenerator(
            llmClient,
            titleLLMModel,
            titleVariant,
        )

        log.Printf("Session title generator initialized (model=%s, variant=%s)",
            titleLLMModel, titleVariant)
    } else {
        log.Println("WARNING: TITLE_LLM_API_KEY not set, title generation will use fallback mode")
    }
} else {
    log.Println("Session title generation disabled (TITLE_GENERATION_ENABLED=false)")
}

// 2. 注入到 admin handler
if titleGenerator != nil {
    adminHandler.SetTitleGenerator(titleGenerator)
    log.Println("Session title generator injected into admin handler")
} else {
    log.Println("Session title generator not available (fallback mode will be used)")
}

// ============================================================================
```

**完整示例**（插入到 main.go 的正确位置）：

```go
package main

import (
    "context"
    "log"
    "os"
    
    "github.com/kaixuan/llm-gateway-go/admin"
    "github.com/kaixuan/llm-gateway-go/domains/promptinjection"
    "github.com/kaixuan/llm-gateway-go/domains/session"
    // ... 其他导入
)

func main() {
    // ... 前面的初始化代码（数据库、配置等）

    // 初始化 admin handler
    adminHandler := admin.NewHandler(db)
    
    // ... 其他依赖注入 ...

    // ========================================================================
    // Session Title Generator 集成（2026-12-03）
    // ========================================================================
    if titleGen := initTitleGenerator(); titleGen != nil {
        adminHandler.SetTitleGenerator(titleGen)
        log.Println("✓ Session title generator enabled")
    } else {
        log.Println("⚠ Session title generator disabled (fallback mode)")
    }
    // ========================================================================

    // ... 后续代码（启动服务器等）
}

// initTitleGenerator 初始化标题生成器
// 返回 nil 表示禁用或配置错误（将使用 fallback）
func initTitleGenerator() *session.TitleGenerator {
    // 检查功能开关
    if os.Getenv("TITLE_GENERATION_ENABLED") == "false" {
        return nil
    }

    // 读取配置
    model := getEnv("TITLE_LLM_MODEL", "claude-haiku-3-5")
    endpoint := getEnv("TITLE_LLM_ENDPOINT", "https://api.anthropic.com")
    variant := getEnv("TITLE_VARIANT", "concise")
    
    // API Key（优先使用专用 key，否则使用主 key）
    apiKey := os.Getenv("TITLE_LLM_API_KEY")
    if apiKey == "" {
        apiKey = os.Getenv("ANTHROPIC_API_KEY")
    }
    if apiKey == "" {
        apiKey = os.Getenv("LLM_API_KEY") // 通用 key
    }

    if apiKey == "" {
        log.Println("WARNING: No API key found for title generation")
        return nil
    }

    // 创建 LLM 客户端
    llmClient := promptinjection.NewGatewayLLMClient(
        model,
        endpoint,
        apiKey,
        "", // baseURL
    )

    // 创建 TitleGenerator
    titleGen := session.NewTitleGenerator(llmClient, model, variant)
    
    log.Printf("Title generator config: model=%s, variant=%s, endpoint=%s",
        model, variant, endpoint)
    
    return titleGen
}

// getEnv 获取环境变量，如果不存在则返回默认值
func getEnv(key, defaultValue string) string {
    if value := os.Getenv(key); value != "" {
        return value
    }
    return defaultValue
}
```

---

## 环境变量配置

### 生产环境（211/245/154）

在 `gateway.env` 或 systemd 配置中添加：

```bash
# ============================================================================
# Session Title Generation 配置（2026-12-03）
# ============================================================================

# 功能开关（默认启用）
TITLE_GENERATION_ENABLED=true

# LLM 配置
TITLE_LLM_MODEL=claude-haiku-3-5
TITLE_LLM_ENDPOINT=https://api.anthropic.com

# API Key（可选，默认使用主 ANTHROPIC_API_KEY）
# TITLE_LLM_API_KEY=sk-ant-...

# 提示词变体（concise/descriptive/technical）
TITLE_VARIANT=concise

# ============================================================================
```

### 开发环境

在本地 `.env` 文件中：

```bash
# Session Title Generation（开发）
TITLE_GENERATION_ENABLED=true
TITLE_LLM_MODEL=claude-haiku-3-5
TITLE_LLM_ENDPOINT=https://api.anthropic.com
TITLE_LLM_API_KEY=sk-ant-api03-your-dev-key
TITLE_VARIANT=concise
```

### 测试环境

```bash
# Session Title Generation（测试）
TITLE_GENERATION_ENABLED=true
TITLE_LLM_MODEL=claude-haiku-3-5
TITLE_LLM_ENDPOINT=https://api.anthropic.com
TITLE_LLM_API_KEY=sk-ant-api03-your-test-key
TITLE_VARIANT=concise
```

### 配置说明

| 环境变量 | 默认值 | 说明 | 必需 |
|----------|--------|------|------|
| `TITLE_GENERATION_ENABLED` | `true` | 功能总开关 | 否 |
| `TITLE_LLM_MODEL` | `claude-haiku-3-5` | 使用的 LLM 模型 | 否 |
| `TITLE_LLM_ENDPOINT` | `https://api.anthropic.com` | API 端点 | 否 |
| `TITLE_LLM_API_KEY` | （继承主 key）| API 密钥 | 推荐 |
| `TITLE_VARIANT` | `concise` | 提示词变体 | 否 |

**关键点**：
- 如果不设置 `TITLE_LLM_API_KEY`，会尝试使用 `ANTHROPIC_API_KEY`
- 如果所有 API key 都没有，将使用 fallback 模式（简单截断）
- Fallback 模式不调用 LLM，成本为零，但标题质量较低

---

## 代码集成验证

### 本地验证

**1. 编译检查**：
```bash
cd cmd/gateway
go build .

# 应该没有编译错误
```

**2. 运行服务**：
```bash
# 设置必需的环境变量
export ANTHROPIC_API_KEY="your-key"
export TITLE_GENERATION_ENABLED=true

# 启动服务
./gateway

# 查看启动日志
# 应该看到：
# ✓ Session title generator enabled
# Title generator config: model=claude-haiku-3-5, variant=concise, ...
```

**3. 验证注入**：

创建临时测试端点（可选）：
```go
// 在 admin handler 中添加调试端点
func (h *Handler) handleDebugTitleGenerator(w http.ResponseWriter, r *http.Request) {
    if h.titleGenerator == nil {
        w.Write([]byte("TitleGenerator: NOT CONFIGURED (fallback mode)"))
        return
    }
    
    stats := h.titleGenerator.GetStats()
    json.NewEncoder(w).Encode(map[string]interface{}{
        "configured": true,
        "stats": stats,
    })
}

// 在路由注册处：
mux.HandleFunc("/api/admin/debug/title-generator", h.superAdmin(h.handleDebugTitleGenerator))
```

调用测试：
```bash
curl http://localhost:8080/api/admin/debug/title-generator \
  -H "Authorization: Bearer $ADMIN_TOKEN"

# 预期响应：
# {
#   "configured": true,
#   "stats": {
#     "total_generated": 0,
#     "total_cached": 0,
#     "cache_hit_rate": 0,
#     ...
#   }
# }
```

---

## 部署流程

### 蓝绿部署步骤

#### 阶段 1: 准备（211 实例）

**1. 应用数据库迁移**：
```bash
# SSH 到 211
ssh ops@211

# 切换到部署目录
cd /opt/llm-gateway

# 应用迁移
psql -U llm_gateway -d llm_gateway \
  -f sql/migrations/startup/1013_session_title_fields.sql

# 验证
psql -U llm_gateway -d llm_gateway -c "\d+ sessions" | grep title
```

**2. 更新环境配置**：
```bash
# 编辑环境文件
sudo vi /etc/llm-gateway/gateway.env

# 添加（或确认存在）：
TITLE_GENERATION_ENABLED=true
TITLE_LLM_MODEL=claude-haiku-3-5
TITLE_LLM_API_KEY=sk-ant-...  # 或使用现有的 ANTHROPIC_API_KEY
TITLE_VARIANT=concise

# 保存并退出
```

**3. 部署新版本**：
```bash
# 拉取最新代码
git pull origin main

# 编译
go build -o gateway-new ./cmd/gateway

# 创建蓝绿部署
# （假设当前运行的是 gateway-blue）
cp gateway-new gateway-green

# 验证编译
./gateway-green --version
```

**4. 切换到 green（新版本）**：
```bash
# 停止 blue
sudo systemctl stop llm-gateway-blue

# 启动 green
sudo systemctl start llm-gateway-green

# 检查状态
sudo systemctl status llm-gateway-green

# 查看日志
sudo journalctl -u llm-gateway-green -f

# 应该看到：
# ✓ Session title generator enabled
# Title generator config: ...
```

**5. 健康检查**：
```bash
# 健康检查端点
curl http://localhost:8080/health

# 检查端点是否可访问
curl http://localhost:8080/api/sessions/test-session/title \
  -H "Authorization: Bearer $TOKEN"

# 应该返回 404（会话不存在）或 200（如果会话存在）
# 不应该返回 500 或 503
```

**6. 功能验证**：
```bash
# 使用真实会话测试
SESSION_ID="<real-session-id>"

curl -X POST "http://localhost:8080/api/sessions/$SESSION_ID/title/regenerate" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"variant": "concise"}'

# 预期：返回 200 和标题
```

**7. 监控指标**：
```bash
# 查看日志中是否有错误
sudo journalctl -u llm-gateway-green -n 100 | grep -i "title\|error"

# 检查数据库
psql -U llm_gateway -d llm_gateway -c \
  "SELECT COUNT(*) FROM sessions WHERE auto_title IS NOT NULL"

# 应该看到数量逐渐增加
```

**8. 如果一切正常，切换 nginx**：
```bash
# 编辑 nginx 配置
sudo vi /etc/nginx/sites-available/llm-gateway

# 将 upstream 切换到 green 端口
# 重新加载 nginx
sudo nginx -t
sudo systemctl reload nginx
```

---

#### 阶段 2: 扩展到其他实例

**部署到 245**：
```bash
# SSH 到 245
ssh ops@245

# 重复阶段 1 的步骤 1-8
```

**部署到 154**：
```bash
# SSH 到 154
ssh ops@154

# 重复阶段 1 的步骤 1-8
```

---

## 部署验证清单

### 前置检查 ✅
- [ ] 代码已合并到 main 分支
- [ ] 本地编译成功
- [ ] 单元测试全部通过（45/45）
- [ ] 端到端测试完成
- [ ] 迁移文件已审查
- [ ] 环境变量已准备

### 211 部署验证 ✅
- [ ] 数据库迁移成功应用
- [ ] 新列存在（\d+ sessions）
- [ ] 服务启动成功
- [ ] 启动日志包含 "✓ Session title generator enabled"
- [ ] 健康检查返回 200
- [ ] API 端点可访问
- [ ] 功能测试通过（生成标题）
- [ ] 无错误日志
- [ ] 监控指标正常

### 245 部署验证 ✅
- [ ] 数据库迁移成功应用（共享数据库，可能已应用）
- [ ] 服务启动成功
- [ ] 启动日志正常
- [ ] 健康检查返回 200
- [ ] 功能测试通过

### 154 部署验证 ✅
- [ ] 同 245

### 生产验证 ✅
- [ ] 三台实例状态一致
- [ ] 新会话自动生成标题
- [ ] 手动设置标题正常
- [ ] 缓存机制工作
- [ ] 成本监控正常（<$0.10/session）
- [ ] 无性能退化
- [ ] 错误率未上升

---

## 监控和告警

### 关键指标

**1. 生成成功率**：
```sql
-- 每小时生成的标题数
SELECT 
    DATE_TRUNC('hour', title_generated_at) as hour,
    COUNT(*) as titles_generated
FROM sessions
WHERE title_generated_at > NOW() - INTERVAL '24 hours'
GROUP BY hour
ORDER BY hour DESC;
```

**2. 生成失败率**：
```bash
# 查看日志中的错误
sudo journalctl -u llm-gateway-green --since "1 hour ago" | \
  grep -i "failed to generate title" | wc -l
```

**3. 平均生成时间**：
```bash
# 从日志中提取（需要添加计时日志）
# 或使用 API 响应时间监控
```

**4. 成本监控**：
```sql
-- 估算每日成本（假设平均 $0.000045/次）
SELECT 
    COUNT(*) * 0.000045 as estimated_daily_cost_usd
FROM sessions
WHERE title_generated_at > NOW() - INTERVAL '1 day';
```

### 告警规则

在 Grafana/Prometheus 中设置：

```yaml
# Title Generation Error Rate
- alert: TitleGenerationHighErrorRate
  expr: rate(title_generation_errors[5m]) > 0.1
  for: 10m
  annotations:
    summary: "High error rate in title generation"
    description: "{{ $value }}% of title generations are failing"

# Title Generation Latency
- alert: TitleGenerationHighLatency
  expr: histogram_quantile(0.95, title_generation_duration_seconds) > 1.0
  for: 10m
  annotations:
    summary: "Title generation P95 latency > 1s"

# Title Generation Cost
- alert: TitleGenerationHighCost
  expr: sum(title_generation_cost_usd) > 10
  for: 1h
  annotations:
    summary: "Title generation cost > $10/hour"
```

---

## 回滚方案

### 场景 1: 服务启动失败

**症状**：服务无法启动，日志显示 panic 或 fatal error

**回滚步骤**：
```bash
# 1. 停止新版本
sudo systemctl stop llm-gateway-green

# 2. 启动旧版本
sudo systemctl start llm-gateway-blue

# 3. 切换 nginx（如已切换）
sudo vi /etc/nginx/sites-available/llm-gateway
# 改回 blue 端口
sudo systemctl reload nginx

# 4. 验证
curl http://localhost:8080/health
```

---

### 场景 2: 功能异常但服务运行

**症状**：服务运行但标题生成功能有问题

**选项 A：禁用功能**（推荐，不需要重启）
```bash
# 1. 设置环境变量禁用
echo "TITLE_GENERATION_ENABLED=false" | sudo tee -a /etc/llm-gateway/gateway.env

# 2. 重启服务
sudo systemctl restart llm-gateway-green

# 3. 验证（应该看到 fallback 模式）
curl http://localhost:8080/api/admin/debug/title-generator
```

**选项 B：回滚代码**（需要重新部署）
```bash
# 1. 切换回旧版本
sudo systemctl stop llm-gateway-green
sudo systemctl start llm-gateway-blue

# 2. 切换 nginx
sudo systemctl reload nginx
```

---

### 场景 3: 数据库迁移问题

**症状**：迁移失败或数据不一致

**回滚步骤**：
```bash
# 1. 执行 down 迁移
psql -U llm_gateway -d llm_gateway \
  -f sql/migrations/startup/1013_session_title_fields.down.sql

# ⚠️ 警告：这会删除所有已生成的标题！

# 2. 验证
psql -U llm_gateway -d llm_gateway -c "\d+ sessions" | grep title
# 应该看不到 title 相关列

# 3. 回滚服务到旧版本
sudo systemctl stop llm-gateway-green
sudo systemctl start llm-gateway-blue
```

---

## 附录

### A. 完整的 main.go 集成示例

见文件：`docs/deployment-integration-example.go`

### B. 环境变量检查脚本

```bash
#!/bin/bash
# check_title_gen_config.sh

echo "Checking Session Title Generator configuration..."

# 检查必需的环境变量
if [ -z "$ANTHROPIC_API_KEY" ] && [ -z "$TITLE_LLM_API_KEY" ]; then
    echo "❌ ERROR: No API key found"
    echo "   Set ANTHROPIC_API_KEY or TITLE_LLM_API_KEY"
    exit 1
fi

echo "✓ API key configured"

# 检查功能开关
if [ "$TITLE_GENERATION_ENABLED" == "false" ]; then
    echo "⚠ WARNING: Title generation is disabled"
else
    echo "✓ Title generation enabled"
fi

# 显示配置
echo ""
echo "Configuration:"
echo "  Model: ${TITLE_LLM_MODEL:-claude-haiku-3-5 (default)}"
echo "  Endpoint: ${TITLE_LLM_ENDPOINT:-https://api.anthropic.com (default)}"
echo "  Variant: ${TITLE_VARIANT:-concise (default)}"
echo ""
echo "✓ Configuration OK"
```

### C. 快速回滚脚本

```bash
#!/bin/bash
# rollback_title_gen.sh

echo "Rolling back Session Title Generator..."

# 1. 禁用功能
export TITLE_GENERATION_ENABLED=false

# 2. 重启服务
sudo systemctl restart llm-gateway

echo "✓ Title generation disabled (fallback mode active)"
echo "  Service continues to run normally"
echo "  Titles will use simple truncation"
```

---

**文档版本**: v1.0  
**最后更新**: 2026-12-03  
**维护者**: LLM Gateway Team
